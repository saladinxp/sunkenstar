package web_test

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/oauth2"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/forum"
)

const shopCB = "https://shop.example/cb?from=forum"

func newWebApp(t *testing.T, e *env, boss string, capCoins int, scopes ...string) (string, *ent.App) {
	t.Helper()
	key, a, err := e.svc.CreateApp(context.Background(), mustUser(t, e, boss), forum.AppInput{
		Name: "小卖部", About: "星砂兑换东西", HomeURL: "https://shop.example", Callbacks: shopCB, Scopes: scopes, CoinCap: capCoins,
	})
	if err != nil {
		t.Fatal(err)
	}
	return key, a
}

func oauthConf(e *env, a *ent.App, key string) *oauth2.Config {
	return &oauth2.Config{
		ClientID: a.ClientID, ClientSecret: key, RedirectURL: shopCB,
		Endpoint: oauth2.Endpoint{AuthURL: e.srv.URL + "/oauth/authorize", TokenURL: e.srv.URL + "/oauth/token"},
	}
}

var refreshRe = regexp.MustCompile(`http-equiv="refresh" content="0;url=([^"]+)"`)

// backTo 是页面要跳回应用的哪个地址。
func backTo(t *testing.T, page string) url.Values {
	t.Helper()
	m := refreshRe.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("没有跳回应用：", page)
	}
	u, err := url.Parse(html.UnescapeString(m[1]))
	if err != nil || u.Host != "shop.example" || u.Path != "/cb" || u.Query().Get("from") != "forum" {
		t.Fatal("跳回的地址不对：", m[1])
	}
	return u.Query()
}

// formOf 是同意页上藏着的那几个参数。
func formOf(page string) url.Values {
	f := url.Values{}
	for _, m := range regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)"`).FindAllStringSubmatch(page, -1) {
		f.Set(m[1], html.UnescapeString(m[2]))
	}
	return f
}

