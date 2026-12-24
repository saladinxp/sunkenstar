package webpush

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func dec(t *testing.T, s string) []byte {
	t.Helper()
	b, err := b64.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// RFC 8291 附录 A 的例子，一个字节都不能差。
func TestSealRFC8291(t *testing.T) {
	once, err := ecdh.P256().NewPrivateKey(dec(t, "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	if err != nil {
		t.Fatal(err)
	}
	s := Sub{
		Key:  dec(t, "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"),
		Auth: dec(t, "BTBZMqHH6r4Tts7J_aSIgg"),
	}
	got, err := seal(s, []byte("When I grow up, I want to be a watermelon"), once, dec(t, "DGv6ra1nlYgDCS1FRnbzlw"))
	if err != nil {
		t.Fatal(err)
	}
	want := "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
	if b64.EncodeToString(got) != want {
		t.Fatalf("加密的结果和标准里的例子不一样：\n%s", b64.EncodeToString(got))
	}
	if _, err := seal(s, make([]byte, MaxPayload+1), once, make([]byte, 16)); err == nil {
		t.Fatal("太长的该报错")
	}
	if b, err := seal(s, make([]byte, MaxPayload), once, make([]byte, 16)); err != nil || len(b) != recordSize {
		t.Fatalf("最长的正好 4096 字节：%d %v", len(b), err)
	}
}

func TestKeys(t *testing.T) {
	k, err := NewKeys()
	if err != nil {
		t.Fatal(err)
	}
	secret, err := k.Secret()
	if err != nil {
		t.Fatal(err)
	}
	k2, err := ParseKeys(secret)
	if err != nil || k2.Public() != k.Public() {
		t.Fatalf("存了再读不一样：%v", err)
	}
	h, err := k.sign("https://push.example.com/abc?x=1", "https://bbs.example.com", time.Unix(1700000000, 0))
	if err != nil {
		t.Fatal(err)
	}
	tok, pub, ok := strings.Cut(strings.TrimPrefix(h, "vapid t="), ", k=")
	p := strings.Split(tok, ".")
	if !ok || len(p) != 3 || pub != k.Public() {
		t.Fatalf("头不对：%s", h)
	}
	var c struct {
		Aud, Sub string
		Exp      int64
	}
	if err := json.Unmarshal(dec(t, p[1]), &c); err != nil || c.Aud != "https://push.example.com" || c.Exp != 1700000000+12*3600 || c.Sub != "https://bbs.example.com" {
		t.Fatalf("内容不对：%+v %v", c, err)
	}
	sum := sha256.Sum256([]byte(p[0] + "." + p[1]))
	sig := dec(t, p[2])
	key, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), dec(t, pub))
	if err != nil || len(sig) != 64 || !ecdsa.Verify(key, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("签名验不过")
	}
}

func TestCheckAndSend(t *testing.T) {
	d, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	good := Sub{Endpoint: "https://fcm.googleapis.com/fcm/send/abc", Key: d.PublicKey().Bytes(), Auth: make([]byte, 16)}
	if err := good.Check(); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"updates.push.services.mozilla.com/wpush/v2/x", "wns2-by3p.notify.windows.com/w/?token=x", "web.push.apple.com/Qx"} {
		s := good
		if s.Endpoint = "https://" + h; s.Check() != nil {
			t.Errorf("%s 该收", h)
		}
	}
	for _, e := range []string{"", "http://fcm.googleapis.com/x", "https://127.0.0.1/x", "https://10.0.0.1/", "https://localhost/", "https://redis:6379/", "https://a.example.com:8443/", "https://u:p@fcm.googleapis.com/", "https://evil.example.com/fcm.googleapis.com", "https://fcm.googleapis.com.evil.example.com/x", "https://xpush.apple.com/", "https://fcm.googleapis.com:8443/", "https://a.example.com/" + strings.Repeat("x", 2000)} {
		s := good
		s.Endpoint = e
		if s.Check() == nil {
			t.Errorf("%.40q 不该收", e)
		}
	}
	bad := good
	bad.Key = make([]byte, 65)
	if bad.Check() == nil {
		t.Error("公钥不对也收了")
	}

	status := 201
	var got *http.Request
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, "nope")
	}))
	defer srv.Close()
	k, _ := NewKeys()
	good.Endpoint = srv.URL + "/secret-path"
	send := func() error {
		return k.Send(context.Background(), srv.Client(), good, "https://bbs.example.com", []byte("hi"), time.Hour)
	}
	if err := send(); err != nil {
		t.Fatal(err)
	}
	if got.Header.Get("TTL") != "3600" || got.Header.Get("Content-Encoding") != "aes128gcm" || len(body) != 86+2+1+16 {
		t.Fatalf("请求不对：%v %d", got.Header, len(body))
	}
	for _, status = range []int{404, 410} {
		if err := send(); !errors.Is(err, ErrGone) {
			t.Fatalf("%d：%v", status, err)
		}
	}
	status = 403
	if err := send(); err == nil || errors.Is(err, ErrGone) || !strings.Contains(err.Error(), "403") || strings.Contains(err.Error(), "secret-path") {
		t.Fatalf("403：%v", err)
	}
	srv.Close()
	if err := send(); err == nil || strings.Contains(err.Error(), "secret-path") {
		t.Fatalf("连不上时不该写出整个地址：%v", err)
	}
}
