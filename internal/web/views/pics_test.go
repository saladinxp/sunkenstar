package views

import (
	"context"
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
