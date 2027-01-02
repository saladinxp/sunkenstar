package forum

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/shopcode"
	"sunkenstar/internal/ent/shopitem"
	"sunkenstar/internal/ent/shoporder"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/ent/userbadge"
	"sunkenstar/internal/i18n"
)

// 星砂商城（官方插件，默认关闭）：管理员上架东西，大家拿星砂换。几种东西：
//
//   - 本站的勋章：换到马上戴上；
//   - 兑换码：先贴进来一批，一人发一个，发完就没了；
//   - 要管理员动手的：寄东西、改头衔……换的时候能填一句话，管理员处理完写一句回复，铃铛会响；
//   - 会员：换到马上开通几天，没到期再换就往后加（要打开"会员"插件，见 vip.go）；
//   - 用在自己帖子上的两样道具：顶上去、标题上颜色。在帖子页上用，不在商城里换（见 props.go）。
//
// 扣星砂、减库存、发东西在一个事务里，不会扣了没给，也不会多卖。

const (
	MaxShopItems  = 60
	MaxShopName   = 30
	MaxShopAbout  = 200
	MaxShopAsk    = 60
	MaxShopText   = 200 // 换的人填的、管理员回的最多多少个字
	MaxShopPrice  = 1000000
	MaxShopStock  = 100000
	MaxShopPaste  = 1000 // 一次最多贴几个码
	MaxShopCode   = 200  // 一个码最多多少个字
	ShopOrderPage = 30
	maxShopKey    = 40
)

// 几种东西，和表里的 kind 一样。
const (
	ShopBadge  = "badge"
	ShopCodes  = "code"
	ShopManual = "manual"
	ShopVIP    = "vip"
)

// ShopKinds 是上架时选的先后。
var ShopKinds = []string{ShopManual, ShopCodes, ShopBadge, ShopVIP, ShopBump, ShopTint}

var (
	ErrShopGone  = errors.New("forum: shop item sold out")
	ErrShopLimit = errors.New("forum: shop item limit reached")
	ErrShopHave  = errors.New("forum: badge already owned")
	ErrShopLevel = errors.New("forum: level too low for this shop item")
	ErrShopDone  = errors.New("forum: shop order already handled")
)

// ShopInput 是上架、改一件时填的。Kind 只有上架时看。
type ShopInput struct {
	Kind, Name, About string
	Ask               string // manual：让人填什么，空的是不用填
	Badge             int
	Days              int // vip：开通几天；tint：亮几天
	Price             int
	Stock             int // -1 是不限；兑换码不看它
	PerUser, MinLevel int
	Image             string // 自己传的图，空的是用自带的图案
	ImageFull         bool   // 图铺满上半块，不然当图标放中间
	Codes             string // 兑换码，一行一个；改的时候是再加这些
}

// ShopRow 是列出来的一件。
type ShopRow struct {
	*ent.ShopItem
	Left    int   // 还剩几件，-1 是不限
	Waiting int   // 有几单等着处理
	Emblem  Badge // 是勋章时
	Lost    bool  // 勋章被删了，换不了
	Asleep  bool  // 是会员，可是"会员"插件没开，换不了
}

// CanSell 表示现在换得到：没下架、还有、勋章还在、插件开着。
func (r ShopRow) CanSell() bool { return !r.Off && !r.Lost && !r.Asleep && r.Left != 0 }

func withN(key string, n int) string { return i18n.With(key, strconv.Itoa(n)) }

