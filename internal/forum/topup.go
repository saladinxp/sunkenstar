package forum

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/topupbatch"
	"sunkenstar/internal/ent/topupcode"
	"sunkenstar/internal/ent/user"
)

// 星砂充值（官方插件，默认关闭）：星砂可以买。
//
// 论坛自己不收钱：站长在后台生成一批充值码，在外面卖（发卡网、店铺、私聊都行），用户在钱包里输码，星砂马上到账。
// 星砂还是不能换回钱。
//
// 开着的时候竞猜停用（见 wagers.go）：花钱买来的星砂押输赢，就是赌博。不能发新的竞猜帖，还没封盘的不能再押，
// 押过的照常开奖、作废。

const (
	MaxTopupAmount = 1000000 // 一个码最多值多少
	MaxTopupCount  = 1000    // 一次最多生成几个
	MaxTopupName   = 60
	MaxTopupDays   = 3650
	MaxTopupNote   = 200
	TopupPage      = 20 // 后台一页几批
	TopupUsedPage  = 50 // 一批里，一页列几个用过的

	topupCodeLen = 16 // 32 个字母里选 16 个，80 位，猜不到

	topupURLKey  = "topup_url"  // 去哪买
	topupNoteKey = "topup_note" // 怎么买，写给用户看的
)

var (
	ErrTopupCode = errors.New("forum: no such top-up code")
	ErrTopupUsed = errors.New("forum: top-up code already used")
	ErrTopupMine = errors.New("forum: top-up code already used by you")
	ErrTopupOff  = errors.New("forum: top-up code disabled or expired")
	ErrTopupKeep = errors.New("forum: batch has used codes")
)

// TopupInput 是生成一批时填的。
type TopupInput struct {
	Name          string
	Amount, Count int
	Days          int // 几天以后过期，0 是不过期
}

// TopupRow 是后台列出来的一批。
type TopupRow struct {
	*ent.TopupBatch
	Used int       // 用掉了几个
	By   *ent.User // 谁生成的
}

// Left 是还能用的有几个。
func (r TopupRow) Left() int { return r.Count - r.Used }

// TopupExpired 表示这一批过期了。
func (s *Service) TopupExpired(b *ent.TopupBatch) bool {
	return b.ExpiresAt != nil && !s.Now().Before(*b.ExpiresAt)
}

func newTopupCode() string {
	b := make([]byte, topupCodeLen)
	if _, err := rand.Read(b); err != nil {
		panic("forum: crypto/rand: " + err.Error())
	}
	for i := range b {
		b[i] = inviteAlphabet[int(b[i])%len(inviteAlphabet)] // 256 是 32 的倍数，取余不偏
	}
	return string(b)
}

// FormatTopup 是充值码显示的样子：每四个字中间一条横线。
func FormatTopup(code string) string {
	var out []string
	for p := range slices.Chunk([]byte(code), 4) {
		out = append(out, string(p))
	}
	return strings.Join(out, "-")
}

// topupTail 写在流水里：说得清是哪个码，又不把整个码抄一遍。
func topupTail(code string) string { return "····" + code[max(len(code)-4, 0):] }

// NewTopupBatch 生成一批充值码。
func (s *Service) NewTopupBatch(ctx context.Context, actor *ent.User, in TopupInput) (*ent.TopupBatch, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return nil, ErrForbidden
	}
	fe := FormError{}
	in.Name = oneLine(in.Name)
	if utf8.RuneCountInString(in.Name) > MaxTopupName {
		fe["name"] = withN("err.shop_long", MaxTopupName)
	}
	if in.Amount < 1 || in.Amount > MaxTopupAmount {
		fe["amount"] = withN("err.topup_num", MaxTopupAmount)
	}
	if in.Count < 1 || in.Count > MaxTopupCount {
		fe["count"] = withN("err.topup_num", MaxTopupCount)
	}
	if in.Days < 0 || in.Days > MaxTopupDays {
		fe["days"] = withN("err.shop_num", MaxTopupDays)
	}
	if len(fe) > 0 {
		return nil, fe
	}
	now := s.Now()
	var b *ent.TopupBatch
	err := s.tx(ctx, func(tx *ent.Tx) (err error) {
		c := tx.TopupBatch.Create().SetName(in.Name).SetAmount(in.Amount).SetCount(in.Count).SetCreatedBy(actor.ID).SetCreatedAt(now)
		if in.Days > 0 {
			c.SetExpiresAt(now.Add(time.Duration(in.Days) * 24 * time.Hour))
		}
		if b, err = c.Save(ctx); err != nil {
			return err
		}
		rows := make([]*ent.TopupCodeCreate, in.Count)
		for i := range rows {
			rows[i] = tx.TopupCode.Create().SetBatchID(b.ID).SetCode(newTopupCode())
		}
		for part := range slices.Chunk(rows, 200) {
			if err := tx.TopupCode.CreateBulk(part...).Exec(ctx); err != nil {
				return err
			}
		}
		return nil
	})
	return b, err
}

