package importer

import (
	"context"
	"database/sql"
	"html"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"sunkenstar/internal/auth"
	"sunkenstar/internal/say"
)

// Discuz 是 Discuz! X（X2.5 到 X5，UTF-8 版）的数据库。
// 用户在 common_member（和不活跃用户的 common_member_archive），密码在 UCenter 的 members 表里，
// 版块在 forum_forum，主题在 forum_thread（存档了的在 forum_thread_1……），楼层在 forum_post（帖子分表时还有 forum_post_1……）。
type Discuz struct {
	DB       *sql.DB
	Prefix   string  // 表名前缀，一般是 pre_
	UC       *sql.DB // UCenter 的库，为空时和论坛同一个库
	UCPrefix string  // UCenter 的表名前缀，默认是前缀加 ucenter_

	threads  []string        // 主题表
	posts    []string        // 楼层表
	position bool            // 楼层表有 position 列（X2.5 以后）
	content  map[string]bool // 哪些楼层表有 content 列（X5 的新编辑器）；从老版本升上来的，分表不一定有
	attach   bool            // 有附件表
	classes  bool            // 有主题分类表，导成版块标签
	readperm bool            // 主题能设阅读权限
	priced   bool            // 主题能收费
	remote   string          // 远程附件的地址，结尾带斜杠；没开过的是空的

	readable int          // 游客的阅读权限：主题要求的比它高，游客就看不到
	locked   int          // 装这些主题的版块（Boards 里加的），没有时是 0
	forums   map[int]bool // 有哪些版块，值是不是不公开
	paid     map[int]bool // 收费的主题，Threads 里记下
}

// lockedBoard 是装"设了阅读权限的主题"的版块。阅读权限按用户组算，这边没有，放进原来的版块就谁都看得到了。
const lockedBoard = "设了阅读权限的主题"

