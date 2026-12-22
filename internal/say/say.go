// Package say 决定写在终端里的话说中文还是英文：命令行的输出、启动日志、报错、参数说明。
// 网页上的文案不在这里，见 internal/i18n：网页每个人看到的语言可以不一样，终端里只有一种。
//
// 用法和 gettext 一样：代码里照旧写中文，英文写在 english.go，用中文原句当键。
//
//	say.Printf("备份完成：%s\n", name)
//	return say.Errorf("读取 %s 失败：%w", path, err)
//	log.Info("沉星已启动")                日志不用包，NewHandler 会换掉
//
// 加了、改了中文就要在 english.go 里跟着改，漏了的 TestEnglish 会指出来。
package say

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
)

// lang 返回现在用哪种语言，"en" 是英文，别的都是中文（没有繁体）。
var lang atomic.Pointer[func() string]

// Use 从现在起说这种语言。
func Use(code string) { Follow(func() string { return code }) }

// Follow 每次说话前都问一遍 f：站长在后台改了语言，日志马上跟着变。
func Follow(f func() string) { lang.Store(&f) }

// English 表示现在说英文。没有设置过时是中文。
func English() bool {
	f := lang.Load()
	return f != nil && (*f)() == "en"
}

// Lang 是现在的语言，"en" 或 "zh-CN"。要用 internal/i18n 的文案时传给它。
func Lang() string {
	if English() {
		return "en"
	}
	return "zh-CN"
}

// T 把中文换成现在的语言。没有译文的原样返回。
func T(zh string) string {
	if English() {
		return translate(zh)
	}
	return zh
}

func translate(zh string) string {
	if en, ok := english[zh]; ok {
		return en
	}
	return zh
}

// Both 中英文各说一遍，中间用 / 隔开。给还不知道该说哪种语言的时候用（第一次启动，安装向导还没走）。
func Both(zh string) string { return zh + " / " + translate(zh) }

// 下面几个和 fmt、errors 里的同名函数一样，只是先换成现在的语言。
// 函数里的 if false 是给 go vet 看的：有了它，参数和 %s、%d 对不上时 vet 照样查得出来。

func F(format string, a ...any) string {
	if false {
		return fmt.Sprintf(format, a...)
	}
	return fmt.Sprintf(T(format), a...)
}

func Errorf(format string, a ...any) error {
	if false {
		return fmt.Errorf(format, a...)
	}
	return fmt.Errorf(T(format), a...)
}

func Printf(format string, a ...any) {
	if false {
		fmt.Printf(format, a...)
	}
	fmt.Printf(T(format), a...)
}

func Fprintf(w io.Writer, format string, a ...any) {
	if false {
		fmt.Fprintf(w, format, a...)
	}
	fmt.Fprintf(w, T(format), a...)
}

func Print(zh string)                 { fmt.Print(T(zh)) }
func Println(zh string)               { fmt.Println(T(zh)) }
func Fprint(w io.Writer, zh string)   { fmt.Fprint(w, T(zh)) }
func Fprintln(w io.Writer, zh string) { fmt.Fprintln(w, T(zh)) }

// New 和 errors.New 一样，每次得到的都是不同的错误。读的时候才换语言，所以能写在包级变量里。
func New(zh string) error { return &text{zh} }

type text struct{ zh string }

func (t *text) Error() string { return T(t.zh) }

// List 把几样东西连成一句：中文用顿号，英文用逗号。
func List(items []string) string {
	if English() {
		return strings.Join(items, ", ")
	}
	return strings.Join(items, "、")
}

// NewHandler 包住写日志的 h，把日志的那句话换成现在的语言。后面的 键=值 不动。
func NewHandler(h slog.Handler) slog.Handler { return &handler{h} }

type handler struct{ slog.Handler }

func (h *handler) Handle(ctx context.Context, r slog.Record) error {
	r.Message = T(r.Message)
	return h.Handler.Handle(ctx, r)
}

func (h *handler) WithAttrs(a []slog.Attr) slog.Handler { return &handler{h.Handler.WithAttrs(a)} }
func (h *handler) WithGroup(name string) slog.Handler   { return &handler{h.Handler.WithGroup(name)} }
