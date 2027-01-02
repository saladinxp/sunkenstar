package forum

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/oldname"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/session"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/ent/usertoken"
)

// 后台的用户管理和帖子管理：找人、找帖，勾上一批一起处理。每一样都走平时那几个函数，权限、日志、经验和版块计数一个规矩。

// ManagePerPage 是用户管理、帖子管理每页多少条，也是一次最多处理多少条。
const ManagePerPage = 50

// ---- 用户 ----

// UserKinds 是用户管理里能筛的几类，"all" 不含注销了的，"empty" 是没发过东西、能删的（见 removeuser.go）。
var UserKinds = []string{"all", "staff", "restricted", "unverified", "empty", "bot", "gone"}

// UserSorts 是用户管理的几种排法。
var UserSorts = []string{"new", "old", "exp", "coins"}

// UserFilter 是用户管理的筛选。Query 认用户名、邮箱的一部分，"#12" 这样的编号，和登录过的 IP。
type UserFilter struct {
	Query, Kind, Sort string
	Page              int
}

// UserRow 是用户管理里的一行。
type UserRow struct {
	User             *ent.User
	Threads, Replies int
	LastSeen         time.Time // 最近一次打开网站，登录设备都退出了的不知道，是零值
	IP               string    // 那次的 IP
	Why              RemoveWhy // 为什么不能删，空的是能删
}

// CountCap 是"没发过东西的"最多数到几个：大站要一个一个人去找，数到这么多就不接着数了。
const CountCap = 1000

// countPatience 是数"没发过东西的"最多花多久。几百万人的站数不完就不写数字，别让整页等它。
const countPatience = 700 * time.Millisecond

