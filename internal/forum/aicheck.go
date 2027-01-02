package forum

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ai"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/aicheck"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/setting"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
)

// 让 AI 看新人发的帖子是不是垃圾广告。站长在后台接上一家 AI（见 web/aicheck.go）才有，默认没有。
//
// 规则：
//   - 帖子照常马上发出去，AI 在后面看。发帖的事务里排好队（ai_checks），后台一条一条问，重启了接着问；
//   - 只看新人的：发过的帖子少于 Posts 篇，或者注册不满 Days 天。管理员、版主不看；先审后发里版主已经看过的不再看；
//   - 只看所有人都看得到的版块里的主题和回帖。登录才能看、只有版主能看的版块，楼中楼和私信，都不送给 AI；
//   - 觉得是广告时先藏起来（后台也可以选"不藏，只提醒"），同时在举报队列里放一条（理由是 ai），由版主决定：
//     删除就是确认，忽略（或者恢复）就是放回去，放回去时告诉作者。放回去过的以后不再查；
//   - 有别人回过的主题、挂着悬赏的求助不藏，只放进举报队列：藏掉会连别人的话一起不见，悬赏也要退；
//   - 站长可以写"站里的规矩"。违反规矩但不是广告的，只放进举报队列，不藏；
//   - "藏起来"就是软删除，只是不记是谁删的（deleted_by 为空），所以别的地方不用管它：列表、搜索、经验都和删掉一样。
//     作者在"我的待审核"里看得到，页面顶上也提醒；
//   - 作者改了帖子就重新查一次；问不成（对方不肯看、回得不对）就放过；等了 CheckMaxAge 还没轮到的也放过；
//   - 一天最多查 PerDay 条，免得有人刷屏把钱刷光，超过的不查。

// 觉得是广告时怎么办。
const (
	AIHide = "hide" // 先藏起来，等版主看
	AIFlag = "flag" // 不藏，只放进举报队列
)

const (
	aiKey     = "ai"      // 设置
	aiUsedKey = "ai.used" // 今天查了几条："2026-12-22 57"

	MaxAIPosts  = 100
	MaxAIDays   = 365
	MaxAIPerDay = 100000
	MaxAINotes  = 1000 // "站里的规矩"最多多少个字

	// CheckMaxAge 是排队最多排多久：AI 的服务断了一天，再去查昨天的帖子意义不大，人早看到了。
	CheckMaxAge = 24 * time.Hour
	// checkTries 是一条帖子最多问几次（回得不对时再问一次）。
	checkTries = 2
	// CheckKeep 是查完的记录留多久。
	CheckKeep = 90 * 24 * time.Hour
	// AIStatDays 是后台的统计看最近几天。
	AIStatDays = 30
)

// AISettings 是后台"AI 审查"里和接哪一家无关的设置，存在数据库里；接哪家、密钥在配置文件里（见 config.AISettings）。
type AISettings struct {
	Posts  int    `json:"posts"`                  // 发过的帖子少于这么多篇的查，0 表示不看这个
	Days   int    `json:"days"`                   // 注册不满这么多天的查，0 表示不看这个
	PerDay int    `json:"per_day"`                // 一天最多查几条
	Act    string `json:"act" log:"word:ai.act_"` // AIHide 或 AIFlag
	Notes  string `json:"notes,omitempty" log:"long"`
}

// AIDefaults 是没设置过时用的。
var AIDefaults = AISettings{Posts: 5, Days: 3, PerDay: 300, Act: AIHide}

// AISettings 返回现在的设置。
func (s *Service) AISettings(ctx context.Context) (AISettings, error) {
	raw, err := s.setting(ctx, aiKey)
	if err != nil || raw == "" {
		return AIDefaults, err
	}
	a := AIDefaults
	if err := json.Unmarshal([]byte(raw), &a); err != nil || a.Act != AIHide && a.Act != AIFlag {
		return AIDefaults, err
	}
	return a, nil
}

