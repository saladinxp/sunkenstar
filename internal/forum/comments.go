package forum

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/attachment"
	"sunkenstar/internal/ent/comment"
	"sunkenstar/internal/ent/explog"
	"sunkenstar/internal/ent/heldpost"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/markdown"
)

// 楼中楼：挂在某一层楼下面的一行短评论。
//
// 规则：
//   - 能回帖的人才能评论（没被禁言、验证过邮箱、主题没删除没锁定，锁定时版主除外），已删除的楼层不能评论；
//   - 只有一行、最多 CommentMaxRunes 个字，只认行内格式、链接和 @，不能编辑；
//   - 作者和版主能删除，版主删别人的写管理日志；删掉的评论不再显示；
//   - 通知：楼层的作者（评论了你的楼层）、被回复的人（回复了你的评论）、被 @ 的人（在评论里提到了你）。
//     一层楼对一个人只留一条通知，有新评论时更新成最新的一条、重新算未读，免得热闹的楼层刷满通知页。

const (
	CommentMaxRunes = 500
	CommentsPreview = 3  // 楼层下面先显示几条
	CommentsPerPage = 20 // 展开以后每页几条
)

// CommentPages 返回 total 条评论分几页。
func CommentPages(total int) int { return max(1, (total+CommentsPerPage-1)/CommentsPerPage) }

// CanDeleteComment 表示 u 能删主题 t 里的这条评论：作者本人或者管得了这个版块的版主。
func CanDeleteComment(u *ent.User, t *ent.Thread, c *ent.Comment) bool {
	return u != nil && c.DeletedAt == nil && (c.AuthorID == u.ID || CanModerateThread(u, t))
}

// CommentCounts 返回这些楼层各有几条评论，没有的不在里面。
func (s *Service) CommentCounts(ctx context.Context, postIDs []int) (map[int]int, error) {
	counts := map[int]int{}
	if len(postIDs) == 0 {
		return counts, nil
	}
	var rows []struct {
		PostID int `json:"post_id"`
		Count  int `json:"count"`
	}
	if err := s.db.Comment.Query().
		Where(comment.PostIDIn(postIDs...), comment.DeletedAtIsNil()).
		GroupBy(comment.FieldPostID).
		Aggregate(ent.Count()).
		Scan(ctx, &rows); err != nil {
		return nil, err
	}
	for _, r := range rows {
		counts[r.PostID] = r.Count
	}
	return counts, nil
}

// CommentPreviews 返回这些楼层各自最早的 CommentsPreview 条评论（带作者和被回复的人），以及每层的评论总数。
func (s *Service) CommentPreviews(ctx context.Context, postIDs []int) (map[int][]*ent.Comment, map[int]int, error) {
	counts, err := s.CommentCounts(ctx, postIDs)
	if err != nil || len(counts) == 0 {
		return nil, counts, err
	}
	busy := slices.Sorted(maps.Keys(counts))
	// 每层楼取前几条用窗口函数，一条查询拿完（PostgreSQL 和 SQLite 3.25 以后都支持）。
	ph := make([]string, len(busy))
	args := make([]any, len(busy))
	for i, id := range busy {
		ph[i] = "?"
		if s.dialect == "postgres" {
			ph[i] = "$" + strconv.Itoa(i+1)
		}
		args[i] = id
	}
	q := "SELECT id FROM (SELECT id, ROW_NUMBER() OVER (PARTITION BY post_id ORDER BY id) AS rn FROM " + comment.Table +
		" WHERE deleted_at IS NULL AND post_id IN (" + strings.Join(ph, ", ") + ")) t WHERE rn <= " + strconv.Itoa(CommentsPreview)
	rs, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rs.Close()
	var ids []int
	for rs.Next() {
		var id int
		if err := rs.Scan(&id); err != nil {
			return nil, nil, err
		}
		ids = append(ids, id)
	}
	if err := rs.Err(); err != nil {
		return nil, nil, err
	}
	cs, err := s.db.Comment.Query().
		Where(comment.IDIn(ids...)).
		WithAuthor().WithReplyToUser().
		Order(comment.ByID()).
		All(ctx)
	if err != nil {
		return nil, nil, err
	}
	out := map[int][]*ent.Comment{}
	for _, c := range cs {
		out[c.PostID] = append(out[c.PostID], c)
	}
	return out, counts, nil
}