// 从头走一遍，用标准的 OAuth 库当应用：没登录先登录，同意，换令牌，看到是谁；第二次不再问。
func TestConnectFlow(t *testing.T) {
	e := newEnvArgs(t, "--base-url", "https://forum.example.com")
	ctx := context.Background()
	regUser(t, e, "阿猫")
	regUser(t, e, "bob")
	key, a := newWebApp(t, e, "阿猫", 0, forum.ScopeCoins, forum.ScopeEmail)
	conf := oauthConf(e, a, key)
	verifier := oauth2.GenerateVerifier()
	start := strings.TrimPrefix(conf.AuthCodeURL("st&ate", oauth2.S256ChallengeOption(verifier)), e.srv.URL)

	c := e.client(false)
	res, _ := e.do(c, "GET", start, nil, nil)
	expect(t, res, http.StatusSeeOther)
	loc := res.Header.Get("Location")
	if loc != "/login?next="+url.QueryEscape(start) {
		t.Fatal("没登录时去了哪里：", loc)
	}
	res, _ = e.do(c, "POST", "/login", url.Values{"login": {"bob"}, "password": {"password-bob"}, "next": {start}}, nil)
	expect(t, res, http.StatusSeeOther)
	res, page := e.do(c, "GET", res.Header.Get("Location"), nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "同意页", page, "用论坛账号登录“小卖部”", "星砂兑换东西", "shop.example", "获取你的身份：bob", "扣除你的星砂", "查看你的邮箱")
	lacksText(t, "同意页", page, "向你发送通知")

	// 不同意。
	f := formOf(page)
	f.Set("do", "deny")
	res, page = e.do(c, "POST", "/oauth/authorize", f, nil)
	expect(t, res, http.StatusOK)
	if q := backTo(t, page); q.Get("error") != "access_denied" || q.Get("state") != "st&ate" || q.Has("code") {
		t.Fatal(q)
	}
	if gs, _ := e.svc.Grants(ctx, mustUser(t, e, "bob").ID); len(gs) != 0 {
		t.Fatal("没同意也记下了")
	}

	// 同意，用授权码换令牌。
	f.Set("do", "allow")
	res, page = e.do(c, "POST", "/oauth/authorize", f, nil)
	expect(t, res, http.StatusOK)
	if res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Error("带授权码的页面不该缓存、不该把地址带出去：", res.Header)
	}
	q := backTo(t, page)
	if q.Get("state") != "st&ate" {
		t.Fatal(q)
	}
	if _, err := conf.Exchange(ctx, q.Get("code"), oauth2.VerifierOption("wrong")); err == nil {
		t.Fatal("PKCE 不对也换到了")
	}
	if _, err := conf.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(verifier)); err == nil {
		t.Fatal("授权码试错一次以后还能用")
	}

	// 第二次：同意过了，直接跳回去，不再问。
	again := func() string {
		t.Helper()
		res, page := e.do(c, "GET", start, nil, nil)
		expect(t, res, http.StatusOK)
		return backTo(t, page).Get("code")
	}
	code := again()
	tok, err := conf.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil || tok.TokenType != "Bearer" || tok.ExpiresIn < 3000 {
		t.Fatal(tok, err)
	}
	if _, err := conf.Exchange(ctx, code, oauth2.VerifierOption(verifier)); err == nil {
		t.Fatal("授权码能用两次")
	}
	who := apiClient{e, tok.AccessToken}
	res, body := who.raw("GET", "/oauth/userinfo", "")
	expect(t, res, http.StatusOK)
	bob := mustUser(t, e, "bob")
	contains(t, "userinfo", body, fmt.Sprintf(`"sub":"%d"`, bob.ID), `"name":"bob"`, `"email":"bob@example.com"`, `"picture":"https://forum.example.com/u/bob/avatar"`, `"level":1`, `"coins":`, `"allowed":["coins","email"]`)

	// 站长不让它看邮箱了：早先发出去的访问令牌也看不到。
	in := forum.AppInput{Name: "小卖部", HomeURL: "https://shop.example", Callbacks: shopCB, Scopes: []string{forum.ScopeCoins}}
	if _, err := e.svc.UpdateApp(ctx, mustUser(t, e, "阿猫"), a.ID, in); err != nil {
		t.Fatal(err)
	}
	_, body = who.raw("GET", "/oauth/userinfo", "")
	contains(t, "不给看邮箱", body, `"allowed":["coins"]`)
	notContains(t, "不给看邮箱", body, "bob@example.com")
	in.Scopes = append(in.Scopes, forum.ScopeEmail)
	if _, err := e.svc.UpdateApp(ctx, mustUser(t, e, "阿猫"), a.ID, in); err != nil {
		t.Fatal(err)
	}

	// 访问令牌只能看这个人是谁，进不了接口；应用的密钥、用户的 Cookie 也换不了身份。
	who.call(401, "GET", "/me", nil)
	if res, _ := (apiClient{e, key}).raw("GET", "/oauth/userinfo", ""); res.StatusCode != 401 {
		t.Fatal("应用的密钥能看 userinfo：", res.StatusCode)
	}

	// 密钥不对、换了别的跳回地址，都换不到。
	bad := *conf
	bad.ClientSecret = key + "x"
	if _, err := bad.Exchange(ctx, again(), oauth2.VerifierOption(verifier)); err == nil || !strings.Contains(err.Error(), "invalid_client") {
		t.Fatal("密钥不对也行", err)
	}
	bad = *conf
	bad.RedirectURL = "https://shop.example/other"
	if _, err := bad.Exchange(ctx, again(), oauth2.VerifierOption(verifier)); err == nil || !strings.Contains(err.Error(), "invalid_grant") {
		t.Fatal("跳回地址不对也行", err)
	}

	// 用户在设置里看得到，取消以后访问令牌马上失效，下次重新问。
	res, page = e.do(c, "GET", "/settings/security", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "设置", page, "用论坛账号登录过的应用", "小卖部", "扣除星砂、查看邮箱")
	res, _ = e.do(c, "POST", "/settings/apps/"+strconv.Itoa(a.ID)+"/delete", url.Values{}, nil)
	goesTo(t, "取消", res, "/settings/security?app=out#apps")
	if res, _ = who.raw("GET", "/oauth/userinfo", ""); res.StatusCode != 401 {
		t.Fatal("取消以后访问令牌还能用：", res.StatusCode)
	}
	_, page = e.do(c, "GET", start, nil, nil)
	contains(t, "取消以后", page, "同意并登录")
}

