package forum

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/comment"
	"sunkenstar/internal/ent/heldpost"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
)

// 先审后发：站长在后台打开以后，新人（或者所有人）发的新主题、回帖和楼中楼先压下来（held_posts），
// 版主在"版务 → 待审核"里看过、点了通过才发出去；驳回的留给作者看理由、拿回原文。
//
// 规则：
//   - 方式：关闭（默认）、只管新人（发过的帖子少于几篇，或者注册不满几天）、所有人；
//     另外可以单独打开"命中标记词的先审"，这时命中敏感词"标记"表的帖子不直接发出去、也不自动举报，而是进审核队列；
//   - 管理员、全站版主不审；版块版主在自己的版块里不审；
//   - 只管新主题、回帖和楼中楼。私信、编辑不审（编辑照样过敏感词）；
//   - 先做发帖时的所有检查（字数、敏感词禁止表、主题在不在、锁没锁），过了才压下来，不让人白等；
//   - 一个人同时最多 MaxHeldPerUser 条在等；
//   - 通过时用现在的时间发出去（楼层按通过的先后排），发帖时的检查再做一遍：这会儿被禁言了、主题锁了、
//     竞猜过了封盘时间……都发不出去，错误交给版主，版主可以驳回。通过以后这一行删掉，作者收到一条通知；
//   - 驳回时写上理由（可以不写），作者在"我的待审核"里看到，HeldKeep 以后由后台清掉；作者也可以自己撤回或删掉；
//   - 通过和驳回都写管理日志；版块版主只看得到、只处理得了自己版块的。

// 审核方式。
const (
	ReviewOff = "off" // 不审
	ReviewNew = "new" // 只审新人：发过的帖子（楼中楼也算）少于 Posts 篇，或者注册不满 Days 天
	ReviewAll = "all" // 都审（管理员和版主除外）
)

// ReviewModes 是审核方式的全部选项，后台按这个顺序列出来。
var ReviewModes = []string{ReviewOff, ReviewNew, ReviewAll}

const (
	reviewKey = "review"

	// ReviewPostsDefault 是"只审新人"时默认发过几篇帖子就不再审。
	ReviewPostsDefault = 3
	MaxReviewPosts     = 100
	MaxReviewDays      = 365
	// MaxHeldPerUser 是一个人同时最多有几条在等审核。
	MaxHeldPerUser = 5
	// HeldKeep 是驳回的帖子留多久（给作者看理由、拿回原文）。
	HeldKeep = 30 * 24 * time.Hour
	// HeldPerPage 是审核队列一页几条。
	HeldPerPage = 20
	// heldListMax 是"我的待审核"最多列多少条。
	heldListMax = 100
)

var (
	// ErrHeld 表示帖子压下来等审核了：不是出错，只是还没发出去。具体是哪一条见 HeldError。
	ErrHeld = errors.New("forum: held for review")
	// ErrReviewDone 表示这一条已经有人处理过了（通过、驳回，或者作者撤回了）。
	ErrReviewDone = errors.New("forum: already reviewed")
)

// HeldError 是发帖被压下来时返回的错误，带着压下来的那一条。errors.Is(err, ErrHeld) 为真。
type HeldError struct{ Item *ent.HeldPost }

func (e *HeldError) Error() string { return ErrHeld.Error() }
func (e *HeldError) Unwrap() error { return ErrHeld }

// ReviewSettings 是后台"先审后发"的设置。
type ReviewSettings struct {
	Mode    string `json:"mode" log:"word:review.mode."`
	Posts   int    `json:"posts"`             // 只审新人：发过的帖子（主题、回帖和楼中楼，没删的）少于这么多篇的先审，0 表示不看这个
	Days    int    `json:"days"`              // 只审新人：注册不满这么多天的先审，0 表示不看这个
	Flagged bool   `json:"flagged,omitempty"` // 命中"标记"敏感词的帖子先审
}

