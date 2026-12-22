package theme

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"sunkenstar/internal/say"
)

// 风格包：一个 CSS 文件，盖在自带的一种风格上面。最前面的注释里写着名字、基于哪种风格这些，
// 站长在后台装上，访客就能在外观菜单里选。页面结构还是那种自带风格的，所以升级论坛不用跟着改。

// MaxPackCSS 是一个风格包最多多少字节。
const MaxPackCSS = 400_000

// Pack 是一个装上了的风格包，样式另外存。
type Pack struct {
	ID      string `json:"id"` // 由名字算出来，同一个名字再装一次就是更新
	Name    string `json:"name"`
	Base    string `json:"base"` // 盖在哪种自带的风格上面
	Author  string `json:"author,omitempty"`
	Version string `json:"version,omitempty"`
	About   string `json:"about,omitempty"`
	URL     string `json:"url,omitempty"`
	Hash    string `json:"hash"` // 样式的内容算出来的，放在地址里，更新了浏览器就重新下载
}

// CSSURL 是样式的地址。
func (p Pack) CSSURL() string { return "/site/pack/" + p.ID + ".css?v=" + p.Hash }

// SamplePack 是一个能直接装的样板，照着它改就行。
//
//go:embed sample-pack.css
var SamplePack string

// 装不上的原因。
var (
	ErrPackHead = say.New("最前面没有写着名字的注释")
	ErrPackBase = say.New("没有写基于哪种自带的风格")
	ErrPackLong = say.New("太大")
	ErrPackLink = say.New("引用了别的网站的东西")
	ErrPackText = say.New("不是文字")
)

var packFields = map[string]string{
	"名字": "name", "name": "name", "基于": "base", "base": "base", "作者": "author", "author": "author",
	"版本": "version", "version": "version", "说明": "about", "about": "about", "网址": "url", "url": "url",
}

// cssLines 把换行统一成一种。浏览器读 CSS 时也先做这一步，单独的回车、换页符都算换行。
var cssLines = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\f", "\n")

// ParsePack 读一个风格包，返回它的信息和要存的样式。
func ParsePack(raw string) (Pack, string, error) {
	css := strings.TrimSpace(cssLines.Replace(strings.TrimPrefix(raw, "\ufeff")))
	if len(css) > MaxPackCSS {
		return Pack{}, "", ErrPackLong
	}
	if !utf8.ValidString(css) || strings.ContainsRune(css, 0) {
		return Pack{}, "", ErrPackText
	}
	head, body, ok := strings.Cut(css, "*/")
	if !ok || !strings.HasPrefix(head, "/*") {
		return Pack{}, "", ErrPackHead
	}
	v := map[string]string{}
	for line := range strings.Lines(strings.TrimPrefix(head, "/*")) {
		line = strings.TrimLeft(strings.TrimSpace(line), "* ")
		k, val, ok := cutColon(line)
		if f := packFields[strings.ToLower(strings.TrimSpace(k))]; ok && f != "" && v[f] == "" {
			v[f] = strings.Join(strings.Fields(strings.Map(dropControl, val)), " ")
		}
	}
	p := Pack{Name: clip(v["name"], 20), Base: strings.ToLower(v["base"]), Author: clip(v["author"], 40), Version: clip(v["version"], 20), About: clip(v["about"], 200)}
	if u := v["url"]; len(u) <= 300 && (strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://")) {
		p.URL = u
	}
	if p.Name == "" {
		return Pack{}, "", ErrPackHead
	}
	if !ValidSkin(p.Base) {
		return Pack{}, "", ErrPackBase
	}
	if outside(body) {
		return Pack{}, "", ErrPackLink
	}
	id := sha256.Sum256([]byte(strings.ToLower(p.Name)))
	hash := sha256.Sum256([]byte(css))
	p.ID, p.Hash = "x"+hex.EncodeToString(id[:5]), hex.EncodeToString(hash[:5])
	return p, css, nil
}

// cutColon 按第一个冒号分开，中文英文的冒号都认。
func cutColon(s string) (string, string, bool) {
	i := strings.IndexAny(s, ":：")
	if i < 0 {
		return s, "", false
	}
	_, n := utf8.DecodeRuneInString(s[i:])
	return s[:i], s[i+n:], true
}

func dropControl(r rune) rune {
	if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
		return ' '
	}
	return r
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n]))
	}
	return s
}

// 风格包多半是别人写的。样式能按输入框里的内容去加载不同的图片，一个字一个字地把页面上的东西（令牌、密钥）传出去，
// 也能让每个访客都去连作者的服务器，所以不让它引用别的网站：图片要写成 data:，或者先传到本站。
//
// 拦得宽一点，不去分辨哪里是注释、哪里是字符串（两边认得不一样就能绕过去）：先把 CSS 的转义都还原，
// 去掉网址里不算数的字，再看有没有像外面网址的东西。最前面那段注释不看，里面能写作者的网址。
var (
	outsideRe = regexp.MustCompile(`(?i)(?:^|[^*])[/\\]{2}|(?:https?|ftp|wss?):`) // 两段挨着的注释 */ /* 不算
	base64Re  = regexp.MustCompile(`(?i)data:[a-z0-9.+/-]+;base64,[a-z0-9+/=]+`)  // 编码里会有两个连着的斜杠
	cssEscRe  = regexp.MustCompile(`\\(?:[0-9a-fA-F]{1,6}(?:\r\n|[ \t\n\r\f])?|\n|[^0-9a-fA-F\n])`)
)

// svgNS 是 data: 里的 SVG 都会写的，只是个名字，浏览器不会去打开。
var svgNS = []string{"http://www.w3.org/2000/svg", "http://www.w3.org/1999/xlink"}

func outside(css string) bool {
	s := cssEscRe.ReplaceAllStringFunc(css, func(m string) string {
		if m == "\\\n" {
			return ""
		}
		if n, err := strconv.ParseUint(strings.TrimSpace(m[1:]), 16, 32); err == nil {
			if n == '\t' || n == '\n' || n == '\r' {
				return "" // 浏览器打开网址前会把它们去掉
			}
			return string(rune(n))
		}
		return m[1:]
	})
	s = strings.ReplaceAll(s, "\t", "") // 引号里能直接写制表符，也会去掉；直接写的换行会断开字符串，不用管
	for _, ns := range svgNS {
		for _, q := range []string{`"`, `'`, "%22", "%27"} {
			s = strings.ReplaceAll(s, "="+q+ns+q, "")
		}
	}
	return outsideRe.MatchString(base64Re.ReplaceAllString(s, "data:,"))
}

// FindPack 在 ps 里按 ID 找，没有时返回 nil。
func FindPack(ps []Pack, id string) *Pack {
	if i := slices.IndexFunc(ps, func(p Pack) bool { return p.ID == id }); i >= 0 {
		return &ps[i]
	}
	return nil
}