// Comments 返回一层楼的第 page 页评论（最早的在前）和评论总数。page 超出范围时取最后一页。
func (s *Service) Comments(ctx context.Context, postID, page int) ([]*ent.Comment, int, int, error) {
	total, err := s.db.Comment.Query().Where(comment.PostID(postID), comment.DeletedAtIsNil()).Count(ctx)
	if err != nil {
		return nil, 0, 0, err
	}
	page = min(max(page, 1), CommentPages(total))
	cs, err := s.db.Comment.Query().
		Where(comment.PostID(postID), comment.DeletedAtIsNil()).
		WithAuthor().WithReplyToUser().
		Order(comment.ByID()).
		Offset((page - 1) * CommentsPerPage).
		Limit(CommentsPerPage).
		All(ctx)
	return cs, total, page, err
}

// CommentPage 返回评论在它那层楼的第几页（展开以后）。
func (s *Service) CommentPage(ctx context.Context, c *ent.Comment) (int, error) {
	n, err := s.db.Comment.Query().
		Where(comment.PostID(c.PostID), comment.DeletedAtIsNil(), comment.IDLT(c.ID)).
		Count(ctx)
	return n/CommentsPerPage + 1, err
}

// Comment 返回一条没删除的评论，带着作者、回复的是谁、它的楼层和主题（主题已删除时也当作没有）。
// 不管谁看得到，要给人看的先用 PostFor 看看那层楼。
func (s *Service) Comment(ctx context.Context, id int) (*ent.Comment, error) {
	c, err := s.db.Comment.Query().
		Where(comment.ID(id), comment.DeletedAtIsNil()).
		WithPost(func(q *ent.PostQuery) { q.WithThread() }).
		WithAuthor().WithReplyToUser().
		Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if p := c.Edges.Post; p.DeletedAt != nil || p.Edges.Thread.DeletedAt != nil {
		return nil, ErrNotFound
	}
	return c, nil
}

// normalizeComment 把评论压成一行：换行和连续的空白都换成一个空格。
func normalizeComment(s string) string { return strings.Join(strings.Fields(s), " ") }

// AddComment 在第 postID 层楼下面发一条评论。replyTo 是回复的那条评论的 ID（同一层楼的），0 表示不回复谁。
// 要先审后发时（见 review.go）存进待审核，返回 *HeldError（errors.Is(err, ErrHeld)）。
func (s *Service) AddComment(ctx context.Context, author *ent.User, postID int, body string, replyTo int) (*ent.Comment, error) {
	return s.addComment(ctx, author, postID, body, replyTo, nil)
}

