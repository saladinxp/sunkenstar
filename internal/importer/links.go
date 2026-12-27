package importer

import (
	"context"
	"encoding/json"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/setting"
	"sunkenstar/internal/ent/thread"
)

// 旧论坛的地址。导入时把帖子里指向旧站的链接改成新地址；导入以后，访问旧地址的人 301 到新地址
// （搜索引擎收录的、别处贴出去的链接都还能用）。帖子、用户、版块都保留了原来的 ID，所以只要认出地址的样子。

// Target 是旧地址指向的东西。
type Target struct {
	Kind  string // thread、post、board、user、home
	ID    int    // 主题、楼层（帖子）、版块、用户的 ID
	Page  int    // 旧站的页码（Discuz 主题），0 是不知道
	Floor int    // 旧站的第几楼（phpBB 的 start+1、Flarum 的 /d/1/5），0 是不知道
	Name  string // 用户名（Flarum 的 /u/名字）或者标签 slug（Flarum 的 /t/slug）
}

var (
	dzThreadHTML  = regexp.MustCompile(`^thread-(\d+)-(\d+)-\d+\.html$`)
	dzForumHTML   = regexp.MustCompile(`^forum-(\d+)-\d+\.html$`)
	dzSpaceHTML   = regexp.MustCompile(`^space-uid-(\d+)\.html$`)
	dzArchiver    = regexp.MustCompile(`^(tid|fid)-(\d+)(?:-\d+)?\.html$`)
	flarumDiscuss = regexp.MustCompile(`^/d/(\d+)(?:-[^/]*)?(?:/(\d+))?/?$`)
	flarumTag     = regexp.MustCompile(`^/t/([^/]+)/?$`)
	flarumUser    = regexp.MustCompile(`^/u/([^/]+)/?$`)
)