func (in *ShopInput) check() FormError {
	fe := FormError{}
	in.Name, in.Ask = oneLine(in.Name), oneLine(in.Ask)
	in.About = strings.TrimSpace(strings.ReplaceAll(in.About, "\r\n", "\n"))
	switch n := utf8.RuneCountInString(in.Name); {
	case n == 0:
		fe["name"] = "err.name_empty"
	case n > MaxShopName:
		fe["name"] = withN("err.shop_long", MaxShopName)
	}
	if utf8.RuneCountInString(in.About) > MaxShopAbout {
		fe["about"] = withN("err.shop_long", MaxShopAbout)
	}
	if utf8.RuneCountInString(in.Ask) > MaxShopAsk {
		fe["ask"] = withN("err.shop_long", MaxShopAsk)
	}
	if in.Price < 0 || in.Price > MaxShopPrice {
		fe["price"] = withN("err.shop_num", MaxShopPrice)
	}
	if in.Stock < -1 || in.Stock > MaxShopStock {
		fe["stock"] = withN("err.shop_num", MaxShopStock)
	}
	if in.PerUser < 0 || in.PerUser > MaxShopStock {
		fe["per_user"] = withN("err.shop_num", MaxShopStock)
	}
	if in.MinLevel < 0 || in.MinLevel > MaxLevel {
		fe["min_level"] = withN("err.shop_num", MaxLevel)
	}
	if in.Image == "" {
		in.ImageFull = false
	} else if !HeroImageOK(in.Image) {
		fe["image"] = "err.hero_image"
	}
	return fe
}

// shopCodes 把贴进来的拆成一个个码，去掉空行和重复的。
func shopCodes(text string) ([]string, string) {
	var out []string
	seen := map[string]bool{}
	for l := range strings.Lines(text) {
		c := oneLine(l)
		if c == "" || seen[c] {
			continue
		}
		if utf8.RuneCountInString(c) > MaxShopCode {
			return nil, withN("err.shop_code_long", MaxShopCode)
		}
		seen[c] = true
		if out = append(out, c); len(out) > MaxShopPaste {
			return nil, withN("err.shop_codes_many", MaxShopPaste)
		}
	}
	return out, ""
}

// ShopItems 列出商城里的东西：便宜的在前，换完了的、下架的排后面。all 连下架的、因为插件没开换不了的也列（后台用）。
func (s *Service) ShopItems(ctx context.Context, all bool) ([]ShopRow, error) {
	vip, err := s.PluginOn(ctx, PluginVIP)
	if err != nil {
		return nil, err
	}
	q := s.db.ShopItem.Query()
	if !all {
		q.Where(shopitem.Off(false))
		if !vip {
			q.Where(shopitem.KindNEQ(shopitem.KindVip))
		}
	}
	items, err := q.Order(ent.Asc(shopitem.FieldPrice, shopitem.FieldID)).All(ctx)
	if err != nil || len(items) == 0 {
		return nil, err
	}
	type count struct {
		ItemID int `json:"item_id"`
		N      int `json:"n"`
	}
	var codes, waits []count
	if err := s.db.ShopCode.Query().GroupBy(shopcode.FieldItemID).Aggregate(ent.As(ent.Count(), "n")).Scan(ctx, &codes); err != nil {
		return nil, err
	}
	if all {
		err := s.db.ShopOrder.Query().Where(shoporder.StatusEQ(shoporder.StatusWait), shoporder.ItemIDNotNil()).
			GroupBy(shoporder.FieldItemID).Aggregate(ent.As(ent.Count(), "n")).Scan(ctx, &waits)
		if err != nil {
			return nil, err
		}
	}
	badges := map[int]Badge{}
	if slices.ContainsFunc(items, func(i *ent.ShopItem) bool { return i.Kind == shopitem.KindBadge }) {
		bs, err := s.SiteBadges(ctx)
		if err != nil {
			return nil, err
		}
		for _, b := range bs {
			badges[b.Site] = b
		}
	}
	of := func(cs []count, id int) int {
		if i := slices.IndexFunc(cs, func(c count) bool { return c.ItemID == id }); i >= 0 {
			return cs[i].N
		}
		return 0
	}
	out := make([]ShopRow, len(items))
	for i, it := range items {
		r := ShopRow{ShopItem: it, Left: it.Stock, Waiting: of(waits, it.ID)}
		switch it.Kind {
		case shopitem.KindCode:
			r.Left = of(codes, it.ID)
		case shopitem.KindBadge:
			b, ok := badges[it.Badge]
			r.Emblem, r.Lost = b, !ok
		case shopitem.KindVip:
			r.Asleep = !vip
		}
		out[i] = r
	}
	slices.SortStableFunc(out, func(a, b ShopRow) int {
		switch {
		case a.CanSell() == b.CanSell():
			return 0
		case a.CanSell():
			return -1
		}
		return 1
	})
	return out, nil
}

