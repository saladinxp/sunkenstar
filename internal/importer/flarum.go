package importer

import (
	"context"
	"database/sql"
	"strconv"
	"strings"

	"sunkenstar/internal/say"
)

// Flarum 是 Flarum 1.x 的数据库。
// 主标签（和它们的子标签）当版块；帖子存的是 s9e 的 XML，原文是 Markdown（装了 BBCode 扩展时也有 BBCode）。
// 私信讨论（FoF Byobu）不导入。
type Flarum struct {
	DB     *sql.DB
	Prefix string // 表名前缀，一般没有

	discCols, postCols map[string]bool
	tags               map[int]int // 讨论 → 版块（标签）
}

// NewFlarum 检查库里的表。prefix 为空时自己找。
func NewFlarum(ctx context.Context, db *sql.DB, prefix string) (*Flarum, error) {
	if prefix == "" {
		p, err := DetectPrefix(ctx, db, "discussions", "posts", "users")
		if err != nil {
			return nil, err
		}
		prefix = p
	}
	all, err := tables(ctx, db)
	if err != nil {
		return nil, err
	}
	for _, t := range []string{"users", "discussions", "posts"} {
		if !all[prefix+t] {
			return nil, say.Errorf("库里没有 %s%s 这张表，不像是 Flarum 的库", prefix, t)
		}
	}
	f := &Flarum{DB: db, Prefix: prefix}
	if f.discCols, err = columns(ctx, db, prefix+"discussions"); err != nil {
		return nil, err
	}
	if f.postCols, err = columns(ctx, db, prefix+"posts"); err != nil {
		return nil, err
	}
	if !f.postCols["number"] || !f.postCols["content"] {
		return nil, say.Errorf("%sposts 表的列不对，只支持 Flarum 1.x", prefix)
	}
	return f, nil
}

func (f *Flarum) Kind() string         { return "flarum" }
func (f *Flarum) t(name string) string { return quote(f.Prefix + name) }
func (f *Flarum) has(ctx context.Context, name string) bool {
	all, err := tables(ctx, f.DB)
	return err == nil && all[f.Prefix+name]
}

