package forum

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/checkin"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/comment"
	"sunkenstar/internal/ent/explog"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
)

// 签到、经验值、等级和头衔。
//
// 经验从这几处来：每天签到（5 点，连续签到每天多 1 点，最多 10 点）；发主题 5 点、回帖 2 点、楼中楼 1 点，
// 发帖这几样加起来每天最多 50 点，免得刷帖升级。帖子被删（自己删或者版主删）时把那一楼得的经验扣回去，
// 恢复时还回来。每次加减都记一条经验流水（exp_logs），用户表上的 exp 是流水的和。
//
// 匿名主题里发主题、回帖、楼中楼都不给经验，删帖、恢复也不扣不还：经验是公开的（个人主页、排行榜），
// 盯着谁刚好多了 5 点、2 点，和匿名版的新帖一对时间就知道是谁发的。升级的星砂跟着经验走，也就没有。
//
// "每天"按站点时区（SUNKENSTAR_TIMEZONE，Service.Loc）算。

const (
	ExpCheckin      = 5  // 签到的基础经验
	ExpStreakBonus  = 5  // 连续签到每天多 1 点，最多多这么多
	ExpThread       = 5  // 发主题
	ExpReply        = 2  // 回帖
	ExpComment      = 1  // 楼中楼
	ExpDailyPostCap = 50 // 发主题、回帖、楼中楼每天最多得这么多

	TitleMinLevel = 6  // 到这一级能自己设头衔
	TitleMaxWidth = 20 // 头衔最长多宽：汉字、假名、全角符号和表情算 2，其他算 1（10 个汉字或 20 个字母）
)

var (
	ErrCheckedIn = errors.New("forum: already checked in today")
	ErrTitle     = errors.New("forum: title not allowed")
)

// levelExp 是每一级的起点经验：Lv1 从 0 开始，Lv20 是满级。每天签到加发帖最多得 60 点：天天拿满，Lv12 要三个月，
// 满级要两年零三个月；每天得 30 点左右的（签到再回几帖）要四五年。前面升得快，新来的人很快就有变化，后面越来越慢。
//
// 只往后加，不要改前面的：改了老用户会掉级，版块的等级门槛、头像框的等级要求也跟着变。
var levelExp = []int{
	0, 20, 60, 150, 300, 500, 800, 1200, 1800, 2600, 3600, 5000, // Lv1–12
	7000, 9500, 12500, 16500, 22000, 29000, 38000, 50000, // Lv13–20
}

// MaxLevel 是满级。
var MaxLevel = len(levelExp)

// Level 是按经验算出来的等级。
type Level struct {
	N    int // 第几级，从 1 开始
	Exp  int // 现在的经验
	Min  int // 这一级的起点
	Next int // 下一级的起点；满级时是 0
}

// LevelOf 返回 exp 对应的等级。
func LevelOf(exp int) Level {
	exp = max(exp, 0)
	n := 1
	for n < len(levelExp) && exp >= levelExp[n] {
		n++
	}
	l := Level{N: n, Exp: exp, Min: levelExp[n-1]}
	if n < len(levelExp) {
		l.Next = levelExp[n]
	}
	return l
}

// LevelMin 是第 n 级的起点经验（个人主页的等级表用），n 超出 1 到 MaxLevel 时按最近的一级算。
func LevelMin(n int) int { return levelExp[min(max(n, 1), MaxLevel)-1] }

// Max 表示满级了。
func (l Level) Max() bool { return l.Next == 0 }

// Need 是升到下一级还差多少经验；满级时是 0。
func (l Level) Need() int {
	if l.Max() {
		return 0
	}
	return l.Next - l.Exp
}

// Gained 是这一级里已经攒了多少；Span 是这一级一共要攒多少（进度条用）。满级时进度条是满的。
func (l Level) Gained() int {
	if l.Max() {
		return 1
	}
	return l.Exp - l.Min
}

func (l Level) Span() int {
	if l.Max() {
		return 1
	}
	return l.Next - l.Min
}

// Tier 把 20 级分成 6 档（1–3、4–6、7–9、10–12、13–16、17–20），页面上用不同的颜色。
func (l Level) Tier() int {
	if l.N > 12 {
		return (l.N-13)/4 + 5
	}
	return (l.N-1)/3 + 1
}

// UserLevel 是 u 的等级。
func UserLevel(u *ent.User) Level {
	if u == nil {
		return LevelOf(0)
	}
	return LevelOf(u.Exp)
}