// addComment 是发评论和审核通过共用的部分，返回的评论带着它的楼层。ap 不为空时是版主在通过一条待审核的楼中楼。
func (s *Service) addComment(ctx context.Context, author *ent.User, postID int, body string, replyTo int, ap *approval) (*ent.Comment, error) {
	if err := s.CheckWrite(author); err != nil {
		return nil, err
	}
	body = normalizeComment(body)
	switch n := utf8.RuneCountInString(body); {
	case n == 0:
		return nil, FormError{"body": "err.body_empty"}
	case n > CommentMaxRunes:
		return nil, FormError{"body": "err.comment_long"}
	}
	// 敏感词：楼中楼没有自动举报（举报针对的是楼层），命中"标记"的词只看要不要先审。
	fe := FormError{}
	ws := s.screen(ctx, author)
	if ws.text(fe, "body", &body); len(fe) > 0 {
		return nil, fe
	}
	site, err := s.hoursNow(ctx, ap) // 在事务外面读
	if err != nil {
		return nil, err
	}
	if ap == nil {
		if err := s.paceErr(ctx, author, writeReply); err != nil {
			return nil, err
		}
		held, err := s.wouldHold(ctx, author, ws.flagged())
		if err != nil {
			return nil, err
		}
		if held {
			// 和回帖一样：先看这层楼在不在、主题锁没锁、让不让他回，过不去的不用压下来让人白等。
			p, t, err := s.PostFor(ctx, postID, author)
			if err != nil {
				return nil, err
			}
			if p.DeletedAt != nil || t.DeletedAt != nil {
				return nil, ErrNotFound
			}
			if err := s.replyAllowed(author, t, site); err != nil {
				return nil, err
			}
			if err := s.slowErr(ctx, s.db, author, t); err != nil {
				return nil, err
			}
			if !CanModerateThread(author, t) {
				return nil, s.hold(ctx, author, heldpost.KindComment, t.BoardID, t.ID, "", body, heldExtra{Post: p.ID, Floor: p.Floor, CommentTo: replyTo}, ws.flagged())
			}
		}
	}
	r, err := renderInline(ctx, s.db, body)
	if err != nil {
		return nil, err
	}
	var c *ent.Comment
	err = s.txTurn(ctx, post.Table, postID, func(tx *ent.Tx) error {
		if err := ap.claim(ctx, tx); err != nil {
			return err
		}
		p, t, err := s.postAndThread(ctx, tx, postID, author)
		if err != nil {
			return err
		}
		if p.DeletedAt != nil || t.DeletedAt != nil {
			return ErrNotFound
		}
		if err := s.replyAllowed(author, t, site); err != nil {
			return err
		}
		if ap == nil {
			if err := s.slowErr(ctx, tx.Client(), author, t); err != nil {
				return err
			}
		}
		if err := s.lockAuthor(ctx, tx, author); err != nil {
			return err
		}
		if _, err := ensureAlias(ctx, tx, t, author.ID); err != nil {
			return err
		}
		now := s.Now()
		create := tx.Comment.Create().
			SetPostID(p.ID).SetAuthorID(author.ID).
			SetBody(body).SetBodyHTML(r.html).
			SetCreatedAt(now)
		to := recipients{}
		to.add(p.AuthorID, notification.KindComment)
		if replyTo > 0 {
			target, err := tx.Comment.Query().
				Where(comment.ID(replyTo), comment.PostID(p.ID), comment.DeletedAtIsNil()).
				Only(ctx)
			if err != nil && !ent.IsNotFound(err) {
				return err
			}
			if target != nil && target.AuthorID != author.ID {
				create.SetReplyToUserID(target.AuthorID)
				to.add(target.AuthorID, notification.KindCommentReply)
			}
		}
		for _, id := range r.mentions {
			to.add(id, notification.KindCommentMention)
		}
		if c, err = create.Save(ctx); err != nil {
			return err
		}
		if err := claimFiles(ctx, tx, p.ID, body, author.ID); err != nil {
			return err
		}
		if !t.Anonymous { // 匿名主题里不给经验，见 levels.go
			if err := s.grantExp(ctx, tx, author.ID, explog.ReasonComment, s.Points().ExpComment, 0, c.ID, now); err != nil {
				return err
			}
		}
		if err := s.approvalDone(ctx, tx, ap, t, p, c.ID, now); err != nil {
			return err
		}
		s.tell(tx, HookComment, Event{ThreadID: t.ID, Floor: p.Floor, ActorID: author.ID, ID: c.ID})
		return s.notifyComment(ctx, tx, author.ID, p.ID, c.ID, t, now, to)
	})
	if err != nil {
		return nil, err
	}
	return s.db.Comment.Query().Where(comment.ID(c.ID)).WithAuthor().WithReplyToUser().WithPost().Only(ctx)
}

