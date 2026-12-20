package hook

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestKindOf(t *testing.T) {
	for addr, want := range map[string]Kind{
		"https://discord.com/api/webhooks/1/abc":                    Discord,
		"https://canary.discord.com/api/webhooks/1/abc":             Discord,
		"https://hooks.slack.com/services/T/B/x":                    Slack,
		"https://open.feishu.cn/open-apis/bot/v2/hook/x":            Feishu,
		"https://open.larksuite.com/open-apis/bot/v2/hook/x":        Feishu,
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=x":    WeCom,
		"https://oapi.dingtalk.com/robot/send?access_token=x":       DingTalk,
		"https://example.com/hook":                                  JSON,
		"https://discord.com.example.com/api/webhooks/1/abc":        JSON,
		"https://example.com/?u=https://discord.com/api/webhooks/1": JSON,
	} {
		if got := KindOf(addr); got != want {
			t.Errorf("%s：%s，应为 %s", addr, got, want)
		}
	}
}

func TestCheckURL(t *testing.T) {
	for addr, want := range map[string]bool{
		"https://example.com/hook?key=1": true, "http://127.0.0.1:9000/x": true, "http://localhost/x": true, "http://192.168.1.2/x": true,
		"http://bot:9000/x": true, "http://[::1]:9/x": true, "http://example.com/hook": false, "http://8.8.8.8/": false, "ftp://example.com/": false,
		"example.com/hook": false, "https://": false, "": false, "https://a:b@example.com/": false, "https://exa mple.com/": false, "https://example.com/#x": false,
		"http://169.254.169.254/latest/meta-data": false, "https://169.254.169.254/": false, "https://[fe80::1]/": false, "https://100.100.100.200/": false,
	} {
		if got := CheckURL(addr); got != want {
			t.Errorf("%q：%v，应为 %v", addr, got, want)
		}
	}
}

type fakeNet func(*http.Request) (*http.Response, error)

func (f fakeNet) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func reply(status int, body string, h ...string) *http.Response {
	res := &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
	for i := 0; i+1 < len(h); i += 2 {
		res.Header.Set(h[i], h[i+1])
	}
	return res
}

func TestSendJSON(t *testing.T) {
	var got *http.Request
	var body []byte
	c := NewClient()
	c.Transport = fakeNet(func(r *http.Request) (*http.Response, error) {
		got = r
		body, _ = io.ReadAll(r.Body)
		return reply(204, ""), nil
	})
	m := Message{ID: "abc", Event: "thread.created", JSON: []byte(`{"event":"thread.created"}`), Text: "文字"}
	if err := Send(context.Background(), c, "SunkenStar/test", "https://example.com/hook", "s3cret", []Message{m}); err != nil {
		t.Fatal(err)
	}
	if string(body) != string(m.JSON) || got.Method != "POST" {
		t.Fatalf("发出去的：%s %s", got.Method, body)
	}
	for k, want := range map[string]string{
		"User-Agent": "SunkenStar/test", "X-SunkenStar-Event": "thread.created", "X-SunkenStar-Delivery": "abc",
		// printf '%s' '{"event":"thread.created"}' | openssl dgst -sha256 -hmac s3cret
		"X-SunkenStar-Signature": Sign("s3cret", m.JSON), "Content-Type": "application/json; charset=utf-8",
	} {
		if got.Header.Get(k) != want {
			t.Errorf("%s：%q，应为 %q", k, got.Header.Get(k), want)
		}
	}
	if s := Sign("key", []byte("The quick brown fox jumps over the lazy dog")); s != "sha256=f7bc83f430538424b13298e6aa6fb143ef4d59a14946175997479dbc2d1a3cd8" {
		t.Errorf("签名算得不对：%s", s)
	}
}

