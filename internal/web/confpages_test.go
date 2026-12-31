package web_test

import (
	"image/color"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sunkenstar/internal/config"
	"sunkenstar/internal/s3/s3test"
)

// confEnv 是一个有管理员的站，对外网址是 http://forum.test。
func confEnv(t *testing.T, args ...string) (*env, *http.Client) {
	t.Helper()
	e := newEnvArgs(t, append([]string{"--base-url", "http://forum.test"}, args...)...)
	admin := e.client(false)
	res, _ := e.do(admin, "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-1"}}, from("203.0.113.1"))
	expect(t, res, http.StatusSeeOther)
	return e, admin
}

// reload 照现在的配置文件重新读一遍，像重启了一样。
func (e *env) reload(args ...string) *config.Config {
	e.t.Helper()
	c, err := config.Load(append([]string{"--data-dir", e.cfg.DataDir, "--base-url", "http://forum.test"}, args...))
	if err != nil {
		e.t.Fatal(err)
	}
	return c
}

func vals(kv ...string) url.Values {
	f := url.Values{}
	for i := 0; i < len(kv); i += 2 {
		f.Set(kv[i], kv[i+1])
	}
	return f
}

var confPosts = []string{
	"/admin/signin/oauth/qq", "/admin/signin/oauth/qq/off", "/admin/signin/sms", "/admin/signin/sms/off",
	"/admin/captcha/turnstile", "/admin/captcha/turnstile/off", "/admin/storage", "/admin/backup/settings",
	"/admin/site/url", "/admin/site/locale", "/admin/update/mode",
	"/admin/database/move", "/admin/database/move/switch",
}

// 只有管理员能改；要紧的几样过了 15 分钟要再输一遍密码。
func TestConfGuards(t *testing.T) {
	e, admin := confEnv(t)
	alice := regUser(t, e, "alice")
	form := vals("id", "1", "secret", "2", "mode", "auto", "lang", "en", "max", "0", "file", "0", "keep", "0")
	for _, p := range confPosts {
		for who, c := range map[string]*http.Client{"普通用户": alice, "查看验证框能否正常显示": e.client(false)} {
			if res, _ := e.do(c, "POST", p, form, nil); res.StatusCode != http.StatusForbidden && res.StatusCode != http.StatusNotFound && !strings.HasPrefix(location(res), "/login") {
				t.Errorf("%s %s：%d %s", who, p, res.StatusCode, location(res))
			}
		}
	}
	now := time.Now()
	e.svc.Now = func() time.Time { return now.Add(time.Hour) }
	for _, p := range confPosts {
		if p == "/admin/site/locale" { // 改语言不要紧
			continue
		}
		res, html := e.do(admin, "POST", p, form, nil)
		if res.StatusCode != http.StatusForbidden || !strings.Contains(html, "请再次输入密码") {
			t.Errorf("%s 该先确认是本人：%d", p, res.StatusCode)
		}
	}
	if e.configFile() != "" {
		t.Errorf("都不该存：\n%s", e.configFile())
	}
	res, _ := e.do(admin, "POST", "/admin/signin/oauth/myspace", vals("id", "1", "secret", "2", "confirm_password", "password-1"), nil)
	expect(t, res, http.StatusNotFound)
}

