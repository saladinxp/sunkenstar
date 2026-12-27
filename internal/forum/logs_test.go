package forum_test

import (
	"context"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// 管理日志：分类、谁做的、多久以内、搜，往前翻；后台设置只给管理员看。
func TestFindLogs(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		now := time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }
		boss, mod, dog := register(t, s, "boss"), register(t, s, "mod"), register(t, s, "Dog")
		_, err := s.SetRole(ctx, boss, mod.ID, user.RoleModerator)
		must(t, err)
		mod, err = s.DB().User.Get(ctx, mod.ID)
		must(t, err)
		b, err := s.CreateBoardIn(forum.By(ctx, boss), forum.BoardInput{Slug: "sea", Name: "海边", Color: "blue"})
		must(t, err)
		th, err := s.CreateThread(ctx, dog, b.ID, "周末去哪吃", "随便")
		must(t, err)
		_, err = s.SetPinned(ctx, mod, th.ID, true)
		must(t, err)
		now = now.Add(48 * time.Hour)
		must(t, s.SetMailNotes(ctx, boss, true, 50))
		must(t, s.LogSetting(ctx, boss, "apps", forum.SetChange{Kind: forum.SetDid, Key: "apps.add", New: "小工具"}))
		must(t, s.LogSetting(ctx, boss, "apps")) // 没有改动就不记

		all := forum.LogFilter{Kind: forum.LogAll, Settings: true}
		find := func(f forum.LogFilter, limit int) ([]*ent.ModLog, bool) {
			t.Helper()
			l, more, err := s.FindLogs(ctx, f, limit)
			must(t, err)
			return l, more
		}
		acts := func(f forum.LogFilter) (out []modlog.Action) {
			t.Helper()
			l, _ := find(f, 50)
			for _, x := range l {
				out = append(out, x.Action)
			}
			return out
		}
		same := func(what string, got []modlog.Action, want ...modlog.Action) {
			t.Helper()
			if len(got) != len(want) {
				t.Fatalf("%s：%v，应该是 %v", what, got, want)
			}
			for i := range got {
				if got[i] != want[i] {
					t.Fatalf("%s：%v，应该是 %v", what, got, want)
				}
			}
		}
		set, pin, add, role := modlog.ActionSetting, modlog.ActionThreadPin, modlog.ActionBoardAdd, modlog.ActionUserRole
		same("全部", acts(all), set, set, pin, add, role)
		same("版主看", acts(forum.LogFilter{Kind: forum.LogAll}), pin, add, role)
		same("版主硬要看设置", acts(forum.LogFilter{Kind: forum.LogSetting}))
		for kind, want := range map[string]modlog.Action{forum.LogUser: role, forum.LogPost: pin, forum.LogBoard: add} {
			f := all
			f.Kind = kind
			same(kind, acts(f), want)
		}
		f := all
		f.By = mod.ID
		same("谁做的", acts(f), pin)
		f = all
		f.Since = s.Now().Add(-time.Hour)
		same("多久以内", acts(f), set, set)
		for q, want := range map[string][]modlog.Action{"去哪": {pin}, "MOD": {role}, "小工具": {set}, "没有的": nil, "100%": nil} {
			f := all
			f.Query = q
			same("搜 "+q, acts(f), want...)
		}
		f = all
		f.Query, f.Pages = "随便什么", []string{"mail"}
		same("页名对上了", acts(f), set)
		f.Pages, f.Actions = nil, []string{"thread_pin"}
		same("操作名对上了", acts(f), pin)
		f.Actions, f.Codes = nil, []string{"apps.add"}
		same("设置名对上了", acts(f), set)
		f.Settings = false
		same("版主搜设置名", acts(f))

		l, more := find(all, 2)
		if len(l) != 2 || !more {
			t.Fatalf("头一页：%d 条，%v", len(l), more)
		}
		f = all
		f.Before = l[1].ID
		same("往前翻", acts(f), pin, add, role)

		n, err := s.CountLogs(ctx, all)
		must(t, err)
		if n[forum.LogAll] != 5 || n[forum.LogSetting] != 2 || n[forum.LogUser] != 1 || n[forum.LogPost] != 1 || n[forum.LogBoard] != 1 {
			t.Errorf("各类几条：%v", n)
		}
		if n, err := s.CountLogsIn(ctx, all, s.Now().Add(-time.Hour), s.Now().Add(time.Hour)); err != nil || n != 2 {
			t.Errorf("这一小时 %d 条 %v", n, err)
		}
		who := func(settings bool) string {
			us, err := s.LogActors(ctx, settings)
			must(t, err)
			out := ""
			for _, u := range us {
				out += u.Username + " "
			}
			return out
		}
		if got := who(true); got != "boss mod " {
			t.Errorf("做过操作的人：%q", got)
		}

		// 改版块记下改了哪几项，没改就不记；没说是谁改的也不记
		in := forum.BoardInput{Name: "海边", Color: "gold", Description: "看海"}
		_, err = s.UpdateBoard(forum.By(ctx, boss), b.ID, in)
		must(t, err)
		_, err = s.UpdateBoard(forum.By(ctx, boss), b.ID, in)
		must(t, err)
		in.Name = "海里"
		_, err = s.UpdateBoard(ctx, b.ID, in)
		must(t, err)
		f = all
		f.Kind = forum.LogBoard
		l, _ = find(f, 10)
		if len(l) != 2 || l[0].Action != modlog.ActionBoardEdit || l[0].Subject != "海边" {
			t.Fatalf("改版块：%+v", l)
		}
		ch := forum.LogChanges(l[0])
		if len(ch) != 2 || ch[0] != (forum.SetChange{Key: "board.description", New: "看海"}) ||
			ch[1] != (forum.SetChange{Key: "board.color", Kind: forum.SetWord, Old: "admin.color.blue", New: "admin.color.gold"}) {
			t.Errorf("改了哪几项：%+v", ch)
		}
	})
}

// 存设置和记日志是一起的：存不进去就不记，不是管理员的不让存。
func TestSettingLogged(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		boss, dog := register(t, s, "boss"), register(t, s, "dog")
		_, err := s.SetWordRules(ctx, dog, forum.WordRules{Block: []string{"广告"}})
		if err == nil {
			t.Fatal("不是管理员也能改敏感词")
		}
		_, err = s.SetWordRules(ctx, boss, forum.WordRules{Block: []string{"广告", "代开"}})
		must(t, err)
		_, err = s.SetWordRules(ctx, boss, forum.WordRules{Block: []string{"广告", "代开"}})
		must(t, err)
		l, _, err := s.ModLogs(ctx, 1, 10)
		must(t, err)
		if len(l) != 1 || l[0].Action != modlog.ActionSetting || l[0].Subject != "words" || l[0].ActorID != boss.ID {
			t.Fatalf("日志：%+v", l)
		}
		ch := forum.LogChanges(l[0])
		if len(ch) != 1 || ch[0] != (forum.SetChange{Key: "words.block", Kind: forum.SetList, New: "代开\n广告"}) && ch[0] != (forum.SetChange{Key: "words.block", Kind: forum.SetList, New: "广告\n代开"}) {
			t.Errorf("改动：%+v", ch)
		}
	})
}
