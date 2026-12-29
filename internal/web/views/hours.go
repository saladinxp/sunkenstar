package views

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// 发言时段（见 forum 包 hours.go）在页面上的说法。时间都按站点时区写；访客可能在别的时区，
// 所以说"几点能发言"时后面总带着还有多久。

// HoursAdminData 是后台的"发言时段"页。
type HoursAdminData struct {
	Now    forum.HoursSettings // 正在用的设置，上面那句"现在能不能发言"按它算
	On     bool                // 下面两样是表单里的，出错重新显示时是填的
	Week   forum.WeekInput
	Errors map[string]string
	Saved  bool
	Clock  time.Time    // 站点时区里现在的时间
	Boards []*ent.Board // 没有跟全站一样的版块
}

// weekOrder 是页面上七天的顺序，从星期一开始。
var weekOrder = [7]time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday, time.Sunday}

func dayKey(d time.Weekday) string { return "hours.day_" + strconv.Itoa(int(d)) }

func dayField(d time.Weekday, name string) string { return "day_" + strconv.Itoa(int(d)) + "_" + name }

// dayName 是"星期一"。
func dayName(ctx context.Context, d time.Weekday) string { return i18n.T(ctx, dayKey(d)) }

// overnight 表示表单里这一天到第二天才结束（填的都是 08:00 这样的，直接比就行）。
func overnight(d forum.DayInput) bool { return d.From != "" && d.To != "" && d.To <= d.From }

// hoursText 是一个星期的时段："每天 08:00–23:00"，每天不一样时写成"周一到周五 08:00–18:00；周六 10:00–24:00"。
func hoursText(ctx context.Context, w forum.WeekHours) string {
	var parts []string
	for i := 0; i < len(weekOrder); {
		first, j := w[weekOrder[i]], i+1
		for j < len(weekOrder) && w[weekOrder[j]] == first {
			j++
		}
		if first.On {
			days := i18n.T(ctx, dayKey(weekOrder[i])+"s")
			switch {
			case i == 0 && j == len(weekOrder):
				days = i18n.T(ctx, "hours.every_day")
			case j > i+1:
				days = i18n.T(ctx, "hours.days", days, i18n.T(ctx, dayKey(weekOrder[j-1])+"s"))
			}
			parts = append(parts, days+" "+spanText(ctx, first))
		}
		i = j
	}
	return strings.Join(parts, i18n.T(ctx, "hours.sep"))
}

// spanText 是一天的时段。到零点写成 24:00，过了零点的说明是第二天。
func spanText(ctx context.Context, d forum.DayHours) string {
	from, to := forum.ClockText(d.From), forum.ClockText(d.To)
	switch {
	case d.From == 0 && d.To == 0:
		return i18n.T(ctx, "hours.all_day")
	case d.To == 0:
		return from + "–24:00"
	case d.Overnight():
		return i18n.T(ctx, "hours.next_day", from, to)
	}
	return from + "–" + to
}

// hoursWhen 是从 now 看的 at："今天 08:00""明天 08:00""星期一 08:00"。两个都是站点时区。
func hoursWhen(ctx context.Context, now, at time.Time) string {
	noon := func(t time.Time) time.Time {
		y, m, d := t.Date()
		return time.Date(y, m, d, 12, 0, 0, 0, time.UTC)
	}
	clock := at.Format("15:04")
	switch days := int(noon(at).Sub(noon(now)) / (24 * time.Hour)); {
	case days <= 0:
		return i18n.T(ctx, "hours.today", clock)
	case days == 1:
		return i18n.T(ctx, "hours.tomorrow", clock)
	case days < 7:
		return i18n.T(ctx, "hours.on_day", dayName(ctx, at.Weekday()), clock)
	}
	return i18n.T(ctx, "hours.next_week", dayName(ctx, at.Weekday()), clock)
}

