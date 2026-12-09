package auth

import (
	"crypto/md5"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
)

// 从别的论坛导入的用户带着原来的密码哈希，第一次登录成功以后换成沉星自己的 argon2id（见 NeedsRehash）。
// 认得的写法：
//
//	$argon2id$… $argon2i$…   PHC 格式（PHP 的 password_hash，phpBB 3.3 可以选）
//	$2y$… $2a$… $2b$…        bcrypt（Flarum、phpBB 3.1 以后、新版 UCenter）
//	$H$… $P$…                phpass 便携哈希（phpBB 3.0）
//	$CP$…                    phpBB 转换来的密码，后面跟着另一种哈希
//	$dz$盐$32 位十六进制      Discuz（UCenter）：md5(md5(密码) . 盐)，导入时拼成这个样子
//	32 位十六进制             没加盐的 md5（很老的论坛）

// DiscuzHash 把 UCenter 的密码哈希和盐拼成沉星认得的写法。
func DiscuzHash(hash, salt string) string { return "$dz$" + salt + "$" + strings.ToLower(hash) }

// NeedsRehash 说明这个哈希不是沉星现在用的写法：密码对了以后应该用 HashPassword 重新算一个存起来。
func NeedsRehash(encoded string) bool {
	if !strings.HasPrefix(encoded, "$argon2id$") {
		return true
	}
	var m, t uint32
	var p uint8
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 {
		return true
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
		return true
	}
	return m != argonMemory || t != argonTime || p != argonThreads
}

var errUnsupported = errors.New("auth: unsupported hash format")

// 导入的哈希来自别人的数据库，要算多久、用多少内存写在哈希里。离谱的不算，免得几个人登录就把服务器拖垮：
// 各论坛的默认值离这些上限都很远（PHP 的 argon2 是 64 MiB、4 轮，bcrypt 是 10 或 12，phpBB 的 phpass 是 11）。
const (
	maxArgonMemory  = 256 * 1024 // KiB
	maxArgonTime    = 16
	maxArgonThreads = 16
	maxBcryptCost   = 15
	maxPhpassLog2   = 20
)

// legacySem 限制同时在算的旧哈希：它们可能比沉星自己的费得多，同时来很多人登录时一个一个等。
var legacySem = make(chan struct{}, 2)

// Supported 看哈希是不是认得的写法、参数离不离谱（只看样子，不算哈希，很快）。导入时用它挑出导不过来的密码。
func Supported(encoded string) bool { return supported(encoded, false) }

func supported(encoded string, nested bool) bool {
	switch {
	case strings.HasPrefix(encoded, "$argon2id$"), strings.HasPrefix(encoded, "$argon2i$"):
		parts := strings.Split(encoded, "$")
		if len(parts) != 6 {
			return false
		}
		_, _, _, err := argonParams(parts[3])
		return err == nil
	case strings.HasPrefix(encoded, "$2a$"), strings.HasPrefix(encoded, "$2b$"), strings.HasPrefix(encoded, "$2y$"):
		return bcryptOK(encoded)
	case strings.HasPrefix(encoded, "$H$"), strings.HasPrefix(encoded, "$P$"):
		_, err := phpassLog2(encoded)
		return err == nil
	case strings.HasPrefix(encoded, "$CP$"):
		return !nested && supported(encoded[len("$CP$"):], true)
	case strings.HasPrefix(encoded, "$dz$"):
		_, hash, ok := strings.Cut(encoded[len("$dz$"):], "$")
		return ok && isHex32(hash)
	}
	return isHex32(encoded)
}

