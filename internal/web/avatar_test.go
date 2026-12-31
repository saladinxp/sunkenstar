package web_test

import (
	"bytes"
	"context"
	"image/color"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// avatarPost 传一张头像，和换头像页上的表单一样。data 为 nil 是没选文件就提交。
func (e *env) avatarPost(c *http.Client, name string, data []byte) (*http.Response, string) {
	e.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", map[bool]string{true: "", false: "me.png"}[data == nil])
	fw.Write(data)
	mw.Close()
	req, _ := http.NewRequest("POST", e.srv.URL+"/u/"+url.PathEscape(name)+"/avatar", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	res, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	var out bytes.Buffer
	out.ReadFrom(res.Body)
	return res, out.String()
}

var avatarRe = regexp.MustCompile(`<img class="av-img" src="(/uploads/[^"]+)"`)

func TestAvatar(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin, alice, mod := regUser(t, e, "站长"), regUser(t, e, "alice"), regUser(t, e, "mod")
	mu, _ := e.svc.UserByName(ctx, "mod")
	e.svc.DB().User.UpdateOne(mu).SetRole(user.RoleModerator).ExecX(ctx)
	guest := e.client(false)
	pic := testPNG(t, 400, 300, color.RGBA{200, 80, 40, 255})

	// 自己的主页和账号设置有入口，别人看不到；没登录的去登录，别人的打不开。
	for _, p := range []string{"/u/alice", "/settings"} {
		_, page := e.do(alice, "GET", p, nil, nil)
		contains(t, p, page, `href="/u/alice/avatar"`, "更换头像")
	}
	if _, page := e.do(admin, "GET", "/u/alice", nil, nil); strings.Contains(page, "/avatar") {
		t.Fatal("别人的主页上不该有换头像、去掉头像")
	}
	res, _ := e.do(guest, "GET", "/u/alice/avatar", nil, nil)
	expect(t, res, http.StatusSeeOther)
	res, _ = e.do(admin, "GET", "/u/alice/avatar", nil, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.avatarPost(admin, "alice", pic)
	expect(t, res, http.StatusForbidden)

	// 没选文件、不是图片：说清楚，什么都没换。
	res, page := e.avatarPost(alice, "alice", nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "没选文件", page, "尚未选择图片")
	res, page = e.avatarPost(alice, "alice", []byte("<svg onload=alert(1)>"))
	expect(t, res, http.StatusUnsupportedMediaType)
	contains(t, "不是图片", page, "只能上传 JPG、PNG、GIF 或 WebP 图片")

	res, _ = e.avatarPost(alice, "alice", pic)
	expect(t, res, http.StatusSeeOther)
	_, page = e.do(alice, "GET", res.Header.Get("Location"), nil, nil)
	contains(t, "换好以后", page, "已更换", "移除头像")
	src := avatarRe.FindStringSubmatch(page)[1]
	if res, _ = e.do(guest, "GET", src, nil, nil); res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("头像打不开：%d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}

	// 主页、帖子、列表里都换了；匿名帖里不露出来，版主看也一样。
	b, err := e.svc.CreateBoardIn(ctx, forum.BoardInput{Slug: "secret", Name: "树洞", Anonymous: true})
	if err != nil {
		t.Fatal(err)
	}
	au, _ := e.svc.UserByName(ctx, "alice")
	open := e.svc.DB().Board.Query().FirstX(ctx)
	t1, err := e.svc.CreateThread(ctx, au, open.ID, "能够正确区分广告和普通帖子", "正文")
	if err != nil {
		t.Fatal(err)
	}
	t2, err := e.svc.CreateThread(ctx, au, b.ID, "匿名的帖子", "正文")
	if err != nil {
		t.Fatal(err)
	}
	for _, skin := range []string{"muse", "nano", "clean", "tide"} {
		h := map[string]string{"Cookie": "skin=" + skin}
		for _, p := range []string{"/u/alice", "/t/" + strconv.Itoa(t1.ID), "/b/" + open.Slug} {
			if _, page = e.do(guest, "GET", p, nil, h); !strings.Contains(page, src) {
				t.Fatalf("%s 的 %s 上应该是传的头像", skin, p)
			}
		}
		for _, c := range []*http.Client{guest, mod, admin} {
			for _, p := range []string{"/t/" + strconv.Itoa(t2.ID), "/b/secret"} {
				if _, page = e.do(c, "GET", p, nil, h); !strings.Contains(page, "匿名的帖子") || strings.Contains(page, src) {
					t.Fatalf("%s 的 %s 上露出了匿名的人的头像", skin, p)
				}
			}
		}
	}

	// 版主能去掉违规的，去完回到版务卡，记在管理日志里；普通人去不掉别人的。
	bob := regUser(t, e, "bob")
	res, _ = e.do(bob, "POST", "/u/alice/avatar/remove", url.Values{}, nil)
	expect(t, res, http.StatusForbidden)
	_, page = e.do(mod, "GET", "/u/alice", nil, nil)
	contains(t, "版务卡", page, `action="/u/alice/avatar/remove"`)
	res, _ = e.do(mod, "POST", "/u/alice/avatar/remove", url.Values{}, nil)
	expect(t, res, http.StatusSeeOther)
	if to := res.Header.Get("Location"); to != "/u/alice#ban" {
		t.Fatal(to)
	}
	if _, page = e.do(guest, "GET", "/u/alice", nil, nil); strings.Contains(page, "av-img") {
		t.Fatal("去掉以后应该换回字")
	}
	_, page = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "管理日志", page, "移除头像", "alice")

	mod2, _ := e.svc.UserByName(ctx, "mod")
	// 被禁言的不能换。
	if _, _, err := e.svc.Restrict(ctx, mod2, au.ID, forum.RestrictInput{Kind: user.BanKindMute, Duration: "1d"}); err != nil {
		t.Fatal(err)
	}
	res, _ = e.avatarPost(alice, "alice", pic)
	expect(t, res, http.StatusForbidden)
}

// 机器人的头像：管理员从 API 令牌页进去换。
func TestBotAvatar(t *testing.T) {
	e := newEnvArgs(t, "--base-url", "https://forum.example.com")
	admin := regUser(t, e, "站长")
	alice := regUser(t, e, "alice")
	_, page := e.do(admin, "POST", "/admin/api", url.Values{"name": {"纳米缪斯"}, "scope": {"post"}, "days": {"30"}, "as": {"own"}}, nil)
	link := "/u/" + url.PathEscape("纳米缪斯") + "/avatar"
	contains(t, "令牌列表", page, `href="`+link+`"`)
	_, page = e.do(admin, "GET", link, nil, nil)
	contains(t, "换头像页", page, "更换“纳米缪斯”的头像", `href="/admin/api#list"`)
	res, _ := e.do(alice, "GET", link, nil, nil)
	expect(t, res, http.StatusForbidden)
	pic := testPNG(t, 64, 64, color.RGBA{40, 90, 200, 255})
	res, _ = e.avatarPost(alice, "纳米缪斯", pic)
	expect(t, res, http.StatusForbidden)
	res, _ = e.avatarPost(admin, "纳米缪斯", pic)
	expect(t, res, http.StatusSeeOther)
	for _, p := range []string{"/admin/api", "/u/" + url.PathEscape("纳米缪斯")} {
		if _, page = e.do(admin, "GET", p, nil, nil); !avatarRe.MatchString(page) {
			t.Fatalf("%s 上应该是传的头像", p)
		}
	}
	_, page = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "管理日志", page, "更换头像", "纳米缪斯")
}