func TestConfOAuth(t *testing.T) {
	e, admin := confEnv(t)
	f := &fakeCN{openID: "OPENID-1", nick: "小猫"}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	e.web.SetOAuthBase(f.srv.URL)
	guest := e.client(false)
	if _, html := e.do(guest, "GET", "/login", nil, nil); strings.Contains(html, "/oauth/qq") {
		t.Fatal("没配时不该有 QQ")
	}
	_, html := e.do(admin, "GET", "/admin/signin", nil, nil)
	contains(t, "没配时的后台", html, `action="/admin/signin/oauth/qq#oauth-qq"`, "http://forum.test/oauth/qq/callback", "https://connect.qq.com/manage.html")
	lacksText(t, "没配时的后台", html, "/admin/signin/oauth/qq/off")

	const post = "/admin/signin/oauth/qq"
	for _, c := range []struct{ id, secret, want string }{
		{"", "x", "ID 未填写"}, {"qq-id", "", "密钥未填写"}, {"qq\x01id", "x", "ID 未填写"},
	} {
		res, html := e.do(admin, "POST", post, vals("id", c.id, "secret", c.secret), nil)
		expect(t, res, http.StatusUnprocessableEntity)
		contains(t, "填错时", html, c.want, `value="qq" checked`)
	}
	// 出错的页面停在只收提交的地址上：换语言要回到这一页，不能跳到 404。
	_, html = e.do(admin, "POST", post, vals("id", ""), nil)
	contains(t, "出错的页面", html, `href="/lang/en?next=%2Fadmin%2Fsignin"`)
	res, _ := e.do(admin, "POST", post, vals("id", " qq-id ", "secret", "qq-secret"), nil)
	goesTo(t, "存 QQ", res, "/admin/signin?done=qq")
	_, html = e.do(admin, "GET", location(res), nil, nil)
	contains(t, "存好以后", html, "登录页已显示此按钮", `value="qq-id"`, "已保存", "/admin/signin/oauth/qq/off")
	lacksText(t, "存好以后", html, `value="qq-secret"`)

	// 不用重启，真的能登录。
	_, html = e.do(guest, "GET", "/login", nil, nil)
	contains(t, "登录页", html, "/oauth/qq")
	res, _ = e.do(guest, "GET", "/oauth/qq", nil, nil)
	to, err := url.Parse(location(res))
	if err != nil || !strings.HasPrefix(location(res), f.srv.URL) || to.Query().Get("client_id") != "qq-id" {
		t.Fatalf("该去 QQ：%s", location(res))
	}
	res, _ = e.do(guest, "GET", "/oauth/qq/callback?code=good&state="+to.Query().Get("state"), nil, nil)
	expect(t, res, http.StatusSeeOther)
	if strings.Contains(location(res), "e=") {
		t.Fatalf("登录没成功：%s", location(res))
	}

	// 只改 ID 不填密钥：不能把存着的密钥配给别的应用。ID 没变就接着用。
	res, html = e.do(admin, "POST", post, vals("id", "other", "secret", ""), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "换了 ID", html, "请重新填写密钥")
	res, _ = e.do(admin, "POST", post, vals("id", "qq-id", "secret", ""), nil)
	expect(t, res, http.StatusSeeOther)
	if c := e.reload(); c.OAuthQQID != "qq-id" || c.OAuthQQSecret != "qq-secret" {
		t.Fatalf("重启以后：%q %q", c.OAuthQQID, c.OAuthQQSecret)
	}

	res, _ = e.do(admin, "POST", post+"/off", vals("id", "qq-id"), nil)
	goesTo(t, "关掉", res, "/admin/signin?done=off")
	if _, html = e.do(guest, "GET", "/login", nil, nil); strings.Contains(html, "/oauth/qq") || strings.Contains(e.configFile(), "OAUTH") {
		t.Fatalf("关掉以后：\n%s", e.configFile())
	}
	res, _ = e.do(guest, "GET", "/oauth/qq", nil, nil)
	expect(t, res, http.StatusNotFound)
}

func TestConfOAuthNoBase(t *testing.T) {
	e := newEnv(t)
	admin := e.client(false)
	e.do(admin, "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-1"}}, nil)
	_, html := e.do(admin, "GET", "/admin/signin", nil, nil)
	contains(t, "没设对外网址", html, `href="/admin/site#base"`)
	lacksText(t, "没设对外网址", html, "/admin/signin/oauth/")
	if e.do(admin, "POST", "/admin/signin/oauth/qq", vals("id", "1", "secret", "2"), nil); e.configFile() != "" {
		t.Fatal("没设对外网址不能存")
	}
}

