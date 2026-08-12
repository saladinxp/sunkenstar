package forum

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
)

// Palette 是版块可选的颜色。具体色值在 static/app.css 的 .c-* 和 .bg-* 里，深浅色模式各一套。
var Palette = []string{"ink", "red", "orange", "gold", "green", "teal", "blue", "plum"}

var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// Boards 返回所有版块，按 position 排序。
func (s *Service) Boards(ctx context.Context) ([]*ent.Board, error) {
	return s.db.Board.Query().Order(board.ByPosition(), board.ByID()).All(ctx)
}

// BoardBySlug 按路径查找版块。
func (s *Service) BoardBySlug(ctx context.Context, slug string) (*ent.Board, error) {
	b, err := s.db.Board.Query().Where(board.Slug(slug)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	return b, err
}

// CreateBoard 新建版块（管理员）。
func (s *Service) CreateBoard(ctx context.Context, slug, name, desc, color string, position int) (*ent.Board, error) {
	slug = strings.ToLower(strings.TrimSpace(slug))
	name = strings.TrimSpace(name)
	desc = strings.TrimSpace(desc)
	fe := FormError{}
	if !slugRe.MatchString(slug) {
		fe["slug"] = "err.slug_invalid"
	}
	if n := utf8.RuneCountInString(name); n == 0 || n > 30 {
		fe["name"] = "err.name_empty"
	}
	if utf8.RuneCountInString(desc) > 200 {
		desc = string([]rune(desc)[:200])
	}
	if !slices.Contains(Palette, color) {
		color = "ink"
	}
	if len(fe) > 0 {
		return nil, fe
	}
	var b *ent.Board
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if taken, err := tx.Board.Query().Where(board.Slug(slug)).Exist(ctx); err != nil {
			return err
		} else if taken {
			return FormError{"slug": "err.slug_taken"}
		}
		now := s.Now()
		var err error
		b, err = tx.Board.Create().
			SetSlug(slug).SetName(name).SetDescription(desc).SetColor(color).SetPosition(position).
			SetCreatedAt(now).SetUpdatedAt(now).
			Save(ctx)
		return err
	})
	return b, err
}

type defaultBoard struct{ slug, color, zhName, zhDesc, enName, enDesc string }

var defaultBoards = []defaultBoard{
	{"chat", "red", "闲聊灌水", "想到什么说什么", "Off-topic", "Whatever's on your mind"},
	{"melon", "green", "吃瓜", "瓜田里的大事小事", "Gossip", "Drama, big and small"},
	{"games", "blue", "游戏", "开黑、攻略、吐槽", "Games", "Squads, guides and rants"},
	{"screen", "plum", "影视", "电影、剧集、动画", "Movies & TV", "Films, shows and anime"},
	{"meta", "ink", "站务", "建议、反馈、公告", "Meta", "Feedback and announcements"},
}

// EnsureDefaultBoards 在一个版块都没有时创建默认版块。lang 决定默认版块用中文还是英文。
func (s *Service) EnsureDefaultBoards(ctx context.Context, lang string) error {
	exists, err := s.db.Board.Query().Exist(ctx)
	if err != nil || exists {
		return err
	}
	for i, d := range defaultBoards {
		name, desc := d.zhName, d.zhDesc
		if lang == "en" {
			name, desc = d.enName, d.enDesc
		}
		if _, err := s.CreateBoard(ctx, d.slug, name, desc, d.color, (i+1)*10); err != nil {
			return err
		}
	}
	return nil
}
