package forum

import (
	"context"
	"math/rand/v2"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/thread"
)

// randomPool 是随机挑主题时一次取多少个候选：主题不比这个多时，每个被挑中的机会一样。
const randomPool = 50

// RandomThread 随机挑一个 viewer（0 是游客）能看的主题，返回它的 ID；一个也没有时返回 0。
// hide 是 viewer 屏蔽的人，他们实名发的不挑，和主题列表一样（见 ListOptions.Hide）。
//
// 主题多的论坛不数总数，也不按"第几个"去翻（要把前面的都走一遍）：在编号里随便落一个点，
// 从这里往后取 randomPool 个，不够就从头补，再从里面挑一个。
func (s *Service) RandomThread(ctx context.Context, viewer int, hide []int) (int, error) {
	hidden, err := s.hiddenFrom(ctx, viewer)
	if err != nil {
		return 0, err
	}
	seen := func() *ent.ThreadQuery {
		q := s.db.Thread.Query().Where(append(outside(hidden), thread.DeletedAtIsNil())...)
		if len(hide) > 0 {
			q = q.Where(thread.Not(thread.And(thread.Anonymous(false), thread.AuthorIDIn(hide...))))
		}
		return q
	}
	last, err := seen().Order(thread.ByID(entsql.OrderDesc())).FirstID(ctx)
	if ent.IsNotFound(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	from := 1 + rand.IntN(last)
	ids, err := seen().Where(thread.IDGTE(from)).Order(thread.ByID()).Limit(randomPool).IDs(ctx)
	if err != nil {
		return 0, err
	}
	if n := randomPool - len(ids); n > 0 {
		more, err := seen().Where(thread.IDLT(from)).Order(thread.ByID()).Limit(n).IDs(ctx)
		if err != nil {
			return 0, err
		}
		ids = append(ids, more...)
	}
	if len(ids) == 0 { // 刚好在这一会儿都删了
		return 0, nil
	}
	return ids[rand.IntN(len(ids))], nil
}
