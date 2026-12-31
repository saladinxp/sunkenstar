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
	contains(t, "数据库页", html, "当前配置足够使用", `href="/admin/database"`, "使用 SQLite 即可", "需要提前更换为 PostgreSQL", "尚无 PostgreSQL？查看安装方法", "sudo apt install -y postgresql", `action="/admin/database/move"`, "开始复制", "复制只需几分钟")
	_, html = e.do(admin, "GET", "/admin", nil, nil)
	contains(t, "概况", html, `href="/admin/database"`)
	if strings.Contains(html, "建议更换为 PostgreSQL") {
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
	contains(t, "大站的数据库页", html, "建议更换为 PostgreSQL", "当前 150 万条", "在线更换数据库", "新数据库的连接信息")
	if strings.Contains(html, "当前配置足够使用") {
		t.Error("该换了还说够用")
	}
	_, html = e.do(admin, "GET", "/admin", nil, nil)
	contains(t, "大站的概况", html, "建议更换为 PostgreSQL")
}
