package forum

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/aicheck"
	"sunkenstar/internal/ent/heldpost"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/pic"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/session"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
)

// ---- 处罚：禁言和封禁 ----

// ErrMuted 表示当前用户被禁言（或封禁）了：不能发帖、回帖、编辑、回应、举报。删除自己的帖子不受影响。
var ErrMuted = errors.New("forum: user muted")

// BannedError 是被封禁的用户登录时返回的错误，登录页用它告诉对方到什么时候解封、为什么。
type BannedError struct {
	Until  *time.Time // nil 表示永久
	Reason string
}

func (e *BannedError) Error() string { return "forum: user banned" }

// Restriction 是用户当前生效的处罚。
type Restriction struct {
	Kind   user.BanKind
	Until  *time.Time // nil 表示永久
	At     *time.Time
	By     *int
	Reason string
}

// Ban 表示封禁（不能登录），否则是禁言。
func (r *Restriction) Ban() bool { return r != nil && r.Kind == user.BanKindBan }

// RestrictionOf 返回 u 在 now 时刻生效的处罚，没有处罚或者已经到期时返回 nil。
func RestrictionOf(u *ent.User, now time.Time) *Restriction {
	if u == nil || u.BanKind == nil || (u.BanUntil != nil && !u.BanUntil.After(now)) {
		return nil
	}
	return &Restriction{Kind: *u.BanKind, Until: u.BanUntil, At: u.BanAt, By: u.BanBy, Reason: u.BanReason}
}

// Restriction 返回 u 现在生效的处罚。
func (s *Service) Restriction(u *ent.User) *Restriction { return RestrictionOf(u, s.Now()) }

// BanDurations 是处罚时长的选项。"forever" 是永久。
var BanDurations = []string{"1d", "3d", "7d", "30d", "forever"}

var banDurations = map[string]time.Duration{
	"1d":  24 * time.Hour,
	"3d":  3 * 24 * time.Hour,
	"7d":  7 * 24 * time.Hour,
	"30d": 30 * 24 * time.Hour,
}

// PurgeWindow 是处罚时"顺便删掉最近的帖子"往回看多久。
const PurgeWindow = 24 * time.Hour

const maxReason = 200 // 处罚理由、举报说明最多多少个字

// CanRestrict 表示 actor 能不能处罚 target：版主能处理普通成员，管理员还能处理版主；
// 谁都不能处理管理员，也不能处理自己。
func CanRestrict(actor, target *ent.User) bool {
	if !CanModerate(actor) || target == nil || IsDeleted(target) || actor.ID == target.ID {
		return false
	}
	switch target.Role {
	case user.RoleMember:
		return true
	case user.RoleModerator:
		return actor.Role == user.RoleAdmin
	}
	return false
}

// RestrictInput 是处罚表单。
type RestrictInput struct {
	Kind     user.BanKind
	Duration string // BanDurations 里的一个
	Reason   string
	Purge    bool // 同时删掉对方最近 24 小时发的帖子
	Raise    bool // 只加重：已经罚得一样重或者更重时不动，返回 ErrForbidden（批量处理用）
}