// 参数不对时不能往外跳：谁都能拼一个地址把人引过来。
func TestConnectBad(t *testing.T) {
	e := newEnv(t)
	regUser(t, e, "阿猫")
	bob := regUser(t, e, "bob")
	_, a := newWebApp(t, e, "阿猫", 0)
	get := func(vals ...string) (*http.Response, string) {
		t.Helper()
		q := url.Values{"client_id": {a.ClientID}, "redirect_uri": {shopCB}, "response_type": {"code"}}
		for i := 0; i < len(vals); i += 2 {
			q.Set(vals[i], vals[i+1])
		}
		return e.do(bob, "GET", "/oauth/authorize?"+q.Encode(), nil, nil)
	}
	for name, vals := range map[string][]string{
		"没有这个应用":   {"client_id", "app-0"},
		"地址多一截":    {"redirect_uri", shopCB + "/x"},
		"别的网站":     {"redirect_uri", "https://evil.example/"},
		"state 太长": {"state", strings.Repeat("x", 3000)},
	} {
		res, page := get(vals...)
		if res.StatusCode != http.StatusBadRequest || strings.Contains(page, "http-equiv") || strings.Contains(page, `"https://evil.example`) {
			t.Errorf("%s：%d", name, res.StatusCode)
		}
	}
	_, page := get("response_type", "token")
	if q := backTo(t, page); q.Get("error") != "unsupported_response_type" {
		t.Error(q)
	}
	_, page = get("code_challenge", "abc", "code_challenge_method", "plain")
	if q := backTo(t, page); q.Get("error") != "invalid_request" {
		t.Error(q)
	}
	res, page := get()
	expect(t, res, http.StatusOK)
	contains(t, "同意页", page, "同意并登录")

	// 别的网站上的表单不能替人点同意。
	f := formOf(page)
	f.Set("do", "allow")
	res, _ = e.do(bob, "POST", "/oauth/authorize", f, map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"})
	expect(t, res, http.StatusForbidden)

	if _, err := e.svc.SetAppOff(context.Background(), mustUser(t, e, "阿猫"), a.ID, true); err != nil {
		t.Fatal(err)
	}
	if res, _ = get(); res.StatusCode != http.StatusBadRequest {
		t.Error("停用了还能登录：", res.StatusCode)
	}
}

// 用户接口：每样都要勾了才行，扣星砂和通知还要用户同意过。
func TestAppAPI(t *testing.T) {
	e := newEnvArgs(t, "--base-url", "https://forum.example.com")
	ctx := context.Background()
	regUser(t, e, "阿猫")
	bobc := regUser(t, e, "bob")
	boss, bob := mustUser(t, e, "阿猫"), mustUser(t, e, "bob")
	if _, err := e.svc.AdjustCoins(ctx, boss, bob.ID, 100, ""); err != nil {
		t.Fatal(err)
	}
	coins := mustUser(t, e, "bob").Coins
	bd, err := e.svc.SaveSiteBadge(ctx, boss, 0, forum.SiteBadgeInput{Name: "赞助", Glyph: forum.BadgeGlyphs[0], Tier: "gold"})
	if err != nil {
		t.Fatal(err)
	}
	key, app := newWebApp(t, e, "阿猫", 20, forum.ScopeMembers, forum.ScopeCoins, forum.ScopeBadges, forum.ScopeNotify, forum.ScopeMute)
	a := apiClient{e, key}
	m := "/members/" + strconv.Itoa(bob.ID)

	me := a.call(200, "GET", "/me", nil)
	if at(me, "app", "client_id") != app.ClientID || fmt.Sprint(at(me, "scopes")) != "[members coins badges notify mute]" {
		t.Fatal(me)
	}
	got := a.call(200, "GET", "/members?name=BOB", nil)
	if at(got, "id") != float64(bob.ID) || at(got, "coins") != nil || fmt.Sprint(at(got, "allowed")) != "[]" || got["email"] != nil {
		t.Fatal(got)
	}
	a.call(404, "GET", "/members?name=nobody", nil)
	a.call(404, "GET", "/members/99999", nil)

	take := obj{"amount": -30, "key": "order-1", "reason": "买杯子"}
	if got = a.call(403, "POST", m+"/coins", take); at(got, "error", "code") != "not_allowed" {
		t.Fatal(got)
	}
	if got = a.call(403, "POST", m+"/notifications", obj{"text": "hi"}); at(got, "error", "code") != "not_allowed" {
		t.Fatal(got)
	}
	if err := e.svc.AllowApp(ctx, bob, app); err != nil {
		t.Fatal(err)
	}
	got = a.call(200, "POST", m+"/coins", take)
	if at(got, "balance") != float64(coins-30) || got["repeated"] != nil {
		t.Fatal(got)
	}
	if got = a.call(200, "POST", m+"/coins", take); at(got, "balance") != float64(coins-30) || at(got, "repeated") != true {
		t.Fatal(got)
	}
	for want, x := range map[string]struct {
		status int
		args   obj
	}{
		"key_used":   {409, obj{"amount": -31, "key": "order-1", "reason": "x"}},
		"not_enough": {409, obj{"amount": -9999, "key": "order-2", "reason": "x"}},
		"coin_cap":   {403, obj{"amount": 21, "key": "order-3", "reason": "x"}},
		"invalid":    {422, obj{"amount": -1, "key": "a b", "reason": "x"}},
	} {
		if got = a.call(x.status, "POST", m+"/coins", x.args); at(got, "error", "code") != want {
			t.Errorf("%s：%v", want, got)
		}
	}
	if got = a.call(200, "POST", m+"/refund", obj{"key": "order-1", "reason": "没货"}); at(got, "amount") != float64(30) {
		t.Fatal(got)
	}
	if got = a.call(200, "GET", m, nil); at(got, "coins") != float64(coins) || fmt.Sprint(at(got, "allowed")) != "[coins notify]" {
		t.Fatal(got)
	}

	if got = a.call(200, "GET", "/badges", nil); at(got, "badges", "0", "id") != float64(bd.Site) || at(got, "badges", "0", "name") != "赞助" {
		t.Fatal(got)
	}
	a.call(200, "POST", m+"/badges", obj{"badge_id": bd.Site})
	a.call(200, "DELETE", m+"/badges/"+strconv.Itoa(bd.Site), nil)
	a.call(404, "POST", m+"/badges", obj{"badge_id": 9999})

	a.call(200, "POST", m+"/notifications", obj{"text": "<b>发货了</b>", "link": "https://shop.example/o/1"})
	_, page := e.do(bobc, "GET", "/notifications", nil, nil)
	contains(t, "通知页", page, "应用通知", "小卖部", "&lt;b&gt;发货了", `href="https://shop.example/o/1"`)
	_, page = e.do(bobc, "GET", "/wallet", nil, nil)
	contains(t, "钱包", page, "外接应用", "小卖部：买杯子", "小卖部：没货")

	a.call(200, "POST", m+"/mute", obj{"duration": "1d", "reason": "刷屏"})
	if got = a.call(200, "GET", m, nil); at(got, "muted") != true {
		t.Fatal(got)
	}
	a.call(422, "POST", m+"/mute", obj{"duration": "forever"})
	a.call(200, "DELETE", m+"/mute", nil)
	a.call(403, "POST", "/members/"+strconv.Itoa(boss.ID)+"/mute", obj{"duration": "1d"})

	// 没勾的做不了；API 令牌做不了用户的事；接口里没有发帖以外能提升身份的东西。
	if got = a.call(403, "POST", "/threads", obj{"board": "chat", "title": "标题", "body": "正文"}); at(got, "error", "code") != "scope" {
		t.Fatal(got)
	}
	tok := newToken(t, e, "阿猫", forum.ScopeModerate)
	if got = tok.call(403, "GET", m, nil); at(got, "error", "code") != "scope" || !strings.Contains(fmt.Sprint(at(got, "error", "message")), "外接应用") {
		t.Fatal(got)
	}
	few, _ := newWebApp(t, e, "阿猫", 0, forum.ScopeMembers)
	(apiClient{e, few}).call(403, "POST", m+"/coins", take)
	if strings.Contains(e.logs.String(), key) {
		t.Error("日志里有密钥")
	}
}

func TestAppsAdmin(t *testing.T) {
	e := newEnvArgs(t, "--base-url", "https://forum.example.com")
	admin := regUser(t, e, "阿猫")
	bob := regUser(t, e, "bob")
	for _, path := range []string{"/admin/apps"} {
		res, _ := e.do(bob, "GET", path, nil, nil)
		expect(t, res, http.StatusForbidden)
	}
	res, page := e.do(admin, "GET", "/admin/apps", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "空的", page, "外接应用", "接入应用", `value="coins"`, `value="email"`)
	lacksText(t, "空的", page, " checked")

	form := url.Values{"name": {"抽奖"}, "home": {"https://draw.example"}, "callbacks": {"https://draw.example/a\r\nhttps://draw.example/b"}, "scope": {"coins", "vip"}, "cap": {"5"}, "vip_cap": {"300"}}
	e.web.ForgetProofs()
	res, page = e.do(admin, "POST", "/admin/apps", form, nil)
	expect(t, res, http.StatusForbidden)
	contains(t, "确认页", page, "修改外接应用")
	form.Set("confirm_password", "password-阿猫")
	res, page = e.do(admin, "POST", "/admin/apps", form, nil)
	expect(t, res, http.StatusOK)
	m := regexp.MustCompile(`id="app-key" type="text" value="(ssapp_[A-Za-z0-9_-]{43})"`).FindStringSubmatch(page)
	if m == nil || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("页面上没有密钥")
	}
	(apiClient{e, m[1]}).call(200, "GET", "/me", nil)
	rows, err := e.svc.Apps(context.Background())
	if err != nil || len(rows) != 1 || rows[0].CoinCap != 5 || rows[0].VipCap != 300 || len(forum.AppCallbacks(rows[0].App)) != 2 {
		t.Fatal(rows, err)
	}
	at := "/admin/apps/" + strconv.Itoa(rows[0].ID)
	_, page = e.do(admin, "GET", "/admin/apps", nil, nil)
	lacksText(t, "再打开", page, m[1])
	contains(t, "再打开", page, "<small>draw.example</small>", "<span>用论坛账号登录</span>", "<span>加减星砂</span>", "<span>发放会员天数</span>", "上次使用", rows[0].ClientID)

	form.Set("home", "ftp://x")
	res, page = e.do(admin, "POST", at, form, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "填错了", page, "https:// 开头的完整地址", `value="ftp://x"`)
	form.Set("home", "https://draw.example")
	form.Set("vip_cap", "100001")
	res, page = e.do(admin, "POST", at, form, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "会员天数填多了", page, `<p class="form-error" role="alert">`, "请填写 0 到 100000 之间的数字", `value="100001"`)
	form.Set("vip_cap", "0")
	form.Set("scope", "notify")
	res, _ = e.do(admin, "POST", at, form, nil)
	goesTo(t, "改", res, "/admin/apps?done=save&app="+strconv.Itoa(rows[0].ID)+"#app-"+strconv.Itoa(rows[0].ID))
	_, page = e.do(admin, "GET", "/admin/apps?done=save&app="+strconv.Itoa(rows[0].ID), nil, nil)
	contains(t, "存好了说一句话", page, "已保存，立即生效")
	res, _ = e.do(admin, "POST", at+"/toggle", url.Values{}, nil)
	expect(t, res, http.StatusSeeOther)
	(apiClient{e, m[1]}).call(401, "GET", "/me", nil)
	res, page = e.do(admin, "POST", at+"/key", url.Values{}, nil)
	expect(t, res, http.StatusOK)
	contains(t, "换密钥", page, `id="app-key"`)
	res, _ = e.do(admin, "POST", at+"/delete", url.Values{}, nil)
	goesTo(t, "删", res, "/admin/apps?done=deleted")
	res, _ = e.do(bob, "POST", at+"/delete", url.Values{}, nil)
	expect(t, res, http.StatusForbidden)
}