func (f *Flarum) Users(ctx context.Context, fn func(User) error) error {
	roles := map[int]string{}
	if f.has(ctx, "group_user") {
		// 组 1 是管理员，组 4 是版主。
		err := each(ctx, f.DB, "SELECT user_id, group_id FROM "+f.t("group_user")+" WHERE group_id IN (1, 4)", func(r *sql.Rows) error {
			var id, g int
			if err := r.Scan(&id, &g); err != nil {
				return err
			}
			if g == 1 {
				roles[id] = "admin"
			} else if roles[id] == "" {
				roles[id] = "moderator"
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	cols, err := columns(ctx, f.DB, f.Prefix+"users")
	if err != nil {
		return err
	}
	suspended := "NULL"
	if cols["suspended_until"] {
		suspended = "suspended_until"
	}
	return each(ctx, f.DB, "SELECT id, username, email, is_email_confirmed, password, joined_at, "+suspended+" FROM "+f.t("users")+" ORDER BY id", func(r *sql.Rows) error {
		var u User
		var confirmed bool
		var joined, until sql.NullTime
		if err := r.Scan(&u.ID, &u.Name, &u.Email, &confirmed, &u.Hash, &joined, &until); err != nil {
			return err
		}
		u.Verified = confirmed
		u.Created = nullTime(joined)
		u.Role = roles[u.ID]
		if until.Valid {
			u.Ban, u.BanUntil = "ban", nullTime(until)
		}
		return fn(u)
	})
}

func (f *Flarum) Boards(ctx context.Context) ([]Board, error) {
	tags, err := f.boardTags(ctx)
	if err != nil {
		return nil, err
	}
	var out []Board
	for _, t := range tags {
		out = append(out, t.Board)
	}
	return out, nil
}

// tagBoard 是一个当成版块的标签。
type tagBoard struct {
	Board
	parent int // 上级标签，没有时是 0
}

// boardTags 是当成版块的标签：主标签按顺序，子标签跟在主标签后面。
// 次要标签（没有顺序的）一般不要；不公开的例外，也列出来（排在最后）：
// 站长常用它把某个讨论藏起来，不管的话，那个讨论会跟着主标签进公开的版块。
func (f *Flarum) boardTags(ctx context.Context) ([]tagBoard, error) {
	if !f.has(ctx, "tags") {
		return nil, nil
	}
	var all []tagBoard
	restricted, ordered := map[int]bool{}, map[int]bool{}
	err := each(ctx, f.DB, "SELECT id, name, slug, COALESCE(description, ''), position IS NOT NULL, COALESCE(parent_id, 0), is_restricted FROM "+f.t("tags")+
		" ORDER BY position IS NULL, position, id", func(r *sql.Rows) error {
		var t tagBoard
		var pos bool
		if err := r.Scan(&t.ID, &t.Name, &t.Slug, &t.Description, &pos, &t.parent, &t.Private); err != nil {
			return err
		}
		restricted[t.ID], ordered[t.ID] = t.Private, pos
		all = append(all, t)
		return nil
	})
	if err != nil {
		return nil, err
	}
	var tags []tagBoard
	for _, t := range all {
		t.Private = t.Private || restricted[t.parent]
		if ordered[t.ID] || t.Private {
			tags = append(tags, t)
		}
	}
	var out []tagBoard
	added := map[int]bool{}
	add := func(t tagBoard) {
		if !added[t.ID] {
			added[t.ID] = true
			out = append(out, t)
		}
	}
	for _, p := range tags {
		if p.parent != 0 {
			continue
		}
		add(p)
		for _, c := range tags {
			if c.parent == p.ID {
				add(c)
			}
		}
	}
	for _, t := range tags { // 上级没有了、或者上级不当版块的
		add(t)
	}
	return out, nil
}

// discussionTags 找出每个讨论放进哪个版块：有不公开的标签就用它（在 Flarum 里，有一个标签不许看，整个讨论就看不到），
// 不然有子标签用子标签，再不然用排在最前面的主标签。
func (f *Flarum) discussionTags(ctx context.Context) (map[int]int, error) {
	if f.tags != nil {
		return f.tags, nil
	}
	out := map[int]int{}
	if !f.has(ctx, "discussion_tag") || !f.has(ctx, "tags") {
		f.tags = out
		return out, nil
	}
	tags, err := f.boardTags(ctx)
	if err != nil {
		return nil, err
	}
	rank := map[int]int{} // 越大越优先
	for i, t := range tags {
		n := len(tags) - i
		if t.parent != 0 {
			n += len(tags)
		}
		if t.Private {
			n += 2 * len(tags)
		}
		rank[t.ID] = n
	}
	err = each(ctx, f.DB, "SELECT discussion_id, tag_id FROM "+f.t("discussion_tag"), func(r *sql.Rows) error {
		var d, t int
		if err := r.Scan(&d, &t); err != nil {
			return err
		}
		if rank[t] > rank[out[d]] {
			out[d] = t
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	f.tags = out
	return out, nil
}

func (f *Flarum) Threads(ctx context.Context, fn func(Thread) error) error {
	tags, err := f.discussionTags(ctx)
	if err != nil {
		return err
	}
	col := func(name, def string) string {
		if f.discCols[name] {
			return name
		}
		return def
	}
	query := "SELECT id, title, COALESCE(user_id, 0), created_at, " + col("is_sticky", "0") + ", " + col("is_locked", "0") + ", hidden_at, " +
		col("is_private", "0") + ", " + col("is_approved", "1") + " FROM " + f.t("discussions") + " ORDER BY id"
	return each(ctx, f.DB, query, func(r *sql.Rows) error {
		var t Thread
		var created, hidden sql.NullTime
		var private, approved bool
		if err := r.Scan(&t.ID, &t.Title, &t.AuthorID, &created, &t.Pinned, &t.Locked, &hidden, &private, &approved); err != nil {
			return err
		}
		if private {
			return nil // 私信讨论
		}
		t.Created = nullTime(created)
		t.Deleted = hidden.Valid || !approved
		t.BoardID = tags[t.ID]
		return fn(t)
	})
}

func (f *Flarum) Posts(ctx context.Context, body bool, fn func(Post) error) error {
	content := hideCol("content")
	if body {
		content = "COALESCE(content, '')"
	}
	approved := "1"
	if f.postCols["is_approved"] {
		approved = "is_approved"
	}
	private := "0"
	if f.postCols["is_private"] {
		private = "is_private"
	}
	return each(ctx, f.DB, "SELECT id, discussion_id, number, created_at, COALESCE(user_id, 0), edited_at, hidden_at, "+approved+", "+private+", "+content+
		" FROM "+f.t("posts")+" WHERE type = 'comment' ORDER BY id", func(r *sql.Rows) error {
		var p Post
		var number sql.NullInt64
		var created, edited, hidden sql.NullTime
		var ok, private bool
		if err := r.Scan(&p.ID, &p.ThreadID, &number, &created, &p.AuthorID, &edited, &hidden, &ok, &private, &p.Body); err != nil {
			return err
		}
		if private {
			return nil
		}
		if !body {
			p.Hide, p.Body = p.Body == "1", ""
		}
		p.Order = number.Int64
		p.Created, p.Edited = nullTime(created), nullTime(edited)
		p.Deleted = hidden.Valid || !ok
		return fn(p)
	})
}

func (f *Flarum) Reactions(ctx context.Context, fn func(Reaction) error) error {
	if !f.has(ctx, "post_likes") {
		return nil
	}
	cols, err := columns(ctx, f.DB, f.Prefix+"post_likes")
	if err != nil {
		return err
	}
	created := "NULL"
	if cols["created_at"] {
		created = "created_at"
	}
	return each(ctx, f.DB, "SELECT post_id, user_id, "+created+" FROM "+f.t("post_likes"), func(r *sql.Rows) error {
		var x Reaction
		var at sql.NullTime
		if err := r.Scan(&x.PostID, &x.UserID, &at); err != nil {
			return err
		}
		x.Emoji, x.Created = "👍", nullTime(at)
		return fn(x)
	})
}

func (f *Flarum) Markdown(ctx context.Context, p Post, x *Index) (string, error) {
	src := p.Body
	if IsXML(src) {
		// @ 提到：原文里是 @"显示名"#123，换成导入后的用户名；回复某层的再链到那一层。
		src = Unparse(src, func(e Element) (string, bool) {
			id, _ := strconv.Atoi(e.Attrs["id"])
			switch e.Name {
			case "USERMENTION":
				if name, ok := x.UserName(id); ok {
					return mention(name), true
				}
			case "POSTMENTION":
				name, ok := x.PostAuthor(id)
				if !ok {
					break
				}
				_, floor, _ := x.Floor(id)
				return mention(name) + " [#" + strconv.Itoa(floor) + "](" + x.PostURL(id) + ")", true
			case "URL":
				// 指向旧站讨论的链接（Markdown 写法或者自动链接）：换成新地址。
				old := e.Attrs["url"]
				to := x.Rewrite(old)
				if to == "" || !strings.Contains(e.Text, old) {
					return "", false
				}
				if e.Text == old {
					return "[" + old + "](" + to + ")", true
				}
				return strings.ReplaceAll(e.Text, old, to), true
			}
			if d := e.Attrs["displayname"]; d != "" {
				return "@" + d, true
			}
			return "", false
		}, "USERMENTION", "POSTMENTION", "URL")
	}
	c := &Converter{
		Markdown: true,
		Link:     x.Rewrite,
		Attach: func(name, attr, text string) string {
			return "\\[" + x.Attachment() + "：" + escapeText(strings.TrimSpace(text), false) + "\\]"
		},
		Quote: func(a map[string]string) string { return quoteHead(x, a) },
	}
	return c.ToMarkdown(src), nil
}

// mention 是 @用户名；用户名里有空格时 @ 不到，写成粗体。
func mention(name string) string {
	if strings.ContainsAny(name, " \t") {
		return "**" + strings.NewReplacer("*", "", "_", "").Replace(name) + "**"
	}
	return "@" + name
}
