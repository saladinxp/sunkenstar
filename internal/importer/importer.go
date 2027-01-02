// Package importer 从别的论坛（Discuz、phpBB、Flarum）的数据库导入用户、版块、帖子。
//
// 每个来源读自己的 MySQL 数据库，交出统一的用户、版块、主题、楼层、表态；这里整理好
// （用户名和邮箱去重、楼层重新编号、正文转成 Markdown 再渲染、统计回复数和热度），
// 写成一个沉星的备份包。命令行再把备份包交给 backup.Restore 写进数据库：
// 一个事务、保留原来的 ID、逐表核对，和恢复备份走的是同一条路。
//
// 原来的 ID 都保留，所以旧链接只要认出样子就能跳到新地址（见 links.go）。
// 密码哈希原样带过来，用户第一次登录成功以后换成 argon2id（见 auth.NeedsRehash）。
package importer

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/url"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"sunkenstar/internal/auth"
	"sunkenstar/internal/backup"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/markdown"
	"sunkenstar/internal/say"
)

// User 是旧论坛的一个用户。
type User struct {
	ID       int
	Name     string
	Login    string // 登录用的名字，和显示的不分开的旧论坛空着
	Email    string
	Hash     string // 原来的密码哈希，auth.Supported 认得的写法；认不得的导入后要用找回密码
	Role     string // member、moderator、admin
	Created  time.Time
	Ban      string // ""、mute（禁言）、ban（封禁）
	BanUntil time.Time
	Verified bool // 邮箱验证过
}

// Board 是旧论坛的一个版块（Discuz、phpBB 的版块，Flarum 的主标签）。按显示顺序给出。
type Board struct {
	ID          int
	Slug        string // 想用的地址（Flarum 标签的 slug），不合适时用 f{ID}
	Name        string
	Description string
	Section     string // 在旧论坛的哪个分区（Discuz 的分区、phpBB 的分类），没有时空着
	Members     bool   // 要登录才能看：导进来也是登录才能看
	Tags        []Tag  // 标签（Discuz 的主题分类），按显示顺序
	Private     bool   // 不是所有人都能看：默认不导入；要导入的话，导进来只有版主看得到，免得把内部讨论公开出去
}

// Tag 是旧论坛一个版块里的标签。
type Tag struct {
	ID   int
	Name string
}

// Thread 是旧论坛的一个主题。BoardID 为 0 表示没有版块（Flarum 没打标签的讨论）。
type Thread struct {
	ID       int
	BoardID  int
	Tag      int // 旧论坛的标签编号，0 是没有
	AuthorID int
	Title    string
	Created  time.Time
	Pinned   bool
	Locked   bool
	Deleted  bool
	// Featured 是精华帖（Discuz 的 digest）。旧论坛不记加精的时间，导进来时当作发帖时间。
	Featured bool
	Views    int // 被看过多少次，不知道是 0
}

// Post 是旧论坛的一层楼。Order 决定同一个主题里的先后（同样时按 ID），楼层号导入时重新编。
type Post struct {
	ID        int
	ThreadID  int
	AuthorID  int // 0 是游客；匿名发的帖子也给 0，不暴露是谁
	Order     int64
	Created   time.Time
	Edited    time.Time
	Deleted   bool
	Body      string // 原文（BBCode、s9e XML……），由来源的 Markdown 方法转换
	BodyExtra string // 来源自己用的附加信息
	Hide      bool   // 里面有 [hide]，只在不读正文的那一遍给
}

// Reaction 是一个表态（Flarum 的赞、Discuz 的推荐）。
type Reaction struct {
	PostID  int
	UserID  int
	Emoji   string
	Created time.Time
}

// hideCol 是第一遍里代替正文的那一列：正文里有没有 [hide]，"1" 或者 "0"。在数据库里找，不用把正文都传过来。
// 宁可多认（比如写在代码里的）：多打开一个版块的"回复可见"没坏处，漏了的话藏着的内容就谁都看得到。
func hideCol(col string) string {
	return "CASE WHEN LOWER(" + col + ") LIKE '%[hide%' THEN '1' ELSE '0' END"
}