// loc 返回站点时区。
func (s *Service) loc() *time.Location {
	if z := s.zone.Load(); z != nil {
		return z
	}
	if s.Loc != nil {
		return s.Loc
	}
	return time.Local
}

// Zone 是站点时区。
func (s *Service) Zone() *time.Location { return s.loc() }

// SetZone 换站点时区（后台改了设置），马上生效。
func (s *Service) SetZone(z *time.Location) { s.zone.Store(z) }

// day 是 t 在站点时区里的日期。
func (s *Service) day(t time.Time) string { return t.In(s.loc()).Format(time.DateOnly) }

// Today 是站点时区里今天的日期，写成 2006-01-02。
func (s *Service) Today() string { return s.day(s.Now()) }

// yesterday 是 today 的前一天。按日期算，不按 24 小时算，夏令时那天也对。
func yesterday(today string) string {
	d, err := time.Parse(time.DateOnly, today)
	if err != nil {
		return ""
	}
	return d.AddDate(0, 0, -1).Format(time.DateOnly)
}

// CheckinState 是一个人的签到情况。
type CheckinState struct {
	Today  bool // 今天签过了
	Streak int  // 现在的连续天数：昨天或今天签过才算数，断了是 0
	Total  int  // 累计天数
	Next   int  // 今天签到能得多少经验
}

// CheckinStateOf 返回 u 的签到情况（只看用户表上缓存的那几个字段，不查库）。
func (s *Service) CheckinStateOf(u *ent.User) CheckinState {
	if u == nil {
		return CheckinState{}
	}
	today := s.Today()
	st := CheckinState{Today: u.CheckinDay == today, Total: u.CheckinTotal}
	if st.Today || (u.CheckinDay != "" && u.CheckinDay == yesterday(today)) {
		st.Streak = u.CheckinStreak
	}
	st.Next = s.Points().CheckinExp(st.Streak + 1)
	return st
}

// CanCheckin 表示 u 现在能签到：登录了、没被禁言、今天还没签。
func (s *Service) CanCheckin(u *ent.User) bool {
	return u != nil && s.Restriction(u) == nil && u.CheckinDay != s.Today()
}

// CheckinResult 是签到的结果。
type CheckinResult struct {
	Exp     int   // 这次得了多少经验
	Streak  int   // 连续第几天
	Total   int   // 累计第几天
	Level   Level // 签到以后的等级
	LevelUp bool  // 这次签到升级了
	Coins   int   // 这次得了多少星砂（签到的，加上升级奖励）
	Balance int   // 签到以后的星砂余额
}

// Checkin 每日签到。今天签过了返回 ErrCheckedIn，被禁言时返回 ErrMuted。
func (s *Service) Checkin(ctx context.Context, u *ent.User) (CheckinResult, error) {
	var res CheckinResult
	if u == nil {
		return res, ErrForbidden
	}
	if s.Restriction(u) != nil {
		return res, ErrMuted
	}
	now := s.Now()
	today := s.day(now)
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockUser(ctx, tx, u.ID); err != nil {
			return err
		}
		// 在事务里重新读一遍，两个标签页同时点也只算一次（唯一索引兜底）。
		cur, err := tx.User.Get(ctx, u.ID)
		if err != nil {
			return err
		}
		if cur.CheckinDay == today {
			return ErrCheckedIn
		}
		streak := 1
		if cur.CheckinDay != "" && cur.CheckinDay == yesterday(today) {
			streak = cur.CheckinStreak + 1
		}
		pts := s.Points()
		exp := pts.CheckinExp(streak)
		if err := tx.Checkin.Create().
			SetUserID(u.ID).SetDay(today).SetStreak(streak).SetExp(exp).SetCreatedAt(now).
			Exec(ctx); err != nil {
			if ent.IsConstraintError(err) {
				return ErrCheckedIn
			}
			return err
		}
		if exp > 0 { // 后台能设成签到不给经验
			if err := tx.ExpLog.Create().
				SetUserID(u.ID).SetAmount(exp).SetReason(explog.ReasonCheckin).SetDay(today).SetCreatedAt(now).
				Exec(ctx); err != nil {
				return err
			}
		}
		after, err := tx.User.UpdateOneID(u.ID).
			AddExp(exp).SetCheckinDay(today).SetCheckinStreak(streak).AddCheckinTotal(1).
			Save(ctx)
		if err != nil {
			return err
		}
		if err := s.checkinBadges(ctx, tx, u.ID, streak, now); err != nil {
			return err
		}
		if _, err := s.changeCoins(ctx, tx, u.ID, pts.CoinCheckin, coinlog.ReasonCheckin, coinEntry{}, now); err != nil {
			return err
		}
		if _, err := s.changeCoins(ctx, tx, u.ID, pts.weekBonus(streak), coinlog.ReasonStreak, coinEntry{note: strconv.Itoa(streak)}, now); err != nil {
			return err
		}
		lv, err := s.levelCoins(ctx, tx, u.ID, after.Exp, now)
		if err != nil {
			return err
		}
		bal, err := tx.User.Query().Where(user.ID(u.ID)).Select(user.FieldCoins).Int(ctx)
		if err != nil {
			return err
		}
		res = CheckinResult{Exp: exp, Streak: streak, Total: after.CheckinTotal, Level: LevelOf(after.Exp), Coins: pts.CheckinCoins(streak) + lv, Balance: bal}
		res.LevelUp = res.Level.N > LevelOf(cur.Exp).N
		s.tell(tx, HookCheckin, Event{Users: []int{u.ID}, N: streak})
		s.tellLevel(tx, u.ID, cur.Exp, after.Exp)
		u.Exp, u.CheckinDay, u.CheckinStreak, u.CheckinTotal = after.Exp, after.CheckinDay, after.CheckinStreak, after.CheckinTotal
		u.Coins = bal
		return nil
	})
	return res, err
}

