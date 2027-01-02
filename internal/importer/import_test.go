package importer

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/backup"
	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/reaction"
	"sunkenstar/internal/ent/setting"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/markdown"
)

// 这些测试要一个 MySQL/MariaDB：SUNKENSTAR_TEST_MYSQL_DSN=sstest:sstest@tcp(127.0.0.1:3306)/
// （有建库权限的账号）。每个测试建一个临时库，导入 testdata 里的表和数据，用完删掉。

// loadFixture 建一个临时库，执行 testdata/name.sql，返回连到这个库的连接。
func loadFixture(t *testing.T, name string) *sql.DB {
	t.Helper()
	dsn := os.Getenv("SUNKENSTAR_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("没有设置 SUNKENSTAR_TEST_MYSQL_DSN")
	}
	script, err := os.ReadFile(filepath.Join("testdata", name+".sql"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := parseMySQLDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.DBName = ""
	admin, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	dbName := fmt.Sprintf("sstest_%s_%d", name, rand.IntN(1e9))
	if _, err := admin.Exec("CREATE DATABASE " + dbName + " CHARACTER SET utf8mb4"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Exec("DROP DATABASE " + dbName) })
	cfg.DBName = dbName
	cfg.MultiStatements = true
	loader, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer loader.Close()
	if _, err := loader.Exec(string(script)); err != nil {
		t.Fatalf("执行 %s.sql：%v", name, err)
	}
	cfg.MultiStatements = false
	src, err := OpenMySQL(cfg.FormatDSN(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { src.Close() })
	return src
}

var testNow = time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)

// importInto 生成备份包，恢复到一个新的 SQLite 库，返回论坛服务。
func importInto(t *testing.T, src Source, opt Options) (*forum.Service, *Report) {
	t.Helper()
	ctx := context.Background()
	opt.Now = testNow
	opt.Version = "test"
	var buf bytes.Buffer
	rep, err := Write(ctx, src, opt, &buf)
	if err != nil {
		t.Fatal(err)
	}
	dsn := filepath.Join(t.TempDir(), "t.db")
	if _, err := backup.Restore(ctx, "sqlite", dsn, &buf, backup.RestoreOptions{}); err != nil {
		t.Fatal(err)
	}
	client, err := db.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	s := forum.New(client, "sqlite")
	s.Now = func() time.Time { return testNow }
	return s, rep
}

// floors 是主题里每层楼的（原 ID、作者、是否删了）。
func floors(t *testing.T, c *ent.Client, threadID int) []string {
	t.Helper()
	ps, err := c.Post.Query().Where(post.ThreadID(threadID)).Order(post.ByFloor()).WithAuthor().All(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for i, p := range ps {
		if p.Floor != i+1 {
			t.Errorf("主题 %d 第 %d 层的楼层号是 %d", threadID, i+1, p.Floor)
		}
		s := fmt.Sprintf("%d:%s", p.ID, p.Edges.Author.Username)
		if p.DeletedAt != nil {
			s += ":删"
		}
		out = append(out, s)
	}
	return out
}

func body(t *testing.T, c *ent.Client, id int) (string, string) {
	t.Helper()
	p, err := c.Post.Get(context.Background(), id)
	if err != nil {
		t.Fatalf("楼层 %d：%v", id, err)
	}
	return p.Body, p.BodyHTML
}

func login(t *testing.T, s *forum.Service, name string) *ent.User {
	t.Helper()
	ctx := context.Background()
	if _, err := s.Authenticate(ctx, name, "错的密码"); err == nil {
		t.Errorf("%s：错的密码登录成功了", name)
	}
	u, err := s.Authenticate(ctx, name, "旧密码 pass1")
	if err != nil {
		t.Fatalf("%s 用原来的密码登录不了：%v", name, err)
	}
	if !strings.HasPrefix(u.PasswordHash, "$argon2id$") {
		t.Errorf("%s 登录以后哈希没换：%s", name, u.PasswordHash)
	}
	if _, err := s.Authenticate(ctx, name, "旧密码 pass1"); err != nil {
		t.Errorf("%s 换了哈希以后登录不了：%v", name, err)
	}
	return u
}

func has(t *testing.T, what, s string, subs ...string) {
	t.Helper()
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			t.Errorf("%s 里没有 %q：\n%s", what, sub, s)
		}
	}
}

func hasNot(t *testing.T, what, s string, subs ...string) {
	t.Helper()
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			t.Errorf("%s 里不该有 %q：\n%s", what, sub, s)
		}
	}
}