// CheckAISettings 检查后台填的设置，返回整理过的。
func CheckAISettings(a AISettings) (AISettings, error) {
	a.Notes = strings.TrimSpace(strings.ReplaceAll(a.Notes, "\r\n", "\n"))
	fe := FormError{}
	if a.Posts < 0 || a.Posts > MaxAIPosts {
		fe["posts"] = "err.ai_posts"
	}
	if a.Days < 0 || a.Days > MaxAIDays {
		fe["days"] = "err.ai_days"
	}
	if len(fe) == 0 && a.Posts == 0 && a.Days == 0 {
		fe["posts"] = "err.ai_new_empty"
	}
	if a.PerDay < 1 || a.PerDay > MaxAIPerDay {
		fe["per_day"] = "err.ai_per_day"
	}
	if a.Act != AIHide && a.Act != AIFlag {
		fe["act"] = "err.ai_act"
	}
	if utf8.RuneCountInString(a.Notes) > MaxAINotes {
		fe["notes"] = "err.ai_notes"
	}
	if len(fe) > 0 {
		return a, fe
	}
	return a, nil
}

// SetAISettings 保存设置，只有管理员能改。
func (s *Service) SetAISettings(ctx context.Context, actor *ent.User, a AISettings) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	a, err := CheckAISettings(a)
	if err != nil {
		return err
	}
	value := ""
	if a != AIDefaults {
		b, err := json.Marshal(a)
		if err != nil {
			return err
		}
		value = string(b)
	}
	old, _ := s.AISettings(ctx)
	return s.saveSettings(ctx, actor, "ai", SetDiff("ai", old, a), aiKey, value)
}

// ---- 发帖时：排队 ----

// Hidden 表示楼层 p（1 楼就是整个主题 t）是先藏起来的（AI 藏的，或者举报的人够多），还没有人处理。
func Hidden(t *ent.Thread, p *ent.Post) bool {
	if p.Floor == 1 {
		return t != nil && t.DeletedAt != nil && t.DeletedBy == nil
	}
	return p.DeletedAt != nil && p.DeletedBy == nil
}

// wouldCheck 说明 author 现在发的帖子要不要让 AI 看，不管发在哪个版块（见 checksIn）。
func (s *Service) wouldCheck(ctx context.Context, author *ent.User) (bool, error) {
	if !s.AIOn.Load() || author == nil || CanModerate(author) {
		return false, nil
	}
	a, err := s.AISettings(ctx)
	if err != nil {
		return false, err
	}
	return s.isNew(ctx, author, a.Posts, a.Days)
}

// checksIn 表示 author 发在版块 b 里的帖子可以送给 AI 看：谁都看得到的版块，而且他不是那里的版主。
func checksIn(author *ent.User, b *ent.Board) bool {
	return BoardPublic(b) && !CanModerateBoard(author, b.ID)
}

// queueCheck 把刚发的一层楼排进队里。和发帖在同一个事务里：帖子发成了就一定排上了。
func (s *Service) queueCheck(ctx context.Context, tx *ent.Tx, p *ent.Post) error {
	now := s.Now()
	err := tx.AICheck.Create().SetPostID(p.ID).SetAuthorID(p.AuthorID).SetQueuedAt(now).SetDueAt(now).SetCreatedAt(now).Exec(ctx)
	if err != nil {
		return err
	}
	s.emit(tx, Event{Kind: EventCheck})
	return nil
}

