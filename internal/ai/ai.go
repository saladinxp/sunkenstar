// Package ai 让 AI 看一条帖子是不是垃圾广告：DeepSeek、通义千问、智谱、OpenAI 和别的兼容 OpenAI 接口的服务，以及 Claude。
//
// 只发一次请求、拿回一个很短的 JSON，请求照各家的公开文档自己写，不引它们的 SDK。
// 帖子是陌生人写的，里面可能写着哄 AI 的话，所以内容装进 JSON 里发过去，只认固定格式的回答；
// 回答也只是个参考：论坛最多先把帖子藏起来，删不删由人决定（见 forum/aicheck.go）。
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

// 能直接选的几家。
const (
	DeepSeek = "deepseek"
	Qwen     = "qwen"      // 通义千问，阿里云国内站
	QwenIntl = "qwen-intl" // 通义千问，阿里云国际站（新加坡）
	GLM      = "glm"       // 智谱
	OpenAI   = "openai"
	Claude   = "claude"
	Other    = "other" // 别的兼容 OpenAI 接口的，地址和型号自己填
)

// Provider 是一家服务：接口地址和默认用的型号（各家便宜的小型号，看广告够用）。
type Provider struct {
	Key   string
	URL   string // 后面接 /chat/completions，Claude 接 /v1/messages
	Model string
	// off 是关掉"思考"、要求回 JSON 的参数，各家写法不一样。思考要多花好几倍的 token，看广告用不着。
	off map[string]any
}

type m = map[string]any

var jsonMode = m{"type": "json_object"}

// Providers 是支持的几家，"其他"在最后。
var Providers = []Provider{
	{Key: DeepSeek, URL: "https://api.deepseek.com", Model: "deepseek-flash",
		off: m{"thinking": m{"type": "disabled"}, "response_format": jsonMode}},
	{Key: Qwen, URL: "https://dashscope.aliyuncs.com/compatible-mode/v1", Model: "qwen-flash",
		off: m{"enable_thinking": false, "response_format": jsonMode}},
	{Key: QwenIntl, URL: "https://dashscope-intl.aliyuncs.com/compatible-mode/v1", Model: "qwen-flash",
		off: m{"enable_thinking": false, "response_format": jsonMode}},
	{Key: GLM, URL: "https://open.bigmodel.cn/api/paas/v4", Model: "glm-4.7-flash",
		off: m{"thinking": m{"type": "disabled"}, "response_format": jsonMode}},
	{Key: OpenAI, URL: "https://api.openai.com/v1", Model: "gpt-6-luna",
		off: m{"reasoning_effort": "none", "response_format": jsonMode}},
	{Key: Claude, URL: "https://api.anthropic.com", Model: "claude-haiku-5-5"},
	{Key: Other},
}

// Keys 是能写在配置里的名字。
func Keys() []string {
	out := make([]string, len(Providers))
	for i, p := range Providers {
		out[i] = p.Key
	}
	return out
}

// Of 按名字找，没有时第二个返回值是 false。
func Of(key string) (Provider, bool) {
	i := slices.IndexFunc(Providers, func(p Provider) bool { return p.Key == key })
	if i < 0 {
		return Provider{}, false
	}
	return Providers[i], true
}

// CheckURL 检查自己填的接口地址，返回去掉末尾斜杠（和多写的 /chat/completions）的样子。
// 密钥跟着请求走，所以要 https；连本机、内网、同一个 Docker 网络里的服务（比如 Ollama）可以用 http。
func CheckURL(s string) (string, error) {
	s = strings.TrimSpace(s)
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "https" && u.Scheme != "http" {
		return "", errors.New("地址要写成 https://api.example.com/v1 这样")
	}
	if u.Scheme == "http" && !local(u.Hostname()) {
		return "", errors.New("连外面的服务要用 https，不然密钥会明文传出去")
	}
	return strings.TrimRight(strings.TrimSuffix(strings.TrimRight(s, "/"), "/chat/completions"), "/"), nil
}

