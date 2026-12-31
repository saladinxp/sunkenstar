package web_test

import (
	"bytes"
	"context"
	"image/color"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/forum"
)

type emojiFile struct {
	name string
	data []byte
}

// emojiUpload 往表情包里传几张图，和后台页面上的表单一样（一个 files 字段选好几个文件）。
func (e *env) emojiUpload(c *http.Client, packID int, files ...emojiFile) (*http.Response, string) {
	e.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if len(files) == 0 {
		fw, _ := mw.CreateFormFile("files", "") // 没选文件时浏览器也发一段空的
		fw.Write(nil)
	}
	for _, f := range files {
		fw, _ := mw.CreateFormFile("files", f.name)
		fw.Write(f.data)
	}
	mw.Close()
	req, _ := http.NewRequest("POST", e.srv.URL+"/admin/emoji/packs/"+strconv.Itoa(packID)+"/upload", &body)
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

// 自定义表情和贴纸包：发帖框的表情按钮和面板、正文里的 :代码:（表情、大表情、贴纸、评论里的小图）、
// 后台建表情包、传图（文件名当代码、重名加 _2、传错的说明原因）、改代码、停用、改设置、删除，以及权限和英文界面。
func TestEmojiPages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := e.client(true) // 第一个注册的是管理员
	e.do(admin, "POST", "/register", url.Values{"username": {"admin"}, "email": {"admin@example.com"}, "password": {"password-1"}}, nil)
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-1"}}, nil)
	guest := e.client(false)
	noFollow := e.client(false)
	e.do(noFollow, "POST", "/login", url.Values{"login": {"admin"}, "password": {"password-1"}}, nil)
	boards, _ := e.svc.Boards(ctx)
	board := strconv.Itoa(boards[0].ID)

	// 发帖页、回帖框、编辑页都有"表情"（JS 跑起来才显示，点开才去取面板）；游客没有回帖框，也就没有。
	_, html := e.do(alice, "GET", "/new", nil, nil)
	contains(t, "发帖页的表情按钮", html, `<details class="emo-menu act-menu" data-emoji-menu data-emoji-target="#body" hidden>`,
		`hx-get="/emoji/picker" hx-trigger="toggle from:closest details once" hx-target="this"`)
	res, html := e.do(alice, "POST", "/new", url.Values{"board": {board}, "title": {"表情测试"}, "body": {"开张 :happy: 和 :HAPPY:，`:lol:` 不换，:nope: 也不换"}}, nil)
	expect(t, res, http.StatusOK)
	tp := res.Request.URL.Path
	tid := mustAtoi(t, strings.TrimPrefix(tp, "/t/"))
	contains(t, "回帖框的表情按钮", html, `data-emoji-target="#reply-body"`)
	contains(t, "正文里的表情", html,
		`<img class="emoji" src="/static/emoji/happy.svg" alt=":happy:" title=":happy:" width="64" height="64" loading="lazy" decoding="async">`,
		"<code>:lol:</code>", ":nope:")
	if strings.Count(html, `src="/static/emoji/happy.svg" alt=":happy:"`) != 2 {
		t.Fatal(":HAPPY: 不分大小写，也应该换成表情")
	}
	th, _ := e.svc.Thread(ctx, tid)
	posts, _ := e.svc.Posts(ctx, th, 1)
	_, html = e.do(alice, "GET", "/p/"+strconv.Itoa(posts[0].ID)+"/edit", nil, nil)
	contains(t, "编辑页的表情按钮", html, `data-emoji-target="#body"`)
	_, html = e.do(guest, "GET", tp, nil, nil)
	if strings.Contains(html, "data-emoji-menu") || !strings.Contains(html, `class="emoji"`) {
		t.Fatal("游客看得到表情，但没有表情按钮")
	}

	// 表情面板：内置的"小星"，提示里带名字；英文界面用英文名。
	res, html = e.do(alice, "GET", "/emoji/picker", nil, map[string]string{"HX-Request": "true"})
	expect(t, res, http.StatusOK)
	contains(t, "表情面板", html, `<div class="emo-picker" data-emoji-picker>`, `data-emo-tab="recent"`, `title="小星"`,
		`<button type="button" class="emo" data-emoji=":happy:" title="开心 :happy:">`, `data-emoji=":sink:" title="沉底 :sink:"`, "也可以直接在正文中输入代码",
		`title="纳米缪斯"`, `data-emoji=":muse_shh:"`)
	if strings.Contains(html, "<html") || strings.Count(html, "data-sticker") != len(forum.BuiltinMuseCodes) {
		t.Fatal("表情面板只是一块片段，小星是表情，纳米缪斯是贴纸")
	}
	_, html = e.do(guest, "GET", "/emoji/picker", nil, map[string]string{"Accept-Language": "en"})
	contains(t, "英文表情面板", html, `title="Little Star"`, `title="Sinking :sink:"`, "You can also type a code")

	// 只有表情的一段放大；评论里的表情是小图。
	alice0 := mustUser(t, e, "alice")
	if _, err := e.svc.Reply(ctx, alice0, tid, ":lol::love: :starry:", 0); err != nil {
		t.Fatal(err)
	}
	posts, _ = e.svc.Posts(ctx, th, 1)
	if !strings.Contains(posts[1].BodyHTML, `<p class="emoji-only"><img class="emoji" src="/static/emoji/lol.svg"`) {
		t.Fatalf("只有表情的段落应该放大：%s", posts[1].BodyHTML)
	}
	res, html = e.do(alice, "POST", "/p/"+strconv.Itoa(posts[1].ID)+"/comments", url.Values{"body": {"笑死 :lol:"}}, nil)
	expect(t, res, http.StatusOK)
	contains(t, "评论里的表情", html, `笑死 <img class="emoji" src="/static/emoji/lol.svg" alt=":lol:"`)

	// 后台：游客去登录，普通用户 403；管理员的目录里有"表情包"。
	res, _ = e.do(guest, "GET", "/admin/emoji", nil, nil)
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/login") {
		t.Fatalf("游客打开表情包后台应该去登录：%d %s", res.StatusCode, res.Header.Get("Location"))
	}
	res, _ = e.do(alice, "GET", "/admin/emoji", nil, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(alice, "POST", "/admin/emoji/packs", url.Values{"name": {"偷偷建"}}, nil)
	expect(t, res, http.StatusForbidden)
	_, html = e.do(admin, "GET", "/admin/front", nil, nil)
	contains(t, "同一类别的页列在一起", html, `<a href="/admin/emoji">`, `<a href="/admin/front" class="on" aria-current="page">`)
	res, html = e.do(admin, "GET", "/admin/emoji", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "表情包后台", html, `<a href="/admin/emoji" class="on" aria-current="page">`, `<a href="/admin" class=`, "小星", "内置", "16 张",
		`<code class="emo-tile-code">:happy:</code>`, `<span class="emo-tile-name">开心</span>`, `action="/admin/emoji/packs"`)
	if strings.Contains(html, "emo-del-menu") || strings.Contains(html, "emo-upload") || strings.Contains(html, "emo-tile-form") {
		t.Fatal("内置的表情包不能删、不能传图、不能改代码")
	}

	// 新建表情包：名字不对时留在原页面说原因；建好了跳到它那里。
	res, html = e.do(admin, "POST", "/admin/emoji/packs", url.Values{"name": {"  "}, "kind": {"sticker"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "表情包名字", html, "名字须为 1 到 30 个字", `value="sticker" checked`)
	res, _ = e.do(noFollow, "POST", "/admin/emoji/packs", url.Values{"name": {"猫猫贴纸"}, "kind": {"sticker"}}, nil)
	packs, _ := e.svc.EmojiPacks(ctx, true)
	if len(packs) != 3 || packs[2].Pack.Name != "猫猫贴纸" || !packs[2].Sticker() {
		t.Fatalf("应该建好了一个贴纸包：%+v", packs)
	}
	pid := packs[2].Pack.ID
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/admin/emoji#pack-"+strconv.Itoa(pid) {
		t.Fatalf("建好以后应该跳到这个表情包：%d %s", res.StatusCode, res.Header.Get("Location"))
	}

	// 传图：文件名就是代码，重了加 _2；不是图片的说明原因，传好的照样留着。
	pic := testPNG(t, 48, 40, color.RGBA{220, 160, 40, 255})
	res, html = e.emojiUpload(admin, pid, emojiFile{"doge.png", pic}, emojiFile{"Doge.PNG", pic}, emojiFile{"bad.txt", []byte("not an image")})
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "传图结果", html, "已上传 2 张：:doge: :doge_2:", "上传失败：bad.txt（", `value="doge_2"`)
	packs, _ = e.svc.EmojiPacks(ctx, true)
	if n := len(packs[2].Emojis); n != 2 || packs[2].Emojis[0].Width != 48 || packs[2].Emojis[0].Height != 40 ||
		!strings.HasPrefix(packs[2].Emojis[0].Image, "/uploads/") {
		t.Fatalf("应该有两张图，记着宽高：%+v", packs[2].Emojis)
	}
	doge2 := packs[2].Emojis[1]
	// 中间一张太大：说明原因，后面的照样传上去。
	big := append(slices.Clone(pic), make([]byte, 11<<20)...)
	res, html = e.emojiUpload(admin, pid, emojiFile{"big.png", big}, emojiFile{"after.png", pic})
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "一张太大", html, "上传失败：big.png（", "已上传 1 张：:after:")
	res, _ = e.emojiUpload(noFollow, pid, emojiFile{"猫 猫.gif", pic})
	if want := "/admin/emoji?pack=" + strconv.Itoa(pid) + "&added=1#pack-" + strconv.Itoa(pid); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != want {
		t.Fatalf("全都传好了应该跳回去：%d %s", res.StatusCode, res.Header.Get("Location"))
	}
	_, html = e.do(admin, "GET", "/admin/emoji?pack="+strconv.Itoa(pid)+"&added=1", nil, nil)
	contains(t, "传好以后", html, "已上传 1 张。", `value="猫_猫"`, "4 张")
	res, html = e.emojiUpload(admin, pid)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "没选文件", html, "请先选择图片。")
	res, _ = e.emojiUpload(admin, packs[0].Pack.ID, emojiFile{"x.png", pic})
	expect(t, res, http.StatusForbidden)
	res, _ = e.emojiUpload(alice, pid, emojiFile{"x.png", pic})
	expect(t, res, http.StatusForbidden)

	// 改代码：被占了、格式不对都说原因；冒号和大写会被去掉、转小写。内置的不能改。
	item := "/admin/emoji/items/" + strconv.Itoa(doge2.ID)
	res, html = e.do(admin, "POST", item+"/rename", url.Values{"code": {"happy"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "代码被占了", html, "未能改为 :happy:，该代码已被其他表情使用")
	res, html = e.do(admin, "POST", item+"/rename", url.Values{"code": {"wow dog"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "代码格式", html, "代码只能使用字母、数字和下划线")
	res, _ = e.do(noFollow, "POST", item+"/rename", url.Values{"code": {":CoolDog:"}}, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/admin/emoji#emoji-"+strconv.Itoa(doge2.ID) {
		t.Fatalf("改好了应该跳回那张图：%d %s", res.StatusCode, res.Header.Get("Location"))
	}
	res, _ = e.do(admin, "POST", "/admin/emoji/items/"+strconv.Itoa(packs[0].Emojis[0].ID)+"/rename", url.Values{"code": {"smile"}}, nil)
	expect(t, res, http.StatusForbidden)

	// 面板里多了贴纸那一页；贴纸在正文里是大图，在评论里是小图。
	_, html = e.do(alice, "GET", "/emoji/picker", nil, nil)
	contains(t, "面板里的贴纸", html, `title="猫猫贴纸"`, `class="emo-pane emo-pane-sticker"`, `data-emoji=":cooldog:" data-sticker title=":cooldog:"`)
	res, html = e.do(alice, "POST", tp+"/reply", url.Values{"body": {"收到\n\n:cooldog:"}}, nil)
	expect(t, res, http.StatusOK)
	contains(t, "正文里的贴纸", html, `<img class="sticker" src="/uploads/`, `alt=":cooldog:" title=":cooldog:" width="48" height="40"`)
	posts, _ = e.svc.Posts(ctx, th, 1)
	cs, err := e.svc.AddComment(ctx, alice0, posts[2].ID, "这个 :cooldog: 好", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cs.BodyHTML, `这个 <img class="emoji" src="/uploads/`) {
		t.Fatalf("评论里的贴纸应该是小图：%s", cs.BodyHTML)
	}

	// 停用：面板里没有了，新写的不认了，已经发出去的不变；后台标着"停用了"。再启用回来。
	pack := "/admin/emoji/packs/" + strconv.Itoa(pid)
	res, _ = e.do(noFollow, "POST", pack+"/toggle", url.Values{"enabled": {"0"}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(alice, "GET", "/emoji/picker", nil, nil)
	if strings.Contains(html, "猫猫贴纸") || strings.Contains(html, "cooldog") {
		t.Fatal("停用的表情包不该出现在面板里")
	}
	r2, err := e.svc.Reply(ctx, alice0, tid, "再来 :cooldog:", 0)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(r2.BodyHTML, "<img") || !strings.Contains(r2.BodyHTML, ":cooldog:") {
		t.Fatalf("停用以后 :cooldog: 应该是文字：%s", r2.BodyHTML)
	}
	_, html = e.do(admin, "GET", "/admin/emoji", nil, nil)
	contains(t, "停用的表情包", html, `class="card emo-pack emo-pack-off"`, "已停用", `name="enabled" value="1"`)
	e.do(admin, "POST", pack+"/toggle", url.Values{"enabled": {"1"}}, nil)

	// 改设置：名字不对时展开设置说原因；内置的只能改顺序。
	res, html = e.do(admin, "POST", pack, url.Values{"name": {strings.Repeat("长", 31)}, "kind": {"sticker"}, "position": {"5"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "设置出错", html, `<details class="emo-set" open>`, "名字须为 1 到 30 个字")
	e.do(admin, "POST", pack, url.Values{"name": {"喵喵"}, "kind": {"emoji"}, "position": {"-1"}}, nil)
	e.do(admin, "POST", "/admin/emoji/packs/"+strconv.Itoa(packs[0].Pack.ID), url.Values{"name": {"改不了"}, "kind": {"sticker"}, "position": {"3"}}, nil)
	packs, _ = e.svc.EmojiPacks(ctx, true)
	if packs[0].Pack.Name != "喵喵" || packs[0].Sticker() || packs[2].Pack.Builtin != forum.BuiltinStar ||
		packs[2].Pack.Name != "Little Star" || packs[2].Sticker() || packs[2].Pack.Position != 3 {
		t.Fatalf("自己建的改了名字、类型和顺序；内置的只改了顺序：%+v / %+v", packs[0].Pack, packs[2].Pack)
	}

	// 删一张、删整个表情包；内置的不能删。已经发出去的帖子里的图还在。
	res, _ = e.do(noFollow, "POST", item+"/delete", nil, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/admin/emoji#pack-"+strconv.Itoa(pid) {
		t.Fatalf("删了一张应该跳回表情包：%d %s", res.StatusCode, res.Header.Get("Location"))
	}
	res, _ = e.do(alice, "POST", pack+"/delete", nil, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(admin, "POST", "/admin/emoji/packs/"+strconv.Itoa(packs[1].Pack.ID)+"/delete", nil, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(noFollow, "POST", pack+"/delete", nil, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/admin/emoji" {
		t.Fatalf("删了表情包应该回表情包后台：%d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if packs, _ = e.svc.EmojiPacks(ctx, true); len(packs) != 2 {
		t.Fatalf("应该只剩内置的表情包：%d", len(packs))
	}
	_, html = e.do(guest, "GET", tp, nil, nil)
	contains(t, "删了以后的帖子", html, `<img class="sticker" src="/uploads/`)

	// 英文后台。
	_, html = e.do(admin, "GET", "/admin/emoji", nil, map[string]string{"Accept-Language": "en"})
	contains(t, "英文表情包后台", html, "<h1 class=\"form-title\">Emoji</h1>", "Little Star", "Built-in", "16 images", "New pack")
}
