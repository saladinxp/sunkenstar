package forum

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/auth"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/app"
	"sunkenstar/internal/ent/appcard"
	"sunkenstar/internal/ent/appcoin"
	"sunkenstar/internal/ent/appgrant"
	"sunkenstar/internal/ent/apphide"
	"sunkenstar/internal/ent/appnote"
	"sunkenstar/internal/ent/appvip"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/hook"
)

// 外接应用：站长接上的外部程序（商城、抽奖、同步机器人）。它在论坛外面跑，只有两样东西可用：
//
//   - 一把密钥，拿着它调用 /api/v1 的接口。除了 API 令牌能做的发帖和版务，还能碰用户：查资料、加减星砂、发勋章、发通知、禁言；
//   - 用论坛账号登录：用户点了同意，它就知道来的是谁（见 web 包 connect.go）。
//
// 不在程序里跑别人的代码：装进来的插件和论坛共用一份内存和数据库，一个坏插件就能拿走整站，论坛升级也会被它卡住。
//
// 密钥丢了也要兜得住，所以：
//
//   - 每样权限单独勾，默认都不给；密码、设置、管理员账号没有接口；
//   - 扣星砂、发通知，要用户自己点过同意；他在设置里取消，马上就不行了；
//   - 加星砂每天有上限，默认是 0，只能扣；
//   - 加减星砂都带一个 key，同一个 key 只算一次，网络断了放心重试。

// 只有外接应用能勾的事，API 令牌没有。
const (
	ScopeMembers = "members" // 查用户：公开的资料
	ScopeCoins   = "coins"   // 加减星砂
	ScopeVIP     = "vip"     // 给会员天数
	ScopeBadges  = "badges"  // 发和收本站的勋章
	ScopeNotify  = "notify"  // 给用户发通知
	ScopeMute    = "mute"    // 禁言
	ScopeEmail   = "email"   // 用户登录时能看到他的邮箱
)

var (
	// AppScopes 是后台勾选的顺序。
	AppScopes = []string{ScopeMembers, ScopeCoins, ScopeVIP, ScopeBadges, ScopeNotify, ScopeMute, ScopeEmail, ScopePost, ScopeModerate}
	// GrantScopes 是要用户自己同意的几样，登录时列给他看。
	GrantScopes = []string{ScopeCoins, ScopeNotify, ScopeEmail, ScopeCard}
)

const (
	MaxApps        = 20
	MaxAppName     = 20
	MaxAppAbout    = 60
	MaxAppCallback = 5
	MaxAppCoinCap  = 1000000
	MaxAppNote     = 200 // 一条通知最多多少个字
	AppNotesPerDay = 10  // 一个应用一天最多给同一个人发几条
	AppNotesShown  = 10  // 通知页上最多列几条
	appNoteDays    = 30  // 通知页上看过的留多少天
	maxAppURL      = 500
	maxAppKeyName  = 64 // 应用给一笔起的 key 最长多少，再长留给退款用的前缀

	// AppKeyPrefix 放在密钥最前面，和 API 令牌分得开。
	AppKeyPrefix = "ssapp_"
	refundPrefix = "refund:"
)

var (
	ErrAppGrant  = errors.New("forum: member has not allowed this app")
	ErrAppKey    = errors.New("forum: key already used for something else")
	ErrAppCap    = errors.New("forum: app daily coin cap reached")
	ErrAppNotes  = errors.New("forum: app daily note limit reached")
	ErrAppBadge  = errors.New("forum: badge not allowed for this app")
	ErrAppRefund = errors.New("forum: nothing to refund for this key")
)

// AppInput 是接一个应用、改一个应用时填的。
type AppInput struct {
	Name, About string
	HomeURL     string
	Callbacks   string // 一行一个
	Scopes      []string
	CoinCap     int
	VIPCap      int   // 每天最多给几天会员
	Badges      []int // 只能发这几枚，空的是都能发
}

