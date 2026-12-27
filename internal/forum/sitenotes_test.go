package forum_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/sitenote"
	"sunkenstar/internal/ent/sitenoteto"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// 站长发通知：发给谁、几个人、看过几个、收回、连点两下、先发给自己看看。
func TestSiteNotes(t *testing.T) { forEachDB(t, testSiteNotes) }

func testSiteNotes(t *testing.T, s *forum.Service) {
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	db := s.DB()
	boss, vip, mod, old, bad, gone := register(t, s, "boss"), register(t, s, "vip"), register(t, s, "mod"), register(t, s, "old"), register(t, s, "bad"), register(t, s, "gone")
	db.User.UpdateOneID(vip.ID).SetVipUntil(now.Add(time.Hour)).ExecX(ctx)
	db.User.UpdateOneID(old.ID).SetVipUntil(now.Add(-time.Hour)).ExecX(ctx)
	db.User.UpdateOneID(mod.ID).SetModBoards("1").ExecX(ctx)
	db.User.UpdateOneID(bad.ID).SetBanKind(user.BanKindBan).SetBanAt(now).ExecX(ctx)
	must(t, s.DeleteAccount(ctx, gone, "gone", "password123"))
	_, _, err := s.CreateSession(ctx, vip.ID, "ua", "1.1.1.1")
	must(t, err)

	for to, want := range map[string]int{"all": 4, "vip": 1, "mods": 2, "recent": 1} {
		if n := val[int](t)(s.CountNote(ctx, to, "")); n != want {
			t.Errorf("%s：%d 个人，应为 %d", to, n, want)
		}
	}
	if n := val[int](t)(s.CountNote(ctx, "some", "VIP，@mod 没有这人 vip")); n != 2 {
		t.Errorf("指定几个人：%d", n)
	}
	if _, err := s.CountNote(ctx, "x", ""); !errors.Is(err, forum.ErrForbidden) {
		t.Error(err)
	}

	in := forum.SiteNoteInput{Audience: "all", Title: " 周六 放电影 ", Body: "八点开始。\n都来", Link: "/t/12"}
	_, err = s.SendSiteNote(ctx, mod, in, false)
	wantErr(t, err, forum.ErrForbidden)
	for field, x := range map[string]forum.SiteNoteInput{
		"title": {Audience: "all", Title: "  "},
		"body":  {Audience: "all", Title: "x", Body: strings.Repeat("长", 201)},
		"names": {Audience: "some", Title: "x"},
	} {
		_, err := s.SendSiteNote(ctx, boss, x, false)
		var fe forum.FormError
		if !errors.As(err, &fe) || fe[field] == "" || len(fe) != 1 {
			t.Errorf("%s：%v", field, err)
		}
	}
	for link, ok := range map[string]bool{"//evil.example": false, "javascript:alert(1)": false, "/a b": false, `/\evil.example`: false, "https://u@evil.example/": false, "https://": false, "t/12": false, "https://example.com/a?b=1#c": true, "/t/12#f3": true} {
		_, err := s.SendSiteNote(ctx, boss, forum.SiteNoteInput{Audience: "mods", Title: "链接" + link, Link: link}, true)
		if (err == nil) != ok {
			t.Errorf("链接 %q：%v", link, err)
		}
	}
	if more, err := s.DeliverSiteNotes(ctx, 0); more || err != nil {
		t.Fatal(more, err)
	}
	if n := val[int](t)(s.UnreadSiteNotes(ctx, boss.ID)); n != 2 { // 先发给自己看看的
		t.Errorf("发给自己的 %d 条", n)
	}
	if ns, _, err := s.SiteNotes(ctx, 1); err != nil || len(ns) != 0 {
		t.Errorf("先发给自己看看的不列出来：%v %v", ns, err)
	}
	must(t, s.MarkSiteNotesRead(ctx, boss.ID))

	n1, err := s.SendSiteNote(ctx, boss, in, false)
	must(t, err)
	n2, err := s.SendSiteNote(ctx, boss, in, false)
	must(t, err)
	if n1.ID != n2.ID || n1.Title != "周六 放电影" || n1.Body != "八点开始。 都来" {
		t.Errorf("连点两下只发一次：%+v %+v", n1, n2)
	}
	if more, err := s.DeliverSiteNotes(ctx, 1); more || err != nil {
		t.Fatal(more, err)
	}
	for _, u := range []*ent.User{boss, vip, mod, old} {
		if n := val[int](t)(s.UnreadSiteNotes(ctx, u.ID)); n != 1 {
			t.Errorf("%s 的铃铛 %d", u.Username, n)
		}
	}
	if n := val[int](t)(s.UnreadSiteNotes(ctx, bad.ID)); n != 0 {
		t.Errorf("封禁的人不发：%d", n)
	}
	must(t, s.MarkSiteNotesRead(ctx, vip.ID))
	must(t, s.MarkSiteNotesRead(ctx, vip.ID))
	if x := db.SiteNote.GetX(ctx, n1.ID); x.Total != 4 || x.Seen != 1 || x.DoneAt == nil {
		t.Errorf("%+v", x)
	}
	if st := val[forum.NoteStats](t)(s.NoteStats(ctx)); st != (forum.NoteStats{Notes: 1, Total: 4, Seen: 1}) {
		t.Errorf("%+v", st)
	}

	// 收回：没看的没了，看过的还在
	if n := val[int](t)(s.RecallSiteNote(ctx, boss, n1.ID)); n != 3 {
		t.Errorf("收回了 %d 份", n)
	}
	_, err = s.RecallSiteNote(ctx, boss, n1.ID)
	wantErr(t, err, forum.ErrNotFound)
	if n := val[int](t)(s.UnreadSiteNotes(ctx, mod.ID)); n != 0 {
		t.Errorf("收回以后还亮着 %d", n)
	}
	if ns := val[[]*ent.SiteNoteTo](t)(s.SeenSiteNotes(ctx, vip.ID, 1, nil, false)); len(ns) != 1 {
		t.Errorf("看过的还在：%v", ns)
	}
	var acts []string
	for _, l := range db.ModLog.Query().Where(modlog.ActionIn(modlog.ActionNoticeSend, modlog.ActionNoticeRecall)).Order(ent.Asc(modlog.FieldID)).AllX(ctx) {
		acts = append(acts, string(l.Action)+":"+l.Subject+":"+l.Detail)
	}
	if !slices.Equal(acts, []string{"notice_send:周六 放电影:all", "notice_recall:周六 放电影:"}) {
		t.Errorf("日志 %q", acts)
	}

	// 指定几个人，改过名的认老名字
	_, err = s.AdminRename(ctx, boss, mod.ID, "版主甲")
	must(t, err)
	must(t, s.MarkSiteNotesRead(ctx, mod.ID))
	n3, err := s.SendSiteNote(ctx, boss, forum.SiteNoteInput{Audience: "some", Names: "mod、版主甲 old", Title: "找你"}, false)
	must(t, err)
	_, err = s.DeliverSiteNotes(ctx, 0)
	must(t, err)
	if x := db.SiteNote.GetX(ctx, n3.ID); x.Total != 2 || x.Names != "版主甲\nold" {
		t.Errorf("%+v", x)
	}
	_, err = s.SendSiteNote(ctx, boss, forum.SiteNoteInput{Audience: "some", Names: "old 没有这人", Title: "x"}, false)
	var fe forum.FormError
	if !errors.As(err, &fe) || !strings.Contains(fe["names"], "没有这人") {
		t.Errorf("找不到的人：%v", err)
	}

	// 放久了清掉，"发过的"和数字留着
	now = now.Add(forum.NotificationKeep + time.Hour)
	if n := val[int](t)(s.CleanupSiteNotes(ctx)); n == 0 || db.SiteNoteTo.Query().CountX(ctx) != 0 {
		t.Errorf("清掉 %d 份", n)
	}
	if n := db.SiteNote.Query().CountX(ctx); n != 2 {
		t.Errorf("留着 %d 条", n)
	}
}

