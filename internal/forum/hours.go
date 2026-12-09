package forum

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/user"
)

// 发言时段：站长设好星期几的几点到几点能发言，别的时间是"休息时间"，只能看。默认不限制。
//
//   - 休息时间不能发主题、回帖、发楼中楼，也不能编辑（不然把旧帖改成别的内容就绕过去了）；
//     看帖、搜索、点表情、投票、收藏、签到、私信、举报、删自己的帖子照常；
//   - 每个版块能单独设：跟全站一样（默认）、一直能发言、有自己的时段；
//   - 版主（管理员、全站版主、这个版块的版块版主）在自己管的版块里不受限制；
//   - 先审后发的帖子，投的时候要在发言时段里，版主什么时候通过都行；
//   - 每天一个时段，按站点时区算，结束不比开始晚就是到第二天（18:00 到 02:00），两个一样是整整一天。
//
// 全站的设置有缓存（见 settings.go），要在开事务之前读好传进去；版块自己的跟着版块那一行走。

const hoursKey = "hours"

// 版块的发言时段怎么算。boards.hours 里存的是前两个，或者自己的时段（WeekHours 的 JSON）。
const (
	HoursSite   = ""       // 跟全站一样
	HoursAlways = "always" // 一直能发言
	HoursOwn    = "own"    // 有自己的时段
)

// HoursModes 是版块发言时段的全部选项，后台按这个顺序列。
var HoursModes = []string{HoursSite, HoursAlways, HoursOwn}

const dayMinutes = 24 * 60

// DayHours 是一天的发言时段，From、To 是从零点起的分钟数。
type DayHours struct {
	On   bool `json:"on"` // 这一天开不开放
	From int  `json:"from"`
	To   int  `json:"to"` // 不比 From 大就是到第二天
}

// Overnight 表示到第二天才结束。
func (d DayHours) Overnight() bool { return d.To <= d.From }

// WeekHours 是一个星期的发言时段，下标是 time.Weekday（0 是星期日）。
type WeekHours [7]DayHours

// DefaultWeek 是第一次打开设置时填好的时段：每天 8:00 到 23:00。
func DefaultWeek() WeekHours {
	var w WeekHours
	for i := range w {
		w[i] = DayHours{On: true, From: 8 * 60, To: 23 * 60}
	}
	return w
}

func (w WeekHours) valid() bool {
	on := false
	for _, d := range w {
		if d.From < 0 || d.From >= dayMinutes || d.To < 0 || d.To >= dayMinutes {
			return false
		}
		on = on || d.On
	}
	return on
}

// window 是 t 往后第 i 天开始的那一段，按 t 的时区算。那天不开放时 ok 是 false。
func (w WeekHours) window(t time.Time, i int) (from, to time.Time, ok bool) {
	y, m, d := t.Date()
	h := w[time.Date(y, m, d+i, 12, 0, 0, 0, t.Location()).Weekday()]
	if !h.On {
		return from, to, false
	}
	from = time.Date(y, m, d+i, 0, h.From, 0, 0, t.Location())
	if h.Overnight() {
		i++
	}
	return from, time.Date(y, m, d+i, 0, h.To, 0, 0, t.Location()), true
}

// covering 是 t 所在的那一段什么时候结束。昨天的一段可能过了零点还没完，两段都算上时取晚的。
func (w WeekHours) covering(t time.Time) (end time.Time, ok bool) {
	for i := -1; i <= 0; i++ {
		if from, to, on := w.window(t, i); on && !t.Before(from) && t.Before(to) && to.After(end) {
			end, ok = to, true
		}
	}
	return end, ok
}

// Open 表示 t 这个时候能发言。t 要带着站点时区。
func (w WeekHours) Open(t time.Time) bool {
	_, ok := w.covering(t)
	return ok
}

// Until 是现在（t）能发言时，能发到什么时候；首尾相接的几段连着算。t 不在时段里，或者一直都开着，返回零值。
func (w WeekHours) Until(t time.Time) time.Time {
	var end time.Time
	for range 10 { // 每次走到另一天的一段，一个星期只有七段，走了十次还没断就是一直开着
		next, ok := w.covering(t)
		if !ok {
			return end
		}
		end, t = next, next
	}
	return time.Time{}
}

// Next 是 t 以后下一次什么时候开始能发言，一天都不开放时是零值。
func (w WeekHours) Next(t time.Time) time.Time {
	for i := range 8 {
		if from, _, ok := w.window(t, i); ok && from.After(t) {
			return from
		}
	}
	return time.Time{}
}

// DayInput 是表单里填的一天，时间写成 15:04。
type DayInput struct {
	On       bool
	From, To string
}

// WeekInput 是表单里填的一个星期，下标和 WeekHours 一样。
type WeekInput [7]DayInput

// WeekText 把时段写成表单里的样子。
func WeekText(w WeekHours) WeekInput {
	var in WeekInput
	for i, d := range w {
		in[i] = DayInput{On: d.On, From: ClockText(d.From), To: ClockText(d.To)}
	}
	return in
}

// ClockText 把从零点起的分钟数写成 08:00。
func ClockText(min int) string {
	return time.Date(2000, 1, 1, 0, min, 0, 0, time.UTC).Format("15:04")
}

// parseClock 认 8:00、08:00、08:00:00 和全角冒号，24:00 当作零点。
func parseClock(s string) (int, bool) {
	s = strings.ReplaceAll(strings.TrimSpace(s), "：", ":")
	if s == "24:00" {
		return 0, true
	}
	for _, layout := range []string{"15:04", "15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Hour()*60 + t.Minute(), true
		}
	}
	return 0, false
}

