package forum

import (
	"context"
	"net/mail"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/auth"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/oldname"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/reaction"
	"sunkenstar/internal/ent/session"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
)

// SessionTTL 是登录会话的有效期。
const SessionTTL = 30 * 24 * time.Hour

var (
	usernameRe    = regexp.MustCompile(`^[\p{L}\p{N}_-]{2,20}$`)
	reservedNames = map[string]bool{"system": true, "null": true, "undefined": true, "anonymous": true, "deleted": true}
)

// 用户不存在时也跑一次哈希，让"用户不存在"和"密码错误"的耗时差不多，避免被用来探测用户名。
var dummyHash = sync.OnceValue(func() string {
	h, _ := auth.HashPassword("sunkenstar-dummy-password")
	return h
})

// Register 注册新用户。第一个注册的用户自动成为管理员。
// 要求验证邮箱时（见 Service.VerifyEmail），除了第一个用户，新注册的账号要先验证邮箱才能发帖。
// invite 是填的邀请码（没有就是空的），按注册方式（RegisterMode）检查和记录。
func (s *Service) Register(ctx context.Context, username, email, password, invite string) (*ent.User, error) {
	username = strings.TrimSpace(username)
	email = strings.ToLower(strings.TrimSpace(email))
	if fe := ValidateRegister(username, email, password); fe != nil {
		return nil, fe
	}
	if s.nameBlocked(ctx, username) {
		return nil, FormError{"username": "err.words_username"}
	}
	fe := FormError{}
	if err := s.checkRegisterRules(ctx, fe, username, email); err != nil {
		return nil, err
	}
	if len(fe) > 0 {
		return nil, fe
	}

	hash, err := auth.HashPassword(password)
	if err != nil {
		return nil, err
	}
	var u *ent.User
	err = s.tx(ctx, func(tx *ent.Tx) error {
		u, err = s.newUser(ctx, tx, username, email, hash, false, invite, false)
		return err
	})
	return u, err
}

// newUser 在事务里建用户，username 和 email 要先检查过格式。第一个用户是管理员。
// hash 为空表示没有密码（用第三方账号注册）。emailOK 表示邮箱已经确认过（第三方网站验证过的邮箱）；
// 否则要求验证邮箱时（见 Service.VerifyEmail），除了第一个用户，新账号要先验证邮箱才能发帖。
func (s *Service) newUser(ctx context.Context, tx *ent.Tx, username, email, hash string, emailOK bool, invite string, open bool) (*ent.User, error) {
	if err := freeName(ctx, tx, username, email); err != nil {
		return nil, err
	}
	n, err := tx.User.Query().Count(ctx)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		// 第一个人是管理员：几个人同时抢着注册时，锁住以后再数一遍，只有一个是第一个。
		if err := s.lockAdmins(ctx, tx); err != nil {
			return nil, err
		}
		if n, err = tx.User.Query().Count(ctx); err != nil {
			return nil, err
		}
	}
	inviteID, err := s.registerGate(ctx, tx, n, invite, open)
	if err != nil {
		return nil, err
	}
	return s.insertUser(ctx, tx, n, username, email, hash, emailOK, inviteID)
}

// freeName 检查用户名和邮箱有没有人用过。
func freeName(ctx context.Context, tx *ent.Tx, username, email string) error {
	if err := nameFree(ctx, tx.Client(), username, 0); err != nil {
		return err
	}
	if taken, err := tx.User.Query().Where(user.Email(email)).Exist(ctx); err != nil {
		return err
	} else if taken {
		return FormError{"email": "err.email_taken"}
	}
	return nil
}

// insertUser 写进数据库，n 是现在有几个人。名字和邮箱有没有人用过要先查好。
func (s *Service) insertUser(ctx context.Context, tx *ent.Tx, n int, username, email, hash string, emailOK bool, inviteID *int) (*ent.User, error) {
	role := user.RoleMember
	if n == 0 {
		role = user.RoleAdmin
	}
	now := s.Now()
	c := tx.User.Create().
		SetUsername(username).SetUsernameKey(strings.ToLower(username)).SetEmail(email).
		SetPasswordHash(hash).SetRole(role).SetNillableInviteID(inviteID).
		SetCreatedAt(now).SetUpdatedAt(now)
	switch {
	case emailOK:
		c.SetEmailVerified(true)
	case n > 0 && s.VerifyEmail.Load():
		c.SetEmailVerified(false)
	}
	u, err := c.Save(ctx)
	if ent.IsConstraintError(err) {
		// 两个人同时注册同一个名字时，唯一索引兜底。
		return nil, FormError{"username": "err.username_taken"}
	}
	if err != nil {
		return nil, err
	}
	if err := nameKept(ctx, tx.Client(), u.UsernameKey, u.ID); err != nil {
		return nil, err
	}
	s.emit(tx, Event{Kind: EventUser, Users: []int{u.ID}})
	if n < PioneerCount {
		if err := s.award(ctx, tx, u.ID, BadgePioneer, 0, now); err != nil {
			return nil, err
		}
	}
	return u, nil
}

