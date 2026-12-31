package web_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/upload"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

func parseObj(t *testing.T, s string) obj {
	t.Helper()
	out := obj{}
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		t.Fatalf("不是 JSON：%v\n%s", err, s)
	}
	return out
}

const imageForm = "multipart/form-data; boundary=sunkenstar-test"

// imagePart 是只有一个文件的表单。
func imagePart(field string, data []byte) string {
	return fmt.Sprintf("--sunkenstar-test\r\nContent-Disposition: form-data; name=%q; filename=\"p.png\"\r\nContent-Type: application/octet-stream\r\n\r\n%s\r\n--sunkenstar-test--\r\n", field, data)
}

// image 传一张图片，状态码要是 want。
func (a apiClient) image(want int, body, contentType string, head ...string) obj {
	a.e.t.Helper()
	res, got := a.raw("POST", "/api/v1/images", body, append([]string{"Content-Type", contentType}, head...)...)
	if res.StatusCode != want {
		a.e.t.Fatalf("传图片：%d，应为 %d\n%s", res.StatusCode, want, got)
	}
	if want == http.StatusTooManyRequests && res.Header.Get("Retry-After") == "" {
		a.e.t.Error("429 没说多久以后再试")
	}
	return parseObj(a.e.t, got)
}

func TestAPIImages(t *testing.T) {
	e := newEnvArgs(t, "--base-url", "https://forum.example.com")
	regUser(t, e, "阿猫")
	ctx := context.Background()
	if _, err := e.svc.CreateBoardIn(ctx, forum.BoardInput{Slug: "pics", Name: "图"}); err != nil {
		t.Fatal(err)
	}
	a := newToken(t, e, "阿猫", forum.ScopePost)
	pic := testPNG(t, 64, 48, color.RGBA{200, 80, 40, 255})

	// 放在表单里、直接当请求体，都行；同一张图是同一个地址。
	x := a.image(201, imagePart("file", pic), imageForm)
	link, _ := at(x, "url").(string)
	path := strings.TrimPrefix(link, "https://forum.example.com")
	if !regexp.MustCompile(`^/uploads/\d{4}/\d{2}/[0-9a-f]{32}\.png$`).MatchString(path) || at(x, "markdown") != "![]("+path+")" || idOf(x, "width") != 64 || idOf(x, "height") != 48 {
		t.Fatal(x)
	}
	for _, ct := range []string{"image/png", "application/x-www-form-urlencoded", ""} {
		if y := a.image(201, string(pic), ct); at(y, "url") != link {
			t.Error(ct, y)
		}
	}
	if res, _ := e.do(e.client(false), "GET", path, nil, nil); res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/png" {
		t.Error("传好的图打不开", res.StatusCode, res.Header)
	}
	// 写进正文就能显示。
	th := a.call(201, "POST", "/threads", obj{"board": "pics", "title": "看图", "body": "看：" + at(x, "markdown").(string)})
	_, page := e.do(e.client(false), "GET", fmt.Sprintf("/t/%d", idOf(th, "thread", "id")), nil, nil)
	contains(t, "帖子", page, `src="`+path+`"`)
	if idOf(a.call(200, "GET", "/me", nil), "image_max_mb") != 10 {
		t.Error("没说一张最大多少")
	}

	// 收不了的：说清楚为什么。
	b := newToken(t, e, "阿猫", forum.ScopePost)
	for _, c := range []struct {
		what, body, ct string
		status         int
		code, msg      string
	}{
		{"空的", "", "image/png", 400, "no_image", "未收到图片"},
		{"表单里没有 file", imagePart("image", pic), imageForm, 400, "no_image", "未收到图片"},
		{"不是图片", `{"url":"https://example.com/a.png"}`, "application/json", 415, "bad_image", "只能上传"},
		{"坏的图片", string(pic[:60]), "image/png", 415, "bad_image", "无法打开"},
	} {
		y := b.image(c.status, c.body, c.ct)
		if at(y, "error", "code") != c.code || !strings.Contains(fmt.Sprint(at(y, "error", "message")), c.msg) {
			t.Error(c.what, y)
		}
	}
	e.cfg.UploadMaxMB = 1
	big := string(pic) + strings.Repeat("x", 1<<20)
	for _, y := range []obj{b.image(413, big, "image/png"), b.image(413, imagePart("file", []byte(big+big+big)), imageForm)} {
		if at(y, "error", "code") != "too_large" || !strings.Contains(fmt.Sprint(at(y, "error", "message")), "1 MB") {
			t.Error(y)
		}
	}
	e.cfg.UploadMaxMB = 10

	// 没勾发帖的、没带令牌的、只有登录 Cookie 的都不行。
	if y := newToken(t, e, "阿猫", forum.ScopeBoards, forum.ScopeModerate).image(403, string(pic), "image/png"); at(y, "error", "code") != "scope" {
		t.Error(y)
	}
	(apiClient{e, ""}).image(401, string(pic), "image/png")

	// 连着传太快。
	c := newToken(t, e, "阿猫", forum.ScopePost)
	for range 10 {
		c.image(201, string(pic), "image/png")
	}
	if y := c.image(429, string(pic), "image/png"); at(y, "error", "code") != "rate_limited" {
		t.Error(y)
	}
	newToken(t, e, "阿猫", forum.ScopePost).image(201, string(pic), "image/png") // 别的令牌不受影响
}