// SaveShopItem 上架一件（id 是 0）或者改一件。返回这件东西和加进去几个兑换码。
func (s *Service) SaveShopItem(ctx context.Context, actor *ent.User, id int, in ShopInput) (*ent.ShopItem, int, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return nil, 0, ErrForbidden
	}
	fe := in.check()
	codes, bad := shopCodes(in.Codes)
	if bad != "" {
		fe["codes"] = bad
	}
	if id == 0 && !slices.Contains(ShopKinds, in.Kind) {
		fe["kind"] = "err.shop_kind"
	}
	if len(fe) > 0 {
		return nil, 0, fe
	}
	var it *ent.ShopItem
	added := 0
	err := s.tx(ctx, func(tx *ent.Tx) (err error) {
		added = 0
		kind := in.Kind
		if id > 0 {
			if it, err = s.lockShopItem(ctx, tx, id); err != nil {
				return err
			}
			kind = string(it.Kind)
		} else if n, err := tx.ShopItem.Query().Count(ctx); err != nil {
			return err
		} else if n >= MaxShopItems {
			return FormError{"name": withN("err.shop_many", MaxShopItems)}
		} else if IsProp(kind) {
			if has, err := tx.ShopItem.Query().Where(shopitem.KindEQ(shopitem.Kind(kind))).Exist(ctx); err != nil {
				return err
			} else if has {
				return FormError{"kind": "err.shop_one"} // 帖子页上一样只放一件
			}
		}
		if kind != ShopManual {
			in.Ask = ""
		}
		if kind != ShopBadge {
			in.Badge = 0
		} else if _, err := s.lockSiteBadge(ctx, tx, in.Badge); errors.Is(err, ErrNotFound) {
			return FormError{"badge": "err.shop_badge"}
		} else if err != nil {
			return err
		}
		switch {
		case kind == ShopTint && (in.Days < 1 || in.Days > MaxTintDays):
			return FormError{"days": withN("err.vip_days", MaxTintDays)}
		case kind == ShopVIP:
			if bad := vipDays(in.Days); bad != "" {
				return FormError{"days": bad}
			}
		case kind != ShopTint:
			in.Days = 0
		}
		if IsProp(kind) {
			in.Stock, in.PerUser = -1, 0 // 不限件数，一天几次在 props.go 里定
		}
		if kind == ShopCodes {
			in.Stock = -1
		} else {
			codes = nil
		}
		if id == 0 {
			it, err = tx.ShopItem.Create().SetKind(shopitem.Kind(kind)).SetName(in.Name).SetAbout(in.About).SetBadge(in.Badge).SetDays(in.Days).
				SetPrice(in.Price).SetStock(in.Stock).SetPerUser(in.PerUser).SetMinLevel(in.MinLevel).SetAsk(in.Ask).
				SetImage(in.Image).SetImageFull(in.ImageFull).SetCreatedAt(s.Now()).Save(ctx)
		} else {
			it, err = tx.ShopItem.UpdateOneID(id).SetName(in.Name).SetAbout(in.About).SetBadge(in.Badge).SetDays(in.Days).
				SetPrice(in.Price).SetStock(in.Stock).SetPerUser(in.PerUser).SetMinLevel(in.MinLevel).SetAsk(in.Ask).
				SetImage(in.Image).SetImageFull(in.ImageFull).Save(ctx)
		}
		if err != nil || len(codes) == 0 {
			return err
		}
		// 已经发出去的也认得出来：同一个码再贴一次，不能发给第二个人。
		sent, err := tx.ShopOrder.Query().Where(shoporder.ItemID(it.ID), shoporder.CodeNEQ("")).Select(shoporder.FieldCode).Strings(ctx)
		if err != nil {
			return err
		}
		have, err := tx.ShopCode.Query().Where(shopcode.ItemID(it.ID)).Select(shopcode.FieldCode).Strings(ctx)
		if err != nil {
			return err
		}
		old := make(map[string]bool, len(sent)+len(have))
		for _, c := range append(sent, have...) {
			old[c] = true
		}
		var rows []*ent.ShopCodeCreate
		for _, c := range codes {
			if !old[c] {
				rows = append(rows, tx.ShopCode.Create().SetItemID(it.ID).SetCode(c))
			}
		}
		for part := range slices.Chunk(rows, 200) {
			if err := tx.ShopCode.CreateBulk(part...).Exec(ctx); err != nil {
				return err
			}
		}
		added = len(rows)
		return nil
	})
	return it, added, err
}

