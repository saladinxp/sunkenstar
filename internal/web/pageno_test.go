package web_test

import (
	"strings"
	"testing"
)

// 地址里的页数大得离谱时，乘上一页几个就溢出成负的：PostgreSQL 报错，SQLite 当成第 1 页。都要当成很后面的一页。
func TestHugePage(t *testing.T) {
	e := newEnv(t)
	c := e.signup(t, "站长")
	u := mustUser(t, e, "站长")
	if _, err := e.svc.AdjustCoins(t.Context(), u, u.ID, 5, "流水里要有一笔"); err != nil {
		t.Fatal(err)
	}
	_, first := e.do(c, "GET", "/wallet", nil, nil)
	res, huge := e.do(c, "GET", "/wallet?page=9223372036854775807", nil, nil)
	expect(t, res, 200)
	const row = `class="cl-list"`
	if !strings.Contains(first, row) {
		t.Fatal("钱包里没有流水，这个测试测不出东西")
	}
	if strings.Contains(huge, row) {
		t.Error("页数溢出，又回到了第 1 页")
	}
}
