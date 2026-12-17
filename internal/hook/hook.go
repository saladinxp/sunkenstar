// Package hook 把论坛里发生的事（有新帖、有人举报……）发到别处：自己写的程序收 JSON，群机器人收一段文字。
// 往哪发、发什么由 forum/webhooks.go 和 web/webhooks.go 管，这里只管各家的格式和发出去。
package hook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Kind 是收消息的是哪一家，看地址就知道，不用站长选。
type Kind string

const (
	JSON     Kind = "json" // 自己写的程序，或者认 JSON 的自动化工具
	Discord  Kind = "discord"
	Slack    Kind = "slack"
	Feishu   Kind = "feishu"
	WeCom    Kind = "wecom"
	DingTalk Kind = "dingtalk"
)

// Chat 表示是群机器人：收到的是给人看的一段文字，不是 JSON 数据。
func (k Kind) Chat() bool { return k != JSON }

// Gap 是两条之间至少隔多久。企业微信、钉钉一分钟最多 20 条，超了钉钉会停 10 分钟；群里一下刷很多条也烦人。
func (k Kind) Gap() time.Duration {
	if k.Chat() {
		return 3500 * time.Millisecond
	}
	return 0
}

// KindOf 按地址认是哪一家。
func KindOf(addr string) Kind {
	u, err := url.Parse(addr)
	if err != nil {
		return JSON
	}
	switch host, path := strings.ToLower(u.Hostname()), u.Path; {
	case (host == "discord.com" || host == "discordapp.com" || strings.HasSuffix(host, ".discord.com")) && strings.HasPrefix(path, "/api/webhooks/"):
		return Discord
	case host == "hooks.slack.com":
		return Slack
	case (host == "open.feishu.cn" || host == "open.larksuite.com") && strings.HasPrefix(path, "/open-apis/bot/"):
		return Feishu
	case host == "qyapi.weixin.qq.com" && strings.HasPrefix(path, "/cgi-bin/webhook/"):
		return WeCom
	case (host == "oapi.dingtalk.com" || host == "oapi.dingtalk.io") && strings.HasPrefix(path, "/robot/"):
		return DingTalk
	}
	return JSON
}

// CheckURL 检查地址能不能用：要 https，发到本机、内网、同一个 Docker 网络里的程序可以用 http。
func CheckURL(addr string) bool {
	u, err := url.Parse(addr)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || strings.ContainsFunc(addr, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && local(u.Hostname())
}

func local(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate()
	}
	return host == "localhost" || !strings.Contains(host, ".") || strings.HasSuffix(host, ".internal")
}

// Message 是要发的一条。JSON 给程序，Text 给群机器人。
type Message struct {
	ID    string // 每条不一样，重发时不变，收的一方可以拿它去重
	Event string
	JSON  []byte
	Text  string
}

// maxText 是一次发给群机器人的文字最多多少字节：企业微信最多 2048。
const maxText = 1900

// Batch 是从 ms 开头取几条合在一起发：群机器人有次数限制，积了好几条就并成一条消息；给程序的一次一条。
func (k Kind) Batch(ms []Message) int {
	if !k.Chat() || len(ms) == 0 {
		return min(1, len(ms))
	}
	n, size := 1, len(ms[0].Text)
	for n < len(ms) && size+2+len(ms[n].Text) <= maxText {
		size += 2 + len(ms[n].Text)
		n++
	}
	return n
}

// body 把几条消息写成那一家认的样子。文字里不能让发帖的人借机 @ 全群。
func (k Kind) body(ms []Message) []byte {
	if !k.Chat() {
		return ms[0].JSON
	}
	texts := make([]string, len(ms))
	for i, m := range ms {
		texts[i] = m.Text
	}
	text := cut(strings.Join(texts, "\n\n"), maxText)
	var v any
	switch k {
	case Discord: // [官方公告](https://……) 会变成藏着别的地址的链接
		text = strings.ReplaceAll(text, "](", "]\u200b(")
		v = map[string]any{"content": text, "allowed_mentions": map[string]any{"parse": []string{}}}
	case Slack:
		v = map[string]any{"mrkdwn": false, "text": strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(text)}
	case Feishu: // <at user_id="all"> 写在文字里就会 @ 所有人
		v = map[string]any{"msg_type": "text", "content": map[string]string{"text": strings.ReplaceAll(text, "<", "＜")}}
	default:
		v = map[string]any{"msgtype": "text", "text": map[string]string{"content": text}}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v) // 只有字符串和 map，不会出错
	return bytes.TrimSpace(b.Bytes())
}

