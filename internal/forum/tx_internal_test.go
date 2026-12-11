package forum

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// 改数据都要放在事务里（s.tx）：变更日志是另一条 INSERT，不在同一个事务里时，改完还没记上就断了，
// 正在增量同步的新服务器就不知道这一次改动。会话、邮件令牌、通知不记日志，不用管（见 db 的 skipChangeLog）。
func TestWritesInTx(t *testing.T) {
	bare := regexp.MustCompile(`\bs\.db\.(\w+)\.(Create|CreateBulk|MapCreateBulk|Update|UpdateOne|UpdateOneID|Delete|DeleteOne|DeleteOneID)\(`)
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal("找不到源码", err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			if m := bare.FindStringSubmatch(line); m != nil && m[1] != "Session" && m[1] != "UserToken" && m[1] != "Notification" {
				t.Errorf("%s:%d 直接改了 %s，要放进 s.tx", f, i+1, m[1])
			}
		}
	}
}
