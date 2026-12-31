package web_test

import (
	"bytes"
	"context"
	"fmt"
	"image/color"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/s3/s3test"
)

func (e *env) stored(u string) bool {
	_, err := os.Stat(filepath.Join(e.cfg.UploadDir(), filepath.FromSlash(strings.TrimPrefix(u, "/uploads/"))))
	return err == nil
}

// purgeURLOf 从页面里找"彻底删除…"的地址。
func purgeURLOf(t *testing.T, html string) string {
	t.Helper()
	m := regexp.MustCompile(`href="(/admin/posts/purge\?[^"]+)"`).FindStringSubmatch(html)
	if m == nil {
		t.Fatal("页面上没有彻底删除")
	}
	return strings.ReplaceAll(m[1], "&amp;", "&")
}

// 从回收站彻底删除：先看到删什么、图留不留，删完图打不开、别处还在用的换成"图片已删除"。
func TestPurgePages(t *testing.T) {
	e := newEnv(t)
	admin, bob, mod := regUser(t, e, "boss"), regUser(t, e, "bob"), regUser(t, e, "guard")
	if err := e.db.User.Update().Where(user.Username("guard")).SetRole(user.RoleModerator).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	pic := func(r uint8) string {
		_, u := e.upload(bob, "a.png", testPNG(t, 40, 40, color.RGBA{r, 2, 3, 255}))
		return u.URL
	}
	mine, both := pic(1), pic(200)
	bad := e.postThread(bob, "身份证照片", "别人的 ![]("+mine+") ![]("+both+")")
	good := e.postThread(bob, "好好的帖子", "![]("+both+")")
	id := url.Values{"id": {strconv.Itoa(bad)}}

	res, _ := e.do(admin, "GET", "/admin/posts/purge", nil, nil) // 一个没选
	expect(t, res, http.StatusSeeOther)
	res, html := e.do(admin, "GET", "/admin/posts/purge?tab=bin&"+id.Encode(), nil, nil)
	expect(t, res, 200)
	contains(t, "没删的", html, "没有可彻底删除的内容", "只能彻底删除已在回收站中的内容")
	notContains(t, "没删的", html, "btn-danger")
	res, _ = e.do(admin, "POST", "/admin/posts", url.Values{"id": id["id"], "action": {"delete"}}, nil)
	expect(t, res, http.StatusSeeOther)

	// 版主看得到回收站，能恢复，不能彻底删除。
	_, html = e.do(mod, "GET", "/admin/posts?tab=bin", nil, nil)
	contains(t, "版主的回收站", html, "身份证照片", "2 张图", `value="restore"`)
	notContains(t, "版主的回收站", html, "/admin/posts/purge", "彻底删除")
	_, html = e.do(mod, "GET", fmt.Sprintf("/t/%d", bad), nil, nil)
	notContains(t, "版主看删掉的主题", html, "/admin/posts/purge")
	for _, m := range []string{"GET", "POST"} {
		res, _ = e.do(mod, m, "/admin/posts/purge?tab=bin&"+id.Encode(), id, nil)
		expect(t, res, http.StatusForbidden)
	}

	_, html = e.do(admin, "GET", "/admin/posts?tab=bin", nil, nil)
	contains(t, "回收站", html, "2 张图", `formaction="/admin/posts/purge"`, "彻底删除仅管理员可用")
	_, html = e.do(admin, "GET", fmt.Sprintf("/t/%d", bad), nil, nil)
	res, html = e.do(admin, "GET", purgeURLOf(t, html), nil, nil)
	expect(t, res, 200)
	contains(t, "确认页", html, "彻底删除这个主题？", "身份证照片", "2 张，删除 1 张、保留 1 张", "另有 1 处正在使用", "《好好的帖子》", `name="also"`, "删除后无法找回", mine, both)
	also := regexp.MustCompile(`name="also" value="([0-9a-f]+)"`).FindStringSubmatch(html)
	if also == nil || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("没有勾选框，或者让浏览器存着了", res.Header)
	}

	// 先不勾：只有这里用的删掉，别处用着的还在。
	form := url.Values{"tab": {"bin"}, "id": id["id"], "back": {"/admin/posts?tab=bin&author=bob"}}
	res, _ = e.do(admin, "POST", "/admin/posts/purge", form, nil)
	expect(t, res, http.StatusSeeOther)
	to := res.Header.Get("Location")
	contains(t, "删完回去", to, "/admin/posts?", "author=bob", "done=1", "purged=1")
	_, html = e.do(admin, "GET", to, nil, nil)
	contains(t, "删完的回收站", html, "已彻底删除 1 个。", "回收站中没有符合条件的帖子")
	notContains(t, "删完的回收站", html, "未能删除")
	if e.stored(mine) || !e.stored(both) {
		t.Fatalf("只有这里用的 %v，别处还用的 %v", e.stored(mine), e.stored(both))
	}
	for _, c := range []*http.Client{admin, bob, mod} {
		res, _ = e.do(c, "GET", fmt.Sprintf("/t/%d", bad), nil, nil)
		expect(t, res, http.StatusNotFound)
	}
	res, body := e.do(bob, "GET", mine, nil, map[string]string{"Accept-Language": "en"})
	if expect(t, res, 200); res.Header.Get("Content-Type") != "image/svg+xml; charset=utf-8" || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatal(res.Header)
	}
	contains(t, "占位图", body, "<svg", "Image deleted")
	res, _ = e.do(bob, "GET", strings.Replace(mine, "/20", "/19", 1)[:len(mine)-6]+"aa.png", nil, nil) // 从来没有过的还是 404
	expect(t, res, http.StatusNotFound)
	res, _ = e.do(bob, "GET", both, nil, nil)
	expect(t, res, 200)

	// 搬家、放回旧的图片目录，文件又回来了：再删一次，别的不碰。
	at := filepath.Join(e.cfg.UploadDir(), filepath.FromSlash(strings.TrimPrefix(mine, "/uploads/")))
	if err := os.WriteFile(at, testPNG(t, 40, 40, color.RGBA{1, 2, 3, 255}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.web.PurgeStray(t.Context()); err != nil || e.stored(mine) || !e.stored(both) {
		t.Fatal("又冒出来的没删掉，或者删多了", err)
	}

	// 同一张图又传上来：算新的，打得开。
	if pic(1) != mine || !e.stored(mine) {
		t.Fatal("又传上来的没存下来")
	}
	if err := e.web.PurgeStray(t.Context()); err != nil || !e.stored(mine) {
		t.Fatal("又传上来的不该再删", err)
	}
	res, _ = e.do(bob, "GET", mine, nil, nil)
	expect(t, res, 200)

	// 日志里不写标题。
	_, html = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "管理日志", html, "彻底删除主题", fmt.Sprintf("#%d", bad))
	notContains(t, "管理日志", html, "身份证照片", fmt.Sprintf(`href="/t/%d"`, bad))

	// 楼层：勾上别处也在用的图；删完回到那一楼，原处写一句，别处的图换成占位的。
	th := fmt.Sprintf("/t/%d", good)
	other := e.postThread(bob, "另外一个帖子", "暂无图片")
	res, _ = e.do(bob, "POST", fmt.Sprintf("/t/%d/reply", other), url.Values{"body": {"机密 ![](" + both + ")"}}, nil)
	expect(t, res, http.StatusSeeOther)
	to = fmt.Sprintf("/t/%d", other)
	_, html = e.do(admin, "GET", to, nil, nil)
	dels := regexp.MustCompile(`action="(/p/\d+/delete)"`).FindAllStringSubmatch(html, -1)
	res, _ = e.do(admin, "POST", dels[len(dels)-1][1], nil, nil)
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(admin, "GET", to, nil, nil)
	res, html = e.do(admin, "GET", purgeURLOf(t, html), nil, nil)
	expect(t, res, 200)
	contains(t, "楼层的确认页", html, "彻底删除这层楼？", "《另外一个帖子》2 楼", "1 张，其他位置仍在使用，全部保留", "其他楼层引用过的内容", "楼层号和作者的名字")
	form = url.Values{"also": {also[1]}}
	for _, m := range regexp.MustCompile(`type="hidden" name="(tab|back|id)" value="([^"]+)"`).FindAllStringSubmatch(html, -1) {
		form.Set(m[1], m[2])
	}
	res, _ = e.do(admin, "POST", "/admin/posts/purge", form, nil)
	expect(t, res, http.StatusSeeOther)
	if got := res.Header.Get("Location"); got != to+"#f2" {
		t.Fatal("应该回到那一楼：", got)
	}
	_, html = e.do(admin, "GET", to, nil, nil)
	contains(t, "彻底删了的楼层", html, "本楼内容已彻底删除。", "boss 彻底删除")
	notContains(t, "彻底删了的楼层", html, "机密", "原内容", "/admin/posts/purge", "/restore")
	_, html = e.do(bob, "GET", to, nil, nil)
	contains(t, "别人看彻底删了的楼层", html, "本楼内容已彻底删除。")
	notContains(t, "别人看彻底删了的楼层", html, "boss 彻底删除")
	if _, html = e.do(bob, "GET", th, nil, nil); !strings.Contains(html, both) || e.stored(both) {
		t.Fatal("别处的正文不动，图没了")
	}
	res, body = e.do(bob, "GET", both, nil, nil)
	expect(t, res, 200)
	contains(t, "占位图", body, "图片已删除")
	_, html = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "管理日志", html, "彻底删除楼层", "另外一个帖子")
}

