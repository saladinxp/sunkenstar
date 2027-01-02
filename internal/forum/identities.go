package forum

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"sunkenstar/internal/auth"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/identity"
	"sunkenstar/internal/ent/passkey"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/session"
	"sunkenstar/internal/ent/user"
)

// 第三方账号（OAuth）的绑定和登录。和对方网站打交道（跳转、换令牌、读用户信息）在网页层做，
// 这里只管：这个第三方账号是谁的、绑定和解绑、用它注册新账号。
//
// 手机号也当成一种第三方账号存在这里：provider 是 phone，subject 是 +86 开头的完整号码，login 是打了码的
// （138****0000，页面上只显示它）。号码是不是他的，由网页层发短信验证码核对过。
//
// 用第三方账号注册的人没有密码。一个人至少要留一种登录方式（密码、Passkey、第三方账号），
// 解绑最后一个第三方账号、删掉最后一个 Passkey 时会被拦下。

// 支持的第三方网站。
const (
	QQ      = "qq"
	WeChat  = "wechat"
	GitHub  = "github"
	Google  = "google"
	Discord = "discord"
	OIDC    = "oidc" // 站长自己的统一登录（OpenID Connect），见 internal/oidc
)

// Phone 是手机号（短信验证码登录）。它不是网站，不在 Providers 里。
const Phone = "phone"

// Providers 是支持的第三方网站，按登录页上的顺序（统一登录在登录页上排最前，后台里排最后）。
var Providers = []string{QQ, WeChat, GitHub, Google, Discord, OIDC}

// Identity 是第三方网站告诉我们的用户信息。
type Identity struct {
	Provider string
	Subject  string // 对方网站上不会变的用户 ID
	Login    string // 对方网站上的名字（显示用，也用来推荐用户名）
	Email    string // 对方给的邮箱，没给时为空
	EmailOK  bool   // 对方确认过这个邮箱是这个人的
	Open     bool   // 注册时：不开放注册也让他进，不用邀请码（站长给统一登录开的，见 config.OIDCSignup）
}

// OIDCSubject 是统一登录的用户 ID 在这里怎么存：前面带上是哪一家的。
// 对方给的 ID 只在它自己那里不重复，站长换了一家以后，新那家的 1 号不能登进旧那家 1 号的账号。
func OIDCSubject(issuer, id string) string {
	// 太长的、带着怪字符的存不进数据库，换成哈希。规范里是 255 个以内的 ASCII 字符。
	if len(id) > 230 || !utf8.ValidString(id) || strings.ContainsFunc(id, unicode.IsControl) {
		id = "sha256:" + hashHex(id, sha256.Size)
	}
	return oidcHome(issuer) + ":" + id
}

// oidcHome 是哪一家，按地址算（末尾有没有斜杠都一样）。
func oidcHome(issuer string) string { return hashHex(strings.TrimRight(issuer, "/"), 8) }

func hashHex(s string, n int) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:n])
}

// OIDCMoved 说明存着的统一登录账号 subject 是以前接的那一家的，现在接的是 issuer，用它已经登不进来了。
func OIDCMoved(subject, issuer string) bool { return !strings.HasPrefix(subject, oidcHome(issuer)+":") }

// oidcSame 说明两个统一登录账号是同一家的。
func oidcSame(a, b string) bool {
	x, _, _ := strings.Cut(a, ":")
	y, _, _ := strings.Cut(b, ":")
	return x == y
}

// ErrNoIdentity 表示这个第三方账号还没绑定任何用户。
var ErrNoIdentity = errors.New("forum: identity not linked")

// Normalize 整理对方给的信息：名字去掉控制字符、截到 255 字节，邮箱转小写，格式不对的邮箱当作没有。
func (in *Identity) Normalize() {
	in.Login = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(in.Login, ""))
	in.Login = clip(strings.TrimSpace(in.Login), 255)
	in.Email = strings.ToLower(strings.TrimSpace(in.Email))
	if !validEmail(in.Email) {
		in.Email, in.EmailOK = "", false
	}
}