// On 说明有没有哪种帖子会被压下来。
func (r ReviewSettings) On() bool { return r.Mode != ReviewOff || r.Flagged }

// ReviewSettings 返回现在的设置，没设置过是关闭（只审新人时默认发过 3 篇就不审）。
func (s *Service) ReviewSettings(ctx context.Context) (ReviewSettings, error) {
	def := ReviewSettings{Mode: ReviewOff, Posts: ReviewPostsDefault}
	raw, err := s.setting(ctx, reviewKey)
	if err != nil || raw == "" {
		return def, err
	}
	r := def
	if err := json.Unmarshal([]byte(raw), &r); err != nil || !oneOf(r.Mode, ReviewModes) {
		return def, err
	}
	return r, nil
}

// SetReviewSettings 保存设置，只有管理员能改。只审新人时篇数、天数至少要填一个。
func (s *Service) SetReviewSettings(ctx context.Context, actor *ent.User, r ReviewSettings) (ReviewSettings, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return r, ErrForbidden
	}
	fe := FormError{}
	if !oneOf(r.Mode, ReviewModes) {
		fe["mode"] = "err.review_mode"
	}
	if r.Posts < 0 || r.Posts > MaxReviewPosts {
		fe["posts"] = "err.review_posts"
	}
	if r.Days < 0 || r.Days > MaxReviewDays {
		fe["days"] = "err.review_days"
	}
	if len(fe) == 0 && r.Mode == ReviewNew && r.Posts == 0 && r.Days == 0 {
		fe["posts"] = "err.review_new_empty"
	}
	if len(fe) > 0 {
		return r, fe
	}
	value := ""
	if r != (ReviewSettings{Mode: ReviewOff, Posts: ReviewPostsDefault}) {
		b, err := json.Marshal(r)
		if err != nil {
			return r, err
		}
		value = string(b)
	}
	old, _ := s.ReviewSettings(ctx)
	return r, s.saveSettings(ctx, actor, "review", SetDiff("review", old, r), reviewKey, value)
}

// ---- 发帖时 ----

// heldExtra 是存在 held_posts.extra 里的东西：发帖页上除了标题、正文以外填的。
type heldExtra struct {
	Poll     *PollInput  `json:"poll,omitempty"`
	Wager    *WagerInput `json:"wager,omitempty"`
	Help     *HelpInput  `json:"help,omitempty"`
	Tag      int         `json:"tag,omitempty"`
	TopicDay string      `json:"topic_day,omitempty"`
	ReplyTo  int         `json:"reply_to,omitempty"`
	Solve    bool        `json:"solve,omitempty"` // 回帖时勾了"同时标为已解决"
	NoPics   bool        `json:"no_pics,omitempty"`
	// 楼中楼：在哪层楼下面（楼层的 ID 和当时的楼层号），回复的是哪条评论（0 表示没有）。
	Post      int `json:"post,omitempty"`
	Floor     int `json:"floor,omitempty"`
	CommentTo int `json:"comment_to,omitempty"`
}

func (e heldExtra) encode() string {
	if e == (heldExtra{}) {
		return ""
	}
	b, err := json.Marshal(e)
	if err != nil {
		return ""
	}
	return string(b)
}

func decodeExtra(raw string) heldExtra {
	var e heldExtra
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &e)
	}
	return e
}

// wouldHold 按设置看 author 这次发帖要不要先审，不管版块版主（调用的地方知道版块以后再看）。
// flagged 是这次命中的标记词。
func (s *Service) wouldHold(ctx context.Context, author *ent.User, flagged []string) (bool, error) {
	if author == nil || CanModerate(author) {
		return false, nil
	}
	r, err := s.ReviewSettings(ctx)
	if err != nil || !r.On() {
		return false, err
	}
	if r.Flagged && len(flagged) > 0 {
		return true, nil
	}
	switch r.Mode {
	case ReviewAll:
		return true, nil
	case ReviewNew:
		fresh, err := s.isNew(ctx, author, r.Posts, r.Days)
		if err != nil || !fresh || s.youngerThan(author, r.Days) {
			return fresh, err
		}
		// 主题和回帖不够数的，把楼中楼也算上：只爱在楼里聊天的人，通过够了几条以后也不用再审。
		n, err := s.AuthorPosts(ctx, []int{author.ID})
		return n[author.ID] < r.Posts, err
	}
	return false, nil
}

