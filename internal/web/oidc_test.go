package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/oidc/oidctest"
)

type oidcEnv struct {
	*env
	admin *http.Client
	idp   *oidctest.Server
	ip    int
}

const oidcPost = "/admin/signin/oauth/oidc"

func newOIDCEnv(t *testing.T, args ...string) *oidcEnv {
	e, admin := confEnv(t, args...)
	return &oidcEnv{env: e, admin: admin, idp: oidctest.New(t)}
}

func (e *oidcEnv) form(kv ...string) url.Values {
	v := vals("url", e.idp.URL, "id", oidctest.ID, "secret", oidctest.Secret)
	for i := 0; i < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	return v
}

// connect 在后台存好统一登录。
func (e *oidcEnv) connect(kv ...string) {
	e.t.Helper()
	res, html := e.do(e.admin, "POST", oidcPost, e.form(kv...), nil)
	if location(res) != "/admin/signin?done=oidc" {
		e.t.Fatalf("存统一登录：%d\n%.3000s", res.StatusCode, html)
	}
}

// login 走一遍登录，返回跳回来以后去了哪。
func (e *oidcEnv) login(c *http.Client, who map[string]any) string {
	e.t.Helper()
	e.ip++
	at := from("198.51.103." + string(rune('0'+e.ip%10)))
	res, _ := e.do(c, "GET", "/oauth/oidc?next=%2Fb%2Ftalk", nil, at)
	back, err := url.Parse(e.idp.Authorize(location(res), who))
	if err != nil {
		e.t.Fatal(err)
	}
	if !strings.HasSuffix(back.Path, "/oauth/oidc/callback") {
		e.t.Fatalf("回调地址 %s", back)
	}
	res, _ = e.do(c, "GET", back.RequestURI(), nil, at)
	return location(res)
}

// 后台：先试再存，密钥不跟着换掉的地址走，关掉就都没了。
func TestOIDCAdmin(t *testing.T) {
	e := newOIDCEnv(t)
	guest := e.client(false)
	_, html := e.do(e.admin, "GET", "/admin/signin", nil, nil)
	contains(t, "后台", html, `id="oauth-oidc"`, "OpenID Connect", "/oauth/oidc/callback", "login.microsoftonline.com")
	if strings.Index(html, `id="oauth-oidc"`) > strings.Index(html, `id="oauth-qq"`) {
		t.Error("和登录页上一样，统一登录排最前")
	}
	if _, html = e.do(guest, "GET", "/login", nil, nil); strings.Contains(html, "/oauth/oidc") {
		t.Error("没接的时候没有按钮")
	}
	res, _ := e.do(guest, "GET", "/oauth/oidc", nil, nil)
	expect(t, res, http.StatusNotFound)

	for _, x := range []struct {
		name, want string
		kv         []string
	}{
		{"没填", "地址要写成", []string{"url", "", "id", "", "secret", ""}},
		{"外面的 http", "地址要写成", []string{"url", "http://sso.example.com"}},
		{"名字太长", "最多 20 个字", []string{"name", strings.Repeat("长", 21)}},
		{"密钥错了", "对方不认这个 ID 和密钥，重新复制一遍。对方说：Invalid client credentials", []string{"secret", "wrong"}},
		{"路径错了", "没有找到 OpenID Connect 的说明", []string{"url", e.idp.URL + "/realms/none"}},
	} {
		res, html = e.do(e.admin, "POST", oidcPost, e.form(x.kv...), nil)
		expect(t, res, http.StatusUnprocessableEntity)
		contains(t, x.name, html, x.want, `value="oidc" checked`)
		if strings.Contains(e.configFile(), "OIDC") {
			t.Fatalf("%s：没过的不能存", x.name)
		}
	}
	// 站长知道对方现在开不了，照样存。
	e.idp.Do(func() { e.idp.Down = true })
	res, html = e.do(e.admin, "POST", oidcPost, e.form(), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "对方坏了", html, "先不管，照样保存")
	e.connect("force", "1")
	// 这时有人点登录：回登录页说没成，不会报错。
	res, _ = e.do(guest, "GET", "/oauth/oidc?next=%2Fb%2Ftalk", nil, nil)
	goesTo(t, "对方坏了时点登录", res, "/login?e=failed&next=%2Fb%2Ftalk")
	e.idp.Do(func() { e.idp.Down = false })

	e.connect("name", `公司<账号>`, "signup", "1", "url", e.idp.URL+"/.well-known/openid-configuration")
	c := e.reload()
	if c.OIDCURL != e.idp.URL || c.OIDCID != oidctest.ID || c.OIDCSecret != oidctest.Secret || c.OIDCName != "公司<账号>" || !c.OIDCSignup {
		t.Fatalf("重启以后：%+v", c)
	}
	_, html = e.do(e.admin, "GET", "/admin/signin?done=oidc", nil, nil)
	contains(t, "存好以后", html, "登录页已经有这个按钮", "已经存着了", "以前绑定过的人要重新绑定")
	lacksText(t, "存好以后", html, oidctest.Secret)
	_, html = e.do(guest, "GET", "/login", nil, nil)
	contains(t, "登录页", html, `href="/oauth/oidc?next=%2F"`, "用“公司&lt;账号&gt;”登录")
	if _, html = e.do(e.admin, "GET", "/admin", nil, nil); !strings.Contains(html, "公司&lt;账号&gt;") {
		t.Error("概况里写着开了哪几样登录")
	}

	// 只改名字不用重填密钥、也不用再去试；换了地址就要重新填，存着的密钥不能发给别人。
	tries := 0
	e.idp.Do(func() { tries = e.idp.Tries })
	e.connect("secret", "", "name", "")
	e.idp.Do(func() {
		if e.idp.Tries != tries {
			t.Error("只改名字不用再试")
		}
	})
	evil := oidctest.New(t)
	res, html = e.do(e.admin, "POST", oidcPost, e.form("url", evil.URL, "secret", ""), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "换了地址", html, "密钥要重新填一遍", `id="oauth-oidc"><details open>`)
	if evil.Tries != 0 {
		t.Error("存着的密钥发给别人了")
	}
	_, html = e.do(guest, "GET", "/login", nil, nil)
	contains(t, "没起名字", html, "用“统一登录”登录")

	res, _ = e.do(e.admin, "POST", oidcPost+"/off", nil, nil)
	goesTo(t, "关掉", res, "/admin/signin?done=off")
	if strings.Contains(e.configFile(), "OIDC") {
		t.Fatalf("关掉以后：\n%s", e.configFile())
	}
	res, _ = e.do(guest, "GET", "/oauth/oidc", nil, nil)
	expect(t, res, http.StatusNotFound)
	// 不是管理员改不了。
	if res, _ = e.do(guest, "POST", oidcPost, e.form(), nil); location(res) == "/admin/signin?done=oidc" || strings.Contains(e.configFile(), "OIDC") {
		t.Error("游客改了设置")
	}
}