// topupRows 给几批配上用了几个、谁生成的。
func (s *Service) topupRows(ctx context.Context, bs []*ent.TopupBatch) ([]TopupRow, error) {
	if len(bs) == 0 {
		return nil, nil
	}
	ids, by := make([]int, len(bs)), make([]int, len(bs))
	for i, b := range bs {
		ids[i], by[i] = b.ID, b.CreatedBy
	}
	var used []struct {
		BatchID int `json:"batch_id"`
		N       int `json:"n"`
	}
	err := s.db.TopupCode.Query().Where(topupcode.BatchIDIn(ids...), topupcode.UsedAtNotNil()).
		GroupBy(topupcode.FieldBatchID).Aggregate(ent.As(ent.Count(), "n")).Scan(ctx, &used)
	if err != nil {
		return nil, err
	}
	n := make(map[int]int, len(used))
	for _, u := range used {
		n[u.BatchID] = u.N
	}
	us, err := s.UsersByID(ctx, by)
	if err != nil {
		return nil, err
	}
	out := make([]TopupRow, len(bs))
	for i, b := range bs {
		out[i] = TopupRow{TopupBatch: b, Used: n[b.ID], By: us[b.CreatedBy]}
	}
	return out, nil
}

// TopupBatches 列出一批批充值码，新的在前，第 page 页，还有没有下一页。
func (s *Service) TopupBatches(ctx context.Context, page int) ([]TopupRow, bool, error) {
	bs, err := s.db.TopupBatch.Query().Order(topupbatch.ByID(entsql.OrderDesc())).
		Offset((max(page, 1) - 1) * TopupPage).Limit(TopupPage + 1).All(ctx)
	if err != nil {
		return nil, false, err
	}
	more := len(bs) > TopupPage
	rows, err := s.topupRows(ctx, bs[:min(len(bs), TopupPage)])
	return rows, more, err
}

// TopupSum 是全部充值码加起来的几个数。
type TopupSum struct {
	Left  int // 还能用的码
	Used  int // 用掉了的码
	Coins int // 一共到账多少星砂
}

// TopupTotals 把每一批加起来。停用的、过期的那几批里没用过的不算还能用。
func (s *Service) TopupTotals(ctx context.Context) (t TopupSum, err error) {
	bs, err := s.db.TopupBatch.Query().Order(topupbatch.ByID()).All(ctx)
	for len(bs) > 0 && err == nil {
		n := min(len(bs), 500)
		var rows []TopupRow
		rows, err = s.topupRows(ctx, bs[:n])
		for _, r := range rows {
			t.Used += r.Used
			t.Coins += r.Used * r.Amount
			if !r.Off && !s.TopupExpired(r.TopupBatch) {
				t.Left += r.Left()
			}
		}
		bs = bs[n:]
	}
	return t, err
}

// TopupBatch 是其中一批。
func (s *Service) TopupBatch(ctx context.Context, id int) (TopupRow, error) {
	b, err := s.db.TopupBatch.Get(ctx, id)
	if ent.IsNotFound(err) {
		return TopupRow{}, ErrNotFound
	}
	if err != nil {
		return TopupRow{}, err
	}
	rows, err := s.topupRows(ctx, []*ent.TopupBatch{b})
	if err != nil {
		return TopupRow{}, err
	}
	return rows[0], nil
}

