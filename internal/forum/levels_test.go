package forum_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/explog"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

func TestLevelOf(t *testing.T) {
	cases := []struct{ exp, n, need int }{
		{-5, 1, 20}, {0, 1, 20}, {19, 1, 1}, {20, 2, 40}, {59, 2, 1}, {60, 3, 90},
		{799, 6, 1}, {800, 7, 400}, {4999, 11, 1}, {5000, 12, 2000}, {6999, 12, 1}, {7000, 13, 2500},
		{49999, 19, 1}, {50000, 20, 0}, {99999, 20, 0},
	}
	for _, c := range cases {
		l := forum.LevelOf(c.exp)
		if l.N != c.n || l.Need() != c.need {
			t.Errorf("LevelOf(%d) = Lv%d 还差 %d，应该是 Lv%d 还差 %d", c.exp, l.N, l.Need(), c.n, c.need)
		}
	}
	if l := forum.LevelOf(30); l.Gained() != 10 || l.Span() != 40 || l.Tier() != 1 {
		t.Fatalf("Lv2 的进度：%d/%d", l.Gained(), l.Span())
	}
	if l := forum.LevelOf(50000); !l.Max() || l.Gained() != l.Span() || l.Tier() != 6 {
		t.Fatal("满级的进度条是满的")
	}
	// 每级要的经验越来越多；天天拿满也要两年多才满级。
	for n := 3; n <= forum.MaxLevel; n++ {
		if forum.LevelMin(n)-forum.LevelMin(n-1) <= forum.LevelMin(n-1)-forum.LevelMin(n-2) {
			t.Errorf("Lv%d 要的经验应该比上一级多", n)
		}
	}
	perDay := forum.DefaultPoints.CheckinExp(100) + forum.ExpDailyPostCap
	if days := forum.LevelMin(forum.MaxLevel) / perDay; days < 2*365 {
		t.Errorf("天天拿满 %d 天就满级了，应该要两年以上", days)
	}
	tiers := ""
	for n := 1; n <= forum.MaxLevel; n++ {
		tiers += strconv.Itoa(forum.Level{N: n}.Tier())
	}
	if tiers != "11122233344455556666" {
		t.Errorf("颜色分档不对：%s", tiers)
	}
	for streak, want := range map[int]int{0: 5, 1: 5, 2: 6, 6: 10, 30: 10} {
		if got := forum.DefaultPoints.CheckinExp(streak); got != want {
			t.Errorf("连续第 %d 天得 %d，应该是 %d", streak, got, want)
		}
	}
	for in, want := range map[string]string{"  猫咪  观察员 ": "猫咪 观察员", "a\u202eb\x00c": "abc", "": ""} {
		if got, bad := forum.CleanTitle(in); got != want || bad != "" {
			t.Errorf("CleanTitle(%q) = %q %q", in, got, bad)
		}
	}
	if _, bad := forum.CleanTitle("一二三四五六七八九十一"); bad != "err.title_long" {
		t.Fatal("头衔太长应该报错")
	}
	for in, ok := range map[string]bool{
		"一二三四五六七八九十": true, "Gossip Warden": true, "abcdefghijklmnopqrst": true,
		"abcdefghijklmnopqrstu": false, "猫猫教主 Cat Lord": true, "猫猫教主 Cat Lord!!!!": false,
	} {
		if _, bad := forum.CleanTitle(in); (bad == "") != ok {
			t.Errorf("CleanTitle(%q)：宽度 %d", in, forum.TextWidth(in))
		}
	}
}