// 用环境变量设的，后台只能看。
func TestOIDCLocked(t *testing.T) {
	t.Setenv("SUNKENSTAR_OAUTH_OIDC_SECRET", "env-oidc-secret")
	e := newOIDCEnv(t, "--oauth-oidc-url", "https://sso.example.com", "--oauth-oidc-id", "x")
	_, html := e.do(e.admin, "GET", "/admin/signin", nil, nil)
	contains(t, "后台", html, "--oauth-oidc-url", "SUNKENSTAR_OAUTH_OIDC_SECRET")
	lacksText(t, "后台", html, "env-oidc-secret", `action="/admin/signin/oauth/oidc`)
	for _, p := range []string{oidcPost, oidcPost + "/off"} {
		if e.do(e.admin, "POST", p, e.form(), nil); strings.Contains(e.configFile(), "OIDC") {
			t.Fatalf("%s 写进了配置文件", p)
		}
	}
}

// 从登录到绑定、解绑、换一家，走一遍。
func TestOIDCLogin(t *testing.T) {
	e := newOIDCEnv(t)
	e.connect("name", "公司账号")
	where := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Fatalf("%s：去了 %q，想要 %q", what, got, want)
		}
	}
	// 第一次来：起个名字，邮箱是对方验证过的。
	li := map[string]any{"sub": "1", "preferred_username": "li.lei@corp.example", "name": "李雷", "email": "li@corp.example", "email_verified": true}
	c := e.client(false)
	where("第一次来", e.login(c, li), "/oauth/signup")
	_, html := e.do(c, "GET", "/oauth/signup", nil, nil)
	contains(t, "起名字", html, "你用“公司账号”登录，那边的账号是 li.lei@corp.example", `value="lilei"`, "li@corp.example", "来自“公司账号”，已验证")
	res, _ := e.do(c, "POST", "/oauth/signup", vals("username", "李雷"), from("198.51.103.1"))
	goesTo(t, "注册好", res, "/b/talk")
	if u := mustUser(t, e.env, "李雷"); u.Email != "li@corp.example" || u.EmailVerified == nil || !*u.EmailVerified {
		t.Fatalf("%+v", u)
	}
	// 以后点一下就进来。
	c = e.client(false)
	where("第二次来", e.login(c, li), "/b/talk")
	_, html = e.do(c, "GET", "/settings/login", nil, nil)
	contains(t, "设置页", html, "公司账号", "已绑定 li.lei@corp.example", `aria-label="解绑“公司账号”"`)

	// 邮箱已经注册过：不自动当成同一个人，哪怕是站长的邮箱。
	boss := map[string]any{"sub": "2", "email": "cat@example.com", "email_verified": true}
	c = e.client(false)
	if to := e.login(c, boss); !strings.Contains(to, "e=email") {
		t.Fatalf("邮箱注册过：%s", to)
	}
	if _, html = e.do(c, "GET", "/admin", nil, nil); strings.Contains(html, "admin-main") {
		t.Fatal("用同一个邮箱登进了站长的账号")
	}
	// 对方没说邮箱验证过：要自己填，不能拿来占别人的。
	c = e.client(false)
	where("邮箱没验证过", e.login(c, map[string]any{"sub": "3", "email": "cat@example.com"}), "/oauth/signup")
	_, html = e.do(c, "GET", "/oauth/signup", nil, nil)
	contains(t, "邮箱没验证过", html, `name="email" type="email" value="cat@example.com"`, "“公司账号”没有给验证过的邮箱")
	res, _ = e.do(c, "POST", "/oauth/signup", vals("username", "冒名", "email", "cat@example.com"), from("198.51.103.2"))
	expect(t, res, http.StatusUnprocessableEntity)

	// 站长先登录再绑定。
	where("绑定", e.login(e.admin, boss), "/settings/login?linked=oidc#oauth")
	_, html = e.do(e.admin, "GET", "/settings/login?linked=oidc", nil, nil)
	contains(t, "绑好了", html, "绑定好了，以后可以用“公司账号”登录。")
	c = e.client(false)
	where("站长用它登录", e.login(c, boss), "/b/talk")

	// 对方给的 ID Token 不对，进不来。
	e.idp.Do(func() { e.idp.Claims = func(m map[string]any) { m["aud"] = "other" } })
	if to := e.login(e.client(false), li); !strings.Contains(to, "e=failed") {
		t.Fatalf("发给别的应用的：%s", to)
	}
	e.idp.Do(func() { e.idp.Claims = nil })

	// 换了一家，新那家也有个 1 号、2 号：不能登进李雷和站长的账号。
	e.idp = oidctest.New(t)
	e.connect("name", "公司账号")
	for _, id := range []string{"1", "2"} {
		where("新那家的 "+id+" 号", e.login(e.client(false), map[string]any{"sub": id}), "/oauth/signup")
	}
	_, html = e.do(e.admin, "GET", "/settings/login", nil, nil)
	contains(t, "换了一家", html, "以前绑的用不了了", `aria-label="绑定“公司账号”"`)
	lacksText(t, "换了一家", html, `aria-label="解绑“公司账号”"`)
	// 对方只给了一个 ID：没有名字可以推荐，那边的账号写 ID。
	bare := e.client(false)
	e.login(bare, map[string]any{"sub": "only-id"})
	_, html = e.do(bare, "GET", "/oauth/signup", nil, nil)
	contains(t, "只有 ID", html, "那边的账号是 only-id。", `name="email"`)
	where("重新绑", e.login(e.admin, map[string]any{"sub": "9"}), "/settings/login?linked=oidc#oauth")
	where("新的能用", e.login(e.client(false), map[string]any{"sub": "9"}), "/b/talk")
	res, _ = e.do(e.admin, "POST", "/settings/oauth/oidc/unlink", nil, nil)
	goesTo(t, "解绑", res, "/settings/login?unlinked=oidc#oauth")
}