// 一天的张数按令牌算，管理员的令牌也一样；用机器人的名字传的记在机器人名下，机器人被禁言就不能传。
func TestAPIImagesLimits(t *testing.T) {
	e := newEnv(t)
	regUser(t, e, "阿猫")
	ctx := context.Background()
	me := mustUser(t, e, "阿猫")
	pic := string(testPNG(t, 8, 8, color.White))
	tok, x, err := e.svc.CreateAPIToken(ctx, me, forum.APITokenInput{Name: "纳米缪斯", Scopes: []string{forum.ScopePost}, Days: 7, OwnName: true})
	if err != nil {
		t.Fatal(err)
	}
	a := apiClient{e, tok}
	a.image(201, pic, "image/png")
	bot := mustUser(t, e, "纳米缪斯")
	last := func() *ent.Upload {
		return e.svc.DB().Upload.Query().Order(ent.Desc(upload.FieldID)).FirstX(ctx)
	}
	if u := last(); u.UserID != bot.ID || u.TokenID == nil || *u.TokenID != x.ID {
		t.Fatal(u)
	}
	fill := func(u *ent.User, token int) {
		t.Helper()
		for i := range forum.APIUploadsPerDay - 1 {
			if _, err := e.svc.RecordUpload(ctx, u, forum.UploadInfo{Key: fmt.Sprintf("2026/12/%032x.png", i), Hash: fmt.Sprintf("%032x", i), URL: "/uploads/x", Size: 1, Token: token}); err != nil {
				t.Fatal(err)
			}
		}
	}
	fill(bot, x.ID)
	if _, got := a.raw("POST", "/api/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"upload_image","arguments":{}}}`); !strings.Contains(got, "daily_limit") || !strings.Contains(got, `"isError":true`) {
		t.Error("张数满了还给上传命令", got)
	}
	y := a.image(429, pic, "image/png")
	if at(y, "error", "code") != "daily_limit" || !strings.Contains(fmt.Sprint(at(y, "error", "message")), "200") {
		t.Error(y)
	}
	// 外接应用另外算，和编号一样的令牌不混在一起。
	key, app := newWebApp(t, e, "阿猫", 0, forum.ScopePost)
	b := apiClient{e, key}
	b.image(201, pic, "image/png")
	if u := last(); u.TokenID == nil || *u.TokenID != -app.ID {
		t.Fatal(u)
	}
	fill(mustUser(t, e, "阿猫"), -app.ID)
	b.image(429, pic, "image/png")
	// 过了一天又能传。
	real := e.svc.Now
	e.svc.Now = func() time.Time { return real().Add(24*time.Hour + time.Minute) }
	a.image(201, pic, "image/png")
	b.image(201, pic, "image/png")
	e.svc.Now = real

	if _, _, err := e.svc.Restrict(ctx, me, bot.ID, forum.RestrictInput{Kind: user.BanKindMute, Duration: "1d"}); err != nil {
		t.Fatal(err)
	}
	c, _, err := e.svc.CreateAPIToken(ctx, me, forum.APITokenInput{Name: "纳米缪斯", Scopes: []string{forum.ScopePost}, Days: 7, OwnName: true})
	if err != nil {
		t.Fatal(err)
	}
	if y := (apiClient{e, c}).image(403, pic, "image/png"); at(y, "error", "code") != "forbidden" {
		t.Error(y)
	}

	// 关了上传。
	d := newToken(t, e, "阿猫", forum.ScopePost)
	e.cfg.UploadMaxMB = 0
	if y := d.image(403, pic, "image/png"); !strings.Contains(fmt.Sprint(at(y, "error", "message")), "本站未开放图片上传") {
		t.Error(y)
	}
	if idOf(d.call(200, "GET", "/me", nil), "image_max_mb") != 0 {
		t.Error("关了上传，最大该是 0")
	}
	e.cfg.UploadMaxMB = 10
	// 正在搬家。
	n := e.svc.DB().Upload.Query().CountX(ctx)
	if err := e.svc.Gate().Freeze(ctx); err != nil {
		t.Fatal(err)
	}
	if y := d.image(503, pic, "image/png"); at(y, "error", "code") != "moving" {
		t.Error(y)
	}
	if e.svc.DB().Upload.Query().CountX(ctx) != n {
		t.Error("没传成的也记了")
	}
}