// 图存在对象存储里，还有异地备份：都要删。桶里一时删不掉的说一声，过一会儿再试。
func TestPurgeRemote(t *testing.T) {
	bucket, spare := s3test.New(), s3test.New()
	t.Cleanup(bucket.Close)
	t.Cleanup(spare.Close)
	for k, v := range map[string]string{
		"SUNKENSTAR_S3_ACCESS_KEY_ID": bucket.AccessKey, "SUNKENSTAR_S3_SECRET_ACCESS_KEY": bucket.SecretKey,
		"SUNKENSTAR_BACKUP_S3_ACCESS_KEY_ID": spare.AccessKey, "SUNKENSTAR_BACKUP_S3_SECRET_ACCESS_KEY": spare.SecretKey,
	} {
		t.Setenv(k, v)
	}
	e := newEnvArgs(t, "--upload-storage", "s3", "--s3-endpoint", bucket.URL, "--s3-region", "auto", "--s3-bucket", bucket.Bucket, "--s3-public-url", "https://pic.example.com",
		"--backup-s3-endpoint", spare.URL, "--backup-s3-region", "auto", "--backup-s3-bucket", spare.Bucket)
	admin := regUser(t, e, "alice")
	_, up := e.upload(admin, "a.png", testPNG(t, 40, 40, color.RGBA{1, 2, 3, 255}))
	key := strings.TrimPrefix(up.URL, "/uploads/")
	old := "backups/uploads/" + key
	if err := spare.Client().PutBytes(t.Context(), old, []byte("以前备份过去的"), nil); err != nil {
		t.Fatal(err)
	}
	th := strconv.Itoa(e.postThread(admin, "对象存储里的图", "![]("+up.URL+")"))
	res, _ := e.do(admin, "POST", "/admin/posts", url.Values{"id": {th}, "action": {"delete"}}, nil)
	expect(t, res, http.StatusSeeOther)
	bucket.SetFail("DELETE", http.StatusServiceUnavailable)
	res, _ = e.do(admin, "POST", "/admin/posts/purge", url.Values{"tab": {"bin"}, "id": {th}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, html := e.do(admin, "GET", res.Header.Get("Location"), nil, nil)
	contains(t, "没删掉", html, "已彻底删除 1 个。", "还有 1 个文件未能删除")
	res, body := e.do(e.client(false), "GET", up.URL, nil, nil) // 桶里还在，也不给看了
	expect(t, res, 200)
	contains(t, "占位图", body, "<svg")
	bucket.SetFail("DELETE", 0)
	<-e.web.StartPurge(t.Context(), true)
	_, html = e.do(admin, "GET", "/admin/posts?tab=bin", nil, nil)
	notContains(t, "删掉了", html, "未能删除")
	if _, ok := bucket.Object(key); ok {
		t.Error("桶里还有")
	}
	if _, ok := spare.Object(old); ok {
		t.Error("异地备份里还有")
	}
}

// 彻底删除以后，数据库的文件里也找不到原来的字：WAL、空出来的地方都算。
func TestPurgeFile(t *testing.T) {
	e := newEnv(t)
	if e.cfg.DBDriver != "sqlite" {
		t.Skip("只有 SQLite 的文件归论坛管")
	}
	ctx := context.Background()
	c := regUser(t, e, "阿猫")
	boss := mustUser(t, e, "阿猫")
	bd := mustBoard(t, e)
	var ids []string
	for i := range 6 { // 长短不一，占一页的、占好几页的都有
		th, err := e.svc.CreateThread(ctx, boss, bd, "机密标题", strings.Repeat("机密正文。", 1+i*400))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Reply(ctx, boss, th.ID, "机密回复", 0); err != nil {
			t.Fatal(err)
		}
		if i%2 == 0 {
			p, err := e.svc.PostAt(ctx, th.ID, 1)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.svc.EditPost(ctx, boss, p.ID, "机密新标题", strings.Repeat("机密新正文。", 900)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := e.svc.DeleteThread(ctx, boss, th.ID, ""); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, strconv.Itoa(th.ID))
	}
	left := func() (n int) {
		t.Helper()
		for _, f := range []string{e.cfg.DBDSN, e.cfg.DBDSN + "-wal"} {
			b, err := os.ReadFile(f)
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			n += bytes.Count(b, []byte("机密"))
		}
		return n
	}
	if left() == 0 {
		t.Fatal("删以前就没有，测不出来")
	}
	res, _ := e.do(c, "POST", "/admin/posts/purge", url.Values{"tab": {"bin"}, "id": ids}, nil)
	expect(t, res, http.StatusSeeOther)
	if n := left(); n != 0 {
		t.Errorf("文件里还有 %d 处", n)
	}
}
