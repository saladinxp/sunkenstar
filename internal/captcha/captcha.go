// Package captcha 是论坛自带的图形验证码：一张图里几个歪歪扭扭的数字，不连任何外部服务。
//
// 服务器不存"哪张图是什么答案"：令牌里有随机编号、签发时间、给哪张表单用和签名，答案和图都用密钥从令牌算出来。
// 密钥每次启动随机生成，重启以后旧的图作废，换一张就行。用过的编号记在内存里，一张图只能猜一次，猜错也作废。
package captcha

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"strings"
	"sync"
	"time"

	"sunkenstar/internal/say"
)

const (
	// TTL 是一张图能用多久。写长帖子要时间，给得宽一些。
	TTL = time.Hour
	// Digits 是图里有几个数字。
	Digits = 5
	// 不用 0 和 1：歪了以后容易和别的认混。
	alphabet = "23456789"

	idLen  = 12
	macLen = 16
)

var (
	ErrMissing = say.New("captcha: 没有填")
	ErrExpired = say.New("captcha: 过期或者用过了")
	ErrWrong   = say.New("captcha: 填错了")
)

// Maker 签发和核对图形验证码。
type Maker struct {
	Now func() time.Time

	key [32]byte

	mu    sync.Mutex
	used  map[[idLen]byte]int64 // 用过的编号 → 签发时间，过期以后清掉
	swept int64
}

func New() *Maker {
	m := &Maker{Now: time.Now, used: map[[idLen]byte]int64{}}
	rand.Read(m.key[:]) // Go 1.24 起不会失败
	return m
}

// token 是拆开的令牌。
type token struct {
	id   [idLen]byte
	at   int64
	head []byte // 编号和时间，签名和答案都从它算
}

func (m *Maker) mac(use, place string, head []byte) []byte {
	h := hmac.New(sha256.New, m.key[:])
	h.Write([]byte(use + "\x00" + place + "\x00"))
	h.Write(head)
	return h.Sum(nil)
}

// Issue 签发一张新的图，place 是用在哪张表单上：登录页的图拿去注册不算。
func (m *Maker) Issue(place string) string {
	head := make([]byte, idLen+8)
	rand.Read(head[:idLen])
	binary.BigEndian.PutUint64(head[idLen:], uint64(m.Now().Unix()))
	return base64.RawURLEncoding.EncodeToString(append(head, m.mac("sign", place, head)[:macLen]...)) + "." + place
}

func (m *Maker) parse(tok string) (token, string, bool) {
	raw, place, _ := strings.Cut(tok, ".")
	if len(raw) > 64 || len(place) > 32 {
		return token{}, "", false
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || len(b) != idLen+8+macLen {
		return token{}, "", false
	}
	t := token{head: b[:idLen+8], at: int64(binary.BigEndian.Uint64(b[idLen:]))}
	copy(t.id[:], b)
	if !hmac.Equal(b[idLen+8:], m.mac("sign", place, t.head)[:macLen]) {
		return token{}, "", false
	}
	return t, place, true
}

func (m *Maker) fresh(t token) bool {
	age := m.Now().Unix() - t.at
	return age >= -60 && age < int64(TTL/time.Second)
}

func (m *Maker) answer(place string, t token) string {
	sum := m.mac("answer", place, t.head)
	out := make([]byte, Digits)
	for i := range out {
		out[i] = alphabet[int(sum[i])%len(alphabet)] // 正好 8 个数字，每个的机会一样
	}
	return string(out)
}

// Image 画出 tok 的图（PNG，透明底）。同一个令牌画出来永远一样，多要几次也凑不出更清楚的。
func (m *Maker) Image(tok string) ([]byte, error) {
	t, place, ok := m.parse(tok)
	if !ok || !m.fresh(t) {
		return nil, ErrExpired
	}
	return draw(m.answer(place, t), [32]byte(m.mac("image", place, t.head)))
}

// Peek 看答案对不对，对了不作废：填完数字先问一句，交表单时再用 Check 核对。填错了和 Check 一样作废，不能接着猜。
func (m *Maker) Peek(tok, answer, place string) error { return m.check(tok, answer, place, false) }

// Solve 返回 tok 的答案，只给测试用。
func (m *Maker) Solve(tok string) string {
	t, place, _ := m.parse(tok)
	return m.answer(place, t)
}

// Check 核对答案，不管对错，这张图都作废。
func (m *Maker) Check(tok, answer, place string) error { return m.check(tok, answer, place, true) }

func (m *Maker) check(tok, answer, place string, burn bool) error {
	answer = Clean(answer)
	if tok == "" || answer == "" {
		return ErrMissing
	}
	t, for_, ok := m.parse(tok)
	if !ok || for_ != place || !m.fresh(t) {
		return ErrExpired
	}
	right := hmac.Equal([]byte(answer), []byte(m.answer(place, t)))

	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweep()
	if _, used := m.used[t.id]; used {
		return ErrExpired
	}
	if burn || !right {
		m.used[t.id] = t.at
		m.trim()
	}
	if !right {
		return ErrWrong
	}
	return nil
}

// maxUsed 是最多记住多少个用过的编号（几 MB）。每个 IP 要图的次数有限制，平时差得很远；
// 有人用成千上万个 IP 来刷时才会到。
const maxUsed = 100_000

// trim 在记得太多时随便忘掉几个：最多是有人碰巧能把一张图再用一次，不能让内存一直涨。
func (m *Maker) trim() {
	for id := range m.used {
		if len(m.used) <= maxUsed {
			return
		}
		delete(m.used, id)
	}
}

// sweep 清掉过期的编号：过期的图本来就不能用，不用再记着。每分钟最多清一遍。
func (m *Maker) sweep() {
	now := m.Now().Unix()
	if now-m.swept < 60 {
		return
	}
	m.swept = now
	for id, at := range m.used {
		if now-at > int64(TTL/time.Second)+60 {
			delete(m.used, id)
		}
	}
}

// Clean 把填的东西整理成数字：中文输入法会打出全角的，也有人中间加空格。
func Clean(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '０' && r <= '９' {
			r -= '０' - '0'
		}
		if r == ' ' || r == '\u3000' || r == '\t' {
			continue
		}
		if b.Len() >= 16 {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}