// recheck 是作者改了帖子：先发正常的、再改成广告也要查得到。查过的重新排队（不管他现在还是不是新人）；
// 没查过的，fresh（他现在还是新人）时才排。已经放进举报队列的不用再查，有人会看；版主看过没问题的也不再查。
func (s *Service) recheck(ctx context.Context, tx *ent.Tx, p *ent.Post, fresh bool) error {
	if !s.AIOn.Load() {
		return nil
	}
	c, err := tx.AICheck.Query().Where(aicheck.PostID(p.ID)).Only(ctx)
	if ent.IsNotFound(err) {
		if !fresh {
			return nil
		}
		return s.queueCheck(ctx, tx, p)
	}
	if err != nil {
		return err
	}
	switch c.Status {
	case aicheck.StatusPending, aicheck.StatusOk, aicheck.StatusSkipped, aicheck.StatusFailed:
	default:
		return nil
	}
	now := s.Now()
	err = tx.AICheck.UpdateOneID(c.ID).
		SetStatus(aicheck.StatusPending).AddRev(1).SetTries(0).SetReason("").SetQueuedAt(now).SetDueAt(now).
		Exec(ctx)
	if err != nil {
		return err
	}
	s.emit(tx, Event{Kind: EventCheck})
	return nil
}

// ---- 后台：一条一条问 ----

// CheckItem 是要问 AI 的一条。
type CheckItem struct {
	ID, Rev int
	PostID  int
	Post    ai.Post
}

// NextCheck 取出排在最前面的一条，没有了返回 nil。不用查了的（删了、放太久、版块不公开了、今天查够了）顺手记掉。
func (s *Service) NextCheck(ctx context.Context) (*CheckItem, error) {
	for {
		c, err := s.db.AICheck.Query().
			Where(aicheck.StatusEQ(aicheck.StatusPending)).
			WithPost(func(q *ent.PostQuery) {
				q.WithThread(func(q *ent.ThreadQuery) { q.WithBoard() })
			}).
			Order(aicheck.ByDueAt(), aicheck.ByID()).
			First(ctx)
		if ent.IsNotFound(err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		it := &CheckItem{ID: c.ID, Rev: c.Rev, PostID: c.PostID}
		useless, err := s.uselessCheck(ctx, c)
		if err != nil {
			return nil, err
		}
		if useless {
			if err := s.skip(ctx, it); err != nil {
				return nil, err
			}
			continue
		}
		p, t := c.Edges.Post, c.Edges.Post.Edges.Thread
		it.Post = ai.Post{Board: t.Edges.Board.Name, About: t.Edges.Board.Description, Body: p.Body}
		if p.Floor == 1 {
			it.Post.Title = t.Title
		} else {
			it.Post.Thread = t.Title
		}
		return it, nil
	}
}

func (s *Service) uselessCheck(ctx context.Context, c *ent.AICheck) (bool, error) {
	p := c.Edges.Post
	if p == nil || p.DeletedAt != nil || p.Edges.Thread == nil || p.Edges.Thread.DeletedAt != nil ||
		!BoardPublic(p.Edges.Thread.Edges.Board) || s.Now().Sub(c.QueuedAt) > CheckMaxAge {
		return true, nil
	}
	used, per, err := s.AIUsed(ctx)
	return used >= per, err
}

// AIUsed 是今天查了几条、一天最多查几条。
func (s *Service) AIUsed(ctx context.Context) (used, per int, err error) {
	a, err := s.AISettings(ctx)
	if err != nil {
		return 0, 0, err
	}
	raw, err := s.setting(ctx, aiUsedKey)
	return aiUsed(raw, s.day(s.Now())), a.PerDay, err
}

func aiUsed(raw, day string) int {
	d, n, ok := strings.Cut(raw, " ")
	if !ok || d != day {
		return 0
	}
	used, err := strconv.Atoi(n)
	if err != nil || used < 0 {
		return 0
	}
	return used
}

// skip 把一条记成不用查了。
func (s *Service) skip(ctx context.Context, it *CheckItem) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		return tx.AICheck.Update().Where(sameCheck(it)...).SetStatus(aicheck.StatusSkipped).SetCheckedAt(s.Now()).Exec(ctx)
	})
}

