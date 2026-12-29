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
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/comment"
	"sunkenstar/internal/ent/explog"
	"sunkenstar/internal/ent/migrate"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/pic"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/purgedfile"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/upload"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/hook"
)

// purgeRig 是测彻底删除的站：files 是"硬盘上"还有的图和附件。
type purgeRig struct {
	*cleanRig
	board *ent.Board
}

func newPurgeRig(t *testing.T, s *forum.Service) *purgeRig {
	r := &purgeRig{cleanRig: &cleanRig{noteRig: newNoteRig(t, s), files: map[string]bool{}}}
	r.board = val[[]*ent.Board](t)(s.Boards(context.Background()))[0]
	return r
}

func (r *purgeRig) thread(by *ent.User, title, body string) *ent.Thread {
	r.t.Helper()
	r.pass(time.Minute)
	return val[*ent.Thread](r.t)(r.s.CreateThread(context.Background(), by, r.board.ID, title, body))
}

func (r *purgeRig) say(by *ent.User, th *ent.Thread, body string) *ent.Post {
	r.t.Helper()
	r.pass(time.Minute)
	return val[*ent.Post](r.t)(r.s.Reply(context.Background(), by, th.ID, body, 0))
}

func (r *purgeRig) bin(ids ...int) {
	r.t.Helper()
	for _, id := range ids {
		_, err := r.s.DeleteThread(context.Background(), r.boss, id, "")
		must(r.t, err)
	}
}

// purge 彻底删除，再把文件删掉，返回删了几个、跳过几个。
func (r *purgeRig) purge(replies bool, ids []int, force ...string) (done, skipped int) {
	r.t.Helper()
	done, skipped, err := r.s.Purge(context.Background(), r.boss, replies, ids, force)
	must(r.t, err)
	r.sweep()
	return done, skipped
}

func (r *purgeRig) sweep() {
	r.t.Helper()
	must(r.t, r.s.SweepPurged(context.Background(), true, r.remove))
}

func (r *purgeRig) remove(_ context.Context, key string) error {
	if key == r.bad {
		return errors.New("对象存储连不上")
	}
	delete(r.files, key)
	return nil
}

func (r *purgeRig) has(url string) bool { return r.files[strings.TrimPrefix(url, "/uploads/")] }

// everywhere 在整个数据库的每个格子里找 word，返回还写着它的"表.列"。
func (r *purgeRig) everywhere(word string) (out []string) {
	r.t.Helper()
	for _, tb := range migrate.Tables {
		for _, c := range tb.Columns {
			rows, err := r.s.DB().QueryContext(context.Background(), fmt.Sprintf(`SELECT COUNT(*) FROM "%s" WHERE CAST("%s" AS TEXT) LIKE '%%%s%%'`, tb.Name, c.Name, word))
			must(r.t, err)
			n := 0
			for rows.Next() {
				must(r.t, rows.Scan(&n))
			}
			must(r.t, rows.Close())
			if n > 0 {
				out = append(out, tb.Name+"."+c.Name)
			}
		}
	}
	return out
}

