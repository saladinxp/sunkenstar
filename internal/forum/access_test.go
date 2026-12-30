package forum_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/forum"
)

// anytime 是没有限制发言时段（全站没设置过）。
var anytime forum.HoursSettings

func denied(t *testing.T, what string, err error, reply, staff bool) *forum.BoardDenied {
	t.Helper()
	var d *forum.BoardDenied
	if !errors.As(err, &d) || d.Reply != reply || d.Staff != staff {
		t.Fatalf("%s：应该是 BoardDenied{Reply:%v Staff:%v}，得到 %v", what, reply, staff, err)
	}
	return d
}

func setAccess(t *testing.T, s *forum.Service, b *ent.Board, in forum.BoardInput) *ent.Board {
	t.Helper()
	in.Name, in.Color, in.Position, in.Anonymous = b.Name, b.Color, b.Position, b.Anonymous
	nb, err := s.UpdateBoard(context.Background(), b.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	return nb
}

// 谁能看：先在一个公开的版块里把能留下痕迹的事都做一遍，再把版块改成登录可见、仅版主可见，
// 每个能看到内容的出口都查一遍：看不到的人什么都看不到，看得到的人照旧。
func TestBoardViewAccess(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		now := time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		admin, b := setup(t, s)
		alice, bob, keeper := register(t, s, "alice"), register(t, s, "bob"), register(t, s, "keeper")
		boards, err := s.Boards(ctx)
		must(err)
		other := boards[1]
		keeper, err = s.SetBoardMod(ctx, admin, b.ID, keeper, true)
		must(err)
		for _, u := range []*ent.User{alice, bob, keeper} {
			must(s.DB().User.UpdateOneID(u.ID).SetCoins(500).Exec(ctx))
		}

		// 主题带投票；另一个带竞猜。
		th, err := s.CreateThreadIn(ctx, alice, forum.ThreadInput{BoardID: b.ID, Title: "暗号主题", Body: "暗号正文 @bob",
			Poll: &forum.PollInput{Question: "选哪个", Options: []string{"甲", "乙"}, MaxChoices: 1}})
		must(err)
		wt, err := s.CreateThreadIn(ctx, alice, forum.ThreadInput{BoardID: b.ID, Title: "暗号竞猜", Body: "谁赢",
			Wager: &forum.WagerInput{Question: "谁赢", Options: []string{"红", "蓝"}, Closes: s.WagerTimeValue(now.Add(24 * time.Hour))}})
		must(err)
		p2, err := s.Reply(ctx, bob, th.ID, "暗号回帖 @alice", 0)
		must(err)
		c, err := s.AddComment(ctx, alice, p2.ID, "暗号评论 @bob", 0)
		must(err)
		posts, err := s.Posts(ctx, th, 1)
		must(err)
		op := posts[0]
		for _, u := range []*ent.User{bob, keeper, admin} {
			_, err := s.ToggleReaction(ctx, u, op.ID, "👍")
			must(err)
		}
		_, err = s.SetBookmark(ctx, bob, th.ID, true)
		must(err)
		must(s.SetWatch(ctx, bob, th.ID, true))
		_, err = s.Tip(ctx, bob, op.ID, 10)
		must(err)
		pollOption := s.DB().PollOption.Query().FirstIDX(ctx)
		wagerOption := s.DB().WagerOption.Query().FirstIDX(ctx)
		// 对照：公开版块里的一个主题，怎么改都看得到。
		open, err := s.CreateThread(ctx, alice, other.ID, "公开的暗号主题", "暗号")
		must(err)
		_, err = s.Reply(ctx, bob, open.ID, "公开的回帖", 0)
		must(err)
		now = now.Add(time.Hour)

		// count 是 viewer 在各个出口看到的这个版块里的东西有几样（只数 b 版块里的）。
		inB := func(ts []*ent.Thread) (n int) {
			for _, x := range ts {
				if x.BoardID == b.ID {
					n++
				}
			}
			return n
		}
		id := func(u *ent.User) int {
			if u == nil {
				return 0
			}
			return u.ID
		}
		// personal 是跟着看的人走的出口。
		personal := func(viewer *ent.User) map[string]int {
			t.Helper()
			out := map[string]int{}
			ts, _, err := s.ListThreads(ctx, forum.ListOptions{Page: 1, Sort: forum.SortNew, Viewer: id(viewer)})
			must(err)
			out["列表"] = inB(ts)
			ts, _, err = s.ListThreads(ctx, forum.ListOptions{Page: 1, AuthorID: alice.ID, Sort: forum.SortNew, Viewer: id(viewer)})
			must(err)
			out["个人主页的主题"] = inB(ts)
			ps, _, _, err := s.Search(ctx, forum.SearchOptions{Query: "暗号", Page: 1, Viewer: id(viewer)})
			must(err)
			for _, p := range ps {
				if p.Edges.Thread.BoardID == b.ID {
					out["搜索"]++
				}
			}
			ps, _, err = s.UserReplies(ctx, bob.ID, 1, id(viewer))
			must(err)
			for _, p := range ps {
				if p.ThreadID != open.ID {
					out["个人主页的回帖"]++
				}
			}
			st, err := s.UserStatsOf(ctx, alice.ID, id(viewer))
			must(err)
			out["个人主页的主题数"] = st.Threads - 1
			st, err = s.UserStatsOf(ctx, bob.ID, id(viewer))
			must(err)
			out["个人主页的回帖数"] = st.Replies - 1
			for _, u := range []*ent.User{alice, bob} {
				ps, n, err := s.UserPosts(ctx, forum.UserPostsOptions{UserID: u.ID, Viewer: id(viewer)})
				must(err)
				if n != len(ps) {
					t.Errorf("%s 发过的：总数 %d，列出 %d", u.Username, n, len(ps))
				}
				for _, p := range ps {
					if p.ThreadID != open.ID {
						out["接口查发过的"]++
					}
				}
			}
			for _, x := range []*ent.Thread{th, wt} {
				if _, err := s.ThreadFor(ctx, x.ID, viewer); err == nil {
					out["打开主题"]++
				}
			}
			if _, _, err := s.PostFor(ctx, p2.ID, viewer); err == nil {
				out["打开楼层"]++
			}
			return out
		}
		// shared 是对谁都一样的出口。
		shared := func() map[string]int {
			t.Helper()
			out := map[string]int{}
			hot, err := s.HotThreads(ctx)
			must(err)
			out["本周热议"] = inB(hot)
			r, err := s.Rankings(ctx, forum.PeriodWeek)
			must(err)
			for _, e := range r.Hot {
				if e.Thread.BoardID == b.ID {
					out["热帖榜"]++
				}
			}
			for _, e := range r.Best {
				if e.Post.ThreadID == th.ID {
					out["最佳楼层"]++
				}
			}
			best, err := s.TodayBest(ctx)
			must(err)
			if best != nil && best.Post.ThreadID == th.ID {
				out["今日最佳"]++
			}
			ts, _, err := s.FeedThreads(ctx, 0)
			must(err)
			out["订阅"] = inB(ts)
			es, err := s.SitemapThreads(ctx, 1)
			must(err)
			out["站点地图"] = len(es) - 1
			return out
		}
		all := map[string]int{"列表": 2, "个人主页的主题": 2, "搜索": 3, "个人主页的回帖": 1, "个人主页的主题数": 2, "个人主页的回帖数": 1, "接口查发过的": 3, "打开主题": 2, "打开楼层": 1}
		public := map[string]int{"本周热议": 1, "热帖榜": 1, "最佳楼层": 1, "今日最佳": 1, "订阅": 2, "站点地图": 2}
		check := func(what string, got, want map[string]int) {
			t.Helper()
			for k, w := range want {
				if got[k] != w {
					t.Errorf("%s 的「%s」：看到 %d，应该是 %d", what, k, got[k], w)
				}
			}
			for k, n := range got {
				if _, ok := want[k]; !ok && n != 0 {
					t.Errorf("%s 的「%s」：不该看到，看到 %d", what, k, n)
				}
			}
		}
		everyone := map[string]*ent.User{"游客": nil, "alice": alice, "bob": bob, "本版版主": keeper, "管理员": admin}

		for name, u := range everyone {
			check("公开时"+name, personal(u), all)
		}
		check("公开时", shared(), public)
		inbox := func(u *ent.User) int {
			t.Helper()
			ns, _, err := s.Notifications(ctx, u.ID, 1)
			must(err)
			n, err := s.UnreadCount(ctx, u.ID)
			must(err)
			if n != len(ns) {
				t.Errorf("%s 的未读数 %d 和列表 %d 对不上", u.Username, n, len(ns))
			}
			return len(ns)
		}
		aliceN, bobN := inbox(alice), inbox(bob)
		if aliceN < 2 || bobN < 2 {
			t.Fatalf("通知：alice %d 条、bob %d 条，太少，测不出来", aliceN, bobN)
		}

		// ---- 登录可见 ----
		mb := setAccess(t, s, b, forum.BoardInput{View: board.ViewAccessMembers})
		check("登录可见时游客", personal(nil), nil)
		for _, name := range []string{"alice", "bob", "本版版主", "管理员"} {
			check("登录可见时"+name, personal(everyone[name]), all)
		}
		check("登录可见时", shared(), nil)
		_, err = s.ThreadFor(ctx, th.ID, nil)
		wantErr(t, err, forum.ErrLogin)
		_, err = s.BoardFor(ctx, b.Slug, nil)
		wantErr(t, err, forum.ErrLogin)
		if _, err := s.BoardFor(ctx, b.Slug, bob); err != nil {
			t.Fatal(err)
		}
		if inbox(alice) != aliceN || inbox(bob) != bobN {
			t.Error("登录可见不影响有账号的人的通知")
		}
		has := func(bs []*ent.Board, err error) bool {
			t.Helper()
			must(err)
			for _, x := range bs {
				if x.ID == b.ID {
					return true
				}
			}
			return false
		}
		if !has(s.BoardsFor(ctx, nil)) || has(s.ViewableBoards(ctx, nil)) {
			t.Error("登录可见的版块：游客的导航里有，搜索下拉框里没有")
		}
		st, err := s.Stats(ctx)
		must(err)
		if st.Threads != 3 {
			t.Errorf("登录可见的版块算进社区数字：%+v", st)
		}
		if !s.CanView(alice, mb) || s.CanView(nil, mb) || forum.BoardPublic(mb) {
			t.Error("CanViewBoard 不对")
		}

		// ---- 指定的人可见 ----
		gb := setAccess(t, s, b, forum.BoardInput{View: board.ViewAccessGuests})
		_, err = s.AddBoardGuests(ctx, admin, b.ID, "bob")
		must(err)
		for _, name := range []string{"游客", "alice"} {
			check("指定的人时"+name, personal(everyone[name]), nil)
			if has(s.BoardsFor(ctx, everyone[name])) || has(s.ViewableBoards(ctx, everyone[name])) {
				t.Errorf("%s 不在名单里，不该看到这个版块的名字", name)
			}
		}
		for name, u := range map[string]*ent.User{"bob": reload(t, s, bob), "本版版主": keeper, "管理员": admin} {
			check("指定的人时"+name, personal(u), all)
			if !has(s.BoardsFor(ctx, u)) {
				t.Errorf("%s 该看到这个版块", name)
			}
		}
		check("指定的人时", shared(), nil)
		if st, err = s.Stats(ctx); err != nil || st.Threads != 1 {
			t.Errorf("指定的人才能看的版块不算进社区数字：%+v %v", st, err)
		}
		if forum.BoardPublic(gb) {
			t.Error("指定的人才能看的不是公开的")
		}
		must(s.DropBoardGuest(ctx, admin, b.ID, bob.ID))

		// ---- 仅版主可见 ----
		setAccess(t, s, b, forum.BoardInput{View: board.ViewAccessStaff})
		for _, name := range []string{"游客", "alice", "bob"} { // 楼主自己也看不到了
			u := everyone[name]
			check("仅版主时"+name, personal(u), nil)
			_, err = s.ThreadFor(ctx, th.ID, u)
			wantErr(t, err, forum.ErrNotFound)
			_, err = s.BoardFor(ctx, b.Slug, u)
			wantErr(t, err, forum.ErrNotFound)
			if has(s.BoardsFor(ctx, u)) || has(s.ViewableBoards(ctx, u)) {
				t.Errorf("%s 不该看到这个版块的名字", name)
			}
		}
		for _, name := range []string{"本版版主", "管理员"} {
			check("仅版主时"+name, personal(everyone[name]), all)
			if !has(s.BoardsFor(ctx, everyone[name])) {
				t.Errorf("%s 该看到这个版块", name)
			}
		}
		check("仅版主时", shared(), nil)
		if st, err = s.Stats(ctx); err != nil || st.Threads != 1 || st.Posts != 2 {
			t.Errorf("仅版主可见的版块不算进社区数字：%+v %v", st, err)
		}
		if n := inbox(alice); n != 1 { // 公开主题里 bob 的回帖
			t.Errorf("alice 还看得到 %d 条通知", n)
		}
		if n := inbox(bob); n != 0 {
			t.Errorf("bob 还看得到 %d 条通知", n)
		}
		if n, err := s.BookmarkCountOf(ctx, bob.ID); err != nil || n != 0 {
			t.Errorf("收藏数 %d %v", n, err)
		}
		if l, _, err := s.UserBookmarks(ctx, bob.ID, 1); err != nil || len(l) != 0 {
			t.Errorf("收藏 %d %v", len(l), err)
		}
		if n, err := s.WatchCountOf(ctx, bob.ID); err != nil || n != 0 {
			t.Errorf("关注数 %d %v", n, err)
		}
		if l, _, err := s.UserWatches(ctx, bob.ID, 1); err != nil || len(l) != 0 {
			t.Errorf("关注 %d %v", len(l), err)
		}
		logs, _, err := s.CoinLogs(ctx, bob.ID, 1)
		must(err)
		if m, err := s.CoinPosts(ctx, bob.ID, logs); err != nil || len(m) != 0 {
			t.Errorf("星砂流水还带着 %d 层楼 %v", len(m), err)
		}
		bs, err := s.UserBadges(ctx, alice.ID)
		must(err)
		for _, x := range bs {
			if x.ThreadID == th.ID || x.ThreadID == wt.ID {
				t.Errorf("勋章 %s 还链到看不到的主题", x.Key)
			}
		}

		// 看不到的人什么都做不了，一律当作没有这个主题。
		gone := func(what string, err error) {
			t.Helper()
			if !errors.Is(err, forum.ErrNotFound) {
				t.Errorf("%s：应该是 ErrNotFound，得到 %v", what, err)
			}
		}
		_, err = s.Reply(ctx, bob, th.ID, "还能回吗", 0)
		gone("回帖", err)
		_, err = s.AddComment(ctx, bob, op.ID, "还能评论吗", 0)
		gone("评论", err)
		_, err = s.DeleteComment(ctx, alice, c.ID)
		gone("删评论", err)
		_, err = s.ToggleReaction(ctx, bob, op.ID, "😮")
		gone("回应", err)
		_, err = s.SetBookmark(ctx, alice, th.ID, true)
		gone("收藏", err)
		gone("关注", s.SetWatch(ctx, alice, th.ID, true))
		_, err = s.Tip(ctx, bob, op.ID, 5)
		gone("打赏", err)
		_, err = s.Report(ctx, bob, op.ID, report.ReasonSpam, "")
		gone("举报", err)
		gone("投票", s.Vote(ctx, bob, th.ID, []int{pollOption}))
		gone("结束投票", s.ClosePoll(ctx, alice, th.ID))
		_, err = s.Bet(ctx, bob, wt.ID, wagerOption, 10)
		gone("押注", err)
		gone("封盘", s.CloseWager(ctx, alice, wt.ID))
		gone("作废", s.VoidWager(ctx, alice, wt.ID))
		_, err = s.Draw(ctx, alice, th.ID, forum.DrawInput{Count: 1})
		gone("抽楼", err)
		_, err = s.EditPost(ctx, bob, p2.ID, "", "改掉")
		gone("编辑", err)
		_, _, err = s.DeletePost(ctx, bob, p2.ID, "")
		gone("删楼", err)
		_, err = s.PostHistory(ctx, bob, p2.ID)
		gone("编辑历史", err)
		_, err = s.CreateThread(ctx, bob, b.ID, "还能发吗", "正文")
		formErr(t, err, "board", "err.board_missing") // 和没有这个版块一样

		// 版主在里面点名别人，看不到的人收不到通知，连未读数都不变。
		_, err = s.Reply(ctx, keeper, th.ID, "@alice @bob @tester 看一下", 0)
		must(err)
		if inbox(alice) != 1 || inbox(bob) != 0 {
			t.Error("看不到的人收到了通知")
		}
		if n := inbox(admin); n == 0 {
			t.Error("管理员该收到点名")
		}

		// 放开以后都回来了；刚才的点名没给他们写过通知，不会突然冒出来。
		setAccess(t, s, b, forum.BoardInput{})
		if inbox(alice) != aliceN || inbox(bob) != bobN {
			t.Errorf("放开以后的通知：alice %d（原来 %d），bob %d（原来 %d）", inbox(alice), aliceN, inbox(bob), bobN)
		}
		if n, err := s.BookmarkCountOf(ctx, bob.ID); err != nil || n != 1 {
			t.Errorf("放开以后的收藏数 %d %v", n, err)
		}
	})
}

