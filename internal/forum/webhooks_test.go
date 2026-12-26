package forum_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

func TestWebhooks(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, cat := register(t, s, "站长"), register(t, s, "阿猫")
		in := forum.Webhook{Name: "  版主   群 ", URL: " https://example.com/hook ", Events: []string{forum.HookReport, "没有这件事", forum.HookThread}, Secret: "自己填的不算"}

		if _, err := s.SaveWebhook(ctx, cat, in); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("普通人不能加：%v", err)
		}
		a, err := s.SaveWebhook(ctx, admin, in)
		if err != nil {
			t.Fatal(err)
		}
		if a.Name != "版主 群" || a.URL != "https://example.com/hook" || !slices.Equal(a.Events, []string{forum.HookThread, forum.HookReport}) || len(a.Secret) != 48 || a.ID == "" {
			t.Fatalf("加出来的：%+v", a)
		}
		if !a.Wants(forum.HookReport) || a.Wants(forum.HookPost) {
			t.Error("要哪些通知不对")
		}
		for _, bad := range []struct {
			in         forum.Webhook
			field, key string
		}{
			{forum.Webhook{Name: " ", URL: in.URL, Events: in.Events}, "name", i18n.With("err.hook_name", "30")},
			{forum.Webhook{Name: strings.Repeat("长", 31), URL: in.URL, Events: in.Events}, "name", i18n.With("err.hook_name", "30")},
			{forum.Webhook{Name: "一", URL: "http://example.com/", Events: in.Events}, "url", "err.hook_url"},
			{forum.Webhook{Name: "一", URL: in.URL, Events: []string{"x"}}, "events", "err.hook_events"},
		} {
			_, err := s.SaveWebhook(ctx, admin, bad.in)
			formErr(t, err, bad.field, bad.key)
		}

		// 改的时候密钥不变，停用了就不要通知了。
		b, err := s.SaveWebhook(ctx, admin, forum.Webhook{ID: a.ID, Name: "新名字", URL: "https://example.com/2", Events: []string{forum.HookPost}, Off: true})
		if err != nil || b.Secret != a.Secret || b.Wants(forum.HookPost) {
			t.Fatalf("改了以后：%+v %v", b, err)
		}
		if _, err := s.SaveWebhook(ctx, admin, forum.Webhook{ID: "没有", Name: "x", URL: in.URL, Events: in.Events}); !errors.Is(err, forum.ErrNotFound) {
			t.Errorf("改没有的：%v", err)
		}
		for i := 1; i < forum.MaxWebhooks; i++ {
			if _, err := s.SaveWebhook(ctx, admin, forum.Webhook{Name: fmt.Sprint(i), URL: in.URL, Events: in.Events}); err != nil {
				t.Fatal(err)
			}
		}
		_, err = s.SaveWebhook(ctx, admin, in)
		formErr(t, err, "name", i18n.With("err.hook_many", "10"))

		if err := s.DeleteWebhook(ctx, cat, a.ID); !errors.Is(err, forum.ErrForbidden) {
			t.Errorf("普通人不能删：%v", err)
		}
		if err := s.DeleteWebhook(ctx, admin, a.ID); err != nil {
			t.Fatal(err)
		}
		if err := s.DeleteWebhook(ctx, admin, a.ID); !errors.Is(err, forum.ErrNotFound) {
			t.Errorf("删两次：%v", err)
		}
		ws, err := s.Webhooks(ctx)
		if err != nil || len(ws) != forum.MaxWebhooks-1 {
			t.Fatalf("剩下 %d 个 %v", len(ws), err)
		}
	})
}

