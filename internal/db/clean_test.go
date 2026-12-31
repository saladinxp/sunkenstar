package db

import (
	"database/sql"
	"testing"
)

func TestCleanText(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "好好的 🌊": "好好的 🌊", "正\x00文": "正\uFFFD文", "\x00\x00": "\uFFFD\uFFFD",
		"坏\xff\xfe了": "坏\uFFFD了", "半个\xe6\x96": "半个\uFFFD", "\x00\xff": "\uFFFD\uFFFD", "留着\t\n的": "留着\t\n的",
	} {
		if got := CleanText(in); got != want {
			t.Errorf("%q 收拾成了 %q，应为 %q", in, got, want)
		}
	}
	p := "指\x00针"
	args := []any{1, "a", "b\x00", &p, (*string)(nil), sql.NullString{String: "c\x00", Valid: true}, []byte{0}, nil}
	out := cleanArgs(args)
	if args[2] != "b\x00" || p != "指\x00针" {
		t.Error("调用的地方的那一份被改了")
	}
	if out[2] != "b\uFFFD" || *out[3].(*string) != "指\uFFFD针" || out[5].(sql.NullString).String != "c\uFFFD" || out[6].([]byte)[0] != 0 {
		t.Errorf("没收拾干净：%q", out)
	}
	if fine := []any{"a", 1}; &cleanArgs(fine)[0] != &fine[0] {
		t.Error("本来就好好的，也另外抄了一份")
	}
	if len(cleanArgs(nil)) != 0 {
		t.Error("没有参数")
	}
}
