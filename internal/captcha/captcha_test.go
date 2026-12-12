package captcha

import (
	"bytes"
	"errors"
	"image/png"
	"strings"
	"testing"
	"time"
)

func TestCheck(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	m := New()
	m.Now = func() time.Time { return now }

	tok := m.Issue("register")
	a := m.Solve(tok)
	if len(a) != Digits || strings.Trim(a, alphabet) != "" {
		t.Fatalf("答案不对：%q", a)
	}
	// 全角的、中间有空格的也认；先问一句不作废，交表单以后作废。
	wide := strings.Map(func(r rune) rune { return r - '0' + '０' }, a)
	for _, s := range []string{a, wide, " " + a[:2] + " " + a[2:]} {
		if err := m.Peek(tok, s, "register"); err != nil {
			t.Errorf("Peek(%q)：%v", s, err)
		}
	}
	if err := m.Check(tok, a, "login"); !errors.Is(err, ErrExpired) {
		t.Errorf("注册的图拿去登录：%v", err)
	}
	if err := m.Check(tok, a, "register"); err != nil {
		t.Errorf("对的答案：%v", err)
	}
	if err := m.Check(tok, a, "register"); !errors.Is(err, ErrExpired) {
		t.Errorf("用过的图再用：%v", err)
	}

	// 猜错一次就作废，先问的那一下也算。
	for _, guess := range []func(_, _, _ string) error{m.Peek, m.Check} {
		tok = m.Issue("thread")
		if err := guess(tok, "11111", "thread"); !errors.Is(err, ErrWrong) {
			t.Errorf("错的答案：%v", err)
		}
		if err := m.Check(tok, m.Solve(tok), "thread"); !errors.Is(err, ErrExpired) {
			t.Errorf("猜错以后再填对的：%v", err)
		}
	}

	// 没填不作废。
	tok = m.Issue("login")
	if err := m.Check(tok, " ", "login"); !errors.Is(err, ErrMissing) {
		t.Errorf("没填：%v", err)
	}
	if err := m.Check("", "22222", "login"); !errors.Is(err, ErrMissing) {
		t.Errorf("没有令牌：%v", err)
	}
	if err := m.Peek(tok, m.Solve(tok), "login"); err != nil {
		t.Errorf("没填过以后：%v", err)
	}

	// 改过的、别的程序签发的、过期的都不认。
	other := New()
	other.Now = m.Now
	bad := []string{"x", "a.b", strings.Replace(tok, ".login", ".register", 1), "A" + tok[1:], other.Issue("login"), strings.Repeat("A", 5000)}
	if tok[0] == 'A' {
		bad[3] = "B" + tok[1:]
	}
	for _, b := range bad {
		if _, err := m.Image(b); !errors.Is(err, ErrExpired) {
			t.Errorf("%.40s 画出来了：%v", b, err)
		}
		if err := m.Peek(b, "22222", "login"); !errors.Is(err, ErrExpired) {
			t.Errorf("%.40s：%v", b, err)
		}
	}
	now = now.Add(TTL)
	if err := m.Check(tok, m.Solve(tok), "login"); !errors.Is(err, ErrExpired) {
		t.Errorf("过期的：%v", err)
	}

	// 用过的编号过期以后清掉。
	now = now.Add(2 * time.Minute)
	tok = m.Issue("login")
	if err := m.Check(tok, m.Solve(tok), "login"); err != nil || len(m.used) != 1 {
		t.Errorf("err=%v，还记着 %d 个", err, len(m.used))
	}
}

func TestImage(t *testing.T) {
	m := New()
	tok := m.Issue("register")
	a, err := m.Image(tok)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := m.Image(tok)
	if !bytes.Equal(a, b) {
		t.Error("同一个令牌每次画的要一样")
	}
	img, err := png.Decode(bytes.NewReader(a))
	if err != nil {
		t.Fatal(err)
	}
	if s := img.Bounds().Size(); s.X != Width || s.Y != Height {
		t.Errorf("大小 %v", s)
	}
	if c, _ := m.Image(m.Issue("register")); bytes.Equal(a, c) {
		t.Error("两张图不该一样")
	}
	if len(a) > 16<<10 {
		t.Errorf("图太大：%d 字节", len(a))
	}
}

func BenchmarkImage(b *testing.B) {
	m := New()
	tok := m.Issue("register")
	for b.Loop() {
		if _, err := m.Image(tok); err != nil {
			b.Fatal(err)
		}
	}
}

// 记着用过的图不会没完没了地涨。
func TestUsedLimit(t *testing.T) {
	m := New()
	for i := range maxUsed + 10 {
		m.used[[idLen]byte{byte(i), byte(i >> 8), byte(i >> 16), 1}] = time.Now().Unix()
	}
	m.swept = time.Now().Unix()
	tok := m.Issue("login")
	if err := m.Check(tok, m.Solve(tok), "login"); err != nil {
		t.Fatal(err)
	}
	if n := len(m.used); n > maxUsed {
		t.Errorf("还记着 %d 个", n)
	}
}