// 发新主题、注册、举报、压下来等审核时都有事件，事务没成的没有。
func TestWebhookEvents(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		var got []forum.Event
		s.Events = func(e forum.Event) {
			switch e.Kind {
			case forum.EventThread, forum.EventUser, forum.EventReport, forum.EventHeld:
				got = append(got, e)
			}
		}
		take := func(what string, want ...forum.EventKind) []forum.Event {
			t.Helper()
			es := got
			got = nil
			ks := make([]forum.EventKind, len(es))
			for i, e := range es {
				ks[i] = e.Kind
			}
			if !slices.Equal(ks, want) {
				t.Fatalf("%s：事件 %v，应为 %v", what, ks, want)
			}
			return es
		}
		admin, b := setup(t, s) // 先注册的 tester 是管理员
		cat := register(t, s, "阿猫")
		if es := take("注册两个人", forum.EventUser, forum.EventUser); es[1].Users[0] != cat.ID {
			t.Errorf("注册的是谁：%+v", es)
		}
		if _, err := s.Register(ctx, "阿猫", "other@example.com", "password-1", ""); err == nil {
			t.Fatal("名字用过了")
		}
		take("没注册成")

		if _, err := s.SetWordRules(ctx, admin, forum.WordRules{Flag: []string{"可疑词"}}); err != nil {
			t.Fatal(err)
		}
		th, err := s.CreateThread(ctx, cat, b.ID, "平常的", "正文")
		if err != nil {
			t.Fatal(err)
		}
		if es := take("发主题", forum.EventThread); es[0].ThreadID != th.ID || es[0].ActorID != cat.ID {
			t.Errorf("新主题：%+v", es)
		}
		if _, err := s.CreateThread(ctx, cat, b.ID, "带词", "这里有可疑词"); err != nil {
			t.Fatal(err)
		}
		es := take("命中标记的词", forum.EventThread, forum.EventReport)
		if r, err := s.DB().Report.Get(ctx, es[1].ID); err != nil || r.Reason != report.ReasonWords {
			t.Errorf("自动举报：%+v %v", r, err)
		}

		op, err := s.PostAt(ctx, th.ID, 1)
		if err != nil {
			t.Fatal(err)
		}
		r, err := s.Report(ctx, admin, op.ID, report.ReasonSpam, "像广告")
		if err != nil {
			t.Fatal(err)
		}
		if es := take("举报", forum.EventReport); es[0].ID != r.ID {
			t.Errorf("举报：%+v", es)
		}
		if _, err := s.Report(ctx, admin, op.ID, report.ReasonSpam, "再来一次"); err != nil {
			t.Fatal(err)
		}
		take("同一个人又举报一次不算新的")

		if _, err := s.SetReviewSettings(ctx, admin, forum.ReviewSettings{Mode: forum.ReviewAll}); err != nil {
			t.Fatal(err)
		}
		_, err = s.CreateThread(ctx, cat, b.ID, "先审", "正文")
		var held *forum.HeldError
		if !errors.As(err, &held) {
			t.Fatalf("应该压下来：%v", err)
		}
		if es := take("压下来", forum.EventHeld); es[0].ID != held.Item.ID {
			t.Errorf("待审核：%+v", es)
		}
		if _, err := s.Approve(ctx, admin, held.Item.ID); err != nil {
			t.Fatal(err)
		}
		take("通过以后才算新主题", forum.EventThread)
	})
}

// 只给 Webhook 用的事：没做成的、撤回的不说。
func TestWebhookTells(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		cat := register(t, s, "阿猫")
		th, err := s.CreateThreadIn(ctx, cat, forum.ThreadInput{BoardID: b.ID, Title: "求助", Body: "怎么办", Help: &forum.HelpInput{}})
		if err != nil {
			t.Fatal(err)
		}
		p, err := s.Reply(ctx, admin, th.ID, "这么办", 0)
		if err != nil {
			t.Fatal(err)
		}
		var got []forum.Event
		s.Events = func(e forum.Event) {
			if e.Kind == forum.EventHook {
				got = append(got, e)
			}
		}
		take := func(what string, want ...string) []forum.Event {
			t.Helper()
			es := got
			got = nil
			ns := make([]string, len(es))
			for i, e := range es {
				ns[i] = e.Name
			}
			if !slices.Equal(ns, want) {
				t.Fatalf("%s：%v，应为 %v", what, ns, want)
			}
			return es
		}
		if _, err := s.Tip(ctx, cat, p.ID, 100000); err == nil {
			t.Fatal("没有这么多星砂")
		}
		take("没打赏成")
		if _, _, err := s.AcceptAnswer(ctx, cat, p.ID); err != nil {
			t.Fatal(err)
		}
		if e := take("采纳", forum.HookAccept)[0]; e.Floor != 2 || e.ActorID != cat.ID {
			t.Errorf("采纳：%+v", e)
		}
		if _, err := s.DB().User.UpdateOneID(cat.ID).SetExp(forum.LevelMin(2) - 1).Save(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Checkin(ctx, cat); err != nil {
			t.Fatal(err)
		}
		if es := take("签到升级", forum.HookCheckin, forum.HookLevel); es[0].N != 1 || es[1].N != 2 || es[1].Users[0] != cat.ID {
			t.Errorf("签到升级：%+v", es)
		}
		if _, err := s.Checkin(ctx, cat); err == nil {
			t.Fatal("今天签过了")
		}
		take("没签成")
		if _, err := s.EditPost(ctx, cat, first(t, s, th.ID), "求助", "怎么办"); err != nil {
			t.Fatal(err)
		}
		take("没改动")
	})
}

