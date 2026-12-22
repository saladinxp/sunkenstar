package importer

import (
	"context"
	"database/sql"
	"html"
	"regexp"
	"strconv"
	"strings"

	"sunkenstar/internal/say"
)

// PhpBB 是 phpBB 3.0 到 3.3 的数据库。
// 3.2 以后帖子存的是 s9e 的 XML，3.0、3.1 存的是带 bbcode_uid 的 BBCode 和一些 HTML 注释。
type PhpBB struct {
	DB     *sql.DB
	Prefix string // 表名前缀，一般是 phpbb_

	visibility bool // 3.1 以后用 topic_visibility/post_visibility，3.0 用 topic_approved/post_approved
}

// NewPhpBB 检查库里的表。prefix 为空时自己找。
func NewPhpBB(ctx context.Context, db *sql.DB, prefix string) (*PhpBB, error) {
	if prefix == "" {
		p, err := DetectPrefix(ctx, db, "topics", "posts", "users", "forums")
		if err != nil {
			return nil, err
		}
		prefix = p
	}
	all, err := tables(ctx, db)
	if err != nil {
		return nil, err
	}
	for _, t := range []string{"users", "forums", "topics", "posts"} {
		if !all[prefix+t] {
			return nil, say.Errorf("库里没有 %s%s 这张表，不像是 phpBB 的库", prefix, t)
		}
	}
	cols, err := columns(ctx, db, prefix+"posts")
	if err != nil {
		return nil, err
	}
	if !cols["bbcode_uid"] {
		return nil, say.Errorf("%sposts 表没有 bbcode_uid 列，不像是 phpBB 3 的库", prefix)
	}
	return &PhpBB{DB: db, Prefix: prefix, visibility: cols["post_visibility"]}, nil
}

func (b *PhpBB) Kind() string         { return "phpbb" }
func (b *PhpBB) t(name string) string { return quote(b.Prefix + name) }
func (b *PhpBB) has(ctx context.Context, name string) bool {
	all, err := tables(ctx, b.DB)
	return err == nil && all[b.Prefix+name]
}