// youngerThan 说明 u 注册不满 days 天。填 0 表示不看这个。
func (s *Service) youngerThan(u *ent.User, days int) bool {
	return days > 0 && s.Now().Sub(u.CreatedAt) < time.Duration(days)*24*time.Hour
}

// isNew 说明 u 是不是新人：发过的帖子（主题和回帖，没删的）少于 posts 篇，或者注册不满 days 天。填 0 表示不看那一项。
func (s *Service) isNew(ctx context.Context, u *ent.User, posts, days int) (bool, error) {
	if s.youngerThan(u, days) {
		return true, nil
	}
	if posts <= 0 {
		return false, nil
	}
	ids, err := s.db.Post.Query().
		Where(post.AuthorID(u.ID), post.DeletedAtIsNil()).
		Limit(posts).
		IDs(ctx)
	return len(ids) < posts, err
}

// hold 把这次发帖存进待审核，返回 HeldError。一个人在等的太多时返回表单错误。
func (s *Service) hold(ctx context.Context, author *ent.User, kind heldpost.Kind, boardID, threadID int, title, body string, extra heldExtra, flagged []string) error {
	var h *ent.HeldPost
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockAuthor(ctx, tx, author); err != nil {
			return err
		}
		n, err := tx.HeldPost.Query().
			Where(heldpost.AuthorID(author.ID), heldpost.StatusEQ(heldpost.StatusPending)).
			Count(ctx)
		if err != nil {
			return err
		}
		if n >= MaxHeldPerUser {
			return FormError{"body": "err.held_many"}
		}
		if kind == heldpost.KindThread {
			// 管理员正好在删这个版块：等他删完，版块没了就不收（见 boardgone.go）。
			if err := s.lockBoard(ctx, tx, boardID); err != nil {
				return err
			}
			if has, err := tx.Board.Query().Where(board.ID(boardID)).Exist(ctx); err != nil {
				return err
			} else if !has {
				return FormError{"board": "err.board_missing"}
			}
		}
		c := tx.HeldPost.Create().
			SetKind(kind).SetAuthorID(author.ID).SetBoardID(boardID).
			SetTitle(title).SetBody(body).SetExtra(extra.encode()).
			SetFlagged(truncate(strings.Join(flagged, ", "), 600)).
			SetCreatedAt(s.Now())
		if threadID > 0 {
			c.SetThreadID(threadID)
		}
		if h, err = c.Save(ctx); err != nil {
			return err
		}
		s.emit(tx, Event{Kind: EventHeld, ID: h.ID})
		return nil
	})
	if err != nil {
		return err
	}
	return &HeldError{Item: h}
}

// approval 是版主通过一条待审核的帖子时带进发帖事务的东西：这时不再压下来，也不自动举报（版主看过了）。
type approval struct {
	item *ent.HeldPost
	by   *ent.User
	// 求助帖通过时余额不够：想挂多少悬赏、实际挂上了多少，写在给作者的通知里。够的时候都是 0。
	want, got int
}

// claim 在发帖事务的一开始把这一条从待审核里删掉；已经被别人处理了时返回 ErrReviewDone，整个事务回滚。
func (ap *approval) claim(ctx context.Context, tx *ent.Tx) error {
	if ap == nil {
		return nil
	}
	n, err := tx.HeldPost.Delete().
		Where(heldpost.ID(ap.item.ID), heldpost.StatusEQ(heldpost.StatusPending)).
		Exec(ctx)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrReviewDone
	}
	return nil
}