// 人多时一批一批地发，发到一半停下也能接着发，不会发重；发到一半收回，剩下的不发了。
func TestSiteNotesMany(t *testing.T) { forEachDB(t, testSiteNotesMany) }

func testSiteNotesMany(t *testing.T, s *forum.Service) {
	ctx := context.Background()
	db := s.DB()
	boss := register(t, s, "boss")
	for i := range 3 {
		bulk := make([]*ent.UserCreate, 500)
		for j := range bulk {
			name := fmt.Sprintf("u%d", i*500+j)
			bulk[j] = db.User.Create().SetUsername(name).SetUsernameKey(name).SetEmail(name + "@example.com").SetPasswordHash("x")
		}
		must(t, db.User.CreateBulk(bulk...).Exec(ctx))
	}
	n, err := s.SendSiteNote(ctx, boss, forum.SiteNoteInput{Audience: "all", Title: "一千五百零一个人"}, false)
	must(t, err)
	if more, err := s.DeliverSiteNotes(ctx, 2); !more || err != nil {
		t.Fatal(more, err)
	}
	if x := db.SiteNote.GetX(ctx, n.ID); x.Total != 1000 || x.DoneAt != nil {
		t.Errorf("发到一半：%+v", x)
	}
	done := make(chan error, 2)
	for range 2 { // 后台的和每分钟的正好碰上
		go func() { _, err := s.DeliverSiteNotes(ctx, 0); done <- err }()
	}
	must(t, <-done)
	must(t, <-done)
	if x := db.SiteNote.GetX(ctx, n.ID); x.Total != 1501 || x.DoneAt == nil || db.SiteNoteTo.Query().Where(sitenoteto.NoteID(n.ID)).CountX(ctx) != 1501 {
		t.Errorf("发完：%+v", x)
	}
	must(t, s.MarkSiteNotesRead(ctx, boss.ID))
	if n := val[int](t)(s.RecallSiteNote(ctx, boss, n.ID)); n != 1500 {
		t.Errorf("收回 %d", n)
	}

	n, err = s.SendSiteNote(ctx, boss, forum.SiteNoteInput{Audience: "all", Title: "发错了"}, false)
	must(t, err)
	_, err = s.DeliverSiteNotes(ctx, 1)
	must(t, err)
	if n := val[int](t)(s.RecallSiteNote(ctx, boss, n.ID)); n != 500 {
		t.Errorf("收回 %d", n)
	}
	if more, err := s.DeliverSiteNotes(ctx, 0); more || err != nil || db.SiteNoteTo.Query().Where(sitenoteto.HasNoteWith(sitenote.Title("发错了"))).CountX(ctx) != 0 {
		t.Errorf("收回以后不该接着发：%v %v", more, err)
	}
}
