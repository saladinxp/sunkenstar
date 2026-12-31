package web_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/fxamacker/cbor/v2"

	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// softKey 是测试用的软件 Passkey：P-256 密钥，"none" 证明，能生成注册和登录的响应。
type softKey struct {
	priv   *ecdsa.PrivateKey
	id     []byte
	handle []byte // 注册时记下的用户句柄，登录时发回去
	count  uint32
}

func newSoftKey(t *testing.T) *softKey {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return &softKey{priv: priv, id: id}
}

var b64 = base64.RawURLEncoding

func clientData(typ, challenge, origin string) []byte {
	b, _ := json.Marshal(map[string]any{"type": typ, "challenge": challenge, "origin": origin, "crossOrigin": false})
	return b
}

func authData(rpID string, flags byte, count uint32, attested []byte) []byte {
	h := sha256.Sum256([]byte(rpID))
	out := append(h[:], flags)
	out = binary.BigEndian.AppendUint32(out, count)
	return append(out, attested...)
}

// create 按服务器给的题目生成注册响应。
func (k *softKey) create(t *testing.T, options []byte, origin string) string {
	t.Helper()
	var o struct {
		PublicKey struct {
			Challenge string              `json:"challenge"`
			RP        struct{ ID string } `json:"rp"`
			User      struct{ ID string } `json:"user"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal(options, &o); err != nil {
		t.Fatalf("题目不是 JSON：%s", options)
	}
	var err error
	if k.handle, err = b64.DecodeString(o.PublicKey.User.ID); err != nil {
		t.Fatal(err)
	}
	cose, _ := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: k.priv.X.FillBytes(make([]byte, 32)), -3: k.priv.Y.FillBytes(make([]byte, 32))})
	attested := make([]byte, 16) // AAGUID 全零
	attested = binary.BigEndian.AppendUint16(attested, uint16(len(k.id)))
	attested = append(append(attested, k.id...), cose...)
	att, _ := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": authData(o.PublicKey.RP.ID, 0x45, 0, attested)})
	body, _ := json.Marshal(map[string]any{
		"id": b64.EncodeToString(k.id), "rawId": b64.EncodeToString(k.id), "type": "public-key",
		"clientExtensionResults": map[string]any{},
		"response": map[string]any{
			"clientDataJSON":    b64.EncodeToString(clientData("webauthn.create", o.PublicKey.Challenge, origin)),
			"attestationObject": b64.EncodeToString(att),
			"transports":        []string{"internal"},
		},
	})
	return string(body)
}

// get 按服务器给的题目生成登录响应，签名计数加一。
func (k *softKey) get(t *testing.T, options []byte, origin string) string {
	t.Helper()
	var o struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
			RPID      string `json:"rpId"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal(options, &o); err != nil {
		t.Fatalf("题目不是 JSON：%s", options)
	}
	k.count++
	ad := authData(o.PublicKey.RPID, 0x05, k.count, nil)
	cd := clientData("webauthn.get", o.PublicKey.Challenge, origin)
	sum := sha256.Sum256(cd)
	d := sha256.Sum256(append(append([]byte{}, ad...), sum[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, k.priv, d[:])
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{
		"id": b64.EncodeToString(k.id), "rawId": b64.EncodeToString(k.id), "type": "public-key",
		"clientExtensionResults": map[string]any{},
		"response": map[string]any{
			"clientDataJSON":    b64.EncodeToString(cd),
			"authenticatorData": b64.EncodeToString(ad),
			"signature":         b64.EncodeToString(sig),
			"userHandle":        b64.EncodeToString(k.handle),
		},
	})
	return string(body)
}

// post 发一个原样的请求体（JSON 或表单），用 localhost 当域名、指定的来源 IP。
func (e *env) post(c *http.Client, path, ip, contentType, body string) (*http.Response, []byte) {
	e.t.Helper()
	req, err := http.NewRequest("POST", e.srv.URL+path, strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Host = "localhost"
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Forwarded-For", ip)
	res, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, b
}

func jsonField(t *testing.T, b []byte, key string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("不是 JSON：%s", b)
	}
	v, _ := m[key].(string)
	return v
}

// TestPasskeys 测添加 Passkey、用它登录、删除，以及各种不该通过的情况。
func TestPasskeys(t *testing.T) {
	e := newEnv(t)
	const origin = "http://localhost"
	form := "application/x-www-form-urlencoded"
	local := map[string]string{"Host": "localhost"}
	// Go 的客户端按 Host 存取 Cookie：用 localhost 的人每个请求都要带上它。
	at := func(ip string) map[string]string {
		return map[string]string{"Host": "localhost", "X-Forwarded-For": ip}
	}
	alice := e.client(false)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-alice"}}, at("198.51.100.1"))
	bob := e.client(false)
	e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@example.com"}, "password": {"password-bob"}}, at("198.51.100.2"))
	carol := e.client(false)
	e.do(carol, "POST", "/register", url.Values{"username": {"carol"}, "email": {"carol@example.com"}, "password": {"password-carol"}}, map[string]string{"X-Forwarded-For": "198.51.100.3"})

	// 用 IP 打开时用不了 Passkey：设置页说明原因，登录页没有入口。
	_, page := e.do(carol, "GET", "/settings/login", nil, nil)
	if !strings.Contains(page, "Passkey 需要通过域名和 HTTPS 打开网站才能使用") || strings.Contains(page, "data-passkey-add") {
		t.Fatal("用 IP 访问时不能添加 Passkey")
	}
	if _, page = e.do(e.client(false), "GET", "/login", nil, nil); strings.Contains(page, "data-passkey-login") {
		t.Fatal("用 IP 访问时登录页没有 Passkey 入口")
	}
	// localhost 可以。
	if _, page = e.do(alice, "GET", "/settings/login", nil, local); !strings.Contains(page, "data-passkey-add") || !strings.Contains(page, "尚未添加 Passkey。") {
		t.Fatalf("localhost 上应该能添加 Passkey：%.600s", page)
	}
	if _, page = e.do(e.client(false), "GET", "/login", nil, local); !strings.Contains(page, "data-passkey-login") {
		t.Fatal("localhost 上登录页有 Passkey 入口")
	}
	if _, page = e.do(alice, "GET", "/u/alice", nil, local); !strings.Contains(page, `href="/settings"`) {
		t.Fatal("自己的主页上有账号设置的入口")
	}
	if res, _ := e.do(e.client(false), "GET", "/settings", nil, nil); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("没登录不能看账号设置：%d", res.StatusCode)
	}

	// 没开 JS 直接提交表单：回到设置页说明要开 JS。
	res, page := e.do(alice, "POST", "/settings/passkeys/options", url.Values{"name": {"手机"}, "password": {"password-alice"}}, local)
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(page, "添加 Passkey 须开启 JavaScript") || !strings.Contains(page, `value="手机"`) {
		t.Fatalf("没开 JS：%d", res.StatusCode)
	}
	// 密码不对、名字太长都不出题。
	res, b := e.post(alice, "/settings/passkeys/options", "198.51.100.10", form, "name=x&password=wrong")
	if res.StatusCode != http.StatusUnprocessableEntity || jsonField(t, b, "error") == "" {
		t.Fatalf("密码不对：%d %s", res.StatusCode, b)
	}
	res, b = e.post(alice, "/settings/passkeys/options", "198.51.100.11", form, "password=password-alice&name="+url.QueryEscape(strings.Repeat("长", 21)))
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(jsonField(t, b, "error"), "名字过长") {
		t.Fatalf("名字太长：%d %s", res.StatusCode, b)
	}

	// 出题：域名是 localhost，要求可发现凭据和用户验证。
	res, b = e.post(alice, "/settings/passkeys/options", "198.51.100.12", form, "password=password-alice&name="+url.QueryEscape("我的手机"))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("出题：%d %s", res.StatusCode, b)
	}
	for _, s := range []string{`"rp":{"name":"沉星","id":"localhost"}`, `"residentKey":"required"`, `"userVerification":"required"`} {
		if !strings.Contains(string(b), s) {
			t.Fatalf("题目里应该有 %s：%s", s, b)
		}
	}
	key := newSoftKey(t)
	cred := key.create(t, b, origin)
	res, b = e.post(alice, "/settings/passkeys", "198.51.100.12", "application/json", cred)
	if res.StatusCode != http.StatusOK || jsonField(t, b, "redirect") != "/settings/login?added=1#passkeys" {
		t.Fatalf("添加 Passkey：%d %s", res.StatusCode, b)
	}
	// 同一道题不能用两次。
	if res, b = e.post(alice, "/settings/passkeys", "198.51.100.12", "application/json", cred); res.StatusCode != http.StatusBadRequest || !strings.Contains(jsonField(t, b, "error"), "等待时间过长") {
		t.Fatalf("重复提交：%d %s", res.StatusCode, b)
	}
	_, page = e.do(alice, "GET", "/settings/login?added=1", nil, local)
	if !strings.Contains(page, "<b>我的手机</b>") || !strings.Contains(page, "尚未使用") || !strings.Contains(page, "已添加") {
		t.Fatal("设置页应该列出刚加的 Passkey")
	}

	// 再加一次同一个：题目里排除它；硬要提交也不行。
	_, b = e.post(alice, "/settings/passkeys/options", "198.51.100.13", form, "password=password-alice&name=again")
	if !strings.Contains(string(b), `"excludeCredentials":[{"type":"public-key","id":"`+b64.EncodeToString(key.id)+`"`) {
		t.Fatalf("题目要排除已经加过的：%s", b)
	}
	if res, b = e.post(alice, "/settings/passkeys", "198.51.100.13", "application/json", key.create(t, b, origin)); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(jsonField(t, b, "error"), "该 Passkey 已添加过") {
		t.Fatalf("重复添加：%d %s", res.StatusCode, b)
	}
	// 题目是谁要的就只能给谁用：bob 拿不到 alice 的题。
	if res, _ = e.post(bob, "/settings/passkeys", "198.51.100.14", "application/json", cred); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("没有题目时不能添加：%d", res.StatusCode)
	}

	// 登录：游客要题，用 Passkey 签名，登录后去 next。
	guest := e.client(false)
	res, b = e.post(guest, "/login/passkey/options", "198.51.100.20", form, "next="+url.QueryEscape("/u/alice"))
	if res.StatusCode != http.StatusOK || !strings.Contains(string(b), `"rpId":"localhost"`) || strings.Contains(string(b), "allowCredentials") {
		t.Fatalf("登录的题目：%d %s", res.StatusCode, b)
	}
	res, b = e.post(guest, "/login/passkey", "198.51.100.20", "application/json", key.get(t, b, origin))
	if res.StatusCode != http.StatusOK || jsonField(t, b, "redirect") != "/u/alice" {
		t.Fatalf("Passkey 登录：%d %s", res.StatusCode, b)
	}
	au, _ := e.svc.UserByName(t.Context(), "alice")
	if _, page = e.do(guest, "GET", "/", nil, local); !strings.Contains(page, `class="nav-user" href="/u/`+au.Username+`"`) {
		t.Fatal("Passkey 登录以后应该是 alice")
	}
	if _, page = e.do(guest, "GET", "/settings/login", nil, local); !strings.Contains(page, "上次使用") {
		t.Fatal("登录以后记下最近使用时间")
	}

	// 签名计数倒退（同一个计数再用一次）：可能被复制了，拒绝。
	k2 := *key
	k2.count--
	other := e.client(false)
	_, b = e.post(other, "/login/passkey/options", "198.51.100.21", form, "")
	if res, b = e.post(other, "/login/passkey", "198.51.100.21", "application/json", k2.get(t, b, origin)); res.StatusCode != http.StatusUnauthorized || !strings.Contains(jsonField(t, b, "error"), "可能被复制过") {
		t.Fatalf("签名计数倒退：%d %s", res.StatusCode, b)
	}
	// 没登记过的 Passkey。
	stranger := newSoftKey(t)
	stranger.handle = key.handle
	_, b = e.post(other, "/login/passkey/options", "198.51.100.22", form, "")
	if res, b = e.post(other, "/login/passkey", "198.51.100.22", "application/json", stranger.get(t, b, origin)); res.StatusCode != http.StatusUnauthorized || !strings.Contains(jsonField(t, b, "error"), "本站没有此 Passkey") {
		t.Fatalf("没登记的 Passkey：%d %s", res.StatusCode, b)
	}
	// 签名是别的钥匙签的（冒充 alice 的凭据 ID）。
	fake := newSoftKey(t)
	fake.id, fake.handle, fake.count = key.id, key.handle, key.count+5
	_, b = e.post(other, "/login/passkey/options", "198.51.100.23", form, "")
	if res, b = e.post(other, "/login/passkey", "198.51.100.23", "application/json", fake.get(t, b, origin)); res.StatusCode != http.StatusUnauthorized || !strings.Contains(jsonField(t, b, "error"), "验证未通过") {
		t.Fatalf("签名不对：%d %s", res.StatusCode, b)
	}
	// 来源不对（别的网站转发过来的签名）。
	_, b = e.post(other, "/login/passkey/options", "198.51.100.24", form, "")
	if res, _ = e.post(other, "/login/passkey", "198.51.100.24", "application/json", key.get(t, b, "https://evil.example")); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("来源不对：%d", res.StatusCode)
	}

	// 被封禁的人用 Passkey 也登录不了。
	admin, _ := e.svc.UserByName(t.Context(), "alice") // 第一个注册的是管理员，拿 bob 来封
	bu, _ := e.svc.UserByName(t.Context(), "bob")
	bk := newSoftKey(t)
	_, b = e.post(bob, "/settings/passkeys/options", "198.51.100.30", form, "password=password-bob&name=bob")
	if res, b = e.post(bob, "/settings/passkeys", "198.51.100.30", "application/json", bk.create(t, b, origin)); res.StatusCode != http.StatusOK {
		t.Fatalf("bob 添加 Passkey：%d %s", res.StatusCode, b)
	}
	if _, _, err := e.svc.Restrict(t.Context(), admin, bu.ID, forum.RestrictInput{Kind: user.BanKindBan, Duration: "forever", Reason: "刷屏"}); err != nil {
		t.Fatal(err)
	}
	_, b = e.post(other, "/login/passkey/options", "198.51.100.31", form, "")
	if res, b = e.post(other, "/login/passkey", "198.51.100.31", "application/json", bk.get(t, b, origin)); res.StatusCode != http.StatusForbidden || !strings.Contains(jsonField(t, b, "error"), "刷屏") {
		t.Fatalf("封禁的人：%d %s", res.StatusCode, b)
	}

	// 删除：别人的删不了，自己的删掉以后不能再用它登录。
	pks, _ := e.svc.Passkeys(t.Context(), au.ID)
	if len(pks) != 1 {
		t.Fatalf("alice 应该有 1 个 Passkey：%d", len(pks))
	}
	del := "/settings/passkeys/" + strconv.Itoa(pks[0].ID) + "/delete"
	if res, _ = e.do(carol, "POST", del, url.Values{}, nil); res.StatusCode != http.StatusNotFound {
		t.Fatalf("carol 不能删 alice 的 Passkey：%d", res.StatusCode)
	}
	if res, _ = e.do(alice, "POST", del, url.Values{}, local); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/settings/login?removed=1#passkeys" {
		t.Fatalf("删除：%d %s", res.StatusCode, res.Header.Get("Location"))
	}
	_, b = e.post(other, "/login/passkey/options", "198.51.100.32", form, "")
	if res, b = e.post(other, "/login/passkey", "198.51.100.32", "application/json", key.get(t, b, origin)); res.StatusCode != http.StatusUnauthorized || !strings.Contains(jsonField(t, b, "error"), "本站没有此 Passkey") {
		t.Fatalf("删掉的 Passkey：%d %s", res.StatusCode, b)
	}
}
