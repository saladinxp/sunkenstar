package views

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// PicsData 是星图的一批图，按天分好了段。
type PicsData struct {
	At   forum.PicAt
	Days []PicDay
	Next *forum.PicAt // 下一批从哪开始，没有了是 nil
	User *ent.User
	Part bool // 只要图块（往下滑时脚本来取）
}

// picsDay 是一段至少几张：发图少的站一天只有一两张，挨着的几天合成一段，不然满页都是日期。
const picsDay = 5

// PicDay 是星图上的一段：一天，或者挨着的几天。随手翻时不分，整批是一段，日期是零值。
type PicDay struct {
	From, To time.Time // 最新的一天、最早的一天，站点时区
	Items    []forum.PicItem
}

// NewPics 把一批图按天分段（新的在前）。最后一段没凑够张数、后面又还有的话，留给下一批，免得一段被切成两截。
func NewPics(at forum.PicAt, items []forum.PicItem, next *forum.PicAt, loc *time.Location) PicsData {
	d := PicsData{At: at, Next: next}
	if len(items) == 0 {
		return d
	}
	if at.Mix {
		d.Days = []PicDay{{Items: items}}
		return d
	}
	if loc == nil {
		loc = time.Local
	}
	for _, it := range items {
		t := it.Post.CreatedAt.In(loc)
		n := len(d.Days)
		// 从别处搬来的帖子日期可能不按先后，比这一段还新的就算在这一段里
		if n == 0 || t.Before(d.Days[n-1].To) && !sameDay(t, d.Days[n-1].To) && len(d.Days[n-1].Items) >= picsDay {
			d.Days = append(d.Days, PicDay{From: t, To: t})
			n++
		}
		g := &d.Days[n-1]
		if t.Before(g.To) {
			g.To = t
		}
		g.Items = append(g.Items, it)
	}
	if n := len(d.Days); next != nil && n > 1 && len(d.Days[n-1].Items) < picsDay {
		d.Days = d.Days[:n-1]
		kept := d.Days[n-2].Items
		d.Next = &forum.PicAt{Before: kept[len(kept)-1].PostID}
	}
	return d
}

// rangeClass 让几天、几个月合成一段的日期小一点，左边那一栏放得下。
func rangeClass(big string) string {
	switch n := len([]rune(big)); {
	case n > 5:
		return "long"
	case n > 2:
		return "span"
	}
	return ""
}

func sameDay(a, b time.Time) bool { return a.Format(time.DateOnly) == b.Format(time.DateOnly) }

func (d PicDay) from() string { return d.From.Format(time.DateOnly) }
func (d PicDay) to() string   { return d.To.Format(time.DateOnly) }

// label 是这一段左边的日期：大字、下面的小字、是今天还是星期几。
//
//	25            21–25         10月–12月
//	12月 · 今天    12月          （往年的带上年份）
func (d PicDay) label(ctx context.Context) (big, sub, note string) {
	now := time.Now().In(d.From.Location())
	month := func(t time.Time) string { return strings.Fields(i18n.T(ctx, "pics.months"))[t.Month()-1] }
	switch {
	case d.From.Year() != d.To.Year():
		return month(d.To) + "–" + month(d.From), strconv.Itoa(d.To.Year()) + "–" + strconv.Itoa(d.From.Year()), ""
	case d.From.Month() != d.To.Month():
		if big = month(d.To) + "–" + month(d.From); d.From.Year() != now.Year() {
			sub = i18n.T(ctx, "pics.year", d.From.Year())
		}
		return big, sub, ""
	}
	big, sub = strconv.Itoa(d.From.Day()), month(d.From)
	if d.From.Year() != now.Year() {
		sub = i18n.T(ctx, "pics.year_month", d.From.Year(), sub)
	}
	switch {
	case !sameDay(d.From, d.To):
		big = strconv.Itoa(d.To.Day()) + "–" + big
	case sameDay(d.From, now):
		note = i18n.T(ctx, "dm.today")
	case sameDay(d.From, now.AddDate(0, 0, -1)):
		note = i18n.T(ctx, "dm.yesterday")
	default:
		note = dayName(ctx, d.From.Weekday())
	}
	return big, sub, note
}

func picsURL(at forum.PicAt) string {
	if at.Mix {
		return fmt.Sprintf("/pics?by=mix&at=%d&to=%d", at.At, at.To)
	}
	return fmt.Sprintf("/pics?before=%d", at.Before)
}

func picsOffURL(postID int) string { return fmt.Sprintf("/p/%d/pics", postID) }

// canPics 表示这层楼的菜单里放"不放进星图"（或者"放回星图"）：星图开着，正文里有图，
// 本来就不放的（匿名的、不是谁都能看的版块）不用给。
func (v Viewer) canPics(t *ent.Thread, p *ent.Post) bool {
	if !v.Pics || !strings.Contains(p.Body, "![") || t.Anonymous {
		return false
	}
	if b := t.Edges.Board; b != nil && (b.Anonymous || b.ViewAccess != "all") {
		return false
	}
	if p.PicsOff == forum.PicsOn {
		return forum.CanHidePics(v.User, t, p)
	}
	return forum.CanShowPics(v.User, t, p)
}