// TestCheckin 测签到：按站点时区换日、一天只能签一次、连续天数、断签、禁言不能签。
func TestCheckin(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		s.Loc, _ = time.LoadLocation("Asia/Shanghai")
		now := time.Date(2026, 3, 10, 15, 0, 0, 0, time.UTC) // 上海 3 月 10 日 23:00
		s.Now = func() time.Time { return now }
		admin := register(t, s, "站长")
		u := register(t, s, "alice")

		if !s.CanCheckin(u) || s.Today() != "2026-03-10" {
			t.Fatalf("今天是 %s", s.Today())
		}
		r, err := s.Checkin(ctx, u)
		if err != nil || r.Exp != 5 || r.Streak != 1 || r.Total != 1 || r.LevelUp {
			t.Fatalf("第一次签到：%+v %v", r, err)
		}
		if s.CanCheckin(u) || u.CheckinDay != "2026-03-10" || u.Exp != 5 {
			t.Fatal("签到以后传进来的用户也要更新")
		}
		if _, err := s.Checkin(ctx, u); !errors.Is(err, forum.ErrCheckedIn) {
			t.Fatalf("一天只能签一次：%v", err)
		}
		// 拿着签到前的旧用户对象再签一次（两个标签页），也只算一次。
		stale, _ := s.DB().User.Get(ctx, u.ID)
		stale.CheckinDay = ""
		if _, err := s.Checkin(ctx, stale); !errors.Is(err, forum.ErrCheckedIn) {
			t.Fatalf("旧对象也不能重复签：%v", err)
		}

		// 过两个小时，上海已经是 11 日凌晨 1 点（UTC 还是 10 日）：连续第 2 天。
		now = now.Add(2 * time.Hour)
		r, err = s.Checkin(ctx, u)
		if err != nil || r.Exp != 6 || r.Streak != 2 || r.Total != 2 {
			t.Fatalf("第二天：%+v %v", r, err)
		}
		// 连签 6 天以后每天 10 点。
		for d := 3; d <= 7; d++ {
			now = now.Add(24 * time.Hour)
			if r, err = s.Checkin(ctx, u); err != nil || r.Streak != d {
				t.Fatalf("第 %d 天：%+v %v", d, r, err)
			}
		}
		if r.Exp != 10 || u.Exp != 5+6+7+8+9+10+10 {
			t.Fatalf("连续 7 天：这次 %d，一共 %d", r.Exp, u.Exp)
		}
		// 第 7 天签完是 55 点，Lv2（20 起）；看一下中途升级的标记。
		if forum.UserLevel(u).N != 2 {
			t.Fatalf("55 点应该是 Lv2，得到 Lv%d", forum.UserLevel(u).N)
		}

		// 隔了一天没签：昨天的连续天数还显示到今天结束，再过一天就断了。
		now = now.Add(24 * time.Hour)
		if st := s.CheckinStateOf(u); st.Today || st.Streak != 7 || st.Total != 7 {
			t.Fatalf("还没断：%+v", st)
		}
		now = now.Add(24 * time.Hour)
		if st := s.CheckinStateOf(u); st.Streak != 0 || st.Total != 7 {
			t.Fatalf("断了：%+v", st)
		}
		if r, err = s.Checkin(ctx, u); err != nil || r.Streak != 1 || r.Exp != 5 || r.Total != 8 {
			t.Fatalf("断签以后从 1 开始：%+v %v", r, err)
		}
		logs, _ := s.ExpLogs(ctx, u.ID, 100)
		if len(logs) != 8 || logs[0].Reason != explog.ReasonCheckin || logs[0].Amount != 5 {
			t.Fatalf("每次签到一条流水，最新的在前：%d 条", len(logs))
		}

		// 禁言的人不能签到。
		now = now.Add(24 * time.Hour)
		if _, _, err := s.Restrict(ctx, admin, u.ID, forum.RestrictInput{Kind: user.BanKindMute, Duration: "1d"}); err != nil {
			t.Fatal(err)
		}
		muted, _ := s.DB().User.Get(ctx, u.ID)
		if s.CanCheckin(muted) {
			t.Fatal("禁言的人不显示签到")
		}
		if _, err := s.Checkin(ctx, muted); !errors.Is(err, forum.ErrMuted) {
			t.Fatalf("禁言的人不能签到：%v", err)
		}
		if s.CanCheckin(nil) {
			t.Fatal("游客不能签到")
		}
	})
}

func expOf(t *testing.T, s *forum.Service, id int) int {
	t.Helper()
	u, err := s.DB().User.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return u.Exp
}

