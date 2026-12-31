package web_test

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/config"
	"sunkenstar/internal/mail/mailtest"
)

// mailFormFor 是在后台填的表单：选"其他"，连本机的假服务器。
func mailFormFor(fs *mailtest.Server, kv ...string) url.Values {
	f := url.Values{
		"preset": {"other"}, "host": {fs.Host}, "port": {strconv.Itoa(fs.Port)}, "security": {"none"},
		"user": {"bot@example.com"}, "password": {"mail-secret-1"}, "from": {"noreply@example.com"}, "name": {""}, "verify": {"1"},
	}
	for i := 0; i < len(kv); i += 2 {
		f.Set(kv[i], kv[i+1])
	}
	return f
}

func (e *env) configFile() string {
	e.t.Helper()
	b, err := os.ReadFile(e.cfg.File)
	if err != nil && !os.IsNotExist(err) {
		e.t.Fatal(err)
	}
	return string(b)
}

func TestMailSettings(t *testing.T) {
	fs := mailtest.Start(t, mailtest.Options{User: "bot@example.com", Password: "mail-secret-1"})
	e := newEnvArgs(t, "--base-url", "https://forum.example.com")
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-1"}}, from("203.0.113.1"))
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-2"}}, from("203.0.113.2"))

	// 只有管理员能看、能改。
	for _, c := range []*http.Client{alice, e.client(true)} {
		for _, p := range []string{"/admin/mail", "/admin/mail/off"} {
			if res, html := e.do(c, "POST", p, mailFormFor(fs), nil); res.StatusCode == http.StatusOK && !strings.Contains(html, `name="login"`) {
				t.Fatalf("%s 不该让别人用：%d", p, res.StatusCode)
			}
		}
	}
	if e.web.WaitMail(context.Background()); e.configFile() != "" || fs.Count() != 0 {
		t.Fatal("别人提交的不该存，也不该连邮件服务器")
	}

	// 没配过：先选中 QQ 邮箱，登录页没有邮件登录。
	res, html := e.do(admin, "GET", "/admin/mail", nil, nil)
	expect(t, res, http.StatusOK)
	if !strings.Contains(html, "未配置") || !strings.Contains(html, `value="qq" data-kind="own" checked`) || strings.Contains(html, "/admin/mail/off") {
		t.Fatal("没配过时的页面不对")
	}
	if _, html = e.do(e.client(true), "GET", "/login", nil, nil); strings.Contains(html, "用邮件登录") {
		t.Fatal("没配邮件时没有邮件登录")
	}

	// 过了 15 分钟要再输一遍密码；填的东西带过去，接着就存了。
	now := time.Now()
	e.svc.Now = func() time.Time { return now.Add(time.Hour) }
	res, html = e.do(admin, "POST", "/admin/mail", mailFormFor(fs), nil)
	expect(t, res, http.StatusForbidden)
	if !strings.Contains(html, "如需修改邮件设置，请再次输入密码") || !strings.Contains(html, `href="/admin/mail"`) || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("应该先确认是本人")
	}
	if fs.Count() != 0 || e.configFile() != "" {
		t.Fatal("没确认之前不该发信、不该存")
	}
	res, html = e.do(admin, "POST", "/admin/mail", mailFormFor(fs, "confirm_password", "password-1"), nil)
	expect(t, res, http.StatusOK)
	if !strings.Contains(html, "测试邮件已发送到 cat@example.com，") || !strings.Contains(html, fs.Addr()+" · 发件人 沉星 &lt;noreply@example.com&gt;") {
		t.Fatalf("存好以后的页面不对")
	}
	if m := fs.Wait(t, 5*time.Second); m.To[0] != "cat@example.com" || m.User != "bot@example.com" {
		t.Fatalf("测试邮件：%+v", m)
	}
	if strings.Contains(html, "mail-secret-1") || !strings.Contains(html, "已保存") {
		t.Fatal("存着的密码不能放回页面上")
	}

	// 写进了配置文件，重启以后还是这样。
	if st, err := os.Stat(e.cfg.File); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("配置文件权限：%v %v", st, err)
	}
	c, err := config.Load([]string{"--data-dir", e.cfg.DataDir, "--base-url", "https://forum.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	want := config.MailSettings{Host: fs.Host, Port: fs.Port, Security: "none", User: "bot@example.com", Password: "mail-secret-1", From: "noreply@example.com", Verify: true}
	if c.Mail() != want {
		t.Fatalf("重启以后：%+v", c.Mail())
	}

	// 马上生效：登录页有邮件登录，新注册的人收到验证邮件，以前注册的不受影响。
	if _, html = e.do(e.client(true), "GET", "/login", nil, nil); !strings.Contains(html, "用邮件登录") {
		t.Fatal("配好以后登录页该有邮件登录")
	}
	bob := e.client(true)
	_, html = e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@example.com"}, "password": {"password-3"}}, from("203.0.113.3"))
	if m := fs.Wait(t, 5*time.Second); m.To[0] != "bob@example.com" || !strings.Contains(html, "verify-bar") {
		t.Fatalf("新注册的人该验证邮箱：%v", m.To)
	}
	if _, html = e.do(alice, "GET", "/", nil, nil); strings.Contains(html, "verify-bar") {
		t.Fatal("以前注册的人不受影响")
	}

	// 只改"要不要验证邮箱"：不用再发测试邮件，密码留空就是不改。没验证的人马上不受限制。
	f := mailFormFor(fs, "password", "")
	f.Del("verify")
	_, html = e.do(admin, "POST", "/admin/mail", f, nil)
	if !strings.Contains(html, "已保存并生效。</p>") || !strings.Contains(e.configFile(), "SUNKENSTAR_VERIFY_EMAIL=false") || !strings.Contains(e.configFile(), "mail-secret-1") {
		t.Fatalf("只改验证：\n%s", e.configFile())
	}
	fs.None(t, 200*time.Millisecond)
	if _, html = e.do(bob, "GET", "/", nil, nil); strings.Contains(html, "verify-bar") {
		t.Fatal("关掉验证以后不该再卡着没验证的人")
	}

	// 换了服务器或者用户名，存着的密码不能发过去。
	evil := mailtest.Start(t, mailtest.Options{User: "bot@example.com", Password: "mail-secret-1"})
	before := e.configFile()
	for _, kv := range [][]string{{"host", "localhost", "port", strconv.Itoa(evil.Port)}, {"user", "other@example.com"}} {
		res, html = e.do(admin, "POST", "/admin/mail", mailFormFor(fs, append(kv, "password", "")...), nil)
		expect(t, res, http.StatusUnprocessableEntity)
		if !strings.Contains(html, "请重新填写密码") {
			t.Fatalf("%v：应该要求重新填密码", kv)
		}
	}
	if evil.Count() != 0 || e.configFile() != before {
		t.Fatal("不该连新的服务器，也不该存")
	}

	// 密码填错了：说清楚原因，不存，原来的照用；刚填的留在表单里。硬要存也可以。
	res, html = e.do(admin, "POST", "/admin/mail", mailFormFor(fs, "password", "wrong-one"), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	for _, s := range []string{"测试邮件发送失败，设置尚未保存", "对方拒绝 bot@example.com 登录", "535 5.7.8 authentication failed", `value="wrong-one"`, `name="force"`} {
		if !strings.Contains(html, s) {
			_, at, _ := strings.Cut(html, "mail-fail")
			t.Fatalf("发不出去时页面上该有 %q：%.600s", s, at)
		}
	}
	if e.configFile() != before || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("发不出去时不该存")
	}
	_, frag := e.do(admin, "POST", "/admin/mail/test", nil, map[string]string{"HX-Request": "true"})
	if !strings.Contains(frag, "已发送") {
		t.Fatalf("原来的设置应该还能用：%s", frag)
	}
	fs.Wait(t, 5*time.Second)
	_, html = e.do(admin, "POST", "/admin/mail", mailFormFor(fs, "password", "wrong-one", "force", "1"), nil)
	if !strings.Contains(html, "已保存并生效。</p>") || !strings.Contains(e.configFile(), "wrong-one") {
		t.Fatal("硬要存的应该存下来")
	}
	// 没开脚本时点"发测试邮件"，结果显示在整页里。
	res, html = e.do(admin, "POST", "/admin/mail/test", nil, nil)
	expect(t, res, http.StatusOK)
	if !strings.Contains(html, "发送失败：对方拒绝") || !strings.Contains(html, "<html") {
		t.Fatal("没开脚本时也该看到结果")
	}

	// 关掉：配置文件里一项不留，登录页没有邮件登录，别的设置不动。
	if err := config.SaveFile(e.cfg.File, []config.Setting{{Key: "SUNKENSTAR_SITE_DESC", Value: "别的设置"}}); err != nil {
		t.Fatal(err)
	}
	_, html = e.do(admin, "POST", "/admin/mail/off", nil, nil)
	if s := e.configFile(); !strings.Contains(html, "邮件已关闭") || strings.Contains(s, "SMTP") || strings.Contains(s, "MAIL_FROM") || !strings.Contains(s, "别的设置") {
		t.Fatalf("关掉以后：\n%s", s)
	}
	if _, html = e.do(e.client(true), "GET", "/login", nil, nil); strings.Contains(html, "用邮件登录") {
		t.Fatal("关掉以后没有邮件登录")
	}

	// 密码不进日志。
	if l := e.logs.String(); strings.Contains(l, "mail-secret-1") || strings.Contains(l, "wrong-one") || !strings.Contains(l, "管理员改了邮件设置") {
		t.Fatalf("日志：\n%s", l)
	}
}

// 用环境变量或启动参数设的，在后台不能改：改了也不起作用，还可能把那边的密码发到别的服务器上。
func TestMailSettingsLocked(t *testing.T) {
	t.Setenv("SUNKENSTAR_SMTP_PASSWORD", "env-secret")
	e, fs := mailEnv(t, mailtest.Options{})
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-1"}}, nil)
	_, html := e.do(admin, "GET", "/admin/mail", nil, nil)
	if !strings.Contains(html, "--smtp-host") || !strings.Contains(html, "SUNKENSTAR_SMTP_PASSWORD") || strings.Contains(html, `name="preset"`) || strings.Contains(html, "/admin/mail/off") || strings.Contains(html, "env-secret") {
		t.Fatal("该说明是用什么设的，不给改")
	}
	evil := mailtest.Start(t, mailtest.Options{})
	f := mailFormFor(evil)
	f.Del("verify")
	_, html = e.do(admin, "POST", "/admin/mail", f, nil)
	if s := e.configFile(); !strings.Contains(html, "已保存") || evil.Count() != 0 || strings.Contains(s, "SMTP") || !strings.Contains(s, "SUNKENSTAR_VERIFY_EMAIL=false") {
		t.Fatalf("只该改要不要验证：\n%s", s)
	}
	if !strings.Contains(html, fs.Addr()) || e.svc.VerifyEmail.Load() {
		t.Fatal("服务器不该变，验证该关掉")
	}
	e.do(admin, "POST", "/admin/mail/off", nil, nil)
	if _, html = e.do(admin, "GET", "/admin/mail", nil, nil); !strings.Contains(html, fs.Addr()) {
		t.Fatal("关不掉用启动参数设的")
	}

	// 要不要验证也是启动参数设的：表单整个不显示，提交了也不变。
	e, _ = mailEnv(t, mailtest.Options{}, "--verify-email=true")
	admin = e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-1"}}, nil)
	if _, html = e.do(admin, "GET", "/admin/mail", nil, nil); strings.Contains(html, `id="mail-form"`) {
		t.Fatal("都锁着时没有表单")
	}
	e.do(admin, "POST", "/admin/mail", url.Values{}, nil)
	if !e.svc.VerifyEmail.Load() || e.configFile() != "" {
		t.Fatal("锁着的不该变")
	}
}

func TestMailSettingsForm(t *testing.T) {
	e := newEnvArgs(t, "--base-url", "https://forum.example.com")
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-1"}}, nil)
	for name, c := range map[string]struct {
		kv   []string
		want string
	}{
		"没选哪家":      {[]string{"preset", "x"}, "请先选择一家"},
		"QQ 不是邮箱":   {[]string{"preset", "qq", "user", "12345"}, "请填写完整的邮箱地址"},
		"QQ 没填密码":   {[]string{"preset", "qq", "user", "1@qq.com", "password", " "}, "请填写授权码、密钥或密码"},
		"Resend 发件": {[]string{"preset", "resend", "from", ""}, "请填写完整的邮箱地址"},
		"Brevo 登录名": {[]string{"preset", "brevo", "user", ""}, "登录名"},
		"服务器带网址":    {[]string{"host", "https://smtp.example.com"}, "不带 https://"},
		"端口":        {[]string{"port", "99999"}, "1 到 65535"},
		"加密方式":      {[]string{"security", "ssl3"}, "请选择加密方式"},
		"明文连外面":     {[]string{"host", "smtp.example.com"}, "不加密时密码会以明文传输"},
		"名字":        {[]string{"name", "a<b>"}, "或包含 < > 等符号"},
		"密码里有换行":    {[]string{"password", "a\nb"}, "请填写授权码、密钥或密码"},
	} {
		f := url.Values{"preset": {"other"}, "host": {"127.0.0.1"}, "port": {"1"}, "security": {"none"}, "user": {"u"}, "password": {"p"}, "from": {"a@example.com"}}
		for i := 0; i < len(c.kv); i += 2 {
			f.Set(c.kv[i], c.kv[i+1])
		}
		res, html := e.do(admin, "POST", "/admin/mail", f, nil)
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(html, strings.NewReplacer("<", "&lt;", ">", "&gt;").Replace(c.want)) || strings.Contains(html, "测试邮件发送失败") {
			t.Errorf("%s：%d，页面上该有 %q", name, res.StatusCode, c.want)
		}
	}
	if e.configFile() != "" {
		t.Error("填错了不该存")
	}

	// 选了哪一家，服务器和端口就用那一家的，收起来的几项不看；硬存下来看写了什么。
	for _, c := range []struct {
		kv   []string
		want config.MailSettings
		sel  string
	}{
		{[]string{"preset", "qq", "user", "1@qq.com", "password", "abc"},
			config.MailSettings{Host: "smtp.qq.com", Port: 465, Security: "tls", User: "1@qq.com", Password: "abc", From: "1@qq.com"}, "qq"},
		{[]string{"preset", "gmail", "user", "a@gmail.com", "password", "abcd efgh ijkl mnop", "name", "Acme, Inc."},
			config.MailSettings{Host: "smtp.gmail.com", Port: 465, Security: "tls", User: "a@gmail.com", Password: "abcdefghijklmnop", From: `"Acme, Inc." <a@gmail.com>`}, "gmail"},
		{[]string{"preset", "resend", "password", "re_1", "from", "no@example.com", "name", "沉星"},
			config.MailSettings{Host: "smtp.resend.com", Port: 465, Security: "tls", User: "resend", Password: "re_1", From: "沉星 <no@example.com>"}, "resend"},
		{[]string{"preset", "brevo", "user", "x@smtp-brevo.com", "password", "k", "from", "no@example.com"},
			config.MailSettings{Host: "smtp-relay.brevo.com", Port: 587, Security: "starttls", User: "x@smtp-brevo.com", Password: "k", From: "no@example.com"}, "brevo"},
		{[]string{"host", "smtp.example.com", "port", "", "security", "", "user", "me@example.com", "password", `p "$x" #1\`, "from", ""},
			config.MailSettings{Host: "smtp.example.com", Port: 465, Security: "tls", User: "me@example.com", Password: `p "$x" #1\`, From: "me@example.com"}, "other"},
		{[]string{"host", "127.0.0.1", "port", "25", "user", "", "password", "尚未使用"},
			config.MailSettings{Host: "127.0.0.1", Port: 25, Security: "none", From: "evil@example.com"}, "other"},
	} {
		f := url.Values{"preset": {"other"}, "host": {"evil.example.com"}, "port": {"1"}, "security": {"none"}, "from": {"evil@example.com"}, "force": {"1"}}
		for i := 0; i < len(c.kv); i += 2 {
			f.Set(c.kv[i], c.kv[i+1])
		}
		res, html := e.do(admin, "POST", "/admin/mail", f, nil)
		if res.StatusCode != http.StatusOK || !strings.Contains(html, `value="`+c.sel+`" data-kind="`) || !strings.Contains(regexpSel(html), c.sel) {
			t.Errorf("%v：%d，应该选中 %s，实际 %s", c.kv, res.StatusCode, c.sel, regexpSel(html))
		}
		got, err := config.Load([]string{"--data-dir", e.cfg.DataDir, "--base-url", "https://forum.example.com"})
		if err != nil {
			t.Fatal(err)
		}
		if got.Mail() != c.want {
			t.Errorf("%v：\n实际 %+v\n想要 %+v", c.kv, got.Mail(), c.want)
		}
	}
}

// regexpSel 是页面上选中的那一家。
func regexpSel(html string) string {
	i := strings.Index(html, `name="preset"`)
	for i >= 0 {
		tag, _, _ := strings.Cut(html[i:], ">")
		if strings.HasSuffix(tag, " checked") {
			_, v, _ := strings.Cut(tag, `value="`)
			v, _, _ = strings.Cut(v, `"`)
			return v
		}
		n := strings.Index(html[i+1:], `name="preset"`)
		if n < 0 {
			break
		}
		i += 1 + n
	}
	return ""
}

func TestMailSettingsNoBase(t *testing.T) {
	fs := mailtest.Start(t, mailtest.Options{})
	e := newEnv(t)
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-1"}}, nil)
	_, html := e.do(admin, "GET", "/admin/mail", nil, nil)
	if !strings.Contains(html, `href="/admin/site#base"`) || strings.Contains(html, `id="mail-form"`) {
		t.Fatal("没设对外网址时该先说清楚")
	}
	res, _ := e.do(admin, "POST", "/admin/mail", mailFormFor(fs), nil)
	if expect(t, res, http.StatusUnprocessableEntity); fs.Count() != 0 || e.configFile() != "" {
		t.Fatal("没设对外网址时不能存")
	}
}

// 配置文件写不进去：设置不换，页面上说为什么。
func TestMailSettingsWriteFails(t *testing.T) {
	fs := mailtest.Start(t, mailtest.Options{User: "bot@example.com", Password: "mail-secret-1"})
	e := newEnvArgs(t, "--base-url", "https://forum.example.com")
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-1"}}, nil)
	if err := os.Mkdir(e.cfg.File, 0o700); err != nil { // 占住文件名，root 跑测试时改权限不管用
		t.Fatal(err)
	}
	res, html := e.do(admin, "POST", "/admin/mail", mailFormFor(fs), nil)
	expect(t, res, http.StatusInternalServerError)
	if !strings.Contains(html, "保存失败，设置未更改") || !strings.Contains(html, "未配置") || e.svc.VerifyEmail.Load() {
		t.Fatal("写不进去时不该换上新设置")
	}
}
