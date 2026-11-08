package forum

import (
	"context"

	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
)

// Stats 是管理页和首页的社区数字，不算已删除的主题和楼层，也不算注销了的人。
type Stats struct {
	Users, Threads, Posts int
}

func (s *Service) Stats(ctx context.Context) (Stats, error) {
	var st Stats
	var err error
	if st.Users, err = s.db.User.Query().Where(user.DeletedAtIsNil()).Count(ctx); err != nil {
		return st, err
	}
	if st.Threads, err = s.db.Thread.Query().Where(thread.DeletedAtIsNil()).Count(ctx); err != nil {
		return st, err
	}
	st.Posts, err = s.db.Post.Query().Where(post.DeletedAtIsNil(), post.HasThreadWith(thread.DeletedAtIsNil())).Count(ctx)
	return st, err
}

// Ping 检查数据库是否可用（健康检查用）。
func (s *Service) Ping(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, "SELECT 1")
	return err
}
