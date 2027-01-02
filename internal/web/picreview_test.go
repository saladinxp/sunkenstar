package web_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/forum"
)

// fakeScan 是一个假的图片审核服务（OpenAI 的接口）：看中间那一点的颜色，偏红的说把握很大，偏黄的说拿不准，别的没问题。
type fakeScan struct {
	*httptest.Server
	mu     sync.Mutex
	status int // 不是 0 就一直回这个状态码
	seen   int
	keys   []string
}

func (f *fakeScan) RoundTrip(r *http.Request) (*http.Response, error) {
	u, _ := url.Parse(f.URL)
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = u.Scheme, u.Host
	return http.DefaultTransport.RoundTrip(r)
}

func (f *fakeScan) set(status int) {
	f.mu.Lock()
	f.status = status
	f.mu.Unlock()
}

func (f *fakeScan) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seen
}

func newFakeScan(t *testing.T) *fakeScan {
	f := &fakeScan{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Input []struct {
				Image struct{ URL string } `json:"image_url"`
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil || len(q.Input) != 1 {
			t.Errorf("请求不对：%v", err)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.status != 0 {
			w.WriteHeader(f.status)
			_, _ = io.WriteString(w, `{"error":{"message":"<b>nope</b>"}}`)
			return
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(q.Input[0].Image.URL, "data:image/jpeg;base64,"))
		if err != nil {
			t.Error(err)
		}
		im, err := jpeg.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Error(err)
			return
		}
		b := im.Bounds()
		red, green, blue, _ := im.At(b.Dx()/2, b.Dy()/2).RGBA()
		score := .01
		switch {
		case red > 0xc000 && green < 0x4000 && blue < 0x4000:
			score = .97
		case red > 0xc000 && green > 0xc000 && blue < 0x4000:
			score = .61
		}
		f.seen, f.keys = f.seen+1, append(f.keys, r.Header.Get("Authorization"))
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{map[string]any{"category_scores": map[string]float64{"sexual": score}}}})
	}))
	t.Cleanup(f.Close)
	return f
}

// waitPics 等后台看完。
func (e *env) waitPics() {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	e.web.WaitPicReview(ctx)
	if ctx.Err() != nil {
		e.t.Fatal("后台看了很久没看完")
	}
}

var (
	picSure   = color.RGBA{230, 20, 20, 255}
	picUnsure = color.RGBA{230, 220, 20, 255}
	picFine   = color.RGBA{20, 160, 60, 255}
)

// pic 传一张 c 颜色的图，返回地址。n 让每张图不一样大，同样颜色的不会是同一个文件。
func (e *env) pic(c *http.Client, n int, col color.Color) string {
	e.t.Helper()
	res, up := e.upload(c, "a.png", testPNG(e.t, 300+n, 200, col))
	if res.StatusCode != http.StatusOK || up.URL == "" {
		e.t.Fatalf("上传失败：%d %+v", res.StatusCode, up)
	}
	return up.URL
}