// checkPassword 检查密码长度：至少 8 个字，最多 256 字节。
// ValidateRegister 检查用户名、邮箱和密码的格式（不查是否已经被占用），没问题时返回 nil。
// 安装向导在动数据库之前先用它检查管理员账号。
func ValidateRegister(username, email, password string) FormError {
	username = strings.TrimSpace(username)
	email = strings.ToLower(strings.TrimSpace(email))
	fe := FormError{}
	if !usernameRe.MatchString(username) || reservedName(username) {
		fe["username"] = "err.username_invalid"
	}
	if !validEmail(email) {
		fe["email"] = "err.email_invalid"
	}
	checkPassword(fe, "password", password)
	if len(fe) > 0 {
		return fe
	}
	return nil
}

// validEmail 检查邮箱格式。email 要先去掉首尾空白、转成小写。
func validEmail(email string) bool {
	a, err := mail.ParseAddress(email)
	return err == nil && a.Address == email && strings.Contains(email[strings.LastIndex(email, "@")+1:], ".")
}

func checkPassword(fe FormError, field, password string) {
	switch {
	case utf8.RuneCountInString(password) < 8:
		fe[field] = "err.password_short"
	case len(password) > 256:
		fe[field] = "err.password_long"
	}
}

// IsFirstUser 表示还没有任何用户（注册页用来提示"你会成为管理员"）。
func (s *Service) IsFirstUser(ctx context.Context) (bool, error) {
	exists, err := s.db.User.Query().Exist(ctx)
	return !exists, err
}

// Authenticate 用用户名或邮箱加密码登录。被封禁的用户返回 *BannedError。
func (s *Service) Authenticate(ctx context.Context, login, password string) (*ent.User, error) {
	u, err := s.userByLogin(ctx, login)
	if ent.IsNotFound(err) {
		_, _ = auth.VerifyPassword(password, dummyHash())
		return nil, FormError{"login": "err.login_failed"}
	}
	if err != nil {
		return nil, err
	}
	if u.PasswordHash == "" {
		// 用第三方账号注册、还没设密码的人：照样跑一次哈希，耗时和密码错误一样。
		_, _ = auth.VerifyPassword(password, dummyHash())
		return nil, FormError{"login": "err.login_failed"}
	}
	ok, err := auth.VerifyPassword(password, u.PasswordHash)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, FormError{"login": "err.login_failed"}
	}
	// 从别的论坛导入的旧哈希（或者以前的参数）：密码对了，顺手换成现在的 argon2id。
	// 换不成（比如正在切换服务器、写入冻结）也不影响这次登录，下次再换。
	if auth.NeedsRehash(u.PasswordHash) {
		if h, err := auth.HashPassword(password); err == nil {
			n := 0
			err := s.tx(ctx, func(tx *ent.Tx) (err error) { // 只换刚核对过的那个：这会儿里他改了密码的，不能盖回去
				n, err = tx.User.Update().Where(user.ID(u.ID), user.PasswordHash(u.PasswordHash)).SetPasswordHash(h).Save(ctx)
				return err
			})
			switch {
			case err == nil && n > 0:
				u.PasswordHash = h
			case err == nil: // 别的地方刚换过（同时登录了两处），或者刚改了密码：照现在的再核对一遍
				if u, err = s.db.User.Get(ctx, u.ID); err != nil {
					return nil, err
				}
				if ok, err := auth.VerifyPassword(password, u.PasswordHash); err != nil || !ok {
					return nil, FormError{"login": "err.login_failed"}
				}
			}
		}
	}
	// 密码对了才告诉对方被封禁了，免得别人拿用户名就能试出谁被封了。
	if r := s.Restriction(u); r.Ban() {
		return nil, &BannedError{Until: r.Until, Reason: r.Reason}
	}
	return u, nil
}

// LoginName 把登录框里填的用户名或邮箱整理成用来找人的样子：大小写、前后的空格不同的算同一个。
func LoginName(login string) string { return strings.ToLower(strings.TrimSpace(login)) }

// userByLogin 按用户名或邮箱找用户（带 @ 的当邮箱）。机器人账号不算：它不能登录，也没有收得到信的邮箱。
func (s *Service) userByLogin(ctx context.Context, login string) (*ent.User, error) {
	login = LoginName(login)
	q := s.db.User.Query().Where(user.Bot(false))
	if strings.Contains(login, "@") {
		return q.Where(user.Email(login)).Only(ctx)
	}
	u, err := q.Clone().Where(user.UsernameKey(login)).Only(ctx)
	if ent.IsNotFound(err) { // 改过名的，填老名字也能登录
		return q.Where(user.HasOldNamesWith(oldname.NameKey(login))).Only(ctx)
	}
	return u, err
}