// 用环境变量设的：说清楚在哪改，提交了也不动。
func TestConfLocked(t *testing.T) {
	t.Setenv("SUNKENSTAR_OAUTH_QQ_ID", "env-id")
	t.Setenv("SUNKENSTAR_OAUTH_QQ_SECRET", "env-secret")
	t.Setenv("SUNKENSTAR_TURNSTILE_SITE_KEY", "env-site")
	t.Setenv("SUNKENSTAR_TURNSTILE_SECRET", "env-ts-secret")
	t.Setenv("SUNKENSTAR_S3_REGION", "auto")
	t.Setenv("SUNKENSTAR_BACKUP_S3_PREFIX", "x/")
	e, admin := confEnv(t, "--update", "notify", "--timezone", "UTC")
	for path, want := range map[string]string{
		"/admin/signin": "SUNKENSTAR_OAUTH_QQ_ID、SUNKENSTAR_OAUTH_QQ_SECRET", "/admin/captcha": "SUNKENSTAR_TURNSTILE_SITE_KEY、SUNKENSTAR_TURNSTILE_SECRET",
		"/admin/storage": "SUNKENSTAR_S3_REGION", "/admin/backup": "SUNKENSTAR_BACKUP_S3_PREFIX", "/admin/update": "--update", "/admin/site": "--timezone",
	} {
		res, html := e.do(admin, "GET", path, nil, nil)
		expect(t, res, http.StatusOK)
		contains(t, path, html, want)
		lacksText(t, path, html, "env-secret", "env-ts-secret")
	}
	for path, form := range map[string]url.Values{
		"/admin/signin/oauth/qq": vals("id", "a", "secret", "b"), "/admin/signin/oauth/qq/off": nil,
		"/admin/captcha/turnstile": vals("site_key", "a", "secret", "b"), "/admin/captcha/turnstile/off": nil,
		"/admin/update/mode": vals("mode", "auto"),
	} {
		res, _ := e.do(admin, "POST", path, form, nil)
		expect(t, res, http.StatusSeeOther)
	}
	if s := e.configFile(); strings.Contains(s, "OAUTH") || strings.Contains(s, "TURNSTILE") || strings.Contains(s, "UPDATE") {
		t.Fatalf("锁住的不该写进文件：\n%s", s)
	}
	// 只有一部分锁住：别的照样能改。
	res, _ := e.do(admin, "POST", "/admin/storage", vals("max", "3", "file", "20", "kind", "s3"), nil)
	goesTo(t, "只改大小", res, "/admin/storage?done=saved")
	res, _ = e.do(admin, "POST", "/admin/backup/settings", vals("keep", "4", "remote", "1", "bucket", "b"), nil)
	goesTo(t, "只改份数", res, "/admin/backup?done=saved#bak-set")
	res, _ = e.do(admin, "POST", "/admin/site/locale", vals("lang", "en"), nil)
	expect(t, res, http.StatusSeeOther)
	c := e.reload("--timezone", "UTC")
	if c.UploadMaxMB != 3 || c.FileMaxMB != 20 || c.UploadStorage != config.StorageLocal || c.BackupKeep != 4 || c.BackupS3Bucket != "" || c.Lang != "en" {
		t.Fatalf("%+v", c)
	}
}

func TestConfSMS(t *testing.T) {
	e, admin := confEnv(t)
	f := &fakeSMS{}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	e.web.SetSMSURL(srv.URL)
	_, html := e.do(admin, "GET", "/admin/signin", nil, nil)
	contains(t, "没配时", html, `value="aliyun" checked`, `id="sms"`)
	lacksText(t, "没配时", html, "/admin/sms/test", `value="phone" checked`)

	res, html := e.do(admin, "POST", "/admin/signin/sms", vals("provider", "tencent", "params", "min"), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if n := strings.Count(html, "此项必填。"); n != 4 { // 密钥 ID、签名、模板、SdkAppId
		t.Errorf("该有 4 项没填，实际 %d", n)
	}
	contains(t, "没填全", html, "密钥未填写", "只能填写 code 或 code,min")
	form := vals("provider", "aliyun", "key_id", "sms-key-id", "key_secret", "sms-key-secret", "sign", "【沉星】", "app_id", "关闭后用户无法看到", "params", "乱写")
	res, _ = e.do(admin, "POST", "/admin/signin/sms", form, nil)
	goesTo(t, "存短信", res, "/admin/signin?done=sms#sms")
	c := e.reload()
	if s, err := c.SMS(); err != nil || s.Sign != "沉星" || s.KeySecret != "sms-key-secret" || c.SMSAppID != "" || c.SMSParams != "" {
		t.Fatalf("%+v %v", s, err)
	}
	guest := e.client(false)
	_, html = e.do(guest, "GET", "/login", nil, nil)
	contains(t, "登录页", html, "/login/phone")
	res, html = askCode(t, e, guest, "/login/phone", "13800138000")
	if f.count() != 1 || res.StatusCode >= 400 {
		t.Fatalf("该发出一条：%d %d\n%s", f.count(), res.StatusCode, html)
	}
	f.code(t, "13800138000")

	// 换一家要重新填密钥；换了以后，一分钟只能发一条的限制还在。
	form.Set("key_secret", "")
	form.Set("provider", "aliyun-sms")
	form.Set("template", "SMS_1")
	form.Set("params", "code")
	res, html = e.do(admin, "POST", "/admin/signin/sms", form, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "换一家", html, "请重新填写密钥")
	form.Set("provider", "aliyun")
	form.Set("sign", "沉星")
	res, _ = e.do(admin, "POST", "/admin/signin/sms", form, nil)
	expect(t, res, http.StatusSeeOther)
	if askCode(t, e, e.client(false), "/login/phone", "13800138000"); f.count() != 1 {
		t.Fatal("改了设置以后，同一个号码还是要等一分钟")
	}

	res, _ = e.do(admin, "POST", "/admin/signin/sms/off", form, nil)
	goesTo(t, "关掉短信", res, "/admin/signin?done=off")
	res, _ = e.do(guest, "GET", "/login/phone", nil, nil)
	expect(t, res, http.StatusNotFound)
	if s := e.configFile(); strings.Contains(s, "SMS") {
		t.Fatalf("关掉以后：\n%s", s)
	}
}

func TestConfTurnstile(t *testing.T) {
	e, admin := confEnv(t)
	f := &fakeTurnstile{}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	e.web.SetTurnstileURL(srv.URL)
	const post = "/admin/captcha/turnstile"
	res, html := e.do(admin, "POST", post, vals("site_key", "site", "secret", "wrong"), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "secret 不对", html, "Cloudflare 不接受此 secret", `name="force" value="1"`, `value="wrong"`)
	if e.configFile() != "" || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("没通过不该存")
	}
	res, html = e.do(admin, "POST", post, vals("site_key", "same", "secret", "same"), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "填了同一个", html, "两个输入框填写的内容相同")

	res, _ = e.do(admin, "POST", post, vals("site_key", "site", "secret", "test-secret"), nil)
	goesTo(t, "存 Turnstile", res, "/admin/captcha?done=turnstile")
	captchaSet(t, e, "auto", "register")
	_, html = e.do(e.client(false), "GET", "/register", nil, nil)
	contains(t, "注册页", html, turnstileScript, `data-captcha="site"`)

	srv.Close() // 连不上 Cloudflare：说清楚，能照样存
	res, html = e.do(admin, "POST", post, vals("site_key", "site2", "secret", "s2"), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "连不上", html, "无法连接 Cloudflare")
	res, _ = e.do(admin, "POST", post, vals("site_key", "site2", "secret", "s2", "force", "1"), nil)
	expect(t, res, http.StatusSeeOther)
	if c := e.reload(); c.TurnstileSiteKey != "site2" || c.TurnstileSecret != "s2" {
		t.Fatalf("%q %q", c.TurnstileSiteKey, c.TurnstileSecret)
	}
	res, _ = e.do(admin, "POST", post+"/off", nil, nil)
	goesTo(t, "去掉", res, "/admin/captcha?done=off")
	if _, html = e.do(e.client(false), "GET", "/register", nil, nil); strings.Contains(html, turnstileScript) || !strings.Contains(html, "captcha_token") {
		t.Fatal("去掉以后该用图形验证码")
	}
}