// NewDiscuz 检查库里的表。prefix 为空时自己找。
func NewDiscuz(ctx context.Context, db *sql.DB, prefix string, uc *sql.DB, ucPrefix string) (*Discuz, error) {
	if prefix == "" {
		p, err := DetectPrefix(ctx, db, "forum_post", "common_member", "forum_thread")
		if err != nil {
			return nil, err
		}
		prefix = p
	}
	d := &Discuz{DB: db, Prefix: prefix, UC: uc, UCPrefix: ucPrefix}
	if d.UC == nil {
		d.UC = db
	}
	if d.UCPrefix == "" {
		d.UCPrefix = prefix + "ucenter_"
	}
	all, err := tables(ctx, db)
	if err != nil {
		return nil, err
	}
	for _, t := range []string{"common_member", "forum_forum", "forum_thread", "forum_post"} {
		if !all[prefix+t] {
			return nil, say.Errorf("库里没有 %s%s 这张表，不像是 Discuz! X 的库", prefix, t)
		}
	}
	split := func(name string) []string { // 主表和分出去的 name_1、name_2……
		re := regexp.MustCompile(`^` + regexp.QuoteMeta(prefix+name) + `_\d+$`)
		out := []string{prefix + name}
		for t := range all {
			if re.MatchString(t) {
				out = append(out, t)
			}
		}
		slices.Sort(out[1:])
		return out
	}
	d.threads, d.posts = split("forum_thread"), split("forum_post")
	cols, err := columns(ctx, db, prefix+"forum_post")
	if err != nil {
		return nil, err
	}
	d.position, d.content = cols["position"], map[string]bool{}
	for _, t := range d.posts {
		c, err := columns(ctx, db, t)
		if err != nil {
			return nil, err
		}
		d.content[t] = c["content"]
	}
	d.attach = all[prefix+"forum_attachment"]
	if cols, err = columns(ctx, db, prefix+"forum_thread"); err != nil {
		return nil, err
	}
	d.classes = all[prefix+"forum_threadclass"] && cols["typeid"]
	if all[prefix+"common_setting"] {
		// 远程附件（FTP、对象存储）的设置，是 PHP 序列化的一串
		err := each(ctx, db, "SELECT svalue FROM "+d.t("common_setting")+" WHERE skey = 'ftp'", func(r *sql.Rows) error {
			var v sql.NullString
			if err := r.Scan(&v); err != nil {
				return err
			}
			if m := dzRemoteRe.FindStringSubmatch(v.String); m != nil {
				d.remote = strings.TrimRight(m[1], "/") + "/"
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	d.readperm, d.priced = cols["readperm"], cols["price"] && cols["special"]
	if d.readperm && all[prefix+"common_usergroup_field"] {
		err := each(ctx, db, "SELECT readaccess FROM "+d.t("common_usergroup_field")+" WHERE groupid = 7", func(r *sql.Rows) error {
			return r.Scan(&d.readable)
		})
		if err != nil {
			return nil, err
		}
	}
	return d, nil
}

func (d *Discuz) Kind() string         { return "discuz" }
func (d *Discuz) t(name string) string { return quote(d.Prefix + name) }

func (d *Discuz) Users(ctx context.Context, fn func(User) error) error {
	all, err := tables(ctx, d.DB)
	if err != nil {
		return err
	}
	ucTables := all
	if d.UC != d.DB {
		if ucTables, err = tables(ctx, d.UC); err != nil {
			return err
		}
	}
	hasUC := ucTables[d.UCPrefix+"members"]
	// UCenter 在同一个库里时连表查，在别的库时先把密码读进来。
	var pw map[int][2]string
	if hasUC && d.UC != d.DB {
		pw = map[int][2]string{}
		err := each(ctx, d.UC, "SELECT uid, password, salt FROM "+quote(d.UCPrefix+"members"), func(r *sql.Rows) error {
			var uid int
			var p, s string
			if err := r.Scan(&uid, &p, &s); err != nil {
				return err
			}
			pw[uid] = [2]string{p, s}
			return nil
		})
		if err != nil {
			return say.Errorf("读 UCenter 的密码：%w", err)
		}
	}
	sel := func(table string) (string, error) {
		// X5 的登录名和显示的名字分开存
		cols, err := columns(ctx, d.DB, d.Prefix+table)
		if err != nil {
			return "", err
		}
		login := "''"
		if cols["loginname"] {
			login = "m.loginname"
		}
		q := "SELECT m.uid, m.username, " + login + ", m.email, m.regdate, m.adminid, m.groupid, m.groupexpiry, m.emailstatus, "
		if hasUC && d.UC == d.DB {
			q += "COALESCE(uc.password, ''), COALESCE(uc.salt, '') FROM " + d.t(table) + " m LEFT JOIN " + quote(d.UCPrefix+"members") + " uc ON uc.uid = m.uid"
		} else {
			q += "'', '' FROM " + d.t(table) + " m"
		}
		return q, nil
	}
	query, err := sel("common_member")
	if err != nil {
		return err
	}
	if all[d.Prefix+"common_member_archive"] {
		// 很久没登录的用户被 Discuz 挪到了归档表里。
		q, err := sel("common_member_archive")
		if err != nil {
			return err
		}
		query += " UNION ALL " + q
	}
	query += " ORDER BY 1"
	return each(ctx, d.DB, query, func(r *sql.Rows) error {
		var u User
		var regdate, expiry int64
		var adminid, groupid, emailstatus int
		var pass, salt string
		if err := r.Scan(&u.ID, &u.Name, &u.Login, &u.Email, &regdate, &adminid, &groupid, &expiry, &emailstatus, &pass, &salt); err != nil {
			return err
		}
		if pw != nil {
			p := pw[u.ID]
			pass, salt = p[0], p[1]
		}
		u.Name, u.Login = html.UnescapeString(u.Name), html.UnescapeString(u.Login)
		u.Created = unix(regdate)
		u.Verified = emailstatus == 1
		switch adminid {
		case 1:
			u.Role = "admin"
		case 2, 3:
			u.Role = "moderator"
		}
		switch groupid {
		case 4: // 禁止发言
			u.Ban = "mute"
		case 5, 6: // 禁止访问、禁止 IP
			u.Ban = "ban"
		}
		if u.Ban != "" {
			u.BanUntil = unix(expiry)
		}
		pass = strings.TrimSpace(pass)
		switch {
		case len(pass) == 32 && salt != "":
			u.Hash = auth.DiscuzHash(pass, salt)
		case salt == "":
			u.Hash = pass // 新版 UCenter 用 password_hash（bcrypt），盐是空的
		}
		return fn(u)
	})
}

func (d *Discuz) Boards(ctx context.Context) ([]Board, error) {
	type row struct {
		fid, fup, order, status int
		typ, name, desc, view   string
		password                string
	}
	var rows []row
	err := each(ctx, d.DB, "SELECT f.fid, f.fup, f.type, f.name, f.status, f.displayorder, COALESCE(ff.description, ''), COALESCE(ff.viewperm, ''), COALESCE(ff.password, '') FROM "+
		d.t("forum_forum")+" f LEFT JOIN "+d.t("forum_forumfield")+" ff ON ff.fid = f.fid ORDER BY f.displayorder, f.fid", func(r *sql.Rows) error {
		var x row
		if err := r.Scan(&x.fid, &x.fup, &x.typ, &x.name, &x.status, &x.order, &x.desc, &x.view, &x.password); err != nil {
			return err
		}
		rows = append(rows, x)
		return nil
	})
	if err != nil {
		return nil, err
	}
	byID := map[int]row{}
	for _, x := range rows {
		byID[x.fid] = x
	}
	tags := map[int][]Tag{}
	if d.classes {
		err := each(ctx, d.DB, "SELECT typeid, fid, name FROM "+d.t("forum_threadclass")+" ORDER BY fid, displayorder, typeid", func(r *sql.Rows) error {
			var t Tag
			var fid int
			if err := r.Scan(&t.ID, &fid, &t.Name); err != nil {
				return err
			}
			t.Name = stripHTML(t.Name) // 分类名里能写颜色这些 HTML
			tags[fid] = append(tags[fid], t)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	private := func(x row) bool {
		// 隐藏的、有访问密码的、只许部分用户组看的（游客组 7 不在里面），都算不公开。
		if x.status != 1 || x.password != "" {
			return true
		}
		if v := strings.TrimSpace(x.view); v != "" && !slices.Contains(strings.Fields(v), "7") {
			return true
		}
		return false
	}
	board := func(x row) Board {
		return Board{ID: x.fid, Name: html.UnescapeString(x.name), Description: stripHTML(x.desc), Tags: tags[x.fid], Private: private(x)}
	}
	// 按首页的顺序：分区 → 版块 → 子版块。
	var out []Board
	added := map[int]bool{}
	var addForum func(x row, section string, parentPrivate bool)
	addForum = func(x row, section string, parentPrivate bool) {
		if added[x.fid] {
			return
		}
		added[x.fid] = true
		b := board(x)
		b.Section, b.Private = section, b.Private || parentPrivate
		out = append(out, b)
		for _, s := range rows {
			if s.typ == "sub" && s.fup == x.fid {
				addForum(s, section, b.Private)
			}
		}
	}
	for _, g := range rows {
		if g.typ != "group" {
			continue
		}
		for _, f := range rows {
			if f.typ == "forum" && f.fup == g.fid {
				addForum(f, html.UnescapeString(g.name), g.status != 1) // 整个分区隐藏起来的，首页上看不到里面的版块
			}
		}
	}
	// 不在任何分区下的版块、找不到上级的子版块。
	for _, f := range rows {
		if f.typ == "forum" || f.typ == "sub" {
			addForum(f, "", f.typ == "sub" && byID[f.fup].fid != 0 && private(byID[f.fup]))
		}
	}
	d.forums, d.locked = map[int]bool{}, 0
	last := 0
	for _, x := range rows {
		last = max(last, x.fid)
	}
	for _, b := range out {
		d.forums[b.ID] = b.Private
	}
	if d.readperm {
		n := 0
		for _, t := range d.threads {
			err := each(ctx, d.DB, "SELECT COUNT(*) FROM "+quote(t)+" WHERE readperm > "+strconv.Itoa(d.readable), func(r *sql.Rows) error {
				var k int
				err := r.Scan(&k)
				n += k
				return err
			})
			if err != nil {
				return nil, err
			}
		}
		if n > 0 {
			d.locked = last + 1
			out = append(out, Board{ID: d.locked, Name: say.T(lockedBoard), Private: true})
		}
	}
	return out, nil
}

func (d *Discuz) Threads(ctx context.Context, fn func(Thread) error) error {
	typ := "0"
	if d.classes {
		typ = "typeid"
	}
	perm := "0"
	if d.readperm {
		perm = "readperm"
	}
	price := "0"
	if d.priced {
		price = "(price > 0 AND special = 0)" // 别的类型的主题里是悬赏的金额这些
	}
	d.paid = map[int]bool{}
	var parts []string
	for _, t := range d.threads {
		parts = append(parts, "SELECT tid, fid, "+typ+", authorid, subject, dateline, displayorder, closed, digest, views, "+perm+", "+price+" FROM "+quote(t))
	}
	return each(ctx, d.DB, strings.Join(parts, " UNION ALL ")+" ORDER BY 1", func(r *sql.Rows) error {
		var t Thread
		var dateline int64
		var order, closed, digest, perm, paid int
		if err := r.Scan(&t.ID, &t.BoardID, &t.Tag, &t.AuthorID, &t.Title, &dateline, &order, &closed, &digest, &t.Views, &perm, &paid); err != nil {
			return err
		}
		if order == -4 || closed > 1 {
			return nil // 草稿；移动以后留下的跳转（closed 是新主题的 ID）
		}
		if private, ok := d.forums[t.BoardID]; !ok {
			t.BoardID = 0 // 版块没了，编号可能正好和 d.locked 一样
		} else if private {
			perm = 0 // 本来就在不公开的版块里
		}
		if d.locked > 0 && perm > d.readable {
			t.BoardID, t.Tag = d.locked, 0
		}
		if paid != 0 {
			d.paid[t.ID] = true
		}
		t.Title = html.UnescapeString(t.Title)
		t.Created = unix(dateline)
		t.Pinned = order > 0
		t.Locked = closed == 1
		t.Featured = digest > 0 // 精华 1、2、3 都算
		t.Deleted = order < 0   // 回收站、待审核、已忽略
		return fn(t)
	})
}

func (d *Discuz) Posts(ctx context.Context, body bool, fn func(Post) error) error {
	order := "dateline"
	if d.position {
		order = "position"
	}
	msg, content := "CASE WHEN LOWER(message) LIKE '%[password]%' THEN '1' ELSE "+hideCol("message")+" END", dzHideCol("content")
	if body {
		msg, content = "message", "COALESCE(content, '')"
	}
	var parts []string
	for _, t := range d.posts {
		c := content
		if !d.content[t] {
			c = "''"
		}
		parts = append(parts, "SELECT pid, tid, first, authorid, anonymous, "+order+", dateline, invisible, status, htmlon, bbcodeoff, attachment, "+msg+", "+c+" FROM "+quote(t))
	}
	query := strings.Join(parts, " UNION ALL ") + " ORDER BY 1"
	return each(ctx, d.DB, query, func(r *sql.Rows) error {
		var p Post
		var first, anonymous, invisible, status, htmlon, bbcodeoff, attachment int
		var dateline int64
		var content string
		if err := r.Scan(&p.ID, &p.ThreadID, &first, &p.AuthorID, &anonymous, &p.Order, &dateline, &invisible, &status, &htmlon, &bbcodeoff, &attachment, &p.Body, &content); err != nil {
			return err
		}
		paid := first == 1 && d.paid[p.ThreadID]
		if !body {
			p.Hide, p.Body = paid || p.Body == "1" || content == "1", ""
		}
		if anonymous == 1 {
			p.AuthorID = 0 // 匿名发的：不能把是谁带过来
		}
		p.Created = unix(dateline)
		p.Deleted = invisible < 0 || status&1 == 1 // 回收站、待审核、被屏蔽
		var flags []string
		if htmlon&1 == 1 {
			flags = append(flags, "html")
		}
		if bbcodeoff == 1 {
			flags = append(flags, "nobbcode")
		}
		if attachment > 0 {
			flags = append(flags, "attach")
		}
		if paid {
			flags = append(flags, "paid")
		}
		// 有的插件在正文后面接三个 0 字节，再放自己的数据
		p.Body, _, _ = strings.Cut(p.Body, "\x00\x00\x00")
		if s, ok := dzBlocksBBCode(content); ok {
			p.Body, flags = s, append(slices.DeleteFunc(flags, func(f string) bool { return f != "attach" && f != "paid" }), "json")
		}
		p.BodyExtra = strings.Join(flags, " ")
		return fn(p)
	})
}

func (d *Discuz) Reactions(ctx context.Context, fn func(Reaction) error) error {
	all, err := tables(ctx, d.DB)
	if err != nil {
		return err
	}
	// 主题的"推荐"算第一楼的赞，回帖的"支持"算那一楼的赞。
	// 主题的楼层可能在分表里，每张楼层表都要找。
	if all[d.Prefix+"forum_memberrecommend"] {
		for _, t := range d.posts {
			err := each(ctx, d.DB, "SELECT p.pid, r.recommenduid, r.dateline FROM "+d.t("forum_memberrecommend")+" r JOIN "+quote(t)+" p ON p.tid = r.tid AND p.first = 1", func(r *sql.Rows) error {
				var x Reaction
				var dateline int64
				if err := r.Scan(&x.PostID, &x.UserID, &dateline); err != nil {
					return err
				}
				x.Emoji, x.Created = "👍", unix(dateline)
				return fn(x)
			})
			if err != nil {
				return err
			}
		}
	}
	if all[d.Prefix+"forum_hotreply_member"] {
		// 这张表里没有记时间，用那一楼的。
		for _, t := range d.posts {
			err := each(ctx, d.DB, "SELECT p.pid, h.uid, p.dateline FROM "+d.t("forum_hotreply_member")+" h JOIN "+quote(t)+" p ON p.pid = h.pid WHERE h.attitude = 1", func(r *sql.Rows) error {
				var x Reaction
				var dateline int64
				if err := r.Scan(&x.PostID, &x.UserID, &dateline); err != nil {
					return err
				}
				x.Emoji, x.Created = "👍", unix(dateline)
				return fn(x)
			})
			if err != nil {
				return err
			}
		}
	}
	return nil
}

var (
	// [i=s] 本帖最后由 阿猫 于 2020-1-2 03:04 编辑 [/i]
	dzEditNote = regexp.MustCompile(`(?s)\[i=s\]\s*本帖最后由.*?编辑\s*\[/i\]\s*|\[i=s\]\s*This post was last edited by.*?\[/i\]\s*`)
	dzSmiley   = regexp.MustCompile(`\{:\d+_\d+:\}`)
	// 回复时自动生成的引用头：[quote][size=2][url=forum.php?mod=redirect&goto=findpost&pid=12&ptid=3][color=#999999]阿猫 发表于 2020-1-2 03:04[/color][/url][/size]
	dzQuoteHead = regexp.MustCompile(`(?s)\[quote\]\s*\[size=2\]\s*\[url=[^\]]*?pid=(\d+)[^\]]*\]\s*\[color=[^\]]*\](.+?) (?:发表于|發表於|posted on) [^\[]*\[/color\]\s*\[/url\]\s*\[/size\]\s*`)
	// 回复某层时的提示：[b]回复 [url=…pid=12…]2#[/url] [i]阿猫[/i] [/b]
	dzReplyHead = regexp.MustCompile(`(?s)^\s*\[b\]\s*(?:回复|回復|Reply)\s*\[url=[^\]]*?pid=(\d+)[^\]]*\][^\[]*\[/url\]\s*\[i\](.*?)\[/i\]\s*\[/b\]\s*`)
	dzAttachRe  = regexp.MustCompile(`\[attach(?:img)?(?:=[^\]]*)?\](\d+)\[/attach(?:img)?\]`)
	// 密码帖：不知道密码的人只看得到一句"本帖为密码帖"。中间可能有换行（开了 HTML 的帖子里的 <br> 也会变成换行）。
	dzPassword = regexp.MustCompile(`(?is)\s?\[password\].*?\[/password\]\s?`)
	dzRemoteRe = regexp.MustCompile(`"attachurl";s:\d+:"(https?://[^"]+)"`)
)

func (d *Discuz) Markdown(ctx context.Context, p Post, x *Index) (string, error) {
	flags := strings.Fields(p.BodyExtra)
	src := strings.ReplaceAll(p.Body, "\r\n", "\n")
	plain, hide := slices.Contains(flags, "nobbcode"), slices.Contains(flags, "paid")
	if slices.Contains(flags, "html") {
		if plain {
			src = htmlToText(src)
		} else {
			src = htmlToBBCode(src)
		}
	}
	if !plain {
		src = outsideCode(src, func(s string) string {
			if dzPassword.MatchString(s) {
				s, hide = dzPassword.ReplaceAllString(s, "\n"), true
			}
			return dzLayout(s)
		})
	}
	src = dzEditNote.ReplaceAllString(src, "")
	src = dzSmiley.ReplaceAllString(src, "")
	src = dzQuoteHead.ReplaceAllStringFunc(src, func(m string) string {
		s := dzQuoteHead.FindStringSubmatch(m)
		return `[quote="` + strings.ReplaceAll(strings.TrimSpace(s[2]), `"`, "") + `" post_id=` + s[1] + "]"
	})
	reply := ""
	if m := dzReplyHead.FindStringSubmatch(src); m != nil {
		pid, _ := strconv.Atoi(m[1])
		if l := x.PostURL(pid); l != "" {
			_, floor, _ := x.Floor(pid)
			reply = "@" + strings.TrimSpace(m[2]) + " [#" + strconv.Itoa(floor) + "](" + l + ")\n\n"
			src = src[len(m[0]):]
		}
	}
	files, err := d.attachments(ctx, p, flags)
	if err != nil {
		return "", err
	}
	used := map[int]bool{}
	if plain {
		md := (&Converter{Hide: hide}).ToMarkdown(strings.NewReplacer("[", "\x01").Replace(src))
		return reply + strings.ReplaceAll(md, "\x01", "\\["), nil
	}
	c := &Converter{
		Hide: hide,
		Link: x.Rewrite,
		Attach: func(name, attr, text string) string {
			aid, _ := strconv.Atoi(strings.TrimSpace(text))
			f, ok := files[aid]
			if !ok {
				if attr == "" {
					return ""
				}
				f = d.pathFile(attr)
			}
			used[aid] = true
			return f.markdown(x)
		},
		Quote: func(a map[string]string) string { return quoteHead(x, a) },
	}
	md := reply + c.ToMarkdown(src)
	if slices.Contains(flags, "json") {
		md = strings.NewReplacer(dzBracket, "\\[", dzCodeBracket, "[").Replace(md)
	}
	// 没有插进正文的附件，Discuz 显示在楼层下面：接在最后。
	var rest []string
	for _, aid := range sortedKeys(files) {
		if !used[aid] {
			rest = append(rest, files[aid].markdown(x))
		}
	}
	if len(rest) > 0 {
		list := strings.Join(rest, "\n")
		if hide {
			list = ":::hide\n" + list + "\n:::"
		}
		md += "\n\n" + list
	}
	return md, nil
}

// dzFile 是 Discuz 的一个附件。
type dzFile struct {
	name, path string
	image      bool
	remote     string // 存在别处的，那边的地址
	locked     bool   // 要付积分或者有阅读权限才能下载的：不写地址，写出来就谁都能下载了
}

func (f dzFile) markdown(x *Index) string {
	u := x.OldURL("data/attachment/forum/" + f.path)
	if f.remote != "" {
		u = f.remote + "forum/" + f.path
	}
	name := strings.NewReplacer("[", "", "]", "", "\n", " ").Replace(f.name)
	switch {
	case u == "" || f.locked:
		return "\\[" + x.Attachment() + "：" + escapeText(name, false) + "\\]"
	case f.image:
		return "![](" + (&Converter{}).url(u) + ")"
	default:
		return "[" + escapeText(name, false) + "](" + (&Converter{}).url(u) + ")"
	}
}

// attachments 查出这层楼的附件（附件分在 forum_attachment_0 到 _9 十张表里）。
func (d *Discuz) attachments(ctx context.Context, p Post, flags []string) (map[int]dzFile, error) {
	if !d.attach || (!slices.Contains(flags, "attach") && !dzAttachRe.MatchString(p.Body)) {
		return nil, nil
	}
	var tid int
	err := d.DB.QueryRowContext(ctx, "SELECT tableid FROM "+d.t("forum_attachment")+" WHERE pid = ? LIMIT 1", p.ID).Scan(&tid)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if tid < 0 || tid > 9 {
		return nil, nil
	}
	out := map[int]dzFile{}
	err = each(ctx, d.DB, "SELECT aid, filename, attachment, isimage, remote, price, readperm FROM "+d.t("forum_attachment_"+strconv.Itoa(tid))+" WHERE pid = ?", func(r *sql.Rows) error {
		var aid, isimage, remote, price, perm int
		var f dzFile
		if err := r.Scan(&aid, &f.name, &f.path, &isimage, &remote, &price, &perm); err != nil {
			return err
		}
		f.name = html.UnescapeString(f.name) // 存的时候转义过
		f.image, f.locked = isimage != 0, price > 0 || perm > d.readable
		if remote != 0 {
			f.remote = d.remote
		}
		out[aid] = f
		return nil
	}, p.ID)
	return out, err
}

// pathFile 是新编辑器写在正文里的文件：附件表里没有记在这层楼下（Discuz 漏了分栏里的）时用。
func (d *Discuz) pathFile(s string) dzFile {
	remote, file := strings.HasPrefix(s, "remote:"), strings.TrimPrefix(strings.TrimPrefix(s, "remote:"), "forum/")
	f := dzFile{name: path.Base(file), path: file}
	switch strings.ToLower(path.Ext(file)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp":
		f.image = true
	}
	if remote {
		f.remote = d.remote
	}
	return f
}

// quoteHead 是引用块的第一行：@作者，知道原楼层时再链过去。
func quoteHead(x *Index, a map[string]string) string {
	author := strings.TrimSpace(a[""])
	if author == "" {
		return ""
	}
	head := "@" + author
	if strings.ContainsAny(author, " \t") {
		head = "**" + strings.NewReplacer("*", "", "_", "").Replace(author) + "**"
	}
	if pid, err := strconv.Atoi(a["post_id"]); err == nil {
		if l := x.PostURL(pid); l != "" {
			_, floor, _ := x.Floor(pid)
			head += " [#" + strconv.Itoa(floor) + "](" + l + ")"
		}
	}
	return head
}

var (
	htmlBreakRe = regexp.MustCompile(`(?i)<br\s*/?>|</p>|</div>|</li>|</tr>`)
	htmlTagRe   = regexp.MustCompile(`(?s)<[^>]*>`)
)

// htmlToText 把旧帖子里的 HTML（Discuz 允许管理员发 HTML）变成纯文字，换行留着。
func htmlToText(s string) string {
	s = htmlBreakRe.ReplaceAllString(s, "\n")
	return html.UnescapeString(htmlTagRe.ReplaceAllString(s, ""))
}

var (
	htmlDropRe  = regexp.MustCompile(`(?is)<script\b.*?</script>|<style\b.*?</style>|<!--.*?-->`)
	htmlImgRe   = regexp.MustCompile(`(?is)<img\s[^>]*?\bsrc\s*=\s*("[^"]*"|'[^']*'|[^\s>]+)[^>]*>`)
	htmlLinkRe  = regexp.MustCompile(`(?is)<a\s[^>]*?\bhref\s*=\s*("[^"]*"|'[^']*'|[^\s>]+)[^>]*>(.*?)</a>`)
	htmlMarksRe = regexp.MustCompile(`(?i)<(/?)(b|strong|i|em|s|strike|del)(?:\s[^>]*)?>`)
)

// htmlToBBCode 和 htmlToText 一样，留着图片、链接、粗体这些。
func htmlToBBCode(s string) string {
	addr := func(s string) string {
		return strings.NewReplacer("[", "%5B", "]", "%5D").Replace(strings.TrimSpace(strings.Trim(s, `"'`)))
	}
	s = htmlDropRe.ReplaceAllString(s, "")
	s = htmlImgRe.ReplaceAllStringFunc(s, func(m string) string {
		return "[img]" + addr(htmlImgRe.FindStringSubmatch(m)[1]) + "[/img]"
	})
	s = htmlLinkRe.ReplaceAllStringFunc(s, func(m string) string {
		a := htmlLinkRe.FindStringSubmatch(m)
		return "[url=" + addr(a[1]) + "]" + a[2] + "[/url]"
	})
	return htmlToText(htmlMarksRe.ReplaceAllString(s, "[$1$2]"))
}

var (
	dzCodeRe  = regexp.MustCompile(`(?is)\[code\].*?\[/code\]`)
	dzIndexRe = regexp.MustCompile(`(?is)\[index\](.*?)\[/index\]`)
	dzIndexNo = regexp.MustCompile(`\[#\d+(?:,\d+)?\]`)
	dzDropRe  = regexp.MustCompile(`(?is)\[postbg\].*?\[/postbg\]|\[begin(?:=[^\]]*)?\].*?\[/begin\]|\[/?(?:fly|qq)\]`)
	dzPageRe  = regexp.MustCompile(`(?i)\[page\]`)
)

// outsideCode 用 fn 改代码块以外的部分。
func outsideCode(s string, fn func(string) string) string {
	var out strings.Builder
	last := 0
	for _, m := range dzCodeRe.FindAllStringIndex(s, -1) {
		out.WriteString(fn(s[last:m[0]]) + s[m[0]:m[1]])
		last = m[1]
	}
	out.WriteString(fn(s[last:]))
	return out.String()
}

// dzLayout 去掉只管摆放的标签：背景图、片头动画不要，滚动字去掉标签，分页换成空行，目录留下标题。
func dzLayout(s string) string {
	s = dzIndexRe.ReplaceAllStringFunc(s, func(m string) string {
		return dzIndexNo.ReplaceAllString(dzIndexRe.FindStringSubmatch(m)[1], "")
	})
	return dzPageRe.ReplaceAllString(dzDropRe.ReplaceAllString(s, ""), "\n\n")
}

// stripHTML 是一行纯文字（版块介绍）。
func stripHTML(s string) string { return cleanLine(htmlToText(s)) }

func sortedKeys[V any](m map[int]V) []int {
	keys := make([]int, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