// Restrict 禁言或封禁一个用户，已有处罚时覆盖。封禁会让对方所有登录会话失效。
// 返回处理后的用户，以及顺便删掉了多少条帖子。
func (s *Service) Restrict(ctx context.Context, actor *ent.User, userID int, in RestrictInput) (*ent.User, int, error) {
	reason := strings.Join(strings.Fields(in.Reason), " ")
	fe := FormError{}
	if user.BanKindValidator(in.Kind) != nil {
		fe["kind"] = "err.forbidden"
	}
	d, ok := banDurations[in.Duration]
	if !ok && in.Duration != "forever" {
		fe["duration"] = "err.forbidden"
	}
	if utf8.RuneCountInString(reason) > maxReason {
		fe["reason"] = "err.reason_long"
	}
	if len(fe) > 0 {
		return nil, 0, fe
	}
	var u *ent.User
	purged := 0
	err := s.txAgain(ctx, func(tx *ent.Tx) error {
		now := s.Now()
		if in.Purge {
			if err := s.lockPurge(ctx, tx, userID, now.Add(-PurgeWindow)); err != nil {
				return err
			}
		}
		if err := s.lockUser(ctx, tx, userID); err != nil {
			return err
		}
		var err error
		u, err = tx.User.Get(ctx, userID)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !CanRestrict(actor, u) {
			return ErrForbidden
		}
		if in.Raise && punished(u, in.Kind, now, now.Add(d), ok) {
			return ErrForbidden
		}
		upd := tx.User.UpdateOneID(u.ID).
			SetBanKind(in.Kind).SetBanAt(now).SetBanBy(actor.ID).SetBanReason(truncate(reason, 600))
		if in.Duration == "forever" {
			upd.ClearBanUntil()
		} else {
			upd.SetBanUntil(now.Add(d))
		}
		if u, err = upd.Save(ctx); err != nil {
			return err
		}
		action := modlog.ActionUserMute
		if in.Kind == user.BanKindBan {
			action = modlog.ActionUserBan
			if _, err := tx.Session.Delete().Where(session.UserID(u.ID)).Exec(ctx); err != nil {
				return err
			}
		}
		detail := in.Duration
		if reason != "" {
			detail += " · " + reason
		}
		if err := s.writeLog(ctx, tx, actor, modLog{action: action, targetUser: u.ID, subject: u.Username, detail: detail}); err != nil {
			return err
		}
		if in.Purge {
			purged, err = s.purge(ctx, tx, actor, u, now)
		}
		return err
	})
	return u, purged, err
}

// punished 表示 u 现在的处罚已经不比新的轻：封禁着的不改成禁言，同一种的看谁更久。limited 为假表示新的没有期限。
func punished(u *ent.User, kind user.BanKind, now, until time.Time, limited bool) bool {
	if u.BanKind == nil || u.BanUntil != nil && !now.Before(*u.BanUntil) {
		return false
	}
	if *u.BanKind != kind {
		return *u.BanKind == user.BanKindBan
	}
	return u.BanUntil == nil || limited && !u.BanUntil.Before(until)
}

// purge 删掉 u 在 PurgeWindow 内发的帖子和楼中楼：1 楼连同整个主题一起删，其他楼层单独删；
// 还在等审核的、先藏起来等版主看的也删掉。
func (s *Service) purge(ctx context.Context, tx *ent.Tx, actor, u *ent.User, now time.Time) (int, error) {
	posts, err := tx.Post.Query().
		Where(post.AuthorID(u.ID), post.CreatedAtGTE(now.Add(-PurgeWindow)), post.DeletedAtIsNil()).
		WithThread().
		Order(post.ByID()).
		All(ctx)
	if err != nil {
		return 0, err
	}
	n, err := s.purgeComments(ctx, tx, actor, u, now.Add(-PurgeWindow), now)
	if err != nil {
		return 0, err
	}
	// 还在等审核的帖子没发出去过，直接删掉，也算在数里。
	held, err := tx.HeldPost.Delete().Where(heldpost.AuthorID(u.ID), heldpost.StatusEQ(heldpost.StatusPending)).Exec(ctx)
	if err != nil {
		return 0, err
	}
	n += held
	// 先删单独的楼层，再按版块的先后删主题：两个人同时被清理时，改版块主题数的先后要一样（见 locks.go）。
	slices.SortStableFunc(posts, func(a, b *ent.Post) int {
		at := func(p *ent.Post) int {
			if p.Floor > 1 || p.Edges.Thread == nil {
				return 0
			}
			return p.Edges.Thread.BoardID
		}
		return cmp.Compare(at(a), at(b))
	})
	for _, p := range posts {
		t := p.Edges.Thread
		if t.DeletedAt != nil {
			continue
		}
		if p.Floor == 1 {
			_, err = s.softDeleteThread(ctx, tx, actor, t)
		} else {
			_, err = s.softDeletePost(ctx, tx, actor, t, p)
		}
		if err != nil {
			return 0, err
		}
		n++
	}
	hid, err := s.purgeHidden(ctx, tx, actor, u)
	if err != nil {
		return 0, err
	}
	n += hid
	if n == 0 {
		return 0, nil
	}
	return n, s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionUserPurge, targetUser: u.ID, subject: u.Username, detail: strconv.Itoa(n)})
}