// 图片从本机换到对象存储，再换回来：先试一张，不用重启，两边的老图片都还看得到。
func TestConfStorage(t *testing.T) {
	e, admin := confEnv(t)
	bucket := s3test.New()
	t.Cleanup(bucket.Close)
	var private atomic.Bool
	private.Store(true)
	public := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, ok := bucket.Object(strings.TrimPrefix(r.URL.Path, "/"))
		if private.Load() || !ok {
			http.Error(w, "AccessDenied", http.StatusForbidden)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(public.Close)
	e.web.SetImageClient(public.Client())
	_, first := e.upload(admin, "a.png", testPNG(t, 20, 20, color.RGBA{1, 2, 3, 255}))

	const post = "/admin/storage"
	form := func(kv ...string) url.Values {
		f := vals("max", "5", "file", "0", "covers", "1", "kind", "s3", "endpoint", bucket.URL, "region", "auto", "bucket", bucket.Bucket,
			"key", bucket.AccessKey, "secret", bucket.SecretKey, "public", public.URL)
		for i := 0; i < len(kv); i += 2 {
			f.Set(kv[i], kv[i+1])
		}
		return f
	}
	for want, kv := range map[string][]string{
		"请填写 0 到 100 的整数":   {"max", "200"},
		"请填写 https 开头的完整地址": {"public", "http://img.example.com"},
		"需要注明桶所在的区域":        {"endpoint", ""},
		"请填写 http 或 https":  {"endpoint", "s3.example.com"},
		"此项必填":              {"bucket", ""},
		"密钥未填写":             {"secret", ""},
	} {
		res, html := e.do(admin, "POST", post, form(kv...), nil)
		expect(t, res, http.StatusUnprocessableEntity)
		contains(t, "填错时", html, want)
	}
	// 桶没有打开公开读：传得上去，访客看不到。什么都不留下，也不存。
	res, html := e.do(admin, "POST", post, form(), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "打不开", html, "以及图片访问地址是否正确", "HTTP 403", `name="force"`)
	res, html = e.do(admin, "POST", post, form("secret", "wrong"), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "密钥不对", html, "图片上传失败")
	if e.configFile() != "" || len(bucket.Keys()) != 0 {
		t.Fatalf("不该存，也不该留下东西：%v\n%s", bucket.Keys(), e.configFile())
	}

	private.Store(false)
	res, _ = e.do(admin, "POST", post, form(), nil)
	goesTo(t, "换到对象存储", res, "/admin/storage?done=tested")
	if len(bucket.Keys()) != 0 {
		t.Fatalf("试的那张要删掉：%v", bucket.Keys())
	}
	_, html = e.do(admin, "GET", location(res), nil, nil)
	contains(t, "存好以后", html, "已上传一张测试图片", `value="s3" checked`)
	lacksText(t, "存好以后", html, bucket.SecretKey)
	res, second := e.upload(admin, "b.png", testPNG(t, 20, 20, color.RGBA{9, 9, 9, 255}))
	expect(t, res, http.StatusOK)
	if len(bucket.Keys()) != 1 {
		t.Fatalf("新图片该在桶里：%v", bucket.Keys())
	}
	see := func(what string) {
		t.Helper()
		res, _ := e.do(e.client(false), "GET", first.URL, nil, nil)
		if res.StatusCode != http.StatusOK {
			t.Errorf("%s：本机的老图片 %d", what, res.StatusCode)
		}
		res, _ = e.do(e.client(false), "GET", second.URL, nil, nil)
		if want := public.URL + strings.TrimPrefix(second.URL, "/uploads"); location(res) != want {
			t.Errorf("%s：桶里的图片跳到 %q，想要 %q", what, location(res), want)
		}
	}
	see("用着对象存储")

	// 换回本机：桶里的老图片还看得到，设置留着，重启以后也一样。
	res, _ = e.do(admin, "POST", post, vals("max", "0", "file", "0", "kind", "local"), nil)
	goesTo(t, "换回本机", res, "/admin/storage?done=saved")
	see("换回本机")
	res, out := e.upload(admin, "c.png", testPNG(t, 20, 20, color.RGBA{7, 7, 7, 255}))
	if res.StatusCode < 400 {
		t.Errorf("填 0 就是不让传：%+v", out)
	}
	if c := e.reload(); c.UploadMaxMB != 0 || c.UploadStorage != config.StorageLocal || c.S3PublicURL != public.URL || c.S3SecretKey != bucket.SecretKey {
		t.Fatalf("重启以后：%+v", c)
	}

	// 再换过去：密钥不用重填；接口地址变了就要。
	res, html = e.do(admin, "POST", post, form("secret", "", "endpoint", "https://evil.example.com"), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "换了接口地址", html, "请重新填写密钥")
	res, _ = e.do(admin, "POST", post, form("secret", ""), nil)
	goesTo(t, "再换过去", res, "/admin/storage?done=tested")
}

func TestConfImageHost(t *testing.T) {
	e, admin := confEnv(t)
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte("<html>登录"))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"url":"` + srv.URL + `/x.png"}}`))
	}))
	t.Cleanup(srv.Close)
	e.web.SetImageClient(srv.Client())
	// 上传用的是普通客户端，不认测试的证书：换一个 http 的接口，返回的地址还是 https 的。
	api := httptest.NewServer(srv.Config.Handler)
	t.Cleanup(api.Close)
	form := vals("max", "5", "file", "0", "kind", "imghost", "ih_url", api.URL, "ih_result", "data.url", "ih_header", "不像请求头")
	res, html := e.do(admin, "POST", "/admin/storage", form, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "请求头写错", html, "名字: 内容")
	form.Set("ih_header", "Authorization: Bearer tok-1")
	res, html = e.do(admin, "POST", "/admin/storage", form, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "打开的不是图片", html, srv.URL+"/x.png", "text/html")
	form.Set("force", "1")
	res, _ = e.do(admin, "POST", "/admin/storage", form, nil)
	goesTo(t, "照样存", res, "/admin/storage?done=saved")
	_, html = e.do(admin, "GET", "/admin/storage", nil, nil)
	lacksText(t, "存好以后", html, "tok-1")
	// 令牌只给原来那一家：换了图床又没填，就当新的那家不用令牌，不会把存着的发过去。
	var got []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"data":{"url":"` + srv.URL + `/x.png"}}`))
	}))
	t.Cleanup(other.Close)
	form.Set("ih_header", "")
	form.Set("ih_url", other.URL+"/up")
	form.Del("force")
	res, _ = e.do(admin, "POST", "/admin/storage", form, nil)
	expect(t, res, http.StatusUnprocessableEntity) // 打开的不是图片
	if len(got) != 1 || got[0] != "" {
		t.Fatalf("不该带着令牌：%q", got)
	}
	form.Set("force", "1")
	res, _ = e.do(admin, "POST", "/admin/storage", form, nil)
	goesTo(t, "换成不用令牌的", res, "/admin/storage?done=saved")
	if c := e.reload(); c.ImgHostHeader != "" || c.ImgHostURL != other.URL+"/up" {
		t.Fatalf("%q %q", c.ImgHostHeader, c.ImgHostURL)
	}
}

