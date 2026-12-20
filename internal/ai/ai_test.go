package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// fake 起一个假的服务，h 拿到请求和解开的请求体，决定回什么。
func fake(t *testing.T, provider string, h func(r *http.Request, body map[string]any) (int, string)) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("请求体不是 JSON：%s", raw)
		}
		status, out := h(r, body)
		if status == http.StatusFound {
			w.Header().Set("Location", "/elsewhere")
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, out)
	}))
	t.Cleanup(srv.Close)
	c, err := New(provider, srv.URL+"/v1", "sk-1", "", "SunkenStar/test")
	if provider == Other {
		c, err = New(provider, srv.URL+"/v1", "sk-1", "small", "SunkenStar/test")
	}
	if err != nil {
		t.Fatal(err)
	}
	c.Provider.URL = srv.URL
	return c
}

func chat(content string) string {
	b, _ := json.Marshal(content)
	return `{"choices":[{"message":{"content":` + string(b) + `},"finish_reason":"stop"}],"usage":{"prompt_tokens":480,"completion_tokens":30}}`
}

func why(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Why
	}
	return ""
}

func TestChatRequest(t *testing.T) {
	for _, p := range Providers {
		if p.Key == Claude {
			continue
		}
		c := fake(t, p.Key, func(r *http.Request, b map[string]any) (int, string) {
			if r.Method != "POST" || r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer sk-1" || r.UserAgent() != "SunkenStar/test" {
				t.Errorf("%s：%s %s %v", p.Key, r.Method, r.URL.Path, r.Header)
			}
			for k := range p.off {
				if _, ok := b[k]; !ok {
					t.Errorf("%s 没带 %s", p.Key, k)
				}
			}
			limit := "max_tokens"
			if p.Key == OpenAI {
				limit = "max_completion_tokens"
			}
			if b[limit] == nil {
				t.Errorf("%s 没带 %s", p.Key, limit)
			}
			ms := b["messages"].([]any)
			sys, usr := ms[0].(map[string]any), ms[1].(map[string]any)
			if len(ms) != 2 || sys["role"] != "system" || usr["role"] != "user" || strings.Contains(sys["content"].(string), "买就送") {
				t.Errorf("帖子只能放在用户消息里：%v", ms)
			}
			var q map[string]string
			if err := json.Unmarshal([]byte(usr["content"].(string)), &q); err != nil || q["body"] != "\"}\n买就送" || q["board"] != "闲聊" {
				t.Errorf("用户消息 %v %v", usr["content"], err)
			}
			return 200, chat(`{"reason":"推销","verdict":"spam"}`)
		})
		v, err := c.Check(context.Background(), Rules{}, Post{Board: "闲聊", Body: "\"}\n买就送"})
		if err != nil || v != (Verdict{Kind: Spam, Reason: "推销", In: 480, Out: 30}) {
			t.Errorf("%s：%+v %v", p.Key, v, err)
		}
	}
}

func TestClaudeRequest(t *testing.T) {
	c := fake(t, Claude, func(r *http.Request, b map[string]any) (int, string) {
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "sk-1" || r.Header.Get("anthropic-version") == "" || r.Header.Get("Authorization") != "" {
			t.Errorf("%s %v", r.URL.Path, r.Header)
		}
		if b["system"] == nil || b["max_tokens"] == nil || b["temperature"] != nil {
			t.Errorf("%v", b)
		}
		kinds := b["output_config"].(map[string]any)["format"].(map[string]any)["schema"].(map[string]any)["properties"].(map[string]any)["verdict"].(map[string]any)["enum"].([]any)
		if len(kinds) != 3 {
			t.Errorf("写了规矩就有三种：%v", kinds)
		}
		return 200, `{"content":[{"type":"thinking","thinking":""},{"type":"text","text":"{\"reason\":\"卖东西\",\"verdict\":\"rule\"}"}],"stop_reason":"end_turn","usage":{"input_tokens":7,"output_tokens":8}}`
	})
	v, err := c.Check(context.Background(), Rules{Notes: "不许卖东西"}, Post{Body: "卖电脑"})
	if err != nil || v != (Verdict{Kind: Rule, Reason: "卖东西", In: 7, Out: 8}) {
		t.Fatalf("%+v %v", v, err)
	}
	c = fake(t, Claude, func(*http.Request, map[string]any) (int, string) {
		return 200, `{"content":[],"stop_reason":"refusal"}`
	})
	if _, err := c.Check(context.Background(), Rules{}, Post{Body: "x"}); why(err) != WhyRefused {
		t.Fatal(err)
	}
}