// 谁能发主题、谁能回帖：公告版、门槛、只读版。
func TestBoardPostAccess(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		now := time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }
		admin, b := setup(t, s)
		alice, keeper := register(t, s, "alice"), register(t, s, "keeper")
		boards, _ := s.Boards(ctx)
		other := boards[1]
		keeper, err := s.SetBoardMod(ctx, admin, b.ID, keeper, true)
		if err != nil {
			t.Fatal(err)
		}
		thread := func(u *ent.User, b *ent.Board, title string) *ent.Thread {
			t.Helper()
			th, err := s.CreateThread(ctx, u, b.ID, title, "正文")
			if err != nil {
				t.Fatal(err)
			}
			return th
		}

		// 公告版：只有版主发主题，谁都能回。
		news := setAccess(t, s, b, forum.BoardInput{Thread: board.ThreadAccessStaff})
		if s.ThreadDenied(admin, news, anytime) != nil || s.ThreadDenied(keeper, news, anytime) != nil || s.ReplyDenied(alice, news, anytime) != nil || s.ReplyDenied(nil, news, anytime) != nil {
			t.Error("公告版：版主能发，谁都能回")
		}
		_, err = s.CreateThread(ctx, alice, b.ID, "我也发公告", "正文")
		denied(t, "公告版发主题", err, false, true)
		note := thread(keeper, news, "公告")
		thread(admin, news, "公告二")
		p, err := s.Reply(ctx, alice, note.ID, "收到", 0)
		if err != nil {
			t.Fatal(err)
		}

		// 移动主题：不能把主题移进自己发不了主题的版块。
		mine := thread(alice, other, "普通主题")
		otherKeeper := register(t, s, "keeper2")
		if otherKeeper, err = s.SetBoardMod(ctx, admin, other.ID, otherKeeper, true); err != nil {
			t.Fatal(err)
		}
		_, err = s.MoveThread(ctx, otherKeeper, mine.ID, b.ID)
		formErr(t, err, "board", "err.move_denied")
		if _, err := s.MoveThread(ctx, admin, mine.ID, b.ID); err != nil {
			t.Fatal(err)
		}

		// 只读：只有版主能回帖，楼中楼也算；表情、收藏照样行。
		setAccess(t, s, b, forum.BoardInput{Thread: board.ThreadAccessStaff, Reply: board.ReplyAccessStaff})
		_, err = s.Reply(ctx, alice, note.ID, "再回一条", 0)
		denied(t, "只读版回帖", err, true, true)
		_, err = s.AddComment(ctx, alice, p.ID, "评论", 0)
		denied(t, "只读版评论", err, true, true)
		if _, err := s.Reply(ctx, keeper, note.ID, "版主回", 0); err != nil {
			t.Error(err)
		}
		if _, err := s.ToggleReaction(ctx, alice, p.ID, "👍"); err != nil {
			t.Error(err)
		}
		if _, err := s.SetBookmark(ctx, alice, note.ID, true); err != nil {
			t.Error(err)
		}
		// 自己以前的楼层还能改、能删。
		if _, err := s.EditPost(ctx, alice, p.ID, "", "改一下"); err != nil {
			t.Error(err)
		}

		// 门槛：等级和天数都要达到。
		gate := setAccess(t, s, b, forum.BoardInput{Thread: board.ThreadAccessTrusted, Reply: board.ReplyAccessTrusted, MinLevel: 3, MinDays: 7})
		d := denied(t, "没到门槛", func() error { _, err := s.CreateThread(ctx, alice, b.ID, "新人", "正文"); return err }(), false, false)
		if d.MinLevel != 3 || d.MinDays != 7 || d.Level < 1 || d.Days != 0 {
			t.Errorf("门槛说明：%+v", d)
		}
		if s.ThreadDenied(nil, gate, anytime) == nil || s.ReplyDenied(nil, gate, anytime) == nil {
			t.Error("游客没到门槛")
		}
		now = now.Add(7*24*time.Hour - time.Minute)
		if err := s.DB().User.UpdateOneID(alice.ID).SetExp(forum.LevelMin(3)).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		alice, _ = s.UserByName(ctx, "alice")
		if d := s.ThreadDenied(alice, gate, anytime); d == nil || d.Days != 6 || d.Level != 3 {
			t.Errorf("差一分钟满 7 天：%+v", d)
		}
		now = now.Add(time.Minute)
		thread(alice, gate, "够格了")
		if _, err := s.Reply(ctx, alice, note.ID, "够格回了", 0); err != nil {
			t.Error(err)
		}
		if err := s.DB().User.UpdateOneID(alice.ID).SetExp(forum.LevelMin(3) - 1).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		alice, _ = s.UserByName(ctx, "alice")
		_, err = s.Reply(ctx, alice, note.ID, "等级掉了", 0)
		denied(t, "等级不够", err, true, false)
		// 只设天数。
		days := setAccess(t, s, b, forum.BoardInput{Thread: board.ThreadAccessTrusted, MinDays: 7})
		if s.ThreadDenied(alice, days, anytime) != nil {
			t.Error("只看天数时等级不用管")
		}
	})
}

