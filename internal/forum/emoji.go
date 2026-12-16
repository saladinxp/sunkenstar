package forum

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/emoji"
	"sunkenstar/internal/ent/emojipack"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/markdown"
)

// 自定义表情和贴纸包：管理员建表情包、往里传图，大家在正文里写 :代码: 用（发帖框有表情面板，点一下就插进去）。
// 自带一个内置的"小星"表情包（图片是 /static/emoji/ 下面的 SVG），启动时写进数据库，能停用，不能删、不能往里加。

const (
	// MaxEmojiPackName 是表情包名字最多几个字。
	MaxEmojiPackName = 30
	// MaxEmojiPerPack 是一个表情包最多几张图。
	MaxEmojiPerPack = 200
	// MaxEmojiPacks 是最多几个表情包（内置的也算）。
	MaxEmojiPacks = 30
	// MaxEmojiUpload 是后台一次最多传几张图。
	MaxEmojiUpload = 50
	// BuiltinStar 是内置"小星"表情包的代号，BuiltinMuse 是"纳米缪斯"贴纸包的。
	BuiltinStar = "star"
	BuiltinMuse = "muse"
	// BuiltinEmojiPath 是内置表情图片的地址前缀。
	BuiltinEmojiPath = "/static/emoji/"
)

// BuiltinStarCodes 是内置"小星"表情包里的表情，按面板里的顺序；图片是 /static/emoji/<代码>.svg（64×64）。
// 以后加了新的，启动时补进去；被自己建的表情占了代码的跳过。
var BuiltinStarCodes = []string{
	"happy", "lol", "love", "starry", "shy", "hi", "ok", "cool",
	"melon", "huh", "wow", "meh", "sleepy", "cry", "angry", "sink",
}

// BuiltinMuseCodes 是内置"纳米缪斯"贴纸包里的：Q 版的她，图片是 /static/emoji/<代码>.svg（240×240，发出来按 160 显示）。
var BuiltinMuseCodes = []string{
	"muse_hi", "muse_shh", "muse_happy", "muse_lol", "muse_love", "muse_heart",
	"muse_shy", "muse_cry", "muse_angry", "muse_wow", "muse_meh", "muse_huh",
	"muse_sleepy", "muse_dizzy", "muse_music", "muse_melon", "muse_good", "muse_sink",
}

type builtinPack struct {
	key, name string
	kind      emojipack.Kind
	position  int
	size      int // 图片的宽和高
	codes     []string
}

var builtinPacks = []builtinPack{
	{BuiltinStar, "Little Star", emojipack.KindEmoji, 0, 64, BuiltinStarCodes},
	{BuiltinMuse, "Nano Muse", emojipack.KindSticker, 1, 160, BuiltinMuseCodes},
}

// EnsureBuiltinEmoji 把内置的表情包写进数据库：没有就建，少了表情就补。每次启动时调用，做过的不会重复做。
func (s *Service) EnsureBuiltinEmoji(ctx context.Context) error {
	for _, b := range builtinPacks {
		if err := s.ensurePack(ctx, b); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) ensurePack(ctx context.Context, b builtinPack) error {
	pack, err := s.db.EmojiPack.Query().Where(emojipack.Builtin(b.key)).Only(ctx)
	if ent.IsNotFound(err) {
		err = s.tx(ctx, func(tx *ent.Tx) (err error) {
			pack, err = tx.EmojiPack.Create().SetName(b.name).SetBuiltin(b.key).SetKind(b.kind).SetPosition(b.position).Save(ctx)
			return err
		})
	}
	if err != nil {
		return err
	}
	have, err := s.db.Emoji.Query().Where(emoji.CodeIn(b.codes...)).Select(emoji.FieldCode).Strings(ctx)
	if err != nil {
		return err
	}
	if len(have) == len(b.codes) {
		return nil
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		var add []*ent.EmojiCreate
		for i, code := range b.codes {
			if !slices.Contains(have, code) {
				add = append(add, tx.Emoji.Create().SetPackID(pack.ID).SetCode(code).
					SetImage(BuiltinEmojiPath+code+".svg").SetWidth(b.size).SetHeight(b.size).SetPosition(i))
			}
		}
		return tx.Emoji.CreateBulk(add...).Exec(ctx)
	})
}

