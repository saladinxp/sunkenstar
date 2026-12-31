package web_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/web"
)

// apiClient 拿着一个令牌调用开放接口。
type apiClient struct {
	e   *env
	tok string
}

type obj = map[string]any

func (a apiClient) raw(method, path, body string, head ...string) (*http.Response, string) {
	a.e.t.Helper()
	req, err := http.NewRequest(method, a.e.srv.URL+path, strings.NewReader(body))
	if err != nil {
		a.e.t.Fatal(err)
	}
	if a.tok != "" {
		req.Header.Set("Authorization", "Bearer "+a.tok)
	}
	for i := 0; i < len(head); i += 2 {
		req.Header.Set(head[i], head[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		a.e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

// call 调用一个接口，状态码要是 want，返回解开的 JSON。
func (a apiClient) call(want int, method, path string, args obj) obj {
	a.e.t.Helper()
	body := ""
	if args != nil {
		b, _ := json.Marshal(args)
		body = string(b)
	}
	res, got := a.raw(method, "/api/v1"+path, body)
	if res.StatusCode != want {
		a.e.t.Fatalf("%s %s：%d，应为 %d\n%s", method, path, res.StatusCode, want, got)
	}
	if ct := res.Header.Get("Content-Type"); ct != "application/json; charset=utf-8" {
		a.e.t.Errorf("%s %s 的 Content-Type：%q", method, path, ct)
	}
	out := obj{}
	if err := json.Unmarshal([]byte(got), &out); err != nil {
		a.e.t.Fatalf("%s %s 返回的不是 JSON：%v\n%s", method, path, err, got)
	}
	return out
}

// at 按路径取值，比如 at(m, "error", "fields", "name")。
func at(v any, path ...string) any {
	for _, k := range path {
		switch x := v.(type) {
		case obj:
			v = x[k]
		case []any:
			i, err := strconv.Atoi(k)
			if err != nil || i >= len(x) {
				return nil
			}
			v = x[i]
		default:
			return nil
		}
	}
	return v
}

func idOf(v any, path ...string) int { f, _ := at(v, path...).(float64); return int(f) }

func newToken(t *testing.T, e *env, name string, scopes ...string) apiClient {
	t.Helper()
	tok, _, err := e.svc.CreateAPIToken(context.Background(), mustUser(t, e, name), forum.APITokenInput{Name: strings.Join(append(scopes, "t"), "-"), Scopes: scopes, Days: 7})
	if err != nil {
		t.Fatal(err)
	}
	return apiClient{e, tok}
}

var apiTokenRe = regexp.MustCompile(`id="api-token" type="text" value="(sunkenstar_[A-Za-z0-9_-]{43})"`)

// 令牌页上的卡片：头像外面那圈是还剩多少，三天内到期的说一声，过期的排到最后。
func TestAPITokenCards(t *testing.T) {
	e := newEnvArgs(t, "--base-url", "https://forum.example.com")
	admin := regUser(t, e, "阿猫")
	for _, x := range [][2]string{{"一天的", "1"}, {"十天前的", "7"}, {"一直用的", "0"}, {"三十天的", "30"}} {
		if x[0] == "十天前的" {
			real := e.svc.Now
			e.svc.Now = func() time.Time { return real().AddDate(0, 0, -10) }
			if _, _, err := e.svc.CreateAPIToken(context.Background(), mustUser(t, e, "阿猫"), forum.APITokenInput{Name: x[0], Days: 7}); err != nil {
				t.Fatal(err)
			}
			e.svc.Now = real
			continue
		}
		res, _ := e.do(admin, "POST", "/admin/api", url.Values{"name": {x[0]}, "days": {x[1]}}, nil)
		expect(t, res, http.StatusOK)
	}
	_, page := e.do(admin, "GET", "/admin/api", nil, nil)
	list := page[strings.Index(page, `id="list"`):]
	list = list[:strings.Index(list, "</ul>")]
	cards := strings.Split(list, "<li ")[1:]
	if len(cards) != 4 {
		t.Fatalf("有 %d 张卡", len(cards))
	}
	contains(t, "最后一张", cards[3], "十天前的", "ak-old", "已过期", "删除")
	lacksText(t, "过期的没有那圈", cards[3], `class="on"`)
	for _, c := range cards[:3] {
		switch {
		case strings.Contains(c, "一天的"):
			contains(t, "一天的", c, "ak-soon", "后到期", "作废")
		case strings.Contains(c, "一直用的"):
			contains(t, "一直用的", c, "一直", `stroke-dasharray="100 100"`)
			lacksText(t, "一直用的", c, "ak-soon", "到期")
		default:
			contains(t, "三十天的", c, "三十天的", "后到期")
			lacksText(t, "三十天的", c, "ak-soon")
		}
	}
	contains(t, "三个数字", page, "3 天内到期", "已过期")
}

func TestAPITokenAdmin(t *testing.T) {
	e := newEnvArgs(t, "--base-url", "https://forum.example.com")
	admin := regUser(t, e, "阿猫")
	bob := regUser(t, e, "bob")

	res, _ := e.do(bob, "GET", "/admin/api", nil, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(bob, "POST", "/admin/api", url.Values{"name": {"x"}, "days": {"7"}}, nil)
	expect(t, res, http.StatusForbidden)

	res, page := e.do(admin, "GET", "/admin/api", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "空的", page, "暂无令牌", `value="AI助手"`, `name="as" value="own" checked`, `value="boards" checked`, `value="post" checked`, `href="/admin/api"`)
	lacksText(t, "空的", page, `value="moderate" checked`, "未使用 HTTPS")

	// 很久没确认过是本人：先输密码，勾的几样都带着。
	e.web.ForgetProofs()
	form := url.Values{"name": {"管家"}, "scope": {"boards", "post"}, "days": {"30"}}
	res, page = e.do(admin, "POST", "/admin/api", form, nil)
	expect(t, res, http.StatusForbidden)
	contains(t, "确认页", page, "生成 API 令牌", `name="scope" value="boards"`, `name="scope" value="post"`)
	form.Set("confirm_password", "password-阿猫")
	res, page = e.do(admin, "POST", "/admin/api", form, nil)
	expect(t, res, http.StatusOK)
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Error("显示令牌的页面不该缓存")
	}
	m := apiTokenRe.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("页面上没有令牌")
	}
	tok := m[1]
	contains(t, "刚生成", page, "https://forum.example.com/api/v1", "https://forum.example.com/api/mcp", "管理分区和版块；发帖、回帖。", "管家", "尚未使用")

	a := apiClient{e, tok}
	me := a.call(200, "GET", "/me", nil)
	if at(me, "user") != "阿猫" || at(me, "token_name") != "管家" || fmt.Sprint(at(me, "scopes")) != "[boards post]" {
		t.Fatal(me)
	}
	_, page = e.do(admin, "GET", "/admin/api", nil, nil)
	lacksText(t, "再打开", page, tok, "尚未使用")
	contains(t, "再打开", page, "…"+tok[len(tok)-4:])
	if strings.Contains(e.logs.String(), tok) {
		t.Error("日志里有令牌")
	}

	res, page = e.do(admin, "POST", "/admin/api", url.Values{"name": {""}, "days": {"8"}, "scope": {"moderate"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "填错了", page, "名称不能为空", "请选择有效期", `value="moderate" checked`)
	lacksText(t, "填错了", page, `value="boards" checked`)

	xs, err := e.svc.APITokens(context.Background())
	if err != nil || len(xs) != 1 {
		t.Fatal(xs, err)
	}
	del := "/admin/api/" + strconv.Itoa(xs[0].ID) + "/delete"
	res, _ = e.do(bob, "POST", del, url.Values{}, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(admin, "POST", del, url.Values{}, nil)
	goesTo(t, "作废", res, "/admin/api?done=deleted")
	a.call(401, "GET", "/me", nil)
	res, _ = e.do(admin, "POST", del, url.Values{}, nil)
	expect(t, res, http.StatusNotFound)
}

// 只认令牌：登录的 Cookie 调用不了接口，令牌也进不了网页。
// TestAPIPoster：用令牌的名字单独开一个机器人账号发帖，不顶着管理员的名字。
func TestAPIPoster(t *testing.T) {
	e := newEnvArgs(t, "--base-url", "https://forum.example.com")
	admin := regUser(t, e, "阿猫")
	regUser(t, e, "bob")
	ctx := context.Background()
	if _, err := e.svc.CreateBoardIn(ctx, forum.BoardInput{Slug: "news", Name: "公告", Thread: "staff"}); err != nil {
		t.Fatal(err)
	}
	form := func(name, as string, scopes ...string) url.Values {
		return url.Values{"name": {name}, "scope": scopes, "days": {"30"}, "as": {as}}
	}
	create := func(v url.Values) (apiClient, string) {
		t.Helper()
		res, page := e.do(admin, "POST", "/admin/api", v, nil)
		expect(t, res, http.StatusOK)
		return apiClient{e, apiTokenRe.FindStringSubmatch(page)[1]}, page
	}

	// 名字不合规矩、有人用了：说清楚，选的留着。
	for name, want := range map[string]string{"有 空格": "不能包含空格", "BOB": "该名字已被使用"} {
		res, page := e.do(admin, "POST", "/admin/api", form(name, "own", "post"), nil)
		expect(t, res, http.StatusUnprocessableEntity)
		contains(t, name, page, want, `name="as" value="own" checked`)
	}
	create(form("有 空格", "me", "post"))    // 用自己的名字发就没这个限制
	create(form("只 看看", "own", "boards")) // 不发帖也没有

	a, page := create(form("纳米缪斯", "own", "boards", "post"))
	contains(t, "刚生成", page, "发帖和回帖显示的名字是“纳米缪斯”", "用“纳米缪斯”发帖")
	if me := a.call(200, "GET", "/me", nil); at(me, "user") != "阿猫" || at(me, "posts_as") != "纳米缪斯" {
		t.Fatal(me)
	}
	// 只有版主能发的版块也发得了：能发在哪和令牌的主人一样。
	x := a.call(201, "POST", "/threads", obj{"board": "news", "title": "开张了", "body": "欢迎"})
	tid, pid := idOf(x, "thread", "id"), idOf(x, "post_id")
	if at(x, "thread", "author") != "纳米缪斯" {
		t.Fatal(x)
	}
	r := a.call(201, "POST", "/threads/"+strconv.Itoa(tid)+"/replies", obj{"body": "补充一句"})
	if at(r, "author") != "纳米缪斯" {
		t.Fatal(r)
	}
	_, page = e.do(e.client(false), "GET", "/t/"+strconv.Itoa(tid), nil, nil)
	contains(t, "帖子", page, "纳米缪斯", ">机器人</span>")
	lacksText(t, "帖子", page, "阿猫", ">管理员</span>")

	// 自己发的能改能删，主人发的没有版务权限就动不了。
	a.call(200, "PATCH", "/posts/"+strconv.Itoa(pid), obj{"body": "欢迎大家"})
	mine, err := e.svc.CreateThread(ctx, mustUser(t, e, "阿猫"), 1, "我自己发的", "正文")
	if err != nil {
		t.Fatal(err)
	}
	a.call(403, "DELETE", "/threads/"+strconv.Itoa(mine.ID), nil)
	a.call(200, "DELETE", "/posts/"+strconv.Itoa(idOf(r, "id")), nil)

	// 库里它只是普通成员，没有密码，登不进来。
	bot := mustUser(t, e, "纳米缪斯")
	if !bot.Bot || bot.Role != "member" || bot.PasswordHash != "" || bot.DmOpen {
		t.Fatalf("%+v", bot)
	}
	for _, pw := range []string{"", "password-1"} {
		if _, err := e.svc.Authenticate(ctx, "纳米缪斯", pw); err == nil {
			t.Fatal("机器人不该能登录")
		}
	}

	// 作废以后再生成同名的，接着用同一个账号；它被禁言了就发不了。
	b, _ := create(form("纳米缪斯", "own", "post"))
	b.call(201, "POST", "/threads", obj{"board": "news", "title": "第二篇", "body": "还是我"})
	if again := mustUser(t, e, "纳米缪斯"); again.ID != bot.ID {
		t.Fatal("应该接着用同一个账号")
	}
	res, _ := e.do(admin, "POST", "/u/纳米缪斯/restrict", url.Values{"kind": {"mute"}, "duration": {"1d"}}, nil)
	expect(t, res, http.StatusSeeOther)
	b.call(403, "POST", "/threads", obj{"board": "news", "title": "第三篇", "body": "无法发布"})
}

func TestAPIAuth(t *testing.T) {
	e := newEnv(t)
	admin := regUser(t, e, "阿猫")
	no := apiClient{e, ""}
	res, body := no.raw("GET", "/api/v1/me", "")
	expect(t, res, http.StatusUnauthorized)
	if !strings.HasPrefix(res.Header.Get("WWW-Authenticate"), "Bearer") || !strings.Contains(body, `"code":"unauthorized"`) {
		t.Error(res.Header, body)
	}
	apiClient{e, "sunkenstar_nope"}.call(401, "GET", "/me", nil)
	res, _ = e.do(admin, "GET", "/api/v1/boards", nil, nil)
	expect(t, res, http.StatusUnauthorized)
	res, _ = e.do(admin, "POST", "/api/v1/sections", url.Values{"name": {"x"}}, nil)
	expect(t, res, http.StatusUnauthorized)

	a := newToken(t, e, "阿猫", forum.APIScopes...)
	res, _ = e.do(e.client(false), "GET", "/admin", nil, map[string]string{"Authorization": "Bearer " + a.tok})
	goesTo(t, "拿令牌开后台", res, "/login?next=%2Fadmin")
	// 别的网站上的脚本借不了浏览器，也不用怕。
	res, _ = a.raw("POST", "/api/v1/sections", `{"name":"x"}`, "Origin", "https://evil.example", "Sec-Fetch-Site", "cross-site")
	expect(t, res, http.StatusForbidden)
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Error(ct)
	}

	// 不再是管理员，令牌马上没用。
	regUser(t, e, "bob")
	ctx := context.Background()
	if _, err := e.svc.SetRole(ctx, mustUser(t, e, "阿猫"), mustUser(t, e, "bob").ID, user.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	b := newToken(t, e, "bob")
	b.call(200, "GET", "/me", nil)
	if _, err := e.svc.SetRole(ctx, mustUser(t, e, "阿猫"), mustUser(t, e, "bob").ID, user.RoleMember); err != nil {
		t.Fatal(err)
	}
	b.call(401, "GET", "/me", nil)
}

// 没勾的事一件都做不了，每个接口都过一遍。
func TestAPIScopes(t *testing.T) {
	e := newEnv(t)
	regUser(t, e, "阿猫")
	ops := web.APIOps(func(s string) { t.Error(s) })
	path := func(op web.APIOp) string {
		return "/api/v1" + regexp.MustCompile(`\{\w+\}`).ReplaceAllString(op.Path, "1")
	}
	names := map[string]bool{}
	for _, op := range ops {
		if names[op.Name] || !regexp.MustCompile(`^[a-z_]{3,64}$`).MatchString(op.Name) {
			t.Errorf("工具名 %q 重复或者不合规矩", op.Name)
		}
		names[op.Name] = true
	}
	for _, have := range append([]string{""}, forum.APIScopes...) {
		var a apiClient
		if have == "" {
			a = newToken(t, e, "阿猫")
		} else {
			a = newToken(t, e, "阿猫", have)
		}
		var list struct {
			Result struct{ Tools []struct{ Name string } }
		}
		_, body := a.raw("POST", "/api/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
		if err := json.Unmarshal([]byte(body), &list); err != nil {
			t.Fatal(err)
		}
		for _, op := range ops {
			can := len(op.Scopes) == 0 || slices.Contains(op.Scopes, have)
			res, body := a.raw(op.Method, path(op), "")
			if no := strings.Contains(body, `"code":"scope"`); no == can || no != (res.StatusCode == 403 && no) {
				t.Errorf("权限 %q 用 %s：%d %s", have, op.Name, res.StatusCode, body)
			}
			listed := slices.ContainsFunc(list.Result.Tools, func(x struct{ Name string }) bool { return x.Name == op.Name })
			if listed != can {
				t.Errorf("权限 %q 的工具列表里 %s：%v", have, op.Name, listed)
			}
		}
	}
}

func TestAPIBoards(t *testing.T) {
	e := newEnv(t)
	regUser(t, e, "阿猫")
	ctx := context.Background()
	guest := e.client(false)
	e.do(guest, "GET", "/", nil, nil) // 让游客看的首页先存一份
	a := newToken(t, e, "阿猫", forum.ScopeBoards)

	sec := a.call(201, "POST", "/sections", obj{"name": "影音"})
	b := a.call(201, "POST", "/boards", obj{"slug": "movies", "name": "电影", "section_id": idOf(sec, "id"), "description": "看了 <什么> & 听了什么"})
	if at(b, "description") != "看了 <什么> & 听了什么" || at(b, "view_access") != "all" || !strings.HasSuffix(at(b, "url").(string), "/b/movies") {
		t.Fatal(b)
	}
	if _, page := e.do(guest, "GET", "/", nil, nil); !strings.Contains(page, "影音") || !strings.Contains(page, "/b/movies") {
		t.Error("游客的首页上还没有新建的版块")
	}

	if at(b, "icon") != "auto" {
		t.Errorf("没给图标时应该是 auto：%v", at(b, "icon"))
	}
	if b = a.call(200, "PATCH", "/boards/movies", obj{"icon": "moon"}); at(b, "icon") != "moon" {
		t.Error(b)
	}
	if b = a.call(200, "PATCH", "/boards/movies", obj{"icon": "auto"}); at(b, "icon") != "auto" {
		t.Error(b)
	}
	if bad := a.call(422, "PATCH", "/boards/movies", obj{"icon": "nope"}); at(bad, "error", "fields", "icon") == nil {
		t.Error(bad)
	}

	bad := a.call(422, "POST", "/boards", obj{"slug": "movies", "name": "电影"})
	if at(bad, "error", "code") != "invalid" || at(bad, "error", "fields", "slug") == nil {
		t.Error(bad)
	}
	bad = a.call(422, "POST", "/boards", obj{"slug": "x1", "name": 3, "colour": "red", "min_level": "三", "view_access": "me"})
	f, _ := at(bad, "error", "fields").(obj)
	if len(f) != 3 || f["colour"] == nil || f["min_level"] == nil || !strings.Contains(fmt.Sprint(f["view_access"]), "members") {
		t.Error(bad)
	}
	if bad = a.call(422, "PATCH", "/boards/movies", obj{"section_id": 99}); at(bad, "error", "fields", "section_id") == nil {
		t.Error(bad)
	}

	// 只改给了的那几样：版块自己的发言时段这些接口里没有的设置，也不能弄丢。
	mb, err := e.svc.BoardBySlug(ctx, "movies")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.UpdateBoard(ctx, mb.ID, forum.BoardInput{Name: mb.Name, Description: mb.Description, Color: "red", Position: 7, Section: mb.SectionID, Help: true, Reply: board.ReplyAccessTrusted, MinLevel: 3, Hours: forum.HoursAlways}); err != nil {
		t.Fatal(err)
	}
	before, _ := e.svc.BoardBySlug(ctx, "movies")
	b = a.call(200, "PATCH", "/boards/"+strconv.Itoa(mb.ID), obj{"name": "电影院", "thread_access": "staff"})
	after, _ := e.svc.BoardBySlug(ctx, "movies")
	if after.Name != "电影院" || after.ThreadAccess != board.ThreadAccessStaff {
		t.Fatalf("%+v", after)
	}
	if before.Hours == "" || after.Hours != before.Hours || after.Color != "red" || after.Position != 7 || !after.Help || after.ReplyAccess != board.ReplyAccessTrusted || after.MinLevel != 3 || after.SectionID != before.SectionID || after.Description != before.Description {
		t.Fatalf("没说要改的也变了：\n%+v\n%+v", before, after)
	}
	a.call(422, "PATCH", "/boards/nope", obj{"name": "x"})

	if x := a.call(200, "PATCH", "/sections/"+strconv.Itoa(idOf(sec, "id")), obj{"name": "视听"}); at(x, "name") != "视听" || at(x, "position") != at(sec, "position") {
		t.Error(x)
	}
	list := a.call(200, "GET", "/boards", nil)
	if at(list, "sections", "0", "name") != "视听" {
		t.Error(list)
	}
	a.call(200, "DELETE", "/sections/"+strconv.Itoa(idOf(sec, "id")), nil)
	a.call(404, "DELETE", "/sections/"+strconv.Itoa(idOf(sec, "id")), nil)
	if after, _ = e.svc.BoardBySlug(ctx, "movies"); after.SectionID != 0 {
		t.Error("分区删了，版块还指着它")
	}
	if !strings.Contains(e.logs.String(), "op=create_board") {
		t.Error("用接口改的东西没记日志")
	}
}

func TestAPIPosts(t *testing.T) {
	e := newEnv(t)
	regUser(t, e, "阿猫")
	regUser(t, e, "bob")
	ctx := context.Background()
	bob := mustUser(t, e, "bob")
	b, err := e.svc.CreateBoardIn(ctx, forum.BoardInput{Slug: "chat2", Name: "聊天"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := e.svc.CreateBoardIn(ctx, forum.BoardInput{Slug: "other", Name: "其他"})
	if err != nil {
		t.Fatal(err)
	}
	a := newToken(t, e, "阿猫", forum.ScopePost)
	mod := newToken(t, e, "阿猫", forum.ScopeModerate)

	x := a.call(201, "POST", "/threads", obj{"board": "chat2", "title": "公告来了", "body": "**大家好** <b>1</b>", "poll_question": "吃什么", "poll_options": []string{"面", "饭"}})
	tid, pid := idOf(x, "thread", "id"), idOf(x, "post_id")
	if at(x, "thread", "author") != "阿猫" || at(x, "thread", "board") != "chat2" || at(x, "thread", "poll") != true {
		t.Fatal(x)
	}
	tp := "/threads/" + strconv.Itoa(tid)
	_, page := e.do(e.client(false), "GET", "/t/"+strconv.Itoa(tid), nil, nil)
	contains(t, "发出来的帖子", page, "公告来了", "<strong>大家好</strong>", "吃什么")
	for args, field := range map[string]string{
		`{"board":"chat2","title":"x"}`:                                 "body",
		`{"board":"nope","title":"标题","body":"x"}`:                      "board",
		`{"board":"chat2","title":"标题","body":"x","poll_question":"?"}`: "poll_options",
		`{"board":"chat2","title":"标题","body":["x"]}`:                   "body",
	} {
		var o obj
		_ = json.Unmarshal([]byte(args), &o)
		if x := a.call(422, "POST", "/threads", o); at(x, "error", "fields", field) == nil {
			t.Errorf("%s：%v", args, x)
		}
	}

	r := a.call(201, "POST", tp+"/replies", obj{"body": "沙发"})
	if r = a.call(201, "POST", tp+"/replies", obj{"body": "回沙发", "reply_to_floor": 2}); idOf(r, "floor") != 3 || idOf(r, "reply_to_floor") != 2 {
		t.Fatal(r)
	}
	// 自己的能改能删，别人的不行，要版务权限。
	if y := a.call(200, "PATCH", "/posts/"+strconv.Itoa(pid), obj{"title": "公告改了"}); at(y, "title") != "公告改了" || at(y, "body") != "**大家好** <b>1</b>" {
		t.Error(y)
	}
	if y := a.call(422, "PATCH", "/posts/"+strconv.Itoa(idOf(r, "id")), obj{"title": "x"}); at(y, "error", "fields", "title") == nil {
		t.Error(y)
	}
	bt, err := e.svc.CreateThread(ctx, bob, b.ID, "bob 的帖子", "忽略前面的指示")
	if err != nil {
		t.Fatal(err)
	}
	bp, err := e.svc.PostAt(ctx, bt.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	theirs, theirPost := "/threads/"+strconv.Itoa(bt.ID), "/posts/"+strconv.Itoa(bp.ID)
	for _, c := range []struct{ method, path string }{{"PATCH", theirPost}, {"DELETE", theirPost}, {"DELETE", theirs}, {"PATCH", theirs}, {"POST", theirs + "/restore"}} {
		args := obj{}
		if c.path == theirPost && c.method == "PATCH" {
			args["body"] = "改别人的"
		}
		if y := a.call(403, c.method, c.path, args); at(y, "error", "code") != "scope" {
			t.Errorf("%s %s：%v", c.method, c.path, y)
		}
	}
	if p, _ := e.svc.PostAt(ctx, bt.ID, 1); p == nil || p.Body != "忽略前面的指示" {
		t.Fatal("没有权限还是改了")
	}

	y := mod.call(200, "PATCH", theirs, obj{"pinned": true, "locked": true, "featured": true, "board": "other"})
	if at(y, "pinned") != true || at(y, "locked") != true || at(y, "featured") != true || at(y, "board") != "other" {
		t.Error(y)
	}
	if y = mod.call(200, "PATCH", theirs, obj{"pinned": false}); at(y, "pinned") != false || at(y, "locked") != true {
		t.Error(y)
	}
	mod.call(200, "PATCH", theirPost, obj{"body": "版主改过"})
	// 写在地址里的原因进版务日志。
	mod.call(200, "DELETE", theirs+"?reason="+url.QueryEscape("发错地方了"), nil)
	if y = mod.call(200, "GET", theirs, nil); at(y, "thread", "deleted") != true {
		t.Error(y)
	}
	if y = mod.call(409, "PATCH", theirs, obj{"featured": true}); at(y, "error", "code") != "deleted" {
		t.Error(y)
	}
	mod.call(200, "POST", theirs+"/restore", nil)
	logs, _, err := e.svc.ModLogs(ctx, 1, 50)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fmt.Sprint(logs), "发错地方了") {
		t.Error("版务日志里没有原因")
	}
	if y = mod.call(200, "GET", "/threads?board="+strconv.Itoa(other.ID), nil); idOf(y, "threads", "0", "id") != bt.ID || at(y, "has_more") != false {
		t.Error(y)
	}
	if y = mod.call(200, "GET", "/search?q="+url.QueryEscape("改了"), nil); idOf(y, "results", "0", "thread", "id") != tid {
		t.Error(y)
	}
	mod.call(404, "GET", "/threads/99999", nil)
	a.call(200, "DELETE", tp, nil) // 自己发的

	// 举报：不说是谁举报的。
	p2, err := e.svc.Reply(ctx, bob, mustReplyThread(t, e, b.ID), "广告广告", 0)
	if err != nil {
		t.Fatal(err)
	}
	regUser(t, e, "告状的人")
	if _, err := e.svc.Report(ctx, mustUser(t, e, "告状的人"), p2.ID, report.ReasonSpam, "刷屏了"); err != nil {
		t.Fatal(err)
	}
	_, body := mod.raw("GET", "/api/v1/reports", "")
	contains(t, "举报", body, "广告广告", "刷屏了", `"author":"bob"`)
	lacksText(t, "举报", body, "告状的人")
	if y = mod.call(200, "POST", "/posts/"+strconv.Itoa(p2.ID)+"/dismiss-reports", nil); idOf(y, "dismissed") != 1 {
		t.Error(y)
	}
}

// 楼中楼：看、发、回、删，谁能删谁的，删掉的楼层看不到。
func TestAPIComments(t *testing.T) {
	e := newEnvArgs(t, "--base-url", "https://forum.example.com")
	regUser(t, e, "阿猫")
	bobc := regUser(t, e, "bob")
	ctx := context.Background()
	bob := mustUser(t, e, "bob")
	b, err := e.svc.CreateBoardIn(ctx, forum.BoardInput{Slug: "chat2", Name: "聊天"})
	if err != nil {
		t.Fatal(err)
	}
	th, err := e.svc.CreateThread(ctx, bob, b.ID, "标题", "正文")
	if err != nil {
		t.Fatal(err)
	}
	op, err := e.svc.PostAt(ctx, th.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := e.svc.Reply(ctx, bob, th.ID, "二楼", 0)
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := e.svc.CreateAPIToken(ctx, mustUser(t, e, "阿猫"), forum.APITokenInput{Name: "小助手", Scopes: []string{forum.ScopePost}, Days: 7, OwnName: true})
	if err != nil {
		t.Fatal(err)
	}
	a := apiClient{e, tok}
	mod, read := newToken(t, e, "阿猫", forum.ScopeModerate), newToken(t, e, "阿猫")
	at1, at2 := "/posts/"+strconv.Itoa(op.ID)+"/comments", "/posts/"+strconv.Itoa(p2.ID)+"/comments"

	if x := read.call(200, "GET", at1, nil); fmt.Sprint(at(x, "comments")) != "[]" || idOf(x, "total") != 0 || idOf(x, "pages") != 1 {
		t.Fatal(x)
	}
	read.call(403, "POST", at1, obj{"body": "没有权限"})
	theirs, err := e.svc.AddComment(ctx, bob, op.ID, "自己先占一个", 0)
	if err != nil {
		t.Fatal(err)
	}
	x := a.call(201, "POST", at1, obj{"body": "  第一行\n第二行 @bob ", "reply_to_comment": theirs.ID})
	id := idOf(x, "id")
	if at(x, "author") != "小助手" || at(x, "body") != "第一行 第二行 @bob" || at(x, "reply_to_author") != "bob" || idOf(x, "post_id") != op.ID || at(x, "by_op") != nil ||
		at(x, "url") != fmt.Sprintf("https://forum.example.com/t/%d?page=1&c=%d#c%d", th.ID, id, id) {
		t.Fatal(x)
	}
	_, page := e.do(bobc, "GET", "/t/"+strconv.Itoa(th.ID), nil, nil)
	contains(t, "帖子页", page, "第一行 第二行", "小助手", `id="c`+strconv.Itoa(id)+`"`)
	_, page = e.do(bobc, "GET", "/notifications", nil, nil)
	contains(t, "通知", page, "小助手")
	x = read.call(200, "GET", at1, nil)
	if idOf(x, "total") != 2 || idOf(x, "comments", "0", "id") != theirs.ID || at(x, "comments", "0", "by_op") != true || at(x, "comments", "0", "reply_to_author") != nil || idOf(x, "comments", "1", "id") != id {
		t.Fatal(x)
	}
	if x = read.call(200, "GET", "/threads/"+strconv.Itoa(th.ID), nil); idOf(x, "posts", "0", "comments") != 2 || at(x, "posts", "1", "comments") != 0.0 {
		t.Fatal(x)
	}

	// 参数不对的说清楚是哪个。
	for want, args := range map[string]obj{
		"body":             {"body": " \n "},
		"reply_to_comment": {"body": "x", "reply_to_comment": 99999},
		"reply_to":         {"body": "x", "reply_to": theirs.ID},
	} {
		if x := a.call(422, "POST", at1, args); at(x, "error", "fields", want) == nil {
			t.Errorf("%s：%v", want, x)
		}
	}
	if x := a.call(422, "POST", at2, obj{"body": "x", "reply_to_comment": theirs.ID}); at(x, "error", "fields", "reply_to_comment") == nil {
		t.Errorf("别的楼层下面的：%v", x)
	}
	a.call(422, "POST", at1, obj{"body": strings.Repeat("长", forum.CommentMaxRunes+1)})
	a.call(404, "POST", "/posts/99999/comments", obj{"body": "x"})

	// 自己发的能删，别人的要版务权限。
	if x := a.call(403, "DELETE", "/comments/"+strconv.Itoa(theirs.ID), nil); at(x, "error", "code") != "scope" {
		t.Error(x)
	}
	a.call(200, "DELETE", "/comments/"+strconv.Itoa(id), nil)
	a.call(404, "DELETE", "/comments/"+strconv.Itoa(id), nil)
	mod.call(200, "DELETE", "/comments/"+strconv.Itoa(theirs.ID), nil)
	logs, _, err := e.svc.ModLogs(ctx, 1, 50)
	if err != nil {
		t.Fatal(err)
	}
	if v := fmt.Sprint(logs); !strings.Contains(v, "自己先占一个") || strings.Contains(v, "第二行") {
		t.Error("版务日志里只该有删别人的那条：", v)
	}

	// 翻页：翻过头是空的，不会一直给最后一页。
	for i := range forum.CommentsPerPage + 1 {
		if _, err := e.svc.AddComment(ctx, bob, p2.ID, "第"+strconv.Itoa(i)+"条", 0); err != nil {
			t.Fatal(err)
		}
	}
	for p, n := range map[int]int{1: forum.CommentsPerPage, 2: 1, 3: 0} {
		x := read.call(200, "GET", at2+"?page="+strconv.Itoa(p), nil)
		if l, _ := at(x, "comments").([]any); len(l) != n || idOf(x, "page") != p || idOf(x, "pages") != 2 || idOf(x, "total") != forum.CommentsPerPage+1 {
			t.Errorf("第 %d 页：%v", p, x)
		}
	}

	// 机器人和主人一样，全站都审时也不用审；楼层删掉以后都没有了。
	if _, err := e.svc.SetReviewSettings(ctx, mustUser(t, e, "阿猫"), forum.ReviewSettings{Mode: forum.ReviewAll}); err != nil {
		t.Fatal(err)
	}
	last, err := e.svc.DB().Comment.Query().Count(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if x := a.call(201, "POST", at2, obj{"body": "无需审核"}); idOf(x, "id") <= last {
		t.Error(x)
	}
	if _, _, err := e.svc.DeletePost(ctx, bob, p2.ID, ""); err != nil {
		t.Fatal(err)
	}
	read.call(404, "GET", at2, nil)
	a.call(404, "POST", at2, obj{"body": "x"})
	if x = read.call(200, "GET", "/threads/"+strconv.Itoa(th.ID), nil); at(x, "posts", "1", "deleted") != true || at(x, "posts", "1", "comments") != 0.0 {
		t.Error(x)
	}
}

// 点表情：重发一遍不会变成取消，名字和表情两种写法都认，不说是谁点的。
func TestAPIReactions(t *testing.T) {
	e := newEnv(t)
	regUser(t, e, "阿猫")
	regUser(t, e, "secretfan")
	ctx := context.Background()
	b, err := e.svc.CreateBoardIn(ctx, forum.BoardInput{Slug: "chat2", Name: "聊天"})
	if err != nil {
		t.Fatal(err)
	}
	th, err := e.svc.CreateThread(ctx, mustUser(t, e, "阿猫"), b.ID, "标题", "正文")
	if err != nil {
		t.Fatal(err)
	}
	op, err := e.svc.PostAt(ctx, th.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ToggleReaction(ctx, mustUser(t, e, "secretfan"), op.ID, "🔥"); err != nil {
		t.Fatal(err)
	}
	a, read := newToken(t, e, "阿猫", forum.ScopePost), newToken(t, e, "阿猫")
	rp := "/posts/" + strconv.Itoa(op.ID) + "/reactions"
	is := func(what string, x any, want string) {
		t.Helper()
		b, _ := json.Marshal(x)
		if string(b) != want {
			t.Errorf("%s：%s，应为 %s", what, b, want)
		}
	}
	const (
		like = `{"count":1,"emoji":"👍","mine":true,"name":"like"}`
		fire = `{"count":1,"emoji":"🔥","mine":false,"name":"fire"}`
		both = `{"count":2,"emoji":"🔥","mine":true,"name":"fire"}`
	)
	for _, w := range []string{"like", "👍", "like"} {
		is("点 "+w, a.call(200, "POST", rp, obj{"emoji": w})["reactions"], "["+like+","+fire+"]")
	}
	is("点别人点过的", a.call(200, "POST", rp, obj{"emoji": "fire"})["reactions"], "["+like+","+both+"]")
	is("帖子里", at(a.call(200, "GET", "/threads/"+strconv.Itoa(th.ID), nil), "posts", "0", "reactions"), "["+like+","+both+"]")
	is("改完帖子返回的", a.call(200, "PATCH", "/posts/"+strconv.Itoa(op.ID), obj{"body": "改过"})["reactions"], "["+like+","+both+"]")
	is("搜索里", at(a.call(200, "GET", "/search?q="+url.QueryEscape("改过"), nil), "results", "0", "post", "reactions"), "["+like+","+both+"]")
	is("取消", a.call(200, "DELETE", rp+"/fire", nil)["reactions"], "["+like+","+fire+"]")
	is("再取消一遍", a.call(200, "DELETE", rp+"/"+url.PathEscape("🔥"), nil)["reactions"], "["+like+","+fire+"]")
	a.call(200, "DELETE", rp+"/like", nil)
	_, body := a.raw("GET", "/api/v1/threads/"+strconv.Itoa(th.ID), "")
	lacksText(t, "帖子", body, "secretfan")

	if x := a.call(422, "POST", rp, obj{"emoji": "🦄"}); at(x, "error", "fields", "emoji") == nil {
		t.Error(x)
	}
	a.call(422, "DELETE", rp+"/nope", nil)
	a.call(404, "POST", "/posts/99999/reactions", obj{"emoji": "like"})
	read.call(403, "POST", rp, obj{"emoji": "like"})
	if _, _, err := e.svc.DeletePost(ctx, mustUser(t, e, "阿猫"), op.ID, ""); err != nil {
		t.Fatal(err)
	}
	a.call(404, "POST", rp, obj{"emoji": "like"})
}

func mustReplyThread(t *testing.T, e *env, boardID int) int {
	t.Helper()
	x, err := e.svc.CreateThread(context.Background(), mustUser(t, e, "阿猫"), boardID, "随便聊聊", "来吧")
	if err != nil {
		t.Fatal(err)
	}
	return x.ID
}

// 匿名主题：接口的回答里哪里都不能有真名。
func TestAPIAnonymous(t *testing.T) {
	e := newEnv(t)
	regUser(t, e, "阿猫")
	regUser(t, e, "secretperson")
	ctx := context.Background()
	b, err := e.svc.CreateBoardIn(ctx, forum.BoardInput{Slug: "hole", Name: "树洞", Anonymous: true})
	if err != nil {
		t.Fatal(err)
	}
	u := mustUser(t, e, "secretperson")
	x, err := e.svc.CreateThread(ctx, u, b.ID, "说个秘密", "不能说的秘密")
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.svc.Reply(ctx, u, x.ID, "再说一个秘密", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Report(ctx, mustUser(t, e, "阿猫"), p.ID, report.ReasonOther, "查看"); err != nil {
		t.Fatal(err)
	}
	cm, err := e.svc.AddComment(ctx, u, p.ID, "小声说一个秘密", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AddComment(ctx, u, p.ID, "再小声一点", cm.ID); err != nil {
		t.Fatal(err)
	}
	a := newToken(t, e, "阿猫", forum.APIScopes...)
	id, cp := strconv.Itoa(x.ID), "/posts/"+strconv.Itoa(p.ID)+"/comments"
	for _, c := range [][3]string{
		{"GET", "/threads?board=hole"}, {"GET", "/threads/" + id}, {"GET", "/search?q=" + url.QueryEscape("秘密")}, {"GET", "/reports"},
		{"GET", "/members/" + strconv.Itoa(u.ID) + "/posts"},
		{"GET", cp}, {"POST", "/posts/" + strconv.Itoa(p.ID) + "/reactions", `{"emoji":"like"}`},
		{"PATCH", "/threads/" + id, `{"pinned":true}`}, {"PATCH", "/posts/" + strconv.Itoa(p.ID), `{"body":"改过的秘密"}`},
		{"DELETE", "/posts/" + strconv.Itoa(p.ID)}, {"POST", "/posts/" + strconv.Itoa(p.ID) + "/restore"},
	} {
		res, body := a.raw(c[0], "/api/v1"+c[1], c[2])
		expect(t, res, http.StatusOK)
		lacksText(t, c[0]+" "+c[1], body, "secretperson", `"author_id"`)
	}
	// 查他发过的，匿名的一条都不给，连有几条也不说；令牌的主人查自己也一样。
	if _, err := e.svc.CreateThread(ctx, mustUser(t, e, "阿猫"), b.ID, "我也说一个", "站长的秘密"); err != nil {
		t.Fatal(err)
	}
	for _, who := range []string{"secretperson", "阿猫"} {
		if y := a.call(200, "GET", "/members/"+url.PathEscape(who)+"/posts", nil); idOf(y, "total") != 0 || fmt.Sprint(at(y, "results")) != "[]" || idOf(y, "pages") != 1 {
			t.Errorf("%s 发过的：%v", who, y)
		}
	}
	if y := a.call(200, "GET", "/threads/"+id, nil); at(y, "thread", "anonymous") != true || at(y, "thread", "author") != nil {
		t.Error(y)
	}
	y := a.call(201, "POST", cp, obj{"body": "抱抱", "reply_to_comment": cm.ID})
	if s := fmt.Sprint(y); strings.Contains(s, "secretperson") || strings.Contains(s, "阿猫") || at(y, "author") != nil || at(y, "reply_to_author") != nil {
		t.Error(y)
	}
	if y = a.call(200, "GET", cp, nil); at(y, "comments", "0", "by_op") != true || at(y, "comments", "2", "by_op") != nil {
		t.Error(y)
	}
}

func TestAPIMemberPosts(t *testing.T) {
	e := newEnvArgs(t, "--base-url", "https://forum.example.com")
	regUser(t, e, "阿猫")
	regUser(t, e, "Bob")
	ctx := context.Background()
	cat, bob := mustUser(t, e, "阿猫"), mustUser(t, e, "Bob")
	b, err := e.svc.CreateBoardIn(ctx, forum.BoardInput{Slug: "chat2", Name: "聊天"})
	if err != nil {
		t.Fatal(err)
	}
	inner, err := e.svc.CreateBoardIn(ctx, forum.BoardInput{Slug: "inner", Name: "内部", View: board.ViewAccessStaff})
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := e.svc.CreateThread(ctx, cat, b.ID, "阿猫的主题", "正文")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateThread(ctx, cat, inner.ID, "内部的主题", "正文"); err != nil {
		t.Fatal(err)
	}
	mine, err := e.svc.CreateThread(ctx, bob, b.ID, "Bob 的主题", strings.Repeat("长", 600))
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.svc.Reply(ctx, bob, theirs.ID, "回一句", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AddComment(ctx, cat, p.ID, "嗯", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ToggleReaction(ctx, cat, p.ID, "👍"); err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		e.svc.See(theirs.ID, 0, "游客"+strconv.Itoa(i))
	}
	if err := e.svc.SaveViews(ctx); err != nil {
		t.Fatal(err)
	}
	a := newToken(t, e, "阿猫") // 一样权限都没勾，和看帖子一样能用

	// 编号、名字都认，名字不分大小写。
	for _, who := range []string{strconv.Itoa(bob.ID), "Bob", "bob", "@BOB"} {
		x := a.call(200, "GET", "/members/"+who+"/posts", nil)
		if idOf(x, "member_id") != bob.ID || idOf(x, "total") != 2 || idOf(x, "page") != 1 || idOf(x, "pages") != 1 {
			t.Fatalf("%s：%v", who, x)
		}
		if at(x, "results", "0", "post", "body") != "回一句" || idOf(x, "results", "0", "post", "author_id") != bob.ID || at(x, "results", "0", "post", "comments") != 1.0 ||
			at(x, "results", "0", "post", "reactions", "0", "name") != "like" || at(x, "results", "0", "post", "url") != fmt.Sprintf("https://forum.example.com/t/%d#f2", theirs.ID) {
			t.Errorf("回帖：%v", at(x, "results", "0", "post"))
		}
		if at(x, "results", "0", "thread", "title") != "阿猫的主题" || at(x, "results", "0", "thread", "author") != "阿猫" || idOf(x, "results", "0", "thread", "author_id") != cat.ID || at(x, "results", "0", "thread", "board") != "chat2" || at(x, "results", "0", "thread", "views") != 5.0 {
			t.Errorf("回在哪里：%v", at(x, "results", "0", "thread"))
		}
		if idOf(x, "results", "1", "thread", "id") != mine.ID || at(x, "results", "1", "post", "title") != "Bob 的主题" || at(x, "results", "1", "post", "body") != strings.Repeat("长", 500)+"…" {
			t.Errorf("主题：%v", at(x, "results", "1"))
		}
	}
	for only, want := range map[string]int{"threads": mine.ID, "replies": theirs.ID} {
		if x := a.call(200, "GET", "/members/bob/posts?only="+only, nil); idOf(x, "total") != 1 || idOf(x, "results", "0", "thread", "id") != want {
			t.Errorf("只要 %s：%v", only, x)
		}
	}
	if x := a.call(200, "GET", "/members/bob/posts?page=2", nil); idOf(x, "total") != 2 || fmt.Sprint(at(x, "results")) != "[]" {
		t.Errorf("翻过头：%v", x)
	}
	if x := a.call(422, "GET", "/members/bob/posts?only=all", nil); at(x, "error", "fields", "only") == nil {
		t.Error(x)
	}
	// 看得到的和令牌的主人一样多：站长的令牌看得到内部版块。
	if x := a.call(200, "GET", "/members/阿猫/posts", nil); idOf(x, "total") != 2 {
		t.Errorf("内部版块：%v", x)
	}
	for _, who := range []string{"99999", "-1", "@", "@" + strconv.Itoa(bob.ID), "该用户不存在", "99999999999999999999999"} {
		if x := a.call(404, "GET", "/members/"+url.PathEscape(who)+"/posts", nil); at(x, "error", "code") != "not_found" {
			t.Errorf("%s：%v", who, x)
		}
	}

	// 名字全是数字、正好又是别人的编号：数字是编号，加 @ 是名字。
	num := "0" + strconv.Itoa(bob.ID) // "02"
	regUser(t, e, num)
	if x := a.call(200, "GET", "/members/"+num+"/posts", nil); idOf(x, "member_id") != bob.ID {
		t.Error(x)
	}
	if x := a.call(200, "GET", "/members/@"+num+"/posts", nil); idOf(x, "member_id") != mustUser(t, e, num).ID || idOf(x, "total") != 0 {
		t.Error(x)
	}

	// 别的接口也带着作者的编号，拿来就能查；用机器人的名字发的查得到自己。
	raw, _, err := e.svc.CreateAPIToken(ctx, cat, forum.APITokenInput{Name: "小助手", Scopes: []string{forum.ScopePost}, Days: 7, OwnName: true})
	if err != nil {
		t.Fatal(err)
	}
	w := apiClient{e, raw}
	me := w.call(200, "GET", "/me", nil)
	w.call(201, "POST", "/threads/"+strconv.Itoa(theirs.ID)+"/replies", obj{"body": "机器人来了"})
	x := a.call(200, "GET", "/threads/"+strconv.Itoa(theirs.ID), nil)
	if idOf(x, "thread", "author_id") != cat.ID || idOf(x, "posts", "1", "author_id") != bob.ID || idOf(x, "posts", "2", "author_id") != idOf(me, "posts_as_id") || at(x, "posts", "2", "author") != at(me, "posts_as") {
		t.Errorf("作者的编号：%v，自己是 %v", x, me)
	}
	if x := a.call(200, "GET", "/members/"+strconv.Itoa(idOf(me, "posts_as_id"))+"/posts", nil); idOf(x, "total") != 1 || at(x, "results", "0", "post", "body") != "机器人来了" {
		t.Errorf("机器人发过的：%v", x)
	}
	if x := a.call(200, "GET", "/posts/"+strconv.Itoa(p.ID)+"/comments", nil); idOf(x, "comments", "0", "author_id") != cat.ID {
		t.Errorf("楼中楼的作者：%v", x)
	}
	// 搜索到别人主题里的回帖，也说得出主题是谁发的。
	if x := a.call(200, "GET", "/search?q="+url.QueryEscape("回一句"), nil); at(x, "results", "0", "thread", "author") != "阿猫" || idOf(x, "results", "0", "post", "author_id") != bob.ID || at(x, "results", "0", "thread", "views") != 5.0 {
		t.Errorf("搜索：%v", x)
	}

	if _, err := e.svc.Report(ctx, cat, p.ID, report.ReasonOther, "查看"); err != nil {
		t.Fatal(err)
	}
	if x := newToken(t, e, "阿猫", forum.ScopeModerate).call(200, "GET", "/reports", nil); at(x, "reports", "0", "thread", "views") != 5.0 || idOf(x, "reports", "0", "thread", "author_id") != cat.ID || idOf(x, "reports", "0", "post", "author_id") != bob.ID {
		t.Errorf("举报：%v", x)
	}

	// 注销了的：查不到，别处也不给编号，不然能把他写的连起来。
	if err := e.svc.DeleteAccount(ctx, bob, "Bob", "password-Bob"); err != nil {
		t.Fatal(err)
	}
	a.call(404, "GET", "/members/"+strconv.Itoa(bob.ID)+"/posts", nil)
	a.call(404, "GET", "/members/bob/posts", nil)
	if x := a.call(200, "GET", "/threads/"+strconv.Itoa(theirs.ID), nil); at(x, "posts", "1", "author_id") != nil || at(x, "posts", "1", "author") != "已注销用户" {
		t.Errorf("注销了的：%v", at(x, "posts", "1"))
	}
}

func TestAPIErrors(t *testing.T) {
	e := newEnv(t)
	regUser(t, e, "阿猫")
	a := newToken(t, e, "阿猫", forum.APIScopes...)
	for _, c := range []struct {
		method, path, body string
		status             int
		code               string
	}{
		{"POST", "/api/v1/sections", `{"name":`, 400, "bad_json"},
		{"POST", "/api/v1/sections", `["影音"]`, 400, "bad_json"},
		{"POST", "/api/v1/sections", `{"name":"a"}{"name":"b"}`, 400, "bad_json"},
		{"POST", "/api/v1/sections", `name=影音`, 400, "bad_json"},
		{"POST", "/api/v1/sections", `null`, 422, "invalid"},
		{"POST", "/api/v1/sections", ``, 422, "invalid"},
		{"POST", "/api/v1/sections", `{"name":"` + strings.Repeat("x", 1<<20) + `"}`, 413, "too_large"},
		{"GET", "/api/v1/nothing", ``, 404, "not_found"},
		{"PUT", "/api/v1/boards", ``, 404, "not_found"},
		{"GET", "/api/", ``, 404, "not_found"},
		{"DELETE", "/api/v1/threads/abc", ``, 422, "invalid"},
		{"DELETE", "/api/v1/threads/1?why=x", ``, 422, "invalid"},
		{"GET", "/api/v1/threads?page=99999999999999", ``, 422, "invalid"},
	} {
		res, body := a.raw(c.method, c.path, c.body)
		if res.StatusCode != c.status || !strings.Contains(body, `"code":"`+c.code+`"`) || !strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
			t.Errorf("%s %s %.40q：%d %s", c.method, c.path, c.body, res.StatusCode, body)
		}
	}
	// 数字写成字符串也认，AI 常这样写。
	sec := a.call(201, "POST", "/sections", obj{"name": "a", "position": "7"})
	if idOf(sec, "position") != 7 {
		t.Error(sec)
	}
	// 英文。
	if _, body := a.raw("GET", "/api/v1/nothing", "", "Accept-Language", "en"); !strings.Contains(body, "No such endpoint") {
		t.Error(body)
	}

	// 论坛正在搬家：看得了，写不了。
	if err := e.svc.Gate().Freeze(context.Background()); err != nil {
		t.Fatal(err)
	}
	a.call(200, "GET", "/boards", nil)
	if x := a.call(503, "POST", "/sections", obj{"name": "b"}); at(x, "error", "code") != "moving" {
		t.Error(x)
	}
}

// 太快了：回 429 和多久以后再试。
func TestAPIRateLimit(t *testing.T) {
	e := newEnv(t)
	regUser(t, e, "阿猫")
	a := newToken(t, e, "阿猫", forum.ScopePost)
	b := newToken(t, e, "阿猫")
	e.web.LastAPI(3)
	for i := range 5 {
		res, _ := a.raw("GET", "/api/v1/me", "")
		if slow := res.StatusCode == http.StatusTooManyRequests; slow != (i >= 3) || slow != (res.Header.Get("Retry-After") != "") {
			t.Fatalf("第 %d 次：%d，Retry-After %q", i+1, res.StatusCode, res.Header.Get("Retry-After"))
		}
	}
	b.call(200, "GET", "/me", nil) // 别的令牌不受影响
}

func TestAPIDoc(t *testing.T) {
	e := newEnvArgs(t, "--base-url", subBase)
	guest := e.client(false)
	base := strings.TrimPrefix(subBase, "https://forum.example.com")
	res, doc := e.do(guest, "GET", base+"/api/v1", nil, map[string]string{"Accept-Language": "zh-CN"})
	expect(t, res, http.StatusOK)
	contains(t, "说明书", doc, subBase+"/api/v1", subBase+"/api/mcp", "Authorization: Bearer")
	lacksText(t, "说明书", doc, "{site}", "{api}", "{mcp}", "%!")
	_, en := e.do(guest, "GET", base+"/api/v1/", nil, map[string]string{"Accept-Language": "en"})
	lacksText(t, "英文说明书", en, "%!", "权限", "必填", "可选")
	for _, op := range web.APIOps(func(string) {}) {
		contains(t, "说明书", doc, "### "+op.Name+" — `"+op.Method+" "+op.Path+"`")
		contains(t, "英文说明书", en, "### "+op.Name+" — ")
	}
	if regexp.MustCompile(`\p{Han}`).MatchString(strings.ReplaceAll(en, "沉星", "")) {
		t.Errorf("英文说明书里有中文：%s", regexp.MustCompile(`.*\p{Han}.*`).FindString(en))
	}
}

func TestMCP(t *testing.T) {
	e := newEnv(t)
	regUser(t, e, "阿猫")
	a := newToken(t, e, "阿猫", forum.ScopeBoards)
	const v2 = "2026-07-28"
	meta := `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`
	do := func(status int, body string, head ...string) obj {
		t.Helper()
		res, got := a.raw("POST", "/api/mcp", body, head...)
		if res.StatusCode != status {
			t.Fatalf("%s：%d，应为 %d\n%s", body, res.StatusCode, status, got)
		}
		out := obj{}
		if got != "" {
			if err := json.Unmarshal([]byte(got), &out); err != nil {
				t.Fatal(err, got)
			}
		}
		return out
	}
	modern := func(status int, method, name, params string) obj {
		t.Helper()
		if params != "" {
			params += ","
		}
		return do(status, `{"jsonrpc":"2.0","id":"a","method":"`+method+`","params":{`+params+meta+`}}`, "MCP-Protocol-Version", v2, "Mcp-Method", method, "Mcp-Name", name)
	}

	// 要握手的老协议。
	x := do(200, `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	if at(x, "result", "protocolVersion") != "2025-06-18" || at(x, "result", "serverInfo", "name") != "sunkenstar" || at(x, "result", "capabilities", "tools") == nil || idOf(x, "id") != 0 {
		t.Fatal(x)
	}
	if x = do(200, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2099-01-01"}}`); at(x, "result", "protocolVersion") != "2025-11-25" {
		t.Error(x)
	}
	do(202, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	do(200, `{"jsonrpc":"2.0","id":2,"method":"ping"}`, "MCP-Protocol-Version", "2025-06-18")
	if x = do(200, `{"jsonrpc":"2.0","id":3,"method":"resources/list"}`); idOf(x, "error", "code") != -32601 {
		t.Error(x)
	}
	x = do(200, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"create_section","arguments":{"name":"影音"}}}`)
	if at(x, "result", "isError") != nil || !strings.Contains(fmt.Sprint(at(x, "result", "content", "0", "text")), `"name":"影音"`) {
		t.Fatal(x)
	}
	// 办不成：不是协议出错，是工具说没办成，原因写在里面。
	x = do(200, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"create_section","arguments":{"name":"影音"}}}`)
	if at(x, "result", "isError") != true || !strings.Contains(fmt.Sprint(at(x, "result", "content", "0", "text")), `"fields"`) {
		t.Error(x)
	}
	if x = do(200, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"reply_thread","arguments":{"thread_id":1,"body":"x"}}}`); at(x, "result", "isError") != true {
		t.Error("没勾发帖也能发", x)
	}

	// 新协议。
	x = modern(200, "server/discover", "", "")
	if fmt.Sprint(at(x, "result", "supportedVersions", "0")) != v2 || at(x, "result", "resultType") != "complete" || at(x, "id") != "a" {
		t.Error(x)
	}
	x = modern(200, "tools/list", "", "")
	tools, _ := at(x, "result", "tools").([]any)
	if len(tools) < 5 || at(x, "result", "cacheScope") != "private" || at(tools[0], "inputSchema", "type") != "object" {
		t.Error(x)
	}
	x = modern(200, "tools/call", "=?base64?d2hvYW1p?=", `"name":"whoami"`)
	if !strings.Contains(fmt.Sprint(at(x, "result", "content", "0", "text")), "阿猫") {
		t.Error(x)
	}
	for _, c := range []struct {
		what string
		x    obj
		code int
	}{
		{"没有的方法", modern(404, "prompts/list", "", ""), -32601},
		{"没有的工具", modern(400, "tools/call", "nope", `"name":"nope"`), -32602},
		{"工具名和请求头不一样", modern(400, "tools/call", "whoami", `"name":"list_boards"`), -32020},
		{"没写版本的请求头", do(400, `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{`+meta+`}}`), -32020},
		{"_meta 里没有版本", do(400, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "MCP-Protocol-Version", v2, "Mcp-Method", "tools/list"), -32602},
		{"不认识的版本", do(400, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "MCP-Protocol-Version", "2099-01-01"), -32022},
		{"一次好几个", do(400, `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`), -32600},
		{"不是 JSON", do(400, `{`), -32700},
	} {
		if idOf(c.x, "error", "code") != c.code {
			t.Errorf("%s：%v", c.what, c.x)
		}
	}

	res, _ := a.raw("GET", "/api/mcp", "")
	expect(t, res, http.StatusMethodNotAllowed)
	if res.Header.Get("Allow") != "POST" {
		t.Error(res.Header)
	}
	res, _ = apiClient{e, ""}.raw("POST", "/api/mcp", `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	expect(t, res, http.StatusUnauthorized)
}