// check 检查填的东西，收拾整齐。
func (in *AppInput) check() FormError {
	fe := FormError{}
	in.Name = strings.Join(strings.Fields(in.Name), " ")
	in.About = strings.Join(strings.Fields(in.About), " ")
	in.HomeURL = strings.TrimSpace(in.HomeURL)
	switch n := utf8.RuneCountInString(in.Name); {
	case n == 0:
		fe["name"] = "err.name_empty"
	case n > MaxAppName:
		fe["name"] = "err.app_name"
	}
	if utf8.RuneCountInString(in.About) > MaxAppAbout {
		fe["about"] = "err.app_about"
	}
	if len(in.HomeURL) > maxAppURL || !hook.CheckURL(in.HomeURL) {
		fe["home"] = "err.app_url"
	}
	var cb []string
	for _, l := range strings.Split(in.Callbacks, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || slices.Contains(cb, l) {
			continue
		}
		if len(l) > maxAppURL || !hook.CheckURL(l) {
			fe["callbacks"] = "err.app_url"
		}
		cb = append(cb, l)
	}
	if len(cb) > MaxAppCallback {
		fe["callbacks"] = "err.app_callbacks"
	}
	in.Callbacks = strings.Join(cb, "\n")
	in.Scopes = pick(AppScopes, in.Scopes)
	if in.CoinCap < 0 || in.CoinCap > MaxAppCoinCap {
		fe["cap"] = "err.app_cap"
	}
	if in.VIPCap < 0 || in.VIPCap > MaxAppVIPCap {
		fe["vip_cap"] = withN("err.app_vip_cap", MaxAppVIPCap)
	}
	return fe
}

// pick 是 all 里 have 也有的，按 all 的顺序。
func pick(all, have []string) []string {
	var out []string
	for _, x := range all {
		if slices.Contains(have, x) {
			out = append(out, x)
		}
	}
	return out
}

// AppScopesOf 是应用能做的事，AppCallbacks 是登录完能跳回去的地址，AppBadges 是只能发的那几枚勋章。
func AppScopesOf(a *ent.App) []string { return pick(AppScopes, strings.Split(a.Scopes, ",")) }

func AppCallbacks(a *ent.App) []string { return strings.Fields(a.Callbacks) }

func AppBadges(a *ent.App) []int {
	var out []int
	for _, x := range strings.Split(a.Badges, ",") {
		if id, err := strconv.Atoi(x); err == nil {
			out = append(out, id)
		}
	}
	return out
}

// newAppKey 生成一把密钥，返回密钥、哈希和最后 4 位。
func newAppKey() (key, hash, tail string, err error) {
	raw, err := auth.NewToken()
	if err != nil {
		return "", "", "", err
	}
	key = AppKeyPrefix + raw
	return key, auth.HashToken(key), key[len(key)-4:], nil
}

// appFields 是新建和修改都要写的列。
type appSetter[T any] interface {
	SetName(string) T
	SetAbout(string) T
	SetHomeURL(string) T
	SetCallbacks(string) T
	SetScopes(string) T
	SetCoinCap(int) T
	SetVipCap(int) T
	SetBadges(string) T
}

func setApp[T appSetter[T]](c T, in AppInput) {
	ids := make([]string, len(in.Badges))
	for i, id := range in.Badges {
		ids[i] = strconv.Itoa(id)
	}
	c.SetName(in.Name).SetAbout(in.About).SetHomeURL(in.HomeURL).SetCallbacks(in.Callbacks).
		SetScopes(strings.Join(in.Scopes, ",")).SetCoinCap(in.CoinCap).SetVipCap(in.VIPCap).SetBadges(strings.Join(ids, ","))
}

// appPoster 是勾了发帖的应用用的机器人账号，名字和应用一样。
func (s *Service) appPoster(ctx context.Context, tx *ent.Tx, name string) (*ent.User, error) {
	if !usernameRe.MatchString(name) || reservedName(name) {
		return nil, FormError{"name": "err.api_poster"}
	}
	return s.botAccount(ctx, tx, name)
}

