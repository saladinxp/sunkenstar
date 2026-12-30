package forum

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/aicheck"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/user"
)

// 举报够多先藏起来：好几个人举报同一层楼时，不等版主来，先藏起来。默认关着，站长在后台"多人举报"里填人数。
//
// 规则：
//   - 一层楼上还没处理的举报，来自 People 个不同的人时就藏。系统自动的（敏感词、AI）不算人数；
//     注册不满 Days 天的、现在被禁言或封禁的、已经注销的人不算，免得有人注册一堆小号来藏别人的帖子；
//     老是报错的也不算（开着 SkipWrong 时，见 WrongReporters）；
//   - 版主看过、点过忽略或者放回去的不再藏，除非作者后来又改了；
//   - 管理员、全站版主、这个版块的版主发的不藏；置顶的、精华的主题不藏（版主看过才会置顶）；
//     挂着悬赏的求助、采纳了的答案不藏，和 AI 审查一样；
//   - 有别人回过的主题，举报的人要比回帖的人多才藏：藏掉主题会连别人的话一起不见，
//     热闹的主题不该几个人就能藏掉，而广告底下往往只有一两句"已举报"（举报了又回帖的人不算回帖的）；
//   - 不藏的照样在举报队列里。藏起来的意思和 AI 审查完全一样，记在同一张表里（ai_checks，hidden_by 是 reports），
//     放回去、确认删除、作者看得到、通知作者都用那边的，见 aicheck.go。

const (
	reportHideKey = "report_hide"

	// MinReportHide 是最少几个人举报才能藏：一个人说了不算。
	MinReportHide     = 2
	MaxReportHide     = 100
	MaxReportHideDays = 365

	// 半年里有 WrongMin 次以上举报版主处理过、其中八成看了没问题，就是老是报错的。
	WrongMin     = 5
	wrongPercent = 80
	wrongWindow  = 180 * 24 * time.Hour
)

// ReportHide 是后台"多人举报"的设置。
type ReportHide struct {
	People int `json:"people"` // 几个不同的人举报就先藏起来，0 表示不藏
	Days   int `json:"days"`   // 注册不满这么多天的人举报不算，0 表示都算

	SkipWrong bool `json:"skip_wrong"` // 老是报错的人举报不算
}

// ReportHideDefault 是没设置过时用的：不藏。以前存过的没有 skip_wrong，照这里的算开着。
var ReportHideDefault = ReportHide{Days: 3, SkipWrong: true}

// ReportHide 返回现在的设置。
func (s *Service) ReportHide(ctx context.Context) (ReportHide, error) {
	raw, err := s.setting(ctx, reportHideKey)
	if err != nil || raw == "" {
		return ReportHideDefault, err
	}
	h := ReportHideDefault
	if err := json.Unmarshal([]byte(raw), &h); err != nil {
		return ReportHideDefault, err
	}
	return h, nil
}

// SetReportHide 保存设置，只有管理员能改。
func (s *Service) SetReportHide(ctx context.Context, actor *ent.User, h ReportHide) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	fe := FormError{}
	if h.People != 0 && (h.People < MinReportHide || h.People > MaxReportHide) {
		fe["people"] = "err.rephide_people"
	}
	if h.Days < 0 || h.Days > MaxReportHideDays {
		fe["days"] = "err.review_days"
	}
	if len(fe) > 0 {
		return fe
	}
	value := ""
	if h != ReportHideDefault {
		b, err := json.Marshal(h)
		if err != nil {
			return err
		}
		value = string(b)
	}
	old, _ := s.ReportHide(ctx)
	return s.saveSettings(ctx, actor, "rephide", SetDiff("report_hide", old, h), reportHideKey, value)
}

