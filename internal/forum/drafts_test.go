package forum_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/changelog"
	"sunkenstar/internal/forum"
)

func draftBody(s string) []forum.DraftField { return []forum.DraftField{{Name: "body", Text: s}} }

// draftRev 凑一个够长的版本号。
func draftRev(n int) string { return fmt.Sprintf("rev%08d", n) }

// 两台设备轮着写：接着哪一版写的说得对才改，不对的什么都不动，把这里的给它看。
func TestDraftSave(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		now := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }
		admin, b := setup(t, s)
		me := register(t, s, "me")
		th, err := s.CreateThread(ctx, admin, b.ID, "一个帖子", "内容")
		if err != nil {
			t.Fatal(err)
		}
		key := forum.DraftKey(forum.DraftReply, th.ID)
		save := func(rev int, text string, base ...string) (*forum.DraftState, error) {
			var f []forum.DraftField
			if text != "" {
				f = draftBody(text)
			}
			return s.SaveDraft(ctx, me, key, draftRev(rev), base, f)
		}
		has := func(rev, text string) {
			t.Helper()
			st, err := s.Draft(ctx, me.ID, key)
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			if len(st.Fields) > 0 {
				got = st.Fields[0].Text
			}
			if st.Rev != rev || got != text {
				t.Fatalf("存着 %q %q，应为 %q %q", st.Rev, got, rev, text)
			}
		}
		must := func(_ *forum.DraftState, err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		stale := func(st *forum.DraftState, err error, rev string) {
			t.Helper()
			if !errors.Is(err, forum.ErrDraftStale) || st == nil || st.Rev != rev {
				t.Fatalf("应该说对不上、现在是 %q：%+v %v", rev, st, err)
			}
		}

		has("", "")
		must(save(1, "手机上写的", ""))
		has(draftRev(1), "手机上写的")
		must(save(1, "手机上写的", "")) // 回话丢了，又来一遍：不算对不上
		now = now.Add(time.Minute)
		must(save(2, "手机上接着写", draftRev(1)))

		// 电脑上那一页早就开着，不知道手机上写过
		st, err := save(3, "电脑上写的", "")
		stale(st, err, draftRev(2))
		if st.Fields[0].Text != "手机上接着写" || !st.At.Equal(now) {
			t.Fatalf("要把这里的那份给它：%+v", st)
		}
		st, err = save(3, "电脑上写的", draftRev(1))
		stale(st, err, draftRev(2))
		has(draftRev(2), "手机上接着写")
		// 说得出几版，其中一版对得上就行：前面发出去的没等到回话
		must(save(4, "电脑上写的", "", draftRev(1), draftRev(2)))
		has(draftRev(4), "电脑上写的")

		// 丢掉：对不上的不删；没有了再删也不算错；没有了还说接着写，要告诉它没有了
		st, err = save(5, "", draftRev(2))
		stale(st, err, draftRev(4))
		must(save(5, "", draftRev(4)))
		has("", "")
		must(save(6, "", draftRev(4)))
		st, err = save(7, "又写几个字", draftRev(4))
		stale(st, err, "")
		has("", "")

		// 发出去了
		must(save(8, "写完了", ""))
		if err := s.DropDraft(ctx, me.ID, key); err != nil {
			t.Fatal(err)
		}
		has("", "")
		if err := s.DropDraft(ctx, me.ID, key); err != nil {
			t.Fatal("没有也不算错：", err)
		}

		// 各人存各人的
		must(save(9, "我的", ""))
		if st, err := s.Draft(ctx, admin.ID, key); err != nil || st.Rev != "" {
			t.Fatalf("别人的看不到：%+v %v", st, err)
		}

		// 样子不对的
		for i, x := range []struct {
			key, rev string
			f        []forum.DraftField
			err      error
		}{
			{"dm-1", draftRev(20), draftBody("私信不存"), forum.ErrNotFound},
			{"dm-1", draftRev(20), nil, forum.ErrNotFound},
			{"reply-0", draftRev(20), draftBody("x"), forum.ErrNotFound},
			{"reply-01", draftRev(20), draftBody("x"), forum.ErrNotFound},
			{"reply-999999", draftRev(20), draftBody("x"), forum.ErrNotFound},
			{"new-1", draftRev(20), draftBody("x"), forum.ErrNotFound},
			{"new", "短", draftBody("x"), forum.ErrDraftBad},
			{"new", draftRev(20), []forum.DraftField{{Name: "captcha_answer", Text: "7"}}, forum.ErrDraftBad},
			{"new", draftRev(20), []forum.DraftField{{Name: "a b", Text: "7"}}, forum.ErrDraftBad},
			{"new", draftRev(20), []forum.DraftField{{N: -1, Name: "body", Text: "7"}}, forum.ErrDraftBad},
			{"new", draftRev(20), draftBody(strings.Repeat("字", 40000)), forum.ErrDraftBad},
		} {
			if _, err := s.SaveDraft(ctx, me, x.key, x.rev, []string{""}, x.f); !errors.Is(err, x.err) {
				t.Errorf("第 %d 个：%v，应为 %v", i, err, x.err)
			}
		}
		// 写满两万字存得下
		if _, err := s.SaveDraft(ctx, me, "new", draftRev(21), []string{""}, draftBody(strings.Repeat("字", 20000))); err != nil {
			t.Fatal(err)
		}

		// 正在切换服务器：不能说存好了
		if err := s.Gate().Freeze(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := save(30, "冻结的时候写的", draftRev(9)); !errors.Is(err, db.ErrFrozen) {
			t.Fatalf("冻结时应该存不进去：%v", err)
		}
		if err := s.DropDraft(ctx, me.ID, key); !errors.Is(err, db.ErrFrozen) {
			t.Fatalf("冻结时应该删不掉：%v", err)
		}
		s.Gate().Thaw()
		has(draftRev(9), "我的")

		// 写得很勤，不进变更日志
		if n, err := s.DB().ChangeLog.Query().Where(changelog.Entity(ent.TypeDraft)).Count(ctx); err != nil || n != 0 {
			t.Fatalf("变更日志里有 %d 条草稿：%v", n, err)
		}
	})
}