// grantExp 发帖、回帖、发楼中楼时加经验，受每天的上限限制（只差一点到上限时只加剩下的那点）。
// postID 和 commentID 只填一个，删帖时按它扣回。
func (s *Service) grantExp(ctx context.Context, tx *ent.Tx, userID int, reason explog.Reason, amount, postID, commentID int, now time.Time) error {
	// 先锁住这个人再看今天得了多少：同时发几条时，后面的要看得到前面的，不然会超过上限。
	if err := s.lockUser(ctx, tx, userID); err != nil {
		return err
	}
	today := s.day(now)
	var got []struct {
		Sum int `json:"sum"`
	}
	err := tx.ExpLog.Query().
		Where(explog.UserID(userID), explog.Day(today), explog.ReasonIn(explog.ReasonThread, explog.ReasonReply, explog.ReasonComment)).
		Aggregate(ent.Sum(explog.FieldAmount)).
		Scan(ctx, &got)
	if err != nil {
		return err
	}
	used := 0
	if len(got) > 0 {
		used = got[0].Sum
	}
	amount = min(amount, s.Points().ExpCap-used)
	if amount <= 0 {
		return nil
	}
	return s.addExp(ctx, tx, userID, reason, amount, postID, commentID, today, now)
}

// addExp 记一条流水，并把用户表上的经验加上（amount 可以是负数）。
func (s *Service) addExp(ctx context.Context, tx *ent.Tx, userID int, reason explog.Reason, amount, postID, commentID int, today string, now time.Time) error {
	c := tx.ExpLog.Create().SetUserID(userID).SetAmount(amount).SetReason(reason).SetDay(today).SetCreatedAt(now)
	if postID > 0 {
		c.SetPostID(postID)
	}
	if commentID > 0 {
		c.SetCommentID(commentID)
	}
	if err := c.Exec(ctx); err != nil {
		return err
	}
	after, err := tx.User.UpdateOneID(userID).AddExp(amount).Save(ctx)
	if err != nil || amount <= 0 {
		return err
	}
	s.tellLevel(tx, userID, after.Exp-amount, after.Exp)
	_, err = s.levelCoins(ctx, tx, userID, after.Exp, now) // 升级了就发星砂
	return err
}

// expEntries 是一层楼（或一条评论）相关的流水，按先后排。读之前锁住得经验的那个人，免得同时扣两次、还两次。
func (s *Service) expEntries(ctx context.Context, tx *ent.Tx, postID, commentID int) ([]*ent.ExpLog, error) {
	about := explog.CommentID(commentID)
	if postID > 0 {
		about = explog.PostID(postID)
	}
	logs, err := tx.ExpLog.Query().Where(about).Order(explog.ByID()).All(ctx)
	if err != nil || len(logs) == 0 || s.dialect != "postgres" {
		return logs, err
	}
	if err := s.lockUser(ctx, tx, logs[0].UserID); err != nil {
		return nil, err
	}
	return tx.ExpLog.Query().Where(about).Order(explog.ByID()).All(ctx)
}

