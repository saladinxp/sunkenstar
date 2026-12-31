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

// TestCheckinAndTitles 测网页上的签到、等级标记和头衔。
func TestCheckinAndTitles(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	hx := map[string]string{"HX-Request": "true"}
	admin := e.client(false)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-2"}}, nil)
	bob := e.client(false)
	e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@example.com"}, "password": {"password-3"}}, nil)
	guest := e.client(true)

	// 页头：登录了、今天没签到才有签到按钮。
	if _, page := e.do(alice, "GET", "/", nil, nil); !strings.Contains(page, `<span class="checkin-slot" id="checkin-slot">`) {
		t.Fatal("没签到时页头应该有签到按钮")
	}
	if _, page := e.do(guest, "GET", "/", nil, nil); strings.Contains(page, "checkin-slot") {
		t.Fatal("游客没有签到按钮")
	}

	// HTMX 签到：回一条提示；再签一次说已经签过了；页头的按钮没了。
	res, body := e.do(alice, "POST", "/checkin", url.Values{}, hx)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "签到成功，经验 +5") || !strings.Contains(body, "连续 1 天") || strings.Contains(body, "<html") {
		t.Fatalf("签到提示不对：%d %s", res.StatusCode, body)
	}
	if _, body = e.do(alice, "POST", "/checkin", url.Values{}, hx); !strings.Contains(body, "今天已经签到过了") {
		t.Fatalf("重复签到：%s", body)
	}
	if _, page := e.do(alice, "GET", "/", nil, nil); strings.Contains(page, "checkin-slot") {
		t.Fatal("签过以后页头不再有签到按钮")
	}

	// 没开 JS：跳到自己的主页，那里显示签到情况和经验进度。
	res, _ = e.do(bob, "POST", "/checkin", url.Values{}, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/u/bob#checkin" {
		t.Fatalf("没开 JS 签到应该跳到主页：%d %s", res.StatusCode, res.Header.Get("Location"))
	}
	_, page := e.do(bob, "GET", "/u/bob", nil, nil)
	for _, s := range []string{
		`<span class="lv lv-t1" title="Lv1 沉星 · 5 经验">Lv1</span>`,
		`<progress class="lv-bar" value="5" max="20"`,
		"经验 5 / 20", "距 Lv2 还差 15", "连续签到 1 天 · 累计 1 天", "今天已签到",
		"达到 Lv6 流星 后可自行设置头衔。",
	} {
		if !strings.Contains(page, s) {
			t.Fatalf("主页应该有 %q", s)
		}
	}
	// 别人看 bob 的主页：有等级和签到天数，没有签到按钮和头衔提示。
	_, page = e.do(guest, "GET", "/u/bob", nil, nil)
	if !strings.Contains(page, "连续签到 1 天") || strings.Contains(page, "今天已签到") || strings.Contains(page, " 后可自行设置头衔") {
		t.Fatal("别人看主页不对")
	}
	// 1 级不能自己设头衔。
	if res, _ := e.do(bob, "POST", "/u/bob/title", url.Values{"title": {"新人"}}, nil); res.StatusCode != http.StatusForbidden {
		t.Fatalf("1 级设头衔应该 403：%d", res.StatusCode)
	}

	// 帖子页：名字旁边有等级。alice 签到 5 + 发主题 5 = 10 点。
	au, _ := e.svc.UserByName(ctx, "alice")
	boards, _ := e.svc.Boards(ctx)
	th, err := e.svc.CreateThread(ctx, au, boards[0].ID, "等级测试", "一楼")
	if err != nil {
		t.Fatal(err)
	}
	tp := "/t/" + strconv.Itoa(th.ID)
	e.wear(guest, "muse") // 右栏有楼主那张卡
	if _, page = e.do(guest, "GET", tp, nil, nil); !strings.Contains(page, `title="Lv1 沉星 · 10 经验">Lv1</span>`) || !strings.Contains(page, "楼主 · Lv1 沉星") {
		t.Fatal("帖子页应该显示等级")
	}

	// 管理员给 alice 设头衔：跳回版务卡；帖子页显示头衔；alice 看到"管理员设的"。
	res, _ = e.do(admin, "POST", "/u/alice/title", url.Values{"title": {" 猫咪观察员 "}}, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/u/alice#ban" {
		t.Fatalf("管理员设头衔：%d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if _, page = e.do(guest, "GET", tp, nil, nil); !strings.Contains(page, `<span class="user-title">猫咪观察员</span>`) {
		t.Fatal("帖子页应该显示头衔")
	}
	if _, page = e.do(alice, "GET", "/u/alice", nil, nil); !strings.Contains(page, "你的头衔由管理员设置") {
		t.Fatal("锁定的头衔要告诉本人")
	}
	// 管理员看 alice 的主页：版务卡里有头衔表单，值是现在的头衔。
	_, page = e.do(admin, "GET", "/u/alice", nil, nil)
	if !strings.Contains(page, `action="/u/alice/title"`) || !strings.Contains(page, `value="猫咪观察员"`) {
		t.Fatal("版务卡里应该有头衔表单")
	}
	// 太长：422，重新显示，版务卡展开，错误和输入的值都在。
	long := "这个头衔实在是太长了吧"
	res, page = e.do(admin, "POST", "/u/alice/title", url.Values{"title": {long}}, nil)
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(page, "头衔过长") || !strings.Contains(page, `id="ban" open`) || !strings.Contains(page, `value="`+long+`"`) {
		t.Fatalf("太长的头衔：%d", res.StatusCode)
	}
	// 管理日志里有一条。
	if _, page = e.do(admin, "GET", "/admin/log", nil, nil); !strings.Contains(page, "修改头衔") {
		t.Fatal("管理日志应该有修改头衔")
	}

	// 管理员清空（解锁），alice 到了 6 级：自己的主页上有头衔表单，能自己设。
	e.do(admin, "POST", "/u/alice/title", url.Values{"title": {""}}, nil)
	if err := e.svc.DB().User.UpdateOneID(au.ID).SetExp(600).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, page = e.do(alice, "GET", "/u/alice", nil, nil); !strings.Contains(page, `<summary class="linkish">设置头衔</summary>`) || !strings.Contains(page, `class="lv lv-t2"`) {
		t.Fatal("6 级的人应该能自己设头衔")
	}
	self := e.client(false)
	e.do(self, "POST", "/login", url.Values{"login": {"alice"}, "password": {"password-2"}}, nil)
	res, _ = e.do(self, "POST", "/u/alice/title", url.Values{"title": {"Cat Watcher"}}, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/u/alice#checkin" {
		t.Fatalf("自己设头衔：%d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if _, page = e.do(guest, "GET", "/u/alice", nil, nil); !strings.Contains(page, `<span class="user-title">Cat Watcher</span>`) {
		t.Fatal("主页应该显示自己设的头衔")
	}
	// 不能改别人的。
	if res, _ := e.do(self, "POST", "/u/bob/title", url.Values{"title": {"哈"}}, nil); res.StatusCode != http.StatusForbidden {
		t.Fatalf("改别人的头衔应该 403：%d", res.StatusCode)
	}
	// 游客提交会被要求登录。
	if res, _ := e.do(e.client(false), "POST", "/checkin", url.Values{}, nil); res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/login") {
		t.Fatalf("游客签到应该去登录：%d %s", res.StatusCode, res.Header.Get("Location"))
	}
}

