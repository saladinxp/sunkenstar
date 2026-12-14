package forum

import (
	"strings"
	"testing"
	"time"
)

func TestParseLinks(t *testing.T) {
	ok := func(text string, want ...SiteLink) {
		t.Helper()
		got, key := parseLinks(text, 8)
		if key != "" || len(got) != len(want) {
			t.Fatalf("%q：%v，%q", text, got, key)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%q 第 %d 个：%+v，应该是 %+v", text, i, got[i], want[i])
			}
		}
	}
	ok("")
	ok(" 站规 | /t/1 \r\n\n博客｜https://example.com/a?b=1|2\n", SiteLink{"站规", "/t/1"}, SiteLink{"博客", "https://example.com/a?b=1|2"})
	bad := func(text, want string) {
		t.Helper()
		if _, key := parseLinks(text, 2); key != want {
			t.Errorf("%q：%q，应该是 %q", text, key, want)
		}
	}
	bad("没有竖线", "err.link_line")
	bad(" | /t/1", "err.link_text")
	bad(strings.Repeat("长", 21)+" | /t/1", "err.link_text")
	for _, u := range []string{"javascript:alert(1)", "//evil.example", "/\\evil.example", "data:text/html,x", "example.com", "", "https://", "mailto:a", "/a b"} {
		bad("坏 | "+u, "err.link_url")
	}
	bad("a | /1\nb | /2\nc | /3", "err.link_many")
	if !linkOK("mailto:a@example.com") {
		t.Error("邮箱链接应该能用")
	}
}

func TestNoticeShowing(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	n := Notice{On: true, Text: "公告"}
	if !n.Showing(now) {
		t.Error("没设时间的公告应该显示")
	}
	n.From, n.Until = now.Add(time.Hour), now.Add(2*time.Hour)
	for d, want := range map[time.Duration]bool{0: false, time.Hour: true, 90 * time.Minute: true, 2 * time.Hour: false} {
		if n.Showing(now.Add(d)) != want {
			t.Errorf("过了 %v 显示：%v，应该是 %v", d, !want, want)
		}
	}
	a := Notice{Text: "一"}
	if a.ID() == (Notice{Text: "二"}).ID() || a.ID() != (Notice{Text: "一", On: true, Until: now}).ID() {
		t.Error("编号只跟着内容变")
	}
}