// clip 把 s 截到最多 n 字节，不切断字符。
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// IdentityLogin 找到绑定了这个第三方账号的用户，顺便更新对方网站上的名字和使用时间。
// 没绑定时返回 ErrNoIdentity，被封禁时返回 *BannedError。
func (s *Service) IdentityLogin(ctx context.Context, in Identity) (*ent.User, error) {
	in.Normalize()
	id, err := s.db.Identity.Query().
		Where(identity.Provider(in.Provider), identity.Subject(in.Subject)).
		WithUser().Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrNoIdentity
	}
	if err != nil {
		return nil, err
	}
	u := id.Edges.User
	if r := s.Restriction(u); r.Ban() {
		return nil, &BannedError{Until: r.Until, Reason: r.Reason}
	}
	if err := s.tx(ctx, func(tx *ent.Tx) error {
		return tx.Identity.UpdateOneID(id.ID).SetLogin(in.Login).SetLastUsedAt(s.Now()).Exec(ctx)
	}); err != nil {
		return nil, err
	}
	return u, nil
}

// Identities 是用户绑定的第三方账号。
func (s *Service) Identities(ctx context.Context, userID int) ([]*ent.Identity, error) {
	return s.db.Identity.Query().Where(identity.UserID(userID)).Order(identity.ByCreatedAt(), identity.ByID()).All(ctx)
}

// LinkIdentity 把第三方账号绑定到用户。这个账号已经绑定了别人时返回 form=err.oauth_taken；
// 这个人在这个网站已经绑了另一个账号时返回 form=err.oauth_has，手机号则直接换成新的（旧号码多半已经不用了），
// 统一登录绑的是以前那一家的也直接换。再绑一次同一个账号不算错。
func (s *Service) LinkIdentity(ctx context.Context, u *ent.User, in Identity) error {
	in.Normalize()
	return s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockUser(ctx, tx, u.ID); err != nil {
			return err
		}
		cur, err := tx.Identity.Query().Where(identity.Provider(in.Provider), identity.Subject(in.Subject)).Only(ctx)
		switch {
		case err == nil && cur.UserID == u.ID:
			return cur.Update().SetLogin(in.Login).Exec(ctx)
		case err == nil:
			return FormError{"form": "err.oauth_taken"}
		case !ent.IsNotFound(err):
			return err
		}
		old, err := tx.Identity.Query().Where(identity.UserID(u.ID), identity.Provider(in.Provider)).Only(ctx)
		switch {
		case ent.IsNotFound(err):
		case err != nil:
			return err
		case in.Provider != Phone && (in.Provider != OIDC || oidcSame(old.Subject, in.Subject)):
			return FormError{"form": "err.oauth_has"}
		default:
			if err := tx.Identity.DeleteOne(old).Exec(ctx); err != nil {
				return err
			}
		}
		err = tx.Identity.Create().SetUserID(u.ID).SetProvider(in.Provider).SetSubject(in.Subject).
			SetLogin(in.Login).SetCreatedAt(s.Now()).Exec(ctx)
		if ent.IsConstraintError(err) {
			return FormError{"form": "err.oauth_taken"}
		}
		return err
	})
}

// UnlinkIdentity 解绑这个人在 provider 上的账号。解绑以后还得有别的登录方式，否则返回 form=err.oauth_last。
func (s *Service) UnlinkIdentity(ctx context.Context, u *ent.User, provider string) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		// 同一个人同时解绑、删 Passkey 时一个一个来，免得两边都以为还剩别的登录方式。
		if err := s.lockUser(ctx, tx, u.ID); err != nil {
			return err
		}
		id, err := tx.Identity.Query().Where(identity.UserID(u.ID), identity.Provider(provider)).Only(ctx)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if n, err := loginMethods(ctx, tx, u.ID); err != nil {
			return err
		} else if n <= 1 {
			return FormError{"form": "err.oauth_last"}
		}
		return tx.Identity.DeleteOne(id).Exec(ctx)
	})
}

