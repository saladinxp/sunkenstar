package web_test

import (
	"context"
	"image/color"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/mail/mailtest"
)

// 私信、匿名主题、待审核里的外链图片点了才加载；平常的帖子照旧。
func TestForeignImages(t *testing.T) {
	e := newEnv(t)
	admin, alice, bob := regUser(t, e, "阿猫"), regUser(t, e, "alice"), regUser(t, e, "bob")
	const pic = "看图 ![](https://img.example.com/p.png)"
	held, plain := `data-held-src="https://img.example.com/p.png"`, `<img src="https://img.example.com/p.png"`
	post := func(c *http.Client, board, title string) string {
		t.Helper()
		res, _ := e.do(c, "POST", "/new", url.Values{"board": {strconv.Itoa(boardBySlug(t, e, board).ID)}, "title": {title}, "body": {pic}}, nil)
		expect(t, res, http.StatusSeeOther)
		return res.Header.Get("Location")
	}
	res, _ := e.do(admin, "POST", "/admin/boards", url.Values{"slug": {"hole"}, "name": {"树洞"}, "color": {"plum"}, "anonymous": {"1"}}, nil)
	expect(t, res, http.StatusSeeOther)

	path := post(alice, "chat", "平常的主题")
	_, page := e.do(bob, "GET", path, nil, nil)
	contains(t, "平常的主题", page, plain)
	lacksText(t, "平常的主题", page, "data-held-src")

	path = post(alice, "hole", "树洞里的主题")
	path, _, _ = strings.Cut(path, "#")
	for what, c := range map[string]*http.Client{"游客": e.client(false), "别人": bob, "本人": alice} {
		_, page = e.do(c, "GET", path, nil, nil)
		contains(t, what+"看匿名主题", page, held, "外链图片 · img.example.com")
		lacksText(t, what+"看匿名主题", page, plain)
	}
	_, page = e.do(bob, "GET", "/b/hole/feed.xml", nil, nil)
	lacksText(t, "匿名版块的订阅", page, `src="https://img.example.com`, "&lt;img")
	contains(t, "匿名版块的订阅", page, "外链图片 · img.example.com")
	_, page = e.do(bob, "GET", path+"/feed.xml", nil, nil)
	lacksText(t, "匿名主题的订阅", page, "&lt;img")

	hx := map[string]string{"HX-Request": "true"}
	res, page = e.do(alice, "POST", "/messages/bob", url.Values{"body": {pic}}, hx)
	expect(t, res, http.StatusOK)
	contains(t, "刚发的私信", page, held)
	_, page = e.do(bob, "GET", "/messages/alice", nil, nil)
	contains(t, "收到的私信", page, held)
	lacksText(t, "收到的私信", page, plain)

	res, _ = e.do(admin, "POST", "/admin/review/settings", url.Values{"mode": {"new"}, "posts": {"50"}, "days": {"0"}}, nil)
	expect(t, res, http.StatusSeeOther)
	post(bob, "chat", "你等待审核的回帖")
	_, page = e.do(admin, "GET", "/admin/review", nil, nil)
	contains(t, "待审核", page, "你等待审核的回帖", held)
	lacksText(t, "待审核", page, plain)
}

// 发帖按人限流：换 IP 绕不过去，同一个 IP 上的别人不受影响。
func TestPostLimitPerUser(t *testing.T) {
	e := newEnv(t)
	regUser(t, e, "阿猫")
	alice, bob := regUser(t, e, "alice"), regUser(t, e, "bob")
	send := func(c *http.Client, to, ip string) int {
		res, _ := e.do(c, "POST", "/messages/"+to, url.Values{"body": {"在吗"}}, from(ip))
		return res.StatusCode
	}
	n := 0
	for i := range 9 {
		if send(alice, "bob", "203.0.113."+strconv.Itoa(i+1)) == http.StatusSeeOther {
			n++
		}
	}
	if n < 6 || n > 7 {
		t.Fatalf("换着 IP 发了 %d 条，应该还是只能连发 6 条", n)
	}
	for i := range 6 {
		if code := send(bob, "alice", "203.0.113.1"); code != http.StatusSeeOther {
			t.Fatalf("bob 的第 %d 条：%d，不该受 alice 影响", i+1, code)
		}
	}
}

