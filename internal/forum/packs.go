package forum

import (
	"context"
	"slices"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/theme"
)

// 站长装的风格包（格式见 theme/pack.go）。名单和每个包的样式分开存：每打开一页都要读名单，样式只有浏览器来要时才读。

const (
	packsKey   = "packs"
	packCSSKey = "pack." // 后面接 ID

	MaxPacks = 8
)

// Packs 是装上的风格包。
type Packs struct {
	Items   []theme.Pack `json:"items,omitempty"`
	Default string       `json:"default,omitempty"` // 拿哪一个当默认风格，空的是用自带的
}

// Packs 读装上的风格包。有缓存。
func (s *Service) Packs(ctx context.Context) (p Packs, err error) {
	err = s.loadJSON(ctx, packsKey, &p)
	return p, err
}

// PackCSS 是一个风格包的样式，没有这个包时是空的。
func (s *Service) PackCSS(ctx context.Context, id string) (string, error) {
	ps, err := s.Packs(ctx)
	if err != nil || theme.FindPack(ps.Items, id) == nil {
		return "", err
	}
	return s.setting(ctx, packCSSKey+id)
}

// InstallPack 装一个风格包，名字一样的换成新的（old 是换掉的那个，新装时是 nil）。只有管理员能做。
func (s *Service) InstallPack(ctx context.Context, actor *ent.User, raw string) (p theme.Pack, old *theme.Pack, err error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return p, nil, ErrForbidden
	}
	p, css, err := theme.ParsePack(raw)
	if err != nil {
		return p, nil, err
	}
	s.packMu.Lock()
	defer s.packMu.Unlock()
	ps, err := s.Packs(ctx)
	if err != nil {
		return p, nil, err
	}
	ps.Items = slices.Clone(ps.Items)
	if at := theme.FindPack(ps.Items, p.ID); at != nil {
		was := *at
		old, *at = &was, p
	} else if len(ps.Items) >= MaxPacks {
		return p, nil, FormError{"pack": "err.pack_many"}
	} else {
		ps.Items = append(ps.Items, p)
	}
	ch := SetChange{Kind: SetDid, Key: "packs.add", New: p.Name + " " + p.Version}
	if old != nil {
		ch.Old = old.Name + " " + old.Version
	}
	return p, old, s.savePacks(ctx, actor, ch, ps, p.ID, css)
}

// DeletePack 删掉一个风格包。拿它当默认风格的话，换回自带的。
func (s *Service) DeletePack(ctx context.Context, actor *ent.User, id string) (theme.Pack, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return theme.Pack{}, ErrForbidden
	}
	s.packMu.Lock()
	defer s.packMu.Unlock()
	ps, err := s.Packs(ctx)
	if err != nil {
		return theme.Pack{}, err
	}
	at := theme.FindPack(ps.Items, id)
	if at == nil {
		return theme.Pack{}, ErrNotFound
	}
	gone := *at
	ps.Items = slices.DeleteFunc(slices.Clone(ps.Items), func(p theme.Pack) bool { return p.ID == id })
	if ps.Default == id {
		ps.Default = ""
	}
	return gone, s.savePacks(ctx, actor, SetChange{Kind: SetDid, Key: "packs.delete", Old: gone.Name}, ps, id, "")
}

// SetDefaultPack 拿一个风格包当默认风格，id 是空的就不用了。
func (s *Service) SetDefaultPack(ctx context.Context, actor *ent.User, id string) error {
	s.packMu.Lock()
	defer s.packMu.Unlock()
	ps, err := s.Packs(ctx)
	if err != nil || ps.Default == id {
		return err
	}
	if id != "" && theme.FindPack(ps.Items, id) == nil {
		return ErrNotFound
	}
	name := func(id string) string {
		if p := theme.FindPack(ps.Items, id); p != nil {
			return p.Name
		}
		return ""
	}
	ch := []SetChange{{Key: "packs.default", Old: name(ps.Default), New: name(id)}}
	ps.Default = id
	return s.saveJSON(ctx, actor, "site", ch, packsKey, ps, len(ps.Items) == 0)
}

// savePacks 把名单和 id 这个包的样式一起存（样式是空的就是删掉）。
func (s *Service) savePacks(ctx context.Context, actor *ent.User, ch SetChange, ps Packs, id, css string) error {
	list, err := encodeJSON(ps, len(ps.Items) == 0)
	if err != nil {
		return err
	}
	return s.saveSettings(ctx, actor, "site", []SetChange{ch}, packsKey, list, packCSSKey+id, css)
}
