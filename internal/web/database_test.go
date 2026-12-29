package web_test

import (
	"net/http"
	"strings"
	"testing"
)

// 后台"数据库"：小站说够用，超过一百万条帖子提醒换 PostgreSQL，概况里也有；只有管理员能看。
func TestDatabasePage(t *testing.T) {
	e, admin := confEnv(t)
	alice := regUser(t, e, "alice")
	res, _ := e.do(alice, "GET", "/admin/database", nil, nil)
	expect(t, res, http.StatusForbidden)
	if res, _ = e.do(e.client(false), "GET", "/admin/database", nil, nil); res.StatusCode == http.StatusOK {
		t.Error("没登录的也能看")
	}

	res, html := e.do(admin, "GET", "/admin/database", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "数据库页", html, "现在这样就够用", `href="/admin/database"`, "SQLite 就够", "想提前换成 PostgreSQL", "还没有 PostgreSQL？看怎么装", "sudo apt install -y postgresql", `action="/admin/database/move"`, "开始复制", "复制几分钟就好")
	_, html = e.do(admin, "GET", "/admin", nil, nil)
	contains(t, "概况", html, `href="/admin/database"`)
	if strings.Contains(html, "该换成 PostgreSQL 了") {
		t.Error("小站不用提醒")
	}
	if _, html = e.do(admin, "GET", "/admin/find?q=postgres", nil, nil); !strings.Contains(html, `href="/admin/database"`) {
		t.Error("找设置里搜 postgres 找不到这一页")
	}

	// 帖子多了。
	id := mustReplyThread(t, e, 1)
	if _, err := e.db.ExecContext(t.Context(), `UPDATE threads SET reply_count = 1500000 WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	e.web.ForgetCaches()
	_, html = e.do(admin, "GET", "/admin/database", nil, nil)
	contains(t, "大站的数据库页", html, "该换成 PostgreSQL 了", "现在 150 万条", "开着论坛换过去", "新数据库的连接信息")
	if strings.Contains(html, "现在这样就够用") {
		t.Error("该换了还说够用")
	}
	_, html = e.do(admin, "GET", "/admin", nil, nil)
	contains(t, "大站的概况", html, "该换成 PostgreSQL 了")
}