// emojiFor 查出正文里写到的、能用的表情（表情包没停用的），给渲染用。没写表情时不查数据库。
func emojiFor(ctx context.Context, c *ent.Client, body string) (map[string]markdown.Emoji, error) {
	codes := markdown.EmojiCodes(body)
	if len(codes) == 0 {
		return nil, nil
	}
	list, err := c.Emoji.Query().
		Where(emoji.CodeIn(codes...), emoji.HasPackWith(emojipack.Enabled(true))).
		WithPack().
		All(ctx)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	out := make(map[string]markdown.Emoji, len(list))
	for _, e := range list {
		out[e.Code] = markdown.Emoji{
			Code: e.Code, Src: e.Image, Width: e.Width, Height: e.Height,
			Sticker: e.Edges.Pack != nil && e.Edges.Pack.Kind == emojipack.KindSticker,
		}
	}
	return out, nil
}

// EmojiPackView 是一个表情包和里面的表情（按顺序）。
type EmojiPackView struct {
	Pack   *ent.EmojiPack
	Emojis []*ent.Emoji
}

// Sticker 表示是贴纸包。
func (v EmojiPackView) Sticker() bool { return v.Pack.Kind == emojipack.KindSticker }

// Builtin 表示是内置的表情包。
func (v EmojiPackView) Builtin() bool { return v.Pack.Builtin != "" }

// EmojiPacks 是所有表情包（all 为 false 时只要没停用、里面有表情的，给表情面板用），按顺序排好。
func (s *Service) EmojiPacks(ctx context.Context, all bool) ([]EmojiPackView, error) {
	q := s.db.EmojiPack.Query()
	if !all {
		q = q.Where(emojipack.Enabled(true))
	}
	packs, err := q.
		WithEmojis(func(q *ent.EmojiQuery) { q.Order(ent.Asc(emoji.FieldPosition), ent.Asc(emoji.FieldID)) }).
		Order(ent.Asc(emojipack.FieldPosition), ent.Asc(emojipack.FieldID)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]EmojiPackView, 0, len(packs))
	for _, p := range packs {
		if !all && len(p.Edges.Emojis) == 0 {
			continue
		}
		out = append(out, EmojiPackView{Pack: p, Emojis: p.Edges.Emojis})
	}
	return out, nil
}

// EmojiPack 取一个表情包。
func (s *Service) EmojiPack(ctx context.Context, id int) (*ent.EmojiPack, error) {
	p, err := s.db.EmojiPack.Get(ctx, id)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	return p, err
}

func isAdmin(u *ent.User) bool { return u != nil && u.Role == user.RoleAdmin }

// EmojiPackInput 是新建、修改表情包时填的。
type EmojiPackInput struct {
	Name     string
	Sticker  bool
	Position int
}

func (in *EmojiPackInput) check() FormError {
	in.Name = strings.TrimSpace(in.Name)
	if n := utf8.RuneCountInString(in.Name); n == 0 || n > MaxEmojiPackName {
		return FormError{"pack_name": "err.emoji_pack_name"}
	}
	return nil
}

// CreateEmojiPack 新建一个表情包（只有管理员能建）。新建的排在最后。
func (s *Service) CreateEmojiPack(ctx context.Context, actor *ent.User, in EmojiPackInput) (*ent.EmojiPack, error) {
	if !isAdmin(actor) {
		return nil, ErrForbidden
	}
	if fe := in.check(); fe != nil {
		return nil, fe
	}
	n, err := s.db.EmojiPack.Query().Count(ctx)
	if err != nil {
		return nil, err
	}
	if n >= MaxEmojiPacks {
		return nil, FormError{"pack_name": "err.emoji_packs_full"}
	}
	last, err := s.db.EmojiPack.Query().Aggregate(ent.Max(emojipack.FieldPosition)).Int(ctx)
	if err != nil {
		last = n // 没有表情包时 MAX 是 NULL
	}
	kind := emojipack.KindEmoji
	if in.Sticker {
		kind = emojipack.KindSticker
	}
	var p *ent.EmojiPack
	err = s.tx(ctx, func(tx *ent.Tx) (err error) {
		p, err = tx.EmojiPack.Create().SetName(in.Name).SetKind(kind).SetPosition(last + 1).Save(ctx)
		return err
	})
	return p, err
}