// TopupPageOf 是第 id 批在 TopupBatches 的第几页。
func (s *Service) TopupPageOf(ctx context.Context, id int) (int, error) {
	n, err := s.db.TopupBatch.Query().Where(topupbatch.IDGT(id)).Count(ctx)
	return n/TopupPage + 1, err
}

// TopupFresh 是一批里还没用过的码，显示的样子，按生成的先后。
func (s *Service) TopupFresh(ctx context.Context, batchID int) ([]string, error) {
	cs, err := s.db.TopupCode.Query().Where(topupcode.BatchID(batchID), topupcode.UsedAtIsNil()).
		Order(topupcode.ByID()).Select(topupcode.FieldCode).Strings(ctx)
	for i, c := range cs {
		cs[i] = FormatTopup(c)
	}
	return cs, err
}

// TopupUse 是一个用过的码。
type TopupUse struct {
	*ent.TopupCode
	User *ent.User // 注销了的也在，名字是"已注销"
}

// TopupUsed 是一批里用过的，刚用的在前。
func (s *Service) TopupUsed(ctx context.Context, batchID, page int) ([]TopupUse, bool, error) {
	cs, err := s.db.TopupCode.Query().Where(topupcode.BatchID(batchID), topupcode.UsedAtNotNil()).
		Order(topupcode.ByUsedAt(entsql.OrderDesc()), topupcode.ByID(entsql.OrderDesc())).
		Offset((max(page, 1) - 1) * TopupUsedPage).Limit(TopupUsedPage + 1).All(ctx)
	if err != nil {
		return nil, false, err
	}
	more := len(cs) > TopupUsedPage
	cs = cs[:min(len(cs), TopupUsedPage)]
	var ids []int
	for _, c := range cs {
		if c.UsedBy != nil {
			ids = append(ids, *c.UsedBy)
		}
	}
	us, err := s.UsersByID(ctx, ids)
	if err != nil {
		return nil, false, err
	}
	out := make([]TopupUse, len(cs))
	for i, c := range cs {
		out[i] = TopupUse{TopupCode: c}
		if c.UsedBy != nil {
			out[i].User = us[*c.UsedBy]
		}
	}
	return out, more, nil
}

// FindTopup 查一个码：买的人说用不了时，站长拿它看是哪一批的、谁什么时候用的。没有这个码返回 ErrTopupCode。
func (s *Service) FindTopup(ctx context.Context, code string) (TopupUse, TopupRow, error) {
	c, err := s.db.TopupCode.Query().Where(topupcode.Code(NormalizeInvite(code))).Only(ctx)
	if ent.IsNotFound(err) {
		return TopupUse{}, TopupRow{}, ErrTopupCode
	}
	if err != nil {
		return TopupUse{}, TopupRow{}, err
	}
	out := TopupUse{TopupCode: c}
	if c.UsedBy != nil {
		us, err := s.UsersByID(ctx, []int{*c.UsedBy})
		if err != nil {
			return out, TopupRow{}, err
		}
		out.User = us[*c.UsedBy]
	}
	b, err := s.TopupBatch(ctx, c.BatchID)
	return out, b, err
}

// SetTopupOff 停用或者重新启用一批。停用只管没用过的，已经到账的不收回。
func (s *Service) SetTopupOff(ctx context.Context, actor *ent.User, id int, off bool) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		err := tx.TopupBatch.UpdateOneID(id).SetOff(off).Exec(ctx)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		return err
	})
}

// DeleteTopupBatch 删掉一批，填错了的时候用。有人用过的不能删，那是账，返回 ErrTopupKeep。
func (s *Service) DeleteTopupBatch(ctx context.Context, actor *ent.User, id int) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		// 先删码再数剩下的：正好有人在用其中一个时，两边会在那一行上排队，不会用掉了又被删。
		if _, err := tx.TopupCode.Delete().Where(topupcode.BatchID(id), topupcode.UsedAtIsNil()).Exec(ctx); err != nil {
			return err
		}
		if used, err := tx.TopupCode.Query().Where(topupcode.BatchID(id)).Exist(ctx); err != nil {
			return err
		} else if used {
			return ErrTopupKeep
		}
		err := tx.TopupBatch.DeleteOneID(id).Exec(ctx)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		return err
	})
}