// TestExpFromPosts 测发帖得经验：主题、回帖、楼中楼各多少，每天的上限，删帖扣回、恢复还回、处罚清理。
func TestExpFromPosts(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		now := time.Date(2026, 5, 1, 2, 0, 0, 0, time.UTC)
		s.Loc = time.UTC
		s.Now = func() time.Time { return now }
		admin := register(t, s, "站长")
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")
		if err := s.EnsureDefaultBoards(ctx, "zh-CN"); err != nil {
			t.Fatal(err)
		}
		boards, _ := s.Boards(ctx)

		th, err := s.CreateThread(ctx, alice, boards[0].ID, "经验测试", "一楼")
		if err != nil {
			t.Fatal(err)
		}
		r1, _ := s.Reply(ctx, bob, th.ID, "二楼", 0)
		c1, err := s.AddComment(ctx, alice, r1.ID, "评论一句", 0)
		if err != nil {
			t.Fatal(err)
		}
		if a, b := expOf(t, s, alice.ID), expOf(t, s, bob.ID); a != forum.ExpThread+forum.ExpComment || b != forum.ExpReply {
			t.Fatalf("alice %d、bob %d", a, b)
		}

		// bob 自己删掉回帖：扣回 2 点；版主恢复：还回来。
		if _, _, err := s.DeletePost(ctx, bob, r1.ID, ""); err != nil {
			t.Fatal(err)
		}
		if got := expOf(t, s, bob.ID); got != 0 {
			t.Fatalf("删帖以后 bob 是 %d", got)
		}
		// 再删一次（已经删了）不会再扣。
		if _, _, err := s.DeletePost(ctx, admin, r1.ID, ""); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.RestorePost(ctx, admin, r1.ID); err != nil {
			t.Fatal(err)
		}
		if got := expOf(t, s, bob.ID); got != forum.ExpReply {
			t.Fatalf("恢复以后 bob 是 %d", got)
		}
		// 删评论扣回。
		if _, err := s.DeleteComment(ctx, admin, c1.ID); err != nil {
			t.Fatal(err)
		}
		if got := expOf(t, s, alice.ID); got != forum.ExpThread {
			t.Fatalf("删评论以后 alice 是 %d", got)
		}
		// 版主删主题：只扣发主题的 5 点，bob 的回帖不扣；恢复主题还回来。
		if _, err := s.DeleteThread(ctx, admin, th.ID, "测试"); err != nil {
			t.Fatal(err)
		}
		if a, b := expOf(t, s, alice.ID), expOf(t, s, bob.ID); a != 0 || b != forum.ExpReply {
			t.Fatalf("删主题以后 alice %d、bob %d", a, b)
		}
		if _, err := s.RestoreThread(ctx, admin, th.ID); err != nil {
			t.Fatal(err)
		}
		if got := expOf(t, s, alice.ID); got != forum.ExpThread {
			t.Fatalf("恢复主题以后 alice 是 %d", got)
		}

		// 每天的上限：bob 今天已经得了 2 点（被扣又还回来的不算两次），再回 30 帖最多到 50。
		for range 30 {
			if _, err := s.Reply(ctx, bob, th.ID, "水一帖", 0); err != nil {
				t.Fatal(err)
			}
		}
		if got := expOf(t, s, bob.ID); got != forum.ExpDailyPostCap {
			t.Fatalf("到上限以后 bob 是 %d", got)
		}
		// 签到不受上限影响。
		if _, err := s.Checkin(ctx, bob); err != nil {
			t.Fatal(err)
		}
		if got := expOf(t, s, bob.ID); got != forum.ExpDailyPostCap+forum.ExpCheckin {
			t.Fatalf("签到以后 bob 是 %d", got)
		}
		// 第二天又能得了（多过一个小时，免得后面的"清理 24 小时内的帖子"把昨天的也算进去）。
		now = now.Add(25 * time.Hour)
		last, _ := s.Reply(ctx, bob, th.ID, "第二天", 0)
		if got := expOf(t, s, bob.ID); got != forum.ExpDailyPostCap+forum.ExpCheckin+forum.ExpReply {
			t.Fatalf("第二天 bob 是 %d", got)
		}
		// 到上限以后发的帖没得经验，删掉也不扣。
		var capped *ent.Post
		posts, _ := s.Posts(ctx, th, 1)
		capped = posts[len(posts)-1]
		before := expOf(t, s, bob.ID)
		if _, _, err := s.DeletePost(ctx, bob, capped.ID, ""); err != nil {
			t.Fatal(err)
		}
		if got := expOf(t, s, bob.ID); got != before {
			t.Fatalf("没得经验的帖删掉不该扣：%d → %d", before, got)
		}

		// 处罚时清理最近 24 小时的帖子：今天那一帖扣回去。
		if _, _, err := s.Restrict(ctx, admin, bob.ID, forum.RestrictInput{Kind: user.BanKindMute, Duration: "1d", Purge: true}); err != nil {
			t.Fatal(err)
		}
		gone, _ := s.DB().Post.Get(ctx, last.ID)
		if gone.DeletedAt == nil || expOf(t, s, bob.ID) != forum.ExpDailyPostCap+forum.ExpCheckin {
			t.Fatalf("清理以后 bob 是 %d", expOf(t, s, bob.ID))
		}
	})
}