// hideReported 在楼层 p 刚收到一条举报以后，看看举报的人够不够多，够了就先藏起来。t 要先锁住。
func (s *Service) hideReported(ctx context.Context, tx *ent.Tx, t *ent.Thread, p *ent.Post, set ReportHide) error {
	if set.People < MinReportHide {
		return nil
	}
	if p.Floor == 1 && (t.Pinned || t.FeaturedAt != nil || t.Bounty > 0) || t.AnswerID != nil && *t.AnswerID == p.ID {
		return nil
	}
	us, err := tx.User.Query().
		Where(user.HasReportsWith(report.PostID(p.ID), report.StatusEQ(report.StatusOpen)), user.DeletedAtIsNil()).
		All(ctx)
	if err != nil {
		return err
	}
	var who []int
	for _, u := range us {
		if !s.youngerThan(u, set.Days) && s.Restriction(u) == nil {
			who = append(who, u.ID)
		}
	}
	if len(who) < set.People {
		return nil
	}
	if set.SkipWrong {
		wrong, err := wrongReporters(ctx, tx.Report, who, s.Now())
		if err != nil {
			return err
		}
		who = slices.DeleteFunc(who, func(id int) bool { return wrong[id].Bad() })
		if len(who) < set.People {
			return nil
		}
	}
	author, err := tx.User.Get(ctx, p.AuthorID)
	if err != nil || CanModerateBoard(author, t.BoardID) {
		return err
	}
	if ok, err := reviewedFine(ctx, tx, p); err != nil || ok {
		return err
	}
	if p.Floor == 1 {
		others, err := tx.Post.Query().
			Where(post.ThreadID(t.ID), post.FloorGT(1), post.DeletedAtIsNil(), post.AuthorIDNEQ(t.AuthorID), post.AuthorIDNotIn(who...)).
			Unique(true).
			Limit(len(who)).
			Select(post.FieldAuthorID).
			Ints(ctx)
		if err != nil || len(others) >= len(who) {
			return err
		}
	}
	if err := s.markReportHidden(ctx, tx, p); err != nil {
		return err
	}
	if p.Floor > 1 {
		_, err = s.softDeletePost(ctx, tx, nil, t, p)
	} else {
		_, err = s.softDeleteThread(ctx, tx, nil, t)
	}
	return err
}

// ReportRecord 是一个人半年里举报得准不准：版主处理过几次，其中几次看了没问题。
type ReportRecord struct{ All, Wrong int }

// Bad 表示老是报错。
func (r ReportRecord) Bad() bool {
	return r.All >= WrongMin && r.Wrong*100 >= r.All*wrongPercent
}

// WrongReporters 是这些人里老是报错的，不是的不在里面。
func (s *Service) WrongReporters(ctx context.Context, ids []int) (map[int]ReportRecord, error) {
	m, err := wrongReporters(ctx, s.db.Report, ids, s.Now())
	for id, r := range m {
		if !r.Bad() {
			delete(m, id)
		}
	}
	return m, err
}

// wrongReporters 数这些人半年里被处理过的举报。
func wrongReporters(ctx context.Context, c *ent.ReportClient, ids []int, now time.Time) (map[int]ReportRecord, error) {
	out := map[int]ReportRecord{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []struct {
		User   int           `json:"reporter_id"`
		Status report.Status `json:"status"`
		Count  int           `json:"count"`
	}
	err := c.Query().
		Where(report.ReporterIDIn(ids...), report.StatusNEQ(report.StatusOpen), report.HandledAtGTE(now.Add(-wrongWindow))).
		GroupBy(report.FieldReporterID, report.FieldStatus).Aggregate(ent.Count()).Scan(ctx, &rows)
	for _, r := range rows {
		x := out[r.User]
		x.All += r.Count
		if r.Status == report.StatusDismissed {
			x.Wrong += r.Count
		}
		out[r.User] = x
	}
	return out, err
}

// reviewedFine 说明版主看过楼层 p 现在的内容、觉得没问题：忽略过它的举报，或者放回去过，后来作者没再改。
func reviewedFine(ctx context.Context, tx *ent.Tx, p *ent.Post) (bool, error) {
	reps := tx.Report.Query().Where(report.PostID(p.ID), report.StatusEQ(report.StatusDismissed))
	back := tx.AICheck.Query().Where(aicheck.PostID(p.ID), aicheck.StatusEQ(aicheck.StatusRestored))
	if p.EditedAt != nil {
		reps.Where(report.HandledAtGTE(*p.EditedAt))
		back.Where(aicheck.HandledAtGTE(*p.EditedAt))
	}
	ok, err := reps.Exist(ctx)
	if err != nil || ok {
		return ok, err
	}
	return back.Exist(ctx)
}

// markReportHidden 记下楼层 p 是因为举报多藏起来的。让 AI 看过的（或者还排着队的）改那一行：排着的不用再问了。
func (s *Service) markReportHidden(ctx context.Context, tx *ent.Tx, p *ent.Post) error {
	now := s.Now()
	n, err := tx.AICheck.Update().Where(aicheck.PostID(p.ID)).
		SetStatus(aicheck.StatusHidden).SetHiddenBy(aicheck.HiddenByReports).SetCheckedAt(now).
		ClearSeenAt().ClearHandledBy().ClearHandledAt().
		Save(ctx)
	if err != nil || n > 0 {
		return err
	}
	return tx.AICheck.Create().
		SetPostID(p.ID).SetAuthorID(p.AuthorID).
		SetStatus(aicheck.StatusHidden).SetHiddenBy(aicheck.HiddenByReports).SetCheckedAt(now).
		SetQueuedAt(now).SetDueAt(now).SetCreatedAt(now).
		Exec(ctx)
}
