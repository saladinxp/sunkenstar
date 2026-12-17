package forum

import (
	"context"
	"slices"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/heldpost"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/markdown"
)

// 回复可见：楼主圈一段内容（:::hide 标题 … :::，见 markdown/replyonly.go），在这个主题里回过帖的人才看得到。
//
//   - 按版块开，默认关着。关着的版块不能新写；以前写的（关掉了、移过来的、旧论坛导入的）照常显示给所有人；
//   - 只有楼主能用，1 楼和他后面自己写的楼层都行；
//   - 看得到的：在这个主题里回过帖的人（还没删的楼层，楼中楼不算）、写的人自己、楼主、管得了这个版块的版主。
//     自己的回帖删了，就又看不到了；还在等审核的回帖不算；
//   - 看不到的人，页面里没有那段内容，只有标题和一句"回帖以后才能看到"；
//   - 摘要、引用、通知、订阅、分享卡片、排行榜里一律盖住，不管版块开没开、谁在看；
//   - 里面的内容搜不到（对谁都一样）：不然不回帖的人能靠搜索一个字一个字试出来。

// ReplyOnlyOn 表示主题 t 里回复可见的内容现在要不要藏。t 没带着版块时当作要藏。
func ReplyOnlyOn(t *ent.Thread) bool {
	b := t.Edges.Board
	return b == nil || b.ReplyToView
}

// CanWriteReplyOnly 表示 userID 写在主题 t 里的楼层能不能用回复可见：版块开了，而且他是楼主。
func CanWriteReplyOnly(t *ent.Thread, userID int) bool {
	return t.AuthorID == userID && t.Edges.Board != nil && t.Edges.Board.ReplyToView
}

// SeesReplyOnly 表示 u（游客是 nil）看得到主题 t 里所有回复可见的内容。
// 看不到时，waiting 表示他回过了，只是还在等审核。
func (s *Service) SeesReplyOnly(ctx context.Context, u *ent.User, t *ent.Thread) (sees, waiting bool, err error) {
	switch {
	case !ReplyOnlyOn(t):
		return true, false, nil
	case u == nil:
		return false, false, nil
	case u.ID == t.AuthorID || CanModerateThread(u, t):
		return true, false, nil
	}
	if sees, err = s.db.Post.Query().Where(postsBy(t, u.ID, false)...).Exist(ctx); err != nil || sees {
		return sees, false, err
	}
	waiting, err = s.db.HeldPost.Query().
		Where(heldpost.AuthorID(u.ID), heldpost.ThreadID(t.ID), heldpost.KindEQ(heldpost.KindReply), heldpost.StatusEQ(heldpost.StatusPending)).
		Exist(ctx)
	return false, waiting, err
}

// Unlocked 是 u 刚发出 p 这层楼以后，主题 t 的第 page 页上哪些楼层里的回复可见才刚刚看得到。
// 以前就看得到的（回过帖、是楼主、是版主）返回空。
func (s *Service) Unlocked(ctx context.Context, u *ent.User, t *ent.Thread, p *ent.Post, page int) ([]*ent.Post, error) {
	if page < 1 || !ReplyOnlyOn(t) || u.ID == t.AuthorID || CanModerateThread(u, t) {
		return nil, nil
	}
	before, err := s.db.Post.Query().Where(append(postsBy(t, u.ID, false), post.IDNEQ(p.ID))...).Exist(ctx)
	if err != nil || before {
		return nil, err
	}
	ps, err := s.Posts(ctx, t, page)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(ps, func(q *ent.Post) bool {
		return q.DeletedAt != nil || q.AuthorID == u.ID || !markdown.HasReplyOnly(q.BodyHTML)
	}), nil
}

// checkReplyOnly 检查 body 能不能用回复可见。userID 是这层楼的作者；old 是改之前的正文：
// 本来就有的留着不管，不然版块关掉这个功能以后，以前的帖子连错字都改不了。
func checkReplyOnly(t *ent.Thread, userID int, body, old string) error {
	if CanWriteReplyOnly(t, userID) || !markdown.WritesReplyOnly(body) || markdown.WritesReplyOnly(old) {
		return nil
	}
	if t.Edges.Board != nil && t.Edges.Board.ReplyToView {
		return FormError{"body": "err.hide_op"}
	}
	return FormError{"body": "err.hide_off"}
}

// dropHiddenHits 从搜索命中的楼层里去掉只在回复可见的内容里才有关键词的，先后不变。
func (s *Service) dropHiddenHits(ctx context.Context, terms []string, ids []int) ([]int, error) {
	drop := map[int]bool{}
	for part := range slices.Chunk(ids, 5000) {
		ps, err := s.db.Post.Query().
			Where(post.IDIn(part...), post.BodyHTMLContains(markdown.ReplyOnlyTag)).
			WithThread().
			All(ctx)
		if err != nil {
			return nil, err
		}
		for _, p := range ps {
			drop[p.ID] = !visibleHit(p, terms)
		}
	}
	return slices.DeleteFunc(ids, func(id int) bool { return drop[id] }), nil
}

// visibleHit 表示搜索命中的楼层 p 露在外面的部分也命中：只有回复可见的内容里才有那个词的，不算搜到。
func visibleHit(p *ent.Post, terms []string) bool {
	if !markdown.HasReplyOnly(p.BodyHTML) {
		return true
	}
	var b strings.Builder
	for _, part := range markdown.SplitReplyOnly(p.BodyHTML) {
		b.WriteString(part.HTML)
		if part.Hidden {
			b.WriteString("<p>" + part.Title + "</p>")
		}
	}
	body := lowerRunes(stripTags(b.String()))
	title := ""
	if p.Floor == 1 && p.Edges.Thread != nil {
		title = lowerRunes(p.Edges.Thread.Title)
	}
	return !slices.ContainsFunc(terms, func(term string) bool {
		term = lowerRunes(term)
		return !strings.Contains(body, term) && !strings.Contains(title, term)
	})
}
