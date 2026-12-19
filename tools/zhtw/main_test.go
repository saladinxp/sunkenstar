package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestUpToDate：改了中文文案以后要重新生成繁体。
func TestUpToDate(t *testing.T) {
	root := filepath.Join("..", "..")
	want, err := build(root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, File))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s 不是最新的，在仓库根目录跑一遍 go run ./tools/zhtw", File)
	}
}

func TestConvert(t *testing.T) {
	c, err := newConverter()
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct{ in, want string }{
		{"登录以后才能回复", "登入以後才能回覆"},
		{"等审核的帖子，通过以后发出来", "等審核的帖子，通過以後發出來"},
		{"已注销的用户没有权限", "已註銷的使用者沒有權限"},
		{"最多只能传 %d 个文件", "最多只能傳 %d 個檔案"},
		{"后台里的“默认”设置", "後台裡的「預設」設定"},
		{"点「打开“高级”」", "點「開啟『高階』」"},
		{"这台服务器的账号", "這台伺服器的帳號"},
		{"English only 100%", "English only 100%"},
	} {
		if got, err := c.convert(x.in); err != nil || got != x.want {
			t.Errorf("%s → %q %v，应该是 %q", x.in, got, err, x.want)
		}
	}
}
