package views

import "testing"

func TestEmptySay(t *testing.T) {
	for _, c := range []struct{ in, title, hint string }{
		{"暂无私信。可在上方输入用户名。", "暂无私信", "可在上方输入用户名。"},
		{"暂无私信。", "暂无私信", ""},
		{"暂无上架的商品", "暂无上架的商品", ""},
		{"No messages yet. Type a name above. Or not.", "No messages yet", "Type a name above. Or not."},
		{"No open reports.", "No open reports", ""},
		{"v1.2 has nothing", "v1.2 has nothing", ""},
		{"", "", ""},
	} {
		if title, hint := emptySay(c.in); title != c.title || hint != c.hint {
			t.Errorf("%q 拆成 %q 和 %q，该是 %q 和 %q", c.in, title, hint, c.title, c.hint)
		}
	}
}
