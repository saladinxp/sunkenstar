package views

import (
	"context"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// SlowData 是版主设慢速模式、定时锁定的那一页（见 forum/slowmode.go）。
type SlowData struct {
	Thread *ent.Thread
	Pace   forum.Pace

	// 填的东西，出错时原样放回去。
	Slow   int    // 每人隔几分钟，0 是不限
	For    string // 慢速模式开多久：分钟数，空的是一直开着，keep 是到原来定好的时间
	Until  bool   // 现在就锁、到时候解开（不勾就是到时候锁上）
	When   string // 定时：多少分钟以后，at 是自己选时间
	At     string // 自己选的时间
	Errors map[string]string
}

// 几个下拉框里能选的，都是分钟。
var (
	SlowGaps  = []int{1, 5, 10, 30, 60, 3 * 60, 12 * 60, 24 * 60}
	SlowSpans = []int{60, 3 * 60, 12 * 60, 24 * 60, 3 * 24 * 60, 7 * 24 * 60}
	LockSpans = []int{60, 3 * 60, 12 * 60, 24 * 60, 3 * 24 * 60, 7 * 24 * 60, 30 * 24 * 60}
)

// LockTimeForm 是自己选时间的输入框（datetime-local）的格式。
const LockTimeForm = "2006-01-02T15:04"

func slowURL(threadID int) string { return "/t/" + strconv.Itoa(threadID) + "/slow" }

func minutesText(ctx context.Context, n int) string {
	return leftText(ctx, time.Duration(n)*time.Minute)
}

// slowGaps 是能选的间隔；接口能设成别的数，那时把现在的也放进去。
func (d SlowData) slowGaps() []int {
	out := make([]int, 0, len(SlowGaps)+1)
	placed := d.Slow == 0
	for _, n := range SlowGaps {
		if !placed && d.Slow <= n {
			placed = true
			if d.Slow < n {
				out = append(out, d.Slow)
			}
		}
		out = append(out, n)
	}
	return out
}

// lockWhen 是定的时间："今天 18:00""明天 18:00""星期一 18:00"，一个星期以后的写日期。都是站点时区。
func lockWhen(ctx context.Context, now, at time.Time) string {
	if at.Sub(now) < 6*24*time.Hour {
		return hoursWhen(ctx, now, at)
	}
	year := at.Year() != now.Year()
	switch {
	case isEN(ctx) && year:
		return at.Format("on Jan 2, 2006 at 15:04")
	case isEN(ctx):
		return at.Format("on Jan 2 at 15:04")
	case year:
		return at.Format("2006年1月2日 15:04")
	}
	return at.Format("1月2日 15:04")
}

// slowNote 是回复框上面那句慢速模式的说明。
func slowNote(ctx context.Context, p forum.Pace) string {
	s := i18n.T(ctx, "slow.note", leftText(ctx, p.Gap))
	if !p.Until.IsZero() {
		s = sentences(ctx, s, i18n.T(ctx, "slow.until", lockWhen(ctx, p.Now, p.Until)))
	}
	return s
}

// turnNote 说什么时候自动锁上、解开，没定时间时是空的。
func turnNote(ctx context.Context, t *ent.Thread, p forum.Pace) string {
	switch {
	case p.Turn.IsZero():
		return ""
	case t.Locked:
		return i18n.T(ctx, "turn.unlock", lockWhen(ctx, p.Now, p.Turn))
	}
	return i18n.T(ctx, "turn.lock", lockWhen(ctx, p.Now, p.Turn))
}

// secsLeft 是 d 还有几秒，往上取整。
func secsLeft(d time.Duration) string { return strconv.Itoa(int((d + time.Second - 1) / time.Second)) }

// paceLogText 是管理日志里慢速模式、定时锁定的说明，存的是 "10 2026-12-26 15:00""lock 2026-12-26 15:00"。
func paceLogText(ctx context.Context, l *ent.ModLog) string {
	what, at, _ := strings.Cut(l.Detail, " ")
	if l.Action == modlog.ActionThreadTimer {
		return i18n.T(ctx, "log.timer_"+what, at)
	}
	n, err := strconv.Atoi(what)
	switch {
	case err != nil:
		return l.Detail
	case at == "":
		return i18n.T(ctx, "log.slow_gap", minutesText(ctx, n))
	}
	return i18n.T(ctx, "log.slow_until", minutesText(ctx, n), at)
}
