package auth

import (
	"encoding/base32"
	"regexp"
	"testing"
	"time"
)

// RFC 6238 附录 B 的例子（SHA-1，取后 6 位）。
func TestTOTPVectors(t *testing.T) {
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))
	for unix, want := range map[int64]string{
		59: "287082", 1111111109: "081804", 1111111111: "050471",
		1234567890: "005924", 2000000000: "279037", 20000000000: "353130",
	} {
		got, err := TOTPCode(secret, TOTPStep(time.Unix(unix, 0)))
		if err != nil || got != want {
			t.Errorf("%d：得到 %q（%v），想要 %q", unix, got, err, want)
		}
	}
	if _, err := TOTPCode("不是 base32", 1); err == nil {
		t.Error("坏的密钥要报错")
	}
	if _, err := TOTPCode("", 1); err == nil {
		t.Error("空的密钥要报错")
	}
}

func TestMatchTOTP(t *testing.T) {
	secret, err := NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 22, 10, 0, 15, 0, time.UTC)
	cur := TOTPStep(now)
	for d := int64(-3); d <= 3; d++ {
		code, err := TOTPCode(secret, cur+d)
		if err != nil {
			t.Fatal(err)
		}
		got, err := MatchTOTP(secret, code, now)
		if err != nil {
			t.Fatal(err)
		}
		if d >= -1 && d <= 1 {
			if got != cur+d {
				t.Errorf("差 %d 个 30 秒：得到 %d，想要 %d", d, got, cur+d)
			}
		} else if got != 0 && got != cur+d { // 极少数时候两个 30 秒的数字刚好一样
			t.Logf("差 %d 个 30 秒的数字碰巧和附近的一样", d)
		} else if got != 0 {
			t.Errorf("差 %d 个 30 秒的不该认", d)
		}
	}
	for _, bad := range []string{"", "12345", "1234567", "abcdef"} {
		if got, _ := MatchTOTP(secret, bad, now); got != 0 {
			t.Errorf("%q 不该认", bad)
		}
	}
}

func TestRecoveryCode(t *testing.T) {
	re, seen := regexp.MustCompile(`^[2-9a-km-np-z]{5}-[2-9a-km-np-z]{5}$`), map[string]bool{}
	for range 500 {
		c, err := NewRecoveryCode()
		if err != nil || !re.MatchString(c) {
			t.Fatalf("恢复码 %q（%v）格式不对", c, err)
		}
		if seen[c] {
			t.Fatalf("%q 重复了", c)
		}
		seen[c] = true
	}
	if len(recoveryAlphabet) != 32 {
		t.Fatalf("字母表是 %d 个字，要 32 个", len(recoveryAlphabet))
	}
}