// UserCounts 是各类各有几个人（见 UserKinds），"week" 是最近七天新来的。"empty" 最多数到 CountCap，来不及数的是 -1。
func (s *Service) UserCounts(ctx context.Context, actor *ent.User) (map[string]int, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return nil, ErrForbidden
	}
	now := s.Now()
	ph := func(n int) string {
		if s.dialect == "postgres" {
			return "$" + strconv.Itoa(n)
		}
		return "?"
	}
	kinds := []string{"all", "week", "staff", "restricted", "unverified", "bot", "gone"}
	conds := []string{
		"deleted_at IS NULL",
		"deleted_at IS NULL AND bot = false AND created_at > " + ph(1),
		"deleted_at IS NULL AND (role <> 'member' OR mod_boards <> '')",
		"deleted_at IS NULL AND ban_kind IS NOT NULL AND (ban_until IS NULL OR ban_until > " + ph(2) + ")",
		"deleted_at IS NULL AND email_verified = false",
		"deleted_at IS NULL AND bot = true",
		"deleted_at IS NOT NULL",
	}
	for i, c := range conds {
		conds[i] = "COUNT(CASE WHEN " + c + " THEN 1 END)"
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+strings.Join(conds, ", ")+" FROM "+user.Table, now.Add(-7*24*time.Hour), now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ns := make([]int, len(kinds))
	to := make([]any, len(kinds))
	for i := range ns {
		to[i] = &ns[i]
	}
	if rows.Next() {
		if err := rows.Scan(to...); err != nil {
			return nil, err
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	out := map[string]int{}
	for i, k := range kinds {
		out[k] = ns[i]
	}
	quick, stop := context.WithTimeout(ctx, countPatience)
	defer stop()
	ids, err := s.db.User.Query().Where(user.DeletedAtIsNil(), s.untouched()).Limit(CountCap).IDs(quick)
	if out["empty"] = len(ids); err != nil {
		if quick.Err() == nil || ctx.Err() != nil {
			return nil, err
		}
		out["empty"] = -1
	}
	return out, nil
}

// LatestThreads 是最新的 n 个主题，不管置顶，每个版块的都有。给管理员看的。
func (s *Service) LatestThreads(ctx context.Context, n int) ([]*ent.Thread, error) {
	return s.db.Thread.Query().Where(thread.DeletedAtIsNil()).WithBoard().WithAuthor().Order(thread.ByCreatedAt(sql.OrderDesc()), thread.ByID(sql.OrderDesc())).Limit(n).All(ctx)
}

// Newcomers 是最近注册的 n 个人，不含机器人和注销了的。
func (s *Service) Newcomers(ctx context.Context, n int) ([]*ent.User, error) {
	return s.db.User.Query().Where(user.Bot(false), user.DeletedAtIsNil()).Order(user.ByCreatedAt(sql.OrderDesc()), user.ByID(sql.OrderDesc())).Limit(n).All(ctx)
}

// FindUsers 找用户，返回这一页和一共多少人。只有管理员能用（看得到邮箱和 IP）。
func (s *Service) FindUsers(ctx context.Context, actor *ent.User, f UserFilter) ([]UserRow, int, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return nil, 0, ErrForbidden
	}
	var where []predicate.User
	switch f.Kind {
	case "staff":
		where = append(where, user.Or(user.RoleNEQ(user.RoleMember), user.ModBoardsNEQ("")))
	case "restricted":
		where = append(where, user.BanKindNotNil(), user.Or(user.BanUntilIsNil(), user.BanUntilGT(s.Now())))
	case "unverified":
		where = append(where, user.EmailVerified(false))
	case "empty":
		where = append(where, s.untouched())
	case "bot":
		where = append(where, user.Bot(true))
	}
	if f.Kind == "gone" {
		where = append(where, user.DeletedAtNotNil())
	} else {
		where = append(where, user.DeletedAtIsNil())
	}
	if q := strings.ToLower(strings.TrimSpace(f.Query)); q != "" {
		id, idErr := strconv.Atoi(strings.TrimPrefix(q, "#"))
		_, ipErr := netip.ParseAddr(q)
		switch {
		case strings.HasPrefix(q, "#") && idErr == nil:
			where = append(where, user.ID(id))
		case ipErr == nil:
			where = append(where, user.HasSessionsWith(session.IP(q)))
		default:
			where = append(where, user.Or(user.UsernameKeyContains(q), user.EmailContains(q), user.HasOldNamesWith(oldname.NameKeyContains(q))))
		}
	}
	total, err := s.db.User.Query().Where(where...).Count(ctx)
	if err != nil {
		return nil, 0, err
	}
	q := s.db.User.Query().Where(where...)
	switch f.Sort {
	case "old":
		q = q.Order(user.ByID())
	case "exp":
		q = q.Order(user.ByExp(sql.OrderDesc()), user.ByID(sql.OrderDesc()))
	case "coins":
		q = q.Order(user.ByCoins(sql.OrderDesc()), user.ByID(sql.OrderDesc()))
	default:
		q = q.Order(user.ByID(sql.OrderDesc()))
	}
	us, err := q.Offset((max(f.Page, 1) - 1) * ManagePerPage).Limit(ManagePerPage).All(ctx)
	if err != nil || len(us) == 0 {
		return nil, total, err
	}
	ids := make([]int, len(us))
	rows := make([]UserRow, len(us))
	at := map[int]*UserRow{}
	for i, u := range us {
		ids[i], rows[i].User = u.ID, u
		at[u.ID] = &rows[i]
	}
	type count struct {
		AuthorID int `json:"author_id"`
		Count    int `json:"count"`
	}
	var cs []count
	if err := s.db.Thread.Query().Where(thread.AuthorIDIn(ids...), thread.DeletedAtIsNil()).
		GroupBy(thread.FieldAuthorID).Aggregate(ent.Count()).Scan(ctx, &cs); err != nil {
		return nil, 0, err
	}
	for _, c := range cs {
		at[c.AuthorID].Threads = c.Count
	}
	cs = nil
	if err := s.db.Post.Query().Where(post.AuthorIDIn(ids...), post.DeletedAtIsNil(), post.FloorGT(1)).
		GroupBy(post.FieldAuthorID).Aggregate(ent.Count()).Scan(ctx, &cs); err != nil {
		return nil, 0, err
	}
	for _, c := range cs {
		at[c.AuthorID].Replies = c.Count
	}
	xs, err := s.db.Session.Query().Where(session.UserIDIn(ids...)).
		Select(session.FieldUserID, session.FieldLastSeenAt, session.FieldCreatedAt, session.FieldIP).All(ctx)
	if err != nil {
		return nil, 0, err
	}
	for _, x := range xs {
		seen := x.CreatedAt
		if x.LastSeenAt != nil {
			seen = *x.LastSeenAt
		}
		if r := at[x.UserID]; seen.After(r.LastSeen) {
			r.LastSeen, r.IP = seen, x.IP
		}
	}
	whys, err := s.removeWhys(ctx, actor, us)
	for i := range rows {
		rows[i].Why = whys[rows[i].User.ID]
	}
	return rows, total, err
}

// AddUser 由管理员添加一个用户：不看注册是不是关着，不用邀请码，邮箱当作确认过。
// 没有密码，把 AdminResetToken 生成的链接发给他，他自己设。
func (s *Service) AddUser(ctx context.Context, actor *ent.User, username, email string) (*ent.User, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return nil, ErrForbidden
	}
	username, email = strings.TrimSpace(username), strings.ToLower(strings.TrimSpace(email))
	if fe := ValidateRegister(username, email, "not-used-here"); fe != nil {
		return nil, fe
	}
	var u *ent.User
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := freeName(ctx, tx, username, email); err != nil {
			return err
		}
		n, err := tx.User.Query().Count(ctx)
		if err != nil {
			return err
		}
		if u, err = s.insertUser(ctx, tx, n, username, email, "", true, nil); err != nil {
			return err
		}
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionUserAdd, targetUser: u.ID, subject: u.Username})
	})
	return u, err
}