// 登录按账号记输错的次数：换着 IP 试也会慢下来；登录过的浏览器不受影响；输对了重新算。
func TestLoginSlowdown(t *testing.T) {
	e, _ := mailEnv(t, mailtest.Options{}, "--verify-email=false")
	regUser(t, e, "阿猫")
	home := regUser(t, e, "alice") // 注册时就留下了记号
	ip := 0
	try := func(c *http.Client, login, password string) (int, string) {
		t.Helper()
		ip++
		res, page := e.do(c, "POST", "/login", url.Values{"login": {login}, "password": {password}}, from("203.0.113."+strconv.Itoa(ip)))
		return res.StatusCode, page
	}
	const wrong, slow = http.StatusUnprocessableEntity, http.StatusTooManyRequests
	stranger := e.client(false)
	for i := range 10 {
		login := []string{"alice", "ALICE", " Alice "}[i%3] // 写法不同也算同一个
		if code, _ := try(stranger, login, "guess"); code != wrong {
			t.Fatalf("第 %d 次：%d", i+1, code)
		}
	}
	code, page := try(e.client(false), "alice", "password-alice")
	if code != slow || !strings.Contains(page, "输错次数过多") || !strings.Contains(page, "邮件登录") {
		t.Fatalf("第 11 次，密码对了也要等：%d", code)
	}
	// 用邮箱登录另外算：不然试一下就知道这个邮箱是不是 alice 的。
	if code, _ = try(e.client(false), "alice@example.com", "guess"); code != wrong {
		t.Fatalf("邮箱另外算：%d", code)
	}
	// 没有这个账号的回答一模一样。
	for range 10 {
		try(stranger, "nobody", "guess")
	}
	if code, _ = try(stranger, "nobody", "guess"); code != slow {
		t.Fatalf("没有的账号也一样：%d", code)
	}
	// 登录过的浏览器：退出以后还登得上，自己输错也另外算。
	res, _ := e.do(home, "POST", "/logout", nil, nil)
	expect(t, res, http.StatusSeeOther)
	if code, _ = try(home, "alice", "guess"); code != wrong {
		t.Fatalf("登录过的浏览器输错：%d", code)
	}
	if code, _ = try(home, "alice", "password-alice"); code != http.StatusSeeOther {
		t.Fatalf("登录过的浏览器被挡住了：%d", code)
	}
	if code, _ = try(e.client(false), "alice", "password-alice"); code != slow {
		t.Fatalf("它登录成功不该给别人清零：%d", code)
	}
	// 记号只管自己的账号，改了密码就作废，乱写的不认。
	for range 10 {
		try(stranger, "阿猫", "guess")
	}
	if code, _ = try(home, "阿猫", "password-阿猫"); code != slow {
		t.Fatalf("alice 的记号不能用在别人的账号上：%d", code)
	}
	u := mustUser(t, e, "alice")
	if _, err := e.svc.SetPassword(context.Background(), u, "password-alice", "password-new"); err != nil {
		t.Fatal(err)
	}
	if code, _ = try(home, "alice", "password-new"); code != slow {
		t.Fatalf("改了密码，旧记号应该作废：%d", code)
	}
	fake := e.client(false)
	at, _ := url.Parse(e.srv.URL + "/login")
	fake.Jar.SetCookies(at, []*http.Cookie{{Name: "sunkenstar_known", Value: strconv.Itoa(u.ID) + ".abc.def"}})
	if code, _ = try(fake, "alice", "password-new"); code != slow {
		t.Fatalf("乱写的记号：%d", code)
	}

	// 输对了重新算：前面输错的不攒着。
	bob := regUser(t, e, "bob")
	c := e.client(false)
	for i := range 25 {
		password, want := "guess", wrong
		if i%9 == 8 {
			password, want = "password-bob", http.StatusSeeOther
		}
		if code, _ = try(c, "bob", password); code != want {
			t.Fatalf("第 %d 次：%d", i+1, code)
		}
	}
	_ = bob
}

var confirmFieldRe = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)"/?>`)

