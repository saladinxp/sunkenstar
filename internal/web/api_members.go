package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// 只有外接应用能做的事（见 forum.CreateApp）：查用户、加减星砂、给会员天数、发勋章、发通知、禁言。API 令牌勾不到这些。
//
// 还是故意没有的：密码、邮箱（用户登录应用时自己同意给看的除外）、封禁、站点设置、备份和升级。

var (
	pMember = apiParam{name: "member_id", kind: kindInt, required: true, doc: bi{"用户编号：登录时 userinfo 中的 id，或 find_member 查询到的 id", "Member ID, from id in userinfo or from find_member"}}
	pBadge  = apiParam{name: "badge_id", kind: kindInt, required: true, doc: bi{"勋章编号，见 list_badges", "Badge ID, from list_badges"}}
	pKey    = apiParam{name: "key", kind: kindString, required: true, doc: bi{"该笔操作的编号，例如订单号，最多 64 个英文字符，不能包含空格。同一编号只处理一次：未收到响应时原样重发，不会重复扣除", "Your own ID for this entry, such as an order number: up to 64 printable ASCII characters, no spaces. Each key counts once, so if you get no answer, send the same request again"}}
	pWhy    = apiParam{name: "reason", kind: kindString, required: true, doc: bi{"原因，用户可在星砂流水中看到，最多 100 个字", "Reason, shown in the member's stardust history, up to 100 characters"}}
)

// muteDurations 是应用能禁言多久。没有永久：那是管理员的事。
var muteDurations = slices.DeleteFunc(slices.Clone(forum.BanDurations), func(d string) bool { return d == "forever" })

func init() { apiOps = append(apiOps, memberOps...) }

