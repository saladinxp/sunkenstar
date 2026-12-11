package forum

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"sunkenstar/internal/auth"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/apitoken"
	"sunkenstar/internal/ent/user"
)

// API 令牌：管理员生成一把，交给 AI 助手或者自己写的脚本，它带着令牌调用 /api/v1 的接口（见 web 包 api.go），
// 以这个管理员的身份建分区、建版块、发帖、处理帖子。能做哪几类事生成时勾好，做不了没勾的，
// 更碰不到用户资料、设置、备份和升级：那些没有接口。

// 令牌能做的事。看东西不用另外给，有令牌就能看（这个管理员看得到的都看得到）。
const (
	ScopeBoards   = "boards"   // 建、改分区和版块
	ScopePost     = "post"     // 发帖、回帖，改和删自己发的
	ScopeModerate = "moderate" // 版务：置顶、锁定、加精、移动，改、删、恢复别人的帖子，处理举报
)

// APIScopes 是后台勾选的顺序。
var APIScopes = []string{ScopeBoards, ScopePost, ScopeModerate}

// APITokenDays 是能选的有效期（天），0 是不过期。
var APITokenDays = []int{1, 7, 30, 90, 365, 0}

const (
	MaxAPITokenName = 30
	MaxAPITokens    = 50 // 全站一共最多几个
	// APITokenPrefix 放在令牌最前面，看一眼就知道是什么；代码托管网站扫描泄露的密钥时也靠它认。
	APITokenPrefix = "sunkenstar_"
)

// APITokenInput 是生成令牌时填的东西。
type APITokenInput struct {
	Name   string
	Scopes []string
	Days   int
}

// CreateAPIToken 给管理员 actor 生成一个 API 令牌。令牌只有这一次拿得到，库里存的是哈希。
func (s *Service) CreateAPIToken(ctx context.Context, actor *ent.User, in APITokenInput) (string, *ent.APIToken, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return "", nil, ErrForbidden
	}
	name := strings.Join(strings.Fields(in.Name), " ")
	fe := FormError{}
	switch n := utf8.RuneCountInString(name); {
	case n == 0:
		fe["name"] = "err.name_empty"
	case n > MaxAPITokenName:
		fe["name"] = "err.api_name"
	}
	var scopes []string
	for _, x := range APIScopes {
		if slices.Contains(in.Scopes, x) {
			scopes = append(scopes, x)
		}
	}
	if !slices.Contains(APITokenDays, in.Days) {
		fe["days"] = "err.api_days"
	}
	if len(fe) > 0 {
		return "", nil, fe
	}
	raw, err := auth.NewToken()
	if err != nil {
		return "", nil, err
	}
	token := APITokenPrefix + raw
	now := s.Now()
	var x *ent.APIToken
	err = s.tx(ctx, func(tx *ent.Tx) error {
		n, err := tx.APIToken.Query().Count(ctx)
		if err != nil {
			return err
		}
		if n >= MaxAPITokens {
			return FormError{"name": "err.api_limit"}
		}
		c := tx.APIToken.Create().SetUserID(actor.ID).SetName(name).SetTokenHash(auth.HashToken(token)).SetTail(token[len(token)-4:]).
			SetScopes(strings.Join(scopes, ",")).SetCreatedAt(now)
		if in.Days > 0 {
			c.SetExpiresAt(now.AddDate(0, 0, in.Days))
		}
		x, err = c.Save(ctx)
		return err
	})
	if err != nil {
		return "", nil, err
	}
	return token, x, nil
}

// APITokens 是所有的 API 令牌，新的在前，带着是谁的。每个管理员都看得到全部，发现不对的能马上作废。
func (s *Service) APITokens(ctx context.Context) ([]*ent.APIToken, error) {
	return s.db.APIToken.Query().WithUser().Order(ent.Desc(apitoken.FieldID)).All(ctx)
}

// DeleteAPIToken 作废一个令牌（管理员），马上就不能用了。返回作废的那个。
func (s *Service) DeleteAPIToken(ctx context.Context, id int) (*ent.APIToken, error) {
	var x *ent.APIToken
	err := s.tx(ctx, func(tx *ent.Tx) error {
		var err error
		if x, err = tx.APIToken.Get(ctx, id); err != nil {
			return err
		}
		return tx.APIToken.DeleteOneID(id).Exec(ctx)
	})
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	return x, err
}

// APITokenOf 找到令牌，带着用户。不对的、过期的，和主人已经不是管理员、被封禁、注销了的，都返回 nil, nil。
func (s *Service) APITokenOf(ctx context.Context, token string) (*ent.APIToken, error) {
	if !strings.HasPrefix(token, APITokenPrefix) {
		return nil, nil
	}
	x, err := s.db.APIToken.Query().Where(apitoken.TokenHash(auth.HashToken(token))).WithUser().Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	u := x.Edges.User
	if APITokenExpired(x, s.Now()) || u.Role != user.RoleAdmin || IsDeleted(u) || s.Restriction(u).Ban() {
		return nil, nil
	}
	return x, nil
}

// APITokenExpired 说明令牌到 now 时已经过期。
func APITokenExpired(x *ent.APIToken, now time.Time) bool {
	return x.ExpiresAt != nil && !x.ExpiresAt.After(now)
}

// TokenScopes 是令牌能做的事，按 APIScopes 的顺序。
func TokenScopes(x *ent.APIToken) []string {
	var out []string
	have := strings.Split(x.Scopes, ",")
	for _, k := range APIScopes {
		if slices.Contains(have, k) {
			out = append(out, k)
		}
	}
	return out
}

// TouchAPIToken 记下令牌刚刚用过。和登录设备一样，离上次记不到十分钟的不写，换了 IP 除外。
func (s *Service) TouchAPIToken(ctx context.Context, x *ent.APIToken, ip string) error {
	now, ip := s.Now(), truncate(ip, 64)
	if x.LastUsedAt != nil && now.Sub(*x.LastUsedAt) < seenEvery && x.LastIP == ip {
		return nil
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		return tx.APIToken.Update().Where(apitoken.ID(x.ID)).SetLastUsedAt(now).SetLastIP(ip).Exec(ctx)
	})
}

// dropAPITokens 作废一个人所有的令牌：不再是管理员、用邮件找回了密码、注销时。
func dropAPITokens(ctx context.Context, tx *ent.Tx, userID int) error {
	_, err := tx.APIToken.Delete().Where(apitoken.UserID(userID)).Exec(ctx)
	return err
}