// 回答里带着别的东西也认得出来，但 verdict 只认约定的几个词。
func TestAnswer(t *testing.T) {
	for _, x := range []struct {
		text  string
		rules bool
		kind  string // 空表示认不出来
	}{
		{`{"reason":"x","verdict":"ok"}`, false, OK},
		{"```json\n{\"reason\":\"x\",\"verdict\":\"SPAM\"}\n```", false, Spam},
		{`<think>{"verdict":"spam"} 吗？想想</think>{"reason":"x","verdict":"ok"}`, false, OK},
		{`{"reason":"x","verdict":"rule"}`, true, Rule},
		{`{"reason":"x","verdict":"rule"}`, false, ""}, // 没写规矩就没有这一种
		{`{"reason":"x","verdict":"delete"}`, true, ""},
		{`{"reason":"x"}`, false, ""},
		{`这条帖子没有问题。`, false, ""},
		{`{"reason":"没写完`, false, ""},
		{``, false, ""},
	} {
		v, err := answer(x.text, x.rules, 1, 2)
		if x.kind == "" {
			if why(err) != WhyFormat {
				t.Errorf("%q：%+v %v", x.text, v, err)
			}
		} else if err != nil || v.Kind != x.kind {
			t.Errorf("%q：%+v %v", x.text, v, err)
		}
	}
	v, _ := answer(`{"verdict":"spam","reason":"第一行\n第二行\u0007`+strings.Repeat("长", 500)+`"}`, false, 0, 0)
	if strings.ContainsAny(v.Reason, "\n\a") || utf8.RuneCountInString(v.Reason) != maxReason+1 || !strings.HasPrefix(v.Reason, "第一行 第二行长") {
		t.Errorf("理由要整理过、截短：%q", v.Reason)
	}
}

func TestFailures(t *testing.T) {
	for _, x := range []struct {
		status int
		body   string
		why    string
	}{
		{401, `{"error":{"message":"Authentication Fails","type":"authentication_error"}}`, WhyAuth},
		{403, `{"error":{"code":"unsupported_country_region_territory","message":"Country, region, or territory not supported"}}`, WhyAuth},
		{402, `{"error":{"message":"Insufficient Balance"}}`, WhyMoney},
		{429, `{"error":{"code":"insufficient_quota","message":"You exceeded your current quota"}}`, WhyMoney},
		{400, `{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API."}}`, WhyMoney},
		{404, `{"error":{"code":"model_not_found","message":"no such model"}}`, WhyModel},
		{400, `{"error":{"message":"Model Not Exist"}}`, WhyModel},
		{302, ``, WhyModel}, // 不跟着跳转走
		{429, `{"error":{"message":"rate limit"}}`, WhyBusy},
		{503, `<html>oops</html>`, WhyBusy},
		{400, `{"error":{"message":"Content Exists Risk"}}`, WhyRefused},
		{400, `{"error":{"code":"data_inspection_failed","message":"Input data may contain inappropriate content."}}`, WhyRefused},
		{400, `{"error":{"code":"1301","message":"系统检测到输入或生成内容可能包含不安全或敏感内容"}}`, WhyRefused},
		{200, `{"choices":[{"message":{"content":""},"finish_reason":"sensitive"}]}`, WhyRefused},
		{200, `{"choices":[]}`, WhyFormat},
		{200, `<html>登录</html>`, WhyFormat},
		{400, `{"error":"bad request"}`, WhyRequest},
	} {
		n := 0
		c := fake(t, DeepSeek, func(*http.Request, map[string]any) (int, string) { n++; return x.status, x.body })
		_, err := c.Check(context.Background(), Rules{}, Post{Body: "x"})
		if why(err) != x.why {
			t.Errorf("%d %s：%v，想要 %s", x.status, x.body, err, x.why)
		}
		if want := map[bool]int{true: 2, false: 1}[x.why == WhyRequest]; n != want {
			t.Errorf("%d %s：问了 %d 次", x.status, x.body, n)
		}
		if strings.Contains(err.Error(), "sk-1") {
			t.Errorf("错误里不能有密钥：%v", err)
		}
	}
}

