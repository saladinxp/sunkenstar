package views

import (
	"context"
	"strings"
	"time"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// RenameData 是改用户名那一页。
type RenameData struct {
	Name string // 填的新名字
	OK   bool   // 查过了，能用
	Err  string // 不能用是为什么（i18n 键）
	Done bool
	Rule forum.RenameRule
	Now  time.Time
	Loc  *time.Location
}

// locked 表示现在改不了：改过没多久。
func (d RenameData) locked() bool { return !d.Rule.Next.IsZero() }

func dateText(t time.Time, loc *time.Location) string {
	if loc != nil {
		t = t.In(loc)
	}
	return t.Format(time.DateOnly)
}

// joinNames 把几个名字写在一起。
func joinNames(ctx context.Context, names []string) string {
	return strings.Join(names, i18n.T(ctx, "settings.comma"))
}