var memberOps = []apiOp{
	{
		name: "find_member", method: http.MethodGet, path: "/members", scopes: []string{forum.ScopeMembers},
		doc:    bi{"按名字查找用户，须填写完整名字，不区分大小写。", "Find a member by full name, case-insensitive."},
		params: []apiParam{{name: "name", kind: kindString, required: true, doc: bi{"用户名", "Member name"}}},
		run: func(s *Server, c *apiCall) (any, error) {
			u, err := s.svc.UserByName(c.ctx, c.str("name"))
			if err != nil {
				return nil, err
			}
			if u.Bot {
				return nil, forum.ErrNotFound
			}
			return s.appMember(c, u)
		},
	},
	{
		name: "get_member", method: http.MethodGet, path: "/members/{member_id}", scopes: []string{forum.ScopeMembers},
		doc:    bi{"查看用户的公开资料：名字、头像、等级、头衔、身份、注册时间、是否为会员（vip），以及该用户同意授予你的权限（allowed）。拥有“发放会员天数”权限的，还可查看会员到期时间（vip_until）。", "A member's public profile: name, avatar, level, title, role, join date, whether they are a premium member (vip), and what they have allowed your app to do (allowed). With the vip permission, also when their premium ends (vip_until)."},
		params: []apiParam{pMember},
		run: func(s *Server, c *apiCall) (any, error) {
			u, err := s.svc.Member(c.ctx, c.num("member_id", 0))
			if err != nil {
				return nil, err
			}
			return s.appMember(c, u)
		},
	},
	{
		name: "change_coins", method: http.MethodPost, path: "/members/{member_id}/coins", scopes: []string{forum.ScopeCoins},
		doc: bi{"增加（正数）或扣除（负数）星砂。扣除时，用户须登录过你的应用并同意此项权限，余额不足则不扣除。增加有每日上限，在后台设置。", "Add (positive) or take (negative) stardust. Taking requires that the member has signed in to your app and allowed it, and fails without taking anything if they don't have enough. Adding is limited per day by the admin."},
		params: []apiParam{
			pMember,
			{name: "amount", kind: kindInt, required: true, doc: bi{"数额，不能为 0；负数表示扣除", "How much, not 0; negative takes"}},
			pKey, pWhy,
		},
		run: func(s *Server, c *apiCall) (any, error) {
			u, err := s.svc.Member(c.ctx, c.num("member_id", 0))
			if err != nil {
				return nil, err
			}
			x, again, err := s.svc.AppCoins(c.ctx, c.app, u.ID, c.num("amount", 0), c.str("key"), c.str("reason"))
			return coinOf(x, again), err
		},
	},
	{
		name: "refund_coins", method: http.MethodPost, path: "/members/{member_id}/refund", scopes: []string{forum.ScopeCoins},
		doc:    bi{"将扣除的一笔星砂全额退回，不计入每日增加星砂的上限。同一笔只能退回一次。", "Give back one of your deductions in full. Refunds don't count toward the daily limit, and each deduction can be refunded once."},
		params: []apiParam{pMember, {name: "key", kind: kindString, required: true, doc: bi{"扣除该笔时使用的 key", "The key of the deduction"}}, pWhy},
		run: func(s *Server, c *apiCall) (any, error) {
			x, again, err := s.svc.AppRefund(c.ctx, c.app, c.num("member_id", 0), c.str("key"), c.str("reason"))
			return coinOf(x, again), err
		},
	},
	{
		name: "give_vip", method: http.MethodPost, path: "/members/{member_id}/vip", scopes: []string{forum.ScopeVIP},
		doc: bi{"为用户开通会员，未到期的顺延。用户会收到通知，其中注明由你的应用发放。每日发放总天数的上限在后台设置；会员插件未开启时无法发放。", "Give a member premium days; if they already have premium, the days are added after its end. They are notified, with your app's name. The admin sets how many days you may give per day in total. Fails while the premium plugin is off."},
		params: []apiParam{
			pMember,
			{name: "days", kind: kindInt, required: true, doc: bi{"天数，1 到 3650", "How many days, 1 to 3650"}},
			pKey,
		},
		run: func(s *Server, c *apiCall) (any, error) {
			x, again, err := s.svc.AppGiveVIP(c.ctx, c.app, c.num("member_id", 0), c.num("days", 0), c.str("key"))
			return vipOf(x, again), err
		},
	},
	{
		name: "refund_vip", method: http.MethodPost, path: "/members/{member_id}/vip/refund", scopes: []string{forum.ScopeVIP}, destroys: true,
		doc:    bi{"退回已发放的一笔会员，收回该笔中尚未使用的天数，其他来源（管理员发放、商城兑换、其他应用发放）的天数不受影响。返回的 days 为负数，表示收回的天数，不足一天按一天计；已全部使用则为 0。同一笔只能退回一次，退回的天数不返还到当日额度。", "Take back one of your grants: only its unused days. Days from anywhere else (the admin, the shop, other apps) stay. days in the response is negative, how many were taken back, with part of a day counted as one, or 0 if all were used. Each grant can be refunded once, and refunds don't free up today's limit."},
		params: []apiParam{pMember, {name: "key", kind: kindString, required: true, doc: bi{"发放该笔时使用的 key", "The key of the grant"}}},
		run: func(s *Server, c *apiCall) (any, error) {
			x, again, err := s.svc.AppTakeVIP(c.ctx, c.app, c.num("member_id", 0), c.str("key"))
			return vipOf(x, again), err
		},
	},
	{
		name: "list_badges", method: http.MethodGet, path: "/badges", scopes: []string{forum.ScopeBadges},
		doc: bi{"列出可发放的勋章（由管理员在后台“勋章”中创建）。", "List the badges you may give, made by the admin under Admin → Badges."},
		run: func(s *Server, c *apiCall) (any, error) {
			bs, err := s.svc.SiteBadges(c.ctx)
			if err != nil {
				return nil, err
			}
			only, out := forum.AppBadges(c.app), badgesJSON{Badges: []badgeJSON{}}
			for _, b := range bs {
				if len(only) == 0 || slices.Contains(only, b.Site) {
					out.Badges = append(out.Badges, badgeJSON{ID: b.Site, Name: b.Name, Description: b.About})
				}
			}
			return out, nil
		},
	},
	{
		name: "give_badge", method: http.MethodPost, path: "/members/{member_id}/badges", scopes: []string{forum.ScopeBadges},
		doc:    bi{"向用户发放一枚勋章，用户会收到通知。已拥有该勋章时重复发放没有影响。", "Give a member a badge; they are notified. Giving one they already have does nothing."},
		params: []apiParam{pMember, pBadge},
		run:    func(s *Server, c *apiCall) (any, error) { return apiBadge(s, c, true) },
	},
	{
		name: "take_badge", method: http.MethodDelete, path: "/members/{member_id}/badges/{badge_id}", scopes: []string{forum.ScopeBadges}, destroys: true,
		doc:    bi{"收回一枚勋章，例如已到期的勋章。", "Take a badge back, for example when it expires."},
		params: []apiParam{pMember, pBadge},
		run:    func(s *Server, c *apiCall) (any, error) { return apiBadge(s, c, false) },
	},
	{
		name: "notify_member", method: http.MethodPost, path: "/members/{member_id}/notifications", scopes: []string{forum.ScopeNotify},
		doc: bi{"向用户发送一条通知，显示在其通知铃铛中，并注明由你的应用发送。用户须登录过你的应用并同意此项权限；每位用户每天最多 10 条。", "Send a member a notification. It shows under their bell with your app's name. They must have signed in to your app and allowed it; up to 10 a day per member."},
		params: []apiParam{
			pMember,
			{name: "text", kind: kindString, required: true, doc: bi{"内容，纯文字，最多 200 个字", "Plain text, up to 200 characters"}},
			{name: "link", kind: kindString, doc: bi{"点击后跳转的地址：论坛内的地址（以 / 开头），或你登记的网站上的地址", "Where it leads: a path on the forum (starting with /) or an address on your registered website"}},
			{name: "key", kind: kindString, doc: bi{"该条通知的编号，填写后同一编号只发送一次", "Your own ID for it; with a key, each one is sent once"}},
		},
		run: func(s *Server, c *apiCall) (any, error) {
			u, err := s.svc.Member(c.ctx, c.num("member_id", 0))
			if err != nil {
				return nil, err
			}
			if _, err := s.svc.AppNotify(c.ctx, c.app, u.ID, c.str("text"), c.str("link"), c.str("key")); err != nil {
				return nil, err
			}
			return okJSON{OK: true}, nil
		},
	},
	{
		name: "mute_member", method: http.MethodPost, path: "/members/{member_id}/mute", scopes: []string{forum.ScopeMute},
		doc: bi{"禁言：用户仍可登录和浏览，不能发言。对已被禁言更长时间或已被封禁的用户不作更改，返回 403。操作会记入版务日志。", "Mute a member: they can still sign in and read, but not post. Someone already muted for longer or banned is left as is (403). Written to the moderation log."},
		params: []apiParam{
			pMember,
			{name: "duration", kind: kindString, required: true, enum: muteDurations, doc: bi{"时长", "For how long"}},
			{name: "reason", kind: kindString, doc: bi{"理由，对方可见", "Why; the member can see it"}},
		},
		run: func(s *Server, c *apiCall) (any, error) {
			u, err := s.svc.Member(c.ctx, c.num("member_id", 0))
			if err != nil {
				return nil, err
			}
			in := forum.RestrictInput{Kind: user.BanKindMute, Duration: c.str("duration"), Reason: c.str("reason"), Raise: true}
			if u, _, err = s.svc.Restrict(c.ctx, c.me, u.ID, in); err != nil {
				return nil, err
			}
			return s.appMember(c, u)
		},
	},
	{
		name: "unmute_member", method: http.MethodDelete, path: "/members/{member_id}/mute", scopes: []string{forum.ScopeMute},
		doc:    bi{"解除禁言。无法解除封禁，封禁须由管理员解除。", "Lift a mute. Bans can only be lifted by a moderator."},
		params: []apiParam{pMember},
		run: func(s *Server, c *apiCall) (any, error) {
			u, err := s.svc.Unmute(c.ctx, c.me, c.num("member_id", 0))
			if err != nil {
				return nil, err
			}
			return s.appMember(c, u)
		},
	},
}