// Unrestrict 解除处罚。
func (s *Service) Unrestrict(ctx context.Context, actor *ent.User, userID int) (*ent.User, error) {
	return s.unrestrict(ctx, actor, userID, false)
}

// Unmute 只解除禁言，封禁着的返回 ErrForbidden（外接应用用）。
func (s *Service) Unmute(ctx context.Context, actor *ent.User, userID int) (*ent.User, error) {
	return s.unrestrict(ctx, actor, userID, true)
}

func (s *Service) unrestrict(ctx context.Context, actor *ent.User, userID int, muteOnly bool) (*ent.User, error) {
	var u *ent.User
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockUser(ctx, tx, userID); err != nil {
			return err
		}
		var err error
		u, err = tx.User.Get(ctx, userID)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !CanRestrict(actor, u) {
			return ErrForbidden
		}
		if u.BanKind == nil {
			return nil
		}
		active := RestrictionOf(u, s.Now())
		if muteOnly && active.Ban() {
			return ErrForbidden
		}
		if u, err = tx.User.UpdateOneID(u.ID).
			ClearBanKind().ClearBanUntil().ClearBanAt().ClearBanBy().SetBanReason("").
			Save(ctx); err != nil {
			return err
		}
		if active == nil {
			return nil // 已经到期了，只是顺手清掉，不记日志
		}
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionUserUnban, targetUser: u.ID, subject: u.Username, detail: string(active.Kind)})
	})
	return u, err
}

// Restricted 返回现在被禁言或封禁的用户，最近处理的在前。
func (s *Service) Restricted(ctx context.Context) ([]*ent.User, error) {
	return s.db.User.Query().
		Where(user.BanKindNotNil(), user.Or(user.BanUntilIsNil(), user.BanUntilGT(s.Now()))).
		Order(user.ByBanAt(entsql.OrderDesc()), user.ByID(entsql.OrderDesc())).
		Limit(500).
		All(ctx)
}

// ---- 举报 ----

// ReportReasons 是举报理由，按页面上显示的顺序。
var ReportReasons = []report.Reason{report.ReasonSpam, report.ReasonAbuse, report.ReasonIllegal, report.ReasonOther}

// Report 举报一层楼。不能举报自己的、已删除的楼层；理由选"其他"时要写说明。
// 同一个人对同一层楼已经有一条没处理的举报时，不再新建，直接返回那一条。
// 站长打开了"多人举报"时，举报的人够多就先藏起来（见 reporthide.go）。
func (s *Service) Report(ctx context.Context, reporter *ent.User, postID int, reason report.Reason, note string) (*ent.Report, error) {
	if err := s.CheckWrite(reporter); err != nil {
		return nil, err
	}
	note = strings.Join(strings.Fields(note), " ")
	fe := FormError{}
	if !slices.Contains(ReportReasons, reason) { // words 和 ai 只给系统自动举报用
		fe["reason"] = "err.report_reason"
	}
	switch {
	case utf8.RuneCountInString(note) > maxReason:
		fe["note"] = "err.reason_long"
	case reason == report.ReasonOther && note == "":
		fe["note"] = "err.report_note"
	}
	if len(fe) > 0 {
		return nil, fe
	}
	hide, err := s.ReportHide(ctx)
	if err != nil {
		return nil, err
	}
	var r *ent.Report
	err = s.tx(ctx, func(tx *ent.Tx) error {
		p, t, err := s.postAndThread(ctx, tx, postID, reporter)
		if err != nil {
			return err
		}
		if p.DeletedAt != nil || t.DeletedAt != nil {
			return ErrNotFound
		}
		if p.AuthorID == reporter.ID {
			return ErrForbidden
		}
		// 举报的人够多时会把它藏起来、扣楼主的经验，两个人一起按先后锁住（见 locks.go）。
		if err := s.lockUser(ctx, tx, reporter.ID, p.AuthorID); err != nil {
			return err
		}
		if err := s.lockAuthor(ctx, tx, reporter); err != nil {
			return err
		}
		r, err = tx.Report.Query().
			Where(report.PostID(p.ID), report.ReporterID(reporter.ID), report.StatusEQ(report.StatusOpen)).
			First(ctx)
		if err == nil || !ent.IsNotFound(err) {
			return err
		}
		r, err = tx.Report.Create().
			SetPostID(p.ID).SetReporterID(reporter.ID).
			SetReason(reason).SetNote(truncate(note, 600)).
			SetCreatedAt(s.Now()).
			Save(ctx)
		if err != nil {
			return err
		}
		s.emit(tx, Event{Kind: EventReport, ID: r.ID})
		return s.hideReported(ctx, tx, t, p, hide)
	})
	return r, err
}