func verifyLegacy(password, encoded string) (bool, error) {
	switch {
	case strings.HasPrefix(encoded, "$argon2i$"):
		return verifyArgon2(password, encoded, "argon2i")
	case strings.HasPrefix(encoded, "$2a$"), strings.HasPrefix(encoded, "$2b$"), strings.HasPrefix(encoded, "$2y$"):
		if !bcryptOK(encoded) {
			return false, errUnsupported
		}
		legacySem <- struct{}{}
		defer func() { <-legacySem }()
		err := bcrypt.CompareHashAndPassword([]byte(encoded), []byte(password))
		if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
			return false, nil
		}
		return err == nil, err
	case strings.HasPrefix(encoded, "$H$"), strings.HasPrefix(encoded, "$P$"):
		legacySem <- struct{}{}
		defer func() { <-legacySem }()
		got, err := phpass(password, encoded)
		if err != nil {
			return false, err
		}
		return subtle.ConstantTimeCompare([]byte(got), []byte(encoded)) == 1, nil
	case strings.HasPrefix(encoded, "$CP$"):
		return verify(password, encoded[len("$CP$"):], true)
	case strings.HasPrefix(encoded, "$dz$"):
		salt, hash, ok := strings.Cut(encoded[len("$dz$"):], "$")
		if !ok || !isHex32(hash) {
			return false, errUnsupported
		}
		return eqHex(md5Hex(md5Hex(password)+salt), hash), nil
	case isHex32(encoded):
		return eqHex(md5Hex(password), strings.ToLower(encoded)), nil
	}
	return false, errUnsupported
}

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func eqHex(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func isHex32(s string) bool {
	if len(s) != 32 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// verifyArgon2 校验 PHC 格式的 argon2id 或 argon2i 哈希。参数从哈希串里读。
func verifyArgon2(password, encoded, variant string) (bool, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != variant {
		return false, errUnsupported
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, errors.New("auth: unsupported argon2 version")
	}
	memory, iterations, threads, err := argonParams(parts[3])
	if err != nil {
		return false, err
	}
	b64 := base64.RawStdEncoding
	salt, err := b64.DecodeString(parts[4])
	if err != nil {
		return false, errors.New("auth: bad salt")
	}
	want, err := b64.DecodeString(parts[5])
	if err != nil || len(want) == 0 || len(want) > 128 {
		return false, errors.New("auth: bad hash")
	}
	if memory > argonMemory || iterations > argonTime { // 比沉星自己的费：排队
		legacySem <- struct{}{}
		defer func() { <-legacySem }()
	}
	var got []byte
	if variant == "argon2i" {
		got = argon2.Key([]byte(password), salt, iterations, memory, threads, uint32(len(want)))
	} else {
		got = argon2.IDKey([]byte(password), salt, iterations, memory, threads, uint32(len(want)))
	}
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// argonParams 读出"m=65536,t=4,p=1"里的参数，不对或者太大时报错。
func argonParams(s string) (memory, iterations uint32, threads uint8, err error) {
	if _, err := fmt.Sscanf(s, "m=%d,t=%d,p=%d", &memory, &iterations, &threads); err != nil || threads == 0 || iterations == 0 {
		return 0, 0, 0, errors.New("auth: bad argon2 params")
	}
	if memory > maxArgonMemory || iterations > maxArgonTime || threads > maxArgonThreads {
		return 0, 0, 0, errors.New("auth: argon2 params too large")
	}
	return memory, iterations, threads, nil
}

// bcryptOK 看 bcrypt 哈希的长度和轮数（$2y$10$… 里的 10）对不对。
func bcryptOK(encoded string) bool {
	if len(encoded) != 60 {
		return false
	}
	cost, err := strconv.Atoi(encoded[4:6])
	return err == nil && encoded[6] == '$' && cost >= bcrypt.MinCost && cost <= maxBcryptCost
}

const itoa64 = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// phpassLog2 是 phpass 便携哈希的轮数（2 的几次方）。
func phpassLog2(encoded string) (int, error) {
	if len(encoded) != 34 {
		return 0, errUnsupported
	}
	n := strings.IndexByte(itoa64, encoded[3])
	if n < 7 || n > maxPhpassLog2 {
		return 0, errUnsupported
	}
	return n, nil
}

// phpass 按 phpass 的便携写法算 password 的哈希，setting 是已有的哈希（取前 12 个字符：前缀、轮数、盐）。
func phpass(password, setting string) (string, error) {
	countLog2, err := phpassLog2(setting)
	if err != nil {
		return "", err
	}
	salt := setting[4:12]
	h := md5.Sum([]byte(salt + password))
	for range 1 << countLog2 {
		h = md5.Sum(append(h[:], password...))
	}
	return setting[:12] + encode64(h[:]), nil
}

// encode64 是 phpass 自己的 base64（字母表和位序都和标准的不一样）。
func encode64(src []byte) string {
	var b strings.Builder
	n := len(src)
	for i := 0; i < n; {
		v := int(src[i])
		i++
		b.WriteByte(itoa64[v&0x3f])
		if i < n {
			v |= int(src[i]) << 8
		}
		b.WriteByte(itoa64[(v>>6)&0x3f])
		if i >= n {
			break
		}
		i++
		if i < n {
			v |= int(src[i]) << 16
		}
		b.WriteByte(itoa64[(v>>12)&0x3f])
		if i >= n {
			break
		}
		i++
		b.WriteByte(itoa64[(v>>18)&0x3f])
	}
	return b.String()
}