// TestTitle 测头衔：到 6 级能自己改，管理员改了就锁定，清空解锁，管理日志。
func TestTitle(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin := register(t, s, "站长")
		alice := register(t, s, "alice")

		if _, err := s.SetTitle(ctx, alice, alice.ID, "新人"); !errors.Is(err, forum.ErrTitle) {
			t.Fatalf("1 级不能自己设头衔：%v", err)
		}
		// 给 alice 500 点经验（6 级）。
		alice, _ = s.DB().User.UpdateOneID(alice.ID).SetExp(500).Save(ctx)
		if !s.CanSetOwnTitle(alice) {
			t.Fatal("6 级能自己设头衔")
		}
		u, err := s.SetTitle(ctx, alice, alice.ID, "  猫咪观察员 ")
		if err != nil || u.Title != "猫咪观察员" || u.TitleLocked {
			t.Fatalf("自己设：%+v %v", u, err)
		}
		_, err = s.SetTitle(ctx, alice, alice.ID, "这个头衔实在是太长了吧")
		formErr(t, err, "title", "err.title_long")
		// 不能改别人的。
		if _, err := s.SetTitle(ctx, alice, admin.ID, "哈"); !errors.Is(err, forum.ErrTitle) {
			t.Fatalf("不能改别人的：%v", err)
		}

		// 管理员改：锁定，写日志；本人不能再改。
		if u, err = s.SetTitle(ctx, admin, alice.ID, "版聊之王"); err != nil || !u.TitleLocked {
			t.Fatalf("管理员改：%+v %v", u, err)
		}
		if s.CanSetOwnTitle(u) {
			t.Fatal("锁定以后本人不能改")
		}
		if _, err := s.SetTitle(ctx, u, u.ID, "改回来"); !errors.Is(err, forum.ErrTitle) {
			t.Fatalf("锁定以后本人不能改：%v", err)
		}
		logs, _, _ := s.ModLogs(ctx, 1, 10)
		if len(logs) != 1 || logs[0].Action != modlog.ActionUserTitle || logs[0].Detail != "猫咪观察员 → 版聊之王" || logs[0].Subject != "alice" {
			t.Fatalf("管理日志：%+v", logs)
		}
		// 管理员清空：解锁。
		if u, err = s.SetTitle(ctx, admin, alice.ID, ""); err != nil || u.TitleLocked || u.Title != "" || !s.CanSetOwnTitle(u) {
			t.Fatalf("清空：%+v %v", u, err)
		}
		// 管理员设自己的头衔不写日志，也不锁定。
		if u, err = s.SetTitle(ctx, admin, admin.ID, "站长"); err != nil || u.TitleLocked {
			t.Fatalf("管理员设自己的：%+v %v", u, err)
		}
		if logs, _, _ := s.ModLogs(ctx, 1, 10); len(logs) != 2 {
			t.Fatalf("应该有 2 条日志，得到 %d", len(logs))
		}
		if _, err := s.SetTitle(ctx, admin, 99999, "x"); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("不存在的人：%v", err)
		}
	})
}