// autoReport 给命中"标记"敏感词的楼层建一条系统举报（没有举报人），说明里写着命中的词。
// 和发帖、编辑在同一个事务里；这层楼已经有一条没处理的自动举报时不再建。
func (s *Service) autoReport(ctx context.Context, tx *ent.Tx, postID int, words []string) error {
	if len(words) == 0 {
		return nil
	}
	n, err := tx.Report.Query().
		Where(report.PostID(postID), report.ReasonEQ(report.ReasonWords), report.StatusEQ(report.StatusOpen)).
		Count(ctx)
	if err != nil || n > 0 {
		return err
	}
	r, err := tx.Report.Create().
		SetPostID(postID).SetReason(report.ReasonWords).
		SetNote(truncate(strings.Join(words, ", "), 600)).
		SetCreatedAt(s.Now()).
		Save(ctx)
	if err == nil {
		s.emit(tx, Event{Kind: EventReport, ID: r.ID})
	}
	return err
}

// ReportedBy 返回 userID 在这些楼层里举报过、还没处理的那些（楼层页上显示"已举报"）。
func (s *Service) ReportedBy(ctx context.Context, userID int, postIDs []int) (map[int]bool, error) {
	out := map[int]bool{}
	if userID == 0 || len(postIDs) == 0 {
		return out, nil
	}
	ids, err := s.db.Report.Query().
		Where(report.ReporterID(userID), report.PostIDIn(postIDs...), report.StatusEQ(report.StatusOpen)).
		Select(report.FieldPostID).
		Ints(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// reportScope 是 viewer 管得了的举报：全站版主和管理员看全部，版块版主只看自己版块的楼层，别人一条也没有。
func reportScope(viewer *ent.User) (predicate.Report, bool) {
	switch {
	case CanModerate(viewer):
		return report.StatusEQ(report.StatusOpen), true
	case IsModerator(viewer):
		return report.And(report.StatusEQ(report.StatusOpen),
			report.HasPostWith(post.HasThreadWith(thread.BoardIDIn(ModBoardIDs(viewer)...)))), true
	}
	return nil, false
}

// OpenReportCount 是 viewer 管得了的楼层里有几层还有没处理的举报，加上等着看的头像（导航栏上的数字）。
func (s *Service) OpenReportCount(ctx context.Context, viewer *ent.User) (int, error) {
	where, ok := reportScope(viewer)
	if !ok {
		return 0, nil
	}
	ids, err := s.db.Report.Query().
		Where(where).
		Unique(true).
		Select(report.FieldPostID).
		Ints(ctx)
	if err != nil {
		return 0, err
	}
	av, err := s.VeiledAvatars(ctx, viewer)
	return len(ids) + len(av), err
}

// ReportGroup 是举报队列里的一项：一层楼和它收到的所有没处理的举报。
type ReportGroup struct {
	Post    *ent.Post     // 带着主题（和版块）、作者
	Reports []*ent.Report // 带着举报人，最新的在前
}

// ReasonCount 是一种理由被举报了几次。
type ReasonCount struct {
	Reason report.Reason
	Count  int
}

// Hidden 表示这层楼现在是先藏起来的，等版主决定删掉还是放回去。
func (g ReportGroup) Hidden() bool { return Hidden(g.Post.Edges.Thread, g.Post) }

// Reasons 按 ReportReasons 的顺序（系统自动举报的排在最后：敏感词、AI、图片）统计每种理由的次数，没出现的不返回。
func (g ReportGroup) Reasons() []ReasonCount {
	var out []ReasonCount
	for _, reason := range append(slices.Clip(ReportReasons), report.ReasonWords, report.ReasonAi, report.ReasonImage) {
		n := 0
		for _, r := range g.Reports {
			if r.Reason == reason {
				n++
			}
		}
		if n > 0 {
			out = append(out, ReasonCount{reason, n})
		}
	}
	return out
}

// OpenReports 是举报队列最前面的 limit 层楼，见 ReportPage。
func (s *Service) OpenReports(ctx context.Context, viewer *ent.User, limit int) ([]ReportGroup, error) {
	groups, _, _, err := s.ReportPage(ctx, viewer, 1, limit)
	return groups, err
}

// ReportPage 返回 viewer 管得了的举报队列的一页：按楼层分组，最近被举报的在前，每页 per 层楼。
// 同时返回实际是第几页（处理完一页以后页数会变少，超过了就给最后一页）和一共有几层楼。
func (s *Service) ReportPage(ctx context.Context, viewer *ent.User, page, per int) ([]ReportGroup, int, int, error) {
	where, ok := reportScope(viewer)
	if !ok {
		return nil, 1, 0, ErrForbidden
	}
	type row struct {
		PostID int `sql:"post_id"`
		Last   int `sql:"last"`
	}
	var rows []row
	// 有人删掉的不用再处理（举报那时已经一起处理了）；先藏起来的还等着版主看，照样列出来。
	err := s.db.Report.Query().
		Where(where, report.HasPostWith(
			post.Or(post.DeletedAtIsNil(), post.DeletedByIsNil()),
			post.HasThreadWith(thread.Or(thread.DeletedAtIsNil(), thread.DeletedByIsNil())),
		)).
		GroupBy(report.FieldPostID).
		Aggregate(ent.As(ent.Max(report.FieldID), "last")).
		Scan(ctx, &rows)
	if err != nil {
		return nil, 1, 0, err
	}
	total := len(rows)
	page = max(1, min(page, (total+per-1)/per))
	slices.SortFunc(rows, func(a, b row) int { return b.Last - a.Last })
	rows = rows[(page-1)*per : min(page*per, total)]
	if len(rows) == 0 {
		return nil, page, total, nil
	}
	groups := make([]ReportGroup, len(rows))
	at := make(map[int]int, len(rows))
	ids := make([]int, len(rows))
	for i, r := range rows {
		at[r.PostID], ids[i] = i, r.PostID
	}
	posts, err := s.db.Post.Query().Where(post.IDIn(ids...)).
		WithAuthor().WithThread(func(q *ent.ThreadQuery) { q.WithBoard() }).All(ctx)
	if err != nil {
		return nil, 1, 0, err
	}
	for _, p := range posts {
		groups[at[p.ID]].Post = p
	}
	reps, err := s.db.Report.Query().Where(where, report.PostIDIn(ids...)).
		WithReporter().Order(report.ByID(entsql.OrderDesc())).All(ctx)
	if err != nil {
		return nil, 1, 0, err
	}
	for _, r := range reps {
		g := &groups[at[r.PostID]]
		g.Reports = append(g.Reports, r)
	}
	// 几次查询之间刚被处理掉的不列。
	groups = slices.DeleteFunc(groups, func(g ReportGroup) bool { return g.Post == nil || g.Post.Edges.Thread == nil || len(g.Reports) == 0 })
	return groups, page, total, nil
}

// DismissReports 忽略一层楼上所有没处理的举报（管得了这个版块的版主），返回忽略了几条。
// 这层楼是先藏起来的时，看过没问题就是要放回去：一起恢复。
func (s *Service) DismissReports(ctx context.Context, actor *ent.User, postID int) (int, error) {
	if !IsModerator(actor) {
		return 0, ErrForbidden
	}
	n := 0
	err := s.tx(ctx, func(tx *ent.Tx) error {
		p, t, err := s.postAndThread(ctx, tx, postID, actor)
		if err != nil {
			return err
		}
		if !CanModerateThread(actor, t) {
			return ErrForbidden
		}
		if n, err = tx.Report.Update().
			Where(report.PostID(p.ID), report.StatusEQ(report.StatusOpen)).
			SetStatus(report.StatusDismissed).SetHandledBy(actor.ID).SetHandledAt(s.Now()).
			Save(ctx); err != nil || n == 0 {
			return err
		}
		if Hidden(t, p) {
			if p.Floor == 1 {
				_, err = s.restoreThread(ctx, tx, actor, t)
			} else {
				_, err = s.restorePost(ctx, tx, actor, t, p)
			}
			if err != nil {
				return err
			}
			return s.picsBack(ctx, tx, actor, p, true)
		}
		if err := s.checkHandled(ctx, tx, actor, post.ID(p.ID), aicheck.StatusRestored); err != nil {
			return err
		}
		if err := s.picsBack(ctx, tx, actor, p, true); err != nil {
			return err
		}
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionReportDismiss, thread: t, floor: p.Floor, targetUser: p.AuthorID, detail: strconv.Itoa(n)})
	})
	return n, err
}

