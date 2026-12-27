package forum

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/invite"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/user"
)

// 注册方式，站长在后台的"注册和邀请"里选。第一个注册的人（站长）不受限制，安装向导也照常建管理员账号。
const (
	RegisterOpen   = "open"   // 谁都能注册；带着邀请链接来的也记下用的哪个邀请码
	RegisterInvite = "invite" // 要填一个还能用的邀请码
	RegisterClosed = "closed" // 不让注册，已有的账号照常登录（包括已经绑定的第三方账号）
)

// RegisterModes 是注册方式的全部选项，后台按这个顺序列出来。
var RegisterModes = []string{RegisterOpen, RegisterInvite, RegisterClosed}

const registerKey = "register_mode"

// 邀请码的限制。
const (
	MaxInviteBatch = 50   // 一次最多生成多少个
	MaxInviteUses  = 1000 // 一个邀请码最多能用几次
	MaxInviteDays  = 365  // 有效期最多几天（0 表示不过期）
	MaxInviteNote  = 100  // 备注最多几个字
	InvitesPerPage = 50

	inviteCodeLen = 10
	// 邀请码的字：大写字母和数字，去掉容易看错的 0 O 1 I。32 个字，十位就是 50 位随机数，猜不中。
	inviteAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

// RegisterMode 返回现在的注册方式，没设置过是开放注册。
func (s *Service) RegisterMode(ctx context.Context) (string, error) {
	v, err := s.setting(ctx, registerKey)
	if err != nil {
		return RegisterOpen, err
	}
	if !oneOf(v, RegisterModes) {
		return RegisterOpen, nil
	}
	return v, nil
}

// SetRegisterMode 改注册方式，只有管理员能改。
func (s *Service) SetRegisterMode(ctx context.Context, actor *ent.User, mode string) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	if !oneOf(mode, RegisterModes) {
		return FormError{"mode": "err.register_mode"}
	}
	value := mode
	if mode == RegisterOpen {
		value = "" // 默认值不占一行
	}
	was, err := s.RegisterMode(ctx)
	if err != nil {
		return err
	}
	var ch []SetChange
	if was != mode {
		ch = []SetChange{{Key: "register.mode", Kind: SetWord, Old: "inv.mode." + was, New: "inv.mode." + mode}}
	}
	return s.saveSettings(ctx, actor, "invites", ch, registerKey, value)
}

// NormalizeInvite 把用户填的邀请码整理成存的样子：去掉空白和横线，转成大写。
// 页面上显示成 ABCDE-FGHJK，复制的时候带着横线、空格也认。
func NormalizeInvite(code string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || unicode.IsSpace(r) {
			return -1
		}
		return unicode.ToUpper(r)
	}, code)
}

// FormatInvite 是邀请码显示的样子：每五个字中间一条横线。
func FormatInvite(code string) string {
	if len(code) == inviteCodeLen {
		return code[:5] + "-" + code[5:]
	}
	return code
}

func newInviteCode() string {
	b := make([]byte, inviteCodeLen)
	if _, err := rand.Read(b); err != nil {
		panic("forum: crypto/rand: " + err.Error())
	}
	for i := range b {
		b[i] = inviteAlphabet[int(b[i])%len(inviteAlphabet)] // 256 是 32 的倍数，取余不偏
	}
	return string(b)
}

// 邀请码的状态。
const (
	InviteActive  = "active"
	InviteUsedUp  = "used"
	InviteExpired = "expired"
	InviteRevoked = "revoked"
)

// InviteStatus 是邀请码在 now 这个时候的状态：作废了、用完了、过期了，还是能用。
func InviteStatus(inv *ent.Invite, now time.Time) string {
	switch {
	case inv.RevokedAt != nil:
		return InviteRevoked
	case inv.Uses >= inv.MaxUses:
		return InviteUsedUp
	case inv.ExpiresAt != nil && !now.Before(*inv.ExpiresAt):
		return InviteExpired
	}
	return InviteActive
}

// InviteInput 是一次生成邀请码填的东西。
type InviteInput struct {
	Count   int    // 生成几个
	MaxUses int    // 每个能用几次
	Days    int    // 几天后过期，0 表示不过期
	Note    string // 备注
}

// CreateInvites 生成一批邀请码，只有管理员能生成。返回新生成的邀请码。
// 校验不通过时返回 FormError，字段名是 count、max_uses、days、note。
func (s *Service) CreateInvites(ctx context.Context, actor *ent.User, in InviteInput) ([]*ent.Invite, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return nil, ErrForbidden
	}
	in.Note = strings.Join(strings.Fields(in.Note), " ")
	fe := FormError{}
	if in.Count < 1 || in.Count > MaxInviteBatch {
		fe["count"] = "err.invite_count"
	}
	if in.MaxUses < 1 || in.MaxUses > MaxInviteUses {
		fe["max_uses"] = "err.invite_uses"
	}
	if in.Days < 0 || in.Days > MaxInviteDays {
		fe["days"] = "err.invite_days"
	}
	if utf8.RuneCountInString(in.Note) > MaxInviteNote || strings.IndexFunc(in.Note, unicode.IsControl) >= 0 {
		fe["note"] = "err.invite_note"
	}
	if len(fe) > 0 {
		return nil, fe
	}
	now := s.Now()
	var out []*ent.Invite
	err := s.tx(ctx, func(tx *ent.Tx) error {
		out = out[:0]
		for range in.Count {
			c := tx.Invite.Create().SetCode(newInviteCode()).SetCreatedBy(actor.ID).
				SetNote(in.Note).SetMaxUses(in.MaxUses).SetCreatedAt(now)
			if in.Days > 0 {
				c.SetExpiresAt(now.Add(time.Duration(in.Days) * 24 * time.Hour))
			}
			inv, err := c.Save(ctx)
			if err != nil {
				return err // 撞上已有的邀请码几乎不可能（2^50 分之几），真撞上了就让管理员再点一次
			}
			out = append(out, inv)
		}
		return nil
	})
	return out, err
}