// leftText 是还有多久，只写最大的两样："1 天 3 小时""9 小时 40 分钟""12 分钟"。不满一分钟算一分钟。
func leftText(ctx context.Context, d time.Duration) string {
	n := max(int((d+time.Minute-1)/time.Minute), 1)
	var parts []string
	for _, u := range []struct {
		key string
		min int
	}{{"hours.unit_day", 24 * 60}, {"hours.unit_hour", 60}, {"hours.unit_min", 1}} {
		if v := n / u.min; v > 0 && len(parts) < 2 {
			parts = append(parts, i18n.T(ctx, u.key, v))
		} else if len(parts) > 0 {
			break // 正好 9 小时就不写 0 分钟，也不跳过小时去写分钟
		}
		n %= u.min
	}
	return strings.Join(parts, " ")
}

// restText 说明现在是休息时间、什么时候能发言。
func restText(ctx context.Context, d *forum.BoardDenied) string {
	key := "hours.rest_site"
	if d.OwnHours {
		key = "hours.rest_board"
	}
	return i18n.T(ctx, key, hoursWhen(ctx, d.Now, d.Opens), leftText(ctx, d.Opens.Sub(d.Now)))
}

// opensIn 是还有几秒能发言，页面脚本到时候把说明换成"可以发言了"。
func opensIn(d *forum.BoardDenied) string {
	return strconv.Itoa(int((d.Opens.Sub(d.Now) + time.Second - 1) / time.Second))
}

// hoursNotes 是版块页头上关于发言时段的说明：现在是休息时间的说什么时候开始；版块有自己的时段的写出来。
func hoursNotes(ctx context.Context, b *ent.Board, denied *forum.BoardDenied) []string {
	if denied != nil && denied.Resting {
		return []string{
			i18n.T(ctx, "hours.note_rest", hoursWhen(ctx, denied.Now, denied.Opens), leftText(ctx, denied.Opens.Sub(denied.Now))),
			i18n.T(ctx, "hours.note_hours", hoursText(ctx, denied.Hours)),
		}
	}
	if mode, w := forum.BoardHours(b); mode == forum.HoursOwn {
		return []string{i18n.T(ctx, "hours.note_hours", hoursText(ctx, w))}
	}
	return nil
}

// resting 是发帖页上"现在是休息时间"的说明：选中的版块在休息。
func (d NewThreadData) resting() *forum.BoardDenied {
	if b := d.chosen(); b != nil {
		return d.Denied[b.ID] // 能选的里面，不能发的只有在休息的
	}
	return nil
}

// anyResting 表示有版块在休息。
func (d NewThreadData) anyResting() bool {
	for _, no := range d.Denied {
		if no.Resting {
			return true
		}
	}
	return false
}

// restAttrs 是下拉框里在休息的版块带的说明，换版块时页面脚本拿它换掉上面那句。
func (d NewThreadData) restAttrs(ctx context.Context, b *ent.Board) templ.Attributes {
	no := d.Denied[b.ID]
	if no == nil || !no.Resting {
		return nil
	}
	return templ.Attributes{"data-rest": restText(ctx, no), "data-opens": opensIn(no)}
}

// lead 是后台页上面那句结论：现在能不能发言，到什么时候。
func (d HoursAdminData) lead(ctx context.Context) deskNow {
	w, clock := d.Now.Week, d.clock(ctx)
	if !d.Now.On {
		return deskNow{"clock", "gray", i18n.T(ctx, "hours.status_off"), i18n.T(ctx, "hours.status_off_text") + clock}
	}
	exempt := i18n.T(ctx, "hours.exempt")
	if !w.Open(d.Clock) {
		at := w.Next(d.Clock)
		return deskNow{"moon", "plum", i18n.T(ctx, "hours.status_rest", hoursWhen(ctx, d.Clock, at)), i18n.T(ctx, "hours.status_left", leftText(ctx, at.Sub(d.Clock))) + clock + exempt}
	}
	end := w.Until(d.Clock)
	if end.IsZero() {
		return deskNow{"clock", "ok", i18n.T(ctx, "hours.status_always"), clock}
	}
	return deskNow{"clock", "ok", i18n.T(ctx, "hours.status_open", hoursWhen(ctx, d.Clock, end)), i18n.T(ctx, "hours.status_left", leftText(ctx, end.Sub(d.Clock))) + clock + exempt}
}