// Source 是一个旧论坛。列表都按 ID 从小到大给出。
type Source interface {
	Kind() string // discuz、phpbb、flarum
	Users(ctx context.Context, fn func(User) error) error
	Boards(ctx context.Context) ([]Board, error)
	Threads(ctx context.Context, fn func(Thread) error) error
	// Posts 列出楼层。body 为 false 时不读正文（第一遍只要编楼层号、做统计），只说里面有没有 [hide]（见 hideCol）。
	Posts(ctx context.Context, body bool, fn func(Post) error) error
	Reactions(ctx context.Context, fn func(Reaction) error) error
	// Markdown 把一层楼的原文转成 Markdown。会被同时调用。
	Markdown(ctx context.Context, p Post, x *Index) (string, error)
}

// Options 是导入的选项。
type Options struct {
	Version   string // 程序版本，写进备份包
	BaseURL   string // 旧站地址（比如 https://bbs.example.com）：帖子里指向它的链接改成新地址，附件链到它
	AllBoards bool   // 不公开的版块也导入
	Now       time.Time
	// 下面是写进论坛的文字，命令行按语言给。
	GuestName     string // 游客、匿名、找不到的用户发的帖子算在这个用户名下
	FallbackBoard string // 没有版块的主题放进这个版块
	Untitled      string // 没有标题的主题
	EmptyBody     string // 没有内容的楼层
	Attachment    string // 附件的占位文字（没给旧站地址、找不到附件时）
	// Progress 报告进度（第几步在做什么），可以为空。
	Progress func(step string, n int)
}

// Report 是导入的结果。
type Report struct {
	Users, Boards, Threads, Posts, Reactions int
	PrivateBoards                            []string // 没导入的不公开版块
	SkippedThreads                           int      // 在没导入的版块里、或者一层楼都没有的主题
	SkippedPosts                             int      // 所在主题没导入的楼层
	NoPassword                               int      // 密码导不过来的用户，要用找回密码设一个
	Renamed                                  []string // 用户名重复改了名的："原名 → 新名"
	OldLogin                                 int      // 原来登录名和显示的名字不一样的用户，以后要用显示的名字
	PlaceholderEmail                         int      // 没有邮箱或者邮箱重复、换成占位邮箱的用户
	Guest                                    string   // 游客帖子算在谁名下，没有游客帖子时为空
	Fallback                                 string   // 没有版块的主题放进了哪个版块，没有时为空
	Hidden                                   int      // 有回复可见内容的楼层
	HideBoards                               []string // 因为有这些内容，打开了"回复可见"的版块
}

// Index 是导入时查得到的对应关系：楼层在哪个主题第几楼、用户叫什么。转换正文时用。
type Index struct {
	Kind    string
	BaseURL *url.URL // 旧站地址，没有时为空

	posts   map[int]postRef
	users   map[int]string    // 用户 ID → 导入后的用户名
	byName  map[string]string // 小写 → 用户名（@ 提到）
	boards  map[int]string    // 旧版块 ID → slug
	threads map[int]bool
	opt     *Options
}

type postRef struct {
	thread, floor, author int
}

// Floor 返回原来 ID 为 postID 的楼层导入后在哪个主题第几楼。
func (x *Index) Floor(postID int) (thread, floor int, ok bool) {
	r, ok := x.posts[postID]
	return r.thread, r.floor, ok
}

// PostAuthor 返回原来 ID 为 postID 的楼层导入后的作者用户名。
func (x *Index) PostAuthor(postID int) (string, bool) {
	r, ok := x.posts[postID]
	if !ok {
		return "", false
	}
	return x.UserName(r.author)
}

// UserName 返回导入后的用户名。
func (x *Index) UserName(id int) (string, bool) {
	n, ok := x.users[id]
	return n, ok
}