// CreateSession 创建会话，返回令牌原文（只给 Cookie 用，数据库存哈希）和过期时间。
func (s *Service) CreateSession(ctx context.Context, userID int, ip, userAgent string) (string, time.Time, error) {
	token, exp, err := s.newSession(ctx, s.db, userID, ip, userAgent)
	if err == nil {
		_ = s.digestVisit(ctx, userID)
	}
	return token, exp, err
}

// SignIn 给刚核对过身份的 u 建一个登录会话。核对的这会儿里他改了密码、被封禁、注销了的，返回 ErrLogin：
// 那几样都会让所有的登录失效，不能漏掉正在登录的这一个。
func (s *Service) SignIn(ctx context.Context, u *ent.User, ip, userAgent string) (token string, exp time.Time, err error) {
	err = s.tx(ctx, func(tx *ent.Tx) error {
		cur, err := s.lockSelf(ctx, tx, u)
		if err != nil {
			return err
		}
		if cur.PasswordHash != u.PasswordHash || s.Restriction(cur).Ban() {
			return ErrLogin
		}
		token, exp, err = s.newSession(ctx, tx.Client(), u.ID, ip, userAgent)
		return err
	})
	if err == nil {
		_ = s.digestVisit(ctx, u.ID) // 没记上不要紧，别耽误登录；过一会儿翻页时还会记
	}
	return token, exp, err
}

func (s *Service) newSession(ctx context.Context, db *ent.Client, userID int, ip, userAgent string) (string, time.Time, error) {
	token, err := auth.NewToken()
	if err != nil {
		return "", time.Time{}, err
	}
	now := s.Now()
	exp := now.Add(SessionTTL)
	_, err = db.Session.Create().
		SetTokenHash(auth.HashToken(token)).
		SetUserID(userID).
		SetExpiresAt(exp).
		SetIP(truncate(ip, 64)).
		SetUserAgent(truncate(userAgent, 512)).
		SetCreatedAt(now).
		SetLastSeenAt(now).
		Save(ctx)
	if err != nil {
		return "", time.Time{}, err
	}
	return token, exp, nil
}

// UserBySession 根据令牌找到登录用户。令牌无效、过期或者用户被封禁时返回 nil, nil。
func (s *Service) UserBySession(ctx context.Context, token string) (*ent.User, error) {
	sess, err := s.SessionOf(ctx, token)
	if sess == nil || err != nil {
		return nil, err
	}
	return sess.Edges.User, nil
}

// DeleteSession 退出登录。
func (s *Service) DeleteSession(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	_, err := s.db.Session.Delete().Where(session.TokenHash(auth.HashToken(token))).Exec(ctx)
	return err
}

// CleanupSessions 删除过期会话，返回删除的数量。
func (s *Service) CleanupSessions(ctx context.Context) (int, error) {
	return s.db.Session.Delete().Where(session.ExpiresAtLT(s.Now())).Exec(ctx)
}

// UserByName 按用户名查找（不区分大小写），改过名的人用老名字也找得到。
// 注销了的人返回 ErrUserGone（也算 ErrNotFound）：关注、打赏、版务这些地方都当他不在了。
func (s *Service) UserByName(ctx context.Context, name string) (*ent.User, error) {
	u, err := s.UserByNameAny(ctx, name)
	if err == nil && IsDeleted(u) {
		return nil, ErrUserGone
	}
	return u, err
}

// UserByNameAny 和 UserByName 一样，只是注销了的人也返回（私信页还要显示和他以前的对话）。
func (s *Service) UserByNameAny(ctx context.Context, name string) (*ent.User, error) {
	u, err := s.db.User.Query().Where(user.UsernameKey(strings.ToLower(name))).Only(ctx)
	if ent.IsNotFound(err) {
		return s.userByOldName(ctx, name)
	}
	return u, err
}

// profileThreads 是 viewer（游客是 0）看 userID 的个人主页时算进去的主题：没删的、他看得到的版块里的，
// 看别人的主页时再去掉匿名主题。
func (s *Service) profileThreads(ctx context.Context, userID, viewer int) ([]predicate.Thread, error) {
	if viewer == userID {
		ps, err := s.ownScope(ctx, viewer)
		return append(ps, thread.DeletedAtIsNil()), err
	}
	hidden, err := s.hiddenFrom(ctx, viewer)
	return append(outside(hidden), thread.DeletedAtIsNil(), thread.Anonymous(false)), err
}