// DeleteComment 删除一条评论（软删除）。版主删别人的写管理日志。返回删掉的评论。
func (s *Service) DeleteComment(ctx context.Context, actor *ent.User, id int) (*ent.Comment, error) {
	var c *ent.Comment
	err := s.tx(ctx, func(tx *ent.Tx) error {
		postID, err := tx.Comment.Query().Where(comment.ID(id)).Select(comment.FieldPostID).Int(ctx)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		p, t, err := s.postAndThread(ctx, tx, postID, actor)
		if err != nil {
			return err
		}
		if p.DeletedAt != nil || t.DeletedAt != nil {
			return ErrNotFound
		}
		// 主题锁住以后再看这条评论还在不在：同时删两次时后一个当作已经没有了。
		c, err = tx.Comment.Query().Where(comment.ID(id), comment.DeletedAtIsNil()).Only(ctx)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		p.Edges.Thread, c.Edges.Post = t, p // 调用方要用（评论在哪个主题的哪一楼）
		if !CanDeleteComment(actor, t, c) {
			return ErrForbidden
		}
		now := s.Now()
		if err := tx.Comment.UpdateOneID(c.ID).SetDeletedAt(now).SetDeletedBy(actor.ID).Exec(ctx); err != nil {
			return err
		}
		c.DeletedAt, c.DeletedBy = &now, &actor.ID
		if err := dropFiles(ctx, tx, p, now); err != nil {
			return err
		}
		if !t.Anonymous {
			if err := s.revokeExp(ctx, tx, 0, c.ID, now); err != nil {
				return err
			}
		}
		s.tell(tx, HookUncomment, Event{ThreadID: t.ID, Floor: p.Floor, ID: c.ID})
		if c.AuthorID == actor.ID {
			return nil
		}
		author, err := tx.User.Get(ctx, c.AuthorID)
		if err != nil {
			return err
		}
		// 对象写主题（链接到那一楼），说明写评论的作者和原文。
		return s.writeLog(ctx, tx, actor, modLog{
			action: modlog.ActionCommentDelete, thread: t, floor: p.Floor,
			targetUser: c.AuthorID, detail: "@" + author.Username + ": " + c.Body,
		})
	})
	return c, err
}

// purgeComments 删掉 u 在 since 以后发的评论（处罚时顺便清理），扣回它们得的经验，返回删了几条。
func (s *Service) purgeComments(ctx context.Context, tx *ent.Tx, actor, u *ent.User, since, now time.Time) (int, error) {
	cs, err := tx.Comment.Query().
		Where(comment.AuthorID(u.ID), comment.CreatedAtGTE(since), comment.DeletedAtIsNil()).
		WithPost(func(q *ent.PostQuery) { q.WithThread() }).
		Order(comment.ByID()).
		All(ctx)
	if err != nil || len(cs) == 0 {
		return 0, err
	}
	ids := make([]int, len(cs))
	for i, c := range cs {
		ids[i] = c.ID
		// 楼层、主题已经删掉的，删的时候说过了，不再一条条说。
		if p := c.Edges.Post; p.DeletedAt == nil && p.Edges.Thread.DeletedAt == nil {
			s.tell(tx, HookUncomment, Event{ThreadID: p.ThreadID, Floor: p.Floor, ID: c.ID})
		}
	}
	n, err := tx.Comment.Update().Where(comment.IDIn(ids...), comment.DeletedAtIsNil()).SetDeletedAt(now).SetDeletedBy(actor.ID).Save(ctx)
	if err != nil {
		return 0, err
	}
	// 写在这些评论里的附件不再跟着那层楼。
	ps, err := tx.Post.Query().Where(
		post.HasAttachmentsWith(attachment.UserID(u.ID)), post.HasCommentsWith(comment.IDIn(ids...)),
	).Order(post.ByID()).All(ctx)
	if err != nil {
		return 0, err
	}
	for _, p := range ps {
		if err := dropFiles(ctx, tx, p, now); err != nil {
			return 0, err
		}
	}
	// 匿名主题里的不扣经验（发的时候也没给，见 levels.go）。
	ids, err = tx.Comment.Query().
		Where(comment.IDIn(ids...), comment.HasPostWith(post.HasThreadWith(thread.Anonymous(false)))).
		Order(comment.ByID()).
		IDs(ctx)
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if err := s.revokeExp(ctx, tx, 0, id, now); err != nil {
			return 0, err
		}
	}
	return n, nil
}

// renderInline 渲染评论：和 render 一样查出 @ 的人，用单行渲染。
func renderInline(ctx context.Context, c *ent.Client, body string) (rendered, error) {
	return renderWith(ctx, c, body, markdown.RenderInlineWith)
}
