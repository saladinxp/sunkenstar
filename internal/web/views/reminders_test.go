package views

import (
	"strings"
	"testing"
	"time"
)

// 现成的几个时间：不重样、都在以后、从早到晚排；半夜的"早上"是睡醒以后，月底过一个月不会跳到下下个月。
func TestRemindPicks(t *testing.T) {
	for in, want := range map[string]string{
		"2026-12-25 10:20": "soon 12-25 13:20|tonight 12-25 20:00|tomorrow 12-26 09:00|monday 12-28 09:00|month 01-25 09:00", // 星期五
		"2026-12-21 18:30": "soon 12-21 21:30|tomorrow 12-22 09:00|weekend 12-26 09:00|monday 12-28 09:00|month 01-21 09:00", // 星期一晚上
		"2026-12-27 16:59": "soon 12-27 19:59|tomorrow 12-28 09:00|month 01-27 09:00",                                        // 星期天
		"2026-12-26 01:10": "soon 12-26 04:10|morning 12-26 09:00|tonight 12-26 20:00|tomorrow 12-27 09:00|monday 12-28 09:00|month 01-26 09:00",
		"2027-01-31 12:00": "soon 01-31 15:00|tonight 01-31 20:00|tomorrow 02-01 09:00|month 02-28 09:00", // 星期天，月底
		"2026-12-31 23:59": "soon 01-01 02:59|tomorrow 01-01 09:00|weekend 01-02 09:00|monday 01-04 09:00|month 01-31 09:00",
	} {
		now, err := time.ParseInLocation("2006-01-02 15:04", in, time.FixedZone("", 8*3600))
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, p := range (SavedMark{Now: now}).picks() {
			out = append(out, strings.TrimPrefix(p.Key, "remind.")+" "+p.At.Format("01-02 15:04"))
		}
		if got := strings.Join(out, "|"); got != want {
			t.Errorf("%s（%s）\n得到 %s\n应为 %s", in, now.Weekday(), got, want)
		}
	}
}