// clock 是站点时间和时区："站点时间现在是 2026-12-22 14:32（Asia/Shanghai，UTC+08:00）"。
func (d HoursAdminData) clock(ctx context.Context) string {
	zone := "UTC" + d.Clock.Format("-07:00")
	if name := d.Clock.Location().String(); name != "Local" && name != "UTC" {
		zone = name + i18n.T(ctx, "hours.zone_sep") + zone
	}
	return i18n.T(ctx, "hours.clock", d.Clock.Format("2006-01-02 15:04"), zone)
}

// ---- 时间轴 ----

// hoursBar 是时间轴上的一段：从哪开始、多宽，都是占一整天的百分之几。
type hoursBar struct{ X, W string }

// alwaysOpen 是一直能发言的版块的时间轴。
var alwaysOpen = forum.WeekText(forum.WeekHours{{On: true}, {On: true}, {On: true}, {On: true}, {On: true}, {On: true}, {On: true}})

func percent(minutes int) string {
	return strconv.FormatFloat(float64(minutes)/14.4, 'f', 2, 64) + "%"
}

type axisTick struct{ X, Anchor, Text string }

// axisTicks 是时间轴上面的刻度。离现在两个小时以内的不写，给"现在"让地方。
func axisTicks(ctx context.Context, now time.Time) []axisTick {
	var out []axisTick
	for h := 0; h <= 24; h += 6 {
		t := axisTick{percent(h * 60), "middle", strconv.Itoa(h)}
		switch h {
		case 0:
			t.Anchor, t.Text = "start", i18n.T(ctx, "hours.axis_0")
		case 24:
			t.Anchor = "end"
		}
		if gap := now.Hour()*60 + now.Minute() - h*60; gap <= -120 || gap >= 120 {
			out = append(out, t)
		}
	}
	return out
}

// dayPart 是这个时间在一天里的位置。
func dayPart(t time.Time) string { return percent(t.Hour()*60 + t.Minute()) }

// dayBars 是一天里的两段：前一天延过零点的，和这一天自己的。没勾的、时间没填对的是空的一段。
func dayBars(w forum.WeekInput, day time.Weekday) (tail, on hoursBar) {
	read := func(d forum.DayInput) (from, to int, ok bool) {
		a, err1 := time.Parse("15:04", d.From)
		b, err2 := time.Parse("15:04", d.To)
		return a.Hour()*60 + a.Minute(), b.Hour()*60 + b.Minute(), d.On && err1 == nil && err2 == nil
	}
	tail, on = hoursBar{"0%", "0%"}, hoursBar{"0%", "0%"}
	if from, to, ok := read(w[(day+6)%7]); ok && to <= from {
		tail.W = percent(to)
	}
	if from, to, ok := read(w[day]); ok {
		if to <= from {
			to = 24 * 60
		}
		on = hoursBar{percent(from), percent(to - from)}
	}
	return tail, on
}

// boardHoursText 是后台页里一个版块自己的设置。
func boardHoursText(ctx context.Context, b *ent.Board) string {
	mode, w := forum.BoardHours(b)
	if mode == forum.HoursOwn {
		return hoursText(ctx, w)
	}
	return i18n.T(ctx, hoursModeKey(mode))
}

// hoursModeKey 是版块发言时段的一个选项的文案键。
func hoursModeKey(mode string) string {
	if mode == forum.HoursSite {
		return "hours.opt_site"
	}
	return "hours.opt_" + mode
}