// 应用的用户都从它那一台服务器来：密钥对的一口气换很多次也行，乱试密钥的很快就被拦下。
func TestConnectLimit(t *testing.T) {
	e := newEnv(t)
	regUser(t, e, "阿猫")
	key, a := newWebApp(t, e, "阿猫", 0)
	try := func(secret string) int {
		t.Helper()
		res, err := http.PostForm(e.srv.URL+"/oauth/token", url.Values{"grant_type": {"authorization_code"}, "code": {"x"}, "client_id": {a.ClientID}, "client_secret": {secret}})
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	for i := range 40 {
		if n := try(key); n != http.StatusBadRequest {
			t.Fatalf("第 %d 次：%d", i+1, n)
		}
	}
	n := 0
	for ; n < 40 && try("ssapp_nope") == http.StatusUnauthorized; n++ {
	}
	if n < 5 || n > 20 {
		t.Errorf("乱试了 %d 次才拦", n)
	}
	if n := try(key); n != http.StatusBadRequest {
		t.Errorf("别人乱试，连累了对的：%d", n)
	}
}

// 给会员天数：开通、续、重发、超上限、退单，铃铛和管理日志里写着是哪个应用。
func TestAppVIPAPI(t *testing.T) {
	e := newEnvArgs(t, "--base-url", "https://forum.example.com")
	ctx := context.Background()
	admin := regUser(t, e, "阿猫")
	bobc := regUser(t, e, "bob")
	boss, bob := mustUser(t, e, "阿猫"), mustUser(t, e, "bob")
	key, app, err := e.svc.CreateApp(ctx, boss, forum.AppInput{Name: "小卖部", HomeURL: "https://shop.example", Scopes: []string{forum.ScopeMembers, forum.ScopeVIP}, VIPCap: 60})
	if err != nil {
		t.Fatal(err)
	}
	a := apiClient{e, key}
	m := "/members/" + strconv.Itoa(bob.ID)
	if me := a.call(200, "GET", "/me", nil); at(me, "app", "vip_cap_per_day") != float64(60) || fmt.Sprint(at(me, "scopes")) != "[members vip]" {
		t.Fatal(me)
	}
	buy := obj{"days": 30, "key": "order-1"}
	if got := a.call(403, "POST", m+"/vip", buy); at(got, "error", "code") != "vip_off" {
		t.Fatal(got)
	}
	if err := e.svc.SetPlugin(ctx, boss, forum.PluginVIP, true); err != nil {
		t.Fatal(err)
	}
	if got := a.call(200, "GET", m, nil); at(got, "vip") != false || got["vip_until"] != nil {
		t.Fatal(got)
	}
	// 不用他先同意。
	got := a.call(200, "POST", m+"/vip", buy)
	if at(got, "days") != float64(30) || at(got, "member_id") != float64(bob.ID) || got["repeated"] != nil {
		t.Fatal(got)
	}
	until := at(got, "until")
	if got = a.call(200, "POST", m+"/vip", buy); at(got, "repeated") != true || at(got, "until") != until {
		t.Fatal(got)
	}
	if got = a.call(200, "GET", m, nil); at(got, "vip") != true || at(got, "vip_until") != until {
		t.Fatal(got, until)
	}
	for want, x := range map[string]struct {
		status int
		args   obj
	}{
		"key_used": {409, obj{"days": 31, "key": "order-1"}},
		"vip_cap":  {403, obj{"days": 31, "key": "order-2"}},
		"invalid":  {422, obj{"days": 0, "key": "order-2"}},
	} {
		if got = a.call(x.status, "POST", m+"/vip", x.args); at(got, "error", "code") != want {
			t.Errorf("%s：%v", want, got)
		}
	}
	a.call(404, "POST", "/members/99999/vip", obj{"days": 1, "key": "order-2"})
	a.call(404, "POST", m+"/vip/refund", obj{"key": "nope"})

	_, page := e.do(bobc, "GET", "/notifications", nil, nil)
	contains(t, "通知页", page, "小卖部 为你开通了会员，")
	_, page = e.do(admin, "GET", "/admin/apps", nil, nil)
	contains(t, "后台", page, "今天发放了 30 天会员", `name="vip_cap" type="number" min="0" max="100000" step="1" value="60"`)
	if got = a.call(200, "POST", m+"/vip/refund", obj{"key": "order-1"}); at(got, "days") != float64(-30) {
		t.Fatal(got)
	}
	if got = a.call(200, "GET", m, nil); at(got, "vip") != false || got["vip_until"] != nil {
		t.Fatal(got)
	}
	_, page = e.do(bobc, "GET", "/notifications", nil, nil)
	contains(t, "通知页", page, "小卖部 退回了一笔会员，当前已到期。")
	a.call(200, "POST", m+"/vip", obj{"days": 19, "key": "order-3"})
	a.call(200, "POST", m+"/vip", obj{"days": 10, "key": "order-4"})
	a.call(200, "POST", m+"/vip/refund", obj{"key": "order-3"})
	_, page = e.do(bobc, "GET", "/notifications", nil, nil)
	contains(t, "通知页", page, "小卖部 退回了一笔会员，当前有效期至 ")
	_, page = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "管理日志", page, "30 天 · 小卖部", "19 天 · 小卖部")

	// 应用删了：通知里不再提它。
	a.call(200, "POST", m+"/vip", obj{"days": 1, "key": "order-1b"})
	if _, err := e.svc.DeleteApp(ctx, boss, app.ID); err != nil {
		t.Fatal(err)
	}
	_, page = e.do(bobc, "GET", "/notifications", nil, nil)
	contains(t, "通知页", page, "会员已开通，")
	lacksText(t, "通知页", page, "小卖部")

	// 没勾的给不了，API 令牌也给不了；没勾这一项的看不到到期时间。
	few, _ := newWebApp(t, e, "阿猫", 0, forum.ScopeMembers, forum.ScopeCoins)
	(apiClient{e, few}).call(403, "POST", m+"/vip", buy)
	if got = (apiClient{e, few}).call(200, "GET", m, nil); at(got, "vip") != true || got["vip_until"] != nil {
		t.Fatal(got)
	}
	newToken(t, e, "阿猫", forum.ScopeModerate).call(403, "POST", m+"/vip", buy)
}

