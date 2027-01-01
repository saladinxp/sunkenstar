package web_test

import (
	"context"
	"image/color"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

// vipBoard 打开会员插件，把"闲聊灌水"改成会员版块。
func vipBoard(t *testing.T, e *env, admin *http.Client) *ent.Board {
	t.Helper()
	res, _ := e.do(admin, "POST", "/admin/plugins/vip/toggle", url.Values{"on": {"1"}}, nil)
	expect(t, res, 303)
	b := boardBySlug(t, e, "chat")
	res, body := e.do(admin, "POST", "/admin/boards/"+strconv.Itoa(b.ID), url.Values{"name": {b.Name}, "color": {b.Color}, "position": {"10"},
		"view_access": {"vip"}, "thread_access": {"all"}, "reply_access": {"all"}, "min_level": {"0"}, "min_days": {"0"}}, nil)
	if res.StatusCode != 303 {
		t.Fatalf("设成会员版块：%d %s", res.StatusCode, body)
	}
	return boardBySlug(t, e, "chat")
}

func giveVIP(t *testing.T, e *env, name string, days int) {
	t.Helper()
	if _, err := e.svc.GiveVIP(context.Background(), mustUser(t, e, "站长"), mustUser(t, e, name), days); err != nil {
		t.Fatal(err)
	}
}

// 后台和会员页：设名字、给、收、上架，入口跟着开关走。
func TestVIPPages(t *testing.T) {
	e := newEnv(t)
	admin, cat, guest := regUser(t, e, "站长"), regUser(t, e, "阿猫"), e.client(false)

	// 默认关着：没有入口，也没有这一页；版块里没有这一项，接口也设不了。
	for _, c := range []*http.Client{admin, cat, guest} {
		res, _ := e.do(c, "GET", "/vip", nil, nil)
		expect(t, res, 404)
	}
	_, html := e.do(cat, "GET", "/", nil, nil)
	notContains(t, "关着时没有入口", html, `href="/vip"`)
	b := boardBySlug(t, e, "chat")
	bp := "/admin/boards/" + strconv.Itoa(b.ID)
	form := url.Values{"name": {b.Name}, "color": {b.Color}, "position": {"10"}, "view_access": {"vip"}, "thread_access": {"all"}, "reply_access": {"all"}, "min_level": {"0"}, "min_days": {"0"}}
	_, html = e.do(admin, "GET", bp, nil, nil)
	notContains(t, "关着时版块里没有这一项", html, `value="vip"`)
	res, html := e.do(admin, "POST", bp, form, nil)
	expect(t, res, 422)
	contains(t, "关着时设不了", html, "请先在“官方插件”中开启“会员”")

	// 后台：别人进不来；关着也能先设好。
	const page = "/admin/plugins/vip"
	for _, do := range []struct{ method, path string }{{"GET", page}, {"POST", page}, {"POST", page + "/give"}, {"POST", page + "/take"}} {
		res, _ := e.do(cat, do.method, do.path, url.Values{"to": {"阿猫"}, "days": {"9"}, "name": {"x"}}, nil)
		expect(t, res, 403)
	}
	_, html = e.do(admin, "GET", "/admin/plugins", nil, nil)
	contains(t, "官方插件", html, `href="`+page+`"`, "设置仅会员可见的版块")
	_, html = e.do(admin, "GET", page+"?to="+url.QueryEscape("阿猫"), nil, nil)
	contains(t, "后台", html, "商城当前已关闭", "暂无会员", `value="阿猫"`, "暂无。请在“版块”中新建或修改一个")
	notContains(t, "没有会员版块、也没有会员时不多说", html, "已开通的在到期前仍然有效")

	res, html = e.do(admin, "POST", page, url.Values{"name": {strings.Repeat("长", 11)}, "about": {"<b>说明</b>"}}, nil)
	expect(t, res, 422)
	contains(t, "名字太长", html, "最多 10 个字", "&lt;b&gt;说明&lt;/b&gt;")
	res, _ = e.do(admin, "POST", page, url.Values{"name": {"星友"}, "about": {"<b>找站长买</b>"}}, nil)
	expect(t, res, 303)
	_, html = e.do(admin, "GET", strings.TrimSuffix(res.Header.Get("Location"), "#set"), nil, nil)
	contains(t, "存好了", html, `value="星友"`, "已保存，立即生效")
	notContains(t, "提示是一句话，不是代号", html, "settings.saved", "rules.saved")

	res, html = e.do(admin, "POST", page+"/give", url.Values{"to": {"没这个人"}, "days": {"30"}}, nil)
	expect(t, res, 422)
	contains(t, "没这个人", html, "该用户不存在", `value="没这个人"`)
	res, html = e.do(admin, "POST", page+"/give", url.Values{"to": {"阿猫"}, "days": {"0"}}, nil)
	expect(t, res, 422)
	contains(t, "天数不对", html, "请填写 1 到 36500 的整数")
	res, html = e.do(admin, "POST", page+"/give", url.Values{"to": {"阿猫"}, "days": {"other"}, "other": {"45天"}}, nil)
	expect(t, res, 422)
	contains(t, "自己填的不是数", html, "请填写 1 到 36500 的整数", `value="45天"`, `value="other" checked`)

	b = vipBoard(t, e, admin)
	_, html = e.do(admin, "GET", bp, nil, nil)
	contains(t, "版块的权限", html, `value="vip" selected`, "仅星友")

	// 会员页：还没开通、没有能换的。
	res, html = e.do(cat, "GET", "/vip", nil, nil)
	expect(t, res, 200)
	contains(t, "会员页", html, `class="card vp-sea is-none"`, "有效期从开通当天算起", `href="#about"`, "星友", "你尚未开通星友。", "闲聊灌水", "&lt;b&gt;找站长买&lt;/b&gt;", "当前无法自行兑换")
	_, html = e.do(guest, "GET", "/vip", nil, nil)
	contains(t, "游客看会员页", html, "登录后可以查看到期时间", "/login?next=%2Fvip")
	for _, skin := range []string{"muse", "nano", "clean", "tide"} {
		e.wear(cat, skin)
		_, html = e.do(cat, "GET", "/", nil, nil)
		contains(t, skin+" 的入口", html, `href="/vip"`)
	}

	// 手动开通、通知、标志、个人主页。
	res, _ = e.do(admin, "POST", page+"/give", url.Values{"to": {" 阿猫 "}, "days": {"30"}}, nil)
	expect(t, res, 303)
	_, html = e.do(admin, "GET", strings.TrimSuffix(res.Header.Get("Location"), "#list"), nil, nil)
	contains(t, "名单", html, "已为 阿猫 开通，到期：", "<dd>1</dd>", "<b>30</b> 天", "收回 阿猫 的会员？")
	_, html = e.do(cat, "GET", "/notifications", nil, nil)
	contains(t, "通知", html, "星友已开通，")
	_, html = e.do(cat, "GET", "/notifications", nil, nil)
	notContains(t, "看过一次就没了", html, "星友已开通")
	_, html = e.do(cat, "GET", "/vip", nil, nil)
	contains(t, "会员页写到什么时候", html, "有效期至 20", " 到期</span>", `<b>30</b> 天`, `class="card vp-sea is-on"`, "续期")
	_, html = e.do(guest, "GET", "/u/"+url.PathEscape("阿猫"), nil, nil)
	contains(t, "名字旁边的标志", html, `class="vip-tag"`)
	notContains(t, "什么时候到期不给别人看", html, "到期")
	_, html = e.do(admin, "GET", "/u/"+url.PathEscape("阿猫"), nil, nil)
	contains(t, "管理员看得到", html, "到期：", "/admin/plugins/vip?to=")

	// 商城里上架、换。
	res, _ = e.do(admin, "POST", "/admin/plugins/shop/toggle", url.Values{"on": {"1"}}, nil)
	expect(t, res, 303)
	res, html = e.do(admin, "POST", "/admin/plugins/shop/items", url.Values{"kind": {"vip"}, "name": {"一个月"}, "price": {"20"}, "days": {"0"}, "stock": {""}}, nil)
	expect(t, res, 422)
	contains(t, "上架时天数不对", html, "请填写 1 到 3650 的整数")
	res, _ = e.do(admin, "POST", "/admin/plugins/shop/items", url.Values{"kind": {"vip"}, "name": {"一个月"}, "price": {"20"}, "days": {"30"}, "stock": {""}}, nil)
	expect(t, res, 303)
	_, html = e.do(admin, "GET", page, nil, nil)
	contains(t, "后台写着卖什么", html, "一个月 20 星砂")
	u := mustUser(t, e, "阿猫")
	if err := e.db.User.UpdateOneID(u.ID).SetCoins(50).Exec(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, html = e.do(guest, "GET", "/vip", nil, nil)
	contains(t, "游客登录以后回会员页", html, "一个月", "<b>30</b> 天", `class="btn btn-primary btn-sm" href="/login?next=%2Fvip"`)
	_, html = e.do(cat, "GET", "/vip", nil, nil)
	contains(t, "会员页上能换", html, "一个月", "续期自动顺延", "你有 50 星砂")
	key := shopKeyRe.FindStringSubmatch(html)
	act := regexp.MustCompile(`action="(/shop/[^"]+)"`).FindStringSubmatch(html)
	if key == nil || act == nil {
		t.Fatal("没有换的表单")
	}
	res, _ = e.do(cat, "POST", act[1], url.Values{"key": {key[1]}}, nil)
	expect(t, res, 303)
	_, html = e.do(cat, "GET", res.Header.Get("Location"), nil, nil)
	contains(t, "换到了", html, "兑换成功，星友已开通 30 天")
	if left := time.Until(*mustUser(t, e, "阿猫").VipUntil); left < 59*24*time.Hour || left > 60*24*time.Hour {
		t.Fatalf("换了以后还有 %v", left)
	}

	// 收回：连点两次也没事。
	for range 2 {
		res, _ = e.do(admin, "POST", page+"/take", url.Values{"to": {"阿猫"}}, nil)
		expect(t, res, 303)
	}
	_, html = e.do(cat, "GET", "/notifications", nil, nil)
	contains(t, "收回的通知", html, "管理员已收回你的星友。")
	_, html = e.do(guest, "GET", "/u/"+url.PathEscape("阿猫"), nil, nil)
	notContains(t, "收回以后没有标志", html, `class="vip-tag"`)
	_, html = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "管理日志", html, "开通会员", "收回会员", "30 天")

	// 一直有效。
	giveVIP(t, e, "阿猫", forum.MaxVIPDays)
	_, html = e.do(cat, "GET", "/vip", nil, nil)
	contains(t, "一直有效", html, "你已开通，永久有效。", `class="card vp-sea is-long"`)
	notContains(t, "一直有效的不用续期", html, `class="btn vp-go"`, `class="vp-at`, `<details class="sh-buy"`)
	contains(t, "能换的那几件写着不用换", html, `<span class="fr-lock">永久有效</span>`)

	// 关掉：入口没了，商城里也没了；后台说清楚。
	res, _ = e.do(admin, "POST", "/admin/plugins/vip/toggle", url.Values{"on": {"0"}}, nil)
	expect(t, res, 303)
	res, _ = e.do(cat, "GET", "/vip", nil, nil)
	expect(t, res, 404)
	_, html = e.do(cat, "GET", "/shop", nil, nil)
	notContains(t, "关掉以后商城里没有", html, "一个月")
	_, html = e.do(admin, "GET", "/admin/plugins/shop", nil, nil)
	contains(t, "后台标着换不了", html, "“会员”插件未开启，无法兑换")
	_, html = e.do(admin, "GET", page, nil, nil)
	contains(t, "关着的后台", html, "已开通的在到期前仍然有效")
	_, html = e.do(admin, "GET", bp, nil, nil)
	contains(t, "本来就是的版块还选着", html, `value="vip" selected`)

	// 英文。
	e.do(cat, "GET", "/lang/en", nil, nil)
	if err := e.svc.SetVIPSettings(context.Background(), mustUser(t, e, "站长"), forum.VIPSettings{}); err != nil {
		t.Fatal(err)
	}
	_, html = e.do(cat, "GET", "/b/chat", nil, nil)
	contains(t, "英文", html, "Premium only")
}

var (
	picRe  = regexp.MustCompile(`src="(/p/\d+/img/[0-9a-f]+)"`)
	tpicRe = regexp.MustCompile(`src="(/t/\d+/img/[0-9a-f]+)"`)
)

// 会员版块：不是会员的看得到标题，点进去是"会员才能看"，内容、作者和图一样都不给；会员的页面上也没有图原来的地址。
func TestVIPGate(t *testing.T) {
	e := newEnvArgs(t, "--base-url", "http://forum.test")
	ctx := context.Background()
	admin, alice, bob, guest := regUser(t, e, "站长"), regUser(t, e, "alice"), regUser(t, e, "bobby"), e.client(false)
	b := vipBoard(t, e, admin)
	giveVIP(t, e, "alice", 30)
	raw := testPNG(t, 1200, 900, color.RGBA{220, 30, 30, 255})
	res, up := e.upload(alice, "a.png", raw)
	expect(t, res, 200)
	res, up2 := e.upload(alice, "b.png", testPNG(t, 600, 900, color.RGBA{30, 200, 30, 255}))
	expect(t, res, 200)

	body := "暗号正文\n\n![图](" + up.URL + ")\n\n![带域名的](http://forum.test" + up2.URL + ")\n\n[原图](" + up.URL + ")"
	res, _ = e.do(alice, "POST", "/new", url.Values{"board": {strconv.Itoa(b.ID)}, "title": {"暗号标题"}, "body": {body}}, nil)
	expect(t, res, 303)
	tp := res.Header.Get("Location")
	id, _ := strconv.Atoi(strings.TrimPrefix(tp, "/t/"))
	th := waitThread(t, e, id, thumbMade)
	p, err := e.svc.Reply(ctx, mustUser(t, e, "站长"), id, "暗号回帖 ![]("+up2.URL+")", 0)
	if err != nil {
		t.Fatal(err)
	}
	pp := "/p/" + strconv.Itoa(p.ID)
	secret := []string{"暗号正文", "暗号回帖", up.URL, up2.URL, th.ImageThumb, "/uploads/20"}

	// ---- 会员 ----
	res, html := e.do(alice, "GET", tp, nil, nil)
	expect(t, res, 200)
	contains(t, "会员的帖子页", html, "暗号正文", "暗号回帖", `content="noindex`, "会员可见")
	notContains(t, "会员的帖子页上没有图原来的地址", html, "/uploads/20")
	pics := picRe.FindAllStringSubmatch(html, -1)
	if len(pics) != 3 {
		t.Fatalf("帖子页上有 %d 张图：%v", len(pics), pics)
	}
	res, got := e.do(alice, "GET", pics[0][1], nil, nil)
	expect(t, res, 200)
	_, orig := e.do(alice, "GET", up.URL, nil, nil)
	if got != orig || !strings.HasPrefix(res.Header.Get("Content-Type"), "image/") || res.Header.Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("图：%d 字节，%v", len(got), res.Header)
	}
	tag := res.Header.Get("ETag")
	if tag == "" || strings.Contains(up.URL, strings.Trim(tag, `"`)) {
		t.Fatalf("ETag 不能露出原来的哈希：%s", tag)
	}
	res, _ = e.do(alice, "GET", pics[0][1], nil, map[string]string{"If-None-Match": tag})
	expect(t, res, 304)
	res, _ = e.do(alice, "GET", pics[1][1], nil, nil) // 带域名的那张
	expect(t, res, 200)
	res, _ = e.do(alice, "GET", pp+"/img/"+strings.TrimPrefix(pics[0][1], pics[0][1][:strings.LastIndex(pics[0][1], "/")+1]), nil, nil)
	expect(t, res, 404) // 别的楼层里没有这张
	res, _ = e.do(alice, "GET", pp+"/img/zzz", nil, nil)
	expect(t, res, 404)
	var cover string
	for _, skin := range []string{"muse", "nano", "clean", "tide"} {
		e.wear(alice, skin)
		for _, path := range []string{"/", "/b/chat", tp, "/search?q=" + url.QueryEscape("暗号"), "/u/alice"} {
			res, html := e.do(alice, "GET", path, nil, nil)
			expect(t, res, 200)
			notContains(t, skin+" 的 "+path, html, "/uploads/20")
			if m := tpicRe.FindStringSubmatch(html); m != nil {
				cover = m[1]
			}
		}
	}
	if cover == "" {
		t.Fatal("会员的列表上没有缩略图")
	}
	res, got = e.do(alice, "GET", cover, nil, nil)
	expect(t, res, 200)
	if !strings.HasPrefix(got, "\xff\xd8") {
		t.Fatal("缩略图不是 JPEG")
	}

	// ---- 不是会员 ----
	for who, c := range map[string]*http.Client{"游客": guest, "bobby": bob} {
		for _, path := range []string{tp, tp + "?page=1", pp + "/comments", tp + "/poll"} {
			res, html := e.do(c, "GET", path, nil, nil)
			expect(t, res, 403)
			contains(t, who+" 打开 "+path, html, "仅会员可查看", "暗号标题", `content="noindex`, `href="/vip"`)
			notContains(t, who+" 打开 "+path, html, append(secret, "alice")...)
			if cc := res.Header.Get("Cache-Control"); !strings.Contains(cc, "no-store") {
				t.Errorf("门那一页不能存：%q", cc)
			}
		}
		for _, skin := range []string{"muse", "nano", "clean", "tide"} {
			e.wear(c, skin)
			for _, q := range []string{"", "?sort=active", "?sort=featured", "?page=1"} {
				res, html := e.do(c, "GET", "/b/chat"+q, nil, nil)
				expect(t, res, 200)
				notContains(t, who+" 看版块 "+skin+q, html, append(secret, "/img/", "/b/chat/feed.xml")...)
				if q != "?sort=featured" {
					contains(t, who+" 看版块 "+skin+q, html, "暗号标题", "这里的帖子仅会员可以打开")
				}
			}
			for _, path := range []string{"/", "/?sort=new", "/top", "/search?q=" + url.QueryEscape("暗号"), "/u/alice", "/feed.xml", "/sitemap.xml"} {
				_, html := e.do(c, "GET", path, nil, nil)
				notContains(t, who+" 看 "+path, html, append(secret, "暗号标题", tp+`"`)...)
			}
		}
		for _, path := range []string{pics[0][1], pics[2][1], cover} {
			res, got := e.do(c, "GET", path, nil, map[string]string{"If-None-Match": tag})
			expect(t, res, 403)
			if len(got) > 100 || !strings.Contains(res.Header.Get("Cache-Control"), "no-store") {
				t.Fatalf("%s 取图：%q %v", who, got, res.Header)
			}
		}
		for _, path := range []string{tp + "/feed.xml", "/b/chat/feed.xml"} {
			res, html := e.do(c, "GET", path, nil, nil)
			expect(t, res, 404)
			notContains(t, "订阅", html, "暗号")
		}
		res, html := e.do(c, "GET", tp+"/new?after=0", nil, map[string]string{"HX-Request": "true"})
		notContains(t, "HTMX", html, secret...)
		if res.StatusCode == 200 {
			t.Errorf("%s 用 HTMX 取新回复：%d", who, res.StatusCode)
		}
		if l := e.live(c, "/live?t="+strconv.Itoa(id)); l.res.StatusCode != 403 {
			t.Errorf("%s 连实时推送：%d", who, l.res.StatusCode)
		}
	}
	_, html = e.do(guest, "GET", tp, nil, nil)
	contains(t, "游客能去登录", html, "/login?next="+url.QueryEscape(tp))
	for path, form := range map[string]url.Values{
		tp + "/reply": {"body": {"偷偷回"}}, tp + "/bookmark": {"on": {"1"}}, pp + "/react": {"e": {"👍"}}, pp + "/comments": {"body": {"偷偷评"}}, pp + "/tip": {"amount": {"1"}},
	} {
		res, html := e.do(bob, "POST", path, form, nil)
		if res.StatusCode < 400 {
			t.Errorf("不是会员提交 %s：%d", path, res.StatusCode)
		}
		notContains(t, "提交 "+path, html, "暗号正文", "暗号回帖")
	}
	res, html = e.do(bob, "POST", "/new", url.Values{"board": {strconv.Itoa(b.ID)}, "title": {"偷偷发"}, "body": {"正文"}}, nil)
	expect(t, res, 403)
	contains(t, "不是会员发主题", html, "仅会员可以在这个版块发主题")

	// ---- 到期 ----
	if err := e.db.User.UpdateOneID(mustUser(t, e, "alice").ID).SetVipUntil(time.Now().Add(-time.Minute)).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	res, html = e.do(alice, "GET", tp, nil, nil)
	expect(t, res, 200)
	contains(t, "到期了看自己的", html, "暗号正文", "仅会员可以在这个版块回帖")
	res, _ = e.do(alice, "GET", pics[0][1], nil, map[string]string{"If-None-Match": tag})
	expect(t, res, 304)
	his, err := e.svc.CreateThread(ctx, mustUser(t, e, "站长"), b.ID, "站长的暗号", "设置仅会员可见的版块")
	if err != nil {
		t.Fatal(err)
	}
	res, html = e.do(alice, "GET", "/t/"+strconv.Itoa(his.ID), nil, nil)
	expect(t, res, 403)
	contains(t, "到期了看别人的", html, " 到期，续期后可继续查看", "站长的暗号")
	notContains(t, "到期了看别人的", html, "设置仅会员可见的版块")

	// 插件关了：门还在，只是不说怎么开通。
	res, _ = e.do(admin, "POST", "/admin/plugins/vip/toggle", url.Values{"on": {"0"}}, nil)
	expect(t, res, 303)
	res, html = e.do(bob, "GET", tp, nil, nil)
	expect(t, res, 403)
	contains(t, "关了插件", html, "当前不开放开通")
	notContains(t, "关了插件", html, `href="/vip"`, "暗号正文")

	// 版块改回谁都能看：图照常用原来的地址，记着的新地址也还打得开。
	if _, err := e.db.Board.UpdateOneID(b.ID).SetViewAccess("all").Save(ctx); err != nil {
		t.Fatal(err)
	}
	res, html = e.do(guest, "GET", tp, nil, nil)
	expect(t, res, 200)
	contains(t, "改回公开", html, `src="`+up.URL+`"`)
	res, _ = e.do(guest, "GET", pics[0][1], nil, nil)
	expect(t, res, 200)
}