// TestGiftFrame：签到刚好升到 Lv15，提示里说送了头像框；自己的主页一直提醒到领了为止，别人看不到提醒；
// 等级表写着每一级解锁什么。
func TestGiftFrame(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	hx := map[string]string{"HX-Request": "true"}
	alice, bob := e.client(false), e.client(false)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-1"}}, nil)
	e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@example.com"}, "password": {"password-2"}}, nil)
	u, err := e.svc.UserByName(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DB().User.UpdateOneID(u.ID).SetExp(forum.LevelMin(15) - 1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	_, page := e.do(alice, "GET", "/wallet", nil, nil)
	if !strings.Contains(page, "达到 Lv15 免费赠送") || !strings.Contains(page, "达到 Lv20 免费赠送") {
		t.Fatal("钱包里没到等级的写什么时候送")
	}
	if _, page = e.do(alice, "GET", "/u/alice?tab=levels", nil, nil); strings.Contains(page, `class="lv-gift"`) {
		t.Fatal("没到等级不提醒")
	}
	for _, s := range []string{"可自行设置头衔", "可购买头像框“萤火”", "赠送头像框“超新星”", "赠送头像框“不落星”"} {
		if !strings.Contains(page, `<span class="lv-perk">`+s+`</span>`) {
			t.Fatalf("等级表应该有 %q", s)
		}
	}
	if _, body := e.do(alice, "POST", "/checkin", url.Values{}, hx); !strings.Contains(body, "已升到 Lv15 超新星") || !strings.Contains(body, "赠送你头像框“超新星”，请前往钱包领取") {
		t.Fatalf("升级提示：%s", body)
	}
	const link = `<a class="lv-gift" href="/wallet#fr-supernova">`
	if _, page = e.do(alice, "GET", "/u/alice", nil, nil); !strings.Contains(page, link) || !strings.Contains(page, "领取头像框“超新星”") {
		t.Fatal("自己的主页应该提醒去领")
	}
	if _, page = e.do(bob, "GET", "/u/alice", nil, nil); strings.Contains(page, `class="lv-gift"`) {
		t.Fatal("别人看不到提醒")
	}
	if res, _ := e.do(alice, "POST", "/wallet/frame", url.Values{"do": {"buy"}, "frame": {"supernova"}}, nil); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/wallet?ok=buy&frame=supernova#frames" {
		t.Fatalf("领取：%d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if _, page = e.do(alice, "GET", "/wallet?ok=buy&frame=supernova", nil, nil); !strings.Contains(page, "已领取“超新星”，并已佩戴。") {
		t.Fatal("免费的说领到了，不说买下了")
	}
	if _, page = e.do(alice, "GET", "/u/alice", nil, nil); strings.Contains(page, `class="lv-gift"`) || !strings.Contains(page, "fr fr-supernova") {
		t.Fatal("领了以后戴上，不再提醒")
	}
}
