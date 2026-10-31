package auth

import (
	"crypto/md5"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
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

// Supported 看哈希是不是认得的写法（只看样子，不算哈希，很快）。导入时用它挑出导不过来的密码。
func Supported(encoded string) bool { return supported(encoded, false) }

func supported(encoded string, nested bool) bool {
	switch {
	case strings.HasPrefix(encoded, "$argon2id$"), strings.HasPrefix(encoded, "$argon2i$"):
		return len(strings.Split(encoded, "$")) == 6
	case strings.HasPrefix(encoded, "$2a$"), strings.HasPrefix(encoded, "$2b$"), strings.HasPrefix(encoded, "$2y$"):
		return len(encoded) == 60
	case strings.HasPrefix(encoded, "$H$"), strings.HasPrefix(encoded, "$P$"):
		return len(encoded) == 34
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
		err := bcrypt.CompareHashAndPassword([]byte(encoded), []byte(password))
		if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
			return false, nil
		}
		return err == nil, err
	case strings.HasPrefix(encoded, "$H$"), strings.HasPrefix(encoded, "$P$"):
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
	var memory, iterations uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &iterations, &threads); err != nil || threads == 0 || iterations == 0 {
		return false, errors.New("auth: bad argon2 params")
	}
	// 导入的哈希来自别人的数据库：参数离谱的不算，免得一次登录吃掉几个 GB 内存。
	if memory > 1<<20 || iterations > 64 {
		return false, errors.New("auth: argon2 params too large")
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
	var got []byte
	if variant == "argon2i" {
		got = argon2.Key([]byte(password), salt, iterations, memory, threads, uint32(len(want)))
	} else {
		got = argon2.IDKey([]byte(password), salt, iterations, memory, threads, uint32(len(want)))
	}
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

const itoa64 = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// phpass 按 phpass 的便携写法算 password 的哈希，setting 是已有的哈希（取前 12 个字符：前缀、轮数、盐）。
func phpass(password, setting string) (string, error) {
	if len(setting) != 34 {
		return "", errUnsupported
	}
	countLog2 := strings.IndexByte(itoa64, setting[3])
	if countLog2 < 7 || countLog2 > 30 {
		return "", errUnsupported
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