// AdminSetEmail 由管理员改一个人的邮箱（他旧邮箱不用了、注册时写错了），当作确认过。
// 发到旧邮箱、还没用过的链接都作废。
func (s *Service) AdminSetEmail(ctx context.Context, actor *ent.User, userID int, email string) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	email = strings.ToLower(strings.TrimSpace(email))
	if !validEmail(email) {
		return FormError{"email": "err.email_invalid"}
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		u, err := tx.User.Get(ctx, userID)
		if ent.IsNotFound(err) || err == nil && (u.DeletedAt != nil || u.Bot) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if taken, err := tx.User.Query().Where(user.Email(email), user.IDNEQ(u.ID)).Exist(ctx); err != nil {
			return err
		} else if taken {
			return FormError{"email": "err.email_taken"}
		}
		if u.Email == email {
			return nil
		}
		if _, err := tx.UserToken.Delete().Where(usertoken.UserID(u.ID)).Exec(ctx); err != nil {
			return err
		}
		if err := tx.User.UpdateOneID(u.ID).SetEmail(email).SetEmailVerified(true).SetUpdatedAt(s.Now()).Exec(ctx); err != nil {
			return err
		}
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionUserEmail, targetUser: u.ID, subject: u.Username})
	})
}

// UserActions 是用户管理里能对一批人做的事。
var UserActions = []string{"mute", "ban", "ban_purge", "unban", "verify"}

// ManageUsers 对一批人做同一件事，返回做成了几个、跳过了几个（自己、别的管理员、已经罚得更重的）。
// 全选一页时容易勾到已经封了的人，所以只加重不减轻：要改轻，去他的主页单独改。
func (s *Service) ManageUsers(ctx context.Context, actor *ent.User, ids []int, action, reason string) (done, skipped int, err error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return 0, 0, ErrForbidden
	}
	return each(ids, func(id int) error {
		var err error
		switch action {
		case "mute":
			_, _, err = s.Restrict(ctx, actor, id, RestrictInput{Kind: user.BanKindMute, Duration: "7d", Reason: reason, Raise: true})
		case "ban", "ban_purge":
			_, _, err = s.Restrict(ctx, actor, id, RestrictInput{Kind: user.BanKindBan, Duration: "forever", Reason: reason, Purge: action == "ban_purge", Raise: action == "ban"})
		case "unban":
			_, err = s.Unrestrict(ctx, actor, id)
		case "verify":
			_, err = s.AdminVerify(ctx, actor, id)
		default:
			err = FormError{"action": "err.forbidden"}
		}
		return err
	})
}

// each 一个一个做。没有权限、已经不在了的跳过，别的错误停下来。
func each(ids []int, do func(id int) error) (done, skipped int, err error) {
	slices.Sort(ids)
	ids = slices.Compact(ids)
	for _, id := range ids[:min(len(ids), ManagePerPage)] {
		switch err := do(id); {
		case errors.Is(err, ErrForbidden), errors.Is(err, ErrNotFound):
			skipped++
		case err != nil:
			return done, skipped, err
		default:
			done++
		}
	}
	return done, skipped, nil
}

// ---- 帖子 ----

// PostFilter 是帖子管理的筛选。
type PostFilter struct {
	Replies  bool   // 找回复；否则找主题
	Deleted  bool   // 回收站：删掉的
	Query    string // 标题或者正文里有这几个字
	Author   string // 用户名
	Board    int
	From, To time.Time // 发表时间，To 不含
	Page     int
}

// authorID 是筛选里填的作者；没填是 0，没这个人是 -1。
func (s *Service) authorID(ctx context.Context, name string) (int, error) {
	name = strings.TrimPrefix(strings.TrimSpace(name), "@")
	if name == "" {
		return 0, nil
	}
	u, err := s.UserByName(ctx, name)
	if errors.Is(err, ErrNotFound) {
		return -1, nil
	}
	if err != nil {
		return 0, err
	}
	return u.ID, nil
}