// 两台设备同时第一次存：只有一份存进去，另一份被告知对不上，不会报错。
func TestDraftRace(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		_, _ = setup(t, s)
		me := register(t, s, "me")
		for round := range 5 {
			var wg sync.WaitGroup
			errs := make([]error, 6)
			for i := range errs {
				wg.Go(func() {
					_, errs[i] = s.SaveDraft(ctx, me, "new", draftRev(round*10+i+1), []string{""}, draftBody(fmt.Sprint("第", i)))
				})
			}
			wg.Wait()
			ok := 0
			for _, err := range errs {
				if err == nil {
					ok++
				} else if !errors.Is(err, forum.ErrDraftStale) {
					t.Fatal(err)
				}
			}
			if n, err := s.DraftCount(ctx, me.ID); ok != 1 || n != 1 || err != nil {
				t.Fatalf("存进去 %d 份，库里 %d 份：%v", ok, n, err)
			}
			if err := s.DropDraft(ctx, me.ID, "new"); err != nil {
				t.Fatal(err)
			}
		}
	})
}

// 草稿箱：看不到的帖子不露标题，写的字还在；最多 50 份；30 天没动过的删掉；并帖跟着过去；注销一起删。
func TestDraftBox(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		now := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }
		admin, b := setup(t, s)
		me, other := register(t, s, "me"), register(t, s, "other")
		mk := func(u *ent.User, title string) *ent.Thread {
			t.Helper()
			th, err := s.CreateThread(ctx, u, b.ID, title, "内容")
			if err != nil {
				t.Fatal(err)
			}
			return th
		}
		n := 100
		save := func(u *ent.User, key string, f ...forum.DraftField) error {
			n++
			now = now.Add(time.Second)
			_, err := s.SaveDraft(ctx, u, key, draftRev(n), []string{""}, f)
			return err
		}
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		box := func() []forum.DraftItem {
			t.Helper()
			ds, err := s.Drafts(ctx, me)
			if err != nil {
				t.Fatal(err)
			}
			if c, err := s.DraftCount(ctx, me.ID); err != nil || c != len(ds) {
				t.Fatalf("标签上的数字 %d，列出来 %d 份：%v", c, len(ds), err)
			}
			return ds
		}
		reply := func(th *ent.Thread) string { return forum.DraftKey(forum.DraftReply, th.ID) }

		mine, c := mk(me, "我的帖子"), mk(admin, "乙帖")
		_, err := s.Reply(ctx, admin, c.ID, "聊歪了", 0)
		must(err)
		a, _, err := s.MovePosts(ctx, admin, c.ID, forum.MoveInput{Floors: []int{2}, Title: "甲帖", BoardID: b.ID}) // 从乙帖拆出来的
		must(err)
		op := postsOf(t, s, mine.ID)[0]
		theirs := postsOf(t, s, a.ID)[0]
		must(save(me, "new", forum.DraftField{Name: "board", Text: strconv.Itoa(b.ID)}, forum.DraftField{Name: "title", Text: " 新帖标题 "}, forum.DraftField{Name: "poll_options", Text: "一\n二"}, forum.DraftField{Name: "help", Check: true, On: true}))
		must(save(me, reply(a), draftBody("回甲")...))
		must(save(me, reply(c), draftBody("回乙")...))
		must(save(me, forum.DraftKey(forum.DraftEdit, op.ID), draftBody("改一改")...))
		wantErr(t, save(me, forum.DraftKey(forum.DraftEdit, theirs.ID), draftBody("改别人的")...), forum.ErrNotFound)
		must(save(admin, forum.DraftKey(forum.DraftEdit, op.ID), draftBody("版主改")...)) // 管得了的能留

		ds := box()
		if len(ds) != 4 || ds[0].Kind != forum.DraftEdit || ds[0].Thread.ID != mine.ID || ds[0].Post.ID != op.ID ||
			ds[1].Body != "回乙" || ds[1].Thread.ID != c.ID || ds[2].Thread.ID != a.ID ||
			ds[3].Kind != forum.DraftNew || ds[3].Title != "新帖标题" || ds[3].Body != "一\n二" || ds[3].Lost() {
			t.Fatalf("刚写过的在前：%+v", ds)
		}
		for _, d := range ds {
			if d.Board == nil || d.Board.ID != b.ID {
				t.Fatalf("要说是哪个版块的：%+v", d)
			}
		}

		// 锁了的还能存（写到一半锁的），草稿箱里还在
		must(s.DB().Thread.UpdateOneID(mine.ID).SetLocked(true).Exec(ctx))
		must(save(me, reply(mine), draftBody("锁了")...))
		if ds = box(); ds[0].Lost() || ds[1].Lost() {
			t.Fatalf("锁了的帖子还看得到：%+v", ds)
		}
		must(s.DropDraft(ctx, me.ID, reply(mine)))

		// 版块只有版主能看了：不露标题，字还在；也不能再往那里存
		must(s.DB().Board.UpdateOneID(b.ID).SetViewAccess(board.ViewAccessStaff).Exec(ctx))
		for _, d := range box() {
			if d.Kind != forum.DraftNew && (!d.Lost() || d.Thread != nil || d.Post != nil || d.Body == "") {
				t.Fatalf("看不到的帖子露出来了：%+v", d)
			}
			if d.Board != nil {
				t.Fatalf("看不到的版块露出来了：%+v", d)
			}
		}
		wantErr(t, save(me, reply(a), draftBody("x")...), forum.ErrNotFound)
		must(s.DB().Board.UpdateOneID(b.ID).SetViewAccess(board.DefaultViewAccess).Exec(ctx))

		// 甲放回乙：两边都写了的不动（甲的那份说看不到了），只在甲写了的跟过去
		must(save(other, reply(a), draftBody("只在甲写了")...))
		if _, _, err := s.PutBack(ctx, admin, a.ID); err != nil {
			t.Fatal(err)
		}
		if st, err := s.Draft(ctx, other.ID, reply(c)); err != nil || len(st.Fields) != 1 || st.Fields[0].Text != "只在甲写了" {
			t.Fatalf("没跟过去：%+v %v", st, err)
		}
		ds = box()
		if len(ds) != 4 || ds[1].Body != "回乙" || ds[1].Lost() || ds[2].Body != "回甲" || !ds[2].Lost() {
			t.Fatalf("两份都要留着：%+v", ds)
		}
		// 删了的
		if _, err := s.DeleteThread(ctx, admin, c.ID, ""); err != nil {
			t.Fatal(err)
		}
		if ds = box(); !ds[1].Lost() || ds[1].Body != "回乙" {
			t.Fatalf("删了的不露标题：%+v", ds[1])
		}

		// 最多留 50 份，删最久没动过的
		th := mk(admin, "很多楼")
		for i := range forum.MaxDrafts - 4 + 2 {
			p := s.DB().Thread.Create().SetBoardID(b.ID).SetAuthorID(admin.ID).SetLastPosterID(admin.ID).SetTitle(fmt.Sprint("第", i)).SaveX(ctx)
			must(save(me, reply(p), draftBody("x")...))
		}
		if ds = box(); len(ds) != forum.MaxDrafts || slices.ContainsFunc(ds, func(d forum.DraftItem) bool { return d.Key == "new" || d.Body == "回甲" }) ||
			!slices.ContainsFunc(ds, func(d forum.DraftItem) bool { return d.Body == "回乙" }) {
			t.Fatalf("应该删掉最旧的两份：%d 份", len(ds))
		}

		// 30 天没动过的
		now = now.Add(forum.DraftKeep - time.Minute)
		must(save(me, reply(th), draftBody("新写的")...))
		now = now.Add(2 * time.Minute)
		if n, err := s.CleanupDrafts(ctx); err != nil || n != forum.MaxDrafts-1+2 { // 还有 admin、other 各一份
			t.Fatalf("清理了 %d 份：%v", n, err)
		}
		if ds = box(); len(ds) != 1 || ds[0].Body != "新写的" {
			t.Fatalf("新写的要留着：%+v", ds)
		}

		// 注销
		must(s.DeleteAccount(ctx, me, "me", "password123"))
		if n, err := s.DraftCount(ctx, me.ID); err != nil || n != 0 {
			t.Fatalf("注销以后还有 %d 份：%v", n, err)
		}
	})
}

// 草稿在页面、接口和数据库里都是 [第几个, 名字, 值]，勾选框的值是 true、false。
func TestDraftField(t *testing.T) {
	in := `[[0,"title","\"引号\" <b>"],[1,"o",true],[0,"help",false],[0,"body",""]]`
	var f []forum.DraftField
	if err := json.Unmarshal([]byte(in), &f); err != nil {
		t.Fatal(err)
	}
	want := []forum.DraftField{{Name: "title", Text: `"引号" <b>`}, {N: 1, Name: "o", Check: true, On: true}, {Name: "help", Check: true}, {Name: "body"}}
	if !slices.Equal(f, want) {
		t.Fatalf("%+v", f)
	}
	out, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	var again []forum.DraftField
	if err := json.Unmarshal(out, &again); err != nil || !slices.Equal(again, want) {
		t.Fatalf("%s %v", out, err)
	}
	for _, bad := range []string{`[[0,"title"]]`, `[["x","title","y"]]`, `[[0,"title",3]]`, `[[0,"title",null,1]]`, `{"a":1}`} {
		if json.Unmarshal([]byte(bad), &f) == nil {
			t.Errorf("%s 应该认不出来", bad)
		}
	}
}