// resolveReports 把这些楼层没处理的举报标成已处理：楼层被删掉之后，它的举报也就处理完了。AI 标出来的也算有结果了。
func (s *Service) resolveReports(ctx context.Context, tx *ent.Tx, actor *ent.User, where predicate.Post) error {
	if err := s.picsDropped(ctx, tx, actor, where); err != nil {
		return err
	}
	err := tx.Report.Update().
		Where(report.StatusEQ(report.StatusOpen), report.HasPostWith(where)).
		SetStatus(report.StatusResolved).SetHandledBy(actor.ID).SetHandledAt(s.Now()).
		Exec(ctx)
	if err != nil {
		return err
	}
	return s.checkHandled(ctx, tx, actor, where, aicheck.StatusRemoved)
}

// softDeletePost 删掉主题 t 里的一层楼（不是 1 楼），并处理掉它的举报。t 要先锁住（见 threadTx）。
// actor 为空表示先藏起来（见 aicheck.go、reporthide.go）：不记是谁删的，举报留着等版主处理。
func (s *Service) softDeletePost(ctx context.Context, tx *ent.Tx, actor *ent.User, t *ent.Thread, p *ent.Post) (*ent.Post, error) {
	upd := tx.Post.UpdateOneID(p.ID).SetDeletedAt(s.Now())
	if actor != nil {
		upd.SetDeletedBy(actor.ID)
	}
	p, err := upd.Save(ctx)
	if err != nil {
		return nil, err
	}
	if !t.Anonymous {
		if err := s.revokeExp(ctx, tx, p.ID, 0, s.Now()); err != nil {
			return nil, err
		}
	}
	if !p.CreatedAt.Before(LastReplyAt(t)) {
		if err := s.lastPost(ctx, tx, t); err != nil {
			return nil, err
		}
	}
	s.tell(tx, HookDelete, Event{ThreadID: t.ID, Floor: p.Floor, ID: p.ID})
	if err := s.freePics(ctx, tx, pic.PostID(p.ID)); err != nil {
		return nil, err
	}
	if actor == nil {
		return p, nil
	}
	return p, s.resolveReports(ctx, tx, actor, post.ID(p.ID))
}