func local(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate()
	}
	return host == "localhost" || !strings.Contains(host, ".") || strings.HasSuffix(host, ".internal")
}

// Post 是要看的一条帖子。不带作者是谁。
type Post struct {
	Board  string // 发在哪个版块
	About  string // 版块的简介：交易、招聘版里发这些是正常的
	Title  string // 新主题的标题
	Thread string // 回帖时，回的是哪个主题
	Body   string
}

// Rules 是判断时另外要知道的。
type Rules struct {
	Notes string // 站长写的"站里的规矩"，可以没有
	Lang  string // 理由用什么语言写：en 是英文，zh-TW 是繁体，别的都是简体
}

// 判断的结果。
const (
	OK   = "ok"
	Spam = "spam" // 垃圾广告
	Rule = "rule" // 不是广告，但是违反了站长写的规矩（没写规矩时不会有）
)

// Verdict 是 AI 的回答。
type Verdict struct {
	Kind    string
	Reason  string
	In, Out int // 用了多少 token
}

// 问不成的几种原因。
const (
	WhyAuth    = "auth"    // 密钥不对，或者这个地区、这个账号不让用
	WhyMoney   = "money"   // 余额不够
	WhyModel   = "model"   // 没有这个型号，或者地址不对
	WhyBusy    = "busy"    // 对方忙、限流
	WhyNet     = "net"     // 连不上、等太久
	WhyRefused = "refused" // 对方不肯看这条内容（各家自己有一套不能碰的话题）
	WhyFormat  = "format"  // 回的不是要的格式
	WhyRequest = "request" // 对方说请求不对
)

// Error 是问不成的原因，Msg 是对方的原话（截断）。
type Error struct {
	Why    string
	Status int
	Msg    string
}

func (e *Error) Error() string {
	s := "ai: " + e.Why
	if e.Status > 0 {
		s += " (HTTP " + strconv.Itoa(e.Status) + ")"
	}
	if e.Msg != "" {
		s += ": " + e.Msg
	}
	return s
}

// Post 说明这个错误是不是只和这一条帖子有关：换一条也许就行。别的错误（密钥不对、没钱了、连不上）换哪条都一样。
func (e *Error) Post() bool { return e.Why == WhyRefused || e.Why == WhyFormat || e.Why == WhyRequest }

const (
	// Timeout 是问一次最多等多久。
	Timeout = 45 * time.Second

	maxBody   = 4000    // 正文最多发多少个字，长的取开头和结尾
	maxAnswer = 1 << 20 // 回答最多读多少
	maxReason = 120     // 理由最多留多少个字
	outShort  = 300     // 不思考时回答最多多少 token
	outLong   = 2000    // 会思考的型号要留够，不然话没说完就断了
	claudeVer = "2023-06-01"
)

// Client 去问一家服务。
type Client struct {
	Provider Provider
	Key      string
	Model    string
	Agent    string // User-Agent
	HTTP     *http.Client

	// plain 表示这个型号不认 off 里的参数，以后不带了。
	plain atomic.Bool
}

