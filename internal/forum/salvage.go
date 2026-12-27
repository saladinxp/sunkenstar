package forum

import (
	"context"
	"errors"
	"fmt"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/salvage"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
)

// 今日沉星：论坛叫"沉星"，好帖子沉下去以后就没人看见了。每天从沉下去的帖子里挑一个最好的捞起来，
// 放到首页今日看点里一整天，楼主收到一条通知，第一次被捞起来时拿一枚"重见天日"勋章。
// 当天第一次有人打开首页时挑（挑过就记在 salvages 表里，当天不再变）；没有够格的就放宽一点再挑（见 looseSalvage），还没有那天就不捞。

const (
	// SalvageSunkDays 是最后一次回复过了几天才算沉下去了。
	SalvageSunkDays = 7
	// SalvageMinScore 是够格被捞的最低分数（见 SalvageScore）。
	SalvageMinScore = 6
	// SalvageLooseDays 是没有够格的帖子时放宽到几天。新站、人少的站一直凑不够上面两条，首页就一直没有沉星。
	SalvageLooseDays = 3
	// SalvageCooldownDays 是捞过的帖子多少天里不再捞。
	SalvageCooldownDays = 365
	// SalvageReplyCap 是打分时回复最多算几条：回复多只说明热闹，表态和收藏才说明好。
	SalvageReplyCap = 30
	// RecentSalvages 是排行榜页"往日沉星"列几天。
	RecentSalvages = 10
)

// SalvageScore 是一个主题值不值得捞：每个表态 2 分，每次收藏 3 分，每条回复 1 分（最多算 SalvageReplyCap 条）。
func SalvageScore(t *ent.Thread) int {
	return t.ReactionCount*2 + t.BookmarkCount*3 + min(t.ReplyCount, SalvageReplyCap)
}

// salvageScoreSQL 是 SalvageScore 的 SQL 写法（SQLite 和 PostgreSQL 都认），挑帖子时在数据库里排序。
func salvageScoreSQL(s *entsql.Selector) string {
	return fmt.Sprintf("(%s * 2 + %s * 3 + CASE WHEN %s > %d THEN %d ELSE %s END)",
		s.C(thread.FieldReactionCount), s.C(thread.FieldBookmarkCount),
		s.C(thread.FieldReplyCount), SalvageReplyCap, SalvageReplyCap, s.C(thread.FieldReplyCount))
}

// Salvaged 是被捞起来的一个主题。
type Salvaged struct {
	Day      string      // 哪天捞的，2006-01-02
	Thread   *ent.Thread // 带版块和作者
	SunkDays int         // 捞起时沉了几天
	Score    int
}

var errSalvageRace = errors.New("salvage race")

// TodaySalvage 是今天的沉星：今天已经捞过就是那一个，还没捞就现在挑一个。
// 没有够格的帖子、或者今天捞的帖子后来被删了时返回 nil。
func (s *Service) TodaySalvage(ctx context.Context) (*Salvaged, error) {
	now := s.Now()
	day := s.day(now)
	got, err := s.salvageOn(ctx, day)
	if err != nil || got != nil || s.gate.Frozen() {
		return liveSalvage(got), err // 正在切换服务器（写入冻结）时先不挑：解冻后或者到新站再挑
	}
	t, err := s.salvageCandidate(ctx, now, SalvageSunkDays, goodSalvage)
	if err == nil && t == nil {
		t, err = s.salvageCandidate(ctx, now, SalvageLooseDays, looseSalvage)
	}
	if err != nil || t == nil {
		return nil, err
	}
	sunk := int(now.Sub(LastReplyAt(t)).Hours() / 24)
	score := SalvageScore(t)
	err = s.tx(ctx, func(tx *ent.Tx) error {
		err := tx.Salvage.Create().SetDay(day).SetThreadID(t.ID).SetScore(score).SetSunkDays(sunk).SetCreatedAt(now).Exec(ctx)
		if ent.IsConstraintError(err) {
			return errSalvageRace // 两个请求同时挑：另一个已经捞好了
		}
		if err != nil {
			return err
		}
		return s.salvageNotify(ctx, tx, t, now)
	})
	if err != nil && !errors.Is(err, errSalvageRace) {
		return nil, err
	}
	got, err = s.salvageOn(ctx, day)
	return liveSalvage(got), err
}

// liveSalvage 去掉捞起来以后又被删掉、或者所在的版块不再是谁都能看的主题。
func liveSalvage(sv *Salvaged) *Salvaged {
	if sv == nil || sv.Thread == nil || sv.Thread.DeletedAt != nil || !BoardPublic(sv.Thread.Edges.Board) {
		return nil
	}
	return sv
}

// salvageOn 是某一天捞起来的主题，那天没捞过时返回 nil。
func (s *Service) salvageOn(ctx context.Context, day string) (*Salvaged, error) {
	sv, err := s.db.Salvage.Query().Where(salvage.Day(day)).
		WithThread(func(q *ent.ThreadQuery) { q.WithBoard().WithAuthor() }).
		Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &Salvaged{Day: sv.Day, Thread: sv.Edges.Thread, SunkDays: sv.SunkDays, Score: sv.Score}, nil
}

// goodSalvage 是平时的门槛：分数够 SalvageMinScore。
func goodSalvage(sel *entsql.Selector) {
	// 参数要交给构造器写：PostgreSQL 的占位符是 $1，原样的 ? 在那边是个运算符。
	sel.Where(entsql.P(func(b *entsql.Builder) { b.WriteString(salvageScoreSQL(sel) + " >= ").Arg(SalvageMinScore) }))
}