// InviteRow 是后台列表里的一个邀请码：谁生成的，谁用它注册了。
type InviteRow struct {
	*ent.Invite
	Users []*ent.User // 用这个邀请码注册的人，先注册的在前
}

// Invites 返回第 page 页的邀请码（新生成的在前）和一共有多少个，只有管理员能看。
func (s *Service) Invites(ctx context.Context, actor *ent.User, page int) ([]InviteRow, int, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return nil, 0, ErrForbidden
	}
	total, err := s.db.Invite.Query().Count(ctx)
	if err != nil {
		return nil, 0, err
	}
	page = max(page, 1)
	invs, err := s.db.Invite.Query().WithCreator().
		Order(ent.Desc(invite.FieldCreatedAt), ent.Desc(invite.FieldID)).
		Offset((page - 1) * InvitesPerPage).Limit(InvitesPerPage).All(ctx)
	if err != nil {
		return nil, 0, err
	}
	rows := make([]InviteRow, len(invs))
	ids := make([]int, len(invs))
	at := map[int]int{}
	for i, inv := range invs {
		rows[i].Invite = inv
		ids[i] = inv.ID
		at[inv.ID] = i
	}
	if len(ids) > 0 {
		us, err := s.db.User.Query().Where(user.InviteIDIn(ids...)).Order(ent.Asc(user.FieldID)).All(ctx)
		if err != nil {
			return nil, 0, err
		}
		for _, u := range us {
			i := at[*u.InviteID]
			rows[i].Users = append(rows[i].Users, u)
		}
	}
	return rows, total, nil
}

// RevokeInvite 作废一个邀请码，只有管理员能作废。已经作废的再作废什么也不做；用它注册的人不受影响。
func (s *Service) RevokeInvite(ctx context.Context, actor *ent.User, id int) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	n := 0
	err := s.tx(ctx, func(tx *ent.Tx) (err error) {
		n, err = tx.Invite.Update().Where(invite.ID(id), invite.RevokedAtIsNil()).SetRevokedAt(s.Now()).Save(ctx)
		return err
	})
	if err != nil || n > 0 {
		return err
	}
	if ok, err := s.db.Invite.Query().Where(invite.ID(id)).Exist(ctx); err != nil {
		return err
	} else if !ok {
		return ErrNotFound
	}
	return nil
}

// usesLeft 是"还没用完"：uses < max_uses（两列比较，Ent 没有现成的写法）。
func usesLeft() predicate.Invite {
	return func(s *sql.Selector) {
		s.Where(sql.ColumnsLT(s.C(invite.FieldUses), s.C(invite.FieldMaxUses)))
	}
}

// useInvite 在注册的事务里用掉一次邀请码，返回它的 ID。用不了时返回 FormError（字段 invite）。
// "还能用才加一"是一条带条件的 UPDATE：两个人同时用最后一次，只有一个能成功。
func (s *Service) useInvite(ctx context.Context, tx *ent.Tx, code string) (int, error) {
	code = NormalizeInvite(code)
	if code == "" {
		return 0, FormError{"invite": "err.invite_required"}
	}
	inv, err := tx.Invite.Query().Where(invite.Code(code)).Only(ctx)
	if ent.IsNotFound(err) {
		return 0, FormError{"invite": "err.invite_bad"}
	}
	if err != nil {
		return 0, err
	}
	now := s.Now()
	n, err := tx.Invite.Update().
		Where(invite.ID(inv.ID), invite.RevokedAtIsNil(), invite.Or(invite.ExpiresAtIsNil(), invite.ExpiresAtGT(now)), usesLeft()).
		AddUses(1).Save(ctx)
	if err != nil {
		return 0, err
	}
	if n == 0 {
		// 读到的可能是别人用掉之前的样子；用完、过期、作废说清楚是哪一种。
		switch InviteStatus(inv, now) {
		case InviteRevoked:
			return 0, FormError{"invite": "err.invite_revoked"}
		case InviteExpired:
			return 0, FormError{"invite": "err.invite_expired"}
		}
		return 0, FormError{"invite": "err.invite_used"}
	}
	return inv.ID, nil
}

// registerGate 在建新用户的事务里按注册方式把关，返回用的邀请码（没用时为 nil）。
// existing 是已经有几个用户：0 表示这是第一个（站长），不受限制。open 表示这个人不管注册方式都能进，当成开放注册。
func (s *Service) registerGate(ctx context.Context, tx *ent.Tx, existing int, code string, open bool) (*int, error) {
	if existing == 0 {
		return nil, nil
	}
	mode, err := s.RegisterMode(ctx)
	if err != nil {
		return nil, err
	}
	if open {
		mode = RegisterOpen
	}
	switch mode {
	case RegisterClosed:
		return nil, FormError{"form": "err.register_closed"}
	case RegisterInvite:
		id, err := s.useInvite(ctx, tx, code)
		if err != nil {
			return nil, err
		}
		return &id, nil
	}
	// 开放注册：带着邀请码来的记下来；邀请码不对（过期了、用完了）也不拦着，当作没带。
	if NormalizeInvite(code) == "" {
		return nil, nil
	}
	id, err := s.useInvite(ctx, tx, code)
	var fe FormError
	if errors.As(err, &fe) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}