// Hours 整理并检查填的时段，填得不对时返回错误的文案键。没勾的那天时间填错了不要紧，换成默认的。
func (in WeekInput) Hours() (WeekHours, string) {
	w, on := DefaultWeek(), false
	for i, d := range in {
		from, ok1 := parseClock(d.From)
		to, ok2 := parseClock(d.To)
		w[i].On = d.On
		if ok1 && ok2 {
			w[i].From, w[i].To = from, to
		} else if d.On {
			return w, "err.hours_time"
		}
		on = on || d.On
	}
	if !on {
		return w, "err.hours_none"
	}
	return w, ""
}

// HoursSettings 是全站的发言时段。
type HoursSettings struct {
	On   bool      `json:"on"` // 不打开就是随时能发言
	Week WeekHours `json:"week"`

	any bool // 随便什么时候都行，版块自己的时段也不管，见 anyTime
}

// anyTime 是不看发言时段：版主通过待审核的帖子（投的时候已经看过了）、移动主题。
var anyTime = HoursSettings{any: true}

// HoursSettings 返回全站现在的设置，没设置过是不限制。存坏了的（手工改过数据库）也当没设置过：
// 每个帖子页都要读它，报错的话连看帖都不行，后台那一页也打不开，没法重新保存。
func (s *Service) HoursSettings(ctx context.Context) (HoursSettings, error) {
	def := HoursSettings{Week: DefaultWeek()}
	raw, err := s.setting(ctx, hoursKey)
	if err != nil || raw == "" {
		return def, err
	}
	var h HoursSettings
	if json.Unmarshal([]byte(raw), &h) != nil || !h.Week.valid() {
		return def, nil
	}
	return h, nil
}

// hoursNow 是发帖、回帖时要看的时段：审核通过（ap 不为空）的不看。
func (s *Service) hoursNow(ctx context.Context, ap *approval) (HoursSettings, error) {
	if ap != nil {
		return anyTime, nil
	}
	return s.HoursSettings(ctx)
}

// SetHoursSettings 保存全站的发言时段，只有管理员能改，改了马上生效。关掉时填的时段也留着，下次打开还在。
func (s *Service) SetHoursSettings(ctx context.Context, actor *ent.User, on bool, in WeekInput) (HoursSettings, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return HoursSettings{}, ErrForbidden
	}
	w, bad := in.Hours()
	if bad != "" {
		if on {
			return HoursSettings{}, FormError{"hours": bad}
		}
		w = DefaultWeek() // 关掉的时候不为难人
	}
	h, value := HoursSettings{On: on, Week: w}, ""
	if h != (HoursSettings{Week: DefaultWeek()}) {
		b, err := json.Marshal(h)
		if err != nil {
			return h, err
		}
		value = string(b)
	}
	if err := s.tx(ctx, func(tx *ent.Tx) error { return s.putSetting(ctx, tx, hoursKey, value) }); err != nil {
		return h, err
	}
	s.forgetSetting(hoursKey)
	return h, nil
}

// BoardHours 是版块自己的设置：跟全站一样、一直能发言，还是有自己的时段（这时 w 是它的时段）。
func BoardHours(b *ent.Board) (mode string, w WeekHours) {
	switch b.Hours {
	case HoursSite, HoursAlways:
		return b.Hours, w
	}
	if err := json.Unmarshal([]byte(b.Hours), &w); err != nil || !w.valid() {
		return HoursSite, WeekHours{}
	}
	return HoursOwn, w
}

// of 是版块 b 照哪个时段。limited 为 false 时随时能发言，own 表示时段是版块自己的。
func (h HoursSettings) of(b *ent.Board) (w WeekHours, own, limited bool) {
	if h.any {
		return w, false, false
	}
	switch mode, bw := BoardHours(b); mode {
	case HoursAlways:
		return w, false, false
	case HoursOwn:
		return bw, true, true
	}
	return h.Week, false, h.On
}

// LocalNow 是站点时区里现在的时间。
func (s *Service) LocalNow() time.Time { return s.Now().In(s.loc()) }

// resting 是休息时间里 u 不能在版块 b 发言的说明，能发言时返回 nil。
func (s *Service) resting(u *ent.User, b *ent.Board, site HoursSettings, reply bool) *BoardDenied {
	w, own, limited := site.of(b)
	if !limited || CanModerateBoard(u, b.ID) {
		return nil
	}
	now := s.LocalNow()
	if w.Open(now) {
		return nil
	}
	return &BoardDenied{Reply: reply, Resting: true, OwnHours: own, Hours: w, Now: now, Opens: w.Next(now)}
}

// EditDenied 说明 u 现在为什么不能编辑版块 b 里自己的帖子（休息时间），能编辑时返回 nil。
func (s *Service) EditDenied(u *ent.User, b *ent.Board, site HoursSettings) *BoardDenied {
	return s.resting(u, b, site, true)
}

// RestSoon 是快到休息时间时提前多久说一声。
const RestSoon = 30 * time.Minute

// RestingAt 是 u 在版块 b 马上（RestSoon 以内）就不能发言了：什么时候开始，还有多久。
// 还早、不受限制、已经是休息时间时是零值。
func (s *Service) RestingAt(u *ent.User, b *ent.Board, site HoursSettings) (time.Time, time.Duration) {
	w, _, limited := site.of(b)
	if !limited || CanModerateBoard(u, b.ID) {
		return time.Time{}, 0
	}
	now := s.LocalNow()
	if end := w.Until(now); !end.IsZero() && end.Sub(now) <= RestSoon {
		return end, end.Sub(now)
	}
	return time.Time{}, 0
}