// UpdateEmojiPack 改表情包的名字、类型和顺序。内置的只能改顺序。
func (s *Service) UpdateEmojiPack(ctx context.Context, actor *ent.User, id int, in EmojiPackInput) error {
	if !isAdmin(actor) {
		return ErrForbidden
	}
	p, err := s.EmojiPack(ctx, id)
	if err != nil {
		return err
	}
	if p.Builtin == "" {
		if fe := in.check(); fe != nil {
			return fe
		}
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		up := tx.EmojiPack.UpdateOneID(p.ID).SetPosition(in.Position)
		if p.Builtin == "" {
			kind := emojipack.KindEmoji
			if in.Sticker {
				kind = emojipack.KindSticker
			}
			up = up.SetName(in.Name).SetKind(kind)
		}
		return up.Exec(ctx)
	})
}

// SetEmojiPackEnabled 停用或启用一个表情包。
func (s *Service) SetEmojiPackEnabled(ctx context.Context, actor *ent.User, id int, enabled bool) error {
	if !isAdmin(actor) {
		return ErrForbidden
	}
	n := 0
	err := s.tx(ctx, func(tx *ent.Tx) (err error) {
		n, err = tx.EmojiPack.Update().Where(emojipack.ID(id)).SetEnabled(enabled).Save(ctx)
		return err
	})
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// DeleteEmojiPack 删掉一个自己建的表情包和里面的表情（图片文件留着，已经发出去的帖子还用着）。内置的不能删。
func (s *Service) DeleteEmojiPack(ctx context.Context, actor *ent.User, id int) error {
	if !isAdmin(actor) {
		return ErrForbidden
	}
	p, err := s.EmojiPack(ctx, id)
	if err != nil {
		return err
	}
	if p.Builtin != "" {
		return ErrForbidden
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		if _, err := tx.Emoji.Delete().Where(emoji.PackID(p.ID)).Exec(ctx); err != nil {
			return err
		}
		return tx.EmojiPack.DeleteOneID(p.ID).Exec(ctx)
	})
}

// EmojiCode 把随便一段文字（比如传上来的文件名）变成能用的代码：英文字母转小写，
// 不能用的字换成下划线，去掉两头的下划线，最多 MaxEmojiCode 个字。变不成时返回 ""。
func EmojiCode(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if n == markdown.MaxEmojiCode {
			break
		}
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) && r != '_' {
			r = '_'
		}
		if r == '_' && strings.HasSuffix(b.String(), "_") {
			continue
		}
		b.WriteRune(r)
		n++
	}
	code := strings.Trim(b.String(), "_")
	if !markdown.EmojiCodeOK(code) {
		return ""
	}
	return code
}

// EmojiInput 是往表情包里加的一张图。
type EmojiInput struct {
	Code          string // 想用的代码，比如文件名；被占了就在后面加 _2、_3……，用不了时按表情包编号起一个
	Image         string
	Width, Height int
}

