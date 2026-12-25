package forum

import (
	"context"
	"database/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
)

// Stats 是管理页和首页的社区数字，不算已删除的主题和楼层，也不算注销了的人。
// 谁看都是同一份：登录才能看的、会员版块算进去，只有版主能看的版块不算（别人看不到那里有多少帖子）。
type Stats struct {
	Users, Threads, Posts int
}

func (s *Service) Stats(ctx context.Context) (Stats, error) {
	var st Stats
	bs, err := s.restrictedBoards(ctx)
	if err != nil {
		return st, err
	}
	var hidden []int
	for _, b := range bs {
		if b.ViewAccess != board.ViewAccessMembers && !IsVIPBoard(b) {
			hidden = append(hidden, b.ID)
		}
	}
	live := append(outside(hidden), thread.DeletedAtIsNil())
	if st.Users, err = s.db.User.Query().Where(user.DeletedAtIsNil(), user.Bot(false)).Count(ctx); err != nil {
		return st, err
	}
	// 楼层不一层层数：三千万层楼要数十几秒，版主删一个帖子又要重来。楼层号连着、删掉的也占着号，
	// 所以一个主题有"回复数 + 1"层，加起来再减去删掉的（删掉的有单独的索引，很少）。
	var sum []struct {
		Threads int           `json:"threads"`
		Replies sql.NullInt64 `json:"replies"` // 一个主题都没有时是空的
	}
	if err = s.db.Thread.Query().Where(live...).
		Aggregate(ent.As(ent.Count(), "threads"), ent.As(ent.Sum(thread.FieldReplyCount), "replies")).Scan(ctx, &sum); err != nil {
		return st, err
	}
	gone, err := s.db.Post.Query().Where(post.DeletedAtNotNil(), post.HasThreadWith(live...)).Count(ctx)
	if err != nil {
		return st, err
	}
	for _, x := range sum {
		st.Threads, st.Posts = x.Threads, x.Threads+int(x.Replies.Int64)-gone
	}
	return st, nil
}

// Ping 检查数据库是否可用（健康检查用）。
func (s *Service) Ping(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, "SELECT 1")
	return err
}