// approvalDone 在发帖事务的最后写管理日志、通知作者（通知挂在发出去的那层楼上；楼中楼挂在它所在的楼上，带着评论）。
// commentID 是发出去的楼中楼，主题和回帖是 0。
func (s *Service) approvalDone(ctx context.Context, tx *ent.Tx, ap *approval, t *ent.Thread, p *ent.Post, commentID int, now time.Time) error {
	if ap == nil {
		return nil
	}
	if err := s.writeLog(ctx, tx, ap.by, modLog{action: modlog.ActionReviewApprove, thread: t, floor: p.Floor, targetUser: ap.item.AuthorID}); err != nil {
		return err
	}
	authorID := ap.item.AuthorID
	if ap.by.ID == authorID {
		return nil
	}
	if commentID > 0 {
		// 和别的楼中楼通知一样：一层楼对一个人只有一条，更新成最新的。
		return s.notifyApproved(ctx, tx, ap.by.ID, authorID, p.ID, commentID, now)
	}
	err := ignoreConflict(tx.Notification.Create().
		SetUserID(authorID).SetActorID(ap.by.ID).SetPostID(p.ID).
		SetKind(notification.KindApproved).SetBountyWant(ap.want).SetBountyGot(ap.got).SetCreatedAt(now).
		OnConflictColumns(notification.FieldUserID, notification.FieldPostID).
		DoNothing().
		Exec(ctx))
	if err != nil {
		return err
	}
	s.emit(tx, Event{Kind: EventNotify, ActorID: ap.by.ID, Users: []int{authorID}})
	return nil
}

// notifyApproved 告诉 userID：他在 postID 这层楼下面的楼中楼通过了审核。
func (s *Service) notifyApproved(ctx context.Context, tx *ent.Tx, byID, userID, postID, commentID int, now time.Time) error {
	err := tx.Notification.Create().
		SetUserID(userID).SetActorID(byID).SetPostID(postID).SetCommentID(commentID).
		SetKind(notification.KindApproved).SetCreatedAt(now).
		OnConflictColumns(notification.FieldUserID, notification.FieldPostID).
		Update(func(u *ent.NotificationUpsert) {
			u.UpdateActorID().UpdateCommentID().UpdateKind().UpdateCreatedAt().ClearReadAt()
		}).
		Exec(ctx)
	if err != nil {
		return err
	}
	s.emit(tx, Event{Kind: EventNotify, ActorID: byID, Users: []int{userID}})
	return nil
}

// ---- 版主 ----

// heldScope 是 viewer 管得了的待审核：全站版主和管理员看全部，版块版主只看自己版块的
// （新主题看要发到的版块，回帖和楼中楼看主题现在在哪个版块），别人一条也没有。
func heldScope(viewer *ent.User) (predicate.HeldPost, bool) {
	pending := heldpost.StatusEQ(heldpost.StatusPending)
	switch {
	case CanModerate(viewer):
		return pending, true
	case IsModerator(viewer):
		ids := ModBoardIDs(viewer)
		return heldpost.And(pending, heldpost.Or(
			heldpost.And(heldpost.KindEQ(heldpost.KindThread), heldpost.BoardIDIn(ids...)),
			heldpost.And(heldpost.KindNEQ(heldpost.KindThread), heldpost.HasThreadWith(thread.BoardIDIn(ids...))),
		)), true
	}
	return nil, false
}

// HeldBoard 是一条待审核现在算在哪个版块：新主题是要发到的版块，回帖和楼中楼是主题现在所在的版块（要带着主题）。
func HeldBoard(h *ent.HeldPost) int {
	if h.Kind != heldpost.KindThread && h.Edges.Thread != nil {
		return h.Edges.Thread.BoardID
	}
	return h.BoardID
}

// CanReview 表示 viewer 能处理这一条（h 要带着主题）。
func CanReview(viewer *ent.User, h *ent.HeldPost) bool {
	return CanModerateBoard(viewer, HeldBoard(h))
}

