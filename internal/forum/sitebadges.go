package forum

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/sitebadge"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/ent/userbadge"
	"sunkenstar/internal/i18n"
)

// 本站的勋章：站长在后台自己做的（活动得奖的、帮过忙的、内测的老朋友），发给谁由管理员决定，也能收回。
// 和自动发的那些放在一起：勋章墙上单独一组，银和金的也显示在楼层头部，新拿到的一样算进铃铛。
//
// 规则：
//   - 只有管理员能做、改、删、发、收回；发和收回都写管理日志；
//   - 一次能发给好几个人，有一个名字不对就一个都不发，说清楚是哪个；已经有的跳过；
//   - 改名字、图案、成色，拿到的人那里跟着变；删掉一枚，拿到的人那里也没有了。

const (
	// BadgeGroupSite 是本站的勋章在勋章墙上的那一组。
	BadgeGroupSite = "site"
	siteBadgeKey   = "site-"

	MaxSiteBadges     = 50
	MaxSiteBadgeName  = 12
	MaxSiteBadgeAbout = 100
	// MaxBadgeNames 是一次最多发给几个人。
	MaxBadgeNames = 100
	// SiteBadgePeople 是后台一次列出多少个拿到的人，最近拿到的在前。
	SiteBadgePeople = 200
)

// BadgeGlyphs 是章面中间能选的图案，后台按这个顺序列出来；画在 web/views/sitebadges.go 里。
var BadgeGlyphs = []string{
	"star", "trophy", "crown", "ribbon", "shield", "flag", "rocket", "flame", "heart", "gem", "gift", "sprout",
	"moon", "chat", "book", "pen", "camera", "music", "game", "bug", "wrench", "anchor",
}

// SiteBadgeInput 是做、改一枚勋章时填的。
type SiteBadgeInput struct {
	Name, About string
	Tier        string // bronze、silver、gold
	Glyph       string
	Image       string // 自己传的图，空的是用图案
}

// siteBadge 把表里的一行变成勋章墙用的样子。
func siteBadge(b *ent.SiteBadge) Badge {
	t := TierBronze
	switch b.Tier {
	case sitebadge.TierSilver:
		t = TierSilver
	case sitebadge.TierGold:
		t = TierGold
	}
	return Badge{Key: siteBadgeKey + strconv.Itoa(b.ID), Group: BadgeGroupSite, Tier: t, Site: b.ID, Name: b.Name, About: b.About, Glyph: b.Glyph, Image: b.Image}
}

// SiteBadges 是本站的勋章，先做的在前。
func (s *Service) SiteBadges(ctx context.Context) ([]Badge, error) {
	rows, err := s.db.SiteBadge.Query().Order(sitebadge.ByID()).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Badge, len(rows))
	for i, r := range rows {
		out[i] = siteBadge(r)
	}
	return out, nil
}

// badgeFinder 按代号找勋章：自动发的写在代码里，本站的查一次表。rows 里没有本站的就不查。
func (s *Service) badgeFinder(ctx context.Context, rows []*ent.UserBadge) (func(key string) (Badge, bool), error) {
	if !slices.ContainsFunc(rows, func(r *ent.UserBadge) bool { return strings.HasPrefix(r.Badge, siteBadgeKey) }) {
		return BadgeOf, nil
	}
	bs, err := s.SiteBadges(ctx)
	if err != nil {
		return nil, err
	}
	site := make(map[string]Badge, len(bs))
	for _, b := range bs {
		site[b.Key] = b
	}
	return func(key string) (Badge, bool) {
		if b, ok := site[key]; ok {
			return b, true
		}
		return BadgeOf(key)
	}, nil
}

// badgeRank 是勋章墙上的先后：本站的在最前面（先做的在前），后面是自动发的。
func badgeRank(b Badge) int {
	if b.Site > 0 {
		return b.Site - 1<<30
	}
	return badgeIndex[b.Key]
}