// revokeExp 删帖时把这一楼（或这条评论）得的经验扣回去。没得过（比如那天已经到上限了，
// 或者是有经验值之前发的）就什么都不做。
func (s *Service) revokeExp(ctx context.Context, tx *ent.Tx, postID, commentID int, now time.Time) error {
	logs, err := s.expEntries(ctx, tx, postID, commentID)
	if err != nil || len(logs) == 0 {
		return err
	}
	net := 0
	for _, l := range logs {
		net += l.Amount
	}
	if net <= 0 {
		return nil
	}
	return s.addExp(ctx, tx, logs[0].UserID, explog.ReasonRevoke, -net, postID, commentID, s.day(now), now)
}

// restoreExp 恢复楼层时把扣掉的经验还回来（还的是当初得的数，不再受当天上限限制）。
func (s *Service) restoreExp(ctx context.Context, tx *ent.Tx, postID int, now time.Time) error {
	logs, err := s.expEntries(ctx, tx, postID, 0)
	if err != nil || len(logs) == 0 {
		return err
	}
	net, first := 0, 0
	for _, l := range logs {
		net += l.Amount
		if first == 0 && l.Amount > 0 {
			first = l.Amount
		}
	}
	if net != 0 || first == 0 {
		return nil
	}
	return s.addExp(ctx, tx, logs[0].UserID, explog.ReasonRestore, first, postID, 0, s.day(now), now)
}

// firstPostID 是主题 1 楼的 ID（删主题、恢复主题时扣回或还回发主题得的经验）。
func firstPostID(ctx context.Context, tx *ent.Tx, threadID int) (int, error) {
	id, err := tx.Post.Query().Where(post.ThreadID(threadID), post.Floor(1)).OnlyID(ctx)
	if ent.IsNotFound(err) {
		return 0, nil
	}
	return id, err
}

// ExpLogs 返回 u 最近的经验流水（最新的在前）。
func (s *Service) ExpLogs(ctx context.Context, userID, limit int) ([]*ent.ExpLog, error) {
	return s.db.ExpLog.Query().
		Where(explog.UserID(userID)).
		Order(explog.ByID(entsql.OrderDesc())).
		Limit(limit).
		All(ctx)
}

// CleanTitle 整理头衔：去掉前后空白、把中间的空白压成一个空格、去掉控制字符。
// 返回整理好的头衔，太长时返回错误键。空字符串表示清空。
func CleanTitle(v string) (string, string) {
	v = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u200b' || r == '\u200e' || r == '\u200f' || r == '\u202e' {
			return -1
		}
		return r
	}, v)
	v = strings.Join(strings.Fields(v), " ")
	if TextWidth(v) > TitleMaxWidth {
		return v, "err.title_long"
	}
	return v, ""
}

// TextWidth 是文字的显示宽度：东亚的宽字符（汉字、假名、谚文、全角符号）和表情算 2，其他算 1。
func TextWidth(v string) int {
	w := 0
	for _, r := range v {
		w++
		if wide(r) {
			w++
		}
	}
	return w
}

func wide(r rune) bool {
	switch {
	case r >= 0x1100 && r <= 0x115F, // 谚文字母
		r >= 0x2E80 && r <= 0x303E, // 部首、标点
		r >= 0x3041 && r <= 0x33FF, // 假名、注音、兼容字符
		r >= 0x3400 && r <= 0x4DBF, // 汉字扩展 A
		r >= 0x4E00 && r <= 0x9FFF, // 汉字
		r >= 0xA000 && r <= 0xA4CF, // 彝文
		r >= 0xAC00 && r <= 0xD7A3, // 谚文音节
		r >= 0xF900 && r <= 0xFAFF, // 兼容汉字
		r >= 0xFE30 && r <= 0xFE4F, // 竖排标点
		r >= 0xFF00 && r <= 0xFF60, // 全角字符
		r >= 0xFFE0 && r <= 0xFFE6,
		r >= 0x1F300 && r <= 0x1FAFF, // 表情
		r >= 0x20000 && r <= 0x3FFFD: // 汉字扩展 B 以后
		return true
	}
	return false
}

// titleText 是管理日志里头衔的写法，空的写成"-"。
func titleText(t string) string {
	if t == "" {
		return "-"
	}
	return t
}

// CanSetOwnTitle 表示 u 能自己改头衔：到了 TitleMinLevel、没被禁言、头衔没被管理员锁定。
func (s *Service) CanSetOwnTitle(u *ent.User) bool {
	return u != nil && !u.TitleLocked && UserLevel(u).N >= TitleMinLevel && s.Restriction(u) == nil
}

