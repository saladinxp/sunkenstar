package forum

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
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

// 事务里不能再开事务。SQLite 上写要排队（见 s.tx），里面的等外面的写完，外面的等里面的返回，就卡住了。
func TestNoNestedTx(t *testing.T) {
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal("找不到源码", err)
	}
	// call 是 s.xxx(…) 里的 xxx。
	call := func(n ast.Node) (*ast.CallExpr, string) {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return nil, ""
		}
		sel, ok := c.Fun.(*ast.SelectorExpr)
		if !ok {
			return nil, ""
		}
		if id, ok := sel.X.(*ast.Ident); !ok || id.Name != "s" {
			return nil, ""
		}
		return c, sel.Sel.Name
	}
	calls := map[string][]string{} // 方法 → 它调用的 s 的方法
	var bodies []*ast.CallExpr     // 所有 s.tx(…) 和 s.txTurn(…)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if c, name := call(n); c != nil {
					calls[fn.Name.Name] = append(calls[fn.Name.Name], name)
					if name == "tx" || name == "txTurn" {
						bodies = append(bodies, c)
					}
				}
				return true
			})
		}
	}
	opens := map[string]bool{"tx": true} // 会开事务的，包括转了几道手的
	for more := true; more; {
		more = false
		for fn, names := range calls {
			for _, name := range names {
				if opens[name] && !opens[fn] {
					opens[fn], more = true, true
				}
			}
		}
	}
	if len(bodies) < 100 || !opens["Reply"] || opens["ListThreads"] {
		t.Fatalf("没认出来：%d 处事务，%d 个会开事务的方法", len(bodies), len(opens))
	}
	for _, b := range bodies {
		ast.Inspect(b.Args[len(b.Args)-1], func(n ast.Node) bool {
			if c, name := call(n); c != nil && opens[name] {
				t.Errorf("%s 在事务里调用了 s.%s，它自己也要开事务", fset.Position(c.Pos()), name)
			}
			return true
		})
	}
}

// SQLite 上有人在写时，后面写的排队，不占数据库连接：看帖的照常。人走了就不等了，等太久会报错。
func TestWritersQueue(t *testing.T) {
	client, err := db.Open("sqlite", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx := t.Context()
	if err := db.Migrate(ctx, client); err != nil {
		t.Fatal(err)
	}
	s := New(client, "sqlite")
	nop := func(*ent.Tx) error { return nil }

	hold, held, done := make(chan struct{}), make(chan struct{}), make(chan error, 9)
	go func() {
		done <- s.tx(ctx, func(*ent.Tx) error { close(held); <-hold; return nil })
	}()
	<-held
	for range 8 {
		go func() { done <- s.tx(ctx, nop) }()
	}
	time.Sleep(50 * time.Millisecond)
	if n := db.Pool(client).Stats().InUse; n != 1 {
		t.Errorf("排队的不该占着连接，现在用了 %d 条", n)
	}
	if _, err := client.Thread.Query().Count(ctx); err != nil {
		t.Errorf("看帖的照常：%v", err)
	}
	gone, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if err := s.tx(gone, nop); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("人走了就不等了：%v", err)
	}
	close(hold)
	for range 9 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	was := writeWait
	writeWait = 20 * time.Millisecond
	s.writing <- struct{}{}
	if err := s.tx(ctx, nop); err == nil {
		t.Error("等太久应当报错")
	}
	<-s.writing
	writeWait = was
	// 出错、崩溃都要把位子让出来
	boom := errors.New("boom")
	if err := s.tx(ctx, func(*ent.Tx) error { return boom }); !errors.Is(err, boom) {
		t.Error(err)
	}
	func() {
		defer func() { _ = recover() }()
		_ = s.tx(ctx, func(*ent.Tx) error { panic("x") })
	}()
	if err := s.tx(ctx, nop); err != nil {
		t.Errorf("前面的出错以后还能写：%v", err)
	}
}