// CreateApp 接一个应用，返回它的密钥（只有这一次拿得到）。
func (s *Service) CreateApp(ctx context.Context, actor *ent.User, in AppInput) (string, *ent.App, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return "", nil, ErrForbidden
	}
	if fe := in.check(); len(fe) > 0 {
		return "", nil, fe
	}
	key, hash, tail, err := newAppKey()
	if err != nil {
		return "", nil, err
	}
	var a *ent.App
	err = s.tx(ctx, func(tx *ent.Tx) error {
		n, err := tx.App.Query().Count(ctx)
		if err != nil {
			return err
		}
		if n >= MaxApps {
			return FormError{"name": "err.app_limit"}
		}
		c := tx.App.Create().SetUserID(actor.ID).SetClientID("app-" + randomHex(8)).SetKeyHash(hash).SetTail(tail).SetCreatedAt(s.Now())
		setApp(c, in)
		if slices.Contains(in.Scopes, ScopePost) {
			bot, err := s.appPoster(ctx, tx, in.Name)
			if err != nil {
				return err
			}
			c.SetPosterID(bot.ID)
		}
		a, err = c.Save(ctx)
		return err
	})
	if err != nil {
		return "", nil, err
	}
	a, err = s.App(ctx, a.ID)
	return key, a, err
}

// changeApp 在事务里改一个应用。
func (s *Service) changeApp(ctx context.Context, actor *ent.User, id int, f func(tx *ent.Tx, a *ent.App) error) (*ent.App, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return nil, ErrForbidden
	}
	err := s.tx(ctx, func(tx *ent.Tx) error {
		a, err := tx.App.Get(ctx, id)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return f(tx, a)
	})
	if err != nil {
		return nil, err
	}
	return s.App(ctx, id)
}

// UpdateApp 改一个应用。密钥不变；多要了用户同意的东西，用户下次登录时重新问。
func (s *Service) UpdateApp(ctx context.Context, actor *ent.User, id int, in AppInput) (*ent.App, error) {
	if fe := in.check(); len(fe) > 0 {
		return nil, fe
	}
	return s.changeApp(ctx, actor, id, func(tx *ent.Tx, a *ent.App) error {
		u := tx.App.UpdateOne(a)
		setApp(u, in)
		if a.PosterID == nil && slices.Contains(in.Scopes, ScopePost) {
			bot, err := s.appPoster(ctx, tx, in.Name)
			if err != nil {
				return err
			}
			u.SetPosterID(bot.ID)
		}
		return u.Exec(ctx)
	})
}

// RotateApp 给应用换一把密钥，旧的马上不能用。以后它算 actor 的。
func (s *Service) RotateApp(ctx context.Context, actor *ent.User, id int) (string, *ent.App, error) {
	key, hash, tail, err := newAppKey()
	if err != nil {
		return "", nil, err
	}
	a, err := s.changeApp(ctx, actor, id, func(tx *ent.Tx, a *ent.App) error {
		return tx.App.UpdateOne(a).SetUserID(actor.ID).SetKeyHash(hash).SetTail(tail).ClearLastUsedAt().SetLastIP("").Exec(ctx)
	})
	return key, a, err
}

// SetAppOff 停用、启用一个应用。停用以后接口和登录都不能用，用户的同意留着。
func (s *Service) SetAppOff(ctx context.Context, actor *ent.User, id int, off bool) (*ent.App, error) {
	return s.changeApp(ctx, actor, id, func(tx *ent.Tx, a *ent.App) error {
		return tx.App.UpdateOne(a).SetDisabled(off).Exec(ctx)
	})
}