// cut 把 s 截到 n 字节以内，不截断一个字。
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	n -= len("…")
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// Error 是没送到。Retry 表示过一会儿再试可能就好了（连不上、对方出错、发得太快）。
type Error struct {
	Status int    // 对方回的状态码，没连上时是 0
	Msg    string // 对方说的，或者连不上的原因
	Retry  bool
	Wait   time.Duration // 对方说要等多久，0 是没说
}

func (e *Error) Error() string {
	if e.Status > 0 {
		return strings.TrimSpace(strconv.Itoa(e.Status) + " " + e.Msg)
	}
	return e.Msg
}

// NewClient 是往外发用的：10 秒没回算没送到，不跟着跳转走（POST 跳转以后会变成 GET，而且可能跳到内网去）。
func NewClient() *http.Client {
	return &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Sign 是签名：用密钥对请求正文算 HMAC-SHA256，写成 sha256=十六进制。收的一方同样算一遍，对得上才是这个论坛发的。
func Sign(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

// Send 把 ms（Batch 取出来的几条）发出去。没送到时返回 *Error。
func Send(ctx context.Context, c *http.Client, agent, addr, secret string, ms []Message) error {
	k := KindOf(addr)
	body := k.body(ms)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, addr, bytes.NewReader(body))
	if err != nil {
		return &Error{Msg: "地址不对"}
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", agent)
	if !k.Chat() {
		req.Header.Set("X-SunkenStar-Event", ms[0].Event)
		req.Header.Set("X-SunkenStar-Delivery", ms[0].ID)
		req.Header.Set("X-SunkenStar-Signature", Sign(secret, body))
	}
	res, err := c.Do(req)
	if err != nil {
		// 错误里带着整个地址，群机器人的地址里有密钥，不能写进日志和页面。
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return &Error{Msg: err.Error(), Retry: true}
	}
	defer res.Body.Close()
	reply, _ := io.ReadAll(io.LimitReader(res.Body, 4<<10))
	e := &Error{Status: res.StatusCode}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		e.Retry = res.StatusCode >= 500 || res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusRequestTimeout
		if n, err := strconv.ParseFloat(res.Header.Get("Retry-After"), 64); err == nil && n > 0 {
			e.Wait = min(time.Duration(n*float64(time.Second)), 10*time.Minute)
		}
		if k.Chat() {
			_, e.Msg = verdict(reply)
		}
		return e
	}
	if k == Feishu || k == WeCom || k == DingTalk { // 这三家不成功也回 200，写在正文里
		if code, msg := verdict(reply); code != 0 {
			e.Msg = fmt.Sprintf("%s (%d)", msg, code)
			if code == 45009 || code == 130101 || code == 11232 { // 发得太快
				e.Retry, e.Wait = true, time.Minute
			}
			return e
		}
	}
	return nil
}

// verdict 读群机器人回的话：错误代号（0 是成了）和说明。
func verdict(reply []byte) (int, string) {
	var v struct {
		Code    int    `json:"code"`
		ErrCode int    `json:"errcode"`
		Msg     string `json:"msg"`
		ErrMsg  string `json:"errmsg"`
		Message string `json:"message"`
	}
	if json.Unmarshal(reply, &v) != nil {
		return 0, ""
	}
	msg := v.Msg + v.ErrMsg + v.Message
	return v.Code + v.ErrCode, cut(strings.Join(strings.Fields(msg), " "), 200)
}