// 管理员的要紧操作：登录 15 分钟以后要再输一遍密码，输对了接着做原来的事。
func TestConfirmAdmin(t *testing.T) {
	e := newEnv(t)
	clk := newTFClock(e)
	admin, bob := regUser(t, e, "阿猫"), regUser(t, e, "bob")
	hx := map[string]string{"HX-Request": "true"}
	later := func() { clk.off.Add(int64(16 * time.Minute)) }
	role := func(v string, extra ...string) (*http.Response, string) {
		f := url.Values{"role": {v}}
		for i := 0; i < len(extra); i += 2 {
			f.Set(extra[i], extra[i+1])
		}
		return e.do(admin, "POST", "/u/bob/role", f, nil)
	}
	is := func(want user.Role) {
		t.Helper()
		if got := mustUser(t, e, "bob").Role; got != want {
			t.Fatalf("bob 是 %s，应为 %s", got, want)
		}
	}

	// 刚登录的不用。
	res, _ := role("moderator")
	goesTo(t, "刚登录就改身份", res, "/u/bob")
	is(user.RoleModerator)

	// 过了 15 分钟：先问密码，原来填的带在表单里。
	later()
	res, page := role("admin")
	expect(t, res, http.StatusForbidden)
	contains(t, "确认页", page, "确认是你本人", "修改该用户的身份", `action="/u/bob/role"`, `name="confirm_password"`, `href="/u/bob"`)
	lacksText(t, "没打开两步验证", page, "confirm_code")
	if m := confirmFieldRe.FindAllStringSubmatch(page, -1); len(m) != 1 || m[0][1] != "role" || m[0][2] != "admin" {
		t.Fatalf("带着的字段：%v", m)
	}
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Error("确认页不该缓存")
	}
	is(user.RoleModerator)
	res, page = role("admin", "confirm_password", "guess")
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "密码不对", page, "密码不正确", `value="admin"`)
	lacksText(t, "密码不对", page, "guess")
	is(user.RoleModerator)
	res, _ = role("admin", "confirm_password", "password-阿猫")
	goesTo(t, "输对了接着改", res, "/u/bob")
	is(user.RoleAdmin)
	res, _ = role("member") // 15 分钟内不再问
	goesTo(t, "15 分钟内", res, "/u/bob")
	is(user.RoleMember)

	// 每个登录各算各的：另一台设备上的管理员也要自己确认。
	later()
	other := e.client(false)
	e.do(other, "POST", "/login", url.Values{"login": {"阿猫"}, "password": {"password-阿猫"}}, from("203.0.113.9"))
	res, _ = role("moderator")
	expect(t, res, http.StatusForbidden)

	// 别的几件事都要；HTMX 提交的就地换成确认页。
	for _, path := range []string{"/u/bob/reset-link", "/u/bob/2fa-off", "/admin/backup/token", "/admin/backups/x.tar.zst/delete"} {
		res, page = e.do(admin, "POST", path, url.Values{}, nil)
		expect(t, res, http.StatusForbidden)
		contains(t, path, page, "confirm_password", "<html")
		res, page = e.do(admin, "POST", path, url.Values{}, hx)
		expect(t, res, http.StatusOK)
		contains(t, path, page, "confirm_password", `action="`+path)
		lacksText(t, path, page, "<html")
		if res.Header.Get("HX-Retarget") != "main" {
			t.Errorf("%s 的 HX-Retarget：%q", path, res.Header.Get("HX-Retarget"))
		}
		// 不是管理员的照旧是 403，不会问他密码。
		res, page = e.do(bob, "POST", path, url.Values{"confirm_password": {"password-bob"}}, nil)
		expect(t, res, http.StatusForbidden)
		lacksText(t, "普通用户 "+path, page, "confirm_password")
	}
	// 看后台、立即备份这些不用。
	for _, path := range []string{"/admin", "/admin/backup"} {
		res, _ = e.do(admin, "GET", path, nil, hx)
		expect(t, res, http.StatusOK)
	}

	// 生成令牌：输对密码接着就显示令牌。
	res, page = e.do(admin, "POST", "/admin/backup/token", url.Values{"confirm_password": {"password-阿猫"}}, nil)
	expect(t, res, http.StatusOK)
	contains(t, "生成的令牌", page, "bak-token")

	// 连着输错：10 次以后等一会儿。
	later()
	for range 10 {
		res, _ = role("moderator", "confirm_password", "guess")
		expect(t, res, http.StatusUnprocessableEntity)
	}
	res, page = role("moderator", "confirm_password", "password-阿猫")
	expect(t, res, http.StatusTooManyRequests)
	contains(t, "输错太多", page, "输错次数过多")
	is(user.RoleMember)
}

