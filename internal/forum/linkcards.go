package forum

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/linkcard"
	"sunkenstar/internal/ent/user"
)

// ---- 链接卡片 ----
//
// 帖子里单独一行的网址显示成卡片：标题、简介和图。第一次有人看到时在后台去抓，抓来的存在这里，
// 同一个网址只抓一次，谁贴了都用它。什么时候抓、怎么显示在网页层（internal/web/linkcards.go）。
//
// 服务器会去连用户贴的网址：把论坛藏在 CDN 后面、不想让人知道真正 IP 的站，贴一个指向自己服务器的网址
// 就能看到 IP。所以新装的站默认开，升级上来的老站要站长自己打开，后台写明这一点。

const linkCardsKey = "links.cards" // "1" 是开着

// linkRetry 是连不上时隔多久再试，都试过了就不试了。
var linkRetry = []time.Duration{10 * time.Minute, 3 * time.Hour, 3 * 24 * time.Hour}

// LinkCardsOn 说明单独一行的网址要不要显示成卡片。
func (s *Service) LinkCardsOn(ctx context.Context) (bool, error) {
	v, err := s.setting(ctx, linkCardsKey)
	return v == "1", err
}

// SetLinkCards 开、关链接卡片，只有管理员能改。关掉时抓来的还留着，再打开就能用。
func (s *Service) SetLinkCards(ctx context.Context, actor *ent.User, on bool) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	v := ""
	if on {
		v = "1"
	}
	was, err := s.LinkCardsOn(ctx)
	if err != nil {
		return err
	}
	var ch []SetChange
	if was != on {
		ch = []SetChange{OnOff("cards.on", was, on)}
	}
	return s.saveSettings(ctx, actor, "storage", ch, linkCardsKey, v)
}

// LinkHash 是网址在表里的键。
func LinkHash(link string) string {
	sum := sha256.Sum256([]byte(link))
	return hex.EncodeToString(sum[:])
}

// LinkCards 查这些网址抓来的卡片，按 LinkHash 放好。没抓过的不在里面。
func (s *Service) LinkCards(ctx context.Context, links []string) (map[string]*ent.LinkCard, error) {
	out := map[string]*ent.LinkCard{}
	if len(links) == 0 {
		return out, nil
	}
	hs := make([]string, len(links))
	for i, l := range links {
		hs[i] = LinkHash(l)
	}
	cs, err := s.db.LinkCard.Query().Where(linkcard.HashIn(hs...)).All(ctx)
	for _, c := range cs {
		out[c.Hash] = c
	}
	return out, err
}

// LinkRefetch 说明这个网址该不该去抓：没抓过，或者上次没连上、到时间再试了。
func (s *Service) LinkRefetch(c *ent.LinkCard) bool {
	return c == nil || c.Title == "" && c.NextAt != nil && !s.Now().Before(*c.NextAt)
}

// SaveLinkCard 记下抓来的卡片。title 是空的表示这个网址做不成卡片，以后不再抓。
// 标题、简介里有禁止词、替换词的也不做：贴网址的人发帖时这些字没有过过词表。
func (s *Service) SaveLinkCard(ctx context.Context, link, title, about, image string) (*ent.LinkCard, error) {
	if m := s.wordMatcher(ctx); title != "" && !m.empty() {
		if r := m.check(title + "\n" + about); len(r.Block)+len(r.Replace) > 0 {
			title, about, image = "", "", ""
		}
	}
	return s.putLinkCard(ctx, link, func(int) (string, string, string, *time.Time) { return title, about, image, nil })
}

// LinkCardLater 记下这次没连上，过一阵再试；试的次数够了就不试了。
func (s *Service) LinkCardLater(ctx context.Context, link string) (*ent.LinkCard, error) {
	return s.putLinkCard(ctx, link, func(tries int) (string, string, string, *time.Time) {
		if tries >= len(linkRetry) {
			return "", "", "", nil
		}
		at := s.Now().Add(linkRetry[tries])
		return "", "", "", &at
	})
}

func (s *Service) putLinkCard(ctx context.Context, link string, with func(tries int) (title, about, image string, next *time.Time)) (*ent.LinkCard, error) {
	var out *ent.LinkCard
	err := s.tx(ctx, func(tx *ent.Tx) error {
		h := LinkHash(link)
		old, err := tx.LinkCard.Query().Where(linkcard.Hash(h)).Only(ctx)
		if ent.IsNotFound(err) {
			// 两个进程同时抓同一个网址时唯一索引兜底，以先写的为准
			if err := tx.LinkCard.Create().SetHash(h).SetURL(link).SetCreatedAt(s.Now()).SetUpdatedAt(s.Now()).
				OnConflictColumns(linkcard.FieldHash).Ignore().Exec(ctx); err != nil {
				return err
			}
			old, err = tx.LinkCard.Query().Where(linkcard.Hash(h)).Only(ctx)
		}
		if err != nil {
			return err
		}
		title, about, image, next := with(old.Tries)
		u := old.Update().SetTitle(title).SetAbout(about).SetImage(image).AddTries(1).SetUpdatedAt(s.Now())
		if next != nil {
			u.SetNextAt(*next)
		} else {
			u.ClearNextAt()
		}
		out, err = u.Save(ctx)
		return err
	})
	return out, err
}