// HeldCount 是 viewer 管得了的待审核有几条（导航栏上的数字）。
func (s *Service) HeldCount(ctx context.Context, viewer *ent.User) (int, error) {
	where, ok := heldScope(viewer)
	if !ok {
		return 0, nil
	}
	return s.db.HeldPost.Query().Where(where).Count(ctx)
}

// HeldQueue 是审核队列的第 page 页，先来的在前。每条带着作者和主题（主题带着版块）。
// 第二个返回值表示后面还有没有。
func (s *Service) HeldQueue(ctx context.Context, viewer *ent.User, page int) ([]*ent.HeldPost, bool, error) {
	where, ok := heldScope(viewer)
	if !ok {
		return nil, false, ErrForbidden
	}
	page = max(page, 1)
	hs, err := s.db.HeldPost.Query().
		Where(where).
		WithAuthor().
		WithThread(func(q *ent.ThreadQuery) { q.WithBoard() }).
		Order(heldpost.ByCreatedAt(), heldpost.ByID()).
		Offset((page - 1) * HeldPerPage).
		Limit(HeldPerPage + 1).
		All(ctx)
	if err != nil {
		return nil, false, err
	}
	more := len(hs) > HeldPerPage
	if more {
		hs = hs[:HeldPerPage]
	}
	return hs, more, nil
}

// HeldItem 返回一条待审核（带着作者和主题），viewer 管不了时返回 ErrNotFound。
func (s *Service) HeldItem(ctx context.Context, viewer *ent.User, id int) (*ent.HeldPost, error) {
	h, err := s.db.HeldPost.Query().
		Where(heldpost.ID(id)).
		WithAuthor().
		WithThread(func(q *ent.ThreadQuery) { q.WithBoard() }).
		Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !CanReview(viewer, h) {
		return nil, ErrNotFound
	}
	return h, nil
}

// AuthorPosts 是这些人发过的帖子数（主题、回帖和楼中楼，没删的）：审核队列里显示"发过几篇"，算新人时也用它。
func (s *Service) AuthorPosts(ctx context.Context, ids []int) (map[int]int, error) {
	out := map[int]int{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []struct {
		AuthorID int `json:"author_id"`
		Count    int `json:"count"`
	}
	err := s.db.Post.Query().
		Where(post.AuthorIDIn(ids...), post.DeletedAtIsNil()).
		GroupBy(post.FieldAuthorID).
		Aggregate(ent.Count()).
		Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.AuthorID] = r.Count
	}
	rows = nil
	err = s.db.Comment.Query().
		Where(comment.AuthorIDIn(ids...), comment.DeletedAtIsNil()).
		GroupBy(comment.FieldAuthorID).
		Aggregate(ent.Count()).
		Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.AuthorID] += r.Count
	}
	return out, nil
}

// Approved 是通过以后发出去的那层楼在哪。
type Approved struct {
	ThreadID, Floor int
	CommentID       int    // 是楼中楼时不为 0，Floor 是它所在的那层楼
	TopicDay        string // 是今日话题的帖子时不为空（首页的话题数要刷新）
	// 求助帖的作者那时星砂不够：填了多少悬赏、实际挂上了多少。够的时候都是 0。
	BountyWant, BountyGot int
}