// ParseOld 认出旧论坛的地址（只看路径和参数，不看域名）。kind 是 discuz、phpbb、flarum。
func ParseOld(kind string, u *url.URL) (Target, bool) {
	q := u.Query()
	num := func(k string) int {
		n, err := strconv.Atoi(strings.TrimSpace(q.Get(k)))
		if err != nil || n <= 0 {
			return 0
		}
		return n
	}
	base := path.Base(u.Path)
	switch kind {
	case "discuz":
		// 论坛可能装在子目录里（/bbs/forum.php），所以只看文件名。
		if m := dzThreadHTML.FindStringSubmatch(base); m != nil {
			return Target{Kind: "thread", ID: atoi(m[1]), Page: atoi(m[2])}, true
		}
		if m := dzForumHTML.FindStringSubmatch(base); m != nil {
			return Target{Kind: "board", ID: atoi(m[1])}, true
		}
		if m := dzSpaceHTML.FindStringSubmatch(base); m != nil {
			return Target{Kind: "user", ID: atoi(m[1])}, true
		}
		if strings.Contains(u.Path, "/archiver/") || base == "archiver" {
			// archiver/tid-1.html，也有 archiver/?tid-1.html 这种写法
			s := base
			if u.RawQuery != "" {
				s = u.RawQuery
			}
			if m := dzArchiver.FindStringSubmatch(s); m != nil {
				if m[1] == "tid" {
					return Target{Kind: "thread", ID: atoi(m[2])}, true
				}
				return Target{Kind: "board", ID: atoi(m[2])}, true
			}
			return Target{Kind: "home"}, true
		}
		switch base {
		case "forum.php":
			switch q.Get("mod") {
			case "viewthread":
				if id := num("tid"); id > 0 {
					return Target{Kind: "thread", ID: id, Page: num("page")}, true
				}
			case "redirect":
				if id := num("pid"); id > 0 && q.Get("goto") == "findpost" {
					return Target{Kind: "post", ID: id}, true
				}
				if id := num("tid"); id > 0 {
					return Target{Kind: "thread", ID: id}, true
				}
				if id := num("ptid"); id > 0 {
					return Target{Kind: "thread", ID: id}, true
				}
			case "forumdisplay":
				if id := num("fid"); id > 0 {
					return Target{Kind: "board", ID: id}, true
				}
			case "", "index":
				return Target{Kind: "home"}, true
			}
		case "viewthread.php": // Discuz 7
			if id := num("tid"); id > 0 {
				return Target{Kind: "thread", ID: id, Page: num("page")}, true
			}
		case "forumdisplay.php":
			if id := num("fid"); id > 0 {
				return Target{Kind: "board", ID: id}, true
			}
		case "redirect.php":
			if id := num("pid"); id > 0 {
				return Target{Kind: "post", ID: id}, true
			}
			if id := num("tid"); id > 0 {
				return Target{Kind: "thread", ID: id}, true
			}
		case "home.php", "space.php":
			if id := num("uid"); id > 0 && (base == "space.php" || q.Get("mod") == "space") {
				return Target{Kind: "user", ID: id}, true
			}
		case "index.php", "portal.php":
			return Target{Kind: "home"}, true
		}
	case "phpbb":
		switch base {
		case "viewtopic.php":
			if id := num("p"); id > 0 {
				return Target{Kind: "post", ID: id}, true
			}
			if id := num("t"); id > 0 {
				t := Target{Kind: "thread", ID: id}
				if s, err := strconv.Atoi(q.Get("start")); err == nil && s > 0 {
					t.Floor = s + 1
				}
				return t, true
			}
		case "viewforum.php":
			if id := num("f"); id > 0 {
				return Target{Kind: "board", ID: id}, true
			}
		case "memberlist.php":
			if id := num("u"); id > 0 && q.Get("mode") == "viewprofile" {
				return Target{Kind: "user", ID: id}, true
			}
		case "index.php":
			return Target{Kind: "home"}, true
		}
	case "flarum":
		if m := flarumDiscuss.FindStringSubmatch(u.Path); m != nil {
			t := Target{Kind: "thread", ID: atoi(m[1])}
			if m[2] != "" {
				t.Floor = atoi(m[2])
			}
			return t, true
		}
		if m := flarumTag.FindStringSubmatch(u.Path); m != nil {
			if _, err := strconv.Atoi(m[1]); err != nil { // /t/数字 是沉星自己的主题
				return Target{Kind: "board", Name: m[1]}, true
			}
		}
		if m := flarumUser.FindStringSubmatch(u.Path); m != nil {
			return Target{Kind: "user", Name: m[1]}, true
		}
		if u.Path == "/tags" || u.Path == "/all" {
			return Target{Kind: "home"}, true
		}
	}
	return Target{}, false
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// Resolve 把访问旧论坛地址的请求换成新地址（导入以后用）：kind 是导入来源，slugs 是 SlugsSetting 的值。
// 认不出、或者指向的东西不在了，返回空字符串（照常 404）。
func Resolve(ctx context.Context, c *ent.Client, kind, slugs string, u *url.URL) string {
	t, ok := ParseOld(kind, u)
	if !ok {
		return ""
	}
	switch t.Kind {
	case "home":
		return "/"
	case "thread":
		th, err := c.Thread.Query().Where(thread.ID(t.ID)).Select(thread.FieldReplyCount).Only(ctx)
		if err != nil {
			return ""
		}
		floor := t.Floor
		if floor == 0 && t.Page > 1 {
			floor = (t.Page-1)*10 + 1 // Discuz 默认每页 10 楼
		}
		if floor > 1 {
			return FloorURL(t.ID, min(floor, th.ReplyCount+1))
		}
		return "/t/" + strconv.Itoa(t.ID)
	case "post":
		p, err := c.Post.Query().Where(post.ID(t.ID)).Select(post.FieldThreadID, post.FieldFloor).Only(ctx)
		if err != nil {
			return ""
		}
		return FloorURL(p.ThreadID, p.Floor)
	case "board":
		slug, is := "", board.ID(t.ID)
		if t.Name != "" {
			slug = t.Name
			var m map[string]string
			if json.Unmarshal([]byte(slugs), &m) == nil && m[slug] != "" {
				slug = m[slug]
			}
			slug = strings.ToLower(slug)
			is = board.Slug(slug)
		}
		b, err := c.Board.Query().Where(is).Select(board.FieldSlug).Only(ctx)
		if ent.IsNotFound(err) { // 站长删掉了，看看转到了哪里
			b, err = c.Board.Query().Where(board.ID(goneTo(ctx, c, slug, t.ID))).Select(board.FieldSlug).Only(ctx)
		}
		if err != nil {
			return ""
		}
		return "/b/" + b.Slug
	case "user":
		if t.Name != "" {
			return "" // Flarum 的 /u/名字 和沉星一样，到这里说明没这个人
		}
		u, err := c.User.Get(ctx, t.ID)
		if err != nil {
			return ""
		}
		return "/u/" + url.PathEscape(u.Username)
	}
	return ""
}

// goneSetting 存着站长删掉的版块转到了哪里，和 forum 包的 goneKey 一样（见 forum/boardgone.go）。
const goneSetting = "boards.gone"

// goneTo 是删掉的版块（按 slug，没有 slug 时按编号）转去的版块，没有是 0。
func goneTo(ctx context.Context, c *ent.Client, slug string, id int) int {
	row, err := c.Setting.Query().Where(setting.Key(goneSetting)).Only(ctx)
	if err != nil {
		return 0
	}
	var gs []struct {
		Slug   string
		ID, To int
	}
	_ = json.Unmarshal([]byte(row.Value), &gs)
	for _, g := range gs {
		if slug != "" && g.Slug == slug || slug == "" && g.ID == id {
			return g.To
		}
	}
	return 0
}