func TestBoardAccessInput(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		_, b := setup(t, s)
		if b.ViewAccess != board.ViewAccessAll || b.ThreadAccess != board.ThreadAccessAll || b.ReplyAccess != board.ReplyAccessAll {
			t.Fatalf("默认版块谁都能看、能发：%+v", b)
		}
		for _, c := range []struct {
			in    forum.BoardInput
			field string
			key   string
		}{
			{forum.BoardInput{View: "nobody"}, "view_access", "err.board_access"}, // 认不出来不能当成所有人
			{forum.BoardInput{Thread: "x"}, "thread_access", "err.board_access"},
			{forum.BoardInput{Reply: "members"}, "reply_access", "err.board_access"},
			{forum.BoardInput{MinLevel: -1}, "min_level", "err.board_level"},
			{forum.BoardInput{MinLevel: forum.MaxLevel + 1}, "min_level", "err.board_level"},
			{forum.BoardInput{MinDays: -1}, "min_days", "err.board_days"},
			{forum.BoardInput{MinDays: forum.MaxBoardDays + 1}, "min_days", "err.board_days"},
			{forum.BoardInput{Thread: board.ThreadAccessTrusted}, "min_level", "err.board_gate"},
			// 填了门槛却没有哪一项用它：多半是忘了选
			{forum.BoardInput{MinLevel: 3}, "thread_access", "err.board_gate_unused"},
			{forum.BoardInput{Thread: board.ThreadAccessStaff, MinDays: 7}, "thread_access", "err.board_gate_unused"},
			{forum.BoardInput{Reply: board.ReplyAccessTrusted, MinLevel: 1}, "min_level", "err.board_gate"},
		} {
			c.in.Name = "改过"
			_, err := s.UpdateBoard(ctx, b.ID, c.in)
			formErr(t, err, c.field, c.key)
			c.in.Slug = "new-one"
			_, err = s.CreateBoardIn(ctx, c.in)
			formErr(t, err, c.field, c.key)
		}
		if nb, err := s.Board(ctx, b.ID); err != nil || nb.Name != b.Name {
			t.Fatalf("出错时不该改：%+v %v", nb, err)
		}
		nb, err := s.CreateBoardIn(ctx, forum.BoardInput{Slug: "staff", Name: "内部", View: board.ViewAccessStaff, Reply: board.ReplyAccessTrusted, MinLevel: 2, MinDays: 3})
		if err != nil || nb.ViewAccess != board.ViewAccessStaff || nb.ThreadAccess != board.ThreadAccessAll || nb.ReplyAccess != board.ReplyAccessTrusted || nb.MinLevel != 2 || nb.MinDays != 3 {
			t.Fatalf("%+v %v", nb, err)
		}
	})
}

