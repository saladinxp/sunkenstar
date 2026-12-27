package forum

import (
	"context"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/i18n"
)

// 封 IP：单个地址，或者一段（203.0.113.0/24）。分两种：打不开网站；能看，但不能注册和发言。
// 名单存成一个设置，解析好放在内存里，每个请求比一遍。登录了的管理员不受限制，登录页也一直能打开，
// 站长不会把自己关在外面。

const (
	ipBansKey = "ip_bans"

	MaxIPBans    = 1000
	maxIPBanNote = 100
)

// IPBan 是封掉的一个地址或者一段。
type IPBan struct {
	Net   string     `json:"net"`            // 203.0.113.7 或者 203.0.113.0/24
	Read  bool       `json:"read,omitempty"` // 还能看，只是不能注册和发言
	Note  string     `json:"note,omitempty"`
	Until *time.Time `json:"until,omitempty"` // 没有就是一直封
	At    time.Time  `json:"at"`
	By    int        `json:"by"`
}

type ipRule struct {
	net   netip.Prefix
	read  bool
	until time.Time
}

// IPBans 是封掉的 IP，最近封的在前。到期的也在，由 AddIPBan 顺手清掉。
func (s *Service) IPBans(ctx context.Context) (bans []IPBan, err error) {
	err = s.loadJSON(ctx, ipBansKey, &bans)
	return bans, err
}

// setIPBans 换掉内存里比对用的名单。认不出来的跳过。
func (s *Service) setIPBans(bans []IPBan) {
	rules := make([]ipRule, 0, len(bans))
	for _, b := range bans {
		if p, ok := parseNet(b.Net); ok {
			r := ipRule{net: p, read: b.Read}
			if b.Until != nil {
				r.until = *b.Until
			}
			rules = append(rules, r)
		}
	}
	s.ipRules.Store(&rules)
}

// IPBanned 看 ip 封了没有。read 是还能看、只是不能注册和发言。同时在几条里时按严的算。
func (s *Service) IPBanned(ip string) (banned, read bool) {
	rules := s.ipRules.Load()
	if rules == nil || len(*rules) == 0 {
		return false, false
	}
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false, false
	}
	a = a.Unmap().WithZone("")
	now := s.Now()
	for _, r := range *rules {
		if !r.net.Contains(a) || !r.until.IsZero() && !now.Before(r.until) {
			continue
		}
		if !r.read {
			return true, false
		}
		banned, read = true, true
	}
	return banned, read
}

// parseNet 认一个地址或者一段。太大的一段（IPv4 比 /8 大，IPv6 比 /16 大）不认，多半是写错了。
func parseNet(v string) (netip.Prefix, bool) {
	v = strings.TrimSpace(v)
	if a, err := netip.ParseAddr(v); err == nil {
		a = a.Unmap().WithZone("")
		return netip.PrefixFrom(a, a.BitLen()), true
	}
	p, err := netip.ParsePrefix(v)
	if err != nil || p.Addr().Is4In6() || p.Addr().Is4() && p.Bits() < 8 || p.Bits() < 16 && !p.Addr().Is4() {
		return netip.Prefix{}, false
	}
	return p.Masked(), true
}

// netText 是存起来、显示出来的写法：单个地址不带 /32。
func netText(p netip.Prefix) string {
	if p.IsSingleIP() {
		return p.Addr().String()
	}
	return p.String()
}

// IPBanInput 是封 IP 的表单。Duration 和处罚一样（BanDurations）。
type IPBanInput struct {
	Net, Note, Duration string
	Read                bool
	Mine                string // 管理员自己现在的 IP，不让封
}

// AddIPBan 封一个 IP。已经封了的改成新填的。
func (s *Service) AddIPBan(ctx context.Context, actor *ent.User, in IPBanInput) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	fe := FormError{}
	p, ok := parseNet(in.Net)
	if !ok {
		fe["net"] = "err.ipban_net"
	} else if me, err := netip.ParseAddr(in.Mine); err == nil && p.Contains(me.Unmap().WithZone("")) {
		fe["net"] = "err.ipban_self"
	}
	note := strings.Join(strings.Fields(in.Note), " ")
	if len([]rune(note)) > maxIPBanNote {
		fe["note"] = i18n.With("err.note_long", strconv.Itoa(maxIPBanNote))
	}
	now := s.Now()
	var until *time.Time
	if d, ok := banDurations[in.Duration]; ok {
		t := now.Add(d)
		until = &t
	} else if in.Duration != "forever" {
		fe["duration"] = "err.forbidden"
	}
	if len(fe) > 0 {
		return fe
	}
	b := IPBan{Net: netText(p), Read: in.Read, Note: note, Until: until, At: now, By: actor.ID}
	return s.editIPBans(ctx, actor, SetChange{Kind: SetDid, Key: "ip.add", New: b.Net}, func(bans []IPBan) ([]IPBan, error) {
		bans = slices.DeleteFunc(bans, func(x IPBan) bool {
			return x.Net == b.Net || x.Until != nil && !now.Before(*x.Until)
		})
		if len(bans) >= MaxIPBans {
			return nil, FormError{"net": i18n.With("err.ipban_many", strconv.Itoa(MaxIPBans))}
		}
		return append([]IPBan{b}, bans...), nil
	})
}

// RemoveIPBan 解开一个 IP。
func (s *Service) RemoveIPBan(ctx context.Context, actor *ent.User, net string) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	return s.editIPBans(ctx, actor, SetChange{Kind: SetDid, Key: "ip.delete", Old: net}, func(bans []IPBan) ([]IPBan, error) {
		return slices.DeleteFunc(bans, func(x IPBan) bool { return x.Net == net }), nil
	})
}

func (s *Service) editIPBans(ctx context.Context, actor *ent.User, ch SetChange, edit func([]IPBan) ([]IPBan, error)) error {
	s.ipMu.Lock() // 两个管理员同时改时一个一个来
	defer s.ipMu.Unlock()
	bans, err := s.IPBans(ctx)
	if err != nil {
		return err
	}
	if bans, err = edit(bans); err != nil {
		return err
	}
	if err := s.saveJSON(ctx, actor, "ip", []SetChange{ch}, ipBansKey, bans, len(bans) == 0); err != nil {
		return err
	}
	s.setIPBans(bans)
	return nil
}

// Expired 表示到期了。
func (b IPBan) Expired(now time.Time) bool { return b.Until != nil && !now.Before(*b.Until) }