// Approve 通过一条待审核的帖子，照常发出去。发帖时的错误原样返回（表单错误、ErrMuted、ErrLocked、ErrNotFound……），
// 这一条还在，版主可以驳回；已经被别人处理了时返回 ErrReviewDone。
func (s *Service) Approve(ctx context.Context, actor *ent.User, id int) (Approved, error) {
	h, err := s.HeldItem(ctx, actor, id)
	if err != nil {
		return Approved{}, err
	}
	if h.Status != heldpost.StatusPending {
		return Approved{}, ErrReviewDone
	}
	author := h.Edges.Author
	if author == nil || IsDeleted(author) {
		return Approved{}, ErrNotFound
	}
	ap := &approval{item: h, by: actor}
	extra := decodeExtra(h.Extra)
	if h.Kind == heldpost.KindThread {
		t, err := s.createThread(ctx, author, ThreadInput{
			BoardID: s.boardNow(ctx, h.BoardID), Title: h.Title, Body: h.Body,
			Poll: extra.Poll, Wager: extra.Wager, Help: extra.Help, Tag: extra.Tag, TopicDay: extra.TopicDay, NoPics: extra.NoPics,
		}, ap)
		if err != nil {
			return Approved{}, err
		}
		return Approved{ThreadID: t.ID, Floor: 1, TopicDay: t.TopicDay, BountyWant: ap.want, BountyGot: ap.got}, nil
	}
	if h.Kind == heldpost.KindComment {
		c, err := s.addComment(ctx, author, extra.Post, h.Body, extra.CommentTo, ap)
		if err != nil {
			return Approved{}, err
		}
		return Approved{ThreadID: c.Edges.Post.ThreadID, Floor: c.Edges.Post.Floor, CommentID: c.ID}, nil
	}
	if h.ThreadID == nil {
		return Approved{}, ErrNotFound
	}
	p, err := s.reply(ctx, author, *h.ThreadID, h.Body, ReplyInput{ReplyTo: extra.ReplyTo, Solve: extra.Solve, NoPics: extra.NoPics}, ap)
	if err != nil {
		return Approved{}, err
	}
	return Approved{ThreadID: p.ThreadID, Floor: p.Floor}, nil
}

// Reject 驳回一条待审核的帖子。reason 可以不写，最多 200 个字。
func (s *Service) Reject(ctx context.Context, actor *ent.User, id int, reason string) (*ent.HeldPost, error) {
	reason = strings.Join(strings.Fields(reason), " ")
	if utf8.RuneCountInString(reason) > maxReason {
		return nil, FormError{"reason": "err.reason_long"}
	}
	var h *ent.HeldPost
	err := s.tx(ctx, func(tx *ent.Tx) error {
		var err error
		h, err = tx.HeldPost.Query().
			Where(heldpost.ID(id)).
			WithAuthor().
			WithThread(func(q *ent.ThreadQuery) { q.WithBoard() }).
			Only(ctx)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !CanReview(actor, h) {
			return ErrNotFound
		}
		if h.Status != heldpost.StatusPending {
			return ErrReviewDone
		}
		now := s.Now()
		n, err := tx.HeldPost.Update().
			Where(heldpost.ID(h.ID), heldpost.StatusEQ(heldpost.StatusPending)).
			SetStatus(heldpost.StatusRejected).SetReason(truncate(reason, 600)).
			SetHandledBy(actor.ID).SetHandledAt(now).
			Save(ctx)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrReviewDone
		}
		h.Status, h.Reason, h.HandledBy, h.HandledAt = heldpost.StatusRejected, reason, &actor.ID, &now
		// 新主题记标题，回帖记主题，楼中楼再记是哪层楼；detail 是理由加上原文（截断）。
		l := modLog{action: modlog.ActionReviewReject, thread: h.Edges.Thread, floor: HeldFloor(h), targetUser: h.AuthorID, subject: h.Title, detail: h.Body}
		if reason != "" {
			l.detail = reason + " · " + h.Body
		}
		return s.writeLog(ctx, tx, actor, l)
	})
	if err != nil {
		return nil, err
	}
	return h, nil
}

// ---- 作者 ----

// HeldBy 是 u 自己的待审核和被驳回的帖子，最新的在前，带着主题。
func (s *Service) HeldBy(ctx context.Context, u *ent.User) ([]*ent.HeldPost, error) {
	if u == nil {
		return nil, nil
	}
	return s.db.HeldPost.Query().
		Where(heldpost.AuthorID(u.ID)).
		WithThread(func(q *ent.ThreadQuery) { q.WithBoard() }).
		Order(heldpost.ByCreatedAt(entsql.OrderDesc()), heldpost.ByID(entsql.OrderDesc())).
		Limit(heldListMax).
		All(ctx)
}