// 下载备份：确认完回后台，页面上放着下载链接。
func TestConfirmDownload(t *testing.T) {
	e := newEnv(t)
	clk := newTFClock(e)
	admin := regUser(t, e, "阿猫")
	hx := map[string]string{"HX-Request": "true"}
	_, frag := e.do(admin, "POST", "/admin/backup", url.Values{}, hx)
	for end := time.Now().Add(10 * time.Second); !strings.Contains(frag, "备份完成："); {
		if time.Now().After(end) {
			t.Fatalf("备份一直没完成：%.600s", frag)
		}
		time.Sleep(50 * time.Millisecond)
		_, frag = e.do(admin, "GET", "/admin/backup", nil, hx)
	}
	name := regexp.MustCompile(`sunkenstar-backup-[0-9-]+\.tar\.zst`).FindString(frag)
	path := "/admin/backups/" + name
	lacksText(t, "备份列表", frag, "download>") // 带着 download 的话，确认页会被存成文件

	clk.off.Add(int64(16 * time.Minute))
	res, page := e.do(admin, "GET", path, nil, nil)
	expect(t, res, http.StatusForbidden)
	contains(t, "确认页", page, "下载备份", `action="`+path+`"`, `href="/admin/backup"`)
	if cd := res.Header.Get("Content-Disposition"); cd != "" {
		t.Fatalf("还没确认就给了文件：%q", cd)
	}
	res, _ = e.do(admin, "POST", path, url.Values{"confirm_password": {"password-阿猫"}}, nil)
	goesTo(t, "确认完", res, "/admin/backup?ready="+name)
	_, page = e.do(admin, "GET", "/admin/backup?ready="+name, nil, nil)
	contains(t, "后台", page, "已确认", `<a href="`+path+`">下载 `+name)
	res, _ = e.do(admin, "GET", path, nil, nil)
	expect(t, res, http.StatusOK)
	if !strings.Contains(res.Header.Get("Content-Disposition"), name) {
		t.Fatal("应该下载了")
	}
	_, page = e.do(admin, "GET", "/admin/backup?ready=../x", nil, nil)
	lacksText(t, "乱写的名字", page, "已确认")
}

// 打开了两步验证的还要验证码；密码输错时不会白白用掉一个验证码。
func TestConfirmTwoFactor(t *testing.T) {
	e := newEnv(t)
	clk := newTFClock(e)
	admin := regUser(t, e, "阿猫")
	regUser(t, e, "bob")
	secret, codes := turnOn2FA(t, e, admin, clk, "password-阿猫", "203.0.113.1")
	clk.off.Add(int64(16 * time.Minute))
	try := func(password, code string) (*http.Response, string) {
		return e.do(admin, "POST", "/u/bob/role", url.Values{"role": {"moderator"}, "confirm_password": {password}, "confirm_code": {code}}, nil)
	}
	_, page := e.do(admin, "POST", "/u/bob/role", url.Values{"role": {"moderator"}}, nil)
	contains(t, "确认页", page, "confirm_password", "confirm_code")
	code := clk.code(t, secret)
	res, _ := try("guess", code)
	expect(t, res, http.StatusUnprocessableEntity)
	res, page = try("password-阿猫", "000000")
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "验证码不对", page, `class="field-err"`)
	lacksText(t, "验证码不对", page, "密码不正确")
	res, _ = try("password-阿猫", "")
	expect(t, res, http.StatusUnprocessableEntity)
	if mustUser(t, e, "bob").Role != user.RoleMember {
		t.Fatal("还没确认")
	}
	res, _ = try("password-阿猫", code) // 前面密码输错的那次没用掉它
	goesTo(t, "两样都对", res, "/u/bob")
	clk.off.Add(int64(16 * time.Minute))
	res, _ = try("password-阿猫", codes[0])
	goesTo(t, "用恢复码", res, "/u/bob")
}