// lastPost 按还在的楼层重新记主题最后一次有人发言是什么时候、是谁：垃圾广告把一个老帖子顶了上来，
// 删掉它以后老帖子要回到原来的位置，列表上也不再写着发广告的人。t 要先锁住。
// 按发言的时间找，不按楼层号：从别的主题挪过来的楼层接在最后面，发言的时间可能更早（见 moveposts.go）。
func (s *Service) lastPost(ctx context.Context, tx *ent.Tx, t *ent.Thread) error {
	p, err := tx.Post.Query().
		Where(post.ThreadID(t.ID), post.Or(post.DeletedAtIsNil(), post.Floor(1))).
		Order(ent.Desc(post.FieldCreatedAt), ent.Desc(post.FieldFloor)).
		Select(post.FieldAuthorID, post.FieldCreatedAt).
		First(ctx)
	if err != nil {
		return err
	}
	upd := tx.Thread.UpdateOneID(t.ID).SetLastPosterID(p.AuthorID)
	if t.BumpedAt != nil && p.CreatedAt.Before(*t.BumpedAt) {
		upd.SetLastPostAt(*t.BumpedAt).SetRepliedAt(p.CreatedAt) // 最后一次发言以后楼主还顶过，还排在顶上去的地方
	} else {
		upd.SetLastPostAt(p.CreatedAt).ClearRepliedAt()
	}
	return upd.Exec(ctx)
}