// New 建一个。url 只有选"其他"时才用。
func New(provider, addr, key, model, agent string) (*Client, error) {
	p, ok := Of(provider)
	if !ok {
		return nil, fmt.Errorf("不支持 %q（可选 %s）", provider, strings.Join(Keys(), "、"))
	}
	if p.Key == Other {
		var err error
		if p.URL, err = CheckURL(addr); err != nil {
			return nil, err
		}
	} else if key == "" {
		return nil, errors.New("没填密钥")
	}
	if model == "" {
		model = p.Model
	}
	if model == "" {
		return nil, errors.New("没填型号")
	}
	return &Client{Provider: p, Key: key, Model: model, Agent: agent, HTTP: &http.Client{
		// 不跟着跳转走：请求里带着密钥。
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// Check 让 AI 看一条帖子。出错时返回 *Error；ctx 取消时返回 ctx 的错误。
func (c *Client) Check(ctx context.Context, r Rules, p Post) (Verdict, error) {
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	sys, msg := prompt(r), question(p)
	plain := c.plain.Load()
	v, err := c.ask(ctx, sys, msg, plain, r.Notes != "")
	var e *Error
	if errors.As(err, &e) && e.Why == WhyRequest && !plain {
		// 换了型号的话，关思考、要 JSON 的参数它可能不认：不带这些再问一次，行就记住。
		if v, err = c.ask(ctx, sys, msg, true, r.Notes != ""); err == nil {
			c.plain.Store(true)
		}
	}
	if err != nil && parent.Err() != nil {
		return Verdict{}, parent.Err()
	}
	return v, err
}

func (c *Client) ask(ctx context.Context, sys, msg string, plain, rules bool) (Verdict, error) {
	body, path := c.chatBody(sys, msg, plain), "/chat/completions"
	if c.Provider.Key == Claude {
		body, path = c.claudeBody(sys, msg, plain, rules), "/v1/messages"
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(body); err != nil {
		return Verdict{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Provider.URL+path, &buf)
	if err != nil {
		return Verdict{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", c.Agent)
	switch {
	case c.Provider.Key == Claude:
		req.Header.Set("x-api-key", c.Key)
		req.Header.Set("anthropic-version", claudeVer)
	case c.Key != "":
		req.Header.Set("Authorization", "Bearer "+c.Key)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // 不要地址，只留原因
		}
		return Verdict{}, &Error{Why: WhyNet, Msg: clean(err.Error(), 300)}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return Verdict{}, &Error{Why: WhyNet, Status: resp.StatusCode, Msg: clean(err.Error(), 300)}
	}
	if resp.StatusCode != http.StatusOK {
		return Verdict{}, failure(resp.StatusCode, raw)
	}
	if c.Provider.Key == Claude {
		return claudeAnswer(raw, rules)
	}
	return chatAnswer(raw, rules)
}

func (c *Client) chatBody(sys, msg string, plain bool) m {
	b := m{
		"model":    c.Model,
		"messages": []m{{"role": "system", "content": sys}, {"role": "user", "content": msg}},
	}
	limit := outLong
	if !plain && c.Provider.off != nil {
		limit = outShort
		for k, v := range c.Provider.off {
			b[k] = v
		}
	}
	if c.Provider.Key == OpenAI {
		b["max_completion_tokens"] = limit // 新型号不认 max_tokens
	} else {
		b["max_tokens"] = limit
	}
	return b
}

func (c *Client) claudeBody(sys, msg string, plain, rules bool) m {
	b := m{
		"model": c.Model, "max_tokens": outLong, "system": sys,
		"messages": []m{{"role": "user", "content": msg}},
	}
	if !plain {
		kinds := []string{OK, Spam}
		if rules {
			kinds = append(kinds, Rule)
		}
		b["output_config"] = m{
			"effort": "low",
			"format": m{"type": "json_schema", "schema": m{
				"type": "object",
				"properties": m{
					"reason":  m{"type": "string"},
					"verdict": m{"type": "string", "enum": kinds},
				},
				"required":             []string{"reason", "verdict"},
				"additionalProperties": false,
			}},
		}
	}
	return b
}

func chatAnswer(raw []byte, rules bool) (Verdict, error) {
	var a struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
				Refusal string `json:"refusal"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			In  int `json:"prompt_tokens"`
			Out int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &a); err != nil || len(a.Choices) == 0 {
		return Verdict{}, &Error{Why: WhyFormat, Status: http.StatusOK, Msg: clean(string(raw), 200)}
	}
	ch := a.Choices[0]
	// 智谱碰到不肯看的内容时 finish_reason 是 sensitive。
	if ch.Message.Refusal != "" || ch.FinishReason == "content_filter" || ch.FinishReason == "sensitive" {
		return Verdict{}, &Error{Why: WhyRefused, Status: http.StatusOK, Msg: clean(ch.Message.Refusal, 200)}
	}
	return answer(ch.Message.Content, rules, a.Usage.In, a.Usage.Out)
}

func claudeAnswer(raw []byte, rules bool) (Verdict, error) {
	var a struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StopReason string `json:"stop_reason"`
		Usage      struct {
			In  int `json:"input_tokens"`
			Out int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return Verdict{}, &Error{Why: WhyFormat, Status: http.StatusOK, Msg: clean(string(raw), 200)}
	}
	if a.StopReason == "refusal" {
		return Verdict{}, &Error{Why: WhyRefused, Status: http.StatusOK}
	}
	var text strings.Builder
	for _, b := range a.Content { // 前面可能有 thinking，只看 text
		if b.Type == "text" {
			text.WriteString(b.Text)
		}
	}
	return answer(text.String(), rules, a.Usage.In, a.Usage.Out)
}

// answer 认出回答里的 JSON。外面包着 ``` 或者前面多说了几句的也认，但 verdict 必须是约定的几个词。
func answer(text string, rules bool, in, out int) (Verdict, error) {
	bad := &Error{Why: WhyFormat, Status: http.StatusOK, Msg: clean(text, 200)}
	if i := strings.LastIndex(text, "</think>"); i >= 0 {
		text = text[i+len("</think>"):] // 有的服务把思考过程也放在正文里
	}
	i, j := strings.IndexByte(text, '{'), strings.LastIndexByte(text, '}')
	if i < 0 || j < i {
		return Verdict{}, bad
	}
	var a struct {
		Verdict string `json:"verdict"`
		Reason  string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(text[i:j+1]), &a); err != nil {
		return Verdict{}, bad
	}
	v := Verdict{Kind: strings.ToLower(strings.TrimSpace(a.Verdict)), Reason: clean(a.Reason, maxReason), In: in, Out: out}
	if v.Kind != OK && v.Kind != Spam && !(v.Kind == Rule && rules) {
		return Verdict{}, bad
	}
	return v, nil
}

// failure 按状态码和对方的话认出是哪种问题。
func failure(status int, raw []byte) *Error {
	msg, code := errText(raw)
	e := &Error{Why: WhyRequest, Status: status, Msg: msg}
	low := strings.ToLower(code + " " + msg)
	has := func(words ...string) bool {
		return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(low, w) })
	}
	switch {
	case status < 500 && (strings.HasPrefix(code, "1301") || // 智谱：内容不安全
		has("content exists risk", "data_inspection", "datainspection", "content_policy", "content_filter", "contentfilter")):
		e.Why = WhyRefused
	case status == http.StatusPaymentRequired,
		status < 500 && has("insufficient_quota", "insufficient balance", "credit balance", "arrearage", "billing", "余额不足", "欠费"):
		e.Why = WhyMoney
	case status == http.StatusUnauthorized, status == http.StatusForbidden, has("invalid_api_key", "unsupported_country"):
		e.Why = WhyAuth
	case status == http.StatusNotFound, has("model_not_found", "model not exist", "model_not_supported", "模型不存在"),
		status >= 300 && status < 400:
		e.Why = WhyModel
	case status == http.StatusTooManyRequests, status == http.StatusRequestTimeout, status >= 500:
		e.Why = WhyBusy
	}
	return e
}

// errText 取出对方说的错误和代码。各家大多是 {"error":{"message":…,"code":…}}，认不出来时用原文。
func errText(raw []byte) (msg, code string) {
	var a struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
		Code    any             `json:"code"`
	}
	if json.Unmarshal(raw, &a) == nil {
		var in struct {
			Message string `json:"message"`
			Code    any    `json:"code"`
			Type    string `json:"type"`
		}
		var plain string
		switch {
		case json.Unmarshal(a.Error, &in) == nil && in.Message != "":
			return clean(in.Message, 300), fmt.Sprint(in.Code, " ", in.Type)
		case json.Unmarshal(a.Error, &plain) == nil && plain != "": // Ollama 是 {"error":"…"}
			return clean(plain, 300), ""
		case a.Message != "":
			return clean(a.Message, 300), fmt.Sprint(a.Code, " ")
		}
	}
	return clean(string(raw), 300), ""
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