// FailCheck 是问过了、没问成：对方不肯看，或者回得不对。again 是排到最后再问一次（最多问 checkTries 次），
// 不然就算没查成，帖子不动。问的时候帖子又改过的不管，它已经重新排队了。没问成的也算在今天的条数里：对方多半照样收钱。
func (s *Service) FailCheck(ctx context.Context, it *CheckItem, again bool) error {
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.countCheck(ctx, tx); err != nil {
			return err
		}
		if again {
			n, err := tx.AICheck.Update().
				Where(append(sameCheck(it), aicheck.TriesLT(checkTries-1))...).
				AddTries(1).SetDueAt(s.Now()).
				Save(ctx)
			if err != nil || n > 0 {
				return err
			}
		}
		return tx.AICheck.Update().Where(sameCheck(it)...).SetStatus(aicheck.StatusFailed).SetCheckedAt(s.Now()).Exec(ctx)
	})
	s.forgetSetting(aiUsedKey)
	return err
}

// DelayCheck 是没问到（连不上、对方忙、密钥不对），和这条帖子没关系：挪到最后，等会儿再问，不算次数。
// 要是偏偏这一条老是问不成，也不会一直挡着后面的。
func (s *Service) DelayCheck(ctx context.Context, it *CheckItem) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		return tx.AICheck.Update().Where(sameCheck(it)...).SetDueAt(s.Now()).Exec(ctx)
	})
}

// sameCheck 认的是取出来时的那一条：帖子改过（rev 变了）、已经有结果的都不算。
func sameCheck(it *CheckItem) []predicate.AICheck {
	return []predicate.AICheck{aicheck.ID(it.ID), aicheck.Rev(it.Rev), aicheck.StatusEQ(aicheck.StatusPending)}
}

// FinishCheck 记下 AI 的回答：是广告就藏起来（或者只放进举报队列），返回最后是什么状态。
// 问的时候帖子改过、删掉了的，回答作废，只记用掉的 token。
func (s *Service) FinishCheck(ctx context.Context, it *CheckItem, v ai.Verdict) (aicheck.Status, error) {
	set, err := s.AISettings(ctx)
	if err != nil {
		return "", err
	}
	st := aicheck.StatusSkipped
	err = s.tx(ctx, func(tx *ent.Tx) error {
		st = aicheck.StatusSkipped
		p, t, err := s.postAndThread(ctx, tx, it.PostID, nil)
		gone := errors.Is(err, ErrNotFound) || errors.Is(err, ErrLogin) // 版块刚改成不公开的
		if err != nil && !gone {
			return err
		}
		c, err := tx.AICheck.Get(ctx, it.ID)
		if err != nil {
			return err
		}
		if err := s.countCheck(ctx, tx); err != nil {
			return err
		}
		now := s.Now()
		upd := tx.AICheck.UpdateOneID(c.ID).AddInTokens(v.In).AddOutTokens(v.Out)
		if c.Status != aicheck.StatusPending || c.Rev != it.Rev {
			return upd.Exec(ctx)
		}
		if !gone && p.DeletedAt == nil && t.DeletedAt == nil {
			if st, err = s.judge(ctx, tx, t, p, set, v); err != nil {
				return err
			}
		}
		return upd.SetStatus(st).SetReason(truncate(v.Reason, 600)).SetCheckedAt(now).Exec(ctx)
	})
	if err != nil {
		return "", err
	}
	s.forgetSetting(aiUsedKey)
	return st, nil
}

// judge 按 AI 的回答处理一层楼。t 已经锁住了。
func (s *Service) judge(ctx context.Context, tx *ent.Tx, t *ent.Thread, p *ent.Post, set AISettings, v ai.Verdict) (aicheck.Status, error) {
	if v.Kind != ai.Spam && v.Kind != ai.Rule {
		return aicheck.StatusOk, nil
	}
	r, err := tx.Report.Create().
		SetPostID(p.ID).SetReason(report.ReasonAi).SetNote(truncate(v.Reason, 600)).SetCreatedAt(s.Now()).
		Save(ctx)
	if err != nil {
		return "", err
	}
	s.emit(tx, Event{Kind: EventReport, ID: r.ID})
	if v.Kind != ai.Spam || set.Act != AIHide {
		return aicheck.StatusFlagged, nil
	}
	if ok, err := canTuck(ctx, tx, t, p); err != nil || !ok {
		return aicheck.StatusFlagged, err
	}
	return aicheck.StatusHidden, s.tuck(ctx, tx, t, p)
}