// SetTitle 改头衔。改自己的：要满足 CanSetOwnTitle；管理员改别人的：头衔会被锁定，本人不能再改，
// 管理员清空时解锁。管理员改别人的写管理日志。
func (s *Service) SetTitle(ctx context.Context, actor *ent.User, userID int, title string) (*ent.User, error) {
	title, bad := CleanTitle(title)
	if bad != "" {
		return nil, FormError{"title": bad}
	}
	self := actor != nil && actor.ID == userID
	admin := actor != nil && actor.Role == user.RoleAdmin
	if !admin && !(self && s.CanSetOwnTitle(actor)) {
		return nil, ErrTitle
	}
	if self { // 自己设的头衔过敏感词；管理员给别人设的不管
		fe := FormError{}
		if s.screen(ctx, actor).text(fe, "title", &title); len(fe) > 0 {
			return nil, fe
		}
	}
	var u *ent.User
	err := s.tx(ctx, func(tx *ent.Tx) error {
		cur, err := tx.User.Get(ctx, userID)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		upd := tx.User.UpdateOneID(userID).SetTitle(title)
		if !self {
			upd.SetTitleLocked(title != "")
		}
		if u, err = upd.Save(ctx); err != nil {
			return err
		}
		if self || cur.Title == title {
			return nil
		}
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionUserTitle, targetUser: userID, subject: cur.Username, detail: titleText(cur.Title) + " → " + titleText(title)})
	})
	return u, err
}

// BackfillExp 在升级到有经验值的版本后第一次启动时，给以前发过帖的人一次补上经验：
// 主题 5 点、回帖 2 点、楼中楼 1 点（只算没删的、不在匿名主题里的，不受每天上限限制）。已经有经验流水的人跳过，
// 做完记一个设置项，以后不再做。返回补了多少人。
func (s *Service) BackfillExp(ctx context.Context) (int, error) {
	done, err := s.setting(ctx, settingExpBackfill)
	if err != nil || done != "" {
		return 0, err
	}
	type row struct {
		AuthorID int `json:"author_id"`
		Count    int `json:"count"`
	}
	exp := map[int]int{}
	add := func(rows []row, each int) {
		for _, r := range rows {
			exp[r.AuthorID] += r.Count * each
		}
	}
	live := post.And(post.DeletedAtIsNil(), post.HasThreadWith(thread.DeletedAtIsNil(), thread.Anonymous(false)))
	var threads, replies, comments []row
	if err := s.db.Post.Query().Where(live, post.Floor(1)).
		GroupBy(post.FieldAuthorID).Aggregate(ent.Count()).Scan(ctx, &threads); err != nil {
		return 0, err
	}
	if err := s.db.Post.Query().Where(live, post.FloorGT(1)).
		GroupBy(post.FieldAuthorID).Aggregate(ent.Count()).Scan(ctx, &replies); err != nil {
		return 0, err
	}
	if err := s.db.Comment.Query().Where(comment.DeletedAtIsNil(), comment.HasPostWith(live)).
		GroupBy(comment.FieldAuthorID).Aggregate(ent.Count()).Scan(ctx, &comments); err != nil {
		return 0, err
	}
	pts := s.Points()
	add(threads, pts.ExpThread)
	add(replies, pts.ExpReply)
	add(comments, pts.ExpComment)

	n := 0
	now := s.Now()
	today := s.day(now)
	err = s.tx(ctx, func(tx *ent.Tx) error {
		has, err := tx.ExpLog.Query().Unique(true).Select(explog.FieldUserID).Ints(ctx)
		if err != nil {
			return err
		}
		for _, id := range has {
			delete(exp, id)
		}
		for id, amount := range exp {
			if amount <= 0 {
				continue
			}
			if err := s.addExp(ctx, tx, id, explog.ReasonBackfill, amount, 0, 0, today, now); err != nil {
				return err
			}
			n++
		}
		at, _ := json.Marshal(now.Format(time.RFC3339)) // 设置的值都是 JSON
		return s.putSetting(ctx, tx, settingExpBackfill, string(at))
	})
	return n, err
}

// checkinsOf 返回 u 最近的签到（测试和以后的签到日历用）。
func (s *Service) checkinsOf(ctx context.Context, userID int) ([]*ent.Checkin, error) {
	return s.db.Checkin.Query().Where(checkin.UserID(userID)).Order(checkin.ByDay()).All(ctx)
}
