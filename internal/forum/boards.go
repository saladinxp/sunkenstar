package forum

import (
	"cmp"
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/modlog"
)

// Palette 是版块可选的颜色。具体色值在 static/app.css 的 .c-* 和 .bg-* 里，深浅色模式各一套。
var Palette = []string{"ink", "red", "orange", "gold", "green", "teal", "blue", "plum"}

var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// Boards 返回所有版块：先按分区（没有分区的在最前面），再按 position 排序。
func (s *Service) Boards(ctx context.Context) ([]*ent.Board, error) {
	bs, err := s.db.Board.Query().Order(board.ByPosition(), board.ByID()).All(ctx)
	if err != nil {
		return nil, err
	}
	secs, err := s.SectionsOf(ctx, bs)
	if err != nil {
		return nil, err
	}
	sortBySection(bs, secs)
	return bs, nil
}

// BoardBySlug 按路径查找版块。
func (s *Service) BoardBySlug(ctx context.Context, slug string) (*ent.Board, error) {
	b, err := s.db.Board.Query().Where(board.Slug(slug)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	return b, err
}

// BoardInput 是新建、修改版块时填的东西。修改时不能改 Slug（地址会变，外面的链接就断了）。
type BoardInput struct {
	Slug, Name, Description, Color string
	Icon                           string // 图标（见 boardicon.go），空着是自动配
	Position                       int
	Section                        int  // 在哪个分区，0 是没有（见 sections.go）
	Anonymous                      bool // 匿名版块：之后在这里发的新主题是匿名主题
	Help                           bool // 求助版：之后在这里发的新主题都是求助帖
	ReplyToView                    bool // 能用"回复可见"（见 replyonly.go）
	Trade                          bool // 交易版块：楼主很像还有别的号时自动提醒（见 same.go）

	// 谁能看、谁能发主题、谁能回帖，和"达到门槛的人"的门槛（见 access.go）。前三个空着是所有人。
	View              board.ViewAccess
	Thread            board.ThreadAccess
	Reply             board.ReplyAccess
	MinLevel, MinDays int

	// 发言时段：HoursSite（空着）、HoursAlways 或者 HoursOwn；有自己的时段时填在 Week 里（见 hours.go）。
	Hours string
	Week  WeekInput

	// 标签（见 boardtags.go）。空着是不改（新建时是没有标签）。
	Tags *TagsInput

	hours string // 检查过以后要存进 boards.hours 的
}

// check 整理并检查名称、简介、颜色、图标，出错的写进 fe。
func (in *BoardInput) check(fe FormError) {
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	if n := utf8.RuneCountInString(in.Name); n == 0 || n > 30 {
		fe["name"] = "err.name_empty"
	}
	if utf8.RuneCountInString(in.Description) > 200 {
		in.Description = string([]rune(in.Description)[:200])
	}
	if !slices.Contains(Palette, in.Color) {
		in.Color = "ink"
	}
	if !slices.Contains(BoardIcons, in.Icon) {
		in.Icon = ""
	}
	in.checkAccess(fe)
	in.checkHours(fe)
}

// checkHours 整理并检查发言时段。认不出来的选项报错。
func (in *BoardInput) checkHours(fe FormError) {
	switch in.Hours {
	case HoursSite, HoursAlways:
		in.hours = in.Hours
	case HoursOwn:
		w, bad := in.Week.Hours()
		if bad != "" {
			fe["hours"] = bad
			return
		}
		b, err := json.Marshal(w)
		if err != nil {
			fe["hours"] = "err.hours_time"
			return
		}
		in.hours = string(b)
	default:
		fe["hours"] = "err.board_access"
	}
}

// checkAccess 整理并检查权限的几项。认不出来的选项报错，不当成"所有人"放开。
func (in *BoardInput) checkAccess(fe FormError) {
	if in.Trade && in.Anonymous {
		fe["trade"] = "err.trade_anon" // 匿名发的不能说是谁和谁，提醒不了
	}
	in.View = cmp.Or(in.View, board.DefaultViewAccess)
	in.Thread = cmp.Or(in.Thread, board.DefaultThreadAccess)
	in.Reply = cmp.Or(in.Reply, board.DefaultReplyAccess)
	if !slices.Contains(ViewAccesses, in.View) {
		fe["view_access"] = "err.board_access"
	}
	if !slices.Contains(ThreadAccesses, in.Thread) {
		fe["thread_access"] = "err.board_access"
	}
	if !slices.Contains(ReplyAccesses, in.Reply) {
		fe["reply_access"] = "err.board_access"
	}
	if in.MinLevel < 0 || in.MinLevel > MaxLevel {
		fe["min_level"] = "err.board_level"
	}
	if in.MinDays < 0 || in.MinDays > MaxBoardDays {
		fe["min_days"] = "err.board_days"
	}
	// 谁都有 1 级，填 1 等于没填。
	gated := in.Thread == board.ThreadAccessTrusted || in.Reply == board.ReplyAccessTrusted
	if gated && in.MinLevel <= 1 && in.MinDays == 0 && fe["min_level"] == "" {
		fe["min_level"] = "err.board_gate"
	}
	// 填了门槛却没有哪一项用它，十有八九是忘了选，不悄悄存成没有门槛的版块。
	if !gated && (in.MinLevel > 1 || in.MinDays > 0) && fe["thread_access"] == "" {
		fe["thread_access"] = "err.board_gate_unused"
	}
}

// CreateBoard 新建版块（管理员）。
func (s *Service) CreateBoard(ctx context.Context, slug, name, desc, color string, position int) (*ent.Board, error) {
	return s.CreateBoardIn(ctx, BoardInput{Slug: slug, Name: name, Description: desc, Color: color, Position: position})
}

// CreateBoardIn 新建版块（管理员），可以直接建成匿名版块、求助版。
func (s *Service) CreateBoardIn(ctx context.Context, in BoardInput) (*ent.Board, error) {
	in.Slug = strings.ToLower(strings.TrimSpace(in.Slug))
	fe := FormError{}
	if !slugRe.MatchString(in.Slug) {
		fe["slug"] = "err.slug_invalid"
	}
	in.check(fe)
	if len(fe) > 0 {
		return nil, fe
	}
	if err := s.checkVIPBoard(ctx, in.View, ""); err != nil {
		return nil, err
	}
	var b *ent.Board
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if taken, err := tx.Board.Query().Where(board.Slug(in.Slug)).Exist(ctx); err != nil {
			return err
		} else if taken {
			return FormError{"slug": "err.slug_taken"}
		}
		if err := sectionExists(ctx, tx, in.Section); err != nil {
			return err
		}
		tags := ""
		if in.Tags != nil {
			ts, fe := in.Tags.apply(BoardTags{})
			if fe != nil {
				return fe
			}
			tags = ts.Encode()
		}
		now := s.Now()
		var err error
		b, err = tx.Board.Create().
			SetSlug(in.Slug).SetName(in.Name).SetDescription(in.Description).SetColor(in.Color).SetIcon(in.Icon).SetPosition(in.Position).SetSectionID(in.Section).
			SetAnonymous(in.Anonymous).SetHelp(in.Help).SetReplyToView(in.ReplyToView).SetTrade(in.Trade).
			SetViewAccess(in.View).SetThreadAccess(in.Thread).SetReplyAccess(in.Reply).
			SetMinLevel(in.MinLevel).SetMinDays(in.MinDays).SetHours(in.hours).SetTags(tags).
			SetCreatedAt(now).SetUpdatedAt(now).
			Save(ctx)
		if err != nil {
			return err
		}
		if err := s.takeSlug(ctx, tx, b.Slug); err != nil {
			return err
		}
		return s.logBy(ctx, tx, modLog{action: modlog.ActionBoardAdd, subject: b.Name, detail: "/b/" + b.Slug})
	})
	if ent.IsConstraintError(err) { // 连点了两下，或者两个管理员同时建：上面看的时候那个还没提交
		return nil, FormError{"slug": "err.slug_taken"}
	}
	if err == nil {
		s.forgetSetting(goneKey)
	}
	return b, err
}

