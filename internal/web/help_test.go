package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

// helpEnv 是求助帖页面测试的一套人和版块：站长、楼主 alice、回答的 bob、旁观的 carol，alice 有 200 星砂。
type helpEnv struct {
	*env
	admin, alice, bob, carol *http.Client
	board                    *ent.Board
}

func newHelpEnv(t *testing.T) *helpEnv {
	t.Helper()
	e := &helpEnv{env: newEnv(t)}
	e.admin, e.alice, e.bob, e.carol = regUser(t, e.env, "站长"), regUser(t, e.env, "alice"), regUser(t, e.env, "bob"), regUser(t, e.env, "carol")
	bs, err := e.svc.Boards(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	e.board = bs[0]
	if _, err := e.svc.AdjustCoins(context.Background(), mustUser(t, e.env, "站长"), mustUser(t, e.env, "alice").ID, 200, ""); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *helpEnv) coins(t *testing.T, name string) int { return mustUser(t, e.env, name).Coins }

// ask 用发帖页发一个求助帖，返回地址。
func (e *helpEnv) ask(t *testing.T, c *http.Client, board int, title, bounty string) string {
	t.Helper()
	res, body := e.do(c, "POST", "/new", url.Values{"board": {strconv.Itoa(board)}, "title": {title}, "body": {"正文"}, "help": {"1"}, "bounty": {bounty}}, nil)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("发求助帖：%d %s", res.StatusCode, body)
	}
	return threadOf(res)
}

// threadOf 是发完帖跳转到的主题地址（去掉 #f1）。
func threadOf(res *http.Response) string {
	path, _, _ := strings.Cut(res.Header.Get("Location"), "#")
	return path
}