func TestConfBackup(t *testing.T) {
	e, admin := confEnv(t)
	srv := s3test.New()
	t.Cleanup(srv.Close)
	const post = "/admin/backup/settings"
	form := func(kv ...string) url.Values {
		f := vals("keep", "3", "remote", "1", "endpoint", srv.URL, "region", "auto", "bucket", srv.Bucket, "prefix", "", "key", srv.AccessKey,
			"secret", srv.SecretKey, "remote_keep", "5", "images", "1")
		for i := 0; i < len(kv); i += 2 {
			f.Set(kv[i], kv[i+1])
		}
		return f
	}
	for want, kv := range map[string][]string{
		"请填写 0 到 1000 的整数": {"keep", "-1"}, "此项必填": {"key", "", "secret", ""}, "密钥未填写": {"secret", ""},
		"不能包含 ..": {"prefix", "../x"}, "需要注明桶所在的区域": {"endpoint", ""},
	} {
		res, html := e.do(admin, "POST", post, form(kv...), nil)
		expect(t, res, http.StatusUnprocessableEntity)
		contains(t, "填错时", html, want)
	}
	res, html := e.do(admin, "POST", post, form("secret", "wrong"), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "密钥不对", html, "测试未通过", `name="force"`)
	if e.configFile() != "" {
		t.Fatal("没通过不该存")
	}
	res, _ = e.do(admin, "POST", post, form(), nil)
	goesTo(t, "存备份", res, "/admin/backup?done=tested#bak-set")
	if len(srv.Keys()) != 0 {
		t.Fatalf("试的文件要删掉：%v", srv.Keys())
	}
	_, html = e.do(admin, "GET", "/admin/backup", nil, nil)
	contains(t, "存好以后", html, "每次备份完成后上传一份", `value="backups/"`)
	lacksText(t, "存好以后", html, srv.SecretKey)

	// 马上生效：备份完真的传过去了。
	e.do(admin, "POST", "/admin/backup", nil, nil)
	deadline := time.Now().Add(10 * time.Second)
	for len(srv.Keys()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("备份一直没传过去")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if k := srv.Keys(); !strings.HasPrefix(k[0], "backups/sunkenstar-backup-") {
		t.Fatalf("%v", k)
	}

	// 只改份数，不用再试；备份的桶不能拿去放图片。
	srv.SetFail("PUT /", 500)
	res, _ = e.do(admin, "POST", post, form("keep", "9", "secret", ""), nil)
	goesTo(t, "只改份数", res, "/admin/backup?done=saved#bak-set")
	res, html = e.do(admin, "POST", "/admin/storage", vals("max", "5", "file", "0", "kind", "s3", "endpoint", srv.URL, "bucket", srv.Bucket, "key", "k", "secret", "s", "public", "https://img.example.com"), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "图片放备份的桶", html, "此桶正在用于存放备份")

	// 关掉：桶名去掉，别的留着。
	res, _ = e.do(admin, "POST", post, form("remote", "", "secret", "", "keep", "9"), nil)
	goesTo(t, "关掉", res, "/admin/backup?done=saved#bak-set")
	if c := e.reload(); c.BackupS3Bucket != "" || c.BackupS3AccessKey != srv.AccessKey || c.BackupKeep != 9 || c.BackupS3Keep != 5 {
		t.Fatalf("%+v", c)
	}
	_, html = e.do(admin, "GET", "/admin/backup", nil, nil)
	contains(t, "关掉以后", html, "异地暂无备份")
}

// 备份和图片用同一个账号：只填桶名就行；不能是同一个桶。
func TestConfBackupShared(t *testing.T) {
	srv := s3test.New()
	t.Cleanup(srv.Close)
	e, admin := confEnv(t)
	res, _ := e.do(admin, "POST", "/admin/storage", vals("max", "5", "file", "0", "kind", "s3", "endpoint", srv.URL, "bucket", "images", "key", srv.AccessKey, "secret", srv.SecretKey, "public", "https://img.example.com", "force", "1"), nil)
	expect(t, res, http.StatusSeeOther)
	_, html := e.do(admin, "GET", "/admin/backup", nil, nil)
	contains(t, "备份页", html, "此处只需填写桶名")
	form := vals("keep", "7", "remote", "1", "bucket", "images", "remote_keep", "30")
	res, html = e.do(admin, "POST", "/admin/backup/settings", form, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "同一个桶", html, "此桶用于存放图片")
	form.Set("bucket", srv.Bucket)
	res, _ = e.do(admin, "POST", "/admin/backup/settings", form, nil)
	goesTo(t, "只填桶名", res, "/admin/backup?done=tested#bak-set")
	if s := e.configFile(); strings.Contains(s, "BACKUP_S3_ACCESS") || strings.Contains(s, "BACKUP_S3_VIRTUAL") || strings.Contains(s, "BACKUP_S3_ENDPOINT") {
		t.Errorf("沿用图片那边的不该另外写：\n%s", s)
	}
}

func TestConfLocaleAndUpdate(t *testing.T) {
	e, admin := confEnv(t)
	if bak, upd := e.web.Clocks(); bak.Location() != e.svc.Zone() || upd.Location() != e.svc.Zone() {
		t.Errorf("启动时就该按站点时区算钟点：%v %v", bak, upd)
	}
	_, html := e.do(admin, "GET", "/admin/site", nil, nil)
	contains(t, "站名和外观", html, `action="/admin/site/locale#locale"`, "东京 (UTC+09:00)", "与服务器一致 (UTC")
	res, _ := e.do(admin, "POST", "/admin/site/locale", vals("lang", "en", "timezone", "Asia/Tokyo"), nil)
	goesTo(t, "改语言", res, "/admin/site?done=1")
	if e.svc.Zone().String() != "Asia/Tokyo" {
		t.Errorf("时区：%v", e.svc.Zone())
	}
	if bak, upd := e.web.Clocks(); bak.Location().String() != "Asia/Tokyo" || upd.Location().String() != "Asia/Tokyo" {
		t.Errorf("自动备份、自动升级的钟点也该跟着换：%v %v", bak, upd)
	}
	if _, html = e.do(e.client(false), "GET", "/login", nil, nil); !strings.Contains(html, `<html lang="en"`) {
		t.Error("没说要哪种语言的人该看到英文")
	}
	for _, bad := range []url.Values{vals("lang", "fr"), vals("lang", "en", "timezone", "Mars/Base")} {
		res, _ = e.do(admin, "POST", "/admin/site/locale", bad, nil)
		expect(t, res, http.StatusBadRequest)
	}
	if c := e.reload(); c.Lang != "en" || c.Timezone != "Asia/Tokyo" {
		t.Errorf("%q %q", c.Lang, c.Timezone)
	}

	res, _ = e.do(admin, "POST", "/admin/update/mode", vals("mode", "maybe"), nil)
	expect(t, res, http.StatusBadRequest)
	res, _ = e.do(admin, "POST", "/admin/update/mode", vals("mode", "auto"), nil)
	goesTo(t, "改升级方式", res, "/admin/update?saved=1#upd-mode")
	_, html = e.do(admin, "GET", "/admin/update?saved=1", nil, nil)
	contains(t, "升级页", html, `value="auto" checked`)
	if !strings.Contains(e.configFile(), "SUNKENSTAR_UPDATE=auto") {
		t.Errorf("\n%s", e.configFile())
	}

	// 升级前备不备份：默认备份；没勾的框浏览器不交，有 has_backup 才算是要关掉。
	contains(t, "默认先备份", html, `name="backup" value="1" checked`)
	if c := e.reload(); !c.UpdateBackup {
		t.Error("没提到备份的提交不能把备份关掉")
	}
	res, _ = e.do(admin, "POST", "/admin/update/mode", vals("mode", "auto", "has_backup", "1"), nil)
	goesTo(t, "关掉升级前的备份", res, "/admin/update?saved=1#upd-mode")
	if c := e.reload(); c.UpdateBackup || c.Update != "auto" {
		t.Errorf("\n%s", e.configFile())
	}
	if _, html = e.do(admin, "GET", "/admin/update", nil, nil); strings.Contains(html, `name="backup" value="1" checked`) {
		t.Error("关掉了还勾着")
	}
	_, html = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "管理日志", html, "Back up the database before upgrading") // 上面把站点改成英文了
	res, _ = e.do(admin, "POST", "/admin/update/mode", vals("mode", "auto", "has_backup", "1", "backup", "1"), nil)
	goesTo(t, "再打开", res, "/admin/update?saved=1#upd-mode")
	if c := e.reload(); !c.UpdateBackup {
		t.Errorf("\n%s", e.configFile())
	}
}