// 不开放注册时站长给统一登录开口子：它的人能进，外面的人不行。
func TestOIDCSignup(t *testing.T) {
	e := newOIDCEnv(t)
	ctx := t.Context()
	boss := mustUser(t, e.env, "阿猫")
	if err := e.svc.SetRegisterRules(ctx, boss, forum.RegisterRulesInput{RegPerIP: 1}); err != nil {
		t.Fatal(err)
	}
	for i, mode := range []string{forum.RegisterClosed, forum.RegisterInvite} {
		if err := e.svc.SetRegisterMode(ctx, boss, mode); err != nil {
			t.Fatal(err)
		}
		// 没开口子：和别的第三方登录一样。
		e.connect("name", "公司账号")
		c := e.client(false)
		_, reg := e.do(c, "GET", "/register", nil, nil)
		who := map[string]any{"sub": mode, "email": mode + "@corp.example", "email_verified": true}
		to := e.login(c, who)
		if mode == forum.RegisterClosed {
			lacksText(t, "关闭注册的注册页", reg, "/oauth/oidc")
			if !strings.Contains(to, "e=closed") {
				t.Fatalf("关闭注册：%s", to)
			}
		} else if _, html := e.do(c, "GET", "/oauth/signup", nil, nil); !strings.Contains(html, `id="invite"`) {
			t.Fatal("凭邀请码：要填邀请码")
		}

		e.connect("name", "公司账号", "signup", "1")
		if _, reg = e.do(c, "GET", "/register", nil, nil); mode == forum.RegisterClosed {
			contains(t, "关闭注册的注册页", reg, "能用“公司账号”登录的人不用注册", "/oauth/oidc?next=")
			lacksText(t, "关闭注册的注册页", reg, `name="password"`)
		}
		// 填着表的时候站长收回了口子，就不能进了。
		c = e.client(false)
		if to := e.login(c, who); to != "/oauth/signup" {
			t.Fatalf("%s 开了口子：%s", mode, to)
		}
		_, html := e.do(c, "GET", "/oauth/signup", nil, nil)
		lacksText(t, "开了口子", html, `id="invite"`)
		name := "员工" + string(rune('A'+i))
		e.connect("name", "公司账号")
		if res, _ := e.do(c, "POST", "/oauth/signup", vals("username", name), from("198.51.103.200")); location(res) == "/b/talk" {
			t.Fatalf("%s：口子收回了还能进", mode)
		}
		e.connect("name", "公司账号", "signup", "1")
		c = e.client(false)
		e.login(c, who)
		// 同一个办公室的人是同一个 IP，不按 IP 数。
		res, _ := e.do(c, "POST", "/oauth/signup", vals("username", name), from("198.51.103.200"))
		goesTo(t, mode, res, "/b/talk")

		// 外面的人还是注册不了。
		res, _ = e.do(e.client(false), "POST", "/register", vals("username", "路人"+name, "email", mode+"@example.com", "password", "password-1"), from("198.51.103.201"))
		if res.StatusCode == http.StatusSeeOther {
			t.Fatalf("%s：外面的人注册进来了", mode)
		}
	}
}