// PostURL 是一层楼的新地址（第几页、锚点），找不到时为空。
func (x *Index) PostURL(postID int) string {
	r, ok := x.posts[postID]
	if !ok {
		return ""
	}
	return FloorURL(r.thread, r.floor)
}

// FloorURL 是主题第几楼的地址，和帖子页里的写法一样。
func FloorURL(thread, floor int) string {
	u := "/t/" + strconv.Itoa(thread)
	if p := forum.PageOfFloor(floor); p > 1 {
		u += "?page=" + strconv.Itoa(p)
	}
	return u + "#f" + strconv.Itoa(floor)
}

// Rewrite 把指向旧站的链接（绝对地址，或者旧站里的相对地址）改成新地址；不是的返回空字符串。
func (x *Index) Rewrite(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	if u.Host != "" {
		if x.BaseURL == nil || !strings.EqualFold(u.Host, x.BaseURL.Host) {
			return ""
		}
	} else if u.Scheme != "" {
		return ""
	}
	t, ok := ParseOld(x.Kind, u)
	if !ok {
		if u.Host == "" && x.BaseURL != nil && !strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "#") {
			// 旧站里的其他相对地址（附件、图片）：接到旧站地址后面。
			return x.OldURL(raw)
		}
		return ""
	}
	switch t.Kind {
	case "home":
		return "/"
	case "thread":
		if !x.threads[t.ID] {
			return ""
		}
		if t.Floor > 0 {
			return FloorURL(t.ID, t.Floor)
		}
		if t.Page > 1 {
			// 旧站每页的楼层数不一样，换算成大概的楼层：Discuz 默认每页 10 楼。
			return FloorURL(t.ID, (t.Page-1)*10+1)
		}
		return "/t/" + strconv.Itoa(t.ID)
	case "post":
		return x.PostURL(t.ID)
	case "board":
		if s, ok := x.boards[t.ID]; ok {
			return "/b/" + s
		}
	case "user":
		if n, ok := x.users[t.ID]; ok {
			return "/u/" + url.PathEscape(n)
		}
	}
	return ""
}

// OldURL 把旧站里的路径接成完整地址（附件用），没有旧站地址时为空。
func (x *Index) OldURL(p string) string {
	if x.BaseURL == nil || p == "" {
		return ""
	}
	ref, err := url.Parse(p)
	if err != nil {
		return ""
	}
	base := *x.BaseURL
	if !strings.HasSuffix(base.Path, "/") {
		base.Path += "/"
	}
	return base.ResolveReference(ref).String()
}

// Attachment 是附件的占位文字。
func (x *Index) Attachment() string { return x.opt.Attachment }

type threadInfo struct {
	Thread
	board     int // 导入后的版块 ID
	posts     int
	reactions int
	first     time.Time // 第一楼的时间
	last      time.Time // 最后一层没删的楼
	lastBy    int
	lastAny   time.Time // 最后一层楼（都删了时用）
	lastAnyBy int
}

type postMeta struct {
	id, thread, author int
	order              int64
	created            time.Time
	deleted            bool
}

