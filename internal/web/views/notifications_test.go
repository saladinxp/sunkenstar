package views

import (
	"context"
	"testing"
	"time"

	"sunkenstar/internal/ent"
)

// 通知页按站点时区分天，顺序不变。
func TestNotifDays(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	at := func(s string) *ent.Notification {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return &ent.Notification{CreatedAt: v}
	}
	// 前两条在 UTC 是两天，在站点时区是同一天；后两条反过来。
	d := NotificationsData{Loc: loc, Items: []*ent.Notification{
		at("2020-05-03T02:00:00Z"), at("2020-05-02T17:00:00Z"), at("2020-05-02T15:00:00Z"), at("2020-04-01T00:00:00Z"),
	}}
	days := d.days(context.Background())
	if len(days) != 3 || len(days[0].Items) != 2 || len(days[1].Items) != 1 || len(days[2].Items) != 1 {
		t.Fatalf("分成了 %+v", days)
	}
	if days[0].Items[1].n != d.Items[1] || days[0].Label == days[1].Label || days[1].Label == days[2].Label {
		t.Fatalf("顺序或日子不对：%+v", days)
	}
	if got := (NotificationsData{}).days(context.Background()); len(got) != 0 {
		t.Fatalf("没有通知时不该有日子：%+v", got)
	}
}