// TestBackfillExp 测升级以后给老帖补经验：只做一次，已经有流水的人跳过，删掉的帖不算。
func TestBackfillExp(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin := register(t, s, "站长")
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")
		if err := s.EnsureDefaultBoards(ctx, "zh-CN"); err != nil {
			t.Fatal(err)
		}
		boards, _ := s.Boards(ctx)
		th, _ := s.CreateThread(ctx, alice, boards[0].ID, "老帖", "一楼")
		r1, _ := s.Reply(ctx, bob, th.ID, "二楼", 0)
		s.Reply(ctx, bob, th.ID, "三楼", 0)
		gone, _ := s.Reply(ctx, bob, th.ID, "四楼（删了）", 0)
		s.AddComment(ctx, alice, r1.ID, "评论", 0)
		s.DeletePost(ctx, admin, gone.ID, "")
		th2, _ := s.CreateThread(ctx, bob, boards[0].ID, "被删的主题", "一楼")
		s.DeleteThread(ctx, admin, th2.ID, "")
		// 假装这些是升级之前发的：清掉流水和经验。
		if _, err := s.DB().ExpLog.Delete().Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := s.DB().User.Update().SetExp(0).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		// admin 升级以后已经签过到（有流水）：跳过，不重复补。
		if _, err := s.Checkin(ctx, admin); err != nil {
			t.Fatal(err)
		}

		n, err := s.BackfillExp(ctx)
		if err != nil || n != 2 {
			t.Fatalf("补了 %d 人：%v", n, err)
		}
		if a, b, c := expOf(t, s, alice.ID), expOf(t, s, bob.ID), expOf(t, s, admin.ID); a != forum.ExpThread+forum.ExpComment || b != 2*forum.ExpReply || c != forum.ExpCheckin {
			t.Fatalf("alice %d、bob %d、admin %d", a, b, c)
		}
		// 只做一次。
		if n, err := s.BackfillExp(ctx); err != nil || n != 0 || expOf(t, s, bob.ID) != 2*forum.ExpReply {
			t.Fatalf("第二次：%d %v", n, err)
		}
	})
}

// TestAnonymousNoExp 匿名主题里发帖、回帖、楼中楼不动经验：经验是公开的，一涨就知道是谁发的。
// 删帖、恢复、处罚清理、给老帖补经验也一样不动。
func TestAnonymousNoExp(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, plain := setup(t, s)
		alice, bob := register(t, s, "alice"), register(t, s, "bob")
		hole, err := s.CreateBoardIn(ctx, forum.BoardInput{Slug: "hole", Name: "树洞", Anonymous: true})
		if err != nil {
			t.Fatal(err)
		}
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		same := func(step string, a, b int) {
			t.Helper()
			if x, y := expOf(t, s, alice.ID), expOf(t, s, bob.ID); x != a || y != b {
				t.Fatalf("%s：alice %d、bob %d，应该是 %d、%d", step, x, y, a, b)
			}
		}
		// 先在普通版块各攒一点，这样乱扣也看得出来。
		pt, err := s.CreateThread(ctx, alice, plain.ID, "普通的", "正文")
		must(err)
		_, err = s.Reply(ctx, bob, pt.ID, "普通回复", 0)
		must(err)
		a, b := forum.ExpThread, forum.ExpReply
		same("普通版块", a, b)

		th, err := s.CreateThread(ctx, alice, hole.ID, "匿名的", "正文")
		must(err)
		p, err := s.Reply(ctx, bob, th.ID, "匿名回复", 0)
		must(err)
		c, err := s.AddComment(ctx, alice, p.ID, "匿名楼中楼", 0)
		must(err)
		same("匿名发帖", a, b)
		if logs, _ := s.ExpLogs(ctx, alice.ID, 100); len(logs) != 1 {
			t.Fatalf("alice 的经验流水应该只有普通那一条：%v", logs)
		}

		_, err = s.DeleteComment(ctx, admin, c.ID)
		must(err)
		_, _, err = s.DeletePost(ctx, admin, p.ID, "")
		must(err)
		same("删楼层", a, b)
		_, _, err = s.RestorePost(ctx, admin, p.ID)
		must(err)
		_, err = s.DeleteThread(ctx, admin, th.ID, "")
		must(err)
		same("删主题", a, b)
		_, err = s.RestoreThread(ctx, admin, th.ID)
		must(err)
		same("恢复主题", a, b)

		// 处罚清理：普通版块的扣回，匿名版块的不动。
		_, n, err := s.Restrict(ctx, admin, bob.ID, forum.RestrictInput{Kind: user.BanKindMute, Duration: "7d", Purge: true})
		if err != nil || n != 2 {
			t.Fatalf("清理 %d 条：%v", n, err)
		}
		same("处罚清理", a, 0)

		// 升级时给老帖补经验：匿名的不算。
		if _, err := s.DB().ExpLog.Delete().Exec(ctx); err != nil {
			t.Fatal(err)
		}
		must(s.DB().User.Update().SetExp(0).Exec(ctx))
		_, err = s.BackfillExp(ctx)
		must(err)
		same("补经验", a, 0)
	})
}