// loginMethods 数一个人有几种登录方式：密码算一种，每个 Passkey、每个第三方账号各算一种。
func loginMethods(ctx context.Context, tx *ent.Tx, userID int) (int, error) {
	u, err := tx.User.Get(ctx, userID)
	if err != nil {
		return 0, err
	}
	n := 0
	if u.PasswordHash != "" {
		n++
	}
	pks, err := tx.Passkey.Query().Where(passkey.UserID(userID)).Count(ctx)
	if err != nil {
		return 0, err
	}
	ids, err := tx.Identity.Query().Where(identity.UserID(userID)).Count(ctx)
	if err != nil {
		return 0, err
	}
	return n + pks + ids, nil
}

// EmailTaken 表示这个邮箱已经注册过了。
func (s *Service) EmailTaken(ctx context.Context, email string) (bool, error) {
	return s.db.User.Query().Where(user.Email(strings.ToLower(strings.TrimSpace(email)))).Exist(ctx)
}

// RegisterIdentity 用第三方账号注册新用户（没有密码）并绑定。对方确认过的邮箱直接用，算验证过；
// 对方没给邮箱或者没确认时用 email（用户自己填的），和普通注册一样，要求验证时要先验证才能发帖。
func (s *Service) RegisterIdentity(ctx context.Context, in Identity, username, email, invite string) (*ent.User, error) {
	in.Normalize()
	username = strings.TrimSpace(username)
	if in.EmailOK {
		email = in.Email
	} else {
		email = strings.ToLower(strings.TrimSpace(email))
	}
	fe := FormError{}
	if !usernameRe.MatchString(username) || reservedName(username) {
		fe["username"] = "err.username_invalid"
	} else if s.nameBlocked(ctx, username) {
		fe["username"] = "err.words_username"
	}
	if !validEmail(email) {
		fe["email"] = "err.email_invalid"
	}
	if err := s.checkRegisterRules(ctx, fe, username, email); err != nil {
		return nil, err
	}
	if len(fe) > 0 {
		return nil, fe
	}
	var u *ent.User
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if taken, err := tx.Identity.Query().Where(identity.Provider(in.Provider), identity.Subject(in.Subject)).Exist(ctx); err != nil {
			return err
		} else if taken {
			return FormError{"form": "err.oauth_taken"}
		}
		var err error
		u, err = s.newUser(ctx, tx, username, email, "", in.EmailOK, invite, in.Open)
		var fe FormError
		if errors.As(err, &fe) && fe["email"] != "" && in.EmailOK {
			// 邮箱是对方给的，用户改不了：说清楚该怎么办。
			return FormError{"form": "err.oauth_email_taken"}
		}
		if err != nil {
			return err
		}
		err = tx.Identity.Create().SetUserID(u.ID).SetProvider(in.Provider).SetSubject(in.Subject).
			SetLogin(in.Login).SetCreatedAt(s.Now()).SetLastUsedAt(s.Now()).Exec(ctx)
		if ent.IsConstraintError(err) {
			return FormError{"form": "err.oauth_taken"}
		}
		return err
	})
	return u, err
}

// SuggestUsername 按第三方网站上的名字推荐一个还没被占用的用户名：去掉不能用的字符，
// 被占用了就在后面加数字。推荐不出来时返回空。
func (s *Service) SuggestUsername(ctx context.Context, login string) (string, error) {
	var b strings.Builder
	n := 0
	for _, r := range login {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_' || r == '-' {
			b.WriteRune(r)
			if n++; n == 20 {
				break
			}
		}
	}
	base := b.String()
	if n < 2 || reservedName(base) {
		return "", nil
	}
	if r, err := s.Rules(ctx); err != nil || r.nameTaken(base) {
		return "", err
	}
	for i := 1; i < 20; i++ {
		name := base
		if i > 1 {
			suffix := strconv.Itoa(i)
			r := []rune(base)
			if len(r)+len(suffix) > 20 {
				r = r[:20-len(suffix)]
			}
			name = string(r) + suffix
		}
		err := nameFree(ctx, s.db, name, 0)
		if err == nil {
			return name, nil
		}
		var fe FormError
		if !errors.As(err, &fe) {
			return "", err
		}
	}
	return "", nil
}