// 先审后发：版块不让发的，提交时就说不行，不压下来让人白等；压下来以后版块收紧了，通过时也不行。
func TestBoardAccessReview(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice := register(t, s, "alice")
		if _, err := s.SetReviewSettings(ctx, admin, forum.ReviewSettings{Mode: forum.ReviewAll}); err != nil {
			t.Fatal(err)
		}
		boards, _ := s.Boards(ctx)
		th, err := s.CreateThread(ctx, admin, b.ID, "公告", "正文")
		if err != nil {
			t.Fatal(err)
		}
		held := func(err error) int {
			t.Helper()
			var h *forum.HeldError
			if !errors.As(err, &h) {
				t.Fatalf("应该压下来：%v", err)
			}
			return h.Item.ID
		}
		_, err = s.CreateThread(ctx, alice, b.ID, "投稿", "正文")
		idThread := held(err)
		_, err = s.Reply(ctx, alice, th.ID, "回帖", 0)
		idReply := held(err)

		setAccess(t, s, b, forum.BoardInput{Thread: board.ThreadAccessStaff, Reply: board.ReplyAccessStaff})
		_, err = s.CreateThread(ctx, alice, b.ID, "投稿二", "正文")
		denied(t, "提交主题", err, false, true)
		_, err = s.Reply(ctx, alice, th.ID, "回帖二", 0)
		denied(t, "提交回帖", err, true, true)
		if _, err = s.CreateThread(ctx, alice, boards[1].ID, "别处的投稿", "正文"); held(err) == 0 {
			t.Fatal("别的版块照旧压下来")
		}
		_, err = s.Approve(ctx, admin, idThread)
		denied(t, "通过主题", err, false, true)
		_, err = s.Approve(ctx, admin, idReply)
		denied(t, "通过回帖", err, true, true)

		// 放开以后还能通过（没有因为上面的失败丢掉）。
		setAccess(t, s, b, forum.BoardInput{})
		if _, err = s.Approve(ctx, admin, idThread); err != nil {
			t.Fatal(err)
		}
		if _, err = s.Approve(ctx, admin, idReply); err != nil {
			t.Fatal(err)
		}
	})
}