// answer 回一层，返回这层楼。
func (e *helpEnv) answer(t *testing.T, name, path, body string) *ent.Post {
	t.Helper()
	p, err := e.svc.Reply(context.Background(), mustUser(t, e.env, name), mustAtoi(t, strings.TrimPrefix(path, "/t/")), body, 0)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// post 提交一个按钮，应该跳回帖子里。
func (e *helpEnv) post(t *testing.T, c *http.Client, path string, form url.Values, want string) {
	t.Helper()
	res, body := e.do(c, "POST", path, form, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != want {
		t.Fatalf("%s %v：%d %q，应跳到 %q\n%s", path, form, res.StatusCode, res.Header.Get("Location"), want, body)
	}
}

func (e *helpEnv) refuse(t *testing.T, c *http.Client, path string, form url.Values, status int, want string) {
	t.Helper()
	res, body := e.do(c, "POST", path, form, nil)
	if res.StatusCode != status || !strings.Contains(body, want) {
		t.Fatalf("%s %v：应是 %d %q，得到 %d", path, form, status, want, res.StatusCode)
	}
}

func (e *helpEnv) page(t *testing.T, c *http.Client, path string) string {
	t.Helper()
	res, body := e.do(c, "GET", path, nil, nil)
	expect(t, res, http.StatusOK)
	return body
}

// TestHelpPages 走一遍：发帖勾求助挂悬赏（填错的提示）、列表标记和"求助"标签页（待解决、已解决）、各人看到的求助卡、
// 采纳、通知、钱包流水、搜索引擎数据、重新打开、加悬赏、结束。
func TestHelpPages(t *testing.T) {
	e := newHelpEnv(t)
	id := strconv.Itoa(e.board.ID)

	// 还没有求助帖：没有"求助"标签页，直接打开也行。
	notContains(t, "没有求助帖的首页", e.page(t, e.alice, "/"), "sort=help", "tag-help")
	contains(t, "空的待解决", e.page(t, e.alice, "/?sort=help"), "暂无待解决的求助。", `href="/?sort=solved"`)
	contains(t, "空的已解决", e.page(t, e.alice, "/?sort=solved"), "暂无已解决的求助。")

	body := e.page(t, e.alice, "/new")
	contains(t, "发帖页", body, `name="help" value="1"`, `name="bounty" min="0" max="200"`, "选填，余额 200 星砂")
	notContains(t, "普通版不强制", body, `data-help-compose data-forced`)

	// 填错：留着填过的，说清楚为什么；星砂不动。
	for bounty, want := range map[string]string{"501": "悬赏须为 1 到 500 星砂", "-3": "悬赏须为 1 到 500 星砂", "一百": "悬赏须为 1 到 500 星砂", "300": "星砂不足"} {
		res, body := e.do(e.alice, "POST", "/new", url.Values{"board": {id}, "title": {"标题还在"}, "body": {"正文"}, "help": {"1"}, "bounty": {bounty}}, nil)
		expect(t, res, http.StatusUnprocessableEntity)
		contains(t, "悬赏 "+bounty, body, want, `value="标题还在"`, `name="help" value="1" checked`, `value="`+bounty+`"`)
	}
	// 填过悬赏又勾掉求助：普通帖子，不扣。
	res, _ := e.do(e.alice, "POST", "/new", url.Values{"board": {id}, "title": {"只是闲聊"}, "body": {"正文"}, "bounty": {"50"}}, nil)
	expect(t, res, http.StatusSeeOther)
	plain := threadOf(res)
	notContains(t, "普通帖子", e.page(t, e.alice, plain), `id="help"`, "tag-help")
	if n := e.coins(t, "alice"); n != 200 {
		t.Fatalf("没勾求助不该扣悬赏：%d", n)
	}

	path := e.ask(t, e.alice, e.board.ID, "空格键吱吱响", "50")
	if n := e.coins(t, "alice"); n != 150 {
		t.Fatalf("挂了 50 以后余额 %d", n)
	}
	body = e.page(t, e.alice, path)
	contains(t, "楼主看求助卡", body, `<section class="help-card`, "求助中", "有人帮你解决了", "结束求助", "追加悬赏", "50", `<span class="tag tag-help"`)
	body = e.page(t, e.bob, path)
	contains(t, "别人看求助卡", body, "楼主采纳哪位用户的回复，悬赏就发放给哪位用户。", "之前未采纳，悬赏将退还给楼主")
	notContains(t, "别人没有按钮", body, "结束求助", "追加悬赏", "/accept", `name="solve"`)
	for _, sort := range []string{"/", "/?sort=new", "/b/" + e.board.Slug} {
		contains(t, "列表 "+sort, e.page(t, e.bob, sort), `<span class="tag tag-help"`, "sort=help")
		notContains(t, "列表 "+sort, e.page(t, e.bob, sort), "help-switch")
	}
	body = e.page(t, e.bob, "/?sort=help")
	contains(t, "待解决", body, "空格键吱吱响")
	notContains(t, "待解决里只有求助帖", body, "只是闲聊")
	notContains(t, "还没解决", e.page(t, e.bob, "/?sort=solved"), "空格键吱吱响")

	// 没人回答时不写成问答；有人回答了才写。
	notContains(t, "还没有回答", e.page(t, e.carol, path), `"QAPage"`)
	p := e.answer(t, "bob", path, "点一点润滑脂")
	accept := "/p/" + strconv.Itoa(p.ID) + "/accept"
	body = e.page(t, e.carol, path)
	contains(t, "问答数据", body, `"QAPage"`, `"suggestedAnswer"`)
	notContains(t, "还没有采纳", body, `"acceptedAnswer"`, accept)

	// 有人回过：楼主不能自己收回悬赏，能采纳。
	body = e.page(t, e.alice, path)
	contains(t, "有人回过以后", body, "悬赏不能自行收回", `action="`+accept+`"`, "悬赏的 50 星砂将发放给 bob，不能收回")
	notContains(t, "有人回过以后", body, "结束求助", `name="solve"`)
	e.refuse(t, e.alice, path+"/help", url.Values{"action": {"close"}}, http.StatusConflict, "已有人回复，悬赏不能自行收回")
	e.refuse(t, e.alice, path+"/help", url.Values{"action": {"什么"}}, http.StatusBadRequest, "")
	for _, c := range []*http.Client{e.bob, e.carol} {
		e.refuse(t, c, accept, url.Values{}, http.StatusForbidden, "")
		e.refuse(t, c, path+"/help", url.Values{"action": {"close"}}, http.StatusForbidden, "")
	}
	if res, _ := e.do(e.client(false), "POST", accept, url.Values{}, nil); !strings.HasPrefix(res.Header.Get("Location"), "/login") {
		t.Errorf("游客采纳应去登录：%d", res.StatusCode)
	}

	before := e.coins(t, "bob")
	e.post(t, e.alice, accept, url.Values{}, path+"#f2")
	if n := e.coins(t, "bob") - before; n != 50 {
		t.Fatalf("采纳以后 bob 多了 %d", n)
	}
	e.refuse(t, e.alice, accept, url.Values{}, http.StatusConflict, "此求助已解决或已结束")
	body = e.page(t, e.carol, path)
	contains(t, "解决以后", body, "tag-solved", "楼主采纳了这层回复。", "悬赏已发放", "点一点润滑脂", "badge-answer", `"acceptedAnswer"`)
	notContains(t, "解决以后", body, "tag-help\"", accept)
	// 都解决了，"求助"标签页还在，切到"已解决"能翻到。
	contains(t, "解决以后的首页", e.page(t, e.alice, "/"), "sort=help")
	notContains(t, "解决以后的待解决", e.page(t, e.alice, "/?sort=help"), "空格键吱吱响")
	for _, list := range []string{"/", "/b/" + e.board.Slug} {
		body = e.page(t, e.carol, list+"?sort=solved")
		contains(t, "已解决 "+list, body, "空格键吱吱响", `class="help-switch"`, `sort=help" class="on"`, `sort=solved" class="on" aria-current="page"`)
		notContains(t, "已解决 "+list, body, "只是闲聊")
	}
	contains(t, "bob 的通知", e.page(t, e.bob, "/notifications"), "采纳了你的回复", "空格键吱吱响")
	contains(t, "bob 的钱包", e.page(t, e.bob, "/wallet"), "回复被采纳", "alice")
	contains(t, "alice 的钱包", e.page(t, e.alice, "/wallet"), "设置悬赏")

	// 被采纳的回复作者自己删不了，页面上也没有删除。
	e.refuse(t, e.bob, "/p/"+strconv.Itoa(p.ID)+"/delete", url.Values{}, http.StatusConflict, "此回复已被采纳")

	// 重新打开：发出去的不收回；再挂一点，结束。
	contains(t, "重新打开的说明", e.page(t, e.alice, path), "已发放的 50 星砂不会收回")
	e.post(t, e.alice, path+"/help", url.Values{"action": {"open"}}, path+"#help")
	contains(t, "重新打开以后", e.page(t, e.alice, path), "求助中", "设置悬赏")
	e.refuse(t, e.alice, path+"/help", url.Values{"action": {"bounty"}, "amount": {"0"}}, http.StatusUnprocessableEntity, "悬赏须为 1 到 500 星砂")
	e.refuse(t, e.alice, path+"/help", url.Values{"action": {"bounty"}, "amount": {"400"}}, http.StatusUnprocessableEntity, "星砂不足")
	e.post(t, e.alice, path+"/help", url.Values{"action": {"bounty"}, "amount": {"20"}}, path+"#help")
	// 站长能结束，悬赏退给楼主，通知楼主，记到管理日志。
	was := e.coins(t, "alice")
	e.post(t, e.admin, path+"/help", url.Values{"action": {"close"}}, path+"#help")
	if n := e.coins(t, "alice") - was; n != 20 {
		t.Fatalf("站长结束以后退了 %d", n)
	}
	contains(t, "结束以后", e.page(t, e.bob, path), "求助已结束", "由版主结束。", "tag-help-closed")
	contains(t, "alice 的通知", e.page(t, e.alice, "/notifications"), "结束了你的求助")
	contains(t, "alice 的钱包", e.page(t, e.alice, "/wallet"), "悬赏退回")
	contains(t, "管理日志", e.page(t, e.admin, "/admin/log"), "结束求助")

	// 发的时候忘了勾：编辑页能标上。
	first := e.page(t, e.alice, plain)
	i := strings.Index(first, `/edit"`)
	if i < 0 {
		t.Fatal("没找到编辑链接")
	}
	edit := first[strings.LastIndex(first[:i], `"`)+1 : i+len("/edit")]
	contains(t, "编辑页", e.page(t, e.alice, edit), "标为求助", `action="`+plain+`/help"`)
	e.post(t, e.alice, plain+"/help", url.Values{"action": {"open"}}, plain+"#help")
	notContains(t, "标过以后的编辑页", e.page(t, e.alice, edit), "标为求助")

	// 英文界面。
	en := map[string]string{"Accept-Language": "en"}
	_, body = e.do(e.client(false), "GET", plain, nil, en)
	contains(t, "英文", body, "Help wanted")
}

// TestHelpBoardPages 测求片版：版块设置、发帖强制是求助帖、站长回帖同时标为已解决（普通提交和 HTMX）、改成普通帖子。
func TestHelpBoardPages(t *testing.T) {
	e := newHelpEnv(t)
	ctx := context.Background()
	res, body := e.do(e.admin, "POST", "/admin/boards", url.Values{"slug": {"wish"}, "name": {"求片"}, "color": {"ink"}, "position": {"90"}, "help": {"1"},
		"view_access": {"all"}, "thread_access": {"all"}, "reply_access": {"all"}, "min_level": {"0"}, "min_days": {"0"}}, nil)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("新建求助版：%d %s", res.StatusCode, body)
	}
	b, err := e.svc.BoardBySlug(ctx, "wish")
	if err != nil || !b.Help {
		t.Fatalf("求助版没存上：%v %v", b, err)
	}
	contains(t, "后台版块", e.page(t, e.admin, "/admin/boards"), "求助版")
	contains(t, "求助版一直有待解决", e.page(t, e.bob, "/b/wish"), "sort=help")
	contains(t, "在求助版发帖", e.page(t, e.alice, "/new?board=wish"), `data-help-compose data-forced`, "该版块中的帖子均为求助帖")

	// 没勾也是求助帖；填了悬赏也算。
	res, _ = e.do(e.alice, "POST", "/new", url.Values{"board": {strconv.Itoa(b.ID)}, "title": {"求一部老片"}, "body": {"正文"}, "bounty": {"30"}}, nil)
	expect(t, res, http.StatusSeeOther)
	path := threadOf(res)
	contains(t, "求助版的帖子", e.page(t, e.alice, path), "求助中", `<span class="tag tag-help"`)
	if n := e.coins(t, "alice"); n != 170 {
		t.Fatalf("求助版里填的悬赏应该扣：%d", n)
	}
	// 楼主不能改成普通帖子，站长能。
	notContains(t, "楼主的按钮", e.page(t, e.alice, path), "转为普通帖子")
	e.refuse(t, e.alice, path+"/help", url.Values{"action": {"drop"}}, http.StatusForbidden, "只有版主可以将其转为普通帖子")

	// 站长回一层，同时标上：悬赏退给楼主，楼主只收到一条通知。
	contains(t, "站长的回复框", e.page(t, e.admin, path), `name="solve"`, "同时标为已解决", "悬赏的 30 星砂将退还给楼主")
	// 出错时留着勾。
	res, body = e.do(e.admin, "POST", path+"/reply", url.Values{"body": {"  "}, "solve": {"1"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "空回复", body, `name="solve" value="1" checked`)
	res, _ = e.do(e.admin, "POST", path+"/reply", url.Values{"body": {"补好了"}, "solve": {"1"}, "page": {"1"}}, map[string]string{"HX-Request": "true"})
	expect(t, res, http.StatusOK)
	if res.Header.Get("HX-Refresh") != "true" {
		t.Error("HTMX 标为已解决应整页刷新")
	}
	contains(t, "标了以后", e.page(t, e.alice, path), "由版主标为已解决。", "补好了", "tag-solved")
	if n := e.coins(t, "alice"); n != 200 {
		t.Errorf("站长补上以后悬赏该退回：%d", n)
	}
	notes := e.page(t, e.alice, "/notifications")
	contains(t, "楼主的通知", notes, "把你的求助标为已解决")
	notContains(t, "不再另外提醒一次回复", notes, "回复了你的主题")
	contains(t, "管理日志", e.page(t, e.admin, "/admin/log"), "标为已解决", "求一部老片")
	contains(t, "待解决空了", e.page(t, e.bob, "/b/wish?sort=help"), "暂无待解决的求助。")

	// 不开 JS：跳到新楼层。普通用户硬带 solve 只是回了一层，不会标上。
	other := e.ask(t, e.alice, b.ID, "再求一部", "")
	res, _ = e.do(e.bob, "POST", other+"/reply", url.Values{"body": {"我说解决了"}, "solve": {"1"}}, nil)
	expect(t, res, http.StatusSeeOther)
	contains(t, "没标上", e.page(t, e.alice, other), "求助中", "我说解决了")
	res, _ = e.do(e.admin, "POST", other+"/reply", url.Values{"body": {"这部也补了"}, "solve": {"1"}}, nil)
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), other+"#f") {
		t.Fatalf("不开 JS：%d %s", res.StatusCode, res.Header.Get("Location"))
	}
	contains(t, "标上了", e.page(t, e.alice, other), "由版主标为已解决。")

	// 站长发的说明帖改成普通帖子。
	th, err := e.svc.CreateThread(ctx, mustUser(t, e.env, "站长"), b.ID, "求片前先看", "正文")
	if err != nil {
		t.Fatal(err)
	}
	rule := "/t/" + strconv.Itoa(th.ID)
	contains(t, "站长的按钮", e.page(t, e.admin, rule), "转为普通帖子")
	e.post(t, e.admin, rule+"/help", url.Values{"action": {"drop"}}, rule+"#f1")
	notContains(t, "改成普通帖子以后", e.page(t, e.admin, rule), `id="help"`, "tag-help")
}

// TestHelpAnonPages 测匿名版里的求助：页面、通知、钱包里都只有代号，看不到是谁。
func TestHelpAnonPages(t *testing.T) {
	e := newHelpEnv(t)
	ctx := context.Background()
	b, err := e.svc.CreateBoardIn(ctx, forum.BoardInput{Slug: "hole", Name: "树洞", Color: "ink", Position: 80, Anonymous: true})
	if err != nil {
		t.Fatal(err)
	}
	path := e.ask(t, e.alice, b.ID, "不敢署名的问题", "40")
	p := e.answer(t, "bob", path, "我也遇到过")
	accept := "/p/" + strconv.Itoa(p.ID) + "/accept"
	body := e.page(t, e.alice, path)
	contains(t, "匿名采纳", body, `action="`+accept+`"`, "悬赏的 40 星砂将发放给 匿名")
	notContains(t, "楼主看不到是谁", body, ">bob<", "发放给 bob")
	e.post(t, e.alice, accept, url.Values{}, path+"#f2")
	for who, c := range map[string]*http.Client{"carol": e.carol, "游客": e.client(false)} {
		notContains(t, who+"看匿名求助", e.page(t, c, path), "alice", ">bob<", "/u/bob")
	}
	notContains(t, "bob 的通知", e.page(t, e.bob, "/notifications"), "alice")
	contains(t, "bob 的钱包", e.page(t, e.bob, "/wallet"), "回复被采纳")
	notContains(t, "bob 的钱包", e.page(t, e.bob, "/wallet"), "alice")
	notContains(t, "alice 的钱包", e.page(t, e.alice, "/wallet"), ">bob<", "/u/bob")
}

// TestHelpExpirePages 测悬赏到期：退回楼主，帖子还等着解决，楼主收到通知。
func TestHelpExpirePages(t *testing.T) {
	e := newHelpEnv(t)
	ctx := context.Background()
	path := e.ask(t, e.alice, e.board.ID, "过期的悬赏", "50")
	e.svc.Now = func() time.Time { return time.Now().AddDate(0, 0, forum.BountyDays+1) }
	if n, err := e.svc.ExpireBounties(ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	e.svc.Now = time.Now
	if n := e.coins(t, "alice"); n != 200 {
		t.Fatalf("到期以后余额 %d", n)
	}
	body := e.page(t, e.alice, path)
	contains(t, "到期以后", body, "求助中", "设置悬赏")
	contains(t, "到期通知", e.page(t, e.alice, "/notifications"), "到期未采纳，星砂已退回")
}

// TestHelpReviewPages 测求助帖和先审后发一起用：待审核里写着悬赏多少（还没扣），通过时才扣；
// 楼主回帖时勾的"已经解决了"等通过以后才标上。
func TestHelpReviewPages(t *testing.T) {
	e := newHelpEnv(t)
	res, _ := e.do(e.admin, "POST", "/admin/review/settings", url.Values{"mode": {"new"}, "posts": {"5"}, "days": {"0"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if to := e.ask(t, e.alice, e.board.ID, "新人求助", "50"); to != "/pending?sent=1" {
		t.Fatalf("应该压下来：%s", to)
	}
	if n := e.coins(t, "alice"); n != 200 {
		t.Fatalf("还没通过不该扣：%d", n)
	}
	contains(t, "我的待审核", e.page(t, e.alice, "/pending"), "求助帖 · 悬赏 50 星砂")
	approve := func() {
		t.Helper()
		body := e.page(t, e.admin, "/admin/review")
		i := strings.Index(body, `/approve"`)
		if i < 0 {
			t.Fatal("审核队列里没有")
		}
		res, body := e.do(e.admin, "POST", body[strings.LastIndex(body[:i], `"`)+1:i+len("/approve")], url.Values{}, nil)
		if res.StatusCode != http.StatusSeeOther {
			t.Fatalf("通过：%d %s", res.StatusCode, body)
		}
	}
	contains(t, "审核队列", e.page(t, e.admin, "/admin/review"), "新人求助", "求助帖 · 悬赏 50 星砂")
	approve()
	if n := e.coins(t, "alice"); n != 150 {
		t.Fatalf("通过以后余额 %d", n)
	}
	list, err := e.svc.DB().Thread.Query().All(context.Background())
	if err != nil || len(list) != 1 {
		t.Fatalf("主题 %v %v", list, err)
	}
	path := "/t/" + strconv.Itoa(list[0].ID)
	contains(t, "通过以后", e.page(t, e.alice, path), "求助中", "问题已解决，本楼即为答案", "悬赏的 50 星砂将退还给你")
	res, _ = e.do(e.alice, "POST", path+"/reply", url.Values{"body": {"自己修好了"}, "solve": {"1"}}, nil)
	expect(t, res, http.StatusSeeOther)
	contains(t, "回帖还没通过", e.page(t, e.alice, path), "求助中", "通过后标为已解决")
	contains(t, "审核队列里的回帖", e.page(t, e.admin, "/admin/review"), "通过后标为已解决")
	approve()
	contains(t, "回帖通过以后", e.page(t, e.alice, path), "楼主已自行解决。", "自己修好了")
	if n := e.coins(t, "alice"); n != 200 {
		t.Fatalf("自己解决以后悬赏该退回：%d", n)
	}
}

// 审核通过时星砂不够：作者的通知、版主那张卡片都要说悬赏少挂了多少。
func TestHelpReviewShort(t *testing.T) {
	e := newHelpEnv(t)
	ctx := context.Background()
	res, _ := e.do(e.admin, "POST", "/admin/review/settings", url.Values{"mode": {"all"}, "posts": {"5"}, "days": {"0"}}, nil)
	expect(t, res, http.StatusSeeOther)
	admin, alice := mustUser(t, e.env, "站长"), mustUser(t, e.env, "alice")
	for _, c := range []struct {
		title     string
		coins     int
		mod, note string
	}{
		{"剩一点", 30, "作者星砂不足，悬赏仅挂出 30，原填写的是 80。", "你的星砂不足，悬赏仅挂出 30，原填写的是 80。"},
		{"一点不剩", 0, "作者星砂不足，80 星砂的悬赏未能挂出。", "你的星砂不足，原填写的 80 星砂悬赏未能挂出。"},
		{"够的", 80, "", ""},
	} {
		set := func(n int) {
			t.Helper()
			if d := n - e.coins(t, "alice"); d != 0 {
				if _, err := e.svc.AdjustCoins(ctx, admin, alice.ID, d, ""); err != nil {
					t.Fatal(err)
				}
			}
		}
		set(80)
		if to := e.ask(t, e.alice, e.board.ID, c.title, "80"); to != "/pending?sent=1" {
			t.Fatalf("应该压下来：%s", to)
		}
		set(c.coins)
		body := e.page(t, e.admin, "/admin/review")
		i := strings.Index(body, `/approve"`)
		res, body := e.do(e.admin, "POST", body[strings.LastIndex(body[:i], `"`)+1:i+len("/approve")], url.Values{}, map[string]string{"HX-Request": "true"})
		expect(t, res, http.StatusOK)
		note := e.page(t, e.alice, "/notifications?filter=unread")
		contains(t, c.title+"：通知", note, "你的帖子已通过审核并发布", c.title)
		if c.mod == "" {
			notContains(t, c.title+"：版主", body, "星砂不足")
			if strings.Count(note, "notif-short") != 2 { // 前两条还没看
				t.Errorf("够的时候不用说：%s", note)
			}
			continue
		}
		contains(t, c.title+"：版主", body, c.mod)
		contains(t, c.title+"：作者", note, c.note)
	}
}
