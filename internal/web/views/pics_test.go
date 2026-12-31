package views

import (
	"context"
	"net/url"
	"slices"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// 星图按天分段：一天够五张就自己一段，不够的和前几天合在一起；最后一段没凑够、后面还有的留给下一批。
func TestPicDays(t *testing.T) {
	loc := time.FixedZone("东八区", 8*3600)
	id := 1000
	mk := func(at string, n int) (out []forum.PicItem) {
		tm, err := time.ParseInLocation("2006-01-02 15:04", at, loc)
		if err != nil {
			t.Fatal(err)
		}
		for range n {
			id--
			out = append(out, forum.PicItem{Pic: &ent.Pic{PostID: id}, Post: &ent.Post{ID: id, CreatedAt: tm.UTC()}})
		}
		return out
	}
	days := func(d PicsData) (out []string) {
		for _, g := range d.Days {
			big, sub, note := g.label(context.Background())
			out = append(out, big+"|"+sub+"|"+note+"|"+itoa(len(g.Items)))
		}
		return out
	}
	want := func(name string, d PicsData, want ...string) {
		t.Helper()
		if got := days(d); !slices.Equal(got, want) {
			t.Errorf("%s：\n得到 %q\n应该 %q", name, got, want)
		}
	}
	more := &forum.PicAt{Before: 1}

	want("一天一段，零点按站点时区算", NewPics(forum.PicAt{}, slices.Concat(mk("2020-12-25 00:10", 6), mk("2020-12-24 23:50", 5)), nil, loc),
		"25|2020年12月|星期五|6", "24|2020年12月|星期四|5")
	want("张数少的几天合成一段", NewPics(forum.PicAt{}, slices.Concat(mk("2020-12-25 12:00", 1), mk("2020-12-23 12:00", 2), mk("2020-12-20 12:00", 4), mk("2020-12-19 12:00", 5)), nil, loc),
		"20–25|2020年12月||7", "19|2020年12月|星期六|5")
	want("跨月", NewPics(forum.PicAt{}, slices.Concat(mk("2020-12-03 12:00", 1), mk("2020-10-28 12:00", 1)), nil, loc), "10月–12月|2020年||2")
	want("跨年", NewPics(forum.PicAt{}, slices.Concat(mk("2021-02-03 12:00", 1), mk("2020-11-28 12:00", 1)), nil, loc), "11月–2月|2020–2021||2")
	want("搬来的帖子日期乱的，不倒着分段", NewPics(forum.PicAt{}, slices.Concat(mk("2020-12-20 12:00", 6), mk("2020-12-25 12:00", 6)), nil, loc), "20|2020年12月|星期日|12")

	first := mk("2020-12-25 12:00", 26)
	d := NewPics(forum.PicAt{}, slices.Concat(first, mk("2020-12-24 12:00", 4)), more, loc)
	want("最后一段没凑够，留给下一批", d, "25|2020年12月|星期五|26")
	if d.Next == nil || d.Next.Before != first[25].PostID {
		t.Errorf("下一批从 %+v 开始，应该接着第 %d 层楼", d.Next, first[25].PostID)
	}
	d = NewPics(forum.PicAt{}, slices.Concat(mk("2020-12-25 12:00", 6), mk("2020-12-24 12:00", 4)), nil, loc)
	want("后面没有了就不留", d, "25|2020年12月|星期五|6", "24|2020年12月|星期四|4")
	want("只有一段，没凑够也得给", NewPics(forum.PicAt{}, mk("2020-12-25 12:00", 2), more, loc), "25|2020年12月|星期五|2")

	now := time.Now().In(loc)
	at := func(back int) string { return now.AddDate(0, 0, -back).Format("2006-01-02") + " 00:00" }
	d = NewPics(forum.PicAt{}, slices.Concat(mk(at(0), 5), mk(at(1), 5)), nil, loc)
	ctx := context.Background()
	if _, _, note := d.Days[0].label(ctx); note != i18n.T(ctx, "dm.today") {
		t.Errorf("今天写成了 %q", note)
	}
	if _, _, note := d.Days[1].label(ctx); note != i18n.T(ctx, "dm.yesterday") {
		t.Errorf("昨天写成了 %q", note)
	}
	if d = NewPics(forum.PicAt{Mix: true}, mk("2020-12-25 12:00", 3), nil, loc); len(d.Days) != 1 || !d.Days[0].From.IsZero() {
		t.Errorf("随手翻不分日期：%+v", d.Days)
	}
	en := i18n.WithLang(ctx, i18n.EN)
	if big, sub, note := NewPics(forum.PicAt{}, mk("2020-12-25 12:00", 1), nil, loc).Days[0].label(en); big != "25" || sub != "Dec 2020" || note != "Friday" {
		t.Errorf("英文：%s %s %s", big, sub, note)
	}
}

// 个人星图按月分段：一个月够四张就自己一段，不够的和前一个月合在一起；一批停在一段的末尾，不拆开一层楼。
func TestUserWallParts(t *testing.T) {
	loc := time.FixedZone("东八区", 8*3600)
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, loc)
	ctx := context.Background()
	var all []forum.UserPic
	id := 1000
	add := func(at string, n int) {
		tm, err := time.ParseInLocation("2006-01-02 15:04", at, loc)
		if err != nil {
			t.Fatal(err)
		}
		for range n {
			id--
			all = append(all, forum.UserPic{ID: id, PostID: id, At: tm.UTC()})
		}
	}
	show := func(name string, at WallAt) (UserWall, []string, []forum.UserPic) {
		w, show := NewUserWall("a b", all, at, now)
		var items []forum.PicItem
		for _, p := range show {
			items = append(items, forum.PicItem{Pic: &ent.Pic{ID: p.ID, PostID: p.PostID}, Post: &ent.Post{ID: p.PostID, CreatedAt: p.At}})
		}
		w.Fill(items)
		var out []string
		for _, g := range w.Parts {
			big, year := g.label(ctx)
			out = append(out, big+"|"+year+"|"+itoa(g.N)+"|"+itoa(len(g.Items)))
		}
		return w, out, show
	}
	want := func(name string, got []string, want ...string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s：\n得到 %q\n应该 %q", name, got, want)
		}
	}

	if w, ps := NewUserWall("a", nil, WallAt{}, now); w.Total != 0 || ps != nil || len(newSky(skyWide, w.Months).Stars) != 0 {
		t.Error("一张都没有")
	}
	add("2026-12-01 00:10", 5) // UTC 还是 11 月，按站点时区算
	add("2026-11-30 23:50", 2)
	add("2026-10-03 12:00", 1)
	add("2026-08-03 12:00", 6)
	add("2026-02-03 12:00", 1)
	add("2025-11-03 12:00", 30)
	add("2024-03-03 12:00", 9)
	w, got, _ := show("最新的", WallAt{})
	want("不够的月份合起来，停在一段的末尾", got, "12月|2026|5|5", "8–11月|2026|9|9", "11月–2月|2025–2026|31|16")
	if w.Total != 54 || w.Back || w.sum(ctx) != "54 张，2024年3月至今" {
		t.Errorf("一共 %d 张，回到最新 %v，%s", w.Total, w.Back, w.sum(ctx))
	}

	// 顺着"再看一些"翻完，一张不漏；正看的那层楼删了也接得上
	seen := 0
	at := WallAt{}
	for range 10 {
		w, _, ps := show("翻页", at)
		if seen += len(ps); w.Next == "" {
			break
		}
		u, err := url.Parse(w.Next)
		if err != nil || u.Path != "/u/a b" || u.Query().Get("tab") != "pics" {
			t.Fatalf("下一批的地址 %q", w.Next)
		}
		at = WallAt{After: u.Query().Get("after")}
		if w2, _, _ := show("翻页", at); !w2.Back {
			t.Error("翻下去以后要有回到最新")
		}
	}
	if seen != len(all) {
		t.Errorf("翻完是 %d 张，应该 %d 张", seen, len(all))
	}
	_, _, ps := show("已被删除", WallAt{After: wallMark(all[13])})
	if keep := all; len(ps) == 0 || ps[0].ID != all[14].ID {
		t.Error("应该接着下一张")
	} else {
		all = slices.Delete(slices.Clone(all), 13, 14)
		if _, _, ps := show("已被删除", WallAt{After: wallMark(keep[13])}); ps[0].ID != keep[14].ID {
			t.Error("正看的那层楼删了，接不上了")
		}
		all = keep
	}

	_, got, _ = show("某个月", WallAt{Month: "2026-09"})
	want("从那个月所在的一段看起", got[:1], "8–11月|2026|9|9")
	_, got, _ = show("最早的", WallAt{Month: "2020-01"})
	want("比最早的还早，从最早的一段看起", got, "3月|2024|9|9")
	_, got, _ = show("以后的", WallAt{Month: "2030-01"})
	want("以后的月份从最新的看起", got[:1], "12月|2026|5|5")

	// 一层楼的几张不拆开
	all = nil
	add("2026-12-01 12:00", 29)
	for n := range 3 {
		all = append(all, forum.UserPic{ID: 10 + n, PostID: 5, N: n, At: now.AddDate(0, 0, -40)})
	}
	add("2026-11-01 12:00", 40)
	if _, _, ps := show("一层楼", WallAt{}); ps[len(ps)-1].PostID == 5 && ps[len(ps)-1].N != 2 {
		t.Errorf("把一层楼拆开了：最后一张是第 %d 张", ps[len(ps)-1].N)
	}
}