func (s *Service) lockShopItem(ctx context.Context, tx *ent.Tx, id int) (*ent.ShopItem, error) {
	if err := s.lockRows(ctx, tx, shopitem.Table, forNoKeyUpdate, id); err != nil {
		return nil, err
	}
	it, err := tx.ShopItem.Get(ctx, id)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	return it, err
}

// SetShopItemOff 下架或者重新上架一件。
func (s *Service) SetShopItemOff(ctx context.Context, actor *ent.User, id int, off bool) (*ent.ShopItem, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return nil, ErrForbidden
	}
	var it *ent.ShopItem
	err := s.tx(ctx, func(tx *ent.Tx) (err error) {
		if _, err = s.lockShopItem(ctx, tx, id); err != nil {
			return err
		}
		it, err = tx.ShopItem.UpdateOneID(id).SetOff(off).Save(ctx)
		return err
	})
	return it, err
}

// ClearShopCodes 把一件里还没发出去的兑换码都删掉（贴错了的时候），返回删了几个。
func (s *Service) ClearShopCodes(ctx context.Context, actor *ent.User, id int) (int, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return 0, ErrForbidden
	}
	n := 0
	err := s.tx(ctx, func(tx *ent.Tx) (err error) {
		if _, err = s.lockShopItem(ctx, tx, id); err != nil {
			return err
		}
		n, err = tx.ShopCode.Delete().Where(shopcode.ItemID(id)).Exec(ctx)
		return err
	})
	return n, err
}

// DeleteShopItem 删掉一件和它没发出去的兑换码。换过的单子留着，等处理的照样能处理。
func (s *Service) DeleteShopItem(ctx context.Context, actor *ent.User, id int) (*ent.ShopItem, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return nil, ErrForbidden
	}
	var it *ent.ShopItem
	err := s.tx(ctx, func(tx *ent.Tx) (err error) {
		if it, err = s.lockShopItem(ctx, tx, id); err != nil {
			return err
		}
		return tx.ShopItem.DeleteOneID(id).Exec(ctx)
	})
	return it, err
}

