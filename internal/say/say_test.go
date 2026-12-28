package say

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"log/slog"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

// 这些地方的中文不是说给终端看的，不用翻：文件写到 internal 下面的一级为止，整个文件都跳过。
var skipFiles = []string{
	"internal/ent/", "internal/i18n/", "internal/say/", "internal/seed/", // 生成的代码、网页文案、演示数据
	"internal/web/views/",     // 网页，按访客的语言
	"internal/mail/mailtest/", // 只有测试用
	"internal/s3/s3test/",
	"internal/oidc/oidctest/",
	"internal/ai/prompt.go",       // 给 AI 的提示词
	"internal/forum/boardicon.go", // 按版块名字里的字配图标
	"internal/forum/boards.go",    // 默认版块的名字
	"internal/markdown/fx.go",     // [红色] 这样的标记
	"internal/web/api_doc.go",     // 接口文档，自己带着中英文
	"internal/web/api_ops.go",
	"internal/web/api_members.go",
	"internal/web/api_cards.go",
}

// 单独几句不用翻的：标点、正则、拿来认内容的字、只有繁体站用的默认名。
var skipText = []string{
	"# 沉星（SunkenStar）\n", // 找自己加进 Caddyfile 的那几行，换了语言也要找得到
	"訪客", "舊帖", "無標題", "（沒有內容）",
	"是", "要", "否", "不", "不要", // 安装时回答的话，中英文都认
	"余额不足", "欠费", "模型不存在", // 认 AI 服务商报的错
	"【】", "【", "】", "（", "）", "：", ":：", "、", "＊", "＜", "|｜", " @/:*,;，；", ",，、;；",
	"安全验证", "人机验证", "访问验证", "访问异常", "请求异常", // 认网站拦着不让看的页面
	"匿名", // 不许注册的名字
	"*管理员*", "*管理員*", "*站长*", "*站長*", "*版主*", "*客服*", "*官方*",
	"闲聊",                               // AI 审查试用的例子里的版块名
	"名字", "基于", "作者", "版本", "说明", "网址", // 风格包开头的注释
}

// 开头是这些的也不用翻：正则、找相似帖子时不算数的词、AI 审查试用的例子、给搜索引擎的 robots.txt。
var skipPrefix = []string{
	"(?s)", "^:{3,}", "^(:{3,})", `\[附件\]`, "怎么 么办",
	"在家就能做的副业", "每天一两个小时", "周末去哪儿拍星星", "想找个光污染小", "# 搜索引擎只读域名根上",
}

func chinese(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || r >= 0x3000 && r <= 0x303f || r >= 0xff00 && r <= 0xffef {
			return true
		}
	}
	return false
}

// literal 是写死的字符串，用 + 连起来的也算。
func literal(e ast.Expr) (string, bool) {
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind == token.STRING {
			s, err := strconv.Unquote(x.Value)
			return s, err == nil
		}
	case *ast.BinaryExpr:
		a, ok := literal(x.X)
		b, ok2 := literal(x.Y)
		return a + b, ok && ok2
	}
	return "", false
}

// callee 是 包名.函数名，不是这种写法时为空。
func callee(c *ast.CallExpr) string {
	if s, ok := c.Fun.(*ast.SelectorExpr); ok {
		if x, ok := s.X.(*ast.Ident); ok {
			return x.Name + "." + s.Sel.Name
		}
	}
	return ""
}