// 楼中楼发了、删了各说一次：压下来的等通过了才说，处罚时一起清掉的也说，跟着楼层没了的不重复说。
func TestCommentTells(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		cat := register(t, s, "阿猫")
		th, err := s.CreateThread(ctx, admin, b.ID, "标题", "正文")
		if err != nil {
			t.Fatal(err)
		}
		op := first(t, s, th.ID)
		p, err := s.Reply(ctx, admin, th.ID, "二楼", 0)
		if err != nil {
			t.Fatal(err)
		}
		var got []forum.Event
		s.Events = func(e forum.Event) {
			if e.Kind == forum.EventHook && (e.Name == forum.HookComment || e.Name == forum.HookUncomment) {
				got = append(got, e)
			}
		}
		take := func(what, name string, floors ...int) []forum.Event {
			t.Helper()
			es := got
			got = nil
			at := make([]int, len(es))
			for i, e := range es {
				if at[i] = e.Floor; e.Name != name || e.ThreadID != th.ID || e.ID == 0 {
					t.Errorf("%s：%+v", what, e)
				}
			}
			if !slices.Equal(at, floors) {
				t.Fatalf("%s：说了 %v 楼，应为 %v", what, at, floors)
			}
			return es
		}
		add := func(u *ent.User, postID int, body string) *ent.Comment {
			t.Helper()
			c, err := s.AddComment(ctx, u, postID, body, 0)
			if err != nil {
				t.Fatal(err)
			}
			return c
		}
		c := add(cat, p.ID, "第一条")
		if e := take("发了", forum.HookComment, 2)[0]; e.ID != c.ID || e.ActorID != cat.ID {
			t.Errorf("发了：%+v", e)
		}
		if _, err := s.AddComment(ctx, cat, p.ID, "  ", 0); err == nil {
			t.Fatal("空的")
		}
		take("没发成", "")
		if _, err := s.DeleteComment(ctx, cat, c.ID); err != nil {
			t.Fatal(err)
		}
		if e := take("自己删的", forum.HookUncomment, 2)[0]; e.ID != c.ID {
			t.Errorf("自己删的：%+v", e)
		}
		if _, err := s.DeleteComment(ctx, cat, c.ID); !errors.Is(err, forum.ErrNotFound) {
			t.Fatal(err)
		}
		take("删第二遍", "")

		if _, err := s.SetReviewSettings(ctx, admin, forum.ReviewSettings{Mode: forum.ReviewAll}); err != nil {
			t.Fatal(err)
		}
		_, err = s.AddComment(ctx, cat, op, "先审", 0)
		var held *forum.HeldError
		if !errors.As(err, &held) {
			t.Fatalf("应该压下来：%v", err)
		}
		take("压下来的", "")
		if _, err := s.Approve(ctx, admin, held.Item.ID); err != nil {
			t.Fatal(err)
		}
		take("通过了", forum.HookComment, 1)
		if _, err := s.SetReviewSettings(ctx, admin, forum.ReviewSettings{Mode: forum.ReviewOff}); err != nil {
			t.Fatal(err)
		}

		add(cat, p.ID, "跟着二楼一起没")
		add(cat, op, "会被清掉")
		take("又发两条", forum.HookComment, 2, 1)
		if _, _, err := s.DeletePost(ctx, admin, p.ID, ""); err != nil {
			t.Fatal(err)
		}
		take("删二楼", "")
		if _, n, err := s.Restrict(ctx, admin, cat.ID, forum.RestrictInput{Kind: user.BanKindMute, Duration: "1d", Purge: true}); err != nil || n != 3 {
			t.Fatal(n, err)
		}
		take("禁言时清掉", forum.HookUncomment, 1, 1)
	})
}

// 程序没收到回应会再发一遍：点上两次还是点着，取消两次还是没点，Webhook 也只说一次。
func TestSetReaction(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		cat := register(t, s, "阿猫")
		th, err := s.CreateThread(ctx, admin, b.ID, "标题", "正文")
		if err != nil {
			t.Fatal(err)
		}
		op := first(t, s, th.ID)
		told := 0
		s.Events = func(e forum.Event) {
			if e.Kind == forum.EventHook && e.Name == forum.HookReact {
				told++
			}
		}
		for i, c := range []struct {
			on          bool
			count, told int
		}{{false, 0, 0}, {true, 1, 1}, {true, 1, 1}, {false, 0, 1}, {false, 0, 1}, {true, 1, 2}} {
			if _, err := s.SetReaction(ctx, cat, op, "🍉", c.on); err != nil {
				t.Fatal(i, err)
			}
			rx, err := s.ReactionSummary(ctx, []int{op}, cat.ID)
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			if len(rx[op]) > 0 {
				if n = rx[op][0].Count; !rx[op][0].Mine {
					t.Errorf("第 %d 步：应该是自己点的", i)
				}
			}
			if all := s.DB().Thread.GetX(ctx, th.ID).ReactionCount; n != c.count || all != c.count || told != c.told {
				t.Errorf("第 %d 步：%d 个，主题上记的 %d 个，说了 %d 次，应为 %+v", i, n, all, told, c)
			}
		}
		if _, err := s.SetReaction(ctx, cat, op, "🦄", true); err == nil {
			t.Error("没有这个表情")
		}
		if _, err := s.SetReaction(ctx, cat, 99999, "🍉", true); !errors.Is(err, forum.ErrNotFound) {
			t.Error(err)
		}
	})
}

func first(t *testing.T, s *forum.Service, threadID int) int {
	t.Helper()
	p, err := s.PostAt(context.Background(), threadID, 1)
	if err != nil {
		t.Fatal(err)
	}
	return p.ID
}