// Write 从 src 读出数据，写成沉星的备份包。
func Write(ctx context.Context, src Source, opt Options, w io.Writer) (*Report, error) {
	if opt.Now.IsZero() {
		opt.Now = time.Now()
	}
	defaults(&opt)
	rep := &Report{}
	x := &Index{Kind: src.Kind(), posts: map[int]postRef{}, users: map[int]string{}, byName: map[string]string{},
		boards: map[int]string{}, threads: map[int]bool{}, opt: &opt}
	if opt.BaseURL != "" {
		u, err := url.Parse(strings.TrimRight(opt.BaseURL, "/"))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, say.Errorf("旧站地址 %q 不对，要写成 https://bbs.example.com 这样", opt.BaseURL)
		}
		x.BaseURL = u
	}
	progress := func(step string, n int) {
		if opt.Progress != nil {
			opt.Progress(step, n)
		}
	}

	// 1. 用户
	var users []*User
	keys := map[string]bool{}
	emails := map[string]bool{}
	maxUser := 0
	err := src.Users(ctx, func(u User) error {
		if u.ID <= 0 {
			return nil
		}
		maxUser = max(maxUser, u.ID)
		name := cleanName(u.Name)
		if name == "" {
			name = "user" + strconv.Itoa(u.ID)
		}
		orig := name
		for i := 1; keys[strings.ToLower(name)]; i++ {
			suffix := "-" + strconv.Itoa(u.ID)
			if i > 1 {
				suffix += "-" + strconv.Itoa(i)
			}
			name = truncBytes(orig, 80-len(suffix)) + suffix
		}
		if name != strings.TrimSpace(u.Name) {
			rep.Renamed = append(rep.Renamed, u.Name+" → "+name)
		}
		if u.Login != "" && !strings.EqualFold(u.Login, u.Name) {
			rep.OldLogin++
		}
		keys[strings.ToLower(name)] = true
		u.Name = name
		email := strings.ToLower(strings.TrimSpace(clean(u.Email)))
		if !validEmail(email) || emails[email] {
			email = x.Kind + "-" + strconv.Itoa(u.ID) + "@imported.invalid"
			rep.PlaceholderEmail++
		}
		emails[email] = true
		u.Email = email
		if u.Hash = strings.TrimSpace(u.Hash); u.Hash != "" && !auth.Supported(u.Hash) {
			u.Hash = ""
		}
		if u.Hash == "" {
			rep.NoPassword++
		}
		switch u.Role {
		case "admin", "moderator":
		default:
			u.Role = "member"
		}
		if u.Created.IsZero() {
			u.Created = opt.Now
		}
		users = append(users, &u)
		x.users[u.ID] = u.Name
		x.byName[strings.ToLower(u.Name)] = u.Name
		return nil
	})
	if err != nil {
		return nil, say.Errorf("读用户：%w", err)
	}
	slices.SortFunc(users, func(a, b *User) int { return cmp.Compare(a.ID, b.ID) })
	progress("users", len(users))

	// 2. 版块
	boards, err := src.Boards(ctx)
	if err != nil {
		return nil, say.Errorf("读版块：%w", err)
	}
	type boardRow struct {
		Board
		position, threads, section int
		hides                      bool // 里面有 [hide]：打开"回复可见"，不然导进来谁都看得到

		tags  forum.BoardTags
		tagID map[int]int // 旧论坛的标签编号 → 现在的
	}
	var sections []string // 按出现的顺序，ID 是位置加一
	var kept []*boardRow
	keptByID := map[int]*boardRow{}
	private := map[int]bool{}
	slugs := map[string]bool{}
	renamedSlugs := map[string]string{} // 原来的 slug（Flarum 标签）→ 现在的
	maxBoard := 0
	for i, b := range boards {
		maxBoard = max(maxBoard, b.ID)
		if b.Private && !opt.AllBoards {
			private[b.ID] = true
			rep.PrivateBoards = append(rep.PrivateBoards, b.Name)
			continue
		}
		if keptByID[b.ID] != nil {
			continue
		}
		slug := cleanSlug(b.Slug)
		if slug == "" || slugs[slug] || slug == "imported" {
			slug = "f" + strconv.Itoa(b.ID)
		}
		if b.Slug != "" && b.Slug != slug {
			renamedSlugs[b.Slug] = slug
		}
		slugs[slug] = true
		b.Slug = slug
		b.Name = truncBytes(cleanLine(b.Name), 120)
		if b.Name == "" {
			b.Name = slug
		}
		b.Description = truncBytes(cleanLine(b.Description), 600)
		r := &boardRow{Board: b, position: i + 1}
		if name := cleanLine(b.Section); name != "" {
			if utf8.RuneCountInString(name) > forum.MaxSectionName {
				name = string([]rune(name)[:forum.MaxSectionName])
			}
			if r.section = slices.Index(sections, name) + 1; r.section == 0 {
				sections = append(sections, name)
				r.section = len(sections)
			}
		}
		r.tags, r.tagID = boardTags(b.Tags)
		kept = append(kept, r)
		keptByID[b.ID] = r
		x.boards[b.ID] = slug
	}

	// 3. 主题
	threads := map[int]*threadInfo{}
	var fallback *boardRow
	err = src.Threads(ctx, func(t Thread) error {
		if t.ID <= 0 {
			return nil
		}
		if private[t.BoardID] {
			rep.SkippedThreads++
			return nil
		}
		ti := &threadInfo{Thread: t}
		if b := keptByID[t.BoardID]; b != nil {
			ti.board = b.ID
		} else {
			if fallback == nil {
				maxBoard++
				slug := "imported"
				for i := 2; slugs[slug]; i++ {
					slug = "imported-" + strconv.Itoa(i)
				}
				slugs[slug] = true
				fallback = &boardRow{Board: Board{ID: maxBoard, Slug: slug, Name: opt.FallbackBoard}, position: len(boards) + 1}
				rep.Fallback = opt.FallbackBoard
			}
			ti.board = fallback.ID
		}
		threads[t.ID] = ti
		return nil
	})
	if err != nil {
		return nil, say.Errorf("读主题：%w", err)
	}
	if fallback != nil {
		kept = append(kept, fallback)
		keptByID[fallback.ID] = fallback
	}

	// 4. 楼层第一遍：编楼层号，统计每个主题。
	var metas []postMeta
	err = src.Posts(ctx, false, func(p Post) error {
		if threads[p.ThreadID] == nil || p.ID <= 0 {
			rep.SkippedPosts++
			return nil
		}
		if p.Hide {
			keptByID[threads[p.ThreadID].board].hides = true
		}
		metas = append(metas, postMeta{id: p.ID, thread: p.ThreadID, author: p.AuthorID, order: p.Order, created: p.Created, deleted: p.Deleted})
		return nil
	})
	if err != nil {
		return nil, say.Errorf("读楼层：%w", err)
	}
	progress("scan", len(metas))
	slices.SortFunc(metas, func(a, b postMeta) int {
		return cmp.Or(cmp.Compare(a.thread, b.thread), cmp.Compare(a.order, b.order), cmp.Compare(a.id, b.id))
	})
	guest := 0
	authorOf := func(id int) int {
		if _, ok := x.users[id]; ok {
			return id
		}
		if guest == 0 {
			guest = maxUser + 1
		}
		return guest
	}
	for i, m := range metas {
		ti := threads[m.thread]
		ti.posts++
		a := authorOf(m.author)
		x.posts[m.id] = postRef{m.thread, ti.posts, a}
		metas[i].author = a
		if ti.posts == 1 {
			// 主题的作者就是第一楼的作者（匿名发的、作者删了号的都一样处理）。
			ti.first, ti.AuthorID = m.created, a
		}
		if !m.created.Before(ti.lastAny) {
			ti.lastAny, ti.lastAnyBy = m.created, a
		}
		if !m.deleted && !m.created.Before(ti.last) {
			ti.last, ti.lastBy = m.created, a
		}
	}
	metas = nil
	for id, ti := range threads {
		if ti.posts == 0 {
			delete(threads, id)
			rep.SkippedThreads++
			continue
		}
		x.threads[id] = true
	}

	// 5. 表态：去重，楼层和用户都在才要。
	type rkey struct {
		post, user int
		emoji      string
	}
	var reactions []Reaction
	seen := map[rkey]bool{}
	err = src.Reactions(ctx, func(r Reaction) error {
		ref, ok := x.posts[r.PostID]
		if _, uok := x.users[r.UserID]; !ok || !uok || r.Emoji == "" {
			return nil
		}
		k := rkey{r.PostID, r.UserID, r.Emoji}
		if seen[k] {
			return nil
		}
		seen[k] = true
		reactions = append(reactions, r)
		threads[ref.thread].reactions++
		return nil
	})
	if err != nil {
		return nil, say.Errorf("读表态：%w", err)
	}
	seen = nil

	if guest != 0 {
		name := cleanName(opt.GuestName)
		for i := 2; keys[strings.ToLower(name)]; i++ {
			name = cleanName(opt.GuestName) + "-" + strconv.Itoa(i)
		}
		email := "guest@imported.invalid"
		for i := 2; emails[email]; i++ {
			email = "guest-" + strconv.Itoa(i) + "@imported.invalid"
		}
		users = append(users, &User{ID: guest, Name: name, Email: email, Created: opt.Now, Role: "member"})
		x.users[guest] = name
		rep.Guest = name
	}
	for _, ti := range threads {
		if !ti.Deleted {
			keptByID[ti.board].threads++
		}
	}

	// 6. 写备份包。
	pw, err := backup.NewPackageWriter(w, x.Kind, opt.Version, []backup.Table{
		{Name: "users", Columns: []string{"id", "created_at", "updated_at", "username", "username_key", "email", "password_hash", "role", "ban_kind", "ban_until", "ban_at", "email_verified"}},
		{Name: "sections", Columns: []string{"id", "created_at", "updated_at", "name", "position"}},
		{Name: "boards", Columns: []string{"id", "created_at", "updated_at", "slug", "name", "description", "position", "section_id", "thread_count", "view_access", "tags", "reply_to_view"}},
		{Name: "threads", Columns: []string{"id", "created_at", "updated_at", "title", "board_id", "author_id", "reply_count", "reaction_count", "hot_score", "pinned", "locked", "last_post_at", "last_poster_id", "deleted_at", "featured_at", "tag"}},
		{Name: "thread_views", Columns: []string{"id", "thread_id", "views"}},
		{Name: "posts", Columns: []string{"id", "created_at", "updated_at", "thread_id", "author_id", "floor", "body", "body_html", "edited_at", "deleted_at"}},
		{Name: "reactions", Columns: []string{"id", "post_id", "user_id", "emoji", "created_at"}},
		{Name: "settings", Columns: []string{"id", "key", "value", "updated_at"}},
	})
	if err != nil {
		return nil, err
	}
	now := opt.Now
	for _, table := range pw.Tables() {
		if err := pw.Begin(table); err != nil {
			return nil, err
		}
		switch table {
		case "users":
			for _, u := range users {
				var banKind, banUntil, banAt, verified any
				if u.Ban == "mute" || u.Ban == "ban" {
					if u.BanUntil.IsZero() || u.BanUntil.After(now) {
						banKind, banAt = u.Ban, now
						if !u.BanUntil.IsZero() {
							banUntil = u.BanUntil
						}
					}
				}
				if u.Verified {
					verified = true
				}
				if err := pw.Row(u.ID, u.Created, u.Created, u.Name, strings.ToLower(u.Name), u.Email, u.Hash, u.Role, banKind, banUntil, banAt, verified); err != nil {
					return nil, err
				}
			}
			rep.Users = len(users)
		case "sections":
			for i, name := range sections {
				if err := pw.Row(i+1, now, now, name, (i+1)*10); err != nil {
					return nil, err
				}
			}
		case "boards":
			slices.SortFunc(kept, func(a, b *boardRow) int { return cmp.Compare(a.ID, b.ID) })
			for _, b := range kept {
				// 不公开的版块导进来还是不公开：只有版主看得到，管理员想放开再去后台改。要登录才能看的照旧。
				view := "all"
				switch {
				case b.Private:
					view = "staff"
				case b.Members:
					view = "members"
				}
				if err := pw.Row(b.ID, now, now, b.Slug, b.Name, b.Description, b.position, b.section, b.threads, view, b.tags.Encode(), b.hides); err != nil {
					return nil, err
				}
				if b.hides {
					rep.HideBoards = append(rep.HideBoards, b.Name)
				}
			}
			rep.Boards = len(kept)
		case "threads":
			ids := make([]int, 0, len(threads))
			for id := range threads {
				ids = append(ids, id)
			}
			slices.Sort(ids)
			for _, id := range ids {
				t := threads[id]
				created := t.Created
				if created.IsZero() {
					created = t.first
				}
				last, lastBy := t.last, t.lastBy
				if lastBy == 0 {
					last, lastBy = t.lastAny, t.lastAnyBy
				}
				if last.Before(created) {
					last = created
				}
				var deleted, featured any
				if t.Deleted {
					deleted = now
				}
				if t.Featured {
					featured = created
				}
				title := cleanLine(t.Title)
				if utf8.RuneCountInString(title) > 120 {
					title = string([]rune(title)[:120])
				}
				if title = truncBytes(title, 480); title == "" {
					title = opt.Untitled
				}
				replies := t.posts - 1
				hot := forum.HotScore(replies, t.reactions, created, now)
				if err := pw.Row(id, created, last, title, t.board, t.AuthorID, replies, t.reactions, hot, t.Pinned, t.Locked, last, lastBy, deleted, featured, keptByID[t.board].tagID[t.Tag]); err != nil {
					return nil, err
				}
			}
			rep.Threads = len(ids)
		case "thread_views":
			ids := make([]int, 0, len(threads))
			for id, t := range threads {
				if t.Views > 0 {
					ids = append(ids, id)
				}
			}
			slices.Sort(ids)
			for i, id := range ids {
				if err := pw.Row(i+1, id, threads[id].Views); err != nil {
					return nil, err
				}
			}
		case "posts":
			n, err := writePosts(ctx, src, x, pw, &opt, authorOf, rep, progress)
			if err != nil {
				return nil, err
			}
			rep.Posts = n
		case "reactions":
			slices.SortFunc(reactions, func(a, b Reaction) int {
				return cmp.Or(cmp.Compare(a.PostID, b.PostID), cmp.Compare(a.UserID, b.UserID), strings.Compare(a.Emoji, b.Emoji))
			})
			for i, r := range reactions {
				if r.Created.IsZero() {
					r.Created = now
				}
				if err := pw.Row(i+1, r.PostID, r.UserID, r.Emoji, r.Created); err != nil {
					return nil, err
				}
			}
			rep.Reactions = len(reactions)
		case "settings":
			// 记下是从哪个论坛导入的：访问旧地址的人跳到新地址。
			if err := pw.Row(1, SourceSetting, x.Kind, now); err != nil {
				return nil, err
			}
			// 改了 slug 的版块（比如中文的 Flarum 标签）：旧地址 /t/原slug 照样能跳过来。
			if len(renamedSlugs) > 0 {
				b, err := json.Marshal(renamedSlugs)
				if err != nil {
					return nil, err
				}
				if err := pw.Row(2, SlugsSetting, string(b), now); err != nil {
					return nil, err
				}
			}
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if _, err := pw.Close(); err != nil {
		return nil, err
	}
	return rep, nil
}

// SourceSetting 是设置表里记着导入来源的键。
const SourceSetting = "import.source"

// SlugsSetting 记着改了 slug 的版块：原来的 slug → 现在的（JSON）。
const SlugsSetting = "import.slugs"

// writePosts 第二遍读楼层：转换、渲染正文（几个协程一起），按 ID 顺序写进去。
func writePosts(ctx context.Context, src Source, x *Index, pw *backup.PackageWriter, opt *Options, authorOf func(int) int, rep *Report, progress func(string, int)) (int, error) {
	const batch = 256
	workers := max(1, min(runtime.NumCPU(), 8))
	var buf []Post
	written := 0
	flush := func() error {
		type out struct {
			body, html string
			err        error
		}
		res := make([]out, len(buf))
		var wg sync.WaitGroup
		next := make(chan int)
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range next {
					body, html, err := convert(ctx, src, x, opt, buf[i])
					res[i] = out{body, html, err}
				}
			}()
		}
		for i := range buf {
			next <- i
		}
		close(next)
		wg.Wait()
		for i, p := range buf {
			if res[i].err != nil {
				return say.Errorf("转换楼层 %d：%w", p.ID, res[i].err)
			}
			if markdown.HasReplyOnly(res[i].html) {
				rep.Hidden++
			}
			ref := x.posts[p.ID]
			var edited, deleted any
			if !p.Edited.IsZero() && p.Edited.After(p.Created) {
				edited = p.Edited
			}
			if p.Deleted {
				deleted = opt.Now
			}
			updated := p.Created
			if e, ok := edited.(time.Time); ok {
				updated = e
			}
			if err := pw.Row(p.ID, p.Created, updated, ref.thread, authorOf(p.AuthorID), ref.floor, res[i].body, res[i].html, edited, deleted); err != nil {
				return err
			}
			written++
		}
		progress("posts", written)
		buf = buf[:0]
		return ctx.Err()
	}
	last := 0
	err := src.Posts(ctx, true, func(p Post) error {
		if _, ok := x.posts[p.ID]; !ok {
			return nil
		}
		if p.ID <= last {
			return say.New("楼层没有按 ID 从小到大排")
		}
		last = p.ID
		if p.Created.IsZero() {
			p.Created = opt.Now
		}
		buf = append(buf, p)
		if len(buf) == batch {
			return flush()
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if len(buf) > 0 {
		if err := flush(); err != nil {
			return 0, err
		}
	}
	return written, nil
}

func convert(ctx context.Context, src Source, x *Index, opt *Options, p Post) (string, string, error) {
	md, err := src.Markdown(ctx, p, x)
	if err != nil {
		return "", "", err
	}
	md = strings.TrimSpace(clean(md))
	if md == "" {
		md = opt.EmptyBody
	}
	html, _, err := markdown.RenderWith(md, markdown.Options{Names: x.byName})
	return md, html, err
}

func defaults(o *Options) {
	if o.GuestName == "" {
		o.GuestName = say.T("游客")
	}
	if o.FallbackBoard == "" {
		o.FallbackBoard = say.T("旧帖")
	}
	if o.Untitled == "" {
		o.Untitled = say.T("无标题")
	}
	if o.EmptyBody == "" {
		o.EmptyBody = say.T("（没有内容）")
	}
	if o.Attachment == "" {
		o.Attachment = say.T("附件")
	}
}

// clean 去掉数据库里可能有的坏字节和 NUL（PostgreSQL 存不进 NUL）。
func clean(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "")
}

var spaceRe = regexp.MustCompile(`\s+`)

// cleanLine 是一行文字：换行、连续空白压成一个空格。
func cleanLine(s string) string {
	return strings.TrimSpace(spaceRe.ReplaceAllString(clean(s), " "))
}

// boardTags 把旧论坛的标签换成版块标签：重名的并成一个，名字太长的截短，多出来的不要（那些主题就没有标签）。
func boardTags(old []Tag) (forum.BoardTags, map[int]int) {
	var ts forum.BoardTags
	ids := map[int]int{}
	for _, t := range old {
		name := cleanLine(t.Name)
		if r := []rune(name); len(r) > forum.MaxTagName {
			name = strings.TrimSpace(string(r[:forum.MaxTagName]))
		}
		if name == "" || t.ID == 0 {
			continue
		}
		tag, ok := ts.Named(name)
		if !ok {
			if len(ts.List) == forum.MaxBoardTags {
				continue
			}
			tag = forum.BoardTag{ID: len(ts.List) + 1, Name: name}
			ts.List = append(ts.List, tag)
			ts.Next = tag.ID + 1
		}
		ids[t.ID] = tag.ID
	}
	return ts, ids
}

// cleanName 整理用户名：一行，最多 80 字节。
func cleanName(s string) string { return strings.TrimSpace(truncBytes(cleanLine(s), 80)) }

var slugBad = regexp.MustCompile(`[^a-z0-9-]+`)

func cleanSlug(s string) string {
	s = strings.Trim(slugBad.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 40 {
		s = strings.TrimRight(s[:40], "-")
	}
	return s
}

// truncBytes 截到最多 n 字节，不切断字符。
func truncBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

var emailRe = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)

func validEmail(s string) bool { return len(s) <= 254 && emailRe.MatchString(s) }