func TestPicReviewSettings(t *testing.T) {
	fs := newFakeScan(t)
	e := newEnv(t)
	e.web.SetPicScan(fs)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); e.waitPics() })
	e.web.StartBackground(ctx)
	admin, alice := regUser(t, e, "站长"), regUser(t, e, "alice")
	form := func(kv ...string) url.Values {
		v := url.Values{"provider": {"openai"}, "id": {""}, "key": {"sk-secret-9"}, "region": {"cn-shanghai"}}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	for _, c := range []*http.Client{alice, e.client(false)} {
		for _, p := range []string{"/admin/picreview", "/admin/picreview/off", "/admin/picreview/rules"} {
			if res, _ := e.do(c, "POST", p, form("force", "1"), nil); res.StatusCode < 300 || strings.HasPrefix(res.Header.Get("Location"), "/admin") {
				t.Fatalf("%s 不该让别人用：%d", p, res.StatusCode)
			}
		}
	}

	_, page := e.do(admin, "GET", "/admin/picreview", nil, nil)
	contains(t, "没接时", page, "未接入", "选择一家服务商", "腾讯云", "阿里云", `value="tencent" checked`, "SecretKey", "AccessKey Secret", "API Key", `class="oc-art"`)
	lacksText(t, "没接时", page, "/admin/picreview/off", `name="per_day"`)

	// 填错了
	for field, v := range map[string]url.Values{
		"请填写密钥，中间不能有空格。": form("key", ""),
		"请填写密钥的编号":       form("provider", "tencent"),
		"请选择服务商。":        form("provider", "nobody"),
		"请选择列表中的地域。":     form("provider", "aliyun", "id", "a", "region", "moon"),
		"测试失败，设置尚未保存。":   nil,
	} {
		if v == nil {
			fs.set(http.StatusUnauthorized)
			v = form()
		}
		res, body := e.do(admin, "POST", "/admin/picreview", v, nil)
		fs.set(0)
		expect(t, res, http.StatusUnprocessableEntity)
		contains(t, "填错了", body, field, "未接入")
		lacksText(t, "填错了", body, "<b>nope</b>")
	}
	if fs.count() != 0 {
		t.Fatal("不该看成过")
	}

	// 先拿示例图片试，行了才存；密钥不回显
	res, _ := e.do(admin, "POST", "/admin/picreview", form(), nil)
	expect(t, res, http.StatusSeeOther)
	_, page = e.do(admin, "GET", res.Header.Get("Location"), nil, nil)
	contains(t, "接上以后", page, "测试通过，已保存", "已接入", "正在检查新发布的图片", `name="per_day"`, "/admin/picreview/off")
	lacksText(t, "接上以后", page, "sk-secret-9")
	if fs.count() != 1 || fs.keys[0] != "Bearer sk-secret-9" {
		t.Fatalf("应该试过一次：%d %q", fs.count(), fs.keys)
	}
	// 什么都没改再存一次，不用再试；换一家要重填密钥
	res, _ = e.do(admin, "POST", "/admin/picreview", form("key", ""), nil)
	expect(t, res, http.StatusSeeOther)
	if fs.count() != 1 {
		t.Error("没改设置不用再试")
	}
	res, page = e.do(admin, "POST", "/admin/picreview", form("provider", "tencent", "id", "AKID", "key", ""), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "换一家", page, "请重新填写密钥")

	// 规则
	res, page = e.do(admin, "POST", "/admin/picreview/rules", url.Values{"per_day": {"0"}, "act": {"hide"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "规则填错了", page, "须在 1 到 100000 之间。", "请至少选择一项")
	res, _ = e.do(admin, "POST", "/admin/picreview/rules", url.Values{"posts": {"1"}, "sexy": {"1"}, "per_day": {"30"}, "act": {"blur"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if set, _ := e.svc.PicReview(ctx); set != (forum.PicReview{Posts: true, Sexy: true, PerDay: 30}) {
		t.Errorf("规则没存对：%+v", set)
	}
	// 隐私政策、概况、管理日志里都有
	_, page = e.do(alice, "GET", "/privacy", nil, nil)
	contains(t, "隐私政策", page, "检查图片", "OpenAI")
	_, page = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "管理日志", page, "图片审查")
	lacksText(t, "管理日志", page, "sk-secret-9", "setlog.", "picreview.")

	// 出错时页面上看得到，图片照常显示
	fs.set(http.StatusUnauthorized)
	src := e.pic(alice, 0, picSure)
	tid := e.picThread(alice, "拍了张照片", src)
	e.waitPics()
	_, page = e.do(admin, "GET", "/admin/picreview", nil, nil)
	contains(t, "出错时", page, "检查失败，稍后会自动重试", "对方不接受此密钥")
	_, page = e.do(admin, "GET", "/admin", nil, nil)
	contains(t, "出错时的概况", page, "最近一次检查失败")
	_, page = e.do(e.client(false), "GET", tid, nil, nil)
	contains(t, "出错时的帖子", page, `<img src="`+src+`"`)

	res, _ = e.do(admin, "POST", "/admin/picreview/off", url.Values{}, nil)
	expect(t, res, http.StatusSeeOther)
	_, page = e.do(admin, "GET", "/admin/picreview?done=off", nil, nil)
	contains(t, "关掉以后", page, "未接入", "已关闭")
}

// picThread 发一个带着这些图的主题，返回它的地址。
func (e *env) picThread(c *http.Client, title string, srcs ...string) string {
	e.t.Helper()
	body := "大家看看"
	for _, s := range srcs {
		body += "\n\n![图](" + s + ")"
	}
	boards, _ := e.svc.Boards(context.Background())
	res, _ := e.do(c, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {title}, "body": {body}}, nil)
	expect(e.t, res, http.StatusSeeOther)
	return res.Header.Get("Location")
}

// scanOn 接上假的服务。
func (e *env) scanOn(fs *fakeScan, admin *http.Client) {
	e.t.Helper()
	e.web.SetPicScan(fs)
	ctx, cancel := context.WithCancel(context.Background())
	e.t.Cleanup(func() { cancel(); e.waitPics() })
	e.web.StartBackground(ctx)
	res, _ := e.do(admin, "POST", "/admin/picreview", url.Values{"provider": {"openai"}, "key": {"sk-1"}}, nil)
	expect(e.t, res, http.StatusSeeOther)
}

// TestPicVeil 测拿不准的图：帖子照常在，图模糊，别人从哪里都拿不到原图；发帖的人和版主点了能看；版主恢复、移除、再恢复。
func TestPicVeil(t *testing.T) {
	fs := newFakeScan(t)
	e := newEnv(t)
	admin, alice, bob := regUser(t, e, "站长"), regUser(t, e, "alice"), regUser(t, e, "bob")
	e.scanOn(fs, admin)
	fine, maybe := e.pic(alice, 1, picFine), e.pic(alice, 2, picUnsure)
	at := e.picThread(alice, "周末的照片", fine, maybe)
	id, _ := strconv.Atoi(regexp.MustCompile(`/t/(\d+)`).FindStringSubmatch(at)[1])
	e.waitPics()

	guest := e.client(false)
	places := []string{at, "/feed.xml", "/", "/pics", "/search?q=" + url.QueryEscape("周末")}
	for _, c := range []*http.Client{guest, bob} {
		for _, p := range places {
			res, page := e.do(c, "GET", p, nil, nil)
			if res.StatusCode == http.StatusNotFound && p == "/pics" {
				continue
			}
			expect(t, res, http.StatusOK)
			lacksText(t, p, page, maybe)
		}
		_, page := e.do(c, "GET", at, nil, nil)
		contains(t, "别人看帖子", page, "周末的照片", "大家看看", `<img src="`+fine+`"`, `<span class="veil">`, "图片待版主确认", `class="veil-blur" src="data:image/`)
		lacksText(t, "别人看帖子", page, "data-veil", "vp-bar", "疑似")
		res, body := e.do(c, "GET", maybe, nil, nil)
		expect(t, res, http.StatusOK)
		contains(t, "直接打开原图", body, "<svg", "图片待版主确认")
		if cc := res.Header.Get("Cache-Control"); !strings.Contains(cc, "no-store") {
			t.Errorf("盖着的图不该让人存着：%q", cc)
		}
	}
	_, feed := e.do(guest, "GET", "/feed.xml", nil, nil)
	contains(t, "订阅", feed, "[图片待版主确认]")
	// 外接应用看到的原文里也没有
	appKey, _ := newWebApp(t, e, "站长", 0, forum.ScopeMembers)
	_, got := apiClient{e, appKey}.raw("GET", "/api/v1/threads/"+strconv.Itoa(id), "")
	contains(t, "外接应用", got, fine, "[图片待版主确认]")
	lacksText(t, "外接应用", got, maybe)

	// 发帖的人自己能点开，没有处理的按钮
	_, page := e.do(alice, "GET", at, nil, nil)
	contains(t, "作者看帖子", page, `<a href="`+maybe+`" class="img-link veil"`, "data-veil", "仅作者和版主可见")
	lacksText(t, "作者看帖子", page, "vp-bar")
	res, _ := e.do(alice, "GET", maybe, nil, nil)
	if ct := res.Header.Get("Content-Type"); ct != "image/png" || !strings.Contains(res.Header.Get("Cache-Control"), "no-store") {
		t.Errorf("作者该看到原图，而且不存着：%q %q", ct, res.Header.Get("Cache-Control"))
	}

	// 举报队列里有一条，帖子没藏
	_, page = e.do(admin, "GET", "/admin/reports", nil, nil)
	contains(t, "举报队列", page, "图片：色情", "第 2 张图片：疑似色情，把握 61%", "data-veil", "恢复图片", "移除图片")
	lacksText(t, "举报队列", page, "已暂时隐藏</", "恢复显示")
	_, page = e.do(admin, "GET", at, nil, nil)
	contains(t, "版主看帖子", page, "vp-bar", "第 2 张图片：疑似色情")
	post := regexp.MustCompile(`action="(/p/\d+/images)"`).FindStringSubmatch(page)
	if post == nil {
		t.Fatal("没有处理的按钮")
	}
	for _, c := range []*http.Client{bob, alice, guest} {
		if res, _ := e.do(c, "POST", post[1], url.Values{"do": {"clear"}}, nil); res.StatusCode < 300 {
			t.Fatal("别人不能处理")
		}
	}
	if res, _ := e.do(admin, "POST", post[1], url.Values{"do": {"什么"}}, nil); res.StatusCode != http.StatusBadRequest {
		t.Errorf("不认识的处理：%d", res.StatusCode)
	}

	// 移除：帖子还在，大家看到"已由版主移除"，作者也打不开了；再恢复
	res, _ = e.do(admin, "POST", post[1], url.Values{"do": {"remove"}}, nil)
	expect(t, res, http.StatusSeeOther)
	e.waitPics()
	for _, c := range []*http.Client{guest, alice} {
		_, page = e.do(c, "GET", at, nil, nil)
		contains(t, "移除以后", page, "大家看看", "图片已由版主移除")
		lacksText(t, "移除以后", page, maybe)
	}
	if _, body := e.do(alice, "GET", maybe, nil, nil); !strings.Contains(body, "图片已由版主移除") {
		t.Error("移除以后作者也打不开")
	}
	_, page = e.do(admin, "GET", "/admin/reports", nil, nil)
	contains(t, "处理完的队列", page, "暂无待处理的举报")
	_, page = e.do(admin, "GET", at, nil, nil)
	key := regexp.MustCompile(`name="key" value="([^"]+)"`).FindStringSubmatch(page)
	if key == nil {
		t.Fatal("移除了的还该能恢复")
	}
	res, _ = e.do(admin, "POST", post[1], url.Values{"do": {"clear"}, "key": {key[1]}, "from": {"post"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); !strings.HasPrefix(loc, at) {
		t.Errorf("从帖子里处理的该回帖子：%q", loc)
	}
	e.waitPics()
	_, page = e.do(guest, "GET", at, nil, nil)
	contains(t, "恢复以后", page, `<img src="`+maybe+`"`)
	lacksText(t, "恢复以后", page, "veil")
	if res, _ := e.do(guest, "GET", maybe, nil, nil); res.Header.Get("Content-Type") != "image/png" {
		t.Error("恢复以后都能看")
	}
	_, page = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "管理日志", page, "恢复图片", "移除图片", "色情")
	lacksText(t, "管理日志", page, "picreview.k", ">porn<")
}

// TestPicHiddenPost 测把握很大的：帖子先藏起来，版主看到是因为图片；移除图片以后帖子放回来。再测头像。
func TestPicHiddenPost(t *testing.T) {
	fs := newFakeScan(t)
	e := newEnv(t)
	admin, alice, bob := regUser(t, e, "站长"), regUser(t, e, "alice"), regUser(t, e, "bob")
	e.scanOn(fs, admin)
	bad := e.pic(alice, 3, picSure)
	where := e.picThread(alice, "新镜头试拍", bad)
	e.waitPics()
	res, _ := e.do(bob, "GET", where, nil, nil)
	expect(t, res, http.StatusNotFound)
	_, page := e.do(alice, "GET", "/pending", nil, nil)
	contains(t, "作者的待审核", page, "不适合公开")
	_, page = e.do(admin, "GET", where, nil, nil)
	contains(t, "版主看藏着的", page, "此主题中的图片被判定为色情")
	_, page = e.do(admin, "GET", "/admin/reports", nil, nil)
	contains(t, "举报队列", page, "已暂时隐藏", "第 1 张图片：判定为色情，把握 97%", "恢复显示", "移除图片")
	if x := newToken(t, e, "站长", forum.ScopeModerate).call(200, "GET", "/reports", nil); at(x, "reports", "0", "notes", "0") != "色情" || at(x, "reports", "0", "hidden") != true {
		t.Errorf("接口里的举报：%v", x)
	}
	post := regexp.MustCompile(`action="(/p/\d+/images)"`).FindStringSubmatch(page)
	res, _ = e.do(admin, "POST", post[1], url.Values{"do": {"remove"}}, nil)
	expect(t, res, http.StatusSeeOther)
	e.waitPics()
	res, page = e.do(bob, "GET", where, nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "图移除了，帖子放回来", page, "新镜头试拍", "图片已由版主移除")
	lacksText(t, "图移除了，帖子放回来", page, bad)

	// 头像：别人看到的是文字头像，版主在举报队列里处理
	res, _ = e.avatarPost(bob, "bob", testPNG(t, 300, 300, picSure))
	expect(t, res, http.StatusSeeOther)
	e.waitPics()
	u := mustUser(t, e, "bob")
	if u.Avatar == "" {
		t.Fatal("头像该还存着")
	}
	for _, c := range []*http.Client{alice, e.client(false)} {
		_, page = e.do(c, "GET", "/u/bob", nil, nil)
		lacksText(t, "别人看主页", page, u.Avatar)
	}
	_, page = e.do(bob, "GET", "/u/bob/avatar", nil, nil)
	contains(t, "换头像页", page, "此头像正在等待版主确认")
	_, page = e.do(admin, "GET", "/admin/reports", nil, nil)
	contains(t, "队列里的头像", page, "头像：色情", u.Avatar, "恢复头像", "移除头像")
	if res, _ := e.do(alice, "POST", "/u/bob/avatar/review", url.Values{"do": {"clear"}}, nil); res.StatusCode < 300 {
		t.Error("别人不能处理头像")
	}
	res, _ = e.do(admin, "POST", "/u/bob/avatar/review", url.Values{"do": {"clear"}}, nil)
	expect(t, res, http.StatusSeeOther)
	e.waitPics()
	_, page = e.do(alice, "GET", "/u/bob", nil, nil)
	contains(t, "恢复了头像", page, u.Avatar)
}