// MCP 里给的是一条带着临时钥匙的上传命令。
func TestMCPImages(t *testing.T) {
	e := newEnvArgs(t, "--base-url", "https://forum.example.com")
	regUser(t, e, "阿猫")
	ctx := context.Background()
	pic := string(testPNG(t, 8, 8, color.White))
	tok, x, err := e.svc.CreateAPIToken(ctx, mustUser(t, e, "阿猫"), forum.APITokenInput{Name: "t", Scopes: []string{forum.ScopePost}, Days: 7})
	if err != nil {
		t.Fatal(err)
	}
	ask := func(a apiClient) (obj, bool) {
		t.Helper()
		_, got := a.raw("POST", "/api/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"upload_image","arguments":{}}}`)
		o := parseObj(t, got)
		return parseObj(t, fmt.Sprint(at(o, "result", "content", "0", "text"))), at(o, "result", "isError") == true
	}
	cmdRe := regexp.MustCompile(`^curl "https://forum\.example\.com/api/v1/images" -H "Authorization: Bearer (ssimg_[A-Za-z0-9_-]{43})" -F "file=@photo\.jpg"$`)
	ticket := func(a apiClient) apiClient {
		t.Helper()
		o, bad := ask(a)
		m := cmdRe.FindStringSubmatch(fmt.Sprint(at(o, "command")))
		if bad || m == nil || idOf(o, "expires_in") != 600 || at(o, "how") == "" {
			t.Fatal(o)
		}
		if strings.Contains(fmt.Sprint(o), a.tok) {
			t.Error("把真正的令牌写出来了")
		}
		return apiClient{e, m[1]}
	}
	a := apiClient{e, tok}
	k := ticket(a)
	k.image(201, imagePart("file", []byte(pic)), imageForm)
	k.image(201, pic, "image/png") // 能传好几张
	if u := e.svc.DB().Upload.Query().Order(ent.Desc(upload.FieldID)).FirstX(ctx); u.TokenID == nil || *u.TokenID != x.ID {
		t.Error("没算在原来的令牌上", u)
	}
	// 只能传图片，别的都不行，也换不到新的钥匙。
	k.call(401, "GET", "/me", nil)
	k.call(401, "POST", "/threads", obj{"board": "x", "title": "标题", "body": "正文"})
	if res, _ := k.raw("POST", "/api/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); res.StatusCode != 401 {
		t.Error(res.StatusCode)
	}
	(apiClient{e, k.tok + "x"}).image(401, pic, "image/png")
	// 10 分钟以后失效。
	real := e.svc.Now
	e.svc.Now = func() time.Time { return real().Add(9 * time.Minute) }
	k.image(201, pic, "image/png")
	e.svc.Now = func() time.Time { return real().Add(10*time.Minute + time.Second) }
	k.image(401, pic, "image/png")
	e.svc.Now = real
	// 令牌作废，给出去的钥匙跟着失效。
	k = ticket(a)
	if _, err := e.svc.DeleteAPIToken(ctx, x.ID); err != nil {
		t.Fatal(err)
	}
	k.image(401, pic, "image/png")
	// 外接应用也能用。
	key, app := newWebApp(t, e, "阿猫", 0, forum.ScopePost)
	ticket(apiClient{e, key}).image(201, pic, "image/png")
	if u := e.svc.DB().Upload.Query().Order(ent.Desc(upload.FieldID)).FirstX(ctx); u.TokenID == nil || *u.TokenID != -app.ID {
		t.Error(u)
	}
	// 关了上传：直接说，不给命令。
	e.cfg.UploadMaxMB = 0
	if o, bad := ask(apiClient{e, key}); !bad || at(o, "error", "code") != "forbidden" {
		t.Error(o)
	}
}

// 网慢的程序传图片，也不会被服务器平常的超时掐断。
func TestAPIImagesSlow(t *testing.T) {
	e := newEnv(t)
	regUser(t, e, "阿猫")
	a := newToken(t, e, "阿猫", forum.ScopePost)
	c := &http.Client{Transport: withBearer(a.tok)}
	pic := testPNG(t, 64, 48, color.White)
	for ct, body := range map[string][]byte{imageForm: []byte(imagePart("file", pic)), "image/png": bytes.Clone(pic)} {
		res, got := slowPost(t, e.web, c, "/api/v1/images", ct, body)
		if res.StatusCode != http.StatusCreated {
			t.Errorf("%s：%d %s", ct, res.StatusCode, got)
		}
	}
}

type withBearer string

func (b withBearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}
