package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/forum"
)

func signUp(e *env, name string) *http.Client {
	c := e.client(true)
	e.do(c, "POST", "/register", url.Values{"username": {name}, "email": {name + "@example.com"}, "password": {"password-1"}}, nil)
	return c
}

func TestMovePage(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin, alice := signUp(e, "boss"), signUp(e, "alice")
	guest := e.client(true)
	id := openThread(e, alice, "周末去哪玩", "求推荐")
	path := "/t/" + strconv.Itoa(id)
	for _, body := range []string{"去爬山", "说到这个，谁修过相机", "相机我会修", "多少钱", "爬山加一"} {
		e.do(alice, "POST", path+"/reply", url.Values{"body": {body}}, nil)
	}
	th, _ := e.svc.Thread(ctx, id)
	posts, _ := e.svc.Posts(ctx, th, 1)

	// 只有版主看得到、打得开；没登录的去登录页。
	_, html := e.do(alice, "GET", path, nil, nil)
	if strings.Contains(html, path+"/move") {
		t.Fatal("普通人不该看到拆帖的入口")
	}
	res, _ := e.do(alice, "GET", path+"/move", nil, nil)
	expect(t, res, http.StatusForbidden)
	_, html = e.do(admin, "GET", path, nil, nil)
	if !strings.Contains(html, path+`/move?floors=3"`) || strings.Contains(html, path+`/move?floors=1"`) || !strings.Contains(html, path+`/move"`) {
		t.Fatal("版主该看到拆帖的入口，1 楼没有")
	}

	// 从楼层点进来，那一层勾好了。
	res, html = e.do(admin, "GET", path+"/move?floors=3", nil, nil)
	expect(t, res, 200)
	if !strings.Contains(html, `name="f" value="3" checked`) || strings.Contains(html, `name="f" value="1"`) || !strings.Contains(html, "相机我会修") {
		t.Fatal("拆帖的页面不对")
	}
	// 没挑、没填标题：留在页面上说清楚，勾过的还在。
	res, html = e.do(admin, "POST", path+"/move", url.Values{"act": {"new"}, "title": {"修相机"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(html, "没有选到能移走的楼层") || !strings.Contains(html, `value="修相机"`) {
		t.Fatal("没说没挑楼层，或者标题丢了")
	}
	res, html = e.do(admin, "POST", path+"/move", url.Values{"act": {"new"}, "floors": {"x"}, "f": {"4"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(html, "楼层写得不对") || !strings.Contains(html, `name="f" value="4" checked`) {
		t.Fatal("没说楼层写得不对，或者勾的丢了")
	}

	// 拆成新帖子：文本框和勾的合在一起。原来的地方连成一行，能点过去；新帖子里说从哪来。
	res, html = e.do(admin, "POST", path+"/move", url.Values{"act": {"new"}, "floors": {"3"}, "f": {"4", "5"}, "title": {"修相机"}, "board": {strconv.Itoa(th.BoardID)}}, nil)
	expect(t, res, 200)
	newPath := res.Request.URL.Path
	if newPath == path || !strings.Contains(html, "修相机") || !strings.Contains(html, "从“周末去哪玩”移来") || strings.Count(html, "从“周末去哪玩”移来") != 1 {
		t.Fatalf("拆出来的帖子不对：%s", newPath)
	}
	link := "/p/" + strconv.Itoa(posts[2].ID)
	_, html = e.do(guest, "GET", path, nil, nil)
	if strings.Count(html, "post-moved") != 1 || !strings.Contains(html, "3–5 楼移到了") || !strings.Contains(html, `href="`+link+`"`) || !strings.Contains(html, `id="f5"`) || strings.Contains(html, "相机我会修") {
		t.Fatal("原来的地方没写移到了哪里")
	}
	res, _ = e.do(guest, "GET", link, nil, nil)
	if res.Request.URL.Path != newPath {
		t.Fatalf("楼层的地址没转过去：%s", res.Request.URL)
	}
	_, html = e.do(alice, "GET", "/notifications", nil, nil)
	if !strings.Contains(html, "把你的发言移到了这个帖子") {
		t.Fatal("没通知作者")
	}
	_, html = e.do(admin, "GET", "/admin/log", nil, nil)
	if !strings.Contains(html, "移走楼层") {
		t.Fatal("管理日志里没有")
	}

	// 移到已有的帖子：先认一下是哪个，点了才动。认不出的说清楚。
	res, html = e.do(admin, "POST", path+"/move", url.Values{"act": {"old"}, "floors": {"2"}, "to": {"随便写的"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(html, "认不出是哪个帖子") {
		t.Fatal("没说认不出")
	}
	res, html = e.do(admin, "POST", path+"/move", url.Values{"act": {"old"}, "floors": {"2"}, "to": {e.srv.URL + newPath + "?page=1#f2"}}, nil)
	expect(t, res, 200)
	if !strings.Contains(html, "这 1 层楼要移到这个帖子") || !strings.Contains(html, "修相机") {
		t.Fatal("没让人认一下")
	}
	if n, _ := e.svc.Thread(ctx, atoiPath(newPath)); n.ReplyCount != 2 {
		t.Fatal("还没点确认就动了")
	}
	res, _ = e.do(admin, "POST", path+"/move", url.Values{"act": {"old"}, "floors": {"2"}, "to": {newPath}, "ok": {strings.TrimPrefix(newPath, "/t/")}}, nil)
	expect(t, res, 200)
	if n, _ := e.svc.Thread(ctx, atoiPath(newPath)); n.ReplyCount != 3 || res.Request.URL.Path != newPath {
		t.Fatal("点了确认没移过去")
	}

	// 不能把一个帖子并进另一个：页面上没有，照老的样子提交也不动。
	const back = `name="act" value="back"`
	_, html = e.do(admin, "GET", path+"/move", nil, nil)
	if strings.Contains(html, `value="merge"`) || strings.Contains(html, back) {
		t.Fatal("不是拆出来的帖子不该有别的")
	}
	res, _ = e.do(admin, "POST", path+"/move", url.Values{"act": {"merge"}, "to": {newPath}, "ok": {strings.TrimPrefix(newPath, "/t/")}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	res, _ = e.do(admin, "POST", path+"/move", url.Values{"act": {"back"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)

	// 拆出来的能整个放回去：旧地址自动转过去，各回各的位置，和没拆过一样。有人回了新的就没有按钮，说清楚为什么。
	e.do(admin, "POST", newPath+"/reply", url.Values{"body": {"专门来回这个的"}}, nil)
	_, html = e.do(admin, "GET", newPath+"/move", nil, nil)
	if !strings.Contains(html, "已经有人在这里回了新的") || strings.Contains(html, "放回去</button>") {
		t.Fatal("有人回了新的，不该还能放回去")
	}
	res, html = e.do(admin, "POST", newPath+"/move", url.Values{"act": {"back"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(html, `role="alert">已经有人在这里回了新的`) {
		t.Fatal("没说为什么放不回去")
	}
	nt, _ := e.svc.Thread(ctx, atoiPath(newPath))
	ps, _ := e.svc.Posts(ctx, nt, 1)
	if _, _, err := e.svc.DeletePost(ctx, ps[len(ps)-1].Edges.Author, ps[len(ps)-1].ID, ""); err != nil {
		t.Fatal(err)
	}
	_, html = e.do(admin, "GET", newPath+"/move", nil, nil)
	if !strings.Contains(html, back) || !strings.Contains(html, "放回去</button>") || !strings.Contains(html, "周末去哪玩") {
		t.Fatal("拆出来的帖子该能放回去")
	}
	res, html = e.do(admin, "POST", newPath+"/move", url.Values{"act": {"back"}}, nil)
	expect(t, res, 200)
	if res.Request.URL.Path != path || strings.Contains(html, "post-moved") || !strings.Contains(html, "相机我会修") {
		t.Fatalf("放回去以后：%s", res.Request.URL)
	}
	res, _ = e.do(guest, "GET", newPath, nil, nil)
	if res.Request.URL.Path != path || res.StatusCode != 200 {
		t.Fatalf("旧地址没转过去：%s %d", res.Request.URL, res.StatusCode)
	}
}

// 移到看不到的版块里去的，外人只看到"别的帖子"，标题不漏，地址是 404。
func TestMovedHidden(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin, alice := signUp(e, "boss"), signUp(e, "alice")
	id := openThread(e, alice, "周末去哪玩", "求推荐")
	path := "/t/" + strconv.Itoa(id)
	e.do(alice, "POST", path+"/reply", url.Values{"body": {"广告一条"}}, nil)
	b, err := e.svc.CreateBoardIn(ctx, forum.BoardInput{Slug: "staff", Name: "版务室", View: "staff"})
	if err != nil {
		t.Fatal(err)
	}
	res, _ := e.do(admin, "POST", path+"/move", url.Values{"act": {"new"}, "floors": {"2"}, "title": {"内部证据"}, "board": {strconv.Itoa(b.ID)}}, nil)
	expect(t, res, 200)
	hidden := res.Request.URL.Path
	_, html := e.do(alice, "GET", path, nil, nil)
	if strings.Contains(html, "内部证据") || strings.Contains(html, "/p/2\"") || !strings.Contains(html, "2 楼移到了") || !strings.Contains(html, "别的帖子") {
		t.Fatal("隐藏版块的标题漏出来了，或者没写移走了")
	}
	_, html = e.do(alice, "GET", "/notifications", nil, nil)
	if strings.Contains(html, "内部证据") {
		t.Fatal("通知里漏了标题")
	}
	res, _ = e.do(alice, "GET", "/p/2", nil, nil)
	expect(t, res, http.StatusNotFound)
	mergedBefore(t, e, id, atoiPath(hidden))
	res, _ = e.do(alice, "GET", path, nil, nil)
	expect(t, res, http.StatusNotFound)
}

// v0.9.4 能把一个帖子并进另一个，这个版本去掉了：已经并走的，旧地址照样转过去，楼层上写着从哪来。
func TestMergedBefore(t *testing.T) {
	e := newEnv(t)
	alice, guest := signUp(e, "alice"), e.client(true)
	from, to := openThread(e, alice, "怎么安装", "如题"), openThread(e, alice, "《沉星》怎么装", "求教程")
	mergedBefore(t, e, from, to)
	res, html := e.do(guest, "GET", "/t/"+strconv.Itoa(from), nil, nil)
	if res.StatusCode != 200 || res.Request.URL.Path != "/t/"+strconv.Itoa(to) {
		t.Fatalf("旧地址没转过去：%s %d", res.Request.URL, res.StatusCode)
	}
	if !strings.Contains(html, "<span>从“怎么安装”移来</span>") {
		t.Fatal("没写从哪来，或者带了打不开的链接")
	}
}

// mergedBefore 把主题 from 弄成 v0.9.4 并进主题 to 以后的样子（from 只有 1 楼）。
func mergedBefore(t *testing.T, e *env, from, to int) {
	t.Helper()
	ctx, db := context.Background(), e.svc.DB()
	op, err := db.Post.Query().Where(post.ThreadID(from), post.Floor(1)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b := db.Thread.GetX(ctx, to)
	db.Post.UpdateOne(op).SetThreadID(to).SetFloor(b.ReplyCount + 2).SetMovedFrom(from).ExecX(ctx)
	db.Thread.UpdateOne(b).AddReplyCount(1).ExecX(ctx)
	db.Thread.UpdateOneID(from).SetMovedTo(op.ID).SetDeletedAt(time.Now()).ExecX(ctx)
}

func openThread(e *env, c *http.Client, title, body string) int {
	boards, _ := e.svc.Boards(context.Background())
	res, _ := e.do(c, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {title}, "body": {body}}, nil)
	return atoiPath(res.Request.URL.Path)
}

func atoiPath(p string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(p, "/t/"))
	return n
}