// SetPassword 修改密码，current 是当前密码；没有密码的账号（用第三方账号注册的）直接设一个，不用填当前密码。
// 改好以后这个人所有的会话都退出（网页层接着在当前设备上重新登录）。表单字段：password（当前密码）、new_password。
func (s *Service) SetPassword(ctx context.Context, u *ent.User, current, password string) (*ent.User, error) {
	fe := FormError{}
	checkPassword(fe, "new_password", password)
	if err := s.CheckPassword(u, current); err != nil {
		var pfe FormError
		if !errors.As(err, &pfe) {
			return nil, err
		}
		for k, v := range pfe {
			fe[k] = v
		}
	}
	if len(fe) > 0 {
		return nil, fe
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return nil, err
	}
	var out *ent.User
	err = s.tx(ctx, func(tx *ent.Tx) error {
		cur, err := s.lockSelf(ctx, tx, u) // 要在退出别的登录之前：正在登录的那个排在后面，会看到密码变了（见 SignIn）
		if err != nil {
			return err
		}
		if cur.PasswordHash != u.PasswordHash {
			if err := s.CheckPassword(cur, current); err != nil { // 别的地方刚改过：填的得是现在这个
				return err
			}
		}
		if _, err := tx.Session.Delete().Where(session.UserID(u.ID)).Exec(ctx); err != nil {
			return err
		}
		out, err = tx.User.UpdateOneID(u.ID).SetPasswordHash(hash).SetUpdatedAt(s.Now()).Save(ctx)
		return err
	})
	return out, err
}

// SigninStat 是一种登录方式的用处：几个人绑了、上次什么时候有人用它登录、最近用过的几个人。
type SigninStat struct {
	Users int
	Last  *time.Time
	Faces []*ent.User
}

// signinFaces 是后台"登录方式"页上一种方式最多露几个头像。
const signinFaces = 3

// SigninStats 是每种登录方式各有几个人在用（后台的"登录方式"页），没人绑的不在里面。issuer 是现在接的统一登录，
// 以前接的那家留下来的不算。all 是绑过的一共几个人；only 是其中没设密码、也没有 Passkey 的，这些方式都关掉他们就进不来了。
func (s *Service) SigninStats(ctx context.Context, issuer string) (by map[string]SigninStat, all, only int, err error) {
	by = map[string]SigninStat{}
	for _, p := range append([]string{Phone}, Providers...) {
		mine := []predicate.Identity{identity.Provider(p)}
		if p == OIDC {
			mine = append(mine, identity.SubjectHasPrefix(oidcHome(issuer)+":"))
		}
		q := s.db.Identity.Query().Where(mine...)
		var st SigninStat
		if st.Users, err = q.Clone().Count(ctx); err != nil {
			return nil, 0, 0, err
		}
		if st.Users == 0 {
			continue
		}
		// 没用过的 PostgreSQL 排最前、SQLite 排最后，所以分开取。
		used, err := q.Clone().Where(identity.LastUsedAtNotNil()).Order(ent.Desc(identity.FieldLastUsedAt, identity.FieldID)).Limit(signinFaces).WithUser().All(ctx)
		if err != nil {
			return nil, 0, 0, err
		}
		if len(used) > 0 {
			st.Last = used[0].LastUsedAt
		}
		if n := signinFaces - len(used); n > 0 && st.Users > len(used) {
			rest, err := q.Clone().Where(identity.LastUsedAtIsNil()).Order(ent.Desc(identity.FieldID)).Limit(n).WithUser().All(ctx)
			if err != nil {
				return nil, 0, 0, err
			}
			used = append(used, rest...)
		}
		for _, x := range used {
			st.Faces = append(st.Faces, x.Edges.User)
		}
		by[p] = st
	}
	if all, err = s.db.User.Query().Where(user.HasIdentities()).Count(ctx); err != nil {
		return nil, 0, 0, err
	}
	only, err = s.db.User.Query().Where(user.HasIdentities(), user.PasswordHash(""), user.Not(user.HasPasskeys())).Count(ctx)
	return by, all, only, err
}
