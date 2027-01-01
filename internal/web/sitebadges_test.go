package web_test

import (
	"bytes"
	"context"
	"image/color"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/forum"
)

// badgeForm 提交做勋章、改勋章的表单。image 是空的时和浏览器一样发一段空文件。
func (e *env) badgeForm(c *http.Client, path string, vals map[string]string, image []byte) (*http.Response, string) {
	e.t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for k, v := range vals {
		_ = mw.WriteField(k, v)
	}
	name := "badge.png"
	if image == nil {
		name = ""
	}
	fw, _ := mw.CreateFormFile("image", name)
	_, _ = fw.Write(image)
	_ = mw.Close()
	req, _ := http.NewRequest("POST", e.srv.URL+path, &b)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	res, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res, string(body)
}

// 站长自己做勋章：后台做、发、改、传图、收回、删，勋章墙多一组"本站"，楼层头部也有，对方铃铛会亮，管理日志里有。
func TestSiteBadgePages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := regUser(t, e, "站长")
	alice := regUser(t, e, "alice")
	regUser(t, e, "阿猫咪")
	boards, _ := e.svc.Boards(ctx)
	res, _ := e.do(alice, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {"开张"}, "body": {"一楼"}}, nil)
	thread := res.Header.Get("Location")

	// 只有管理员进得来，也只有他能提交。
	for _, path := range []string{"/admin/badges", "/admin/badges/1", "/admin/badges/1/give", "/admin/badges/1/take", "/admin/badges/1/delete"} {
		res, _ := e.do(alice, "POST", path, url.Values{"to": {"alice"}}, nil)
		expect(t, res, http.StatusForbidden)
	}
	res, html := e.do(admin, "GET", "/admin/badges", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "还没有时，做新的表单是打开的", html, `id="new-badge"`, "还没有自己的勋章", "论坛自带 17 枚勋章", `value="anchor"`, `title="船锚"`)
	_, html = e.do(alice, "GET", "/u/alice?tab=badges", nil, nil)
	contains(t, "没做过时", html, "共 17 枚")
	lacksText(t, "没做过时没有本站那一组", html, "本站</h2>")

	// 做一枚。名字没填时原样留着填的。
	res, html = e.badgeForm(admin, "/admin/badges", map[string]string{"name": "", "about": "提过有用的意见", "tier": "silver", "glyph": "bug"}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "没填名字", html, "请为勋章命名。", `value="提过有用的意见"`, `value="silver" checked`, `value="bug" checked`)
	res, _ = e.badgeForm(admin, "/admin/badges", map[string]string{"name": "内测功臣", "about": "提过有用的意见", "tier": "silver", "glyph": "rocket"}, nil)
	expect(t, res, http.StatusSeeOther)
	bs, _ := e.svc.SiteBadges(ctx)
	if len(bs) != 1 || bs[0].Name != "内测功臣" || bs[0].Tier != forum.TierSilver {
		t.Fatalf("做出来的：%+v", bs)
	}
	id := strconv.Itoa(bs[0].Site)
	goesTo(t, "做好以后跳回来", res, "/admin/badges?at="+id+"&done=new")
	_, html = e.do(admin, "GET", res.Header.Get("Location"), nil, nil)
	contains(t, "做好以后", html, "已创建。填写用户名后即可发放。", `id="badge-`+id+`"`, "内测功臣")
	lacksText(t, "有了以后先看宝箱", html, `id="new-badge"`, "还没有自己的勋章")
	_, html = e.do(admin, "GET", "/admin/badges?new=1", nil, nil)
	contains(t, "再做一枚", html, `id="new-badge"`, `name="name"`, `href="/admin/badges"`)
	_, html = e.do(admin, "GET", "/admin/badges?open="+id+"&edit=1", nil, nil)
	contains(t, "改一枚", html, `id="badge-`+id+`"`, `value="内测功臣"`, `value="silver" checked`, `value="rocket" checked`, `href="/admin/badges?open=`+id+`"`)
	lacksText(t, "改的时候没有发放", html, `/give"`)
	_, html = e.do(admin, "GET", "/admin/badges?open=999", nil, nil)
	contains(t, "没有这一枚时是第一枚", html, `id="badge-`+id+`"`)

	// 从 alice 的主页过来，名字已经填好；发给她。
	_, html = e.do(admin, "GET", "/u/alice", nil, nil)
	contains(t, "主页版务里能去发勋章", html, `href="/admin/badges?to=alice"`)
	_, html = e.do(admin, "GET", "/admin/badges?to=alice", nil, nil)
	contains(t, "名字填好了", html, `name="to" type="text" value="alice"`)
	res, html = e.do(admin, "POST", "/admin/badges/"+id+"/give", url.Values{"to": {"alice <b>没有</b>"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "有不对的名字", html, "未找到：&lt;b&gt;没有&lt;/b&gt;。勋章均未发放", `value="alice &lt;b&gt;没有&lt;/b&gt;"`)
	res, _ = e.do(admin, "POST", "/admin/badges/"+id+"/give", url.Values{"to": {"alice 阿猫咪"}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(admin, "GET", res.Header.Get("Location"), nil, nil)
	contains(t, "发好以后", html, "已发放给 2 人", "2 人获得", `aria-label="从 alice 处收回"`)
	res, _ = e.do(admin, "POST", "/admin/badges/"+id+"/give", url.Values{"to": {"alice"}}, nil)
	_, html = e.do(admin, "GET", res.Header.Get("Location"), nil, nil)
	contains(t, "已经有了", html, "这些用户均已拥有此勋章。")

	// alice：勋章墙最上面一组"本站"，楼层头部有，通知页有新勋章。
	_, html = e.do(alice, "GET", "/notifications", nil, nil)
	contains(t, "新勋章", html, "内测功臣", "提过有用的意见")
	_, html = e.do(e.client(false), "GET", "/u/alice?tab=badges", nil, nil)
	contains(t, "勋章墙", html, "已获得 3 枚，共 18 枚", "本站", "内测功臣", "2 人获得")
	if i, j := strings.Index(html, "内测功臣"), strings.Index(html, `<li class="bw-item">`); i < 0 || j < 0 || strings.Index(html[j:], "内测功臣") > 1500 {
		t.Fatal("本站的那一组应该在最上面")
	}
	_, html = e.do(e.client(false), "GET", thread, nil, nil)
	contains(t, "楼层头部", html, `title="元老 · 内测功臣"`)

	// 改：传一张图，成色改成金的。大家看到的跟着变。
	res, html = e.badgeForm(admin, "/admin/badges/"+id, map[string]string{"name": "大功臣", "tier": "gold", "glyph": "rocket"}, []byte("这不是图片"))
	expect(t, res, http.StatusUnsupportedMediaType)
	contains(t, "传的不是图片", html, `value="大功臣"`)
	res, _ = e.badgeForm(admin, "/admin/badges/"+id, map[string]string{"name": "大功臣", "tier": "gold", "glyph": "rocket"}, testPNG(t, 300, 200, color.RGBA{200, 80, 120, 255}))
	expect(t, res, http.StatusSeeOther)
	bs, _ = e.svc.SiteBadges(ctx)
	if !strings.HasPrefix(bs[0].Image, "/uploads/") {
		t.Fatalf("图存进去了：%+v", bs[0])
	}
	_, html = e.do(e.client(false), "GET", thread, nil, nil)
	contains(t, "楼层头部换成图", html, `title="大功臣 · 元老"`, `<img class="md md-gold md-sm md-img" src="`+bs[0].Image+`"`)
	_, html = e.do(alice, "GET", "/u/alice?tab=badges", nil, nil)
	contains(t, "没写怎么拿到", html, "由管理员向用户发放。")
	// 不选新图、不勾去掉，图还在；勾了就换回图案。
	e.badgeForm(admin, "/admin/badges/"+id, map[string]string{"name": "大功臣", "tier": "gold", "glyph": "gem"}, nil)
	if now, _ := e.svc.SiteBadges(ctx); now[0].Image != bs[0].Image || now[0].Glyph != "gem" {
		t.Fatalf("只改图案时图不该丢：%+v", now[0])
	}
	e.badgeForm(admin, "/admin/badges/"+id, map[string]string{"name": "大功臣", "tier": "gold", "glyph": "gem", "image_off": "1"}, nil)
	if now, _ := e.svc.SiteBadges(ctx); now[0].Image != "" {
		t.Fatalf("去掉图：%+v", now[0])
	}
	res, _ = e.badgeForm(admin, "/admin/badges/999", map[string]string{"name": "大功臣", "tier": "gold"}, nil)
	expect(t, res, http.StatusNotFound)

	// 收回、删，管理日志里都有。
	u, _ := e.svc.UserByName(ctx, "alice")
	res, _ = e.do(admin, "POST", "/admin/badges/"+id+"/take", url.Values{"user": {strconv.Itoa(u.ID)}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(admin, "GET", res.Header.Get("Location"), nil, nil)
	contains(t, "收回以后", html, "已收回。", "1 人获得")
	_, html = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "管理日志", html, "发放勋章", "收回勋章", "大功臣")
	res, _ = e.do(admin, "POST", "/admin/badges/"+id+"/delete", nil, nil)
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(admin, "GET", res.Header.Get("Location"), nil, nil)
	contains(t, "删掉以后", html, "已删除。")
	lacksText(t, "删掉以后", html, "大功臣")

	// 英文界面
	e.do(admin, "GET", "/lang/en", nil, nil)
	_, html = e.do(admin, "GET", "/admin/badges", nil, nil)
	contains(t, "英文", html, "No badges of your own yet", "Gold and silver show next to names in threads.")
}