// 沉星（首页每天捞一个老帖子）和话题帖列表对谁都一样：不是谁都能看的版块不参加，捞起来以后版块收紧了也不再显示。
func TestBoardAccessSalvageAndTopics(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice, bob := register(t, s, "alice"), register(t, s, "bob")
		now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }
		if err := s.SetDailyTopics(ctx, admin, []string{"今天吃什么"}); err != nil {
			t.Fatal(err)
		}
		tp, ok, err := s.TodayTopic(ctx)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		th, err := s.CreateThreadIn(ctx, alice, forum.ThreadInput{BoardID: b.ID, Title: "老帖子", Body: "正文", TopicDay: tp.Day})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Reply(ctx, bob, th.ID, "顶", 0); err != nil {
			t.Fatal(err)
		}
		for _, u := range []*ent.User{admin, bob} {
			if _, err := s.SetBookmark(ctx, u, th.ID, true); err != nil {
				t.Fatal(err)
			}
		}
		topics := func(want int) {
			t.Helper()
			if ts, n, err := s.TopicThreads(ctx, tp.Day, 5); err != nil || n != want || len(ts) != want {
				t.Fatalf("话题帖 %d 个（%d），应该是 %d：%v", len(ts), n, want, err)
			}
		}
		salvaged := func(want bool) {
			t.Helper()
			if sv, err := s.TodaySalvage(ctx); err != nil || (sv != nil) != want {
				t.Fatalf("今天捞到 %v（应该 %v）：%v", sv, want, err)
			}
		}
		recent := func(want int) {
			t.Helper()
			if l, err := s.RecentSalvaged(ctx, 5); err != nil || len(l) != want {
				t.Fatalf("最近捞起来 %d 个，应该是 %d：%v", len(l), want, err)
			}
		}
		topics(1)
		for _, v := range []board.ViewAccess{board.ViewAccessMembers, board.ViewAccessStaff} {
			setAccess(t, s, b, forum.BoardInput{View: v})
			topics(0)
			now = now.AddDate(0, 0, forum.SalvageSunkDays+3)
			salvaged(false) // 不公开的不捞
		}
		setAccess(t, s, b, forum.BoardInput{})
		topics(1)
		now = now.AddDate(0, 0, 1)
		salvaged(true)
		setAccess(t, s, b, forum.BoardInput{View: board.ViewAccessMembers})
		salvaged(false) // 捞起来以后收紧了，今天的也不显示
		now = now.AddDate(0, 0, 1)
		recent(0)
		setAccess(t, s, b, forum.BoardInput{})
		recent(1)
	})
}
