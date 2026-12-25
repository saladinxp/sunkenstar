package views

import (
	"context"
	"fmt"
	"strings"
	"time"

	"sunkenstar/internal/i18n"
)

// remindURL 是定提醒、取消提醒的地址（POST，pick 是挑的时间，at、note 是自己选的时间和备注，act=clear 是取消）。
func remindURL(threadID int) string { return fmt.Sprintf("/t/%d/remind", threadID) }

// SavedMark 是看的人对一个主题的收藏，和定的提醒。时间都是站点时区。
type SavedMark struct {
	On     bool
	Remind time.Time // 什么时候提醒，零值是没定
	Note   string    // 提醒的备注
	Now    time.Time

	// 刚交上来的自己选的时间有问题：说哪里不对，填的留着
	Err              string
	FormAt, FormNote string
}

// remindWhen 和 lockWhen 一样，只是不写年份：最远一年，按钮上又放不下。
func remindWhen(ctx context.Context, now, at time.Time) string {
	if at.Sub(now) < 6*24*time.Hour {
		return hoursWhen(ctx, now, at)
	}
	if isEN(ctx) {
		return at.Format("on Jan 2 at 15:04")
	}
	return at.Format("1月2日 15:04")
}

// remindTime 是单独写出来的时间，英文不带前面的 on。
func remindTime(ctx context.Context, now, at time.Time) string {
	return strings.TrimPrefix(remindWhen(ctx, now, at), "on ")
}

func (m SavedMark) label(ctx context.Context) string {
	if m.Remind.IsZero() {
		return i18n.T(ctx, "remind.add")
	}
	return remindTime(ctx, m.Now, m.Remind)
}

func (m SavedMark) heading(ctx context.Context) string {
	if m.Remind.IsZero() {
		return i18n.T(ctx, "remind.when")
	}
	return i18n.T(ctx, "remind.change")
}

// ownAt 是"自己选时间"里先填好的时间：定过的填定过的，没定过的填明天早上。
func (m SavedMark) ownAt() string {
	switch {
	case m.Err != "":
		return m.FormAt
	case !m.Remind.IsZero():
		return m.Remind.Format(LockTimeForm)
	}
	return morning(m.Now, 1).Format(LockTimeForm)
}

func (m SavedMark) ownNote() string {
	if m.Err != "" {
		return m.FormNote
	}
	return m.Note
}

// remindPick 是一个现成的时间。
type remindPick struct {
	Key string // 文案的键
	At  time.Time
}

const (
	remindMorning = 9  // 早上几点
	remindEvening = 20 // 晚上几点
)

// morning 是 now 过 days 天以后那天的早上。
func morning(now time.Time, days int) time.Time {
	y, m, d := now.Date()
	return time.Date(y, m, d+days, remindMorning, 0, 0, 0, now.Location())
}

// picks 是现成的几个时间，早的在前，说的是同一个时候的只留一个：下午四点以后没有"今晚"（和 3 小时后差不多），星期五的"周末"就是明天早上，
// 星期天的"下周一"也是。半夜里说的早上是睡醒以后，不是后天。
func (m SavedMark) picks() []remindPick {
	now := m.Now
	out := []remindPick{{"remind.soon", now.Add(3 * time.Hour).Truncate(time.Minute)}}
	if now.Hour() < 5 {
		out = append(out, remindPick{"remind.morning", morning(now, 0)})
	}
	if now.Hour() < remindEvening-4 {
		y, mo, d := now.Date()
		out = append(out, remindPick{"remind.tonight", time.Date(y, mo, d, remindEvening, 0, 0, 0, now.Location())})
	}
	out = append(out, remindPick{"remind.tomorrow", morning(now, 1)})
	wd := now.Weekday()
	if wd >= time.Monday && wd <= time.Thursday {
		out = append(out, remindPick{"remind.weekend", morning(now, int(time.Saturday-wd))})
	}
	if wd != time.Sunday {
		out = append(out, remindPick{"remind.monday", morning(now, int(time.Monday-wd)+7)})
	}
	// 1 月 31 日过一个月是 2 月的最后一天，不是 3 月 3 日
	y, mo, d := now.Date()
	last := time.Date(y, mo+2, 0, 0, 0, 0, 0, now.Location()).Day()
	return append(out, remindPick{"remind.month", time.Date(y, mo+1, min(d, last), remindMorning, 0, 0, 0, now.Location())})
}