// DeleteApp 拿掉一个应用，连同用户给它的同意、它发的通知和卡片。用户流水里的那几笔还在，勋章也还在。
func (s *Service) DeleteApp(ctx context.Context, actor *ent.User, id int) (*ent.App, error) {
	a, err := s.App(ctx, id)
	if err != nil {
		return nil, err
	}
	if actor == nil || actor.Role != user.RoleAdmin {
		return nil, ErrForbidden
	}
	return a, s.tx(ctx, func(tx *ent.Tx) error {
		if _, err := tx.AppNote.Delete().Where(appnote.AppID(id)).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.AppCard.Delete().Where(appcard.AppID(id)).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.AppHide.Delete().Where(apphide.AppID(id)).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.AppCoin.Delete().Where(appcoin.AppID(id)).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.AppVIP.Delete().Where(appvip.AppID(id)).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.AppGrant.Delete().Where(appgrant.AppID(id)).Exec(ctx); err != nil {
			return err
		}
		return tx.App.DeleteOneID(id).Exec(ctx)
	})
}

// dropAppKeys 作废一个人生成的密钥：不再是管理员、用邮件找回了密码、注销时。应用和用户的同意都留着，别的管理员换一把就能接着用。
func dropAppKeys(ctx context.Context, tx *ent.Tx, userID int) error {
	as, err := tx.App.Query().Where(app.UserID(userID)).All(ctx)
	if err != nil {
		return err
	}
	for _, a := range as {
		if err := tx.App.UpdateOne(a).SetKeyHash("dropped-" + randomHex(16)).SetTail("").Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

// App 是一个应用，带着管它的人和发帖用的账号。
func (s *Service) App(ctx context.Context, id int) (*ent.App, error) {
	a, err := s.db.App.Query().Where(app.ID(id)).WithUser().WithPoster().Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	return a, err
}

// AppRow 是后台列出来的一个应用。
type AppRow struct {
	*ent.App
	Members int // 有几个用户同意过
	Added   int // 今天加了多少星砂
	Taken   int // 今天扣了多少
	VIPDays int // 今天给了几天会员
}

// Apps 是接上的全部应用，先接的在前。
func (s *Service) Apps(ctx context.Context) ([]AppRow, error) {
	as, err := s.db.App.Query().WithUser().WithPoster().Order(app.ByID()).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]AppRow, len(as))
	for i, a := range as {
		r := AppRow{App: a}
		if r.Members, err = s.db.AppGrant.Query().Where(appgrant.AppID(a.ID)).Count(ctx); err != nil {
			return nil, err
		}
		today := s.db.AppCoin.Query().Where(appcoin.AppID(a.ID), appcoin.Day(s.Today()))
		if r.Added, err = sumCoins(ctx, today.Clone().Where(appcoin.AmountGT(0))); err != nil {
			return nil, err
		}
		if r.Taken, err = sumCoins(ctx, today.Where(appcoin.AmountLT(0))); err != nil {
			return nil, err
		}
		r.Taken = -r.Taken
		if r.VIPDays, err = sumVIPDays(ctx, s.db.AppVIP.Query().Where(appvip.AppID(a.ID), appvip.Day(s.Today()), appvip.DaysGT(0))); err != nil {
			return nil, err
		}
		out[i] = r
	}
	return out, nil
}

func sumCoins(ctx context.Context, q *ent.AppCoinQuery) (int, error) {
	var got []struct {
		Sum *int `json:"sum"`
	}
	if err := q.Aggregate(ent.Sum(appcoin.FieldAmount)).Scan(ctx, &got); err != nil || len(got) == 0 || got[0].Sum == nil {
		return 0, err
	}
	return *got[0].Sum, nil
}

// AppKeyLost 说明应用现在没有能用的密钥：生成它的管理员不在了，或者找回过密码。
func (s *Service) AppKeyLost(a *ent.App) bool {
	u := a.Edges.User
	return a.Tail == "" || u == nil || u.Role != user.RoleAdmin || IsDeleted(u) || s.Restriction(u).Ban()
}