// 一个主题里能写字的地方都写上"机密"，彻底删除以后整个数据库里一个都找不到；经验、星砂、谁做过什么都还在。
func TestPurgeThread(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		r := newPurgeRig(t, s)
		must(t, s.DB().User.Update().SetCoins(500).Exec(ctx))
		th := val[*ent.Thread](t)(s.CreateThreadIn(ctx, r.cat, forum.ThreadInput{BoardID: r.board.ID, Title: "机密标题", Body: "机密正文 https://www.bilibili.com/video/BV1xx411c7mD",
			Wager: &forum.WagerInput{Question: "机密竞猜", Options: []string{"机密甲", "机密乙"}, Closes: s.WagerCloseDefault()}}))
		_, err := s.SetVideoCover(ctx, th.ID, th.VideoURL, forum.VideoCover{Title: "机密视频", Author: "机密作者"})
		must(t, err)
		w := val[*forum.WagerView](t)(s.Wager(ctx, th, r.dog))
		_, err = s.Bet(ctx, r.dog, th.ID, w.Options[0].ID, 10)
		must(t, err)
		op := val[*ent.Post](t)(s.PostAt(ctx, th.ID, 1))
		p2 := r.say(r.dog, th, "机密回复")
		c := val[*ent.Comment](t)(s.AddComment(ctx, r.cat, p2.ID, "机密评论", 0))
		c2 := val[*ent.Comment](t)(s.AddComment(ctx, r.cat, p2.ID, "机密评论二", 0))
		_, err = s.DeleteComment(ctx, r.boss, c2.ID) // 日志里抄着原文
		must(t, err)
		r.pass(time.Hour)
		_, err = s.EditPost(ctx, r.boss, op.ID, "机密新标题", "机密新正文")
		must(t, err)
		_, err = s.EditPost(ctx, r.boss, p2.ID, "", "机密新回复")
		must(t, err)
		_, err = s.Report(ctx, r.dog, op.ID, report.ReasonOther, "机密举报")
		must(t, err)
		for i, d := range []struct {
			u   *ent.User
			key string
		}{{r.dog, forum.DraftKey(forum.DraftReply, th.ID)}, {r.cat, forum.DraftKey(forum.DraftEdit, op.ID)}} {
			_, err = s.SaveDraft(ctx, d.u, d.key, draftRev(i+1), []string{""}, draftBody("机密草稿"))
			must(t, err)
		}
		a := val[*ent.Attachment](t)(s.RecordFile(ctx, r.cat, "2026/12/"+strings.Repeat("c", 32)+".zip", "机密.zip", 10))
		r.files[a.Key] = true
		p3 := r.say(r.cat, th, "机密附件 [x]("+forum.FileURL(a)+")")
		p4 := r.say(r.dog, th, "机密四楼")
		// 别的主题里的一层楼改过以后挪进来：那边的日志里抄着它的原文，也写着这个主题的标题。
		other := r.thread(r.dog, "另一个帖子", "没事")
		in := r.say(r.dog, other, "机密挪来的")
		r.pass(time.Hour)
		_, err = s.EditPost(ctx, r.boss, in.ID, "", "机密挪来的，改过")
		must(t, err)
		_, _, err = s.MovePosts(ctx, r.boss, other.ID, forum.MoveInput{Floors: []int{2}, To: th.ID})
		must(t, err)
		_, err = s.SetReviewSettings(ctx, r.boss, forum.ReviewSettings{Mode: forum.ReviewAll})
		must(t, err)
		if _, err := s.Reply(ctx, r.dog, th.ID, "机密待审", 0); !errors.Is(err, forum.ErrHeld) {
			t.Fatalf("应该要先审：%v", err)
		}
		_, err = s.SetReviewSettings(ctx, r.boss, forum.ReviewSettings{Mode: forum.ReviewOff})
		must(t, err)
		payload := fmt.Sprintf(`{"thread":{"id":%d,"title":"机密新标题","url":"https://a.example/t/%d"}}`, th.ID, th.ID)
		_, err = s.QueueHook(ctx, []forum.HookTo{{ID: "h1", Max: 100}}, hook.Message{ID: "m1", Event: "post.created", JSON: []byte(payload), Text: "机密通知"})
		must(t, err)
		_, err = s.QueueHook(ctx, []forum.HookTo{{ID: "h1", Max: 100}}, hook.Message{ID: "m2", Event: "post.created", JSON: []byte(fmt.Sprintf(`{"url":"https://a.example/t/%d0"}`, th.ID)), Text: "别的帖子"})
		must(t, err)

		if _, _, err := s.Purge(ctx, r.dog, false, []int{th.ID}, nil); !errors.Is(err, forum.ErrForbidden) {
			t.Errorf("不是管理员也能彻底删除：%v", err)
		}
		if done, skipped := r.purge(false, []int{th.ID}); done != 0 || skipped != 1 {
			t.Errorf("没进回收站的不能彻底删除：删了 %d、跳过 %d", done, skipped)
		}
		r.bin(th.ID)
		coins := func() (out []int) {
			for _, u := range val[[]*ent.User](t)(s.DB().User.Query().Order(user.ByID()).All(ctx)) {
				out = append(out, u.Coins, u.Exp)
			}
			return append(out, val[int](t)(s.DB().CoinLog.Query().Count(ctx)), val[int](t)(s.DB().ExpLog.Query().Count(ctx)))
		}
		before := coins()
		if got := r.everywhere("机密"); len(got) < 15 {
			t.Fatalf("删之前应该到处都写着：%v", got)
		}
		if done, skipped := r.purge(false, []int{th.ID, th.ID}); done != 1 || skipped != 0 {
			t.Fatalf("删了 %d、跳过 %d", done, skipped)
		}
		if got := r.everywhere("机密"); len(got) > 0 {
			t.Errorf("彻底删除以后还写着：%v", got)
		}
		if after := coins(); !slices.Equal(before, after) {
			t.Errorf("经验和星砂不该动：%v → %v", before, after)
		}
		if len(r.files) != 0 {
			t.Errorf("附件没删掉：%v", r.files)
		}
		if n := val[int](t)(s.DB().HookJob.Query().Count(ctx)); n != 1 {
			t.Errorf("别的帖子的群通知也没了，剩 %d 条", n)
		}
		// 谁都看不到，恢复不了，也不能再删一遍。
		for _, u := range []*ent.User{nil, r.cat, r.boss} {
			if _, err := s.ThreadFor(ctx, th.ID, u); !errors.Is(err, forum.ErrNotFound) {
				t.Errorf("还看得到：%v", err)
			}
		}
		if _, err := s.RestoreThread(ctx, r.boss, th.ID); !errors.Is(err, forum.ErrNotFound) {
			t.Errorf("还能恢复主题：%v", err)
		}
		for _, id := range []int{op.ID, p2.ID, p3.ID, p4.ID, in.ID} {
			if _, _, err := s.RestorePost(ctx, r.boss, id); !errors.Is(err, forum.ErrNotFound) {
				t.Errorf("还能恢复楼层 %d：%v", id, err)
			}
		}
		if _, err := s.Comment(ctx, c.ID); !errors.Is(err, forum.ErrNotFound) {
			t.Errorf("评论还看得到：%v", err)
		}
		if done, skipped := r.purge(false, []int{th.ID}); done != 0 || skipped != 1 {
			t.Errorf("又删了一遍：%d、%d", done, skipped)
		}
		ts, _, err := s.FindThreads(ctx, r.boss, forum.PostFilter{Deleted: true})
		if must(t, err); len(ts) != 0 {
			t.Errorf("回收站里还有：%v", ts)
		}
		// 日志：谁在什么时候做了什么都在，只是不写标题和原文。
		l := val[*ent.ModLog](t)(s.DB().ModLog.Query().Where(modlog.ActionEQ(modlog.ActionThreadPurge)).Only(ctx))
		if l.ActorID != r.boss.ID || l.Subject != "" || l.Detail != "" || l.ThreadID == nil || *l.ThreadID != th.ID {
			t.Errorf("日志不对：%+v", l)
		}
		move := val[*ent.ModLog](t)(s.DB().ModLog.Query().Where(modlog.ActionEQ(modlog.ActionPostMove)).Only(ctx))
		if want := fmt.Sprintf("2 → (/t/%d)", th.ID); move.Subject != "另一个帖子" || !strings.HasSuffix(move.Detail, fmt.Sprintf("→ (/t/%d)", th.ID)) || !strings.Contains(move.Detail, "2") {
			t.Errorf("挪楼层的日志应该像 %q，得到 %q %q", want, move.Subject, move.Detail)
		}
		if n := val[int](t)(s.DB().ModLog.Query().Where(modlog.ActionEQ(modlog.ActionPostEdit)).Count(ctx)); n != 3 {
			t.Errorf("编辑的日志应该还有 3 条，得到 %d", n)
		}
		// 经验、星砂的流水还指着它们。
		if ok := val[bool](t)(s.DB().ExpLog.Query().Where(explog.PostID(p2.ID)).Exist(ctx)); !ok {
			t.Error("经验的流水没了")
		}
		if ok := val[bool](t)(s.DB().CoinLog.Query().Where(coinlog.PostID(op.ID), coinlog.ReasonEQ(coinlog.ReasonBet)).Exist(ctx)); !ok {
			t.Error("星砂的流水没了")
		}
		if n := val[int](t)(s.DB().Comment.Query().Where(comment.PostID(p2.ID), comment.DeletedAtNotNil()).Count(ctx)); n != 2 {
			t.Errorf("评论应该都算删掉了，得到 %d", n)
		}
	})
}