func checkSiteBadge(in *SiteBadgeInput) FormError {
	fe := FormError{}
	in.Name = strings.Join(strings.Fields(in.Name), " ")
	in.About = strings.Join(strings.Fields(in.About), " ")
	switch n := utf8.RuneCountInString(in.Name); {
	case n == 0:
		fe["name"] = "err.badge_name"
	case n > MaxSiteBadgeName:
		fe["name"] = i18n.With("err.badge_name_long", strconv.Itoa(MaxSiteBadgeName))
	}
	if utf8.RuneCountInString(in.About) > MaxSiteBadgeAbout {
		fe["about"] = i18n.With("err.badge_about_long", strconv.Itoa(MaxSiteBadgeAbout))
	}
	if sitebadge.TierValidator(sitebadge.Tier(in.Tier)) != nil {
		fe["tier"] = "err.badge_tier"
	}
	if !slices.Contains(BadgeGlyphs, in.Glyph) {
		in.Glyph = BadgeGlyphs[0]
	}
	if in.Image != "" && !HeroImageOK(in.Image) {
		fe["image"] = "err.hero_image"
	}
	return fe
}

// SaveSiteBadge 做一枚新勋章（id 是 0）或者改一枚。只有管理员能做。
func (s *Service) SaveSiteBadge(ctx context.Context, actor *ent.User, id int, in SiteBadgeInput) (Badge, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return Badge{}, ErrForbidden
	}
	if fe := checkSiteBadge(&in); len(fe) > 0 {
		return Badge{}, fe
	}
	var b *ent.SiteBadge
	err := s.tx(ctx, func(tx *ent.Tx) (err error) {
		if id > 0 {
			b, err = tx.SiteBadge.UpdateOneID(id).
				SetName(in.Name).SetAbout(in.About).SetTier(sitebadge.Tier(in.Tier)).SetGlyph(in.Glyph).SetImage(in.Image).
				Save(ctx)
			if ent.IsNotFound(err) {
				return ErrNotFound
			}
			return err
		}
		n, err := tx.SiteBadge.Query().Count(ctx)
		if err != nil {
			return err
		}
		if n >= MaxSiteBadges {
			return FormError{"name": i18n.With("err.badge_many", strconv.Itoa(MaxSiteBadges))}
		}
		b, err = tx.SiteBadge.Create().
			SetName(in.Name).SetAbout(in.About).SetTier(sitebadge.Tier(in.Tier)).SetGlyph(in.Glyph).SetImage(in.Image).
			SetCreatedAt(s.Now()).
			Save(ctx)
		return err
	})
	if err != nil {
		return Badge{}, err
	}
	return siteBadge(b), nil
}

// lockSiteBadge 锁住一枚勋章再读，发和删同时来时不会发出一枚已经删掉的。没有时返回 ErrNotFound。
func (s *Service) lockSiteBadge(ctx context.Context, tx *ent.Tx, id int) (Badge, error) {
	if err := s.lockRows(ctx, tx, sitebadge.Table, forNoKeyUpdate, id); err != nil {
		return Badge{}, err
	}
	b, err := tx.SiteBadge.Get(ctx, id)
	if ent.IsNotFound(err) {
		return Badge{}, ErrNotFound
	}
	if err != nil {
		return Badge{}, err
	}
	return siteBadge(b), nil
}

// DeleteSiteBadge 删掉一枚勋章，拿到的人那里也没有了。
func (s *Service) DeleteSiteBadge(ctx context.Context, actor *ent.User, id int) (Badge, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return Badge{}, ErrForbidden
	}
	var b Badge
	err := s.tx(ctx, func(tx *ent.Tx) (err error) {
		if b, err = s.lockSiteBadge(ctx, tx, id); err != nil {
			return err
		}
		if _, err := tx.UserBadge.Delete().Where(userbadge.Badge(b.Key)).Exec(ctx); err != nil {
			return err
		}
		return tx.SiteBadge.DeleteOneID(id).Exec(ctx)
	})
	return b, err
}

