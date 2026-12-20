package forum

import "testing"

func TestNormalizeBody(t *testing.T) {
	for in, want := range map[string]string{
		"":               "",
		" \n\t\n　　\n":    "",
		"　　":             "",
		"a\r\nb\r\n":     "a\nb",
		"\n\n  正文  \n\n": "正文",
		"　　第一段\n\n　　第二段\n　　":     "　　第一段\n\n　　第二段",
		"\n \n　　空了两行再写\n":        "　　空了两行再写",
		"    缩进四格不当成代码\n    第二行": "缩进四格不当成代码\n    第二行",
		" 　混着的": "　混着的", // 半角的空格去掉，全角的留着
	} {
		if got := normalizeBody(in); got != want {
			t.Errorf("%q → %q，应为 %q", in, got, want)
		}
	}
}