// canTuck 说明楼层 p 能不能由系统先藏起来：已经被采纳成答案的、有别人回过的主题、挂着悬赏的求助不能，
// 藏掉会连别人的话一起不见，悬赏也要退。t 要先锁住。
func canTuck(ctx context.Context, tx *ent.Tx, t *ent.Thread, p *ent.Post) (bool, error) {
	if p.Floor > 1 {
		return t.AnswerID == nil || *t.AnswerID != p.ID, nil
	}
	others, err := othersReplied(ctx, tx.Client(), t)
	return !others && t.Bounty == 0, err
}

// tuck 先把楼层 p（1 楼就是整个主题 t）藏起来，等版主看。t 要先锁住。
func (s *Service) tuck(ctx context.Context, tx *ent.Tx, t *ent.Thread, p *ent.Post) (err error) {
	if p.Floor > 1 {
		_, err = s.softDeletePost(ctx, tx, nil, t, p)
	} else {
		_, err = s.softDeleteThread(ctx, tx, nil, t)
	}
	return err
}

// countCheck 把今天问的次数加一。提交以后要 forgetSetting(aiUsedKey)。
func (s *Service) countCheck(ctx context.Context, tx *ent.Tx) error {
	return s.countUse(ctx, tx, aiUsedKey)
}

// countUse 把 key 这一项今天用的次数加一。后台一条一条问，不会有两个同时来加。
func (s *Service) countUse(ctx context.Context, tx *ent.Tx, key string) error {
	if err := s.lockSettings(ctx, tx, key); err != nil {
		return err
	}
	raw := ""
	row, err := tx.Setting.Query().Where(setting.Key(key)).Only(ctx)
	switch {
	case err == nil:
		raw = row.Value
	case !ent.IsNotFound(err):
		return err
	}
	day := s.day(s.Now())
	return s.putSetting(ctx, tx, key, day+" "+strconv.Itoa(aiUsed(raw, day)+1))
}

// ---- 版主处理以后 ----

// checkHandled 记下先藏起来的、AI 标出来的这些楼层，版主看过以后是删掉了还是没问题。
func (s *Service) checkHandled(ctx context.Context, tx *ent.Tx, actor *ent.User, where predicate.Post, st aicheck.Status) error {
	return tx.AICheck.Update().
		Where(aicheck.StatusIn(aicheck.StatusHidden, aicheck.StatusFlagged), aicheck.HasPostWith(where)).
		SetStatus(st).SetHandledBy(actor.ID).SetHandledAt(s.Now()).ClearSeenAt().
		Exec(ctx)
}

