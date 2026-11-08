package views

import (
	"context"
	"strconv"
	"sync"
	"unicode"
	"unicode/utf8"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// 匿名主题里的人显示成代号（"匿名海獭"），见 forum 包 anon.go。页面上所有显示"谁"的地方都走 who：
// 传进主题（或者主题 ID 和它是不是匿名）和用户，返回该显示的名字、要不要链到个人主页。
// 代号编号在渲染时按需去查（每个主题查一次，缓存在这次渲染的 context 里），处理函数不用预先准备：
// 万一哪个页面没查到，显示的是"匿名路人"，不会露出真名。

type anonKey struct{}

// AliasLookup 查一个主题里所有人的代号编号：用户 ID → 编号（楼主是 0）。
type AliasLookup func(ctx context.Context, threadID int) (map[int]int, error)

type anonState struct {
	viewer *ent.User
	lookup AliasLookup
	mu     sync.Mutex
	cache  map[int]map[int]int
}

// WithAnon 在渲染前放进 context：看的人（版主看得到代号后面是谁，本人看到"我"）和查代号的函数。
func WithAnon(ctx context.Context, viewer *ent.User, lookup AliasLookup) context.Context {
	return context.WithValue(ctx, anonKey{}, &anonState{viewer: viewer, lookup: lookup, cache: map[int]map[int]int{}})
}

func anonOf(ctx context.Context) *anonState {
	st, _ := ctx.Value(anonKey{}).(*anonState)
	return st
}

// aliasNo 是 userID 在主题里的代号编号；没有（没在这个主题里说过话，或者查不到）时 ok 为 false。
func aliasNo(ctx context.Context, threadID, userID int) (no int, ok bool) {
	st := anonOf(ctx)
	if st == nil || st.lookup == nil {
		return 0, false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	m, cached := st.cache[threadID]
	if !cached {
		var err error
		if m, err = st.lookup(ctx, threadID); err != nil {
			m = nil
		}
		st.cache[threadID] = m
	}
	no, ok = m[userID]
	return no, ok
}

// Who 是页面上显示的一个人：平时就是这个用户；在匿名主题里是他的代号。
type Who struct {
	Name string    // 显示的名字
	User *ent.User // 不匿名时是这个用户（链到个人主页、显示头像框和等级）；匿名时为 nil
	Anon bool      // 显示的是代号
	// Glyph 是代号头像里的字（生物名字的最后一个字，英文是第一个字母）。
	Glyph string
	// Real 是代号后面的真实用户，只有看的人是管得了这个版块的版主（处理违规要用）或者就是他本人时才有，别人为 nil。
	Real *ent.User
	Self bool // 匿名时，看的人就是他本人
	// Gone 表示这个人注销了：名字显示"已注销用户"，不链到个人主页，不显示等级、勋章和头像框。
	// User 还在（判断是不是楼主之类的要用 ID）。
	Gone bool
}

// who 是主题 t 里的用户 u 该怎么显示。t 为 nil 时当作不匿名。
func who(ctx context.Context, t *ent.Thread, u *ent.User) Who {
	if t == nil {
		return whoIn(ctx, 0, 0, false, u)
	}
	return whoIn(ctx, t.ID, t.BoardID, t.Anonymous, u)
}

// whoIn 和 who 一样，只是直接给主题 ID、所在版块（不知道时为 0，只有全站版主看得到真名）和它是不是匿名主题。
func whoIn(ctx context.Context, threadID, boardID int, anon bool, u *ent.User) Who {
	if !anon {
		if forum.IsDeleted(u) {
			return Who{Name: i18n.T(ctx, "user.gone"), User: u, Gone: true}
		}
		return Who{Name: authorName(u), User: u}
	}
	w := Who{Anon: true}
	no := -1
	if u != nil {
		if n, ok := aliasNo(ctx, threadID, u.ID); ok {
			no = n
		}
		if st := anonOf(ctx); st != nil && st.viewer != nil {
			if st.viewer.ID == u.ID {
				w.Real, w.Self = u, true
			} else if forum.CanModerateBoard(st.viewer, boardID) {
				w.Real = u
			}
		}
	}
	w.Name, w.Glyph = aliasName(ctx, threadID, no)
	return w
}

// whoID 和 whoIn 一样，只是只知道用户 ID（比如星砂流水里的对方）。
func whoID(ctx context.Context, threadID, userID int) Who {
	return whoIn(ctx, threadID, 0, true, &ent.User{ID: userID})
}

// aliasName 是代号编号的名字和头像字。编号小于 0 表示这个人在主题里没有代号（打赏、抽楼的人没说过话），
// 叫"匿名路人"。
func aliasName(ctx context.Context, threadID, no int) (name, glyph string) {
	if no < 0 {
		name = i18n.T(ctx, "anon.passerby")
		return name, glyphOf(i18n.T(ctx, "anon.passerby_glyph"))
	}
	c, round := forum.AliasCreature(threadID, no)
	creature := i18n.T(ctx, "anon.c."+strconv.Itoa(c))
	if round > 0 {
		name = i18n.T(ctx, "anon.name_n", creature, round+1)
	} else {
		name = i18n.T(ctx, "anon.name", creature)
	}
	// 中文每种生物挑一个不重样的字（anon.glyphs，32 个字按顺序）；英文没有这张表，取第一个字母。
	if gs := []rune(i18n.T(ctx, "anon.glyphs")); len(gs) == forum.AnonCreatures {
		return name, string(gs[c])
	}
	return name, glyphOf(creature)
}

// glyphOf 是头像里放的字：英文取第一个字母（大写），中文取最后一个字（"路人"的"人"）。
func glyphOf(s string) string {
	r, _ := utf8.DecodeRuneInString(s)
	if r < utf8.RuneSelf {
		return string(unicode.ToUpper(r))
	}
	last, _ := utf8.DecodeLastRuneInString(s)
	return string(last)
}

// aliasKnown 表示 u 在匿名主题 t 里已经有代号了（说过话）。
func aliasKnown(ctx context.Context, t *ent.Thread, u *ent.User) bool {
	if t == nil || u == nil || !t.Anonymous {
		return false
	}
	_, ok := aliasNo(ctx, t.ID, u.ID)
	return ok
}

// boardAnonHint 是"匿名版块"勾选框下面的说明；修改版块时多一句"只影响以后的新帖子"。
func boardAnonHint(ctx context.Context, editing bool) string {
	s := i18n.T(ctx, "anon.board_hint")
	if editing {
		s += i18n.T(ctx, "anon.board_hint_edit")
	}
	return s
}

// boardOption 是发帖页版块下拉框里的一项：匿名版块后面注明"匿名"。
func boardOption(ctx context.Context, b *ent.Board) string {
	if b.Anonymous {
		return i18n.T(ctx, "anon.board_option", b.Name)
	}
	return b.Name
}

// anyAnon 表示有匿名版块（发帖页要准备好"这是匿名版块"的提示）。
func (d NewThreadData) anyAnon() bool {
	for _, b := range d.Boards {
		if b.Anonymous {
			return true
		}
	}
	return false
}

// anonSelected 表示发帖页现在选中的是匿名版块。
func (d NewThreadData) anonSelected() bool {
	for _, b := range d.Boards {
		if b.ID == d.BoardID {
			return b.Anonymous
		}
	}
	return len(d.Boards) > 0 && d.BoardID == 0 && d.Boards[0].Anonymous
}

// URL 是这个人的个人主页地址；匿名时为空。
func (w Who) URL() string {
	if w.Anon || w.Gone || w.User == nil {
		return ""
	}
	return userURL(w.User.Username)
}

// avClass 是头像的 class：平时按用户名配色、戴着头像框；匿名时按代号配色，加 av-anon（虚线圈，不戴框）。
func (w Who) avClass(size string) string {
	c := avatarClass(w.Name)
	switch {
	case w.Gone:
		c = "av av-gone"
	case w.Anon:
		c += " av-anon"
	default:
		c += frameClass(w.User)
	}
	if size != "" {
		c += " " + size
	}
	return c
}

// glyph 是头像里的字。
func (w Who) glyph() string {
	if w.Anon {
		return w.Glyph
	}
	if w.Gone {
		return ""
	}
	return initial(w.Name)
}

// userName 是页面上显示的用户名：注销了的人显示"已注销用户"。
func userName(ctx context.Context, u *ent.User) string {
	if forum.IsDeleted(u) {
		return i18n.T(ctx, "user.gone")
	}
	return authorName(u)
}