// coinJSON 是加减星砂的一笔。
type coinJSON struct {
	ID        int       `json:"id"`
	Member    int       `json:"member_id"`
	Amount    int       `json:"amount"`
	Balance   int       `json:"balance"` // 这一笔以后还有多少
	Key       string    `json:"key"`
	CreatedAt time.Time `json:"created_at"`
	Again     bool      `json:"repeated,omitempty"` // 这个 key 以前做过了，返回的是那一次的结果
}

// vipJSON 是给会员天数的一笔。
type vipJSON struct {
	ID        int       `json:"id"`
	Member    int       `json:"member_id"`
	Days      int       `json:"days"`
	Until     time.Time `json:"until"` // 做完这一笔，他的会员到什么时候
	Key       string    `json:"key"`
	CreatedAt time.Time `json:"created_at"`
	Again     bool      `json:"repeated,omitempty"`
}

func vipOf(x *ent.AppVIP, again bool) vipJSON {
	if x == nil {
		return vipJSON{}
	}
	return vipJSON{ID: x.ID, Member: x.UserID, Days: x.Days, Until: x.Until, Key: x.Key, CreatedAt: x.CreatedAt, Again: again}
}

type badgeJSON struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type badgesJSON struct {
	Badges []badgeJSON `json:"badges"`
}