// AppOfKey 找到这把密钥是哪个应用的。不对的、停用了的、管它的人已经不是管理员的，都返回 nil, nil。
func (s *Service) AppOfKey(ctx context.Context, key string) (*ent.App, error) {
	if !strings.HasPrefix(key, AppKeyPrefix) {
		return nil, nil
	}
	a, err := s.db.App.Query().Where(app.KeyHash(auth.HashToken(key))).WithUser().WithPoster().Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil || a.Disabled || s.AppKeyLost(a) {
		return nil, err
	}
	return a, nil
}

// AppByClient 找到 client_id 是哪个应用，用户来登录时用。停用的、没有能用的密钥的、没填跳回地址的返回 nil, nil。
func (s *Service) AppByClient(ctx context.Context, clientID string) (*ent.App, error) {
	a, err := s.db.App.Query().Where(app.ClientID(clientID)).WithUser().Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil || a.Disabled || s.AppKeyLost(a) || a.Callbacks == "" {
		return nil, err
	}
	return a, nil
}

// AppToken 把应用当成一个 API 令牌（只在内存里），接口那边看权限、发帖、记日志都用同一套。编号是负的，和真的令牌不会撞上。
func AppToken(a *ent.App) *ent.APIToken {
	scopes := a.Scopes
	if len(AppPlaces(a)) > 0 {
		scopes += "," + ScopeCard
	}
	x := &ent.APIToken{ID: -a.ID, UserID: a.UserID, PosterID: a.PosterID, Name: a.Name, Scopes: scopes, LastUsedAt: a.LastUsedAt, LastIP: a.LastIP}
	x.Edges.User, x.Edges.Poster = a.Edges.User, a.Edges.Poster
	return x
}

// TouchApp 记下应用刚刚来过，离上次不到十分钟的不写，换了 IP 除外。
func (s *Service) TouchApp(ctx context.Context, a *ent.App, ip string) error {
	now, ip := s.Now(), truncate(ip, 64)
	if a.LastUsedAt != nil && now.Sub(*a.LastUsedAt) < seenEvery && a.LastIP == ip {
		return nil
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		return tx.App.Update().Where(app.ID(a.ID)).SetLastUsedAt(now).SetLastIP(ip).Exec(ctx)
	})
}

// ---- 用户的同意 ----

// GrantNeeds 是用户登录这个应用时要同意的几样，除了公开的资料。
func GrantNeeds(a *ent.App) []string {
	can := strings.Split(a.Scopes, ",")
	if AppIn(a, PlaceUser) {
		can = append(can, ScopeCard)
	}
	return pick(GrantScopes, can)
}

// GrantHas 说明这份同意里有没有 scope。
func GrantHas(g *ent.AppGrant, scope string) bool {
	return g != nil && slices.Contains(strings.Split(g.Scopes, ","), scope)
}

// Grant 是 userID 给这个应用的同意，没有返回 nil, nil。
func (s *Service) Grant(ctx context.Context, userID, appID int) (*ent.AppGrant, error) {
	return grantOf(ctx, s.db.AppGrant, userID, appID)
}

func grantOf(ctx context.Context, c *ent.AppGrantClient, userID, appID int) (*ent.AppGrant, error) {
	g, err := c.Query().Where(appgrant.UserID(userID), appgrant.AppID(appID)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	return g, err
}

// GrantCovers 说明 g 是不是已经包括了应用现在要的，是的话登录时不用再问。
func GrantCovers(g *ent.AppGrant, a *ent.App) bool {
	if g == nil {
		return false
	}
	for _, x := range GrantNeeds(a) {
		if !GrantHas(g, x) {
			return false
		}
	}
	return true
}

// AllowApp 记下 u 同意登录这个应用。已经同意过的换成现在要的这几样，记下又登录了一次。
func (s *Service) AllowApp(ctx context.Context, u *ent.User, a *ent.App) error {
	now, scopes := s.Now(), strings.Join(GrantNeeds(a), ",")
	return s.tx(ctx, func(tx *ent.Tx) error {
		return tx.AppGrant.Create().SetUserID(u.ID).SetAppID(a.ID).SetScopes(scopes).SetCreatedAt(now).SetUsedAt(now).
			OnConflictColumns(appgrant.FieldUserID, appgrant.FieldAppID).
			Update(func(up *ent.AppGrantUpsert) { up.SetScopes(scopes).SetUsedAt(now) }).Exec(ctx)
	})
}

// DropGrant 是用户在设置里取消同意。已经做了的不会退回来，以后它不能再扣他的星砂、给他发通知，他主页上的那一行也去掉。
func (s *Service) DropGrant(ctx context.Context, userID, appID int) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		n, err := tx.AppGrant.Delete().Where(appgrant.UserID(userID), appgrant.AppID(appID)).Exec(ctx)
		if err == nil && n == 0 {
			return ErrNotFound
		}
		if err == nil {
			_, err = dropCards(ctx, tx, userID, appID)
		}
		return err
	})
}

