package views

import (
	"context"
	"slices"
	"strings"
	"testing"

	"sunkenstar/internal/forum"
)

// 后台把能通知的事分成几组：每一样都在，也只在一组里；都写得出一条例子。
func TestHookGroups(t *testing.T) {
	ctx, seen := context.Background(), []string{}
	for _, g := range hookGroups {
		for _, e := range g.Events {
			if slices.Contains(seen, e) {
				t.Errorf("%s 列了两遍", e)
			}
			seen = append(seen, e)
			lines, _ := hookEg(ctx, e)
			if len(lines) == 0 || strings.Contains(strings.Join(lines, ""), "%!") || strings.Contains(strings.Join(lines, ""), "hook.") {
				t.Errorf("%s 的例子不对：%q", e, lines)
			}
		}
	}
	for _, e := range forum.WebhookEvents {
		if !slices.Contains(seen, e) {
			t.Errorf("%s 哪一组里都没有，后台勾不到", e)
		}
	}
	if len(seen) != len(forum.WebhookEvents) {
		t.Errorf("列了 %d 样，应为 %d", len(seen), len(forum.WebhookEvents))
	}
	for _, s := range hookSets {
		es, ok := HookSet(s)
		if ok == (s == "pick") || ok && len(es) == 0 {
			t.Errorf("%s 这一套不对：%v %v", s, es, ok)
		}
	}
}

// 没送到的原因说成人话，认不出来的照原样。
func TestHookWhy(t *testing.T) {
	ctx := context.Background()
	for in, want := range map[string]string{
		"dial tcp 127.0.0.1:9: connect: connection refused":                "未运行",
		"dial tcp: lookup open.feishu.cm: no such host":                    "未找到这个网址",
		"context deadline exceeded (Client.Timeout exceeded while …)":      "没有响应",
		"tls: failed to verify certificate: x509: certificate has expired": "对方的 https 证书有误",
		"200 Key Words Not Found (19024)":                                  "关键词",
		"200 sign match fail or timestamp is not within one hour (19021)":  "签名",
		"200 api freq out of limit (45009)":                                "过于频繁",
		"429":                                                              "过于频繁",
		"404":                                                              "对方不识别这个地址",
		"502 bad":                                                          "对方出现错误",
		"200 别的什么 (9)":                                                     "200 别的什么 (9)",
	} {
		if got := HookWhy(ctx, in); !strings.Contains(got, want) {
			t.Errorf("%q 说成了 %q，应该有 %q", in, got, want)
		}
	}
}
