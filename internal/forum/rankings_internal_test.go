package forum

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
)

// 一段时间里有几万个主题有人回、几万层楼有人点回应时，排行榜照样能算。
// 以前是把编号都读出来再一次 IN 进去查，超过数据库一条语句的参数上限（SQLite 32766 个，PostgreSQL 65535 个）就报错。
func TestRankingsHuge(t *testing.T) {
	const n = 33000
	ctx := context.Background()
	client, err := db.Open("sqlite", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := db.Migrate(ctx, client); err != nil {
		t.Fatal(err)
	}
	s := New(client, "sqlite")
	now := time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC)
	s.Loc, s.Now = time.UTC, func() time.Time { return now }
	mk := func(name string) *ent.User {
		return client.User.Create().SetUsername(name).SetUsernameKey(name).SetEmail(name + "@example.com").SetPasswordHash("x").SaveX(ctx)
	}
	a, b, c := mk("alice"), mk("bob"), mk("carol")
	board := client.Board.Create().SetSlug("x").SetName("x").SaveX(ctx)

	// 每个主题两层楼，alice 发的；bob 给每层回复点一个赞。
	batch := func(fn func(from, to int)) {
		for i := 0; i < n; i += 500 {
			fn(i, min(i+500, n))
		}
	}
	replies := make([]int, 0, n)
	threads := make([]int, 0, n)
	batch(func(from, to int) {
		var ts []*ent.ThreadCreate
		for i := from; i < to; i++ {
			ts = append(ts, client.Thread.Create().SetBoardID(board.ID).SetAuthorID(a.ID).SetTitle("t").SetReplyCount(1).
				SetCreatedAt(now).SetLastPostAt(now.Add(-time.Duration(i)*time.Second)))
		}
		var ps []*ent.PostCreate
		for _, th := range client.Thread.CreateBulk(ts...).SaveX(ctx) {
			threads = append(threads, th.ID)
			ps = append(ps, client.Post.Create().SetThreadID(th.ID).SetAuthorID(a.ID).SetFloor(2).SetBody("x").SetBodyHTML("x").SetCreatedAt(now))
		}
		var rs []*ent.ReactionCreate
		for _, p := range client.Post.CreateBulk(ps...).SaveX(ctx) {
			replies = append(replies, p.ID)
			rs = append(rs, client.Reaction.Create().SetPostID(p.ID).SetUserID(b.ID).SetEmoji("👍").SetCreatedAt(now))
		}
		client.Reaction.CreateBulk(rs...).SaveX(ctx)
	})
	// 第 12345 个主题多一条回复，它的 2 楼多一个赞（carol 的；alice 点自己的不算）。
	client.Post.Create().SetThreadID(threads[12345]).SetAuthorID(b.ID).SetFloor(3).SetBody("x").SetBodyHTML("x").SetCreatedAt(now).ExecX(ctx)
	client.Reaction.Create().SetPostID(replies[12345]).SetUserID(c.ID).SetEmoji("👍").SetCreatedAt(now).ExecX(ctx)
	client.Reaction.Create().SetPostID(replies[1]).SetUserID(a.ID).SetEmoji("👍").SetCreatedAt(now).ExecX(ctx)

	r, err := s.Rankings(ctx, PeriodMonth)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Hot) != RankHot || r.Hot[0].Thread.ID != threads[12345] || r.Hot[0].Replies != 2 || r.Hot[1].Thread.ID != threads[0] {
		t.Fatalf("热帖不对：%+v", r.Hot)
	}
	if len(r.Best) != RankBest || r.Best[0].Post.ID != replies[12345] || r.Best[0].Reactions != 2 ||
		r.Best[1].Post.ID != replies[0] || r.Best[2].Reactions != 1 || r.Best[0].Post.Edges.Thread == nil || r.Best[0].Post.Edges.Author == nil {
		t.Fatalf("最佳楼层不对：%+v", r.Best)
	}
}
