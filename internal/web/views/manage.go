package views

import (
	"context"
	"net/url"
	"strconv"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// Managed 是批量处理以后的结果：做成了几个，跳过了几个；Err 是没做成的原因（文案键）。
type Managed struct {
	Did           bool
	Done, Skipped int
	Removed       bool // 做的是删账号
	Purged        bool // 做的是彻底删除
	Err           string
}

// PostsAdminData 是后台的帖子管理：四个标签，主题、回复和各自的回收站。
type PostsAdminData struct {
	Threads  []*ent.Thread
	Posts    []*ent.Post
	By       map[int]*ent.User // 删帖的人
	Boards   []*ent.Board
	Sections []*ent.Section
	Filter   forum.PostFilter
	From, To string // 日期框里的值
	More     bool
	Result   Managed

	// 回收站里才有：每个主题、每层楼有几张图，能不能彻底删除，还有几个文件没删掉
	Pics     map[int]int
	CanPurge bool
	Left     int
}

// PostsTab 是筛选对应的标签。
func PostsTab(f forum.PostFilter) string {
	switch {
	case f.Replies && f.Deleted:
		return "replies_bin"
	case f.Replies:
		return "replies"
	case f.Deleted:
		return "bin"
	}
	return "threads"
}

// PostsTabs 是帖子管理的四个标签。
var PostsTabs = []string{"threads", "replies", "bin", "replies_bin"}

func (d PostsAdminData) url(tab string, page int) string {
	q := url.Values{}
	if tab != "threads" {
		q.Set("tab", tab)
	}
	put(q, "q", d.Filter.Query)
	put(q, "author", d.Filter.Author)
	if d.Filter.Board > 0 {
		q.Set("board", strconv.Itoa(d.Filter.Board))
	}
	put(q, "from", d.From)
	put(q, "to", d.To)
	return withPage("/admin/posts", q, page)
}

func (d PostsAdminData) prevURL() string {
	if d.Filter.Page > 1 {
		return d.url(PostsTab(d.Filter), d.Filter.Page-1)
	}
	return ""
}

func (d PostsAdminData) nextURL() string {
	if d.More {
		return d.url(PostsTab(d.Filter), d.Filter.Page+1)
	}
	return ""
}

func (d PostsAdminData) empty() bool { return len(d.Threads)+len(d.Posts) == 0 }

func (d PostsAdminData) groups() []boardGroup { return boardGroups(d.Boards, d.Sections) }

// actions 是这个标签里能做的事，回收站里的另外写。
func (d PostsAdminData) actions() []string {
	if d.Filter.Replies {
		return []string{"delete"}
	}
	return []string{"delete", "move", "lock", "unlock"}
}

// gone 是回收站里的一条：什么时候、谁删的（nil 是 AI 先藏起来、还没人处理的）。
type gone struct {
	At     time.Time
	By     *ent.User
	Self   bool // 作者自己删的
	Hidden bool // 先藏起来的
}

func (d PostsAdminData) gone(at *time.Time, by *int, author int) *gone {
	return goneOf(d.By, at, by, author)
}

func goneOf(users map[int]*ent.User, at *time.Time, by *int, author int) *gone {
	if at == nil {
		return nil
	}
	g := &gone{At: *at, Hidden: by == nil}
	if by != nil {
		g.Self, g.By = *by == author, users[*by]
	}
	return g
}

// text 是"阿猫 3 天前删掉的"。
func (g *gone) text(ctx context.Context) string {
	when := i18n.RelTime(ctx, g.At)
	switch {
	case g.Hidden:
		return i18n.T(ctx, "posts.gone_ai", when)
	case g.Self:
		return i18n.T(ctx, "posts.gone_self", when)
	case g.By != nil:
		return i18n.T(ctx, "posts.gone_by", g.By.Username, when)
	}
	return i18n.T(ctx, "posts.gone", when)
}

func put(q url.Values, key, value string) {
	if value != "" {
		q.Set(key, value)
	}
}

func withPage(path string, q url.Values, page int) string {
	if page > 1 {
		q.Set("page", strconv.Itoa(page))
	}
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}

// authorPostsURL 是帖子管理里只看这个人的。
func authorPostsURL(name string) string { return "/admin/posts?author=" + url.QueryEscape(name) }