// putBack 是恢复一层楼时的收尾：先藏起来的（或者藏起来以后确认删了、现在又恢复的）记成没问题，以后不再查，
// AI 那条举报也算处理了（因为图片藏的是图片那条；因为举报多藏的，那些举报都算处理了），再告诉作者一声。没藏过的什么也不做。
func (s *Service) putBack(ctx context.Context, tx *ent.Tx, actor *ent.User, postID int) error {
	c, err := tx.AICheck.Query().
		Where(aicheck.PostID(postID), aicheck.StatusIn(aicheck.StatusHidden, aicheck.StatusRemoved)).
		Only(ctx)
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	now := s.Now()
	err = tx.AICheck.UpdateOneID(c.ID).
		SetStatus(aicheck.StatusRestored).SetHandledBy(actor.ID).SetHandledAt(now).
		Exec(ctx)
	if err != nil {
		return err
	}
	open := []predicate.Report{report.PostID(postID), report.StatusEQ(report.StatusOpen)}
	switch c.HiddenBy {
	case aicheck.HiddenByAi:
		open = append(open, report.ReasonEQ(report.ReasonAi))
	case aicheck.HiddenByImages:
		open = append(open, report.ReasonEQ(report.ReasonImage))
	}
	err = tx.Report.Update().
		Where(open...).
		SetStatus(report.StatusDismissed).SetHandledBy(actor.ID).SetHandledAt(now).
		Exec(ctx)
	if err != nil || c.AuthorID == actor.ID {
		return err
	}
	if gone, err := deletedUsers(ctx, tx, c.AuthorID); err != nil || gone[c.AuthorID] {
		return err
	}
	err = ignoreConflict(tx.Notification.Create().
		SetUserID(c.AuthorID).SetActorID(actor.ID).SetPostID(postID).
		SetKind(notification.KindApproved).SetCreatedAt(now).
		OnConflictColumns(notification.FieldUserID, notification.FieldPostID).
		DoNothing().
		Exec(ctx))
	if err != nil {
		return err
	}
	s.emit(tx, Event{Kind: EventNotify, ActorID: actor.ID, Users: []int{c.AuthorID}})
	return nil
}

// hiddenOf 是 userID 被先藏起来、还没人处理的楼层（1 楼看主题）。
func hiddenOf(userID int) predicate.Post {
	return post.And(post.AuthorID(userID), post.Or(
		post.And(post.DeletedAtNotNil(), post.DeletedByIsNil()),
		post.And(post.Floor(1), post.HasThreadWith(thread.DeletedAtNotNil(), thread.DeletedByIsNil())),
	))
}

// purgeHidden 是清理一个人的帖子时，把先藏起来的那些都确认删掉，不管是什么时候发的。返回有几条。
func (s *Service) purgeHidden(ctx context.Context, tx *ent.Tx, actor, u *ent.User) (int, error) {
	ps, err := tx.Post.Query().Where(hiddenOf(u.ID)).WithThread().Order(post.ByID()).All(ctx)
	if err != nil {
		return 0, err
	}
	for _, p := range ps {
		if t := p.Edges.Thread; p.Floor == 1 && t != nil {
			if err := tx.Thread.UpdateOneID(t.ID).SetDeletedBy(actor.ID).Exec(ctx); err != nil {
				return 0, err
			}
			if err := s.threadGone(ctx, tx, actor, t); err != nil {
				return 0, err
			}
			continue
		}
		if err := tx.Post.UpdateOneID(p.ID).SetDeletedBy(actor.ID).Exec(ctx); err != nil {
			return 0, err
		}
		if err := s.resolveReports(ctx, tx, actor, post.ID(p.ID)); err != nil {
			return 0, err
		}
	}
	return len(ps), nil
}

// IsHidden 说明楼层 postID 现在是不是先藏起来的、还等着版主看。
func (s *Service) IsHidden(ctx context.Context, postID int) (bool, error) {
	return s.db.AICheck.Query().Where(aicheck.PostID(postID), aicheck.StatusEQ(aicheck.StatusHidden)).Exist(ctx)
}

// HiddenCheck 是一层先藏起来的楼。
type HiddenCheck struct {
	PostID  int
	Reason  string // AI 说的理由
	Reports int    // 几个人举报以后藏的，0 就是 AI、图片审查藏的
	Images  bool   // 因为图片藏的
}