// 升完以后，还开着的页面来问进度：让它整页重开，不能只给它一块新版的内容（样式还是旧版的）。
func TestUpdatePanelRefresh(t *testing.T) {
	e, admin := confEnv(t)
	res, html := e.do(admin, "GET", "/admin/update", nil, map[string]string{"HX-Request": "true"})
	if res.Header.Get("HX-Refresh") != "true" || strings.TrimSpace(html) != "" {
		t.Errorf("没在升级时该整页重开：%q\n%s", res.Header.Get("HX-Refresh"), html)
	}
	if res, html = e.do(admin, "GET", "/admin/update", nil, nil); res.Header.Get("HX-Refresh") != "" || !strings.Contains(html, `id="update"`) {
		t.Error("直接打开的不该再重开")
	}
}

// 一样用环境变量或参数设的，另一样还能在后台改。
func TestUpdateModeLocked(t *testing.T) {
	e, admin := confEnv(t, "--update", "notify")
	_, html := e.do(admin, "GET", "/admin/update", nil, nil)
	contains(t, "升级方式锁住", html, "--update", `name="backup"`)
	if strings.Contains(html, `name="mode"`) {
		t.Error("锁住的不该能选")
	}
	res, _ := e.do(admin, "POST", "/admin/update/mode", vals("mode", "auto", "has_backup", "1"), nil)
	goesTo(t, "只改备份", res, "/admin/update?saved=1#upd-mode")
	if s := e.configFile(); strings.Contains(s, "SUNKENSTAR_UPDATE=") || !strings.Contains(s, "SUNKENSTAR_UPDATE_BACKUP=false") {
		t.Errorf("\n%s", s)
	}

	e, admin = confEnv(t, "--update-backup=false")
	_, html = e.do(admin, "GET", "/admin/update", nil, nil)
	contains(t, "备份锁住", html, "--update-backup", `name="mode"`, `name="backup" value="1" checked disabled`)
	res, _ = e.do(admin, "POST", "/admin/update/mode", vals("mode", "off", "has_backup", "1", "backup", "1"), nil)
	goesTo(t, "只改方式", res, "/admin/update?saved=1#upd-mode")
	if s := e.configFile(); strings.Contains(s, "UPDATE_BACKUP") || !strings.Contains(s, "SUNKENSTAR_UPDATE=off") {
		t.Errorf("\n%s", s)
	}

	e, admin = confEnv(t, "--update", "off", "--update-backup=false")
	_, html = e.do(admin, "GET", "/admin/update", nil, nil)
	contains(t, "都锁住", html, "--update、--update-backup")
	if strings.Contains(html, `action="/admin/update/mode`) {
		t.Error("都改不了就不用显示表单")
	}
	res, _ = e.do(admin, "POST", "/admin/update/mode", vals("mode", "auto", "has_backup", "1"), nil)
	goesTo(t, "都改不了", res, "/admin/update#upd-mode")
	if s := e.configFile(); s != "" {
		t.Errorf("锁住的不该写进文件：\n%s", s)
	}
}