// UserStats 是个人主页上的几个数字。已删除的主题和楼层不算。
type UserStats struct {
	Threads   int // 发过的主题
	Replies   int // 回过的帖（1 楼不算）
	Reactions int // 自己的楼层收到的表情回应
}

// UserRepliesPerPage 是个人主页"回复"标签每页的条数。
const UserRepliesPerPage = 20

// UserReplies 返回一个人回过的楼层（不含自己开的 1 楼），最新的在前，带主题和版块。
// 已删除的楼层和已删除主题里的楼层不算，和 UserStatsOf 里的回复数对得上。第二个值表示后面还有没有。
// viewer 是在看的人（游客是 0）：不是本人时不要匿名主题里的楼层，他看不到的版块里的也不要。
func (s *Service) UserReplies(ctx context.Context, userID, page, viewer int) ([]*ent.Post, bool, error) {
	page = max(page, 1)
	threads, err := s.profileThreads(ctx, userID, viewer)
	if err != nil {
		return nil, false, err
	}
	ps, err := s.db.Post.Query().
		Where(post.AuthorID(userID), post.DeletedAtIsNil(), post.FloorGT(1), post.HasThreadWith(threads...)).
		WithThread(func(q *ent.ThreadQuery) { q.WithBoard() }).
		Order(post.ByCreatedAt(entsql.OrderDesc()), post.ByID(entsql.OrderDesc())).
		Offset((page - 1) * UserRepliesPerPage).
		Limit(UserRepliesPerPage + 1).
		All(ctx)
	if err != nil {
		return nil, false, err
	}
	more := len(ps) > UserRepliesPerPage
	if more {
		ps = ps[:UserRepliesPerPage]
	}
	return ps, more, nil
}

// UserPostsPerPage 是 UserPosts 一页几条。
const UserPostsPerPage = 20

// UserPostsOptions 是查一个人发过什么的条件。
type UserPostsOptions struct {
	UserID int
	Viewer int // 谁在看（游客是 0）：他看不到的版块里的不要
	Page   int
	Only   string // OnlyThreads、OnlyReplies，空的是两样都要
}

const (
	OnlyThreads = "threads"
	OnlyReplies = "replies"
)

// UserPosts 返回一个人发过的主题（1 楼）和回帖，最新的在前，带作者，还有一共几条；翻过头了是空的。
// 给接口用：拿到的东西会去到别处，所以匿名主题里的一律不要，本人看自己的也不要，这一点和个人主页不一样。
func (s *Service) UserPosts(ctx context.Context, o UserPostsOptions) ([]*ent.Post, int, error) {
	threads, err := s.profileThreads(ctx, o.UserID, o.Viewer)
	if err != nil {
		return nil, 0, err
	}
	where := []predicate.Post{post.AuthorID(o.UserID), post.DeletedAtIsNil(), post.HasThreadWith(append(threads, thread.Anonymous(false))...)}
	switch o.Only {
	case OnlyThreads:
		where = append(where, post.Floor(1))
	case OnlyReplies:
		where = append(where, post.FloorGT(1))
	}
	total, err := s.db.Post.Query().Where(where...).Count(ctx)
	skip := (max(o.Page, 1) - 1) * UserPostsPerPage
	if err != nil || skip >= total {
		return nil, total, err
	}
	ps, err := s.db.Post.Query().Where(where...).WithAuthor().
		Order(post.ByCreatedAt(entsql.OrderDesc()), post.ByID(entsql.OrderDesc())).
		Offset(skip).Limit(UserPostsPerPage).All(ctx)
	return ps, total, err
}

// UserStatsOf 统计一个人的主题数、回帖数和收到的回应数给 viewer（游客是 0）看。别人看的时候匿名主题里的不算，
// 他看不到的版块里的也不算，免得数字和列表对不上、露出他在那里发过多少。
func (s *Service) UserStatsOf(ctx context.Context, userID, viewer int) (UserStats, error) {
	var st UserStats
	threads, err := s.profileThreads(ctx, userID, viewer)
	if err != nil {
		return st, err
	}
	if st.Threads, err = s.db.Thread.Query().
		Where(thread.And(threads...), thread.AuthorID(userID)).
		Count(ctx); err != nil {
		return st, err
	}
	live := []predicate.Post{post.AuthorID(userID), post.DeletedAtIsNil(), post.HasThreadWith(threads...)}
	if st.Replies, err = s.db.Post.Query().
		Where(append(live, post.FloorGT(1))...).
		Count(ctx); err != nil {
		return st, err
	}
	st.Reactions, err = s.db.Reaction.Query().
		Where(reaction.HasPostWith(live...)).
		Count(ctx)
	return st, err
}
