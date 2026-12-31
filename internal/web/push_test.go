package web_test

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sunkenstar/internal/ent/user"
)

// pushDev 是一台开了推送的设备，连着替它收信的推送服务：收到的当场解开。
type pushDev struct {
	t        *testing.T
	key      *ecdh.PrivateKey
	auth     []byte
	endpoint string
	got      chan map[string]any
	status   atomic.Int32
	calls    atomic.Int32
}

func newPushDev(t *testing.T, name string) *pushDev {
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	d := &pushDev{t: t, key: k, auth: []byte("0123456789abcdef"), endpoint: "https://fcm.googleapis.com/fcm/send/" + name, got: make(chan map[string]any, 100)}
	d.status.Store(201)
	return d
}

// json 是浏览器 JSON.stringify(PushSubscription) 的样子。
func (d *pushDev) json() string {
	b, _ := json.Marshal(map[string]any{"endpoint": d.endpoint, "expirationTime": nil, "keys": map[string]string{
		"p256dh": base64.RawURLEncoding.EncodeToString(d.key.PublicKey().Bytes()), "auth": base64.RawURLEncoding.EncodeToString(d.auth),
	}})
	return string(b)
}

func (d *pushDev) open(b []byte) map[string]any {
	salt, n := b[:16], int(b[20])
	from, sealed := b[21:21+n], b[21+n:]
	peer, err := ecdh.P256().NewPublicKey(from)
	if err != nil {
		d.t.Error(err)
		return nil
	}
	shared, _ := d.key.ECDH(peer)
	ikm, _ := hkdf.Key(sha256.New, shared, d.auth, "WebPush: info\x00"+string(d.key.PublicKey().Bytes())+string(from), 32)
	key, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, sealed, nil)
	if err != nil {
		d.t.Error("解不开：", err)
		return nil
	}
	var v map[string]any
	if err := json.Unmarshal(bytes.TrimSuffix(plain, []byte{2}), &v); err != nil {
		d.t.Error(err)
	}
	return v
}

func (d *pushDev) next(what string) map[string]any {
	d.t.Helper()
	select {
	case v := <-d.got:
		return v
	case <-time.After(10 * time.Second):
		d.t.Fatalf("%s：没推过来", what)
		return nil
	}
}

func (d *pushDev) none(what string) {
	d.t.Helper()
	select {
	case v := <-d.got:
		d.t.Fatalf("%s：不该推：%v", what, v)
	case <-time.After(400 * time.Millisecond):
	}
}

// pushNet 是假的推送服务：按地址找到设备。
type pushNet map[string]*pushDev