// TestEnglish 查代码里的中文是不是都有英文，有没有该用 say 却没用的地方。
func TestEnglish(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	used := map[string]bool{}
	files := 0
	check := func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() || !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") || strings.HasSuffix(rel, "_templ.go") ||
			slices.ContainsFunc(skipFiles, func(p string) bool { return strings.HasPrefix(rel, p) }) {
			return nil
		}
		files++
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		at := func(n ast.Node) string { return fmt.Sprintf("%s:%d", rel, fset.Position(n.Pos()).Line) }
		// 包级变量在启动时就算好了，那时还不知道说哪种语言，只有 say.New 是读的时候才换的。
		for _, d := range f.Decls {
			if g, ok := d.(*ast.GenDecl); ok {
				ast.Inspect(g, func(n ast.Node) bool {
					if _, ok := n.(*ast.FuncLit); ok {
						return false
					}
					if c, ok := n.(*ast.CallExpr); ok && strings.HasPrefix(callee(c), "say.") && callee(c) != "say.New" {
						t.Errorf("%s 包级变量里不能用 %s：启动时就定下来了，换不了语言", at(c), callee(c))
					}
					return true
				})
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				name := callee(c)
				if name == "errors.New" || strings.HasPrefix(name, "fmt.") {
					for _, a := range c.Args {
						if s, ok := literal(a); ok && chinese(s) {
							t.Errorf("%s 用 say 里的同名函数，不要用 %s，不然英文站看到的是中文：%q", at(c), name, s)
						}
					}
				}
			}
			e, ok := n.(ast.Expr)
			if !ok {
				return true
			}
			s, ok := literal(e)
			if !ok {
				return true
			}
			if _, ok := english[s]; ok {
				used[s] = true
				return false
			}
			if chinese(s) && !slices.Contains(skipText, s) &&
				!slices.ContainsFunc(skipPrefix, func(p string) bool { return strings.HasPrefix(s, p) }) {
				t.Errorf("%s 没有英文，加到 internal/say/english.go：%q", at(e), s)
			}
			return false
		})
		return nil
	}
	for _, dir := range []string{"cmd", "internal"} {
		if err := filepath.WalkDir(filepath.Join(root, dir), check); err != nil {
			t.Fatal(err)
		}
	}
	if files < 100 {
		t.Fatalf("只看了 %d 个文件，路径不对？", files)
	}
	for zh := range english {
		if !used[zh] {
			t.Errorf("代码里已经没有这句了，从 english.go 里删掉：%q", zh)
		}
	}
}

var verbRe = regexp.MustCompile(`%(\[\d+\])?([-+# 0]*[\d.]*[a-zA-Z%])`)

// verbs 按参数的先后列出 %s、%d 这些。
func verbs(s string) []string {
	var out []string
	byArg := map[int]string{}
	n := 0
	for _, m := range verbRe.FindAllStringSubmatch(s, -1) {
		if m[2] == "%" {
			continue
		}
		n++
		if m[1] != "" {
			n, _ = strconv.Atoi(strings.Trim(m[1], "[]"))
		}
		byArg[n] = m[2]
	}
	for i := 1; i <= len(byArg); i++ {
		out = append(out, byArg[i])
	}
	return out
}

// TestVerbs：英文里要填的东西和中文一样，开头结尾的空白和换行也一样，英文里不留中文标点。
func TestVerbs(t *testing.T) {
	for zh, en := range english {
		if a, b := verbs(zh), verbs(en); !slices.Equal(a, b) {
			t.Errorf("要填的对不上 %q 和 %q：\n%q\n%q", a, b, zh, en)
		}
		if strings.HasSuffix(zh, "\n") != strings.HasSuffix(en, "\n") || strings.HasPrefix(zh, "\n") != strings.HasPrefix(en, "\n") {
			t.Errorf("开头结尾的换行不一样：\n%q\n%q", zh, en)
		}
		if chinese(en) || en == "" {
			t.Errorf("英文里有中文或者是空的：%q", en)
		}
	}
}

func TestSay(t *testing.T) {
	defer Use("")
	var errWrapped = errors.New("inner")
	pkg := New("已经是最新版本")
	for _, c := range []struct{ lang, t, f, e, n, list, log string }{
		{"", "已取消。", "数据库已备份到 a\n", "写配置文件：inner", "已经是最新版本", "a、b", "msg=正在关闭…… a=中文"},
		{"zh-TW", "已取消。", "数据库已备份到 a\n", "写配置文件：inner", "已经是最新版本", "a、b", "msg=正在关闭…… a=中文"},
		{"en", "Cancelled.", "The database was backed up to a\n", "write the configuration file: inner", "you already have the latest version", "a, b", `msg="Shutting down..." a=中文`},
	} {
		Use(c.lang)
		var buf bytes.Buffer
		log := slog.New(NewHandler(slog.NewTextHandler(&buf, nil))).With("a", "中文")
		log.InfoContext(context.Background(), "正在关闭……")
		err := Errorf("写配置文件：%w", errWrapped)
		if !errors.Is(err, errWrapped) {
			t.Errorf("%s：包起来的错误找不到了", c.lang)
		}
		got := []string{T("已取消。"), F("数据库已备份到 %s\n", "a"), err.Error(), pkg.Error(), List([]string{"a", "b"})}
		if want := []string{c.t, c.f, c.e, c.n, c.list}; !slices.Equal(got, want) {
			t.Errorf("%s：\n%q\n%q", c.lang, got, want)
		}
		if !strings.Contains(buf.String(), c.log) {
			t.Errorf("%s：日志是 %s", c.lang, buf.String())
		}
	}
	if New("已经是最新版本") == pkg {
		t.Error("两个 New 应该是不同的错误")
	}
}