func TestImportDiscuz(t *testing.T) {
	ctx := context.Background()
	mdb := loadFixture(t, "discuz")
	src, err := NewDiscuz(ctx, mdb, "", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if src.Prefix != "pre_" || len(src.posts) != 2 || !src.position {
		t.Fatalf("前缀 %q，楼层表 %v，position %v", src.Prefix, src.posts, src.position)
	}
	s, rep := importInto(t, src, Options{BaseURL: "http://bbs.example.com/"})
	c := s.DB()

	// 用户
	if rep.Users != 7 || rep.NoPassword != 1 || rep.SkippedThreads != 3 || rep.SkippedPosts != 3 || rep.PlaceholderEmail != 1 || rep.Guest != "游客" {
		t.Errorf("报告：%+v", rep)
	}
	if !slices.Equal(rep.Renamed, []string{"bob → bob-6"}) {
		t.Errorf("改名：%v", rep.Renamed)
	}
	admin := login(t, s, "阿猫")
	if admin.Role != "admin" || admin.Email != "admin@example.com" || admin.EmailVerified == nil || !*admin.EmailVerified {
		t.Errorf("管理员：%+v", admin)
	}
	if !admin.CreatedAt.Equal(time.Unix(1600000000, 0)) {
		t.Errorf("注册时间：%v", admin.CreatedAt)
	}
	if u := login(t, s, "夜猫子"); u.Role != "moderator" {
		t.Errorf("版主：%s", u.Role)
	}
	login(t, s, "沉睡者") // 归档表里的
	login(t, s, "bob-6")
	walker, err := c.User.Query().Where(user.Username("路人甲")).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if walker.BanKind == nil || *walker.BanKind != user.BanKindMute || walker.BanUntil != nil {
		t.Errorf("禁言：%v %v", walker.BanKind, walker.BanUntil)
	}
	if ok, err := s.Authenticate(ctx, "路人甲", "旧密码 pass1"); err != nil || ok == nil {
		t.Errorf("bcrypt 的密码（新版 UCenter）登录不了：%v", err)
	}
	bob, err := c.User.Query().Where(user.Username("Bob")).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if bob.Email != "discuz-4@imported.invalid" || bob.PasswordHash != "" {
		t.Errorf("邮箱重复、没有密码的：%s %q", bob.Email, bob.PasswordHash)
	}

	// 版块：分区不要，不公开的不要，顺序是公告、灌水、子版块
	bs, err := c.Board.Query().Order(board.ByPosition()).All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, b := range bs {
		names = append(names, fmt.Sprintf("%d:%s:%s:%d", b.ID, b.Slug, b.Name, b.ThreadCount))
	}
	if want := []string{"6:f6:公告 & 通知:0", "2:f2:灌水乐园:1", "3:f3:子版块:1", "8:imported:旧帖:1"}; !slices.Equal(names, want) {
		t.Errorf("版块：%v\n应为 %v", names, want)
	}
	// 主题分类变成版块标签，按原来的顺序，重名的并成一个
	if got, want := fmt.Sprint(forum.TagsOf(bs[1]).List), "[{1 求助 & 提问} {2 讨论}]"; got != want || bs[2].Tags != "" {
		t.Errorf("标签：%s，应为 %s；没有分类的版块：%q", got, want, bs[2].Tags)
	}
	for id, want := range map[int]string{1: "讨论", 2: "", 7: ""} { // 2 记的是别的版块的分类
		th, err := s.Thread(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if tag, _ := forum.TagOf(th); tag.Name != want {
			t.Errorf("主题 %d 的标签是 %q，应为 %q", id, tag.Name, want)
		}
	}
	if b, _ := c.Board.Get(ctx, 2); b == nil || b.Description != "随便聊，什么都行" {
		t.Errorf("版块介绍：%+v", b)
	}
	// 设了阅读权限、游客看不到的主题也算在不公开的里面，不会跟着原来的版块变成公开的。
	if !slices.Equal(rep.PrivateBoards, []string{"版主办公室", "隐藏版", "设了阅读权限的主题"}) {
		t.Errorf("不公开的版块：%v", rep.PrivateBoards)
	}

	// 主题
	ths, err := c.Thread.Query().Order(thread.ByID()).All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var tids []int
	for _, th := range ths {
		tids = append(tids, th.ID)
	}
	if !slices.Equal(tids, []int{1, 2, 4, 7}) {
		t.Errorf("主题：%v", tids)
	}
	t1, _ := c.Thread.Get(ctx, 1)
	if t1.Title != "第一个主题 & <测试>" || !t1.Pinned || t1.Locked || t1.ReplyCount != 5 || t1.ReactionCount != 3 || t1.AuthorID != 1 {
		t.Errorf("主题 1：%+v", t1)
	}
	if t1.LastPosterID == nil || *t1.LastPosterID != 5 || !t1.LastPostAt.Equal(time.Unix(1600001500, 0)) {
		t.Errorf("主题 1 最后回复：%v %v", t1.LastPosterID, t1.LastPostAt)
	}
	if vs, err := c.ThreadView.Query().All(ctx); err != nil || len(vs) != 1 || vs[0].ThreadID != 1 || vs[0].Views != 321 {
		t.Errorf("看过多少次：%v %v", vs, err)
	}
	if t2, _ := c.Thread.Get(ctx, 2); !t2.Locked || t2.BoardID != 3 || t2.FeaturedAt == nil || !t2.FeaturedAt.Equal(time.Unix(1600002000, 0)) || t2.FeaturedBy != nil {
		t.Errorf("主题 2（锁定、精华）：%+v", t2)
	}
	if t1.FeaturedAt != nil {
		t.Error("主题 1 不是精华")
	}
	if t4, _ := c.Thread.Get(ctx, 4); t4.DeletedAt == nil {
		t.Error("回收站里的主题应该是删了的")
	}
	if t7, _ := c.Thread.Get(ctx, 7); t7.BoardID != 8 {
		t.Errorf("版块没了的主题放进了 %d", t7.BoardID)
	}

	// 楼层：按 position 编号，匿名的算游客，回收站的删了
	if got, want := floors(t, c, 1), []string{"1:阿猫", "2:夜猫子", "3:游客", "4:路人甲:删", "6:Bob", "5:沉睡者"}; !slices.Equal(got, want) {
		t.Errorf("主题 1 的楼层：%v\n应为 %v", got, want)
	}
	if got, want := floors(t, c, 7), []string{"12:沉睡者", "13:游客"}; !slices.Equal(got, want) {
		t.Errorf("主题 7 的楼层：%v", got)
	}
	md, html := body(t, c, 1)
	has(t, "第一楼", md, "**欢迎**来到新论坛", "[子版块的主题](/t/2)", "[这个](/t/7)", "![](http://bbs.example.com/static/a.png)",
		"![](http://bbs.example.com/data/attachment/forum/202009/13/abc.png)", "[说明 (1).zip](http://bbs.example.com/data/attachment/forum/202009/13/def.zip)", "1\\. 不是列表 \\*也不是强调\\*")
	hasNot(t, "第一楼", md, "{:1_2:}", "本帖最后由", "[attach]")
	has(t, "第一楼", html, "<strong>欢迎</strong>", `href="/t/2"`)
	hasNot(t, "第一楼", html, "<ol>", "<em>")
	md, html = body(t, c, 2)
	has(t, "引用", md, "> @阿猫 [#1](/t/1#f1)\n>\n> 欢迎来到新论坛\n\n来了来了")
	has(t, "引用", html, "<blockquote>", `href="/u/`)
	md, _ = body(t, c, 6)
	has(t, "回复某层", md, "@夜猫子 [#2](/t/1#f2)\n\n先到的楼层号小")
	md, _ = body(t, c, 5)
	if md != "后到的楼层号大 **没写完**" {
		t.Errorf("没结束的标签：%q", md)
	}
	md, html = body(t, c, 7)
	if md != "管理员发的 **HTML**\n第二段 & 符号" {
		t.Errorf("HTML 帖子：%q", md)
	}
	hasNot(t, "HTML 帖子", html, "<b>")
	md, html = body(t, c, 8)
	has(t, "提到", html, `class="mention"`, "<li>二</li>")
	has(t, "回复可见", md, ":::hide\n回帖才能看的地址\n:::")
	if !markdown.HasReplyOnly(html) || rep.Hidden != 1 {
		t.Errorf("回复可见：%d 层\n%s", rep.Hidden, html)
	}
	// 有 [hide] 的版块打开了"回复可见"，别的没有：导进来马上就是藏着的。
	hidden := c.Post.Query().Where(post.ID(8)).QueryThread().QueryBoard().OnlyX(ctx)
	if on := c.Board.Query().Where(board.ReplyToView(true)).AllX(ctx); len(on) != 1 || on[0].ID != hidden.ID || !slices.Equal(rep.HideBoards, []string{hidden.Name}) {
		t.Errorf("应该只有「%s」打开回复可见：%v，报告里是 %v", hidden.Name, on, rep.HideBoards)
	}
	md, _ = body(t, c, 12)
	if md != "在分表里 \\[b\\]不解析\\[/b\\]" {
		t.Errorf("关了 BBCode 的：%q", md)
	}

	// 表态：推荐去重，反对不算，不在的用户不算
	rs, err := c.Reaction.Query().Order(reaction.ByPostID(), reaction.ByUserID()).All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rs {
		got = append(got, fmt.Sprintf("%d:%d:%s", r.PostID, r.UserID, r.Emoji))
	}
	if want := []string{"1:2:👍", "1:6:👍", "2:1:👍", "12:3:👍"}; !slices.Equal(got, want) {
		t.Errorf("表态：%v", got)
	}

	// 记下了来源
	if v, err := c.Setting.Query().Where(setting.Key(SourceSetting)).Only(ctx); err != nil || v.Value != "discuz" {
		t.Errorf("导入来源：%v %v", v, err)
	}
	// 导入以后能接着发帖：ID 接着往后排
	th, err := s.CreateThread(ctx, admin, 2, "导入以后的新主题", "新的内容")
	if err != nil {
		t.Fatal(err)
	}
	if th.ID != 8 {
		t.Errorf("新主题的 ID 是 %d", th.ID)
	}
}

// 原来要付积分、有密码、分区藏着才看不到的，导进来不能变成谁都看得到。
func TestImportDiscuzLocked(t *testing.T) {
	ctx := context.Background()
	mdb := loadFixture(t, "discuz")
	for _, q := range []string{
		"INSERT INTO pre_forum_forum (fid, fup, type, name, status, displayorder) VALUES (20, 0, 'group', '藏着的分区', 0, 9), (21, 20, 'forum', '分区藏着', 1, 1), (22, 21, 'sub', '再下一级', 1, 1)",
		"INSERT INTO pre_forum_thread (tid, fid, author, authorid, subject, dateline, price, special) VALUES (60, 2, '阿猫', 1, '收费的', 1600000000, 5, 0), (61, 2, '阿猫', 1, '悬赏', 1600000000, 5, 3), (62, 2, '阿猫', 1, '密码帖', 1600000000, 0, 0), (63, 21, '阿猫', 1, '分区藏着的', 1600000000, 0, 0), (65, 2, '阿猫', 1, '密码帖，中间有换行', 1600000000, 0, 0), (64, 2, '阿猫', 1, '收费的，不解析', 1600000000, 5, 0)",
		`INSERT INTO pre_forum_post (pid, fid, tid, first, author, authorid, dateline, message, htmlon, bbcodeoff, attachment, position) VALUES
			(600, 2, 60, 1, '阿猫', 1, 1600000000, '开头 1111\n[free]先看这段[/free]\n[b]后面 2222[/b]\n[hide]本来就藏着[/hide]', 0, 0, 2, 1),
			(601, 2, 60, 0, '阿猫', 1, 1600000001, '回帖不收费', 0, 0, 0, 2),
			(610, 2, 61, 1, '阿猫', 1, 1600000000, '悬赏的问题', 0, 0, 0, 1),
			(620, 2, 62, 1, '阿猫', 1, 1600000000, '[password]8888[/password]藏着 3333\n[code][password]例子[/password][/code]', 0, 0, 0, 1),
			(650, 2, 65, 1, '阿猫', 1, 1600000000, '[password]77\n77[/password]藏着 6666', 0, 0, 1, 1),
			(651, 2, 65, 0, '阿猫', 1, 1600000001, '<p>[password]88<br>88[/password]</p><p>藏着 7777</p>', 1, 0, 0, 2),
			(630, 21, 63, 1, '阿猫', 1, 1600000000, '分区藏着的 4444', 0, 0, 0, 1),
			(640, 2, 64, 1, '阿猫', 1, 1600000000, '[b]5555[/b]', 0, 1, 0, 1),
			(641, 2, 64, 0, '阿猫', 1, 1600000001, '<style>p{color:red}</style><p>看 <a class="x" href="https://a.com/?a=1&amp;b=2"><b>这里</b></a></p><img width=3 src="https://a.com/1.png">', 1, 0, 1, 2),
			(642, 2, 64, 0, '阿猫', 1, 1600000002, '[index]\n[#1]目录甲\n[#2]目录乙\n[/index][postbg]bg.jpg[/postbg]上页[page]下页 [fly]飞[/fly]\n[code][page][/code]', 0, 0, 0, 3)`,
		"INSERT INTO pre_forum_attachment (aid, tid, pid, uid, tableid) VALUES (60, 60, 600, 1, 3), (64, 64, 641, 1, 3), (65, 64, 641, 1, 3), (66, 64, 641, 1, 3)",
		`INSERT INTO pre_forum_attachment_3 (aid, tid, pid, uid, filename, attachment, isimage, price, readperm) VALUES
			(60, 60, 600, 1, '资料.zip', 'aa/60.zip', 0, 0, 0), (64, 64, 641, 1, 'a &amp; b.zip', 'aa/64.zip', 0, 0, 1), (65, 64, 641, 1, '收费.zip', 'aa/65.zip', 0, 3, 0), (66, 64, 641, 1, '要权限.png', 'aa/66.png', 1, 0, 50)`,
	} {
		if _, err := mdb.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	src, err := NewDiscuz(ctx, mdb, "", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	s, rep := importInto(t, src, Options{BaseURL: "https://bbs.example.com"})
	if !slices.Contains(rep.PrivateBoards, "分区藏着") || !slices.Contains(rep.PrivateBoards, "再下一级") {
		t.Errorf("不公开的版块：%v", rep.PrivateBoards)
	}
	if n := s.DB().Thread.Query().Where(thread.ID(63)).CountX(ctx); n != 0 {
		t.Error("藏着的分区里的主题也导进来了")
	}
	if b := s.DB().Board.GetX(ctx, 2); !b.ReplyToView || rep.Hidden != 6 {
		t.Errorf("收费的、有密码的要打开回复可见：%v，%d 层", b.ReplyToView, rep.Hidden)
	}
	for id, want := range map[int]string{
		600: ":::hide\n开头 1111\n:::\n\n先看这段\n\n:::hide\n**后面 2222**\n本来就藏着\n:::\n\n:::hide\n[资料.zip](https://bbs.example.com/data/attachment/forum/aa/60.zip)\n:::",
		601: "回帖不收费",
		610: "悬赏的问题",
		620: ":::hide\n藏着 3333\n\n```\n[password]例子[/password]\n```\n:::",
		650: ":::hide\n藏着 6666\n:::",
		651: ":::hide\n藏着 7777\n:::",
		640: ":::hide\n\\[b\\]5555\\[/b\\]\n:::",
		641: "看 [**这里**](https://a.com/?a=1&b=2)\n![](https://a.com/1.png)\n\n[a & b.zip](https://bbs.example.com/data/attachment/forum/aa/64.zip)\n\\[附件：收费.zip\\]\n\\[附件：要权限.png\\]",
		642: "目录甲\n目录乙\n上页\n\n下页 飞\n\n```\n[page]\n```",
	} {
		md, html := body(t, s.DB(), id)
		if md != want {
			t.Errorf("楼层 %d：\n%q\n应该是\n%q", id, md, want)
		}
		if strings.Contains(want, ":::hide") && !markdown.HasReplyOnly(html) {
			t.Errorf("楼层 %d 没有藏起来：%s", id, html)
		}
	}
}

func TestImportPhpBB(t *testing.T) {
	ctx := context.Background()
	mdb := loadFixture(t, "phpbb")
	src, err := NewPhpBB(ctx, mdb, "")
	if err != nil {
		t.Fatal(err)
	}
	if src.Prefix != "phpbb_" || !src.visibility {
		t.Fatalf("前缀 %q，visibility %v", src.Prefix, src.visibility)
	}
	s, rep := importInto(t, src, Options{BaseURL: "http://bbs.example.com"})
	c := s.DB()

	// 用户：游客账号和机器人不要，游客发的帖子算在"游客"名下
	if rep.Users != 5 || rep.NoPassword != 0 || rep.Guest != "游客" || rep.SkippedThreads != 1 {
		t.Errorf("报告：%+v", rep)
	}
	if u := login(t, s, "Admin & Co"); u.Role != "admin" {
		t.Errorf("创始人：%s", u.Role)
	}
	if u := login(t, s, "moderator"); u.Role != "moderator" || u.Username != "Moderator" {
		t.Errorf("版主：%s %s", u.Username, u.Role)
	}
	u := login(t, s, "inactive") // $CP$ 转换来的 md5
	if u.EmailVerified != nil {
		t.Errorf("没激活的：%v", *u.EmailVerified)
	}
	banned, err := c.User.Query().Where(user.Username("Banned")).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if banned.BanKind == nil || *banned.BanKind != user.BanKindBan || banned.Role != "member" {
		t.Errorf("封禁：%v %s", banned.BanKind, banned.Role)
	}

	if vs, err := c.ThreadView.Query().All(ctx); err != nil || len(vs) != 1 || vs[0].ThreadID != 1 || vs[0].Views != 88 {
		t.Errorf("看过多少次：%v %v", vs, err)
	}

	// 版块：分类、链接、只许管理员看的、有密码的都不要
	bs, err := c.Board.Query().Order(board.ByPosition()).All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, b := range bs {
		names = append(names, fmt.Sprintf("%d:%s:%s:%s:%d", b.ID, b.Slug, b.Name, b.Description, b.ThreadCount))
	}
	if want := []string{
		"2:f2:General & Chat:Talk about anything:1", "4:f4:Read only:old style desc:1", "7:f7:Members::0",
	}; !slices.Equal(names, want) {
		t.Errorf("版块：%v\n应为 %v", names, want)
	}
	if !slices.Equal(rep.PrivateBoards, []string{"Staff", "Locked room", "Never"}) {
		t.Errorf("不公开的版块：%v", rep.PrivateBoards)
	}
	// 游客能看的公开；只给了注册用户的（2 号）、给了游客又写着"从不"的（7 号）要登录才能看
	for id, want := range map[int]board.ViewAccess{2: "members", 4: "all", 7: "members"} {
		if b, err := c.Board.Get(ctx, id); err != nil || b.ViewAccess != want {
			t.Errorf("版块 %d 谁能看：%v，%v，应为 %s", id, b, err, want)
		}
	}

	t1, err := c.Thread.Get(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if t1.Title != `Hello "world"` || !t1.Pinned || t1.ReplyCount != 4 {
		t.Errorf("主题 1：%+v", t1)
	}
	if t3, _ := c.Thread.Get(ctx, 3); t3 == nil || !t3.Locked {
		t.Errorf("主题 3：%+v", t3)
	}
	if t5, _ := c.Thread.Get(ctx, 5); t5 == nil || t5.DeletedAt == nil || t5.BoardID != 2 {
		t.Errorf("软删除的主题：%+v", t5)
	}
	if n, _ := c.Thread.Query().Where(thread.ID(4)).Count(ctx); n != 0 {
		t.Error("移动留下的影子主题不该导入")
	}

	// 楼层按发帖时间排
	if got, want := floors(t, c, 1), []string{"1:Admin & Co", "2:游客", "4:Moderator", "3:Moderator", "5:Banned:删"}; !slices.Equal(got, want) {
		t.Errorf("主题 1 的楼层：%v\n应为 %v", got, want)
	}
	p1, err := c.Post.Get(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if p1.EditedAt == nil || !p1.EditedAt.Equal(time.Unix(1600001500, 0)) {
		t.Errorf("编辑时间：%v", p1.EditedAt)
	}
	has(t, "3.3 的帖子", p1.Body, "**Hello** world <https://www.phpbb.com/> :)", "[topic 3](/t/3)", "[post 7](/t/3#f1)", "```\nif (a < b && c) {}\n```")
	has(t, "3.3 的帖子", p1.BodyHTML, "if (a &lt; b &amp;&amp; c) {}")
	md, html := body(t, c, 2)
	has(t, "3.0 的帖子", md, "**Bold**", "> **Admin & Co**\n>\n> old quote", ":) <http://example.com/a_b_c>", "- one\n- two", "1 \\< 2 && [forum 4](/b/f4)")
	hasNot(t, "3.0 的帖子", md, "abc12345", "<!--", "&lt;", "&#58;")
	has(t, "3.0 的帖子", html, `href="http://example.com/a_b_c"`, "<li>two</li>")
	md, _ = body(t, c, 3)
	has(t, "3.3 的引用", md, "> **Admin & Co** [#1](/t/1#f1)\n>\n> Hello world\n\nLater post")
	md, _ = body(t, c, 4)
	if md != "Earlier post with \\*stars\\* and # hash" {
		t.Errorf("纯文字：%q", md)
	}
	md, _ = body(t, c, 7)
	if want := "Files: ![](http://bbs.example.com/download/file.php?id=1)\n\n[b & c.txt](http://bbs.example.com/download/file.php?id=2)"; md != want {
		t.Errorf("附件：%q\n应为 %q", md, want)
	}
	md, _ = body(t, c, 8)
	if md != "\\[b\\]not bbcode\\[/b\\]" {
		t.Errorf("关了 BBCode 的：%q", md)
	}
}

// 改了 slug 的版块很多时，旧地址的对照表也要一个不少地存下来。
func TestImportManySlugs(t *testing.T) {
	ctx := context.Background()
	mdb := loadFixture(t, "flarum")
	const n = 300
	for i := range n {
		if _, err := mdb.ExecContext(ctx, "INSERT INTO tags (name, slug, position, is_restricted) VALUES (?, ?, ?, 0)", fmt.Sprintf("版块%d", i), fmt.Sprintf("中文版块%d", i), 100+i); err != nil {
			t.Fatal(err)
		}
	}
	src, err := NewFlarum(ctx, mdb, "")
	if err != nil {
		t.Fatal(err)
	}
	s, _ := importInto(t, src, Options{})
	v, err := s.DB().Setting.Query().Where(setting.Key(SlugsSetting)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal([]byte(v.Value), &got); err != nil || len(got) != n+1 || got["中文版块299"] == "" {
		t.Errorf("存了 %d 个，%v", len(got), err)
	}
}

func TestImportFlarum(t *testing.T) {
	ctx := context.Background()
	mdb := loadFixture(t, "flarum")
	src, err := NewFlarum(ctx, mdb, "")
	if err != nil {
		t.Fatal(err)
	}
	s, rep := importInto(t, src, Options{BaseURL: "https://forum.example.com"})
	c := s.DB()

	if rep.Users != 5 || rep.NoPassword != 1 || rep.PlaceholderEmail != 1 || rep.Guest != "游客" || rep.SkippedThreads != 3 || rep.Fallback != "旧帖" {
		t.Errorf("报告：%+v", rep)
	}
	admin := login(t, s, "admin")
	if admin.Role != "admin" || !admin.CreatedAt.Equal(time.Date(2020, 9, 13, 12, 26, 40, 0, time.UTC)) {
		t.Errorf("管理员：%s %v", admin.Role, admin.CreatedAt)
	}
	if u := login(t, s, "cat"); u.Role != "moderator" {
		t.Errorf("版主：%s", u.Role)
	}
	sus, err := c.User.Query().Where(user.Username("suspended")).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if sus.BanKind == nil || *sus.BanKind != user.BanKindBan || sus.BanUntil == nil || sus.BanUntil.Year() != 2099 {
		t.Errorf("停用：%v %v", sus.BanKind, sus.BanUntil)
	}

	// 有一个标签不公开，整个讨论就不公开：次要标签也算，同时打了公开的标签也一样。
	if !slices.Equal(rep.PrivateBoards, []string{"Secret", "Staff only"}) {
		t.Errorf("不公开的版块：%v", rep.PrivateBoards)
	}

	// 版块：主标签、子标签跟在后面，受限的和次要标签不要，中文 slug 换成 f1
	bs, err := c.Board.Query().Order(board.ByPosition()).All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, b := range bs {
		names = append(names, fmt.Sprintf("%d:%s:%s:%d", b.ID, b.Slug, b.Name, b.ThreadCount))
	}
	if want := []string{"1:f1:综合:1", "2:dev:Dev:0", "3:go:Go:1", "7:imported:旧帖:1"}; !slices.Equal(names, want) {
		t.Errorf("版块：%v\n应为 %v", names, want)
	}
	if v, err := c.Setting.Query().Where(setting.Key(SlugsSetting)).Only(ctx); err != nil || v.Value != `{"综合":"f1"}` {
		t.Errorf("改了的 slug：%v %v", v, err)
	}

	var tids []int
	ths, _ := c.Thread.Query().Order(thread.ByID()).All(ctx)
	for _, th := range ths {
		tids = append(tids, th.ID)
	}
	if !slices.Equal(tids, []int{1, 2, 5, 6}) {
		t.Errorf("主题：%v", tids)
	}
	t1, _ := c.Thread.Get(ctx, 1)
	if t1.Title != "Hello <Flarum> & co" || !t1.Pinned || t1.ReplyCount != 2 || t1.ReactionCount != 3 || t1.BoardID != 1 {
		t.Errorf("主题 1：%+v", t1)
	}
	if t2, _ := c.Thread.Get(ctx, 2); !t2.Locked || t2.BoardID != 3 {
		t.Errorf("主题 2：%+v", t2)
	}
	if t6, _ := c.Thread.Get(ctx, 6); t6.DeletedAt == nil {
		t.Error("藏起来的讨论应该是删了的")
	}

	if got, want := floors(t, c, 1), []string{"1:admin", "3:cat", "4:游客"}; !slices.Equal(got, want) {
		t.Errorf("主题 1 的楼层：%v", got)
	}
	if got, want := floors(t, c, 2), []string{"5:cat", "6:suspended:删"}; !slices.Equal(got, want) {
		t.Errorf("主题 2 的楼层：%v", got)
	}
	p1, err := c.Post.Get(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if want := "**粗体** *斜体* `代码` 1 < 2\n\nSee [the Go question](/t/2#f1)"; p1.Body != want {
		t.Errorf("Markdown：%q\n应为 %q", p1.Body, want)
	}
	if p1.EditedAt == nil || !p1.EditedAt.Equal(time.Date(2020, 9, 13, 13, 5, 0, 0, time.UTC)) {
		t.Errorf("编辑时间：%v", p1.EditedAt)
	}
	has(t, "Markdown", p1.BodyHTML, "<strong>粗体</strong>", "<code>代码</code>", "1 &lt; 2", `href="/t/2#f1"`)
	md, html := body(t, c, 3)
	if want := "@admin [#1](/t/1#f1) 同意 @suspended @Gone\n**BBCode 也行** ![](https://forum.example.com/assets/files/a.png)"; md != want {
		t.Errorf("提到：%q\n应为 %q", md, want)
	}
	has(t, "提到", html, `href="/u/admin"`, `href="/u/suspended"`, "<strong>BBCode 也行</strong>")
	md, _ = body(t, c, 5)
	if md != "```go\nif a < b {\n}\n```" {
		t.Errorf("代码：%q", md)
	}
	md, _ = body(t, c, 9)
	if md != "- 第一\n- 第二" {
		t.Errorf("列表：%q", md)
	}
}

// --all-boards 把不公开的版块也导进来，导进来还是只有版主看得到；原来公开的照旧谁都能看。
func TestImportAllBoards(t *testing.T) {
	ctx := context.Background()
	discuz, err := NewDiscuz(ctx, loadFixture(t, "discuz"), "", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	phpbb, err := NewPhpBB(ctx, loadFixture(t, "phpbb"), "")
	if err != nil {
		t.Fatal(err)
	}
	flarum, err := NewFlarum(ctx, loadFixture(t, "flarum"), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		src     Source
		private []string
		section string
		in      int
		threads map[int]string // 这些主题要在哪个版块里
	}{
		{discuz, []string{"版主办公室", "隐藏版", "设了阅读权限的主题"}, "综合区", 5, map[int]string{1: "灌水乐园", 3: "版主办公室", 7: "旧帖", 9: "设了阅读权限的主题"}},
		{phpbb, []string{"Staff", "Locked room", "Never"}, "Category", 6, nil},
		{flarum, []string{"Secret", "Staff only"}, "", 0, map[int]string{1: "综合", 2: "Go", 4: "Secret", 7: "Staff only", 8: "Secret"}},
	} {
		s, rep := importInto(t, c.src, Options{AllBoards: true})
		if len(rep.PrivateBoards) != 0 {
			t.Errorf("都导了，不该有没导的：%v", rep.PrivateBoards)
		}
		bs, err := s.DB().Board.Query().All(ctx)
		if err != nil {
			t.Fatal(err)
		}
		staff := map[string]bool{}
		for _, b := range bs {
			if b.ViewAccess == board.ViewAccessStaff {
				staff[b.Name] = true
			}
			if b.ThreadAccess != board.ThreadAccessAll || b.ReplyAccess != board.ReplyAccessAll {
				t.Errorf("%s 的发帖权限：%s %s", b.Name, b.ThreadAccess, b.ReplyAccess)
			}
		}
		for _, name := range c.private {
			if !staff[name] {
				t.Errorf("%s 该只有版主看得到：%v", name, staff)
			}
		}
		if len(staff) >= len(bs) {
			t.Errorf("公开的版块也藏起来了：%v", staff)
		}
		// 旧论坛的分区跟着过来，子版块和上级在同一个分区。
		secs, err := s.Sections(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if c.section == "" && len(secs) != 0 || c.section != "" && (len(secs) != 1 || secs[0].Name != c.section) {
			t.Errorf("分区：%v", secs)
		}
		for id, name := range c.threads {
			th, err := s.DB().Thread.Query().Where(thread.ID(id)).WithBoard().Only(ctx)
			if err != nil || th.Edges.Board.Name != name {
				t.Errorf("主题 %d 该在 %s 里：%+v %v", id, name, th, err)
			}
		}
		in := 0
		for _, b := range bs {
			if b.SectionID != 0 {
				in++
			}
		}
		if in != c.in {
			t.Errorf("在分区里的有 %d 个版块，该是 %d 个", in, c.in)
		}
	}
}

// X5 的库：楼层表多了 content 列，新编辑器发的帖子正文在里面，message 只有一句摘要；老主题存档在 forum_thread_1 里。
// content 的样子是从真的 X5.0 库里抄的。
func TestImportDiscuzX5(t *testing.T) {
	ctx := context.Background()
	mdb := loadFixture(t, "discuz")
	wrap := func(ext string, blocks string) string {
		in, err := json.Marshal(`{"time":1,"blocks":[` + blocks + `],"version":"2.31.7"}`)
		if err != nil {
			t.Fatal(err)
		}
		return `{"type": "json", "editor": "jsonEditor", "extend": ` + ext + `, "content": ` + string(in) + `}`
	}
	locked := wrap("[]", `{"type":"paragraph","data":{"text":"都能看 a[b]c"}},{"type":"paragraph","data":{"text":"密码 5678"},"tunes":{"hideTune":{"hide":true}}},{"type":"paragraph","data":{"text":"付费 9999"},"tunes":{"payTune":{"pay":true,"credits":5}}}`)
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{"ALTER TABLE pre_forum_post ADD content JSON DEFAULT NULL", nil},
		{"ALTER TABLE pre_common_member ADD loginname char(50) NOT NULL DEFAULT ''", nil},
		{"UPDATE pre_common_member SET loginname = IF(uid = 2, 'yemaozi', username)", nil},
		{"CREATE TABLE pre_common_setting (skey varchar(255) NOT NULL DEFAULT '', svalue text NOT NULL, PRIMARY KEY (skey))", nil},
		{"INSERT INTO pre_common_setting VALUES ('ftp', ?)", []any{`a:3:{s:2:"on";s:1:"1";s:9:"attachurl";s:23:"https://oss.example.com";s:7:"hideurl";s:1:"0";}`}},
		{"INSERT INTO pre_forum_attachment (aid, tid, pid, uid, tableid) VALUES (900, 50, 503, 1, 3)", nil},
		{"INSERT INTO pre_forum_attachment_3 (aid, tid, pid, uid, filename, attachment, remote, isimage) VALUES (900, 50, 503, 1, '图.png', '202612/25/a.png', 1, 1)", nil},
		{"INSERT INTO pre_forum_post (pid, fid, tid, first, author, authorid, dateline, message, content, position) VALUES (503, 2, 50, 0, '阿猫', 1, 1500000300, '', ?, 4)", []any{wrap("[]", `{"type":"image","data":{"file":{"aid":900,"remote":1,"directory":"forum","url":"202612/25/a.png"},"caption":"说明"}},{"type":"columns","data":{"cols":[{"blocks":[{"type":"attaches","data":{"title":"资料","file":{"aid":901,"remote":0,"directory":"forum","url":"202612/25/b.zip"}}}]}]}}`)}},
		{"CREATE TABLE pre_forum_thread_1 LIKE pre_forum_thread", nil},
		{"INSERT INTO pre_forum_thread_1 (tid, fid, posttableid, author, authorid, subject, dateline, displayorder, closed, digest) VALUES (50, 2, 0, '阿猫', 1, '存档了的老主题', 1500000000, 0, 0, 0)", nil},
		{"INSERT INTO pre_forum_post (pid, fid, tid, first, author, authorid, dateline, message, content, position) VALUES (500, 2, 50, 1, '阿猫', 1, 1500000000, ?, ?, 1)", []any{"都能看;密码 5678;付费 9999;", locked}},
		{"INSERT INTO pre_forum_post (pid, fid, tid, first, author, authorid, dateline, message, content, position) VALUES (501, 2, 50, 0, '阿猫', 1, 1500000100, ?, ?, 2)", []any{"", wrap(`{"quote_default":"[quote]引用的话[/quote]"}`, `{"type":"paragraph","data":{"text":"新的回帖"}}`)}},
		{"INSERT INTO pre_forum_post (pid, fid, tid, first, author, authorid, dateline, message, content, position) VALUES (502, 2, 50, 0, '阿猫', 1, 1500000200, ?, ?, 3)", []any{"[b]老编辑器[/b]\x00\x00\x00插件的数据", `{"type": "text", "editor": "default", "extend": [], "content": "{}"}`}},
	} {
		if _, err := mdb.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	src, err := NewDiscuz(ctx, mdb, "", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	s, rep := importInto(t, src, Options{BaseURL: "https://bbs.example.com"})
	if rep.OldLogin != 1 {
		t.Errorf("登录名和名字不一样的有 1 个，报告写的是 %d", rep.OldLogin)
	}
	if got := floors(t, s.DB(), 50); !slices.Equal(got, []string{"500:阿猫", "501:阿猫", "502:阿猫", "503:阿猫"}) {
		t.Fatalf("存档了的主题：%v", got)
	}
	// 第一遍就要认得出哪几层有藏着的内容，写法不一样的也认
	hidden := map[int]bool{}
	for i, v := range []string{"false", "0", "true", "1", `"1"`} {
		if _, err := mdb.Exec("INSERT INTO pre_forum_post (pid, fid, tid, first, author, authorid, dateline, message, content, position) VALUES (?, 2, 50, 0, '阿猫', 1, 1500000400, '', ?, ?)", 510+i, wrap("[]", `{"type":"paragraph","data":{"text":"字"},"tunes":{"hideTune":{"hide":`+v+`}}}`), 10+i); err != nil {
			t.Fatal(err)
		}
	}
	if err := src.Posts(ctx, false, func(p Post) error { hidden[p.ID] = p.Hide; return nil }); err != nil {
		t.Fatal(err)
	}
	if !hidden[500] || hidden[501] || hidden[502] || hidden[510] || hidden[511] || !hidden[512] || !hidden[513] || !hidden[514] {
		t.Errorf("有没有藏着的内容：%v", hidden)
	}
	for id, want := range map[int]string{
		500: "都能看 a\\[b\\]c\n\n:::hide\n密码 5678\n:::\n\n:::hide\n付费 9999\n:::",
		501: "> 引用的话\n\n新的回帖",
		502: "**老编辑器**",
		503: "![](https://oss.example.com/forum/202612/25/a.png)\n说明\n\n[b.zip](https://bbs.example.com/data/attachment/forum/202612/25/b.zip)",
	} {
		if md, _ := body(t, s.DB(), id); md != want {
			t.Errorf("楼层 %d：\n%s\n应该是\n%s", id, md, want)
		}
	}
	th := s.DB().Thread.GetX(ctx, 50)
	if b := s.DB().Board.GetX(ctx, th.BoardID); !b.ReplyToView {
		t.Error("有藏起来的内容，版块要打开回复可见")
	}
}