// HeldIn 是 u 在这个主题里还在等审核、或者被驳回了的回帖和楼中楼，先提交的在前
// （回帖显示在主题页最后，楼中楼显示在它那层楼下面，只给他自己看）。
func (s *Service) HeldIn(ctx context.Context, u *ent.User, threadID int) ([]*ent.HeldPost, error) {
	if u == nil {
		return nil, nil
	}
	return s.db.HeldPost.Query().
		Where(heldpost.AuthorID(u.ID), heldpost.ThreadID(threadID)).
		Order(heldpost.ByCreatedAt(), heldpost.ByID()).
		All(ctx)
}

// HeldCounts 是 u 还在等审核的有几条、被驳回了还没看过的有几条（页面顶上的提醒和菜单里的入口）。
func (s *Service) HeldCounts(ctx context.Context, u *ent.User) (pending, unseen int, err error) {
	if u == nil {
		return 0, 0, nil
	}
	hs, err := s.db.HeldPost.Query().
		Where(heldpost.AuthorID(u.ID)).
		Select(heldpost.FieldStatus, heldpost.FieldSeenAt).
		All(ctx)
	if err != nil {
		return 0, 0, err
	}
	for _, h := range hs {
		switch {
		case h.Status == heldpost.StatusPending:
			pending++
		case h.SeenAt == nil:
			unseen++
		}
	}
	return pending, unseen, nil
}

// MarkHeldSeen 把 u 被驳回的帖子都记成看过了（打开"我的待审核"时）。
func (s *Service) MarkHeldSeen(ctx context.Context, u *ent.User) error {
	if u == nil {
		return nil
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		return tx.HeldPost.Update().
			Where(heldpost.AuthorID(u.ID), heldpost.StatusEQ(heldpost.StatusRejected), heldpost.SeenAtIsNil()).
			SetSeenAt(s.Now()).
			Exec(ctx)
	})
}

// Withdraw 是作者撤回还在等的、或者删掉被驳回的一条。不是他的、已经没有了时返回 ErrNotFound。
func (s *Service) Withdraw(ctx context.Context, u *ent.User, id int) error {
	if u == nil {
		return ErrNotFound
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		n, err := tx.HeldPost.Delete().Where(heldpost.ID(id), heldpost.AuthorID(u.ID)).Exec(ctx)
		if err == nil && n == 0 {
			err = ErrNotFound
		}
		return err
	})
}

// HeldHTML 把待审核的正文渲染成 HTML（预览用，骰子还没掷）。
func (s *Service) HeldHTML(ctx context.Context, h *ent.HeldPost) (string, error) {
	if h.Kind == heldpost.KindComment {
		r, err := renderInline(ctx, s.db, h.Body)
		return r.html, err
	}
	r, err := render(ctx, s.db, h.Body, nil)
	return r.html, err
}

// HeldPoll 和 HeldWager 是待审核的新主题带着的投票、竞猜（没有时是 nil），队列里给版主看。
func HeldPoll(h *ent.HeldPost) *PollInput   { return decodeExtra(h.Extra).Poll }
func HeldWager(h *ent.HeldPost) *WagerInput { return decodeExtra(h.Extra).Wager }

// HeldHelp 是待审核的新主题带着的求助，HeldSolve 表示待审核的回帖勾了"同时标为已解决"。
func HeldHelp(h *ent.HeldPost) *HelpInput { return decodeExtra(h.Extra).Help }
func HeldSolve(h *ent.HeldPost) bool      { return decodeExtra(h.Extra).Solve }

// HeldReplyTo 是待审核的回帖回复的楼层，0 表示没有。
func HeldReplyTo(h *ent.HeldPost) int { return decodeExtra(h.Extra).ReplyTo }

// HeldPostID 是待审核的楼中楼在哪层楼下面（楼层的 ID），HeldFloor 是它的楼层号。主题和回帖都是 0。
func HeldPostID(h *ent.HeldPost) int { return decodeExtra(h.Extra).Post }
func HeldFloor(h *ent.HeldPost) int  { return decodeExtra(h.Extra).Floor }

