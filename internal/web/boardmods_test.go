package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/forum"
)

// TestBoardModPages 测网页上的版块版主：后台修改版块页的版主名单（添加、出错、撤掉）、后台版块列表、
// 版块页顶上的版主、个人主页的"管理"一行、帖子页的"本版版主"和版务菜单、举报队列能进管理日志不能进，
// 匿名版块里本版版主看得到代号背后是谁。
func TestBoardModPages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	reg := func(name string) *http.Client {
		c := e.client(false)
		res, _ := e.do(c, "POST", "/register", url.Values{"username": {name}, "email": {name + "@example.com"}, "password": {"password-" + name}}, nil)
		expect(t, res, http.StatusSeeOther)
		return c
	}
	admin := reg("站长") // 第一个注册的是管理员
	alice, bob, guest := reg("alice"), reg("bob"), e.client(false)
	reg("carol")
	au, cu := mustUser(t, e, "alice"), mustUser(t, e, "carol")
	boards, err := e.svc.Boards(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b, b2 := boards[0], boards[1]
	modsPath := "/admin/boards/" + strconv.Itoa(b.ID) + "/mods"
	editPath := "/admin/boards/" + strconv.Itoa(b.ID)

	// ---- 后台分配 ----
	_, page := e.do(admin, "GET", editPath, nil, nil)
	contains(t, "修改版块页的版主名单", page, `id="mods"`, "这个版块还没有版块版主", `action="`+modsPath+`"`, `name="op" value="add"`, "0/20")
	res, _ := e.do(bob, "POST", modsPath, url.Values{"op": {"add"}, "username": {"bob"}}, nil)
	expect(t, res, http.StatusForbidden)
	res, page = e.do(admin, "POST", modsPath, url.Values{"op": {"add"}, "username": {"nobody"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "没有这个人", page, `<p class="field-err" role="alert">没有这个用户。</p>`, `value="nobody"`, `aria-invalid`)
	res, page = e.do(admin, "POST", modsPath, url.Values{"op": {"add"}, "username": {"站长"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "管理员不用加", page, "全站版主和管理员本来就管所有版块")
	res, _ = e.do(admin, "POST", modsPath, url.Values{"op": {"bogus"}, "username": {"alice"}}, nil)
	expect(t, res, http.StatusBadRequest)
	for _, name := range []string{"alice", "carol"} {
		res, _ = e.do(admin, "POST", modsPath, url.Values{"op": {"add"}, "username": {" " + name + " "}}, nil)
		expect(t, res, http.StatusSeeOther)
		if loc := res.Header.Get("Location"); loc != editPath+"#mods" {
			t.Fatalf("加完应回到版主名单，得到 %s", loc)
		}
	}
	// carol 再管一个版块，名单里写着还管另外几个。
	if _, err := e.svc.SetBoardMod(ctx, mustUser(t, e, "站长"), b2.ID, cu, true); err != nil {
		t.Fatal(err)
	}
	_, page = e.do(admin, "GET", editPath, nil, nil)
	contains(t, "加完以后的名单", page, `<b>alice</b>`, `<b>carol</b>`, "还管另外 1 个版块", "2/20", `name="op" value="remove"`)
	// 撤掉 carol。
	res, _ = e.do(admin, "POST", modsPath, url.Values{"op": {"remove"}, "username": {"carol"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if mods, _ := e.svc.BoardMods(ctx, b.ID); len(mods) != 1 || mods[0].Username != "alice" {
		t.Fatalf("撤掉 carol 以后的版主：%d", len(mods))
	}
	// 后台版块列表多了一栏版主。
	_, page = e.do(admin, "GET", "/admin/boards", nil, nil)
	contains(t, "后台版块列表", page, `<span class="admin-bmods"><a href="/u/alice">alice</a>`)
	// 管理日志里记着。
	_, page = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "管理日志", page, "任命版块版主", "撤销版块版主")

	// ---- 版块页、个人主页 ----
	_, page = e.do(guest, "GET", "/b/"+b.Slug, nil, nil)
	contains(t, "版块页的版主", page, `class="board-mods-line"`, `<a class="board-mod" href="/u/alice">`)
	_, page = e.do(guest, "GET", "/b/"+b2.Slug, nil, nil)
	contains(t, "carol 管的另一个版块", page, `<a class="board-mod" href="/u/carol">`)
	if strings.Contains(page, `href="/u/alice"`) {
		t.Fatal("alice 不管这个版块")
	}
	_, page = e.do(guest, "GET", "/u/alice", nil, nil)
	contains(t, "个人主页的管理一行", page, `class="profile-modof"`, `href="/b/`+b.Slug+`">`+b.Name+`</a>`)
	if strings.Contains(page, ">版块版主</span>") {
		t.Fatal("个人主页已经有管理一行，名字旁边不再标版块版主")
	}

	// ---- 帖子页 ----
	mine, err := e.svc.CreateThreadIn(ctx, cu, forum.ThreadInput{BoardID: b.ID, Title: "本版的主题", Body: "正文"})
	if err != nil {
		t.Fatal(err)
	}
	// 别的版块的主题由 bob 发（carol 是那个版块的版主，她发的帖子会标"本版版主"）。
	other, err := e.svc.CreateThreadIn(ctx, mustUser(t, e, "bob"), forum.ThreadInput{BoardID: b2.ID, Title: "别的版块的主题", Body: "正文"})
	if err != nil {
		t.Fatal(err)
	}
	for _, th := range []int{mine.ID, other.ID} {
		if _, err := e.svc.Reply(ctx, au, th, "alice 说两句", 0); err != nil {
			t.Fatal(err)
		}
	}
	minePath, otherPath := "/t/"+strconv.Itoa(mine.ID), "/t/"+strconv.Itoa(other.ID)
	_, page = e.do(guest, "GET", minePath, nil, nil)
	contains(t, "本版版主标记", page, `<span class="badge badge-bmod">本版版主</span>`)
	_, page = e.do(guest, "GET", otherPath, nil, nil)
	if strings.Contains(page, "本版版主") || strings.Contains(page, "版块版主") {
		t.Fatal("alice 在别的版块里和普通成员一样")
	}
	_, page = e.do(alice, "GET", minePath, nil, nil)
	contains(t, "本版的版务菜单", page, `action="`+minePath+`/mod"`)
	_, page = e.do(alice, "GET", otherPath, nil, nil)
	if strings.Contains(page, `action="`+otherPath+`/mod"`) {
		t.Fatal("别的版块没有版务菜单")
	}
	res, _ = e.do(alice, "POST", minePath+"/mod", url.Values{"action": {"pin"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if th, _ := e.svc.Thread(ctx, mine.ID); !th.Pinned {
		t.Fatal("alice 应该置顶了本版的主题")
	}
	res, _ = e.do(alice, "POST", otherPath+"/mod", url.Values{"action": {"pin"}}, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(bob, "POST", minePath+"/mod", url.Values{"action": {"unpin"}}, nil)
	expect(t, res, http.StatusForbidden)

	// ---- 版务页 ----
	_, page = e.do(alice, "GET", "/", nil, nil)
	contains(t, "导航上的版务", page, `href="/admin/reports"`)
	_, page = e.do(bob, "GET", "/", nil, nil)
	if strings.Contains(page, `href="/admin/reports"`) {
		t.Fatal("普通成员没有版务入口")
	}
	res, page = e.do(alice, "GET", "/admin/reports", nil, nil)
	expect(t, res, http.StatusOK)
	if strings.Contains(page, `href="/admin/log"`) || strings.Contains(page, `href="/admin/bans"`) {
		t.Fatal("版块版主的版务页没有管理日志和处罚名单")
	}
	for _, p := range []string{"/admin/log", "/admin/bans", "/admin", editPath} {
		res, _ = e.do(alice, "GET", p, nil, nil)
		expect(t, res, http.StatusForbidden)
	}
	res, _ = e.do(alice, "POST", "/u/bob/restrict", url.Values{"kind": {"mute"}, "duration": {"1d"}}, nil)
	expect(t, res, http.StatusForbidden)

	// ---- 匿名版块 ----
	hole, err := e.svc.CreateBoardIn(ctx, forum.BoardInput{Slug: "hole", Name: "树洞", Color: "teal", Anonymous: true})
	if err != nil {
		t.Fatal(err)
	}
	ht, err := e.svc.CreateThreadIn(ctx, cu, forum.ThreadInput{BoardID: hole.ID, Title: "不方便署名", Body: "说点心里话"})
	if err != nil {
		t.Fatal(err)
	}
	holePath := "/t/" + strconv.Itoa(ht.ID)
	_, page = e.do(alice, "GET", holePath, nil, nil)
	if strings.Contains(page, "badge-real") {
		t.Fatal("不管树洞的版块版主看不到代号背后是谁")
	}
	res, _ = e.do(admin, "POST", "/admin/boards/"+strconv.Itoa(hole.ID)+"/mods", url.Values{"op": {"add"}, "username": {"alice"}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, page = e.do(alice, "GET", holePath, nil, nil)
	contains(t, "树洞的版主看匿名帖", page, `>实为 carol</a>`)
	_, page = e.do(bob, "GET", holePath, nil, nil)
	if strings.Contains(page, "carol") {
		t.Fatal("普通成员看不到代号背后是谁")
	}
}