// HiddenIn 是主题 t 里现在藏着的楼层，键是楼层号（1 就是整个主题）。帖子页上给版主看。
func (s *Service) HiddenIn(ctx context.Context, t *ent.Thread) (map[int]HiddenCheck, error) {
	cs, err := s.db.AICheck.Query().
		Where(aicheck.StatusEQ(aicheck.StatusHidden), aicheck.HasPostWith(post.ThreadID(t.ID))).
		WithPost(func(q *ent.PostQuery) { q.Select(post.FieldFloor) }).
		All(ctx)
	if err != nil {
		return nil, err
	}
	var many []int
	for _, c := range cs {
		if c.HiddenBy == aicheck.HiddenByReports {
			many = append(many, c.PostID)
		}
	}
	reps := map[int]int{}
	if len(many) > 0 {
		ids, err := s.db.Report.Query().
			Where(report.PostIDIn(many...), report.ReporterIDNotNil(), report.StatusEQ(report.StatusOpen)).
			Select(report.FieldPostID).
			Ints(ctx)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			reps[id]++
		}
	}
	out := make(map[int]HiddenCheck, len(cs))
	for _, c := range cs {
		h := HiddenCheck{PostID: c.PostID, Reason: c.Reason}
		if c.HiddenBy == aicheck.HiddenByReports {
			h.Reason, h.Reports = "", max(reps[c.PostID], 1) // AI 看过、觉得没事的也写着理由，不给版主看
		}
		if c.HiddenBy == aicheck.HiddenByImages {
			h.Reason, h.Images = "", true
		}
		out[c.Edges.Post.Floor] = h
	}
	return out, nil
}

// ---- 作者 ----

// mineHidden 是 u 被藏起来的帖子：还在等版主看的，和版主看过以后删掉了的。
func mineHidden(u *ent.User) predicate.AICheck {
	return aicheck.And(aicheck.AuthorID(u.ID), aicheck.Or(
		aicheck.StatusEQ(aicheck.StatusHidden),
		aicheck.And(aicheck.StatusEQ(aicheck.StatusRemoved), aicheck.HandledByNEQ(u.ID)),
	))
}

// HiddenBy 是 u 自己被先藏起来的帖子，最新的在前，带着楼层、主题和版块。版主确认删掉的也列出来，HeldKeep 以后不列。
func (s *Service) HiddenBy(ctx context.Context, u *ent.User) ([]*ent.AICheck, error) {
	if u == nil {
		return nil, nil
	}
	return s.db.AICheck.Query().
		Where(mineHidden(u), aicheck.CheckedAtGT(s.Now().Add(-HeldKeep))).
		WithPost(func(q *ent.PostQuery) {
			q.WithThread(func(q *ent.ThreadQuery) { q.WithBoard() })
		}).
		Order(aicheck.ByID(entsql.OrderDesc())).
		Limit(heldListMax).
		All(ctx)
}

// HiddenCounts 是 u 还在等版主看的有几条、刚被藏起来他还不知道的有几条、刚被删掉他还不知道的有几条。
func (s *Service) HiddenCounts(ctx context.Context, u *ent.User) (waiting, hidden, removed int, err error) {
	if u == nil {
		return 0, 0, 0, nil
	}
	cs, err := s.db.AICheck.Query().
		Where(mineHidden(u), aicheck.CheckedAtGT(s.Now().Add(-HeldKeep))).
		Select(aicheck.FieldStatus, aicheck.FieldSeenAt).
		All(ctx)
	if err != nil {
		return 0, 0, 0, err
	}
	for _, c := range cs {
		switch {
		case c.Status == aicheck.StatusHidden:
			waiting++
			if c.SeenAt == nil {
				hidden++
			}
		case c.SeenAt == nil:
			removed++
		}
	}
	return waiting, hidden, removed, nil
}

// MarkHiddenSeen 把 u 被藏起来的帖子都记成知道了（打开"我的待审核"时）。
func (s *Service) MarkHiddenSeen(ctx context.Context, u *ent.User) error {
	if u == nil {
		return nil
	}
	n, err := s.db.AICheck.Query().Where(mineHidden(u), aicheck.SeenAtIsNil()).Count(ctx)
	if err != nil || n == 0 {
		return err
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		return tx.AICheck.Update().Where(mineHidden(u), aicheck.SeenAtIsNil()).SetSeenAt(s.Now()).Exec(ctx)
	})
}

