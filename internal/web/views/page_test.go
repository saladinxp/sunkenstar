package views

import (
	"context"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/i18n"
)

func TestFmtNum(t *testing.T) {
	for _, c := range []struct {
		n          int
		zh, tw, en string
	}{
		{999, "999", "999", "999"},
		{1200, "1200", "1200", "1.2k"},
		{10000, "1万", "1萬", "10k"},
		{12600, "1.3万", "1.3萬", "12.6k"},
	} {
		for lang, want := range map[string]string{i18n.ZH: c.zh, i18n.TW: c.tw, i18n.EN: c.en} {
			if got := fmtNum(i18n.WithLang(context.Background(), lang), c.n); got != want {
				t.Errorf("%s 的 %d：%q，应为 %q", lang, c.n, got, want)
			}
		}
	}
}

func TestBrandSplit(t *testing.T) {
	for _, c := range []struct{ in, head, tail string }{
		{"SunkenStar", "Sunken", "Star"},
		{"沉星", "沉", "星"},
		{"Sunken Star", "Sunken", " Star"},
		{"nova", "no", "va"},
		{"A", "", "A"},
	} {
		if h, tl := brandSplit(c.in); h != c.head || tl != c.tail {
			t.Errorf("brandSplit(%q) = %q, %q，应为 %q, %q", c.in, h, tl, c.head, c.tail)
		}
	}
}

func TestMeterClass(t *testing.T) {
	for _, c := range []struct {
		n, full int
		want    string
	}{
		{0, 10, "meter lv-0"}, {1, 10, "meter lv-1"}, {10, 10, "meter lv-10"}, {12, 10, "meter lv-10"}, {3, 0, "meter lv-0"},
	} {
		if got := meterClass(c.n, c.full); got != c.want {
			t.Errorf("meterClass(%d, %d) = %q，应为 %q", c.n, c.full, got, c.want)
		}
	}
}

func TestDepthLevel(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		ago  time.Duration
		want int
	}{
		{0, 0}, {2 * time.Hour, 0}, {5 * time.Hour, 1}, {47 * time.Hour, 2}, {10 * 24 * time.Hour, 3}, {40 * 24 * time.Hour, 4},
	} {
		th := &ent.Thread{LastPostAt: now.Add(-c.ago)}
		if got := depthLevel(th, now); got != c.want {
			t.Errorf("%v 没人回，深度 %d，应为 %d", c.ago, got, c.want)
		}
	}
	// 没有最后回复时间时按发帖时间算。
	if got := depthLevel(&ent.Thread{CreatedAt: now.Add(-40 * 24 * time.Hour)}, now); got != 4 {
		t.Errorf("没有最后回复时间时应按发帖时间算，深度 %d，应为 4", got)
	}
}

func TestRulerStep(t *testing.T) {
	for _, c := range []struct{ floor, last, want int }{
		{1, 1, 0}, {1, 46, 0}, {46, 46, 20}, {31, 46, 13}, {24, 46, 10}, {2, 3, 10}, {50, 46, 20},
	} {
		if got := rulerStep(c.floor, c.last); got != c.want {
			t.Errorf("rulerStep(%d, %d) = %d，应为 %d", c.floor, c.last, got, c.want)
		}
	}
}

func TestSunkDays(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		ago  time.Duration
		want int
	}{
		{time.Hour, 0}, {30*24*time.Hour - time.Minute, 29}, {42 * 24 * time.Hour, 42},
	} {
		if got := sunkDays(&ent.Thread{LastPostAt: now.Add(-c.ago)}, now); got != c.want {
			t.Errorf("%v 没人回，算出 %d 天，应为 %d", c.ago, got, c.want)
		}
	}
}