// BuyShopItem 拿星砂换一件，返回这一单（兑换码在里面）。key 是那个"确定"按钮带的，同一个 key 再来一次给的还是原来那一单。
// 错误：ErrShopGone 换完了、ErrShopLimit 换够了、ErrShopHave 已经有这枚勋章、ErrShopLevel 等级不够、ErrCoins 星砂不够、ErrVIPEnough 会员已经够长了。
func (s *Service) BuyShopItem(ctx context.Context, u *ent.User, id int, input, key string) (*ent.ShopOrder, error) {
	if u == nil {
		return nil, ErrForbidden
	}
	if s.NeedsVerify(u) {
		return nil, ErrUnverified // 不然能注册一堆号，攒了签到的星砂来换
	}
	if on, err := s.PluginOn(ctx, PluginShop); err != nil {
		return nil, err
	} else if !on || key == "" || len(key) > maxShopKey {
		return nil, ErrNotFound
	}
	input = shopText(input)
	if utf8.RuneCountInString(input) > MaxShopText {
		return nil, FormError{"input": withN("err.shop_long", MaxShopText)}
	}
	vip, err := s.PluginOn(ctx, PluginVIP)
	if err != nil {
		return nil, err
	}
	var o *ent.ShopOrder
	coins, until := u.Coins, u.VipUntil
	// 先锁这一件，再锁人（见 locks.go）：两个人抢最后一件时一个一个来。
	err = s.tx(ctx, func(tx *ent.Tx) error {
		it, err := s.lockShopItem(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := s.lockUser(ctx, tx, u.ID); err != nil {
			return err
		}
		o, err = tx.ShopOrder.Query().Where(shoporder.UserID(u.ID), shoporder.Key(key)).Only(ctx)
		if err == nil || !ent.IsNotFound(err) {
			return err // 连点了两下：上一下已经换好了
		}
		if it.Off || it.Kind == shopitem.KindVip && !vip || IsProp(string(it.Kind)) {
			return ErrNotFound
		}
		cur, err := s.lockSelf(ctx, tx, u) // 上面锁住了，这里是看他还在不在
		if err != nil {
			return err
		}
		if UserLevel(cur).N < it.MinLevel {
			return ErrShopLevel
		}
		if it.PerUser > 0 {
			n, err := tx.ShopOrder.Query().
				Where(shoporder.UserID(u.ID), shoporder.ItemID(id), shoporder.StatusNEQ(shoporder.StatusRefunded)).Count(ctx)
			if err != nil {
				return err
			}
			if n >= it.PerUser {
				return ErrShopLimit
			}
		}
		if it.Ask != "" && input == "" {
			return FormError{"input": i18n.With("err.shop_ask", it.Ask)}
		}
		if it.Ask == "" {
			input = ""
		}
		if it.Stock == 0 && it.Kind != shopitem.KindCode {
			return ErrShopGone
		}
		now, code, status := s.Now(), "", shoporder.StatusDone
		switch it.Kind {
		case shopitem.KindBadge:
			b, err := tx.SiteBadge.Get(ctx, it.Badge)
			if ent.IsNotFound(err) {
				return ErrShopGone
			}
			if err != nil {
				return err
			}
			if has, err := hasBadge(ctx, tx, u.ID, siteBadge(b).Key); err != nil {
				return err
			} else if has {
				return ErrShopHave
			}
			if err := s.award(ctx, tx, u.ID, siteBadge(b).Key, 0, now); err != nil {
				return err
			}
		case shopitem.KindCode:
			c, err := tx.ShopCode.Query().Where(shopcode.ItemID(id)).Order(ent.Asc(shopcode.FieldID)).First(ctx)
			if ent.IsNotFound(err) {
				return ErrShopGone
			}
			if err != nil {
				return err
			}
			if err := tx.ShopCode.DeleteOne(c).Exec(ctx); err != nil {
				return err
			}
			code = c.Code
		case shopitem.KindVip:
			if IsVIP(cur, now) && VIPForever(*cur.VipUntil, now) { // 一直有效的再加也没有用，不收这份星砂
				return ErrVIPEnough
			}
			to, err := s.extendVIP(ctx, tx, cur, it.Days, "", now)
			if err != nil {
				return err
			}
			until = &to
		default:
			status = shoporder.StatusWait
		}
		coins = cur.Coins
		if it.Price > 0 {
			if coins, err = s.changeCoins(ctx, tx, u.ID, -it.Price, coinlog.ReasonShop, coinEntry{note: it.Name}, now); err != nil {
				return err
			}
		}
		upd := tx.ShopItem.UpdateOneID(id).AddSold(1)
		if it.Stock > 0 {
			upd.AddStock(-1)
		}
		if err := upd.Exec(ctx); err != nil {
			return err
		}
		o, err = tx.ShopOrder.Create().SetUserID(u.ID).SetItemID(id).SetKey(key).SetKind(shoporder.Kind(it.Kind)).
			SetName(it.Name).SetPrice(it.Price).SetBadge(it.Badge).SetDays(it.Days).SetCode(code).SetInput(input).SetStatus(status).
			SetCreatedAt(now).Save(ctx)
		if err != nil {
			return err
		}
		s.tell(tx, HookOrder, Event{ID: o.ID, ActorID: u.ID})
		return nil
	})
	if err != nil {
		return nil, err
	}
	u.Coins, u.VipUntil = coins, until
	return o, nil
}

// shopText 收拾换的人填的、管理员回的一段话：留着换行，去掉看不见的控制字符。
func shopText(v string) string {
	v = strings.ToValidUTF8(strings.ReplaceAll(v, "\r\n", "\n"), "")
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' {
			return -1
		}
		return r
	}, v))
}

