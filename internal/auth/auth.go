// Package auth 负责密码哈希和会话令牌。
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// argon2id 参数：OWASP 推荐的最低配置之一（19 MiB 内存，2 次迭代，1 个线程）。
// 内存不大，小内存 VPS 上同时有多人登录也不会撑爆。
const (
	argonMemory  = 19 * 1024
	argonTime    = 2
	argonThreads = 1
	argonKeyLen  = 32
	saltLen      = 16
)

// HashPassword 返回 PHC 格式的 argon2id 哈希。
func HashPassword(password string) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// VerifyPassword 校验密码。参数从哈希串里读取，所以以后调高参数，旧哈希仍然能验证。
// 除了自己的 argon2id，也认从别的论坛导入的哈希（见 legacy.go），对了以后用 NeedsRehash 判断要不要换掉。
func VerifyPassword(password, encoded string) (bool, error) { return verify(password, encoded, false) }

func verify(password, encoded string, nested bool) (bool, error) {
	if strings.HasPrefix(encoded, "$argon2id$") {
		return verifyArgon2(password, encoded, "argon2id")
	}
	if nested && strings.HasPrefix(encoded, "$CP$") {
		return false, errUnsupported // $CP$ 里面不会再套 $CP$
	}
	return verifyLegacy(password, encoded)
}

// NewToken 生成 32 字节随机令牌（base64url）。
func NewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// HashToken 返回令牌的 SHA-256（十六进制）。数据库只存这个值。
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
