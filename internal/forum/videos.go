package forum

import (
	"context"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/thread"
)

// CoverTodo 返回还没抓过封面的视频帖（video_cover_for 和 video_url 对不上），新发的在前，最多 limit 个。
// 删掉的主题不管。
func (s *Service) CoverTodo(ctx context.Context, limit int) ([]*ent.Thread, error) {
	return s.db.Thread.Query().
		Where(
			thread.VideoURLNEQ(""),
			thread.DeletedAtIsNil(),
			func(sel *entsql.Selector) {
				sel.Where(entsql.ColumnsNEQ(sel.C(thread.FieldVideoURL), sel.C(thread.FieldVideoCoverFor)))
			},
		).
		Order(ent.Desc(thread.FieldID)).
		Limit(limit).
		All(ctx)
}

// VideoCover 是抓封面的结果。Cover 和 Thumb 为空表示确定拿不到封面，以后不再抓。
type VideoCover struct {
	Cover, Thumb  string
	Duration      int
	Title, Author string // 视频标题和上传的人，不知道时为空
}

// SetVideoCover 记下主题 threadID 的封面。videoURL 是开始抓的时候主题的视频地址：
// 抓的途中 1 楼换了视频（或者删了视频）就不记，返回 false，新视频另外有人去抓。
func (s *Service) SetVideoCover(ctx context.Context, threadID int, videoURL string, c VideoCover) (bool, error) {
	if videoURL == "" {
		return false, nil
	}
	n := 0
	err := s.tx(ctx, func(tx *ent.Tx) (err error) {
		n, err = tx.Thread.Update().
			Where(thread.ID(threadID), thread.VideoURL(videoURL)).
			SetVideoCover(c.Cover).SetVideoThumb(c.Thumb).SetVideoDuration(max(c.Duration, 0)).
			SetVideoTitle(clip(c.Title, 600)).SetVideoAuthor(clip(c.Author, 200)).
			SetVideoCoverFor(videoURL).
			Modify(sameUpdatedAt).
			Save(ctx)
		return err
	})
	return err == nil && n > 0, err
}
