package forum

import (
	"context"
	"slices"
	"strings"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/predicate"
)

// 管理日志怎么找：分类、谁做的、多久以内、搜用户名和标题和理由。

// 管理日志的分类。
const (
	LogAll     = "all"
	LogUser    = "user"
	LogPost    = "post"
	LogBoard   = "board"
	LogSetting = "setting" // 只有管理员看得到
)

// LogKinds 是全部分类，页面上按这个顺序列。
var LogKinds = []string{LogAll, LogUser, LogPost, LogBoard, LogSetting}

// logActions 是每一类有哪些操作。帖子类不用列：剩下的都是。
var logActions = map[string][]modlog.Action{
	LogUser: {
		modlog.ActionUserRole, modlog.ActionUserMute, modlog.ActionUserBan, modlog.ActionUserUnban, modlog.ActionUserPurge,
		modlog.ActionUserResetLink, modlog.ActionUserVerify, modlog.ActionUserTitle, modlog.ActionUserCoins, modlog.ActionUser2faOff,
		modlog.ActionUserAvatar, modlog.ActionUserAvatarOff, modlog.ActionUserAdd, modlog.ActionUserEmail, modlog.ActionUserDelete, modlog.ActionUserName,
		modlog.ActionBadgeGive, modlog.ActionBadgeTake, modlog.ActionVipGive, modlog.ActionVipTake,
		modlog.ActionUserSame, modlog.ActionUserSameNo, modlog.ActionUserSameUndo,
	},
	LogBoard: {
		modlog.ActionBoardAdd, modlog.ActionBoardEdit, modlog.ActionBoardDelete, modlog.ActionBoardModAdd, modlog.ActionBoardModRemove,
		modlog.ActionBoardGuestAdd, modlog.ActionBoardGuestRemove,
		modlog.ActionSectionAdd, modlog.ActionSectionEdit, modlog.ActionSectionDelete,
	},
	LogSetting: {modlog.ActionSetting, modlog.ActionNoticeSend, modlog.ActionNoticeRecall},
}

// LogActions 是管理日志里的全部操作。
func LogActions() []modlog.Action {
	return []modlog.Action{
		modlog.ActionThreadPin,
		modlog.ActionThreadUnpin,
		modlog.ActionThreadLock,
		modlog.ActionThreadUnlock,
		modlog.ActionThreadMove,
		modlog.ActionThreadDelete,
		modlog.ActionThreadRestore,
		modlog.ActionThreadPurge,
		modlog.ActionThreadEdit,
		modlog.ActionPostDelete,
		modlog.ActionPostRestore,
		modlog.ActionPostPurge,
		modlog.ActionPostEdit,
		modlog.ActionUserRole,
		modlog.ActionUserMute,
		modlog.ActionUserBan,
		modlog.ActionUserUnban,
		modlog.ActionUserPurge,
		modlog.ActionReportDismiss,
		modlog.ActionUserResetLink,
		modlog.ActionUserVerify,
		modlog.ActionCommentDelete,
		modlog.ActionUserTitle,
		modlog.ActionPollClose,
		modlog.ActionUserCoins,
		modlog.ActionUser2faOff,
		modlog.ActionWagerClose,
		modlog.ActionWagerSettle,
		modlog.ActionWagerVoid,
		modlog.ActionBoardModAdd,
		modlog.ActionBoardModRemove,
		modlog.ActionThreadFeature,
		modlog.ActionThreadUnfeature,
		modlog.ActionReviewApprove,
		modlog.ActionReviewReject,
		modlog.ActionHelpOpen,
		modlog.ActionHelpAccept,
		modlog.ActionHelpClose,
		modlog.ActionHelpDrop,
		modlog.ActionThreadTag,
		modlog.ActionUserAvatar,
		modlog.ActionUserAvatarOff,
		modlog.ActionUserAdd,
		modlog.ActionUserEmail,
		modlog.ActionBadgeGive,
		modlog.ActionBadgeTake,
		modlog.ActionPostMove,
		modlog.ActionThreadMerge,
		modlog.ActionThreadSlow,
		modlog.ActionThreadSlowOff,
		modlog.ActionThreadTimer,
		modlog.ActionThreadTimerOff,
		modlog.ActionThreadAutoLock,
		modlog.ActionThreadAutoUnlock,
		modlog.ActionPicsOff,
		modlog.ActionPicsOn,
		modlog.ActionPicClear,
		modlog.ActionPicRemove,
		modlog.ActionVipGive,
		modlog.ActionVipTake,
		modlog.ActionThreadTintOff,
		modlog.ActionUserDelete,
		modlog.ActionSetting,
		modlog.ActionBoardAdd,
		modlog.ActionBoardEdit,
		modlog.ActionBoardDelete,
		modlog.ActionSectionAdd,
		modlog.ActionSectionEdit,
		modlog.ActionSectionDelete,
		modlog.ActionUserName,
		modlog.ActionNoticeSend,
		modlog.ActionNoticeRecall,
		modlog.ActionBoardGuestAdd,
		modlog.ActionBoardGuestRemove,
		modlog.ActionUserSame,
		modlog.ActionUserSameNo,
		modlog.ActionUserSameUndo,
	}
}