// looseSalvage 是放宽以后的门槛：有人理过（回复、表态、收藏有一样就行），或者加过精华、是管理员和版主发的。
// 没人理的新人帖不捞，免得把没人发现的广告捧上首页。
var looseSalvage = thread.Or(
	thread.ReactionCountGT(0), thread.BookmarkCountGT(0), thread.ReplyCountGT(0),
	thread.FeaturedAtNotNil(),
	thread.HasAuthorWith(user.RoleIn(user.RoleAdmin, user.RoleModerator)),
)

// salvageCandidate 挑今天要捞的主题：谁都能看的版块里，没删（1 楼也没删）、没置顶、楼主没被封禁、
// 最后一次回复在 days 天以前、SalvageCooldownDays 天里没捞过、过得了 bar 的主题里分数最高的；一样高时沉得久的优先。
func (s *Service) salvageCandidate(ctx context.Context, now time.Time, days int, bar predicate.Thread) (*ent.Thread, error) {
	hidden, err := s.hiddenFrom(ctx, 0)
	if err != nil {
		return nil, err
	}
	t, err := s.db.Thread.Query().
		Where(outside(hidden)...).
		Where(
			thread.DeletedAtIsNil(),
			thread.Pinned(false),
			thread.LastPostAtLT(now.AddDate(0, 0, -days)),
			thread.Not(thread.HasSalvagesWith(salvage.CreatedAtGT(now.AddDate(0, 0, -SalvageCooldownDays)))),
			thread.HasPostsWith(post.Floor(1), post.DeletedAtIsNil()),
			// 被封禁的人的帖子不捞（禁言的可以）
			thread.Not(thread.HasAuthorWith(user.BanKindEQ(user.BanKindBan), user.Or(user.BanUntilIsNil(), user.BanUntilGT(now)))),
			bar,
		).
		Order(
			func(sel *entsql.Selector) { sel.OrderExpr(entsql.Expr(salvageScoreSQL(sel) + " DESC")) },
			thread.ByLastPostAt(), thread.ByID(),
		).
		First(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	return t, err
}

// salvageNotify 在捞起来的事务里通知楼主（通知挂在 1 楼上，1 楼原来有通知时换成这条），
// 第一次被捞时发"重见天日"勋章（匿名主题不发）。
func (s *Service) salvageNotify(ctx context.Context, tx *ent.Tx, t *ent.Thread, now time.Time) error {
	op, err := tx.Post.Query().Where(post.ThreadID(t.ID), post.Floor(1)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := s.lockUser(ctx, tx, t.AuthorID); err != nil {
		return err
	}
	if gone, err := deletedUsers(ctx, tx, t.AuthorID); err != nil || gone[t.AuthorID] {
		return err // 楼主注销了：帖子照样捞起来，星砂、勋章和通知就不发了
	}
	// 匿名主题不发"重见天日"：往日沉星一天一个，勋章的日期一对就知道楼主是谁。星砂照发（流水只有自己看得到）。
	if !t.Anonymous {
		if err := s.award(ctx, tx, t.AuthorID, BadgeSalvaged, op.ID, now); err != nil {
			return err
		}
	}
	if _, err := s.changeCoins(ctx, tx, t.AuthorID, s.Points().CoinSalvage, coinlog.ReasonSalvage, coinEntry{postID: op.ID}, now); err != nil {
		return err
	}
	err = tx.Notification.Create().
		SetUserID(t.AuthorID).SetActorID(t.AuthorID).SetPostID(op.ID).
		SetKind(notification.KindSalvage).SetCreatedAt(now).
		OnConflictColumns(notification.FieldUserID, notification.FieldPostID).
		Update(func(u *ent.NotificationUpsert) {
			u.UpdateActorID().UpdateKind().UpdateCreatedAt().ClearCommentID().ClearReadAt()
		}).
		Exec(ctx)
	if err != nil {
		return err
	}
	s.emit(tx, Event{Kind: EventNotify, ActorID: t.AuthorID, Users: []int{t.AuthorID}})
	return nil
}

// ThreadSalvage 是这个主题最近一次被捞起来是哪天，没捞过时返回 ""。帖子页标题旁边的小标用。
func (s *Service) ThreadSalvage(ctx context.Context, threadID int) (string, error) {
	sv, err := s.db.Salvage.Query().Where(salvage.ThreadID(threadID)).
		Order(salvage.ByCreatedAt(entsql.OrderDesc())).
		First(ctx)
	if ent.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return sv.Day, nil
}

// RecentSalvaged 是最近捞起来的主题（不含今天，不含后来删掉的、不再是谁都能看的），最近的在前，最多 limit 个。
func (s *Service) RecentSalvaged(ctx context.Context, limit int) ([]Salvaged, error) {
	hidden, err := s.hiddenFrom(ctx, 0)
	if err != nil {
		return nil, err
	}
	svs, err := s.db.Salvage.Query().
		Where(salvage.DayLT(s.Today()), salvage.HasThreadWith(append(outside(hidden), thread.DeletedAtIsNil())...)).
		WithThread(func(q *ent.ThreadQuery) { q.WithBoard().WithAuthor() }).
		Order(salvage.ByDay(entsql.OrderDesc())).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Salvaged, 0, len(svs))
	for _, sv := range svs {
		out = append(out, Salvaged{Day: sv.Day, Thread: sv.Edges.Thread, SunkDays: sv.SunkDays, Score: sv.Score})
	}
	return out, nil
}