// Topup 用一个充值码，返回到账多少。错误：ErrTopupCode 没有这个码、ErrTopupUsed 别人用过了、ErrTopupMine 自己用过了、
// ErrTopupOff 停用或者过期了。被禁言的人也能充：钱已经花出去了。
func (s *Service) Topup(ctx context.Context, u *ent.User, code string) (int, error) {
	if u == nil {
		return 0, ErrForbidden
	}
	if on, err := s.PluginOn(ctx, PluginTopup); err != nil {
		return 0, err
	} else if !on {
		return 0, ErrNotFound
	}
	if s.NeedsVerify(u) {
		return 0, ErrUnverified
	}
	code = NormalizeInvite(code)
	if len(code) != topupCodeLen {
		return 0, ErrTopupCode
	}
	got := 0
	err := s.tx(ctx, func(tx *ent.Tx) error {
		c, err := tx.TopupCode.Query().Where(topupcode.Code(code)).WithBatch().Only(ctx)
		if ent.IsNotFound(err) {
			return ErrTopupCode
		}
		if err != nil {
			return err
		}
		b, now := c.Edges.Batch, s.Now()
		if b == nil {
			return ErrTopupCode // 刚查到码，这一批就被删掉了
		}
		if c.UsedAt == nil && (b.Off || s.TopupExpired(b)) {
			return ErrTopupOff
		}
		// "还没用过才改"的条件更新：两个人同时输同一个码，只有一个改得到。
		n, err := tx.TopupCode.Update().Where(topupcode.ID(c.ID), topupcode.UsedAtIsNil()).SetUsedBy(u.ID).SetUsedAt(now).Save(ctx)
		if err != nil {
			return err
		}
		if n == 0 {
			if c, err = tx.TopupCode.Get(ctx, c.ID); ent.IsNotFound(err) {
				return ErrTopupCode // 刚被删掉
			} else if err != nil {
				return err
			}
			if c.UsedBy != nil && *c.UsedBy == u.ID {
				return ErrTopupMine
			}
			return ErrTopupUsed
		}
		if u.Coins, err = s.changeCoins(ctx, tx, u.ID, b.Amount, coinlog.ReasonTopup, coinEntry{note: topupTail(code)}, now); err != nil {
			return err
		}
		got = b.Amount
		return nil
	})
	return got, err
}

// TopupShop 是告诉用户去哪买的：一个链接和一句话，都可以不填。
type TopupShop struct{ URL, Note string }

func (s *Service) TopupShop(ctx context.Context) (t TopupShop, err error) {
	if t.URL, err = s.setting(ctx, topupURLKey); err != nil {
		return t, err
	}
	t.Note, err = s.setting(ctx, topupNoteKey)
	return t, err
}

// SetTopupShop 存去哪买。
func (s *Service) SetTopupShop(ctx context.Context, actor *ent.User, t TopupShop) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	t.URL, t.Note = strings.TrimSpace(t.URL), oneLine(t.Note)
	fe := FormError{}
	if t.URL != "" && !linkOK(t.URL) {
		fe["url"] = "err.link_url"
	}
	if utf8.RuneCountInString(t.Note) > MaxTopupNote {
		fe["note"] = withN("err.shop_long", MaxTopupNote)
	}
	if len(fe) > 0 {
		return fe
	}
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.putSetting(ctx, tx, topupURLKey, t.URL); err != nil {
			return err
		}
		return s.putSetting(ctx, tx, topupNoteKey, t.Note)
	})
	if err != nil {
		return err
	}
	s.forgetSetting(topupURLKey)
	s.forgetSetting(topupNoteKey)
	return nil
}

// WagersOff 表示竞猜停用了：星砂能买以后，拿它押输赢就是赌博。
func (s *Service) WagersOff(ctx context.Context) (bool, error) { return s.PluginOn(ctx, PluginTopup) }