// UpdateBoard 修改版块的名称、简介、颜色、排序、分区、权限、发言时段、是不是匿名、是不是求助版、能不能用回复可见（管理员）。地址（slug）不能改。权限和回复可见改了马上生效。
// 改成匿名、改成求助版（或者取消）只影响以后发的主题：已经发出去的主题是不是匿名，发帖时就定下来了，不会跟着变。
func (s *Service) UpdateBoard(ctx context.Context, id int, in BoardInput) (*ent.Board, error) {
	fe := FormError{}
	in.check(fe)
	if len(fe) > 0 {
		return nil, fe
	}
	old, err := s.Board(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.checkVIPBoard(ctx, in.View, old.ViewAccess); err != nil {
		return nil, err
	}
	var b *ent.Board
	err = s.tx(ctx, func(tx *ent.Tx) (err error) {
		if err := sectionExists(ctx, tx, in.Section); err != nil {
			return err
		}
		if old, err = tx.Board.Get(ctx, id); err != nil {
			return err
		}
		upd := tx.Board.UpdateOneID(id)
		if in.Tags != nil {
			tags, err := s.newTags(ctx, tx, id, *in.Tags)
			if err != nil {
				return err
			}
			upd.SetTags(tags)
		}
		b, err = upd.
			SetName(in.Name).SetDescription(in.Description).SetColor(in.Color).SetIcon(in.Icon).SetPosition(in.Position).SetSectionID(in.Section).
			SetAnonymous(in.Anonymous).SetHelp(in.Help).SetReplyToView(in.ReplyToView).SetTrade(in.Trade).
			SetViewAccess(in.View).SetThreadAccess(in.Thread).SetReplyAccess(in.Reply).
			SetMinLevel(in.MinLevel).SetMinDays(in.MinDays).SetHours(in.hours).
			SetUpdatedAt(s.Now()).
			Save(ctx)
		if err != nil {
			return err
		}
		return s.logBoard(ctx, tx, old, b)
	})
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	return b, err
}

// Board 按 ID 查版块。
func (s *Service) Board(ctx context.Context, id int) (*ent.Board, error) {
	b, err := s.db.Board.Get(ctx, id)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	return b, err
}

type defaultBoard struct{ slug, color, zhName, zhDesc, twName, twDesc, enName, enDesc string }

var defaultBoards = []defaultBoard{
	{"chat", "red", "闲聊灌水", "不限主题的日常交流", "閒聊灌水", "不限主題的日常交流", "Off-topic", "Whatever's on your mind"},
	{"melon", "green", "吃瓜", "热点事件与话题讨论", "吃瓜", "熱門事件與話題討論", "Gossip", "Drama, big and small"},
	{"games", "blue", "游戏", "组队、攻略与评测", "遊戲", "組隊、攻略與評測", "Games", "Squads, guides and rants"},
	{"screen", "plum", "影视", "电影、剧集、动画", "影視", "電影、影集、動畫", "Movies & TV", "Films, shows and anime"},
	{"meta", "ink", "站务", "建议、反馈、公告", "站務", "建議、回饋、公告", "Meta", "Feedback and announcements"},
}

// EnsureDefaultBoards 在一个版块都没有时创建默认版块。lang 决定默认版块用简体、繁体还是英文。
func (s *Service) EnsureDefaultBoards(ctx context.Context, lang string) error {
	exists, err := s.db.Board.Query().Exist(ctx)
	if err != nil || exists {
		return err
	}
	for i, d := range defaultBoards {
		name, desc := d.zhName, d.zhDesc
		switch lang {
		case "zh-TW":
			name, desc = d.twName, d.twDesc
		case "en":
			name, desc = d.enName, d.enDesc
		}
		if _, err := s.CreateBoard(ctx, d.slug, name, desc, d.color, (i+1)*10); err != nil {
			return err
		}
	}
	// 新装的站，贴的网址直接显示成卡片，也有星图。老站升级上来的不替站长打开：
	// 卡片要服务器去连用户贴的网址（见 linkcards.go）；星图会把以前发的图都放到一起，用户不一定愿意（见 pics.go）。
	return s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.putSetting(ctx, tx, picsKey, PicSettings{On: true}.encode()); err != nil {
			return err
		}
		return s.putSetting(ctx, tx, linkCardsKey, "1")
	})
}