// 时间线：星星都在图里，从左到右；最新的一颗标出来；月份多得挤不下时挨着的合成一颗，张数不丢；字不出边。
func TestSkyLine(t *testing.T) {
	ctx := context.Background()
	last := 2026*12 + 11
	for _, z := range []skySize{skyWide, skySlim} {
		for name, months := range map[string][]WallMonth{
			"两个月":   {{last, 7}, {last - 1, 1}},
			"都是一张":  {{last, 1}, {last - 3, 1}, {last - 9, 1}},
			"隔了好几年": {{last, 2}, {last - 70, 90}},
			"十年，月月有": func() (ms []WallMonth) {
				for i := range 120 {
					ms = append(ms, WallMonth{last - i, 1 + i*7%23})
				}
				return ms
			}(),
		} {
			c := newSky(z, months)
			sum, got := 0, 0
			for _, m := range months {
				sum += m.N
			}
			for i, s := range c.Stars {
				got += s.N
				if s.X-s.R < 0 || s.X+s.R > z.W || s.Y-s.R < 0 || s.Y > z.Base || s.Hit <= 0 {
					t.Errorf("%s %s：第 %d 颗出去了 %+v", z.Class, name, i, s)
				}
				if i > 0 && s.X-c.Stars[i-1].X < z.Gap-.01 && len(c.Stars) > 12 {
					t.Errorf("%s %s：第 %d 颗挤着了 %.1f", z.Class, name, i, s.X-c.Stars[i-1].X)
				}
				if s.Hot != (i == len(c.Stars)-1) {
					t.Errorf("%s %s：最新的一颗标错了", z.Class, name)
				}
			}
			if got != sum || len(c.Stars) < 2 {
				t.Errorf("%s %s：%d 颗星一共 %d 张，应该 %d 张", z.Class, name, len(c.Stars), got, sum)
			}
			if c.LabelY < 8 || c.LabelY > c.hot().Y {
				t.Errorf("%s %s：字放在 %.1f", z.Class, name, c.LabelY)
			}
			for i, y := range c.Years {
				if y.X+z.Year > z.W+10 || i > 0 && c.Years[i-1].X-y.X < z.Year {
					t.Errorf("%s %s：年份 %d 挤着了 %.1f", z.Class, name, y.Year, y.X)
				}
			}
		}
	}
	if got := (skyStar{From: 2026*12 + 11, To: 2026*12 + 9, N: 12}).tip(ctx); got != "2026年10–12月，12 张" {
		t.Errorf("提示写成了 %q", got)
	}
	en := i18n.WithLang(ctx, i18n.EN)
	if got := monthSpan(en, 2026*12+11, 2026*12+9); got != "Oct–Dec" {
		t.Errorf("英文写成了 %q", got)
	}
}