// 先藏起来、还没人处理的不能直接彻底删除。
func TestPurgeWaits(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		r := newPurgeRig(t, s)
		th := r.thread(r.cat, "先藏起来的", "内容")
		p := r.say(r.dog, r.thread(r.cat, "好好的", "内容"), "先藏起来的")
		must(t, s.DB().Thread.UpdateOneID(th.ID).SetDeletedAt(r.now).Exec(ctx))
		must(t, s.DB().Post.UpdateOneID(p.ID).SetDeletedAt(r.now).Exec(ctx))
		for _, x := range []struct {
			replies bool
			id      int
		}{{false, th.ID}, {true, p.ID}} {
			plan := val[*forum.PurgePlan](t)(s.PurgePlan(ctx, r.boss, x.replies, []int{x.id}))
			if len(plan.Items) != 0 || plan.Wait != 1 {
				t.Errorf("应该先等人处理：%+v", plan)
			}
			if done, skipped := r.purge(x.replies, []int{x.id}); done != 0 || skipped != 1 {
				t.Errorf("还没处理就删了：%d、%d", done, skipped)
			}
		}
	})
}

// 删一层楼：楼层号还连着，别的楼层不动；1 楼要跟着主题删。
func TestPurgePost(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		r := newPurgeRig(t, s)
		th := r.thread(r.cat, "快递到了", "看看")
		p2, p3 := r.say(r.dog, th, "机密面单"), r.say(r.cat, th, "三楼")
		_, err := s.AddComment(ctx, r.cat, p2.ID, "机密评论", 0)
		must(t, err)
		r.pass(time.Hour)
		_, err = s.EditPost(ctx, r.boss, p2.ID, "", "机密面单改")
		must(t, err)
		_, err = s.EditPost(ctx, r.boss, p3.ID, "", "三楼改")
		must(t, err)
		op := val[*ent.Post](t)(s.PostAt(ctx, th.ID, 1))
		if done, skipped := r.purge(true, []int{p2.ID, op.ID}); done != 0 || skipped != 2 {
			t.Errorf("没删的、1 楼都不能单独彻底删除：%d、%d", done, skipped)
		}
		_, _, err = s.DeletePost(ctx, r.boss, p2.ID, "有电话")
		must(t, err)
		plan := val[*forum.PurgePlan](t)(s.PurgePlan(ctx, r.boss, true, []int{p2.ID, p3.ID}))
		if len(plan.Items) != 1 || plan.Items[0].Post.ID != p2.ID {
			t.Errorf("应该只有二楼：%+v", plan.Items)
		}
		r.pass(time.Minute)
		if done, _ := r.purge(true, []int{p2.ID}); done != 1 {
			t.Fatalf("删了 %d", done)
		}
		if got := r.everywhere("机密"); len(got) > 0 {
			t.Errorf("还写着：%v", got)
		}
		ps := val[[]*ent.Post](t)(s.Posts(ctx, val[*ent.Thread](t)(s.Thread(ctx, th.ID)), 1))
		if len(ps) != 3 || ps[1].Floor != 2 || ps[1].PurgedAt == nil || !ps[1].PurgedAt.Equal(r.now) || ps[1].DeletedBy == nil || *ps[1].DeletedBy != r.boss.ID || ps[2].Body != "三楼改" {
			t.Errorf("楼层不对：%v", ps)
		}
		if _, _, err := s.RestorePost(ctx, r.boss, p2.ID); !errors.Is(err, forum.ErrNotFound) {
			t.Errorf("还能恢复：%v", err)
		}
		if got := val[*ent.Thread](t)(s.Thread(ctx, th.ID)); got.Title != "快递到了" || got.PurgedAt != nil {
			t.Errorf("主题不该动：%+v", got)
		}
		l := val[*ent.ModLog](t)(s.DB().ModLog.Query().Where(modlog.ActionEQ(modlog.ActionPostPurge)).Only(ctx))
		if l.Floor == nil || *l.Floor != 2 || l.Subject != "快递到了" || l.Detail != "" {
			t.Errorf("日志不对：%+v", l)
		}
		if n := val[int](t)(s.DB().ModLog.Query().Where(modlog.ActionEQ(modlog.ActionPostEdit), modlog.Detail("三楼")).Count(ctx)); n != 1 {
			t.Error("别的楼层的日志也清了")
		}
		rs, _, err := s.FindReplies(ctx, r.boss, forum.PostFilter{Deleted: true})
		if must(t, err); len(rs) != 0 {
			t.Errorf("回收站里还有：%v", rs)
		}
	})
}