// ---- 后台 ----

// AIStats 是最近 AIStatDays 天的统计。
type AIStats struct {
	Checked  int // 查了几条
	Caught   int // 其中觉得有问题的（藏起来的、标出来的）
	Removed  int // 版主确认删掉的
	Restored int // 版主说没问题的
	Open     int // 还等着看的
	Missed   int // 没查成、没轮到的
	Waiting  int // 排着队的
	In, Out  int // 一共用了多少 token
}

// AIStats 数一数最近 AIStatDays 天查得怎么样。
func (s *Service) AIStats(ctx context.Context) (AIStats, error) {
	var rows []struct {
		Status aicheck.Status `json:"status"`
		N      int            `json:"n"`
		In     int            `json:"in"`
		Out    int            `json:"out"`
	}
	// 因为举报多藏的不算 AI 找出来的（它自己也标出来过的才算）；问过 AI 的，算查过、算用掉的 token。
	recent := aicheck.QueuedAtGT(s.Now().AddDate(0, 0, -AIStatDays))
	byAI := aicheck.Or(aicheck.HiddenByEQ(aicheck.HiddenByAi), aicheck.HasPostWith(post.HasReportsWith(report.ReasonEQ(report.ReasonAi))))
	err := s.db.AICheck.Query().
		Where(recent, byAI).
		GroupBy(aicheck.FieldStatus).
		Aggregate(ent.As(ent.Count(), "n"), ent.As(ent.Sum(aicheck.FieldInTokens), "in"), ent.As(ent.Sum(aicheck.FieldOutTokens), "out")).
		Scan(ctx, &rows)
	var a AIStats
	if err != nil {
		return a, err
	}
	others, err := s.db.AICheck.Query().
		Where(recent, aicheck.Not(byAI), aicheck.OutTokensGT(0)).
		Select(aicheck.FieldInTokens, aicheck.FieldOutTokens).
		All(ctx)
	if err != nil {
		return a, err
	}
	for _, c := range others {
		a.Checked, a.In, a.Out = a.Checked+1, a.In+c.InTokens, a.Out+c.OutTokens
	}
	for _, r := range rows {
		a.In, a.Out = a.In+r.In, a.Out+r.Out
		switch r.Status {
		case aicheck.StatusPending:
			a.Waiting += r.N
		case aicheck.StatusOk:
			a.Checked += r.N
		case aicheck.StatusHidden, aicheck.StatusFlagged:
			a.Checked, a.Open = a.Checked+r.N, a.Open+r.N
		case aicheck.StatusRemoved:
			a.Checked, a.Removed = a.Checked+r.N, a.Removed+r.N
		case aicheck.StatusRestored:
			a.Checked, a.Restored = a.Checked+r.N, a.Restored+r.N
		case aicheck.StatusSkipped, aicheck.StatusFailed:
			a.Missed += r.N
		}
	}
	a.Caught = a.Open + a.Removed + a.Restored
	return a, nil
}

// CleanupChecks 删掉太久以前的记录（关掉 AI 时还排着队的也算）。还等着版主看的留着。
func (s *Service) CleanupChecks(ctx context.Context) (int, error) {
	n := 0
	old := s.Now().Add(-CheckKeep)
	err := s.tx(ctx, func(tx *ent.Tx) error {
		var err error
		n, err = tx.AICheck.Delete().
			Where(aicheck.QueuedAtLT(old), aicheck.StatusNotIn(aicheck.StatusHidden, aicheck.StatusFlagged),
				aicheck.Or(aicheck.CheckedAtIsNil(), aicheck.CheckedAtLT(old))). // 很久以后才因为举报藏起来的，从那时算
			Exec(ctx)
		return err
	})
	return n, err
}
