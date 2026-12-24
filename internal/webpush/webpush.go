// Package webpush 把一条通知推到浏览器：网页关着、手机锁着也收得到。
//
// 浏览器开推送时给一个地址（谷歌、苹果、微软、Mozilla 各家的推送服务）和一对密钥，我们把内容加密以后 POST 过去，
// 它再转给那台设备。内容是端到端加密的（RFC 8291），推送服务只看得到是哪个站、多大。
// 请求里带着我们自己的签名（VAPID，RFC 8292），别人拿到地址也冒充不了。
//
// 都是标准库能做的，不另外引一个库。
package webpush

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/say"
)

const (
	recordSize = 4096
	// MaxPayload 是内容最多多少字节：各家的推送服务最多收 4096，去掉头、填充标记和校验的长度。
	MaxPayload = recordSize - 86 - 1 - 16

	tokenLife = 12 * time.Hour // 签名多久以内有效，标准里最多 24 小时
)

var (
	// ErrGone 表示这个地址没用了：那边关掉了推送、清了浏览器数据，或者卸载了。
	ErrGone = errors.New("webpush: subscription is gone")
	// ErrEndpoint 表示地址或者密钥不像样。
	ErrEndpoint = errors.New("webpush: bad subscription")
)

var b64 = base64.RawURLEncoding

// Keys 是这个站自己的一对密钥，第一次用到时生成，以后不能换：换了的话，大家都要重新开一次推送。
type Keys struct {
	priv   *ecdsa.PrivateKey
	public string
}

// NewKeys 生成一对。
func NewKeys() (*Keys, error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	return wrap(k)
}

// ParseKeys 从 String 存下来的读回来。
func ParseKeys(s string) (*Keys, error) {
	raw, err := b64.DecodeString(s)
	if err != nil {
		return nil, err
	}
	k, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
	if err != nil {
		return nil, err
	}
	return wrap(k)
}

func wrap(k *ecdsa.PrivateKey) (*Keys, error) {
	pub, err := k.PublicKey.Bytes()
	if err != nil {
		return nil, err
	}
	return &Keys{priv: k, public: b64.EncodeToString(pub)}, nil
}

// Secret 是要存起来的私钥。
func (k *Keys) Secret() (string, error) {
	raw, err := k.priv.Bytes()
	return b64.EncodeToString(raw), err
}

// Public 是给浏览器的公钥（applicationServerKey）。
func (k *Keys) Public() string { return k.public }

// Sub 是浏览器开推送时给的东西。
type Sub struct {
	Endpoint string
	Key      []byte // p256dh：那台设备的公钥，65 字节
	Auth     []byte // 16 字节
}

// services 是各家浏览器的推送服务，. 开头的是后缀。Edge、Opera、三星这些用谷歌或者微软的。
//
// 只认这几家：地址是浏览器给的，谁都能编一个。随便什么都连的话，藏在 Cloudflare 这类 CDN 后面的站，
// 编一个指向自己服务器的地址就能看到它真正的 IP。
var services = []string{
	"fcm.googleapis.com", "android.googleapis.com", "jmt17.google.com",
	".push.services.mozilla.com", ".notify.windows.com", ".push.apple.com",
}

func known(host string) bool {
	host = strings.ToLower(host)
	for _, s := range services {
		if host == s || s[0] == '.' && strings.HasSuffix(host, s) {
			return true
		}
	}
	return false
}

// Check 看它像不像样：是哪一家推送服务的地址，密钥对不对。
func (s Sub) Check() error {
	u, err := url.Parse(s.Endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Port() != "" && u.Port() != "443" || len(s.Endpoint) > 2000 {
		return ErrEndpoint
	}
	if !known(u.Hostname()) || len(s.Auth) != 16 {
		return ErrEndpoint
	}
	if _, err := ecdh.P256().NewPublicKey(s.Key); err != nil {
		return ErrEndpoint
	}
	return nil
}

// Send 推一条。from 是出了问题时推送服务能找到我们的地方（https 地址或者 mailto:）。
// 地址没用了返回 ErrGone，这一条就该删掉了。
func (k *Keys) Send(ctx context.Context, c *http.Client, s Sub, from string, payload []byte, ttl time.Duration) error {
	body, err := encrypt(s, payload)
	if err != nil {
		return err
	}
	auth, err := k.sign(s.Endpoint, from, time.Now())
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.Endpoint, bytes.NewReader(body))
	if err != nil {
		return ErrEndpoint
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", strconv.Itoa(int(ttl.Seconds())))
	req.Header.Set("Urgency", "normal")
	res, err := c.Do(req)
	if err != nil {
		// 出错信息里有整个地址，那是能推给他的凭据，不写进日志
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return say.Errorf("%s：%w", req.URL.Host, err)
	}
	defer res.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(res.Body, 300))
	switch {
	case res.StatusCode/100 == 2:
		return nil
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone:
		return ErrGone
	}
	return say.Errorf("%s 回了 %d：%s", req.URL.Host, res.StatusCode, strings.TrimSpace(string(msg)))
}

// sign 写出 Authorization 头：一个 ES256 的 JWT 和公钥。
func (k *Keys) sign(endpoint, from string, now time.Time) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", ErrEndpoint
	}
	claims, err := json.Marshal(map[string]any{"aud": u.Scheme + "://" + u.Host, "exp": now.Add(tokenLife).Unix(), "sub": from})
	if err != nil {
		return "", err
	}
	head := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + b64.EncodeToString(claims)
	sum := sha256.Sum256([]byte(head))
	r, s, err := ecdsa.Sign(rand.Reader, k.priv, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return fmt.Sprintf("vapid t=%s.%s, k=%s", head, b64.EncodeToString(sig), k.public), nil
}

func encrypt(s Sub, payload []byte) ([]byte, error) {
	once, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	return seal(s, payload, once, salt)
}

// seal 照 RFC 8291 加密成一整块。once 是只用一次的密钥。
func seal(s Sub, payload []byte, once *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	if len(payload) > MaxPayload {
		return nil, say.Errorf("推送的内容太长：%d 字节", len(payload))
	}
	peer, err := ecdh.P256().NewPublicKey(s.Key)
	if err != nil {
		return nil, ErrEndpoint
	}
	shared, err := once.ECDH(peer)
	if err != nil {
		return nil, ErrEndpoint
	}
	mine := once.PublicKey().Bytes()
	ikm, err := hkdf.Key(sha256.New, shared, s.Auth, "WebPush: info\x00"+string(s.Key)+string(mine), 32)
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	out := append([]byte{}, salt...)
	out = binary.BigEndian.AppendUint32(out, recordSize)
	out = append(out, byte(len(mine)))
	out = append(out, mine...)
	return gcm.Seal(out, nonce, append(bytes.Clone(payload), 2), nil), nil // 2 表示最后一块
}