func (n pushNet) RoundTrip(r *http.Request) (*http.Response, error) {
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	d := n[r.URL.String()]
	d.calls.Add(1)
	if !strings.HasPrefix(r.Header.Get("Authorization"), "vapid t=") || r.Header.Get("TTL") == "" {
		d.t.Errorf("头不对：%v", r.Header)
	}
	st := int(d.status.Load())
	if st == 201 {
		d.got <- d.open(b)
	}
	return &http.Response{StatusCode: st, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
}

func pushPost(e *env, c *http.Client, do, body string) (int, map[string]any) {
	e.t.Helper()
	res, err := c.Post(e.srv.URL+"/push/"+do, "application/json", strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		e.t.Fatalf("/push/%s 回的不是 JSON：%d %.200s", do, res.StatusCode, b)
	}
	return res.StatusCode, v
}

// joinAs 注册一个中文名的人。
func joinAs(e *env, name, mail string) *http.Client {
	c := e.client(true)
	e.do(c, "POST", "/register", url.Values{"username": {name}, "email": {mail + "@example.com"}, "password": {"password-1"}}, nil)
	return c
}

func startPush(t *testing.T, e *env, wait time.Duration, devs ...*pushDev) {
	net := pushNet{}
	for _, d := range devs {
		net[d.endpoint] = d
	}
	e.web.SetPush(net, wait, 1500*time.Millisecond)
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	e.web.StartBackground(ctx)
}

func TestPush(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	phone := newPushDev(t, "phone")
	startPush(t, e, 30*time.Millisecond, phone)
	boss, cat, dog := joinAs(e, "站长", "boss"), joinAs(e, "阿猫", "cat"), joinAs(e, "小狗子", "dog")

	// 没登录、内容不对的
	if code, v := pushPost(e, e.client(true), "on", phone.json()); code != 401 || v["ok"] != false {
		t.Fatalf("没登录：%d %v", code, v)
	}
	for _, body := range []string{"", "{}", "[1]", `{"endpoint":"https://127.0.0.1/x","keys":{}}`, `{"endpoint":"http://push.example.com/","keys":{"p256dh":"AA","auth":"AA"}}`, `{"endpoint":"https://evil.example.com/","keys":{"p256dh":"AA","auth":"AA"}}`} {
		if code, v := pushPost(e, cat, "on", body); code != 400 && code != 422 || v["error"] == "" {
			t.Fatalf("%q：%d %v", body, code, v)
		}
	}
	if _, html := e.do(cat, "GET", "/notifications", nil, nil); !strings.Contains(html, "前往开启推送") {
		t.Fatal("通知页该提一句能开推送")
	}
	if code, v := pushPost(e, cat, "on", phone.json()); code != 200 {
		t.Fatalf("开：%d %v", code, v)
	}
	if _, html := e.do(cat, "GET", "/notifications", nil, nil); strings.Contains(html, "前往开启推送") {
		t.Fatal("开了就不用再提")
	}
	if code, v := pushPost(e, cat, "check", phone.json()); code != 200 || v["on"] != true {
		t.Fatalf("开了以后：%v", v)
	}
	if _, v := pushPost(e, dog, "check", phone.json()); v["on"] != false {
		t.Fatalf("别人看这台设备：%v", v)
	}

	// 回复：谁做了什么、哪个帖子、说了什么，点开是那一层；自己做的事不推给自己
	id := openThread(e, cat, "猫 <b>粮</b> 怎么选", "求推荐")
	path := "/t/" + strconv.Itoa(id)
	e.do(dog, "POST", path+"/reply", url.Values{"body": {"买**贵**的，||别买便宜的||"}}, nil)
	v := phone.next("回复")
	if v["t"] != "小狗子 回复了你的主题" && v["t"] != "小狗子 回复了你的楼层" && !strings.HasPrefix(v["t"].(string), "小狗子 ") {
		t.Fatalf("标题：%v", v)
	}
	if b := v["b"].(string); !strings.HasPrefix(b, "猫 <b>粮</b> 怎么选\n买贵的") || strings.Contains(b, "便宜") {
		t.Fatalf("正文要有帖子标题和说了什么，剧透盖住：%q", b)
	}
	if u := v["u"].(string); !strings.HasPrefix(u, "/") || !strings.Contains(u, strconv.Itoa(id)) || v["n"] != onIcon(t, e, "阿猫") || !strings.HasPrefix(v["i"].(string), "/site/app-192.png?v=") {
		t.Fatalf("%v", v)
	}
	phone.none("只推一次")

	// 私信只说是谁，不带内容
	e.do(dog, "POST", "/messages/"+url.PathEscape("阿猫"), url.Values{"body": {"这句话不能出现在锁屏上"}}, nil)
	v = phone.next("私信")
	if b, _ := json.Marshal(v); strings.Contains(string(b), "锁屏") || v["t"] != "小狗子 给你发了私信" || v["u"] != "/messages/"+url.PathEscape("小狗子") || v["n"] != onIcon(t, e, "阿猫") {
		t.Fatalf("%v", v)
	}

	// 试发
	if code, v := pushPost(e, cat, "test", phone.json()); code != 200 {
		t.Fatalf("%d %v", code, v)
	}
	if v = phone.next("试发"); v["t"] != "推送已开启" {
		t.Fatalf("%v", v)
	}

	// 那边说已经关掉了：删掉这一行，以后不再发
	phone.status.Store(410)
	if code, _ := pushPost(e, cat, "test", phone.json()); code != 409 {
		t.Fatalf("失效的设备：%d", code)
	}
	if n, _ := e.svc.CountPush(ctx, e.db.User.Query().Where(user.Username("阿猫")).OnlyX(ctx).ID); n != 0 {
		t.Fatal("失效的设备没删掉")
	}
	phone.status.Store(201)

	// 站长关掉以后：不推，也开不了，账号设置里没有这一节，隐私政策不提
	if _, html := e.do(cat, "GET", "/settings/privacy", nil, nil); !strings.Contains(html, `data-push="B`) || !strings.Contains(html, "添加到主屏幕") {
		t.Fatal("账号设置里该有推送一节")
	}
	if _, html := e.do(e.client(true), "GET", "/privacy", nil, nil); !strings.Contains(html, "推送由浏览器厂商") {
		t.Fatal("隐私政策要写明")
	}
	pushPost(e, cat, "on", phone.json())
	if res, _ := e.do(cat, "POST", "/admin/mail/push", url.Values{}, nil); res.StatusCode < 400 {
		t.Fatalf("用户改了后台的开关：%d", res.StatusCode)
	}
	if res, html := e.do(boss, "POST", "/admin/mail/push", url.Values{}, nil); res.StatusCode != 200 || !strings.Contains(html, "已保存并生效") {
		t.Fatalf("%d", res.StatusCode)
	}
	e.do(dog, "POST", path+"/reply", url.Values{"body": {"关闭后"}}, nil)
	phone.none("站长关掉以后")
	if code, v := pushPost(e, cat, "on", phone.json()); code != 403 || v["error"] != "站长已关闭推送。" {
		t.Fatalf("%d %v", code, v)
	}
	if _, html := e.do(cat, "GET", "/settings/privacy", nil, nil); strings.Contains(html, `id="push"`) {
		t.Fatal("关掉以后不该有这一节")
	}
	if _, html := e.do(e.client(true), "GET", "/privacy", nil, nil); strings.Contains(html, "推送由浏览器厂商") {
		t.Fatal("关掉以后隐私政策不该提")
	}
	e.do(boss, "POST", "/admin/mail/push", url.Values{"on": {"1"}}, nil)

	// 退出登录以后不再推
	e.do(dog, "POST", path+"/reply", url.Values{"body": {"又打开了"}}, nil)
	phone.next("又打开以后")
	e.do(cat, "POST", "/logout", nil, nil)
	e.do(dog, "POST", path+"/reply", url.Values{"body": {"退出以后"}}, nil)
	phone.none("退出登录以后")
}

// onIcon 是装到桌面以后图标上该有的数字：铃铛加信封，跟打开网页看到的一样（新勋章也算）。
func onIcon(t *testing.T, e *env, name string) float64 {
	t.Helper()
	ctx, u := context.Background(), mustUser(t, e, name)
	bell, err := e.svc.BellCount(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	dms, err := e.svc.DMUnread(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	return float64(bell + dms)
}

// 几件事挤在一起合成一条，每台设备都收到，字是那台设备开的时候的语言。
func TestPushMany(t *testing.T) {
	e := newEnv(t)
	phone, laptop := newPushDev(t, "phone"), newPushDev(t, "laptop")
	startPush(t, e, 1200*time.Millisecond, phone, laptop)
	cat, dog := joinAs(e, "阿猫", "cat"), joinAs(e, "小狗子", "dog")
	pushPost(e, cat, "on", phone.json())
	e.do(cat, "GET", "/lang/en", nil, nil)
	pushPost(e, cat, "on", laptop.json())
	id := openThread(e, cat, "攒着", "内容")
	for _, b := range []string{"一", "二", "三", "四"} {
		e.do(dog, "POST", "/t/"+strconv.Itoa(id)+"/reply", url.Values{"body": {b}}, nil)
	}
	v := phone.next("合成一条")
	if v["t"] != "沉星：4 条新消息" || strings.Count(v["b"].(string), "\n") != 2 || v["u"] != "/notifications" || v["n"] != onIcon(t, e, "阿猫") {
		t.Fatalf("%v", v)
	}
	if v = laptop.next("另一台"); v["t"] != "SunkenStar: 4 new" {
		t.Fatalf("%v", v)
	}
	phone.none("合成一条以后")
}

// 正开着网页的人，等一阵还没看才推。
func TestPushOnline(t *testing.T) {
	e := newEnv(t)
	phone := newPushDev(t, "phone")
	startPush(t, e, 30*time.Millisecond, phone)
	cat, dog := joinAs(e, "阿猫", "cat"), joinAs(e, "小狗子", "dog")
	pushPost(e, cat, "on", phone.json())
	id := openThread(e, cat, "开着网页", "内容")
	conn := e.live(cat, "/live")
	defer conn.res.Body.Close()
	at := time.Now()
	e.do(dog, "POST", "/t/"+strconv.Itoa(id)+"/reply", url.Values{"body": {"在吗"}}, nil)
	phone.next("一直没看")
	if d := time.Since(at); d < 1200*time.Millisecond {
		t.Fatalf("人在网页上，%v 就推了", d)
	}
	// 在网页上看过了的不推
	e.do(dog, "POST", "/t/"+strconv.Itoa(id)+"/reply", url.Values{"body": {"再来一句"}}, nil)
	e.do(cat, "POST", "/notifications/read-all", nil, nil)
	select {
	case v := <-phone.got:
		t.Fatalf("看过了还推：%v", v)
	case <-time.After(2 * time.Second):
	}
}

func TestManifestAndWorker(t *testing.T) {
	e := newEnvArgs(t, "--base-url", "https://forum.example.com/bbs")
	c := e.client(true)
	head := map[string]string{"X-Forwarded-Proto": "https"}
	_, html := e.do(c, "GET", "/bbs/login", nil, head)
	touch := regexp.MustCompile(`<link rel="apple-touch-icon" href="/bbs(/site/app-touch\.png\?v=[^"]+)"`).FindStringSubmatch(html)
	if touch == nil || !strings.Contains(html, `<link rel="manifest" href="/bbs/manifest.webmanifest"`) {
		t.Fatal("页面上没有这两行，或者没加子路径")
	}
	res, body := e.do(c, "GET", "/bbs/manifest.webmanifest", nil, head)
	expect(t, res, 200)
	var m struct {
		Name    string `json:"name"`
		Start   string `json:"start_url"`
		Scope   string `json:"scope"`
		Display string `json:"display"`
		Icons   []struct{ Src, Sizes, Purpose string }
	}
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatal(err)
	}
	if res.Header.Get("Content-Type") != "application/manifest+json" || m.Name != "沉星" || m.Start != "./" || m.Scope != "./" || m.Display != "standalone" || len(m.Icons) != 4 {
		t.Fatalf("%s %+v", res.Header.Get("Content-Type"), m)
	}
	icons := []string{touch[1], "/site/app-badge.png"}
	for _, i := range m.Icons {
		if strings.HasPrefix(i.Src, "/") {
			t.Fatalf("图标地址要写成相对的：%s", i.Src)
		}
		icons = append(icons, "/"+i.Src)
	}
	for _, u := range icons {
		res, body := e.do(c, "GET", "/bbs"+u, nil, head)
		expect(t, res, 200)
		img, err := png.Decode(strings.NewReader(body))
		if err != nil {
			t.Fatalf("%s：%v", u, err)
		}
		if n := img.Bounds().Dx(); !strings.Contains(u, strconv.Itoa(n)) && n != 180 && n != 96 {
			t.Errorf("%s 是 %d 像素", u, n)
		}
		_, _, _, a := img.At(0, 0).RGBA()
		if full := strings.Contains(u, "full") || strings.Contains(u, "touch"); full != (a == 0xffff) {
			t.Errorf("%s 角上的透明度不对：%d", u, a)
		}
		if long := strings.Contains(res.Header.Get("Cache-Control"), "immutable"); long != strings.Contains(u, "?v=") {
			t.Errorf("%s 的缓存：%s", u, res.Header.Get("Cache-Control"))
		}
	}
	if res, _ = e.do(c, "GET", "/bbs/site/app-9999.png", nil, head); res.StatusCode != 404 {
		t.Fatalf("没有的图标：%d", res.StatusCode)
	}
	res, body = e.do(c, "GET", "/bbs/sw.js", nil, head)
	expect(t, res, 200)
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/javascript") || strings.Contains(body, "/*T*/") || !strings.Contains(body, `"name":"沉星"`) || strings.Contains(res.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("sw.js：%v", res.Header)
	}
}