// LogKindOf 是一种操作在哪一类。
func LogKindOf(a modlog.Action) string {
	for k, as := range logActions {
		if slices.Contains(as, a) {
			return k
		}
	}
	return LogPost
}

// LogFilter 是怎么找。
type LogFilter struct {
	Kind     string
	Query    string
	Pages    []string  // 搜的词对上了后台的哪几页（日志里存的是代号，不是页名，由网页层来对）
	Actions  []string  // 搜的词对上了哪几种操作
	Codes    []string  // 搜的词对上了哪几项设置（SetChange.Key）
	By       int       // 谁做的，0 是不限
	Of       int       // 对着谁，0 是不限
	Since    time.Time // 多久以内，零值是不限
	Before   int       // 只要比这一条更早的，0 是从最新的开始
	Settings bool      // 看得到"后台设置"这一类：只有管理员
}

// where 是这些条件，不看分类和翻到哪了。
func (f LogFilter) where() []predicate.ModLog {
	var ps []predicate.ModLog
	if !f.Settings {
		ps = append(ps, modlog.ActionNotIn(logActions[LogSetting]...))
	}
	if f.By > 0 {
		ps = append(ps, modlog.ActorID(f.By))
	}
	if f.Of > 0 {
		ps = append(ps, modlog.TargetUserID(f.Of))
	}
	if !f.Since.IsZero() {
		ps = append(ps, modlog.CreatedAtGTE(f.Since))
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		or := []predicate.ModLog{containsFold(modlog.FieldSubject, q), containsFold(modlog.FieldDetail, q)}
		if len(f.Pages) > 0 {
			or = append(or, modlog.And(modlog.ActionEQ(modlog.ActionSetting), modlog.SubjectIn(f.Pages...)))
		}
		if len(f.Actions) > 0 {
			as := make([]modlog.Action, len(f.Actions))
			for i, a := range f.Actions {
				as[i] = modlog.Action(a)
			}
			or = append(or, modlog.ActionIn(as...))
		}
		for _, c := range f.Codes {
			or = append(or, modlog.And(modlog.ActionEQ(modlog.ActionSetting), modlog.DetailContains(`"k":"`+c+`"`)))
		}
		ps = append(ps, modlog.Or(or...))
	}
	return ps
}

// kind 是分类的条件。
func (f LogFilter) kind() []predicate.ModLog {
	switch f.Kind {
	case LogPost:
		var not []modlog.Action
		for _, as := range logActions {
			not = append(not, as...)
		}
		return []predicate.ModLog{modlog.ActionNotIn(not...)}
	case LogUser, LogBoard, LogSetting:
		return []predicate.ModLog{modlog.ActionIn(logActions[f.Kind]...)}
	}
	return nil
}

// FindLogs 返回对得上的 limit 条管理日志，最新的在前，和是不是还有更早的。
func (s *Service) FindLogs(ctx context.Context, f LogFilter, limit int) ([]*ent.ModLog, bool, error) {
	q := s.db.ModLog.Query().Where(f.where()...).Where(f.kind()...)
	if f.Before > 0 {
		q.Where(modlog.IDLT(f.Before))
	}
	logs, err := q.WithActor().Order(modlog.ByID(entsql.OrderDesc())).Limit(limit + 1).All(ctx)
	if err != nil {
		return nil, false, err
	}
	if len(logs) > limit {
		return logs[:limit], true, nil
	}
	return logs, false, nil
}

// CountLogs 数每一类各有几条对得上的（不看 f.Kind）。
func (s *Service) CountLogs(ctx context.Context, f LogFilter) (map[string]int, error) {
	var rows []struct {
		Action modlog.Action `json:"action"`
		Count  int           `json:"count"`
	}
	err := s.db.ModLog.Query().Where(f.where()...).GroupBy(modlog.FieldAction).Aggregate(ent.Count()).Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}
	n := map[string]int{}
	for _, r := range rows {
		n[LogKindOf(r.Action)] += r.Count
		n[LogAll] += r.Count
	}
	return n, nil
}

// CountLogsIn 数 from 到 to 之间有几条对得上的，看 f.Kind。
func (s *Service) CountLogsIn(ctx context.Context, f LogFilter, from, to time.Time) (int, error) {
	return s.db.ModLog.Query().Where(f.where()...).Where(f.kind()...).Where(modlog.CreatedAtGTE(from), modlog.CreatedAtLT(to)).Count(ctx)
}

// LogActors 是在管理日志里出现过的操作人，按名字排。settings 为假时，只改过后台设置的不算。
func (s *Service) LogActors(ctx context.Context, settings bool) ([]*ent.User, error) {
	var ids []int
	if err := s.db.ModLog.Query().Where(LogFilter{Settings: settings}.where()...).GroupBy(modlog.FieldActorID).Scan(ctx, &ids); err != nil {
		return nil, err
	}
	us, err := s.UsersByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]*ent.User, 0, len(us))
	for id, u := range us {
		u.ID = id
		out = append(out, u)
	}
	slices.SortFunc(out, func(a, b *ent.User) int {
		return strings.Compare(strings.ToLower(a.Username), strings.ToLower(b.Username))
	})
	return out, nil
}
