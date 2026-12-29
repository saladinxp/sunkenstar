// Package update 实现在线升级：检查更新源、验证签名、下载新版本、备份数据库、
// 替换程序文件并原地重启；新版本启动失败时自动换回旧版本。
//
// 更新源是一个 JSON 清单（latest.json）和它的签名（latest.json.sig），可以放在任何能用
// HTTPS 访问的地方（GitHub 的 Releases、对象存储、自己的网站）。
// 清单用 ed25519 签名，公钥在编译时写进程序，所以更新源被人换掉也装不上假的程序。
package update

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"runtime"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"sunkenstar/internal/say"
)

// 这两个值在编译时用 -ldflags 写入（见 .goreleaser.yaml 和 Makefile）：
//
//	-X sunkenstar/internal/update.PublicKey=<base64 公钥>
//	-X sunkenstar/internal/update.DefaultFeed=<更新源地址>
//
// PublicKey 为空的版本不检查更新：没有公钥就没法确认更新包是不是我们发的。
// 生成密钥：go run ./tools/release keygen
var (
	PublicKey   = ""
	DefaultFeed = ""
)

// Product 写在清单里，防止同一把钥匙签的别的程序的清单被拿来冒充。
const Product = "sunkenstar"

// Manifest 是更新源里的 latest.json。
type Manifest struct {
	Product    string           `json:"product"`
	Version    string           `json:"version"`               // 例如 v0.9.0
	Date       time.Time        `json:"date"`                  // 发布时间
	Notes      string           `json:"notes,omitempty"`       // 更新日志（Markdown）
	URL        string           `json:"url,omitempty"`         // 发版说明页面
	MinVersion string           `json:"min_version,omitempty"` // 低于这个版本的要先升到它，再升到这一版
	Assets     map[string]Asset `json:"assets"`                // 键是平台，例如 linux_amd64
}

// Asset 是一个平台的安装包（tar.gz，里面有名为 sunkenstar 的程序文件）。
type Asset struct {
	URL    string `json:"url"` // 可以是相对地址，相对于清单的地址
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	// BinSHA256 是里面那个程序文件的校验值。容器里每次启动都要验放在数据目录里的程序，不能每次都解一遍安装包（见 image.go）。
	// v0.10.0 起才有，没有的不能在容器里在线安装。
	BinSHA256 string `json:"bin_sha256,omitempty"`
}

// Platform 是当前系统对应的安装包键，例如 linux_amd64。
func Platform() string { return runtime.GOOS + "_" + runtime.GOARCH }

var hexSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ParseManifest 解析并检查清单。调用前应该先验证签名。
func ParseManifest(data []byte) (*Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, say.Errorf("更新清单格式不对：%w", err)
	}
	if m.Product != Product {
		return nil, say.Errorf("更新清单属于 %q，不是 %s", m.Product, Product)
	}
	if Canon(m.Version) == "" {
		return nil, say.Errorf("更新清单里的版本号 %q 不对", m.Version)
	}
	if m.MinVersion != "" && Canon(m.MinVersion) == "" {
		return nil, say.Errorf("更新清单里的最低版本 %q 不对", m.MinVersion)
	}
	for k, a := range m.Assets {
		a.SHA256, a.BinSHA256 = strings.ToLower(a.SHA256), strings.ToLower(a.BinSHA256)
		if a.URL == "" || !hexSHA256.MatchString(a.SHA256) || a.Size <= 0 || a.BinSHA256 != "" && !hexSHA256.MatchString(a.BinSHA256) {
			return nil, say.Errorf("更新清单里 %s 的安装包信息不完整", k)
		}
		m.Assets[k] = a
	}
	return &m, nil
}

// Canon 把版本号整理成 v1.2.3 的形式；不是合法的语义化版本时返回空串。
// 程序里的版本号来自 GoReleaser，不带 v；清单里的带 v。两种都认。
func Canon(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if !strings.HasPrefix(v, "v") {
		v = "v" + v
	}
	if !semver.IsValid(v) {
		return ""
	}
	return semver.Canonical(v)
}

// Newer 判断版本 a 是否比 b 新。任何一个不合法都返回 false。
func Newer(a, b string) bool {
	a, b = Canon(a), Canon(b)
	return a != "" && b != "" && semver.Compare(a, b) > 0
}

// SameMajor 判断两个版本的主版本号是否相同（自动升级只跨小版本）。
func SameMajor(a, b string) bool {
	a, b = Canon(a), Canon(b)
	return a != "" && b != "" && semver.Major(a) == semver.Major(b)
}

// GenerateKey 生成一对签名密钥，都用 base64 表示。私钥是 32 字节的种子。
func GenerateKey() (pub, priv string, err error) {
	p, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(p), base64.StdEncoding.EncodeToString(k.Seed()), nil
}

// PublicKeyOf 从私钥算出对应的公钥（发版时用来核对公钥和私钥是不是一对）。
func PublicKeyOf(priv string) (string, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(priv))
	if err != nil || len(seed) != ed25519.SeedSize {
		return "", say.New("私钥格式不对：应该是 base64 编码的 32 字节")
	}
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	return base64.StdEncoding.EncodeToString(pub), nil
}

// Sign 用私钥给数据签名，返回 base64 签名（就是 .sig 文件的内容）。
func Sign(priv string, data []byte) (string, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(priv))
	if err != nil || len(seed) != ed25519.SeedSize {
		return "", say.New("私钥格式不对：应该是 base64 编码的 32 字节")
	}
	return base64.StdEncoding.EncodeToString(ed25519.Sign(ed25519.NewKeyFromSeed(seed), data)), nil
}

// Verify 用公钥验证签名。
func Verify(pub string, data []byte, sig string) error {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pub))
	if err != nil || len(key) != ed25519.PublicKeySize {
		return say.New("内置公钥格式不对")
	}
	s, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sig))
	if err != nil || len(s) != ed25519.SignatureSize {
		return say.New("签名格式不对")
	}
	if !ed25519.Verify(key, data, s) {
		return say.New("签名不对：更新清单可能被篡改，或者不是用配对的私钥签的")
	}
	return nil
}
