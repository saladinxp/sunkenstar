package forum

import (
	"context"
	"slices"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/thread"
)

// ---- 接着看 ----
//
// 看完一个帖子，底下推荐几个别的：先是同一个版块里还没打开过的，再是别的版块的，然后是看过、又有新回复的。
// 看完了又没有新回复的不推荐。候选是最热的几十个，对谁都一样，网页那边存着用；每个人看过哪些再单独查。

const (
	// MoreMax 是最多推荐几个。
	MoreMax = 5
	// moreFrom 是每边从最热的多少个里挑。
	moreFrom = 40
)

// MoreFrom 是"接着看"的候选：一个版块里最热的几十个主题，置顶的不算（公告、版规不用每次都推荐）。
// boardID 是 0 时是所有谁都能看的版块里最热的。带着版块。
func (s *Service) MoreFrom(ctx context.Context, boardID int) ([]*ent.Thread, error) {
	// 写成 pinned = false：Ent 自带的写成 NOT pinned，SQLite 用不上"版块、置顶、热度"那个索引，会把整个版块取出来排。
	loose := func(q *entsql.Selector) {
		q.Where(entsql.P(func(b *entsql.Builder) { b.Ident(q.C(thread.FieldPinned)).WriteString(" = ").Arg(false) }))
	}
	q := s.db.Thread.Query().Where(thread.DeletedAtIsNil(), loose)
	if boardID != 0 {
		q = q.Where(thread.BoardID(boardID))
	} else {
		hidden, err := s.hiddenFrom(ctx, 0)
		if err != nil {
			return nil, err
		}
		q = q.Where(outside(hidden)...)
	}
	return q.WithBoard().
		Order(thread.ByHotScore(entsql.OrderDesc()), thread.ByID(entsql.OrderDesc())).
		Limit(moreFrom).
		All(ctx)
}

// More 从候选里给看完 t 的人挑几个：here 是同一个版块的，all 是所有版块的。游客的 u 是 nil。
func (s *Service) More(ctx context.Context, u *ent.User, t *ent.Thread, here, all []*ent.Thread) ([]*ent.Thread, *ReadState, error) {
	pool := slices.Concat(here, all)
	seen := map[int]bool{t.ID: true}
	pool = slices.DeleteFunc(pool, func(x *ent.Thread) bool {
		if seen[x.ID] {
			return true
		}
		seen[x.ID] = true
		return u != nil && x.AuthorID == u.ID // 自己发的不用推荐给自己
	})
	if len(pool) == 0 {
		return nil, nil, nil
	}
	if u == nil {
		return pool[:min(len(pool), MoreMax)], nil, nil
	}
	blocked, err := s.BlockedIDs(ctx, u.ID)
	if err != nil {
		return nil, nil, err
	}
	reads, err := s.ReadsOf(ctx, u, pool...)
	if err != nil {
		return nil, nil, err
	}
	var fresh, again []*ent.Thread
	for _, x := range pool {
		switch {
		case !x.Anonymous && slices.Contains(blocked, x.AuthorID):
		case reads.At(x) == 0:
			fresh = append(fresh, x)
		case reads.Unread(x) > 0:
			again = append(again, x)
		}
	}
	out := append(fresh, again...)
	return out[:min(len(out), MoreMax)], reads, nil
}
