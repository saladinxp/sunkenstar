package markdown

import (
	"strings"
	"testing"
)

func TestRenderIsSafe(t *testing.T) {
	cases := map[string]string{
		"<script>alert(1)</script>":      "<script",
		"[x](javascript:alert(1))":       "javascript:",
		`<img src=x onerror="alert(1)">`: "onerror",
		"[x](vbscript:msgbox)":           "vbscript:",
	}
	for in, bad := range cases {
		out, err := Render(in)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, bad) {
			t.Errorf("Render(%q) = %q, should not contain %q", in, out, bad)
		}
	}
}

func TestRenderLinks(t *testing.T) {
	out, _ := Render("看这个 https://example.com 和 [这个](https://example.org)")
	if strings.Count(out, `rel="nofollow ugc noopener"`) != 2 {
		t.Errorf("links should get rel attrs, got %q", out)
	}
}

func TestHardWraps(t *testing.T) {
	out, _ := Render("第一行\n第二行")
	if !strings.Contains(out, "<br") {
		t.Errorf("newline should become <br>, got %q", out)
	}
}