// 外接应用是别人写的程序：没勾"处理别人的帖子"的，看不到内部版块、会员版块、删掉的楼和回复可见的内容。
func TestAppSees(t *testing.T) {
	e := newEnv(t)
	e.web.FreeSearch()
	ctx := context.Background()
	regUser(t, e, "阿猫")
	regUser(t, e, "bob")
	boss, bob := mustUser(t, e, "阿猫"), mustUser(t, e, "bob")
	chat := boardBySlug(t, e, "chat")
	hideBoard(t, e, chat, true)
	if err := e.svc.SetPlugin(ctx, boss, forum.PluginVIP, true); err != nil {
		t.Fatal(err)
	}
	sec, err := e.svc.CreateSection(forum.By(ctx, boss), "后院", 0)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]int{} // 版块 → 里面那篇主题
	for slug, view := range map[string]board.ViewAccess{"inner": board.ViewAccessStaff, "gold": board.ViewAccessVip, "club": board.ViewAccessMembers} {
		b, err := e.svc.CreateBoardIn(forum.By(ctx, boss), forum.BoardInput{Slug: slug, Name: slug, View: view, Section: map[bool]int{true: sec.ID}[slug == "inner"]})
		if err != nil {
			t.Fatal(err)
		}
		th, err := e.svc.CreateThread(ctx, boss, b.ID, "密室 "+slug, "暗号在此")
		if err != nil {
			t.Fatal(err)
		}
		ids[slug] = th.ID
	}
	th, err := e.svc.CreateThread(ctx, bob, chat.ID, "资源帖", "都来看\n\n:::hide 地址\n暗号甲\n:::\n\n完")
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.svc.Reply(ctx, bob, th.ID, "暗号乙", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.DeletePost(ctx, boss, p.ID, ""); err != nil {
		t.Fatal(err)
	}
	first, err := e.svc.PostAt(ctx, th.ID, 1)
	if err != nil {
		t.Fatal(err)
	}

	coins, _ := newWebApp(t, e, "阿猫", 20, forum.ScopeCoins)
	post, _, err := e.svc.CreateApp(ctx, boss, forum.AppInput{Name: "搬运工", HomeURL: "https://a.example", Scopes: []string{forum.ScopePost}})
	if err != nil {
		t.Fatal(err)
	}
	mod, _, err := e.svc.CreateApp(ctx, boss, forum.AppInput{Name: "巡查", HomeURL: "https://b.example", Scopes: []string{forum.ScopePost, forum.ScopeModerate}})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		a    apiClient
		sees map[string]bool
	}{
		{"只能加减星砂", apiClient{e, coins}, nil},
		{"能发帖", apiClient{e, post}, map[string]bool{"club": true}},
		{"能处理他人的帖子", apiClient{e, mod}, map[string]bool{"club": true, "gold": true, "inner": true}},
		{"API 令牌", newToken(t, e, "阿猫"), map[string]bool{"club": true, "gold": true, "inner": true}},
	} {
		all := c.sees["inner"]
		_, list := c.a.raw("GET", "/api/v1/boards", "")
		if strings.Contains(list, "后院") != all {
			t.Errorf("%s：分区 %s", c.name, list)
		}
		for slug, id := range ids {
			ok, tid := c.sees[slug], strconv.Itoa(id)
			if strings.Contains(list, `"`+slug+`"`) != ok {
				t.Errorf("%s 列版块 %s：%s", c.name, slug, list)
			}
			f, err := e.svc.PostAt(ctx, id, 1)
			if err != nil {
				t.Fatal(err)
			}
			for path, no := range map[string]int{
				"/threads/" + tid: 404,
				"/posts/" + strconv.Itoa(f.ID) + "/comments":            404,
				"/threads?board=" + slug:                                422,
				"/search?q=" + url.QueryEscape("密室") + "&board=" + slug: 422,
			} {
				if ok {
					no = 200
				}
				if res, got := c.a.raw("GET", "/api/v1"+path, ""); res.StatusCode != no {
					t.Errorf("%s %s：%d，应为 %d\n%s", c.name, path, res.StatusCode, no, got)
				}
			}
			for _, path := range []string{"/threads", "/search?q=" + url.QueryEscape("密室"), "/members/" + strconv.Itoa(boss.ID) + "/posts"} {
				res, got := c.a.raw("GET", "/api/v1"+path, "")
				if res.StatusCode != 200 || strings.Contains(got, "密室 "+slug) != ok {
					t.Errorf("%s %s 里的 %s：%d %s", c.name, path, slug, res.StatusCode, got)
				}
			}
		}
		got := c.a.call(200, "GET", "/threads/"+strconv.Itoa(th.ID), nil)
		want := "都来看\n\n地址 ███\n\n完"
		if all {
			want = first.Body
		}
		if b := at(got, "posts", "0", "body"); b != want {
			t.Errorf("%s 看回复可见：%q", c.name, b)
		}
		if b := at(got, "posts", "1", "body"); (b == "暗号乙") != all || at(got, "posts", "1", "deleted") != true {
			t.Errorf("%s 看删掉的楼：%v", c.name, got)
		}
		for _, path := range []string{"/threads/" + strconv.Itoa(th.ID), "/members/" + strconv.Itoa(bob.ID) + "/posts", "/search?q=" + url.QueryEscape("暗号"), "/search?q=" + url.QueryEscape("资源")} {
			if _, got := c.a.raw("GET", "/api/v1"+path, ""); !all && (strings.Contains(got, "暗号甲") || strings.Contains(got, "暗号乙")) {
				t.Errorf("%s %s 露出来了：%s", c.name, path, got)
			}
		}
	}

	// 只能发帖的：看不到的版块里发不了主题，也回不了、评论不了、点不了表情、删不了，和没有这个东西一样说；看得到的照发。
	if _, err := e.svc.SetWordRules(ctx, boss, forum.WordRules{Block: []string{"违禁的"}}); err != nil {
		t.Fatal(err)
	}
	a := apiClient{e, post}
	note, err := e.svc.AddComment(ctx, boss, mustPost(t, e, ids["inner"]).ID, "内部说的", 0)
	if err != nil {
		t.Fatal(err)
	}
	a.call(422, "POST", "/threads", obj{"board": "inner", "title": "同步来的", "body": "正文在这"})
	a.call(404, "POST", "/threads/"+strconv.Itoa(ids["inner"])+"/replies", obj{"body": "收到"})
	inner := "/posts/" + strconv.Itoa(mustPost(t, e, ids["inner"]).ID)
	a.call(404, "POST", inner+"/comments", obj{"body": "收到"})
	a.call(404, "POST", inner+"/reactions", obj{"emoji": "like"})
	a.call(404, "PATCH", inner, obj{"body": "改掉"})
	a.call(404, "DELETE", inner, nil)
	a.call(404, "DELETE", "/threads/"+strconv.Itoa(ids["inner"]), nil)
	a.call(404, "DELETE", "/comments/"+strconv.Itoa(note.ID), nil)
	got := a.call(201, "POST", "/threads", obj{"board": "club", "title": "同步来的", "body": "正文在这"})
	if at(got, "thread", "board") != "club" {
		t.Fatal(got)
	}
	got = a.call(201, "POST", "/threads/"+strconv.Itoa(th.ID)+"/replies", obj{"body": "收到"})
	if at(got, "body") != "收到" {
		t.Fatal(got)
	}
	a.call(422, "POST", "/threads/"+strconv.Itoa(th.ID)+"/replies", obj{"body": "这是违禁的东西"})
	// 勾了处理他人的帖子的、站长自己的令牌，照旧。
	for _, a := range []apiClient{{e, mod}, newToken(t, e, "阿猫", forum.ScopePost)} {
		a.call(201, "POST", "/threads/"+strconv.Itoa(ids["inner"])+"/replies", obj{"body": "这是违禁的东西"})
		a.call(201, "POST", inner+"/comments", obj{"body": "收到"})
	}
}

// mustPost 是主题 id 的 1 楼。
func mustPost(t *testing.T, e *env, id int) *ent.Post {
	t.Helper()
	p, err := e.svc.PostAt(context.Background(), id, 1)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