// AddEmoji 往自己建的表情包里加一张图，返回加好的表情（代码可能和想用的不一样）。
func (s *Service) AddEmoji(ctx context.Context, actor *ent.User, packID int, in EmojiInput) (*ent.Emoji, error) {
	if !isAdmin(actor) {
		return nil, ErrForbidden
	}
	p, err := s.EmojiPack(ctx, packID)
	if err != nil {
		return nil, err
	}
	if p.Builtin != "" {
		return nil, ErrForbidden
	}
	if in.Image == "" || len(in.Image) > 1000 {
		return nil, FormError{"files": "upload.failed"}
	}
	var out *ent.Emoji
	err = s.tx(ctx, func(tx *ent.Tx) error {
		// 锁住表情包，同时往一个包里加图时数量和顺序不会乱。
		if err := s.lockRows(ctx, tx, emojipack.Table, forNoKeyUpdate, p.ID); err != nil {
			return err
		}
		if ok, err := tx.EmojiPack.Query().Where(emojipack.ID(p.ID)).Exist(ctx); err != nil || !ok {
			return cmp.Or(err, ErrNotFound) // 正好被删掉了
		}
		n, err := tx.Emoji.Query().Where(emoji.PackID(p.ID)).Count(ctx)
		if err != nil {
			return err
		}
		if n >= MaxEmojiPerPack {
			return FormError{"files": "err.emoji_pack_full"}
		}
		base := EmojiCode(in.Code)
		if base == "" {
			base = fmt.Sprintf("p%d_%d", p.ID, n+1)
		}
		code, err := freeEmojiCode(ctx, tx.Client(), base)
		if err != nil {
			return err
		}
		out, err = tx.Emoji.Create().SetPackID(p.ID).SetCode(code).SetImage(in.Image).
			SetWidth(max(in.Width, 0)).SetHeight(max(in.Height, 0)).SetPosition(n).
			Save(ctx)
		return err
	})
	return out, err
}

// freeEmojiCode 找一个没被占的代码：base 没人用就用它，不然试 base_2、base_3……
func freeEmojiCode(ctx context.Context, c *ent.Client, base string) (string, error) {
	cands := []string{base}
	for i := 2; i <= 99; i++ {
		suffix := fmt.Sprintf("_%d", i)
		r := []rune(base)
		if len(r)+len(suffix) > markdown.MaxEmojiCode {
			r = r[:markdown.MaxEmojiCode-len(suffix)]
		}
		cands = append(cands, string(r)+suffix)
	}
	taken, err := c.Emoji.Query().Where(emoji.CodeIn(cands...)).Select(emoji.FieldCode).Strings(ctx)
	if err != nil {
		return "", err
	}
	for _, code := range cands {
		if !slices.Contains(taken, code) {
			return code, nil
		}
	}
	return "", FormError{"files": "err.emoji_code_taken"}
}

// RenameEmoji 改一个表情的代码。以前写了旧代码的帖子不受影响：已经换成图片的还是图片，下次编辑时旧代码就不认了。
func (s *Service) RenameEmoji(ctx context.Context, actor *ent.User, id int, code string) error {
	e, err := s.ownEmoji(ctx, actor, id)
	if err != nil {
		return err
	}
	code = strings.ToLower(strings.TrimSpace(strings.Trim(strings.TrimSpace(code), ":")))
	if !markdown.EmojiCodeOK(code) {
		return FormError{"code": "err.emoji_code"}
	}
	if code == e.Code {
		return nil
	}
	err = s.tx(ctx, func(tx *ent.Tx) error { return tx.Emoji.UpdateOneID(e.ID).SetCode(code).Exec(ctx) })
	if ent.IsConstraintError(err) {
		return FormError{"code": "err.emoji_code_taken"}
	}
	return err
}

// DeleteEmoji 从表情包里删掉一张图（图片文件留着）。
func (s *Service) DeleteEmoji(ctx context.Context, actor *ent.User, id int) error {
	e, err := s.ownEmoji(ctx, actor, id)
	if err != nil {
		return err
	}
	return s.tx(ctx, func(tx *ent.Tx) error { return tx.Emoji.DeleteOneID(e.ID).Exec(ctx) })
}

// ownEmoji 取一个自己建的表情包里的表情；内置的不能改。
func (s *Service) ownEmoji(ctx context.Context, actor *ent.User, id int) (*ent.Emoji, error) {
	if !isAdmin(actor) {
		return nil, ErrForbidden
	}
	e, err := s.db.Emoji.Query().Where(emoji.ID(id)).WithPack().Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if e.Edges.Pack.Builtin != "" {
		return nil, ErrForbidden
	}
	return e, nil
}

// EmojiOf 是表情所在的表情包的 id（找不到时返回 0）。
func (s *Service) EmojiOf(ctx context.Context, id int) (int, error) {
	e, err := s.db.Emoji.Get(ctx, id)
	if err != nil {
		return 0, err
	}
	return e.PackID, nil
}