// 后台"登录方式"页：开了的一种一张卡，写着几个人绑了、谁刚用过；没开的在下面一排，不会两边都有。
func TestSigninCards(t *testing.T) {
	e := newOIDCEnv(t)
	_, page := e.do(e.admin, "GET", "/admin/signin", nil, nil)
	contains(t, "都没开", page, "打开一种", `value="oidc"`, `value="phone"`, `id="oauth-oidc"`, `id="sms"`)
	lacksText(t, "都没开", page, "si-card", "再加一种", ` name="way" value="oidc" checked`)

	e.connect("name", "公司账号", "maker", "keycloak")
	_, page = e.do(e.admin, "GET", "/admin/signin", nil, nil)
	contains(t, "刚开好", page, "再加一种", "公司账号", "还没有人用它登录过")
	lacksText(t, "刚开好", page, `value="oidc"`, "<details open>", "si-faces")

	// 新来的人没有密码，算"只靠它们登录"；以后再登录，卡上写刚刚有人用。
	c, who := e.client(false), map[string]any{"sub": "7", "preferred_username": "lilei", "email": "lilei@corp.example", "email_verified": true}
	if to := e.login(c, who); to != "/oauth/signup" {
		t.Fatalf("新人去了 %s", to)
	}
	res, _ := e.do(c, "POST", "/oauth/signup", vals("username", "lilei"), from("198.51.103.1"))
	expect(t, res, http.StatusSeeOther)
	e.login(e.client(false), who)
	_, page = e.do(e.admin, "GET", "/admin/signin", nil, nil)
	card := page[strings.Index(page, `id="oauth-oidc"`):]
	card = card[:strings.Index(card, "</summary>")]
	contains(t, "有人用了", card, "<b>1</b>", "si-faces", "刚刚有人用它登录")
	if n := strings.Count(page, `id="oauth-oidc"`); n != 1 {
		t.Errorf("统一登录的设置有 %d 处", n)
	}

	// 选的哪家只是换提示，没存成时记着，不会存下来。
	_, page = e.do(e.admin, "POST", oidcPost, e.form("secret", "不对", "maker", "authentik"), nil)
	contains(t, "没存成", page, `value="authentik" checked`, `id="oauth-oidc"><details open>`)
	_, page = e.do(e.admin, "GET", "/admin/signin", nil, nil)
	lacksText(t, "刷新以后", page, `value="authentik" checked`)
}