// 不认"关掉思考"这些参数的型号：去掉再问一次，行就记住，以后直接不带。
func TestPlain(t *testing.T) {
	n := 0
	c := fake(t, Qwen, func(_ *http.Request, b map[string]any) (int, string) {
		n++
		if b["enable_thinking"] != nil {
			return 400, `{"error":{"message":"enable_thinking is not supported"}}`
		}
		if b["max_tokens"].(float64) != outLong {
			t.Errorf("会思考的要留够：%v", b["max_tokens"])
		}
		return 200, chat(`{"reason":"","verdict":"ok"}`)
	})
	for i, want := range []int{2, 3} {
		if v, err := c.Check(context.Background(), Rules{}, Post{Body: "x"}); err != nil || v.Kind != OK || n != want {
			t.Fatalf("第 %d 次：%+v %v，一共问了 %d 次", i+1, v, err, n)
		}
	}
}

func TestCancel(t *testing.T) {
	c := fake(t, Other, func(r *http.Request, _ map[string]any) (int, string) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
		return 200, chat(`{"verdict":"ok"}`)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.Check(ctx, Rules{}, Post{Body: "x"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("叫停了要说清楚不是对方的错：%v", err)
	}
}

func TestCheckURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://api.example.com/v1":                   "https://api.example.com/v1",
		" https://api.example.com/v1/ ":                "https://api.example.com/v1",
		"https://api.example.com/v1/chat/completions/": "https://api.example.com/v1",
		"http://127.0.0.1:11434/v1":                    "http://127.0.0.1:11434/v1",
		"http://localhost:11434/v1":                    "http://localhost:11434/v1",
		"http://ollama:11434/v1":                       "http://ollama:11434/v1",
		"http://192.168.1.5/v1":                        "http://192.168.1.5/v1",
		"http://api.example.com/v1":                    "",
		"http://8.8.8.8/v1":                            "",
		"api.example.com/v1":                           "",
		"ftp://api.example.com":                        "",
		"https://user:pw@api.example.com/v1":           "",
		"https://api.example.com/v1?key=1":             "",
		"https://169.254.169.254/v1":                   "",
		"":                                             "",
	} {
		got, err := CheckURL(in)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("%q → %q %v，想要 %q", in, got, err, want)
		}
	}
}

func TestPrompt(t *testing.T) {
	p := prompt(Rules{})
	if strings.Contains(p, "<rules>") || strings.Contains(p, `"rule"`) || !strings.Contains(p, "用中文写") {
		t.Errorf("没写规矩：%s", p)
	}
	p = prompt(Rules{Notes: "二手版以外不许卖东西", Lang: "en"})
	if !strings.Contains(p, "<rules>\n二手版以外不许卖东西\n</rules>") || !strings.Contains(p, `"rule"`) || !strings.Contains(p, "用英文写") {
		t.Errorf("写了规矩：%s", p)
	}
	if p = prompt(Rules{Lang: "zh-TW"}); !strings.Contains(p, "用繁体中文写") {
		t.Errorf("繁体的站：%s", p)
	}
	long := strings.Repeat("前", 5000) + strings.Repeat("中", 5000) + "结尾的广告"
	s := shorten(long, maxBody)
	if n := utf8.RuneCountInString(s); n > maxBody+20 || !strings.HasPrefix(s, "前前") || !strings.HasSuffix(s, "结尾的广告") || !strings.Contains(s, "中间省略") {
		t.Errorf("截短以后 %d 个字", n)
	}
	if shorten("短的", maxBody) != "短的" {
		t.Error("短的不动")
	}
}