// 图：只有这里用的删掉，别处用着的留下；勾了的都删，别处由它做的小图也删。
func TestPurgePics(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		r := newPurgeRig(t, s)
		tile := func(n int) string {
			u := fmt.Sprintf("/uploads/2026/12/%032x.webp", 0xdd0000+n)
			r.files[strings.TrimPrefix(u, "/uploads/")] = true
			return u
		}
		mine, cat, dm, face, edited := r.put(r.dog), r.put(r.dog), r.put(r.dog), r.put(r.dog), r.put(r.dog)
		twice := "/uploads/2027/01/" + strings.TrimPrefix(mine, "/uploads/2026/12/") // 换个月份又传了一次
		_, err := s.RecordUpload(ctx, r.dog, forum.UploadInfo{Key: strings.TrimPrefix(twice, "/uploads/"), Hash: hashOf(mine), URL: twice, Size: 1})
		must(t, err)
		r.files[strings.TrimPrefix(twice, "/uploads/")] = true
		th := r.thread(r.dog, "广告", "![]("+mine+") ![]("+cat+") ![](https://other.example/uploads/2026/12/"+strings.Repeat("e", 32)+".jpg)")
		p := r.say(r.dog, th, "![]("+dm+") ![]("+face+") ![]("+edited+")")
		r.pass(time.Hour)
		_, err = s.EditPost(ctx, r.dog, p.ID, "", "![]("+dm+") ![]("+face+")") // 换下来的在旧版本里
		must(t, err)
		same := r.thread(r.cat, "我的猫", "![]("+cat+")")
		_, _, err = s.SendMessage(ctx, r.dog, r.cat, "![]("+dm+")")
		must(t, err)
		must(t, s.SetAvatar(ctx, r.boss, r.boss.ID, face))
		thumb, thumb2, big := tile(1), tile(2), tile(3)
		_, err = s.SetImageThumb(ctx, th.ID, mine, thumb)
		must(t, err)
		_, err = s.SetImageThumb(ctx, same.ID, cat, thumb2)
		must(t, err)
		pp := val[*ent.Pic](t)(s.DB().Pic.Query().Where(pic.ThreadID(same.ID)).Only(ctx))
		must(t, s.DB().Pic.UpdateOneID(pp.ID).SetState(1).SetThumb(thumb2).SetBig(big).SetHash("aa").Exec(ctx))
		r.bin(th.ID)

		plan := val[*forum.PurgePlan](t)(s.PurgePlan(ctx, r.boss, false, []int{th.ID}))
		got := map[string]string{}
		for _, x := range plan.Pics {
			var uses []string
			for _, u := range x.Uses {
				uses = append(uses, u.Kind)
				if u.Thread != nil {
					uses = append(uses, fmt.Sprint(u.Thread.Title, u.Floor))
				}
			}
			got[x.Hash] = strings.Join(uses, " ")
			if x.Fixed() != (x.Hash == hashOf(face)) {
				t.Errorf("%s：Fixed 是 %v", x.URL, x.Fixed())
			}
		}
		want := map[string]string{hashOf(mine): "", hashOf(cat): "post 我的猫1", hashOf(dm): "dm", hashOf(face): "user", hashOf(edited): ""}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("图不对：\n%v\n%v", got, want)
		}
		if plan.Items[0].Pics != 5 {
			t.Errorf("应该有 5 张图，得到 %d", plan.Items[0].Pics)
		}
		if n := val[map[int]int](t)(s.PicCounts(ctx, false, []int{th.ID})); n[th.ID] != 5 {
			t.Errorf("回收站里写着 %d 张图", n[th.ID]) // 别的网站的那张长得一样，这里不细分；换下来的不算
		}

		// 第一遍：一张勾了的头像（删不得）、对象存储连不上。
		r.bad = strings.TrimPrefix(mine, "/uploads/")
		done, _, err := s.Purge(ctx, r.boss, false, []int{th.ID}, []string{hashOf(face), hashOf(cat)})
		if must(t, err); done != 1 {
			t.Fatal("没删成")
		}
		r.sweep()
		if n := val[int](t)(s.PurgeLeft(ctx)); n != 1 {
			t.Errorf("应该还有 1 张没删掉，得到 %d", n)
		}
		for u, keep := range map[string]bool{mine: true, cat: false, dm: true, face: true, edited: false, thumb: false, thumb2: false, big: false} {
			if r.has(u) != keep {
				t.Errorf("%s：还在是 %v，应该是 %v", u, r.has(u), keep)
			}
		}
		for u, gone := range map[string]bool{mine: true, cat: true, dm: false, face: false, edited: true} { // 要删还没删掉的也不给看
			if ok := val[bool](t)(s.PicPurged(ctx, strings.TrimPrefix(u, "/uploads/"))); ok != gone {
				t.Errorf("%s：算不算删掉了是 %v", u, ok)
			}
		}
		now := val[*ent.Thread](t)(s.Thread(ctx, same.ID))
		if now.ImageThumb != "" || now.ImageTodo != 0 || !strings.Contains(val[*ent.Post](t)(s.PostAt(ctx, same.ID, 1)).Body, cat) {
			t.Errorf("别处的小图应该没了，正文不动：%+v", now)
		}
		if x := val[*ent.Pic](t)(s.DB().Pic.Get(ctx, pp.ID)); x.State != 2 || x.Thumb+x.Big+x.Hash != "" {
			t.Errorf("星图里的小图应该没了：%+v", x)
		}
		// 没到时候不试，连上了就删掉。
		r.bad = ""
		must(t, s.SweepPurged(ctx, false, r.remove))
		if !r.has(mine) {
			t.Error("没到再试的时候")
		}
		r.pass(2 * time.Minute)
		must(t, s.SweepPurged(ctx, false, r.remove))
		if n := val[int](t)(s.PurgeLeft(ctx)); r.has(mine) || r.has(twice) || n != 0 {
			t.Errorf("还没删掉：%v，剩 %d", r.files, n)
		}
		if n := val[int](t)(s.DB().Upload.Query().Where(upload.HashIn(hashOf(mine), hashOf(cat), hashOf(edited))).Count(ctx)); n != 0 {
			t.Errorf("上传记录还有 %d 条", n)
		}
		if n := val[int](t)(s.DB().Upload.Query().Where(upload.HashIn(hashOf(dm), hashOf(face))).Count(ctx)); n != 2 {
			t.Errorf("留着的图的上传记录剩 %d 条", n)
		}

		// 同一张图又传上来，算新的。
		must(t, s.KeepPic(ctx, hashOf(cat)))
		if ok := val[bool](t)(s.PicPurged(ctx, strings.TrimPrefix(cat, "/uploads/"))); ok {
			t.Error("又传上来的还说删掉了")
		}
	})
}