// 群机器人：各家要的样子；发帖的人写的东西不能 @ 全群，也不能变成藏着别的地址的链接。
func TestSendChat(t *testing.T) {
	text := `【沉星】<at user_id="all">@everyone <!channel> [公告](https://evil.example) a&b`
	for addr, check := range map[string]func(map[string]any) bool{
		"https://discord.com/api/webhooks/1/abc": func(v map[string]any) bool {
			am, _ := v["allowed_mentions"].(map[string]any)
			p, ok := am["parse"].([]any)
			s, _ := v["content"].(string)
			return ok && len(p) == 0 && !strings.Contains(s, "](") && strings.HasPrefix(s, "【沉星】")
		},
		"https://hooks.slack.com/services/T/B/x": func(v map[string]any) bool {
			s, _ := v["text"].(string)
			return !strings.ContainsAny(s, "<>") && strings.Contains(s, "&lt;!channel&gt;") && strings.Contains(s, "a&amp;b")
		},
		"https://open.feishu.cn/open-apis/bot/v2/hook/x": func(v map[string]any) bool {
			c, _ := v["content"].(map[string]any)
			s, _ := c["text"].(string)
			return v["msg_type"] == "text" && strings.HasPrefix(s, "【沉星】") && !strings.Contains(s, "<")
		},
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=x": func(v map[string]any) bool {
			c, _ := v["text"].(map[string]any)
			return v["msgtype"] == "text" && c["content"] == text && len(c) == 1
		},
		"https://oapi.dingtalk.com/robot/send?access_token=x": func(v map[string]any) bool {
			c, _ := v["text"].(map[string]any)
			return v["msgtype"] == "text" && c["content"] == text && v["at"] == nil
		},
	} {
		var v map[string]any
		c := NewClient()
		c.Transport = fakeNet(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("X-SunkenStar-Signature") != "" {
				t.Errorf("%s：群机器人不用签名", addr)
			}
			_ = json.NewDecoder(r.Body).Decode(&v)
			return reply(200, `{"code":0,"errcode":0,"errmsg":"ok"}`), nil
		})
		if err := Send(context.Background(), c, "x", addr, "k", []Message{{Text: text}}); err != nil {
			t.Errorf("%s：%v", addr, err)
		}
		if !check(v) {
			t.Errorf("%s：样子不对 %v", addr, v)
		}
	}
}

func TestSendErrors(t *testing.T) {
	const feishu, ding, wecom, dc = "https://open.feishu.cn/open-apis/bot/v2/hook/TOKEN", "https://oapi.dingtalk.com/robot/send?access_token=TOKEN", "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=TOKEN", "https://discord.com/api/webhooks/1/TOKEN"
	for _, x := range []struct {
		name, addr string
		res        *http.Response
		err        error
		retry      bool
		wait       time.Duration
		want       string
	}{
		{"飞书关键词不对", feishu, reply(200, `{"code":19024,"msg":"Key Words Not Found"}`), nil, false, 0, "Key Words Not Found (19024)"},
		{"钉钉关键词不对", ding, reply(200, `{"errcode":310000,"errmsg":"keywords not in content"}`), nil, false, 0, "keywords not in content (310000)"},
		{"企业微信太快", wecom, reply(200, `{"errcode":45009,"errmsg":"api freq out of limit"}`), nil, true, time.Minute, "api freq out of limit (45009)"},
		{"Discord 太快", dc, reply(429, `{"message":"You are being rate limited."}`, "Retry-After", "2.5"), nil, true, 2500 * time.Millisecond, "429 You are being rate limited."},
		{"地址没了", dc, reply(404, `{"message":"Unknown Webhook","code":10015}`), nil, false, 0, "404 Unknown Webhook"},
		{"对方出错", "https://example.com/TOKEN", reply(502, "<html>"), nil, true, 0, "502"},
		{"不跟着跳转", "https://example.com/TOKEN", reply(302, "", "Location", "http://127.0.0.1/"), nil, false, 0, "302"},
		{"连不上", "https://example.com/TOKEN", nil, errors.New("connection refused"), true, 0, "connection refused"},
	} {
		n := 0
		c := NewClient()
		c.Transport = fakeNet(func(*http.Request) (*http.Response, error) { n++; return x.res, x.err })
		err := Send(context.Background(), c, "x", x.addr, "k", []Message{{Text: "a", JSON: []byte("{}")}})
		var e *Error
		if !errors.As(err, &e) {
			t.Errorf("%s：没报错 %v", x.name, err)
			continue
		}
		if e.Retry != x.retry || e.Wait != x.wait || !strings.Contains(e.Error(), x.want) || strings.Contains(e.Error(), "TOKEN") || n != 1 {
			t.Errorf("%s：%q %+v，请求了 %d 次", x.name, e.Error(), *e, n)
		}
	}
}

func TestBatch(t *testing.T) {
	ms := make([]Message, 30)
	for i := range ms {
		ms[i].Text = strings.Repeat("字", 60) // 180 字节
	}
	if n := JSON.Batch(ms); n != 1 {
		t.Errorf("给程序的一次一条：%d", n)
	}
	if n := WeCom.Batch(ms); n != 10 {
		t.Errorf("合了 %d 条", n)
	}
	ms[0].Text = strings.Repeat("字", 2000)
	if n := WeCom.Batch(ms); n != 1 || WeCom.Batch(nil) != 0 {
		t.Errorf("很长的一条也要发：%d", n)
	}
	var v struct{ Text struct{ Content string } }
	if err := json.Unmarshal(WeCom.body(ms[:1]), &v); err != nil || len(v.Text.Content) > maxText || !strings.HasSuffix(v.Text.Content, "字…") {
		t.Errorf("截得不对：%d %v", len(v.Text.Content), err)
	}
}