// Grants 是 userID 同意过的应用，最近用过的在前，带着是哪个应用。
func (s *Service) Grants(ctx context.Context, userID int) ([]*ent.AppGrant, error) {
	return s.db.AppGrant.Query().Where(appgrant.UserID(userID)).WithApp().
		Order(appgrant.ByUsedAt(entsql.OrderDesc()), appgrant.ByID(entsql.OrderDesc())).All(ctx)
}

// ---- 用户 ----

// Member 按编号找用户。注销了的、机器人账号当作没有。
func (s *Service) Member(ctx context.Context, id int) (*ent.User, error) {
	u, err := s.db.User.Get(ctx, id)
	if ent.IsNotFound(err) || err == nil && (IsDeleted(u) || u.Bot) {
		return nil, ErrNotFound
	}
	return u, err
}

// checkAppKey 检查应用给一笔起的 key：看得见的英文字符，不能有空格，不能是退款用的。
func checkAppKey(key string) bool {
	return key != "" && len(key) <= maxAppKeyName && !strings.HasPrefix(key, refundPrefix) &&
		!strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' })
}

// AppCoins 是应用给 userID 加（正数）或者扣（负数）星砂。扣的时候余额不够返回 ErrCoins，一点也不扣。
// 同一个 key 再来一次，人和数额都一样就原样返回上次那一笔，第二个返回值是 true；不一样返回 ErrAppKey。
func (s *Service) AppCoins(ctx context.Context, a *ent.App, userID, amount int, key, reason string) (*ent.AppCoin, bool, error) {
	reason = strings.Join(strings.Fields(reason), " ")
	fe := FormError{}
	if amount == 0 || amount > AdminCoinsMax || amount < -AdminCoinsMax {
		fe["amount"] = "err.coins_amount"
	}
	if !checkAppKey(key) {
		fe["key"] = "err.app_key"
	}
	if n := utf8.RuneCountInString(reason); n == 0 || n > coinNoteMax {
		fe["reason"] = "err.app_reason"
	}
	if len(fe) > 0 {
		return nil, false, fe
	}
	return s.appCoins(ctx, a, key, func(tx *ent.Tx) (int, int, string, error) {
		if amount > 0 {
			// 应用那一行锁着，几笔一起来也不会超。退款不算在里面。
			added, err := sumCoins(ctx, tx.AppCoin.Query().Where(appcoin.AppID(a.ID), appcoin.Day(s.Today()), appcoin.AmountGT(0), appcoin.Not(appcoin.KeyHasPrefix(refundPrefix))))
			if err != nil {
				return 0, 0, "", err
			}
			if added+amount > a.CoinCap {
				return 0, 0, "", ErrAppCap
			}
		} else if g, err := grantOf(ctx, tx.AppGrant, userID, a.ID); err != nil {
			return 0, 0, "", err
		} else if !GrantHas(g, ScopeCoins) {
			return 0, 0, "", ErrAppGrant
		}
		return userID, amount, reason, nil
	}, func(x *ent.AppCoin) bool { return x.UserID == userID && x.Amount == amount })
}