// 配置文件写不进去：不换上，说清楚为什么，填的东西还在。
func TestConfWriteFails(t *testing.T) {
	e, admin := confEnv(t)
	if err := os.Mkdir(e.cfg.File, 0o700); err != nil {
		t.Fatal(err)
	}
	srv := s3test.New()
	t.Cleanup(srv.Close)
	for path, c := range map[string]struct {
		form url.Values
		keep string
	}{
		"/admin/signin/oauth/qq":   {vals("id", "keep-1", "secret", "x"), "keep-1"},
		"/admin/signin/sms":        {vals("provider", "aliyun", "key_id", "keep-2", "key_secret", "x", "sign", "s"), "keep-2"},
		"/admin/captcha/turnstile": {vals("site_key", "keep-3", "secret", "x", "force", "1"), "keep-3"},
		"/admin/storage":           {vals("max", "33", "file", "0", "kind", "local"), `value="33"`},
		"/admin/backup/settings":   {vals("keep", "44"), `value="44"`},
		"/admin/site/locale":       {vals("lang", "en", "timezone", "Asia/Tokyo"), `value="Asia/Tokyo" selected`},
		"/admin/update/mode":       {vals("mode", "auto"), `value="auto" checked`},
	} {
		res, html := e.do(admin, "POST", path, c.form, nil)
		if res.StatusCode != http.StatusInternalServerError {
			t.Errorf("%s：%d", path, res.StatusCode)
		}
		contains(t, path, html, "保存失败，设置未更改", c.keep)
	}
	guest := e.client(false)
	if _, html := e.do(guest, "GET", "/login", nil, nil); strings.Contains(html, "/oauth/qq") || strings.Contains(html, "/login/phone") || strings.Contains(html, `<html lang="en"`) {
		t.Error("写不进去时不该换上")
	}
}
