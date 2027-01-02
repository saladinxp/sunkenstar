// Package picscan 把一张图片送去给图片审核服务看：有没有色情，要不要紧的还有性感低俗、血腥暴力。
// 接得上腾讯云、阿里云和 OpenAI，三家的请求照公开的接口文档自己写，不引它们的 SDK。
//
// 送出去的只有图片，不带是谁发的、发在哪。三家回答的样子不一样，这里统一成"哪一类、有多大把握"：
// 把握大的（Sure）和拿不准的（Maybe）怎么处理由论坛定，见 forum/picreview.go。
package picscan

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"sunkenstar/internal/netguard"
	"sunkenstar/internal/say"
)

// 能接的几家。
const (
	Tencent = "tencent" // 腾讯云图片内容安全
	Aliyun  = "aliyun"  // 阿里云内容安全（图片审核增强版）
	OpenAI  = "openai"
)

// Keys 是能写在配置里的名字，顺序就是后台里排的顺序。
func Keys() []string { return []string{Tencent, Aliyun, OpenAI} }

// 阿里云在哪个地域处理：国内的账号用上海，国际站的账号用新加坡。
const (
	Shanghai  = "cn-shanghai"
	Singapore = "ap-southeast-1"
)

// Regions 是阿里云能选的地域，第一个是默认的。
func Regions() []string { return []string{Shanghai, Singapore} }

// NeedsID 表示这一家的密钥是一对：除了密钥还有一个编号（腾讯云的 SecretId、阿里云的 AccessKey ID）。
func NeedsID(provider string) bool { return provider == Tencent || provider == Aliyun }

// Level 是有多大把握。
type Level int

const (
	None  Level = iota // 没看出来
	Maybe              // 像，但是拿不准
	Sure               // 把握大
)

// Mark 是一类问题看出来什么。
type Mark struct {
	Level Level `json:"l,omitempty"`
	Score int   `json:"s,omitempty"` // 0–100
}

func (m *Mark) raise(l Level, score float64) {
	n := Mark{l, int(min(max(score, 0), 100) + 0.5)}
	if n.Level > m.Level || n.Level == m.Level && n.Score > m.Score {
		*m = n
	}
}

// Verdict 是一张图看完的结果。
type Verdict struct {
	Porn     Mark `json:"p,omitzero"` // 色情
	Sexy     Mark `json:"x,omitzero"` // 性感、低俗
	Violence Mark `json:"v,omitzero"` // 血腥、暴力
}

// 看不成的几种原因。
const (
	WhyAuth    = "auth"    // 密钥不对，或者这个密钥没有权限
	WhyOff     = "off"     // 没开通这项服务、欠费了、额度用完了
	WhyRegion  = "region"  // 服务器所在的地区用不了这一家
	WhyBusy    = "busy"    // 对方忙、限流
	WhyNet     = "net"     // 连不上、等太久
	WhyImage   = "image"   // 对方看不了这张图
	WhyFormat  = "format"  // 回的不是要的格式
	WhyRequest = "request" // 对方说请求不对
)

// Error 是看不成的原因，Msg 是对方的原话（截断）。
type Error struct {
	Why    string
	Status int // HTTP 状态码，没有回答时是 0
	Msg    string
}

func (e *Error) Error() string {
	s := "picscan: " + e.Why
	if e.Status > 0 {
		s += " (HTTP " + strconv.Itoa(e.Status) + ")"
	}
	if e.Msg != "" {
		s += ": " + e.Msg
	}
	return s
}

// Picture 说明这个错误是不是只和这一张图有关：换一张也许就行。别的错误（密钥不对、欠费、连不上）换哪张都一样。
func (e *Error) Picture() bool {
	return e.Why == WhyImage || e.Why == WhyFormat || e.Why == WhyRequest
}

const (
	// Timeout 是看一张最多等多久。
	Timeout   = 30 * time.Second
	maxAnswer = 1 << 20
)

// Settings 是接哪一家。
type Settings struct {
	Provider string
	ID       string // 腾讯云的 SecretId、阿里云的 AccessKey ID
	Key      string
	Region   string // 只有阿里云有，留空是上海
}

// Client 去问一家服务。
type Client struct {
	set   Settings
	Agent string // User-Agent
	HTTP  *http.Client
	Now   func() time.Time

	base string // 接口地址
	ali  aliUpload
}

// New 建一个。
func New(set Settings, agent string) (*Client, error) {
	if !slices.Contains(Keys(), set.Provider) {
		return nil, say.Errorf("不支持 %q（可选 %s）", set.Provider, say.List(Keys()))
	}
	if NeedsID(set.Provider) && set.ID == "" {
		return nil, say.New("没填密钥的编号")
	}
	if set.Key == "" {
		return nil, say.New("没填密钥")
	}
	c := &Client{set: set, Agent: agent, Now: time.Now, HTTP: &http.Client{
		Transport: netguard.Default,
		// 不跟着跳转走：请求里带着密钥。
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	switch set.Provider {
	case Tencent:
		c.base = "https://ims.tencentcloudapi.com"
	case Aliyun:
		if c.set.Region == "" {
			c.set.Region = Shanghai
		}
		if !slices.Contains(Regions(), c.set.Region) {
			return nil, say.Errorf("不支持的地域 %q（可选 %s）", set.Region, say.List(Regions()))
		}
		c.base = "https://green-cip." + c.set.Region + ".aliyuncs.com"
	case OpenAI:
		c.base = "https://api.openai.com"
	}
	return c, nil
}

// Check 看一张 JPEG 图片。出错时返回 *Error；ctx 取消时返回 ctx 的错误。
func (c *Client) Check(ctx context.Context, jpeg []byte) (Verdict, error) {
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	ask := c.openai
	switch c.set.Provider {
	case Tencent:
		ask = c.tencent
	case Aliyun:
		ask = c.aliyun
	}
	v, err := ask(ctx, jpeg)
	if err != nil && parent.Err() != nil {
		return Verdict{}, parent.Err()
	}
	return v, err
}

// do 发一个请求，返回状态码和回答。连不上时是 WhyNet。
func (c *Client) do(req *http.Request) (int, []byte, error) {
	req.Header.Set("User-Agent", c.Agent)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // 不要地址，只留原因
		}
		return 0, nil, &Error{Why: WhyNet, Msg: clean(err.Error(), 300)}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return 0, nil, &Error{Why: WhyNet, Status: resp.StatusCode, Msg: clean(err.Error(), 300)}
	}
	return resp.StatusCode, raw, nil
}

// decode 解开回答，不是 JSON 的是 WhyFormat；对方自己出了问题（5xx）的算它忙。
func decode(status int, raw []byte, v any) error {
	if err := json.Unmarshal(raw, v); err != nil {
		why := WhyFormat
		if status >= 500 || status == http.StatusTooManyRequests {
			why = WhyBusy
		}
		return &Error{Why: why, Status: status, Msg: clean(string(raw), 200)}
	}
	return nil
}

// clean 去掉看不见的字符（换行变成空格），截到 n 个字。
func clean(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > n {
		s = string([]rune(s)[:n]) + "…"
	}
	return s
}

func hasAny(s string, words ...string) bool {
	return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(s, w) })
}