// FinishShopOrder 把等处理的一单标成处理好了，reply 是告诉他的一句话（快递单号、怎么用），会响他的铃铛。
func (s *Service) FinishShopOrder(ctx context.Context, actor *ent.User, id int, reply string) (*ent.ShopOrder, error) {
	return s.closeShopOrder(ctx, actor, id, reply, func(ctx context.Context, tx *ent.Tx, o *ent.ShopOrder) error {
		if o.Status != shoporder.StatusWait {
			return ErrShopDone
		}
		return tx.ShopOrder.UpdateOneID(id).SetStatus(shoporder.StatusDone).Exec(ctx)
	})
}

// RefundShopOrder 退掉一单：星砂还给他，库存加回去，勋章收回来，会员减掉那几天，用在帖子上的变回去。兑换码他已经看到了，不放回去再发给别人。
func (s *Service) RefundShopOrder(ctx context.Context, actor *ent.User, id int, reply string) (*ent.ShopOrder, error) {
	return s.closeShopOrder(ctx, actor, id, reply, func(ctx context.Context, tx *ent.Tx, o *ent.ShopOrder) error {
		if o.Status == shoporder.StatusRefunded {
			return ErrShopDone
		}
		if o.Price > 0 {
			_, err := s.changeCoins(ctx, tx, o.UserID, o.Price, coinlog.ReasonShop, coinEntry{note: o.Name, otherID: actor.ID}, s.Now())
			if err != nil {
				return err
			}
		}
		if o.Kind == shoporder.KindBadge {
			_, err := tx.UserBadge.Delete().Where(userbadge.UserID(o.UserID), userbadge.Badge(siteBadge(&ent.SiteBadge{ID: o.Badge}).Key)).Exec(ctx)
			if err != nil {
				return err
			}
		}
		if o.Kind == shoporder.KindVip {
			if err := s.shortenVIP(ctx, tx, o.UserID, o.Days, o.CreatedAt, s.Now()); err != nil {
				return err
			}
		}
		if IsProp(string(o.Kind)) {
			if err := s.refundProp(ctx, tx, o); err != nil {
				return err
			}
		}
		if o.ItemID != nil {
			it, err := tx.ShopItem.Get(ctx, *o.ItemID)
			if err != nil {
				return err
			}
			upd := tx.ShopItem.UpdateOneID(it.ID).SetSold(max(it.Sold-1, 0))
			if it.Stock >= 0 {
				upd.AddStock(1)
			}
			if err := upd.Exec(ctx); err != nil {
				return err
			}
		}
		return tx.ShopOrder.UpdateOneID(id).SetStatus(shoporder.StatusRefunded).Exec(ctx)
	})
}

func (s *Service) closeShopOrder(ctx context.Context, actor *ent.User, id int, reply string, do func(context.Context, *ent.Tx, *ent.ShopOrder) error) (*ent.ShopOrder, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return nil, ErrForbidden
	}
	reply = shopText(reply)
	if utf8.RuneCountInString(reply) > MaxShopText {
		return nil, FormError{"reply": withN("err.shop_long", MaxShopText)}
	}
	var o *ent.ShopOrder
	err := s.tx(ctx, func(tx *ent.Tx) (err error) {
		// 先看是哪一件、谁的，按"先锁主题、再锁东西、再锁人"锁好了再读一次，免得两个管理员同时退两回。
		if o, err = tx.ShopOrder.Get(ctx, id); ent.IsNotFound(err) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if o.ThreadID > 0 {
			if err := s.lockRows(ctx, tx, thread.Table, forNoKeyUpdate, o.ThreadID); err != nil {
				return err
			}
		}
		if o.ItemID != nil {
			if err := s.lockRows(ctx, tx, shopitem.Table, forNoKeyUpdate, *o.ItemID); err != nil {
				return err
			}
		}
		if err := s.lockUser(ctx, tx, o.UserID); err != nil {
			return err
		}
		if o, err = tx.ShopOrder.Get(ctx, id); ent.IsNotFound(err) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if err := do(ctx, tx, o); err != nil {
			return err
		}
		o, err = tx.ShopOrder.UpdateOneID(id).SetReply(reply).SetHandledBy(actor.ID).SetHandledAt(s.Now()).SetUnseen(true).Save(ctx)
		if err != nil {
			return err
		}
		s.emit(tx, Event{Kind: EventBadge, Users: []int{o.UserID}}) // 铃铛上的数字变了
		return nil
	})
	return o, err
}