func (b *PhpBB) Users(ctx context.Context, fn func(User) error) error {
	// 管理员组、全站版主组的成员。
	roles := map[int]string{}
	if b.has(ctx, "user_group") && b.has(ctx, "groups") {
		err := each(ctx, b.DB, "SELECT ug.user_id, g.group_name FROM "+b.t("user_group")+" ug JOIN "+b.t("groups")+
			" g ON g.group_id = ug.group_id WHERE ug.user_pending = 0 AND g.group_name IN ('ADMINISTRATORS', 'GLOBAL_MODERATORS')", func(r *sql.Rows) error {
			var id int
			var name string
			if err := r.Scan(&id, &name); err != nil {
				return err
			}
			if name == "ADMINISTRATORS" {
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
	// 封禁：按用户封的（按 IP、邮箱封的带不过来）。ban_end 为 0 是永久。
	bans := map[int]int64{}
	if b.has(ctx, "banlist") {
		err := each(ctx, b.DB, "SELECT ban_userid, ban_end FROM "+b.t("banlist")+" WHERE ban_userid > 0 AND ban_exclude = 0", func(r *sql.Rows) error {
			var id int
			var end int64
			if err := r.Scan(&id, &end); err != nil {
				return err
			}
			if old, ok := bans[id]; !ok || end == 0 || (old != 0 && end > old) {
				bans[id] = end
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return each(ctx, b.DB, "SELECT user_id, user_type, username, user_email, user_password, user_regdate FROM "+b.t("users")+" ORDER BY user_id", func(r *sql.Rows) error {
		var u User
		var typ int
		var reg int64
		if err := r.Scan(&u.ID, &typ, &u.Name, &u.Email, &u.Hash, &reg); err != nil {
			return err
		}
		if typ == 2 {
			return nil // 游客账号和搜索引擎机器人
		}
		u.Name = html.UnescapeString(u.Name)
		u.Created = unix(reg)
		u.Role = roles[u.ID]
		if typ == 3 {
			u.Role = "admin" // 创始人
		}
		u.Verified = typ != 1 // 没激活的（邮件激活还没点）
		if end, ok := bans[u.ID]; ok {
			u.Ban, u.BanUntil = "ban", unix(end)
		}
		return fn(u)
	})
}

func (b *PhpBB) Boards(ctx context.Context) ([]Board, error) {
	guests, members, known, err := b.readers(ctx)
	if err != nil {
		return nil, err
	}
	var out []Board
	section := map[int]string{} // 版块或者分类 → 它在哪个分类下面（分类是它自己）。按 left_id 排，上级都在前面
	err = each(ctx, b.DB, "SELECT forum_id, parent_id, forum_type, forum_name, forum_desc, forum_desc_uid, forum_password FROM "+b.t("forums")+" ORDER BY left_id", func(r *sql.Rows) error {
		var id, parent, typ int
		var name, desc, uid, pass string
		if err := r.Scan(&id, &parent, &typ, &name, &desc, &uid, &pass); err != nil {
			return err
		}
		section[id] = section[parent]
		if typ == 0 {
			section[id] = html.UnescapeString(name)
		}
		if typ != 1 {
			return nil // 分类和链接
		}
		bd := Board{ID: id, Name: html.UnescapeString(name), Section: section[id], Description: cleanLine(plainBBCode(phpbbText(desc, uid)))}
		bd.Private = pass != "" || (known && !guests[id] && !members[id])
		bd.Members = known && !guests[id] // 游客看不到、登录了能看的
		out = append(out, bd)
		return nil
	})
	return out, err
}

// readers 是游客和注册用户各能看哪些版块（有 f_read 权限，直接给的或者通过角色给的）。
// phpBB 的权限有三种：1 是给，0 是"从不"，-1 是没给。"从不"压过一切：同一组里别处给了也不行。
// 权限表不全时 ok 是 false，表示不知道，都算公开。
func (b *PhpBB) readers(ctx context.Context) (guests, members map[int]bool, ok bool, err error) {
	for _, t := range []string{"acl_options", "acl_groups", "acl_roles_data", "groups"} {
		if !b.has(ctx, t) {
			return nil, nil, false, nil
		}
	}
	var opt int
	err = b.DB.QueryRowContext(ctx, "SELECT auth_option_id FROM "+b.t("acl_options")+" WHERE auth_option = 'f_read'").Scan(&opt)
	if err == sql.ErrNoRows {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, err
	}
	can := map[string]map[int]bool{"GUESTS": {}, "REGISTERED": {}}
	never := map[string]map[int]bool{"GUESTS": {}, "REGISTERED": {}}
	err = each(ctx, b.DB, "SELECT g.group_name, ag.forum_id, CASE WHEN ag.auth_role_id > 0 THEN rd.auth_setting ELSE ag.auth_setting END"+
		" FROM "+b.t("acl_groups")+" ag JOIN "+b.t("groups")+" g ON g.group_id = ag.group_id"+
		" LEFT JOIN "+b.t("acl_roles_data")+" rd ON rd.role_id = ag.auth_role_id AND rd.auth_option_id = ?"+
		" WHERE g.group_name IN ('GUESTS', 'REGISTERED') AND ((ag.auth_role_id = 0 AND ag.auth_option_id = ?) OR (ag.auth_role_id > 0 AND rd.auth_setting IS NOT NULL))",
		func(r *sql.Rows) error {
			var group string
			var id, set int
			if err := r.Scan(&group, &id, &set); err != nil {
				return err
			}
			if can[group] == nil { // MySQL 比较名字不分大小写
				return nil
			}
			switch set {
			case 1:
				can[group][id] = true
			case 0:
				never[group][id] = true
			}
			return nil
		}, opt, opt)
	if err != nil {
		return nil, nil, false, err
	}
	for group, ids := range never {
		for id := range ids {
			delete(can[group], id)
		}
	}
	return can["GUESTS"], can["REGISTERED"], true, nil
}

func (b *PhpBB) Threads(ctx context.Context, fn func(Thread) error) error {
	vis := "topic_approved"
	if b.visibility {
		vis = "topic_visibility"
	}
	return each(ctx, b.DB, "SELECT topic_id, forum_id, topic_poster, topic_title, topic_time, topic_type, topic_status, topic_views, "+vis+" FROM "+b.t("topics")+" ORDER BY topic_id", func(r *sql.Rows) error {
		var t Thread
		var tm int64
		var typ, status, v int
		if err := r.Scan(&t.ID, &t.BoardID, &t.AuthorID, &t.Title, &tm, &typ, &status, &t.Views, &v); err != nil {
			return err
		}
		if status == 2 {
			return nil // 移动以后留下的影子主题
		}
		t.Title = html.UnescapeString(t.Title)
		t.Created = unix(tm)
		t.Pinned = typ > 0 // 置顶、公告、全站公告
		t.Locked = status == 1
		t.Deleted = v != 1 // 待审核、已删除
		return fn(t)
	})
}

func (b *PhpBB) Posts(ctx context.Context, body bool, fn func(Post) error) error {
	vis := "post_approved"
	if b.visibility {
		vis = "post_visibility"
	}
	text := hideCol("post_text") + ", ''"
	if body {
		text = "post_text, bbcode_uid"
	}
	return each(ctx, b.DB, "SELECT post_id, topic_id, poster_id, post_time, post_edit_time, "+vis+", enable_bbcode, post_attachment, "+text+" FROM "+b.t("posts")+" ORDER BY post_id", func(r *sql.Rows) error {
		var p Post
		var tm, edit int64
		var v, bbcode, attach int
		var uid string
		if err := r.Scan(&p.ID, &p.ThreadID, &p.AuthorID, &tm, &edit, &v, &bbcode, &attach, &p.Body, &uid); err != nil {
			return err
		}
		if !body {
			p.Hide, p.Body = p.Body == "1", ""
		}
		p.Order = tm
		p.Created, p.Edited = unix(tm), unix(edit)
		p.Deleted = v != 1
		p.BodyExtra = uid
		if bbcode == 0 {
			p.BodyExtra += " nobbcode"
		}
		if attach > 0 {
			p.BodyExtra += " attach"
		}
		return fn(p)
	})
}

func (b *PhpBB) Reactions(ctx context.Context, fn func(Reaction) error) error { return nil }

func (b *PhpBB) Markdown(ctx context.Context, p Post, x *Index) (string, error) {
	extra := strings.Fields(p.BodyExtra)
	uid := ""
	if len(extra) > 0 && extra[0] != "nobbcode" && extra[0] != "attach" {
		uid = extra[0]
	}
	src := phpbbText(p.Body, uid)
	var files []phpbbFile
	if strings.Contains(p.BodyExtra, "attach") {
		var err error
		if files, err = b.attachments(ctx, p.ID); err != nil {
			return "", err
		}
	}
	if strings.Contains(p.BodyExtra, "nobbcode") {
		md := (&Converter{}).ToMarkdown(strings.ReplaceAll(src, "[", "\x01"))
		return strings.ReplaceAll(md, "\x01", "\\["), nil
	}
	used := map[int]bool{}
	c := &Converter{
		Link: x.Rewrite,
		Attach: func(name, attr, text string) string {
			i, err := strconv.Atoi(strings.TrimSpace(attr))
			if err != nil || i < 0 || i >= len(files) {
				return ""
			}
			used[i] = true
			return files[i].markdown(x)
		},
		Quote: func(a map[string]string) string { return quoteHead(x, a) },
	}
	md := c.ToMarkdown(src)
	var rest []string
	for i, f := range files {
		if !used[i] {
			rest = append(rest, f.markdown(x))
		}
	}
	if len(rest) > 0 {
		md += "\n\n" + strings.Join(rest, "\n")
	}
	return md, nil
}

type phpbbFile struct {
	id    int
	name  string
	image bool
}

func (f phpbbFile) markdown(x *Index) string {
	u := x.OldURL("download/file.php?id=" + strconv.Itoa(f.id))
	name := strings.NewReplacer("[", "", "]", "", "\n", " ").Replace(f.name)
	switch {
	case u == "":
		return "\\[" + x.Attachment() + "：" + escapeText(name, false) + "\\]"
	case f.image:
		return "![](" + (&Converter{}).url(u) + ")"
	default:
		return "[" + escapeText(name, false) + "](" + (&Converter{}).url(u) + ")"
	}
}

// attachments 是一层楼的附件，顺序和帖子里 [attachment=序号] 的序号一样（新传的在前）。
func (b *PhpBB) attachments(ctx context.Context, postID int) ([]phpbbFile, error) {
	var out []phpbbFile
	err := each(ctx, b.DB, "SELECT attach_id, real_filename, mimetype FROM "+b.t("attachments")+
		" WHERE post_msg_id = ? AND in_message = 0 AND is_orphan = 0 ORDER BY filetime DESC, attach_id DESC", func(r *sql.Rows) error {
		var f phpbbFile
		var mime string
		if err := r.Scan(&f.id, &f.name, &mime); err != nil {
			return err
		}
		f.name = html.UnescapeString(f.name)
		f.image = strings.HasPrefix(mime, "image/")
		out = append(out, f)
		return nil
	}, postID)
	return out, err
}

var (
	phpbbSmiley = regexp.MustCompile(`(?s)<!-- s(.*?) --><img [^>]*?/?><!-- s.*? -->`)
	phpbbLink   = regexp.MustCompile(`(?s)<!-- ([mlwe]) --><a [^>]*?href="([^"]*)"[^>]*>.*?</a><!-- [mlwe] -->`)
)

// phpbbText 把 phpBB 存的帖子还原成用户写的原文（BBCode）。
// 3.2 以后是 s9e 的 XML；3.0、3.1 的标签带着 :bbcode_uid，表情和自动链接是 HTML，文字转义过。
func phpbbText(s, uid string) string {
	if IsXML(s) {
		return Unparse(s, nil)
	}
	s = phpbbSmiley.ReplaceAllString(s, "$1")
	s = phpbbLink.ReplaceAllStringFunc(s, func(m string) string {
		g := phpbbLink.FindStringSubmatch(m)
		href := html.UnescapeString(g[2])
		if g[1] == "e" {
			href = strings.TrimPrefix(href, "mailto:")
		}
		return href
	})
	if uid != "" {
		// [b:uid] [/b:uid] [quote=&quot;名字&quot;:uid] [*:uid] [/*:m:uid] [/list:u:uid] [/list:o:uid]
		re := regexp.MustCompile(`\[(/?[A-Za-z*][A-Za-z0-9*-]*(?:=[^\]]*?)?)(?::[mou])?:` + regexp.QuoteMeta(uid) + `\]`)
		s = re.ReplaceAllString(s, "[$1]")
	}
	return html.UnescapeString(s)
}

// plainBBCode 去掉 BBCode 标签，只留文字（版块介绍）。
func plainBBCode(s string) string {
	return plain(parse(s).kids)
}