// 偷了会话的人不能先绑一个自己的第三方账号，再用它登录来绕过确认；没有密码的管理员要重新登录。
func TestConfirmOAuth(t *testing.T) {
	t.Setenv("SUNKENSTAR_OAUTH_GITHUB_SECRET", "github-secret")
	e := newEnvArgs(t, "--base-url", "http://forum.test", "--oauth-github-id", "github-id")
	clk := newTFClock(e)
	fake := newFakeOAuth(t)
	e.web.SetOAuthBase(fake.srv.URL)
	who := map[string]any{"id": 1001, "login": "octocat"}
	mails := []map[string]any{{"email": "octo@example.com", "primary": true, "verified": true}}
	admin, alice := regUser(t, e, "阿猫"), regUser(t, e, "alice")

	clk.off.Add(int64(16 * time.Minute))
	res, page := e.do(admin, "GET", "/oauth/github?next=%2Fsettings", nil, nil)
	expect(t, res, http.StatusForbidden)
	contains(t, "管理员绑定", page, "绑定第三方账号", "confirm_password", `href="/settings/login"`)
	res, _ = e.do(admin, "POST", "/oauth/github", url.Values{"confirm_password": {"password-阿猫"}}, nil)
	goesTo(t, "确认完", res, "/settings/login?confirmed=1#oauth")
	_, page = e.do(admin, "GET", "/settings/login?confirmed=1", nil, nil)
	contains(t, "设置页", page, "请再次点击绑定")
	for what, c := range map[string]*http.Client{"确认过的管理员": admin, "普通用户": alice, "游客登录": e.client(false)} {
		res, _ = e.do(c, "GET", "/oauth/github", nil, nil)
		if loc := res.Header.Get("Location"); res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(loc, fake.srv.URL) {
			t.Errorf("%s应该直接去 GitHub：%d %q", what, res.StatusCode, loc)
		}
	}
	res, _ = e.do(alice, "POST", "/oauth/github", url.Values{}, nil)
	expect(t, res, http.StatusForbidden)

	// 用 GitHub 注册、没有密码的人当了管理员。
	octo := e.client(false)
	signIn := func(c *http.Client, ip string) *http.Response {
		t.Helper()
		res, _ := e.do(c, "GET", "/oauth/github", nil, from(ip))
		res, _ = e.do(c, "GET", fake.authorize(res.Header.Get("Location"), who, mails), nil, from(ip))
		return res
	}
	goesTo(t, "第一次用 GitHub", signIn(octo, "203.0.113.1"), "/oauth/signup")
	e.do(octo, "POST", "/oauth/signup", url.Values{"username": {"octocat"}}, from("203.0.113.1"))
	e.do(admin, "POST", "/u/octocat/role", url.Values{"role": {"admin"}}, nil)
	if mustUser(t, e, "octocat").Role != user.RoleAdmin {
		t.Fatal("octocat 应该是管理员了")
	}
	clk.off.Add(int64(16 * time.Minute))
	for path, form := range map[string]url.Values{
		"/u/alice/role": {"role": {"admin"}}, "/settings/password": {"new_password": {"password-evil"}}, "/settings/2fa/setup": {},
	} {
		form.Set("confirm_password", "")
		res, page = e.do(octo, "POST", path, form, nil)
		expect(t, res, http.StatusForbidden)
		contains(t, path, page, "你的账号未设置密码", `action="/logout"`)
		lacksText(t, path, page, `name="confirm_password"`)
	}
	res, body := e.do(octo, "POST", "/settings/passkeys/options", url.Values{"name": {"x"}}, map[string]string{"Accept": "application/json"})
	expect(t, res, http.StatusForbidden)
	contains(t, "添加 Passkey", body, "重新登录")
	if mustUser(t, e, "octocat").PasswordHash != "" || mustUser(t, e, "alice").Role != user.RoleMember {
		t.Fatal("没确认就做了")
	}
	e.do(octo, "POST", "/logout", nil, nil)
	goesTo(t, "重新登录", signIn(octo, "203.0.113.2"), "/")
	res, _ = e.do(octo, "POST", "/u/alice/role", url.Values{"role": {"moderator"}}, nil)
	goesTo(t, "重新登录以后", res, "/u/alice")
}

// 站长设了外部图床：传图按钮传的图照常显示，别的网站上的还是点了才加载。
func TestForeignImagesOwnHost(t *testing.T) {
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"url":"https://pics.example.com/up.png"}`)
	}))
	defer host.Close()
	e := newEnvArgs(t, "--upload-storage", "imghost", "--imghost-url", host.URL, "--imghost-result", "url")
	regUser(t, e, "阿猫")
	alice, bob := regUser(t, e, "alice"), regUser(t, e, "bob")
	send := func(body string) string {
		t.Helper()
		res, page := e.do(alice, "POST", "/messages/bob", url.Values{"body": {body}}, map[string]string{"HX-Request": "true"})
		expect(t, res, http.StatusOK)
		return page
	}
	// 还没人传过图：不认识这个网站。
	contains(t, "没传过图", send("![](https://pics.example.com/up.png)"), "img-held")
	res, up := e.upload(alice, "a.png", testPNG(t, 20, 20, color.RGBA{200, 80, 40, 255}))
	expect(t, res, http.StatusOK)
	contains(t, "传图", up.URL, "https://pics.example.com/")
	lacksText(t, "传过以后", send("![]("+up.URL+")"), "img-held")
	_, page := e.do(bob, "GET", "/messages/alice", nil, nil)
	lacksText(t, "收到的", page, "img-held")
	contains(t, "别的网站", send("![](https://evil.example/x.png)"), "img-held")
}
