package forum

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/thread"
)

// 搜索引擎和订阅要用的查询：站点地图列出所有没删的主题，Atom 订阅取最新的主题和回复。
// 这些都是给游客（搜索引擎、阅读器）看的，删掉的主题和楼层一律不出现。

// SitemapChunkSize 是站点地图里一段放多少个主题 ID：第 k 段（从 1 数）是 ID 在
// ((k-1)×SitemapChunkSize, k×SitemapChunkSize] 里的主题。按 ID 分段，一个主题一直在同一段里，
// 搜索引擎看到的每段内容比较稳定。协议规定一个文件最多 5 万个地址。
const SitemapChunkSize = 20000

// SitemapChunks 返回有主题的段号（从 1 数，从小到大）。
func (s *Service) SitemapChunks(ctx context.Context) ([]int, error) {
	hidden, err := s.hiddenFrom(ctx, 0)
	if err != nil {
		return nil, err
	}
	cond := ""
	for _, id := range hidden {
		cond += " AND board_id <> " + strconv.Itoa(id)
	}
	q := "SELECT DISTINCT (id - 1) / " + strconv.Itoa(SitemapChunkSize) + " AS k FROM " + thread.Table +
		" WHERE deleted_at IS NULL" + cond + " ORDER BY k"
	rs, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []int
	for rs.Next() {
		var k int
		if err := rs.Scan(&k); err != nil {
			return nil, err
		}
		out = append(out, k+1)
	}
	return out, rs.Err()
}

// SitemapEntry 是站点地图里的一个主题。
type SitemapEntry struct {
	ID      int
	Updated time.Time // 最后有人回复（或者发帖）的时间
}

// SitemapThreads 返回第 chunk 段里没删的主题，按 ID 从小到大。
func (s *Service) SitemapThreads(ctx context.Context, chunk int) ([]SitemapEntry, error) {
	if chunk < 1 {
		return nil, nil
	}
	hidden, err := s.hiddenFrom(ctx, 0)
	if err != nil {
		return nil, err
	}
	lo := (chunk - 1) * SitemapChunkSize
	ts, err := s.db.Thread.Query().
		Where(append(outside(hidden), thread.DeletedAtIsNil(), thread.IDGT(lo), thread.IDLTE(lo+SitemapChunkSize))...).
		Order(thread.ByID()).
		Select(thread.FieldID, thread.FieldLastPostAt, thread.FieldRepliedAt).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]SitemapEntry, len(ts))
	for i, t := range ts {
		out[i] = SitemapEntry{ID: t.ID, Updated: LastReplyAt(t)}
	}
	return out, nil
}

// FeedLimit 是一个订阅里最多放几条。
const FeedLimit = 20

// pinnedIs 只要置顶的，或者只要没置顶的。thread.Pinned 写出来是 NOT pinned，SQLite 用不上索引，要写成等于。
func pinnedIs(on bool) predicate.Thread {
	return func(s *entsql.Selector) {
		s.Where(entsql.P(func(b *entsql.Builder) {
			b.Ident(s.C(thread.FieldPinned)).WriteString(" = " + strings.ToUpper(strconv.FormatBool(on)))
		}))
	}
}

// FeedThreads 返回最新发的 FeedLimit 个主题（不管置顶），带上版块、作者和 1 楼。boardID 为 0 时是全站。
// 不是谁都能看的版块不进订阅。1 楼被删了的主题照样列出（标题还在），只是没有正文。
func (s *Service) FeedThreads(ctx context.Context, boardID int) ([]*ent.Thread, map[int]*ent.Post, error) {
	hidden, err := s.hiddenFrom(ctx, 0)
	if err != nil {
		return nil, nil, err
	}
	newest := func(where ...predicate.Thread) ([]*ent.Thread, error) {
		return s.db.Thread.Query().Where(append(outside(hidden), thread.DeletedAtIsNil())...).Where(where...).WithBoard().WithAuthor().
			Order(thread.ByCreatedAt(entsql.OrderDesc()), thread.ByID(entsql.OrderDesc())).Limit(FeedLimit).All(ctx)
	}
	var ts []*ent.Thread
	if boardID == 0 {
		ts, err = newest()
	} else {
		// 版块的索引里置顶的和没置顶的是分开的，各取一段再合起来。一起取的话 SQLite 要把整个版块排一遍。
		for _, pinned := range []bool{true, false} {
			var part []*ent.Thread
			if part, err = newest(thread.BoardID(boardID), pinnedIs(pinned)); err != nil {
				break
			}
			ts = append(ts, part...)
		}
		slices.SortFunc(ts, func(a, b *ent.Thread) int {
			return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), cmp.Compare(b.ID, a.ID))
		})
		ts = ts[:min(len(ts), FeedLimit)]
	}
	if err != nil || len(ts) == 0 {
		return nil, nil, err
	}
	ids := make([]int, len(ts))
	for i, t := range ts {
		ids[i] = t.ID
	}
	ps, err := s.db.Post.Query().Where(post.ThreadIDIn(ids...), post.Floor(1), post.DeletedAtIsNil()).All(ctx)
	if err != nil {
		return nil, nil, err
	}
	first := make(map[int]*ent.Post, len(ps))
	for _, p := range ps {
		first[p.ThreadID] = p
	}
	return ts, first, nil
}

// FeedPosts 返回主题里最新的 FeedLimit 层没删的楼（新的在前），带上作者。
func (s *Service) FeedPosts(ctx context.Context, threadID int) ([]*ent.Post, error) {
	return s.db.Post.Query().
		Where(post.ThreadID(threadID), post.DeletedAtIsNil()).
		WithAuthor().
		Order(post.ByFloor(entsql.OrderDesc())).
		Limit(FeedLimit).
		All(ctx)
}