// HeldTarget 是一条待审核的回帖、楼中楼在回谁：楼中楼里点了某条评论的"回复"时是那条评论，
// 直接评论楼层时是那层楼；回帖是它写着"回复 #N"的那层楼。
type HeldTarget struct {
	Author *ent.User
	Post   *ent.Post    // 那层楼，Comment 不为空时是评论所在的那层
	To     *ent.Comment // 回的是哪条评论，回的是楼层时为空
}

// Gone 表示那层楼已经删了。
func (t HeldTarget) Gone() bool { return t.Post.DeletedAt != nil }

// HeldTargets 查这些待审核的在回谁，按待审核的 ID 分好。新主题、没写回复哪一楼的回帖没有。
// 回复的那条评论删掉了时按直接评论楼层算（通过以后发出来也是这样，见 addComment）。
func (s *Service) HeldTargets(ctx context.Context, hs []*ent.HeldPost) (map[int]HeldTarget, error) {
	var posts, comments []int
	var floors []predicate.Post
	for _, h := range hs {
		e := decodeExtra(h.Extra)
		switch {
		case h.Kind == heldpost.KindComment:
			posts = append(posts, e.Post)
			if e.CommentTo > 0 {
				comments = append(comments, e.CommentTo)
			}
		case h.Kind == heldpost.KindReply && e.ReplyTo > 0 && h.ThreadID != nil:
			floors = append(floors, post.And(post.ThreadID(*h.ThreadID), post.Floor(e.ReplyTo)))
		}
	}
	if len(posts)+len(floors) == 0 {
		return nil, nil
	}
	if len(posts) > 0 {
		floors = append(floors, post.IDIn(posts...))
	}
	ps, err := s.db.Post.Query().Where(post.Or(floors...)).WithAuthor().All(ctx)
	if err != nil {
		return nil, err
	}
	type spot struct{ thread, floor int }
	byID, byFloor := map[int]*ent.Post{}, map[spot]*ent.Post{}
	for _, p := range ps {
		byID[p.ID], byFloor[spot{p.ThreadID, p.Floor}] = p, p
	}
	byComment := map[int]*ent.Comment{}
	if len(comments) > 0 {
		cs, err := s.db.Comment.Query().Where(comment.IDIn(comments...), comment.DeletedAtIsNil()).WithAuthor().All(ctx)
		if err != nil {
			return nil, err
		}
		for _, c := range cs {
			byComment[c.ID] = c
		}
	}
	out := map[int]HeldTarget{}
	for _, h := range hs {
		e := decodeExtra(h.Extra)
		var p *ent.Post
		switch {
		case h.Kind == heldpost.KindComment:
			p = byID[e.Post]
		case h.Kind == heldpost.KindReply && e.ReplyTo > 0 && h.ThreadID != nil:
			p = byFloor[spot{*h.ThreadID, e.ReplyTo}]
		}
		if p == nil {
			continue
		}
		t := HeldTarget{Author: p.Edges.Author, Post: p}
		if c := byComment[e.CommentTo]; c != nil && c.PostID == p.ID {
			t.Author, t.To = c.Edges.Author, c
		}
		out[h.ID] = t
	}
	return out, nil
}

// HeldFlagged 是提交时命中的标记词。
func HeldFlagged(h *ent.HeldPost) []string {
	if h.Flagged == "" {
		return nil
	}
	return strings.Split(h.Flagged, ", ")
}

// CleanupHeld 删掉驳回超过 HeldKeep 的帖子。
func (s *Service) CleanupHeld(ctx context.Context) (int, error) {
	n := 0
	err := s.tx(ctx, func(tx *ent.Tx) error {
		var err error
		n, err = tx.HeldPost.Delete().
			Where(heldpost.StatusEQ(heldpost.StatusRejected), heldpost.HandledAtLT(s.Now().Add(-HeldKeep))).
			Exec(ctx)
		return err
	})
	return n, err
}