// ShopOrdersOf 是 userID 换过的，新的在前；还有下一页时 more 为真。
func (s *Service) ShopOrdersOf(ctx context.Context, userID, page int) (rows []*ent.ShopOrder, more bool, err error) {
	return shopPage(ctx, s.db.ShopOrder.Query().Where(shoporder.UserID(userID)).Order(ent.Desc(shoporder.FieldID)), page)
}

// ShopOrders 是后台的单子（带是谁换的、换的那一件，删掉的没有）。wait 只要等处理的，先来的在前；不然是全部，新的在前。
func (s *Service) ShopOrders(ctx context.Context, wait bool, page int) (rows []*ent.ShopOrder, more bool, err error) {
	q := s.db.ShopOrder.Query().WithUser().WithItem()
	if wait {
		return shopPage(ctx, q.Where(shoporder.StatusEQ(shoporder.StatusWait)).Order(ent.Asc(shoporder.FieldID)), page)
	}
	return shopPage(ctx, q.Order(ent.Desc(shoporder.FieldID)), page)
}

func shopPage(ctx context.Context, q *ent.ShopOrderQuery, page int) ([]*ent.ShopOrder, bool, error) {
	rows, err := q.Offset((max(page, 1) - 1) * ShopOrderPage).Limit(ShopOrderPage + 1).All(ctx)
	if err != nil {
		return nil, false, err
	}
	if len(rows) > ShopOrderPage {
		return rows[:ShopOrderPage], true, nil
	}
	return rows, false, nil
}

// ShopOwned 是 userID 每一件换过几回（退掉的不算），看换够了没有。
func (s *Service) ShopOwned(ctx context.Context, userID int) (map[int]int, error) {
	var rows []struct {
		ItemID int `json:"item_id"`
		N      int `json:"n"`
	}
	err := s.db.ShopOrder.Query().
		Where(shoporder.UserID(userID), shoporder.ItemIDNotNil(), shoporder.StatusNEQ(shoporder.StatusRefunded)).
		GroupBy(shoporder.FieldItemID).Aggregate(ent.As(ent.Count(), "n")).Scan(ctx, &rows)
	out := make(map[int]int, len(rows))
	for _, r := range rows {
		out[r.ItemID] = r.N
	}
	return out, err
}

// ShopWaiting 是有几单等着处理。
func (s *Service) ShopWaiting(ctx context.Context) (int, error) {
	return s.db.ShopOrder.Query().Where(shoporder.StatusEQ(shoporder.StatusWait)).Count(ctx)
}

// UnseenShopOrders 是处理完了、本人还没看过的几单，算进铃铛。商城关了也照样告诉他。
func (s *Service) UnseenShopOrders(ctx context.Context, userID int) ([]*ent.ShopOrder, error) {
	return s.db.ShopOrder.Query().Where(shoporder.UserID(userID), shoporder.Unseen(true)).Order(ent.Desc(shoporder.FieldHandledAt)).Limit(ShopOrderPage).All(ctx)
}

// MarkShopSeen 把处理完了的都标成看过了。
func (s *Service) MarkShopSeen(ctx context.Context, userID int) error {
	n, err := s.db.ShopOrder.Query().Where(shoporder.UserID(userID), shoporder.Unseen(true)).Count(ctx)
	if err != nil || n == 0 {
		return err
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		return tx.ShopOrder.Update().Where(shoporder.UserID(userID), shoporder.Unseen(true)).SetUnseen(false).Exec(ctx)
	})
}