// badgeNames 把"发给谁"拆成一个个用户名：空格、逗号、顿号、分号、换行都算隔开，前面的 @ 去掉，重复的只算一次。
func badgeNames(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, n := range strings.FieldsFunc(text, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(",，、;；", r) }) {
		n = strings.TrimPrefix(n, "@")
		if k := strings.ToLower(n); n != "" && !seen[k] {
			seen[k] = true
			out = append(out, n)
		}
	}
	return out
}

// GiveBadge 把一枚本站的勋章发给 names 里的人，返回新发了几个人。已经有的跳过；有一个名字不对就一个都不发。
func (s *Service) GiveBadge(ctx context.Context, actor *ent.User, id int, names string) (int, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return 0, ErrForbidden
	}
	list := badgeNames(names)
	switch {
	case len(list) == 0:
		return 0, FormError{"to": "err.badge_to"}
	case len(list) > MaxBadgeNames:
		return 0, FormError{"to": i18n.With("err.badge_to_many", strconv.Itoa(MaxBadgeNames))}
	}
	us := make([]*ent.User, 0, len(list))
	var missing []string
	for _, n := range list {
		u, err := s.UserByName(ctx, n)
		if errors.Is(err, ErrNotFound) {
			missing = append(missing, n)
			continue
		}
		if err != nil {
			return 0, err
		}
		us = append(us, u)
	}
	if len(missing) > 0 {
		return 0, FormError{"to": i18n.With("err.badge_no_user", strings.Join(missing, " · "))}
	}
	given := 0
	err := s.tx(ctx, func(tx *ent.Tx) error {
		given = 0
		b, err := s.lockSiteBadge(ctx, tx, id)
		if err != nil {
			return err
		}
		now := s.Now()
		for _, u := range us {
			has, err := hasBadge(ctx, tx, u.ID, b.Key)
			if err != nil {
				return err
			}
			if has {
				continue
			}
			if err := s.award(ctx, tx, u.ID, b.Key, 0, now); err != nil {
				return err
			}
			if err := s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionBadgeGive, targetUser: u.ID, subject: u.Username, detail: b.Name}); err != nil {
				return err
			}
			given++
		}
		return nil
	})
	return given, err
}

// TakeBadge 收回一个人的一枚本站的勋章。他没有时什么也不做。
func (s *Service) TakeBadge(ctx context.Context, actor *ent.User, id, userID int) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		b, err := s.lockSiteBadge(ctx, tx, id)
		if err != nil {
			return err
		}
		n, err := tx.UserBadge.Delete().Where(userbadge.UserID(userID), userbadge.Badge(b.Key)).Exec(ctx)
		if err != nil || n == 0 {
			return err
		}
		name, err := tx.User.Query().Where(user.ID(userID)).Select(user.FieldUsername).String(ctx)
		if err != nil {
			return err
		}
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionBadgeTake, targetUser: userID, subject: name, detail: b.Name})
	})
}

// BadgeHolder 是拿到了一枚勋章的人。
type BadgeHolder struct {
	User *ent.User
	At   time.Time
}

// SiteBadgeHolders 是拿到了这枚本站勋章的人，最近拿到的在前，最多 SiteBadgePeople 个。
func (s *Service) SiteBadgeHolders(ctx context.Context, id int) ([]BadgeHolder, error) {
	rows, err := s.db.UserBadge.Query().
		Where(userbadge.Badge(siteBadgeKey+strconv.Itoa(id))).
		WithUser().
		Order(userbadge.ByCreatedAt(entsql.OrderDesc()), userbadge.ByID(entsql.OrderDesc())).
		Limit(SiteBadgePeople).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]BadgeHolder, 0, len(rows))
	for _, r := range rows {
		if r.Edges.User != nil {
			out = append(out, BadgeHolder{User: r.Edges.User, At: r.CreatedAt})
		}
	}
	return out, nil
}