// FindThreads 找主题，新的在前；回收站里最近删的在前。带版块和作者。只给全站版主和管理员用。
func (s *Service) FindThreads(ctx context.Context, actor *ent.User, f PostFilter) (ts []*ent.Thread, more bool, err error) {
	if !CanModerate(actor) {
		return nil, false, ErrForbidden
	}
	hidden, err := s.hiddenFrom(ctx, actor.ID)
	if err != nil {
		return nil, false, err
	}
	where := outside(hidden)
	author, err := s.authorID(ctx, f.Author)
	if err != nil {
		return nil, false, err
	}
	if author != 0 {
		where = append(where, thread.AuthorID(author))
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		where = append(where, predicate.Thread(containsFold(thread.FieldTitle, q)))
	}
	if f.Board > 0 {
		where = append(where, thread.BoardID(f.Board))
	}
	if !f.From.IsZero() {
		where = append(where, thread.CreatedAtGTE(f.From))
	}
	if !f.To.IsZero() {
		where = append(where, thread.CreatedAtLT(f.To))
	}
	order := []thread.OrderOption{thread.ByCreatedAt(sql.OrderDesc()), thread.ByID(sql.OrderDesc())}
	if f.Deleted {
		where = append(where, thread.DeletedAtNotNil(), thread.PurgedAtIsNil(), thread.MovedToIsNil()) // 彻底删了的、放回去了的、并走了的不能恢复
		order = []thread.OrderOption{thread.ByDeletedAt(sql.OrderDesc()), thread.ByID(sql.OrderDesc())}
	} else {
		where = append(where, thread.DeletedAtIsNil())
	}
	ts, err = s.db.Thread.Query().Where(where...).WithBoard().WithAuthor().Order(order...).
		Offset((max(f.Page, 1) - 1) * ManagePerPage).Limit(ManagePerPage + 1).All(ctx)
	if len(ts) > ManagePerPage {
		return ts[:ManagePerPage], true, err
	}
	return ts, false, err
}

// FindReplies 找回复（1 楼跟着主题走，不算），带主题、版块和作者。
// 整个主题都删了的，里面的楼层不单独列在回收站里，恢复主题就都回来了。
func (s *Service) FindReplies(ctx context.Context, actor *ent.User, f PostFilter) (ps []*ent.Post, more bool, err error) {
	if !CanModerate(actor) {
		return nil, false, ErrForbidden
	}
	hidden, err := s.hiddenFrom(ctx, actor.ID)
	if err != nil {
		return nil, false, err
	}
	in := append(outside(hidden), thread.DeletedAtIsNil())
	if f.Board > 0 {
		in = append(in, thread.BoardID(f.Board))
	}
	where := []predicate.Post{post.FloorGT(1), post.HasThreadWith(in...)}
	author, err := s.authorID(ctx, f.Author)
	if err != nil {
		return nil, false, err
	}
	if author != 0 {
		where = append(where, post.AuthorID(author))
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		where = append(where, predicate.Post(containsFold(post.FieldBody, q)))
	}
	if !f.From.IsZero() {
		where = append(where, post.CreatedAtGTE(f.From))
	}
	if !f.To.IsZero() {
		where = append(where, post.CreatedAtLT(f.To))
	}
	order := []post.OrderOption{post.ByCreatedAt(sql.OrderDesc()), post.ByID(sql.OrderDesc())}
	if f.Deleted {
		where = append(where, post.DeletedAtNotNil(), post.PurgedAtIsNil(), post.MovedToIsNil()) // 挪走以后留下的空位不算
		order = []post.OrderOption{post.ByDeletedAt(sql.OrderDesc()), post.ByID(sql.OrderDesc())}
	} else {
		where = append(where, post.DeletedAtIsNil())
	}
	ps, err = s.db.Post.Query().Where(where...).WithAuthor().
		WithThread(func(q *ent.ThreadQuery) { q.WithBoard() }).Order(order...).
		Offset((max(f.Page, 1) - 1) * ManagePerPage).Limit(ManagePerPage + 1).All(ctx)
	if len(ps) > ManagePerPage {
		return ps[:ManagePerPage], true, err
	}
	return ps, false, err
}

// ManageThreads 对一批主题做同一件事：delete、restore、lock、unlock、move（移到 board）。
func (s *Service) ManageThreads(ctx context.Context, actor *ent.User, ids []int, action, reason string, board int) (done, skipped int, err error) {
	if !CanModerate(actor) {
		return 0, 0, ErrForbidden
	}
	return each(ids, func(id int) error {
		var err error
		switch action {
		case "delete":
			_, err = s.DeleteThread(ctx, actor, id, reason)
		case "restore":
			_, err = s.RestoreThread(ctx, actor, id)
		case "lock", "unlock":
			_, err = s.SetLocked(ctx, actor, id, action == "lock")
		case "move":
			_, err = s.MoveThread(ctx, actor, id, board)
		default:
			err = FormError{"action": "err.forbidden"}
		}
		return err
	})
}

// ManageReplies 对一批回复做同一件事：delete、restore。
func (s *Service) ManageReplies(ctx context.Context, actor *ent.User, ids []int, action, reason string) (done, skipped int, err error) {
	if !CanModerate(actor) {
		return 0, 0, ErrForbidden
	}
	return each(ids, func(id int) error {
		var err error
		switch action {
		case "delete":
			_, _, err = s.DeletePost(ctx, actor, id, reason)
		case "restore":
			_, _, err = s.RestorePost(ctx, actor, id)
		default:
			err = FormError{"action": "err.forbidden"}
		}
		return err
	})
}