func hashOf(url string) string {
	name := url[strings.LastIndex(url, "/")+1:]
	return name[:strings.Index(name, ".")]
}

// 两个要删的帖子用着同一张图：一起删，图也没了。只删一个，图还在；再删另一个，图才没。
func TestPurgeShared(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		r := newPurgeRig(t, s)
		a, b := r.put(r.dog), r.put(r.dog)
		t1, t2 := r.thread(r.dog, "第一个", "![]("+a+") ![]("+b+")"), r.thread(r.cat, "第二个", "![]("+a+")")
		t3 := r.thread(r.cat, "第三个", "![]("+b+")")
		r.bin(t1.ID, t2.ID, t3.ID)
		if done, _ := r.purge(false, []int{t1.ID, t2.ID}); done != 2 || r.has(a) || !r.has(b) {
			t.Errorf("删了 %d 个，剩下 %v", done, r.files)
		}
		if r.purge(false, []int{t3.ID}); r.has(b) {
			t.Error("最后一个用它的也删了，图还在")
		}
	})
}

// 删掉了的文件又冒出来（搬家时先拷过去了、放回旧的图片目录）要再删一次；同样的附件有人又传了，就是新的。
func TestPurgeStray(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		r := newPurgeRig(t, s)
		zip := "2026/12/" + strings.Repeat("c", 32) + ".zip"
		file := func() string {
			r.files[zip] = true
			return "[x](" + forum.FileURL(val[*ent.Attachment](t)(s.RecordFile(ctx, r.cat, zip, "x.zip", 10))) + ")"
		}
		stray := func() { t.Helper(); must(t, s.EachGone(ctx, r.remove)) }
		img := r.put(r.dog)
		key := strings.TrimPrefix(img, "/uploads/")
		a := r.thread(r.cat, "带附件的", file()+" ![]("+img+")")
		r.bin(a.ID)
		if r.purge(false, []int{a.ID}); len(r.files) != 0 {
			t.Fatalf("没删掉：%v", r.files)
		}
		r.files[zip], r.files[key] = true, true
		if stray(); len(r.files) != 0 {
			t.Fatalf("又冒出来的没删掉：%v", r.files)
		}
		b := r.thread(r.cat, "又传了一次", file())
		if stray(); !r.files[zip] {
			t.Fatal("别人又传上来的附件也删了")
		}
		r.bin(b.ID)
		if r.purge(false, []int{b.ID}); r.files[zip] {
			t.Fatal("第二次彻底删除，附件没删掉")
		}
	})
}