// softDeleteThread 删掉整个主题：版块的主题数减一，主题里所有楼层的举报都算处理了。t 要先锁住（见 threadTx）。
// actor 为空的意思和 softDeletePost 一样。
func (s *Service) softDeleteThread(ctx context.Context, tx *ent.Tx, actor *ent.User, t *ent.Thread) (*ent.Thread, error) {
	upd := tx.Thread.UpdateOneID(t.ID).SetDeletedAt(s.Now())
	if actor != nil {
		upd.SetDeletedBy(actor.ID)
	}
	t, err := upd.Save(ctx)
	if err != nil {
		return nil, err
	}
	// 挂着的悬赏退给楼主。以后恢复了还是等着解决，只是没有悬赏了。
	if t.Help == HelpOpen && t.Bounty > 0 {
		if err := s.refundBounty(ctx, tx, t, s.Now()); err != nil {
			return nil, err
		}
		if t, err = tx.Thread.UpdateOneID(t.ID).SetBounty(0).ClearBountyUntil().Save(ctx); err != nil {
			return nil, err
		}
	}
	// 竞猜里押着的星砂也马上退回，不用等封盘以后过两周自动作废。先藏起来的不退：版主还可能放回去。
	if actor != nil {
		if err := s.voidDeleted(ctx, tx, actor, t); err != nil {
			return nil, err
		}
	}
	// 删主题只扣回发主题得的经验，里面别人的回帖不扣。先扣经验（锁用户）再改主题数（锁版块），先后见 locks.go。
	if !t.Anonymous {
		if first, err := firstPostID(ctx, tx, t.ID); err != nil {
			return nil, err
		} else if err := s.revokeExp(ctx, tx, first, 0, s.Now()); err != nil {
			return nil, err
		}
	}
	if err := tx.Board.UpdateOneID(t.BoardID).AddThreadCount(-1).Exec(ctx); err != nil {
		return nil, err
	}
	s.tell(tx, HookDelete, Event{ThreadID: t.ID})
	if err := s.freePics(ctx, tx, pic.ThreadID(t.ID)); err != nil {
		return nil, err
	}
	if actor == nil {
		return t, nil
	}
	return t, s.threadGone(ctx, tx, actor, t)
}

// threadGone 是主题被人删掉以后的收尾：里面所有楼层的举报都算处理了，藏起来的楼层也不用再看，算这个人删的。
func (s *Service) threadGone(ctx context.Context, tx *ent.Tx, actor *ent.User, t *ent.Thread) error {
	err := tx.Post.Update().
		Where(post.ThreadID(t.ID), post.DeletedAtNotNil(), post.DeletedByIsNil()).
		SetDeletedBy(actor.ID).
		Exec(ctx)
	if err != nil {
		return err
	}
	return s.resolveReports(ctx, tx, actor, post.ThreadID(t.ID))
}