// 版块太多时收进"更多"，正在看的那个总是放出来。
func TestPicsRow(t *testing.T) {
	d := PicsData{}
	for i := range 20 {
		d.Boards = append(d.Boards, PicBoard{Board: &ent.Board{ID: i + 1}, N: 100 - i})
	}
	if show, more := d.row(); len(show) != picsBoards || len(more) != 20-picsBoards {
		t.Errorf("放出来 %d 个，收起来 %d 个", len(show), len(more))
	}
	d.Board = d.Boards[17].Board
	if show, more := d.row(); len(show) != picsBoards+1 || show[picsBoards].ID != 18 || len(more) != 19-picsBoards {
		t.Errorf("正在看的没放出来：%d %d", len(show), len(more))
	}
	d.Boards = d.Boards[:picsBoards+1]
	if _, more := d.row(); len(more) != 0 {
		t.Error("只多一个不用收")
	}
}

// 左边那一栏窄：带汉字的“5月–2月”和“20–23”一样是五个字，占的地方多得多。
func TestRangeClass(t *testing.T) {
	for in, want := range map[string]string{"9": "", "29": "", "5–9": "span", "20–23": "span", "5月–2月": "long", "11月–12月": "long", "Nov–Dec": "long"} {
		if got := rangeClass(in); got != want {
			t.Errorf("rangeClass(%q) = %q，应该是 %q", in, got, want)
		}
	}
}