// 楼层很多的主题：变更日志一行一条，不能超过一句 SQL 放得下的数。
func TestPurgeBig(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		r := newPurgeRig(t, s)
		th := r.thread(r.cat, "高楼", "一楼")
		var ps []*ent.PostCreate
		for i := range 2600 {
			ps = append(ps, s.DB().Post.Create().SetThreadID(th.ID).SetAuthorID(r.dog.ID).SetFloor(i+2).SetBody("机密").SetBodyHTML("<p>机密</p>"))
		}
		for in := range slices.Chunk(ps, 500) {
			must(t, s.DB().Post.CreateBulk(in...).Exec(ctx))
		}
		r.bin(th.ID)
		if done, _ := r.purge(false, []int{th.ID}); done != 1 {
			t.Fatal("没删成")
		}
		if n := val[int](t)(s.DB().Post.Query().Where(post.HasThreadWith(thread.ID(th.ID)), post.PurgedAtNotNil(), post.Body("-"), post.DeletedAtNotNil()).Count(ctx)); n != 2601 {
			t.Errorf("只清了 %d 层", n)
		}
		if n := val[int](t)(s.DB().PurgedFile.Query().Where(purgedfile.StateLT(2)).Count(ctx)); n != 0 {
			t.Errorf("没有图，不该有要删的：%d", n)
		}
	})
}
