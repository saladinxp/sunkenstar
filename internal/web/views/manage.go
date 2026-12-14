package views

import (
	"net/url"
	"strconv"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// Managed 是批量处理以后的结果：做成了几个，跳过了几个；Err 是没做成的原因（文案键）。
type Managed struct {
	Did           bool
	Done, Skipped int
	Err           string
}

// UsersAdminData 是后台的用户管理。
type UsersAdminData struct {
	Rows   []forum.UserRow
	Total  int
	Filter forum.UserFilter
	Result Managed
	Me     *ent.User

	// 添加用户
	Name, Email string
	Errors      map[string]string
	Added, Link string // 刚添加的人，和让他自己设密码的链接（只显示这一次）
}

func (d UsersAdminData) pages() int {
	return max((d.Total+forum.ManagePerPage-1)/forum.ManagePerPage, 1)
}

// url 是同样的筛选、第 page 页的地址。
func (d UsersAdminData) url(page int) string {
	q := url.Values{}
	put(q, "q", d.Filter.Query)
	if d.Filter.Kind != "all" {
		put(q, "kind", d.Filter.Kind)
	}
	if d.Filter.Sort != "new" {
		put(q, "sort", d.Filter.Sort)
	}
	return withPage("/admin/users", q, page)
}

func (d UsersAdminData) prevURL() string {
	if d.Filter.Page > 1 {
		return d.url(d.Filter.Page - 1)
	}
	return ""
}

func (d UsersAdminData) nextURL() string {
	if d.Filter.Page < d.pages() {
		return d.url(d.Filter.Page + 1)
	}
	return ""
}

// 批量处理不了自己、别的管理员和注销了的人，不给勾。
func (d UsersAdminData) canPick(u *ent.User) bool {
	return u.ID != d.Me.ID && u.Role != user.RoleAdmin && !forum.IsDeleted(u)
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

// actions 是这个标签里能做的事。
func (d PostsAdminData) actions() []string {
	switch {
	case d.Filter.Deleted:
		return []string{"restore"}
	case d.Filter.Replies:
		return []string{"delete"}
	}
	return []string{"delete", "move", "lock", "unlock"}
}

// gone 是回收站里的一条：什么时候、谁删的（nil 是 AI 先藏起来、还没人处理的）。
type gone struct {
	At     time.Time
	By     *ent.User
	Self   bool // 作者自己删的
	Hidden bool // AI 藏起来的
}

func (d PostsAdminData) gone(at *time.Time, by *int, author int) *gone {
	if at == nil {
		return nil
	}
	g := &gone{At: *at, Hidden: by == nil}
	if by != nil {
		g.Self, g.By = *by == author, d.By[*by]
	}
	return g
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