// AppRefund 把 key 那一笔扣掉的星砂退回去，不算在每天的上限里。退过了再来一次，原样返回上次退的那一笔。
func (s *Service) AppRefund(ctx context.Context, a *ent.App, userID int, key, reason string) (*ent.AppCoin, bool, error) {
	reason = strings.Join(strings.Fields(reason), " ")
	if n := utf8.RuneCountInString(reason); n == 0 || n > coinNoteMax {
		return nil, false, FormError{"reason": "err.app_reason"}
	}
	return s.appCoins(ctx, a, refundPrefix+key, func(tx *ent.Tx) (int, int, string, error) {
		old, err := tx.AppCoin.Query().Where(appcoin.AppID(a.ID), appcoin.Key(key), appcoin.UserID(userID), appcoin.AmountLT(0)).Only(ctx)
		if ent.IsNotFound(err) {
			return 0, 0, "", ErrAppRefund
		}
		if err != nil {
			return 0, 0, "", err
		}
		return userID, -old.Amount, reason, nil
	}, func(x *ent.AppCoin) bool { return x.UserID == userID })
}

// appCoins 是加减星砂共用的部分：锁住应用（同一个应用的一笔一笔来），看 key 用过没有，没有就问 plan 给谁、多少、写什么原因。
func (s *Service) appCoins(ctx context.Context, a *ent.App, key string, plan func(tx *ent.Tx) (userID, amount int, reason string, err error), same func(*ent.AppCoin) bool) (*ent.AppCoin, bool, error) {
	var out *ent.AppCoin
	again := false
	err := s.tx(ctx, func(tx *ent.Tx) error {
		out, again = nil, false
		if err := s.lockRows(ctx, tx, app.Table, forNoKeyUpdate, a.ID); err != nil {
			return err
		}
		old, err := tx.AppCoin.Query().Where(appcoin.AppID(a.ID), appcoin.Key(key)).Only(ctx)
		if err == nil {
			if !same(old) {
				return ErrAppKey
			}
			out, again = old, true
			return nil
		}
		if !ent.IsNotFound(err) {
			return err
		}
		uid, amount, reason, err := plan(tx)
		if err != nil {
			return err
		}
		now := s.Now()
		bal, err := s.changeCoins(ctx, tx, uid, amount, coinlog.ReasonApp, coinEntry{note: a.Name + "：" + reason}, now)
		if err != nil {
			return err
		}
		out, err = tx.AppCoin.Create().SetAppID(a.ID).SetUserID(uid).SetKey(key).SetAmount(amount).SetBalance(bal).SetDay(s.day(now)).SetCreatedAt(now).Save(ctx)
		return err
	})
	return out, again, err
}

// AppBadge 是应用给一个人发（give）或者收回一枚本站的勋章。
func (s *Service) AppBadge(ctx context.Context, a *ent.App, u *ent.User, badge int, give bool) error {
	if only := AppBadges(a); len(only) > 0 && !slices.Contains(only, badge) {
		return ErrAppBadge
	}
	if !give {
		return s.TakeBadge(ctx, a.Edges.User, badge, u.ID)
	}
	_, err := s.GiveBadge(ctx, a.Edges.User, badge, u.Username)
	return err
}

// ---- 通知 ----