func coinOf(x *ent.AppCoin, again bool) coinJSON {
	if x == nil {
		return coinJSON{}
	}
	return coinJSON{ID: x.ID, Member: x.UserID, Amount: x.Amount, Balance: x.Balance, Key: x.Key, CreatedAt: x.CreatedAt, Again: again}
}

// appMember 是应用看到的用户：公开资料，加上他同意过什么。
func (s *Server) appMember(c *apiCall, u *ent.User) (any, error) {
	return s.memberFor(c.ctx, c.r, c.app, u)
}

func (s *Server) memberFor(ctx context.Context, r *http.Request, a *ent.App, u *ent.User) (memberJSON, error) {
	m := s.memberOf(ctx, r, u)
	g, err := s.svc.Grant(ctx, u.ID, a.ID)
	if err != nil {
		return m, err
	}
	for _, x := range forum.GrantNeeds(a) {
		if forum.GrantHas(g, x) {
			m.Allowed = append(m.Allowed, x)
		}
	}
	if slices.Contains(m.Allowed, forum.ScopeCoins) {
		m.Coins = &u.Coins
	}
	if m.VIP && slices.Contains(forum.AppScopesOf(a), forum.ScopeVIP) {
		m.VIPUntil = u.VipUntil
	}
	return m, nil
}

func apiBadge(s *Server, c *apiCall, give bool) (any, error) {
	u, err := s.svc.Member(c.ctx, c.num("member_id", 0))
	if err != nil {
		return nil, err
	}
	if err := s.svc.AppBadge(c.ctx, c.app, u, c.num("badge_id", 0), give); err != nil {
		return nil, err
	}
	return okJSON{OK: true}, nil
}

// apiAppErr 是外接应用才会遇到的错误，认不出来的返回 nil。
func apiAppErr(err error) *apiError {
	for _, x := range []struct {
		err       error
		status    int
		code, key string
	}{
		{forum.ErrCoins, http.StatusConflict, "not_enough", "api.err.coins"},
		{forum.ErrAppGrant, http.StatusForbidden, "not_allowed", "api.err.grant"},
		{forum.ErrAppKey, http.StatusConflict, "key_used", "api.err.key"},
		{forum.ErrAppCap, http.StatusForbidden, "coin_cap", "api.err.cap"},
		{forum.ErrAppVIPCap, http.StatusForbidden, "vip_cap", "api.err.vip_cap"},
		{forum.ErrAppVIPOff, http.StatusForbidden, "vip_off", "api.err.vip_off"},
		{forum.ErrVIPEnough, http.StatusConflict, "vip_full", "api.err.vip_full"},
		{forum.ErrAppVIPRefund, http.StatusNotFound, "not_found", "api.err.vip_refund"},
		{forum.ErrAppNotes, http.StatusTooManyRequests, "note_limit", "api.err.notes"},
		{forum.ErrAppBadge, http.StatusForbidden, "badge", "api.err.badge"},
		{forum.ErrAppRefund, http.StatusNotFound, "not_found", "api.err.refund"},
		{forum.ErrAppPlace, http.StatusForbidden, "place", "api.err.place"},
		{forum.ErrAppSlot, http.StatusNotFound, "not_found", "api.err.slot"},
	} {
		if errors.Is(err, x.err) {
			return &apiError{status: x.status, code: x.code, key: x.key}
		}
	}
	return nil
}

// appJSON 是 whoami 里外接应用自己的情况。
type appJSON struct {
	ClientID  string   `json:"client_id"`
	CoinCap   int      `json:"coin_cap_per_day"`
	VIPCap    int      `json:"vip_cap_per_day"` // 每天最多给几天会员
	Callbacks []string `json:"redirect_uris"`
	Places    []string `json:"card_places"` // 能在哪几个地方放卡片，见 set_card
}

func appOf(a *ent.App) *appJSON {
	if a == nil {
		return nil
	}
	return &appJSON{ClientID: a.ClientID, CoinCap: a.CoinCap, VIPCap: a.VipCap, Callbacks: append([]string{}, forum.AppCallbacks(a)...),
		Places: append([]string{}, forum.AppPlaces(a)...)}
}
