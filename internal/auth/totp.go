package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // RFC 6238 的默认算法，各家验证器都认；这里要的是 HMAC，不受 SHA-1 碰撞影响
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"time"

	"sunkenstar/internal/say"
)

// 两步验证的验证码（TOTP，RFC 6238）：SHA-1、6 位、30 秒换一次，Google Authenticator、1Password、
// 微软验证器这些都认的那一种。有的验证器会忽略地址里写的别的算法和位数，所以不给选。

const (
	totpPeriod = 30
	totpSkew   = 1 // 前后各让一个 30 秒：手机的钟不太准，或者输的时候刚好换了
)

var totpEnc = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewTOTPSecret 生成一个新的密钥（20 字节，base32）。
func NewTOTPSecret() (string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return totpEnc.EncodeToString(b), nil
}

// TOTPStep 是 t 落在第几个 30 秒里。
func TOTPStep(t time.Time) int64 { return t.Unix() / totpPeriod }

// TOTPCode 是 secret 在第 step 个 30 秒的验证码。
func TOTPCode(secret string, step int64) (string, error) {
	key, err := totpEnc.DecodeString(secret)
	if err != nil || len(key) == 0 {
		return "", say.New("两步验证的密钥格式不对")
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step)) //nolint:gosec // 时间不会是负的
	m := hmac.New(sha1.New, key)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	n := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", n%1_000_000), nil
}

// MatchTOTP 看 code 是不是 now 前后的验证码，是的话返回它属于第几个 30 秒（调用方记下来，同一个不能再用）；不是返回 0。
func MatchTOTP(secret, code string, now time.Time) (int64, error) {
	cur, found := TOTPStep(now), int64(0)
	for step := cur - totpSkew; step <= cur+totpSkew; step++ {
		want, err := TOTPCode(secret, step)
		if err != nil {
			return 0, err
		}
		if subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 {
			found = step
		}
	}
	return found, nil
}

// recoveryAlphabet 是恢复码用的 32 个字：没有 0、1、l、o，抄在纸上不会认错。
const recoveryAlphabet = "23456789abcdefghijkmnpqrstuvwxyz"

// NewRecoveryCode 生成一个恢复码：10 个字（50 位随机），中间一个横线，比如 k7m2p-x9q4r。
func NewRecoveryCode() (string, error) {
	b := make([]byte, 10)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	for i, x := range b {
		b[i] = recoveryAlphabet[x&31]
	}
	return string(b[:5]) + "-" + string(b[5:]), nil
}