// AppNotify 给 userID 发一条通知。link 只能是站内的根路径，或者应用自己网站上的地址：密钥丢了也没法拿它把人骗到别处。
// key 可以不写；写了的话同一个 key 只发一次，第二个返回值是 true。
func (s *Service) AppNotify(ctx context.Context, a *ent.App, userID int, text, link, key string) (bool, error) {
	text, link = strings.Join(strings.Fields(text), " "), strings.TrimSpace(link)
	fe := FormError{}
	if n := utf8.RuneCountInString(text); n == 0 || n > MaxAppNote {
		fe["text"] = "err.app_note"
	}
	if len(link) > 1000 || !appLink(a, link) {
		fe["link"] = "err.app_link"
	}
	if key != "" && !checkAppKey(key) {
		fe["key"] = "err.app_key"
	}
	if len(fe) > 0 {
		return false, fe
	}
	again := false
	err := s.tx(ctx, func(tx *ent.Tx) error {
		again = false
		if err := s.lockRows(ctx, tx, app.Table, forNoKeyUpdate, a.ID); err != nil {
			return err
		}
		if key != "" {
			old, err := tx.AppNote.Query().Where(appnote.AppID(a.ID), appnote.Key(key)).Only(ctx)
			if err == nil && old.UserID == userID {
				again = true
				return nil
			}
			if err == nil {
				return ErrAppKey
			}
			if !ent.IsNotFound(err) {
				return err
			}
		}
		if g, err := grantOf(ctx, tx.AppGrant, userID, a.ID); err != nil {
			return err
		} else if !GrantHas(g, ScopeNotify) {
			return ErrAppGrant
		}
		now := s.Now()
		n, err := tx.AppNote.Query().Where(appnote.AppID(a.ID), appnote.UserID(userID), appnote.Day(s.day(now))).Count(ctx)
		if err != nil {
			return err
		}
		if n >= AppNotesPerDay {
			return ErrAppNotes
		}
		c := tx.AppNote.Create().SetAppID(a.ID).SetUserID(userID).SetText(text).SetLink(link).SetDay(s.day(now)).SetCreatedAt(now)
		if key != "" {
			c.SetKey(key)
		}
		if err := c.Exec(ctx); err != nil {
			return err
		}
		s.emit(tx, Event{Kind: EventNotify, Users: []int{userID}})
		return nil
	})
	return again, err
}

// appLink 检查通知里的地址。
func appLink(a *ent.App, link string) bool {
	if link == "" {
		return true
	}
	if strings.ContainsFunc(link, func(r rune) bool { return r <= ' ' || r == 0x7f || r == '\\' }) {
		return false
	}
	if strings.HasPrefix(link, "/") {
		return !strings.HasPrefix(link, "//")
	}
	u, err := url.Parse(link)
	home, herr := url.Parse(a.HomeURL)
	return err == nil && herr == nil && u.User == nil && u.Scheme == home.Scheme && strings.EqualFold(u.Host, home.Host)
}

// AppNotesOf 是通知页上"来自应用"的那几条：没看过的，加上最近一个月的，新的在前。
func (s *Service) AppNotesOf(ctx context.Context, userID int, unread bool) ([]*ent.AppNote, error) {
	q := s.db.AppNote.Query().Where(appnote.UserID(userID))
	if unread {
		q.Where(appnote.ReadAtIsNil())
	} else {
		q.Where(appnote.Or(appnote.ReadAtIsNil(), appnote.CreatedAtGT(s.Now().Add(-appNoteDays*24*time.Hour))))
	}
	return q.WithApp().Order(appnote.ByID(entsql.OrderDesc())).Limit(AppNotesShown).All(ctx)
}

// UnreadAppNotes 是应用发来的、没看过的有几条，算进铃铛。
func (s *Service) UnreadAppNotes(ctx context.Context, userID int) (int, error) {
	return s.db.AppNote.Query().Where(appnote.UserID(userID), appnote.ReadAtIsNil()).Count(ctx)
}

// MarkAppNotesRead 把应用发来的都标成看过了。
func (s *Service) MarkAppNotesRead(ctx context.Context, userID int) error {
	fresh := appnote.And(appnote.UserID(userID), appnote.ReadAtIsNil())
	// 每次打开通知页都会来，没有新的时不用开事务。
	if any, err := s.db.AppNote.Query().Where(fresh).Exist(ctx); err != nil || !any {
		return err
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		return tx.AppNote.Update().Where(fresh).SetReadAt(s.Now()).Exec(ctx)
	})
}
