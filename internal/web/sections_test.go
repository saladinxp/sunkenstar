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

func TestSections(t *testing.T) {
	e := newEnv(t)
	admin := regUser(t, e, "阿猫")
	bob := regUser(t, e, "bob")
	ctx := context.Background()
	guest := e.client(false)
	e.do(guest, "GET", "/", nil, nil) // 游客看的首页先存一份

	res, _ := e.do(bob, "POST", "/admin/sections", url.Values{"name": {"影音"}}, nil)
	expect(t, res, http.StatusForbidden)
	res, page := e.do(admin, "POST", "/admin/sections", url.Values{"name": {" "}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "没填名字", page, "名称不能为空")
	res, _ = e.do(admin, "POST", "/admin/sections", url.Values{"name": {"影音<b>"}}, nil)
	expect(t, res, http.StatusSeeOther)
	secs, err := e.svc.Sections(ctx)
	if err != nil || len(secs) != 1 {
		t.Fatal(secs, err)
	}
	id := strconv.Itoa(secs[0].ID)

	form := url.Values{"slug": {"movies"}, "name": {"电影"}, "color": {"red"}, "position": {"1"}, "section": {id}, "view": {"all"}, "thread": {"all"}, "reply": {"all"}}
	res, _ = e.do(admin, "POST", "/admin/boards", form, nil)
	expect(t, res, http.StatusSeeOther)
	if _, err := e.svc.CreateBoardIn(ctx, forum.BoardInput{Slug: "plain", Name: "没有分区的", Position: 99}); err != nil {
		t.Fatal(err)
	}
	e.web.ForgetCaches()

	// 四种外观的导航、发帖页和搜索页选版块的地方都分了组，名字转义过。
	for _, skin := range []string{"muse", "tide", "nano", "clean"} {
		c := e.client(true)
		e.do(c, "GET", "/skin/"+skin+"?next=/", nil, nil)
		_, page := e.do(c, "GET", "/", nil, nil)
		contains(t, skin+"的首页", page, "影音&lt;b&gt;", "/b/movies", "/b/plain")
		if i, j := strings.Index(page, "/b/plain"), strings.Index(page, "影音&lt;b&gt;"); i > j {
			t.Errorf("%s：没有分区的版块应该排在分区前面", skin)
		}
	}
	for _, path := range []string{"/new", "/search"} {
		_, page = e.do(admin, "GET", path, nil, nil)
		contains(t, path, page, `<optgroup label="影音&lt;b&gt;">`)
	}

	res, _ = e.do(admin, "POST", "/admin/sections/"+id, url.Values{"name": {"视听"}, "position": {"5"}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, page = e.do(guest, "GET", "/", nil, nil)
	contains(t, "改名以后游客看到的", page, "视听")
	res, _ = e.do(bob, "POST", "/admin/sections/"+id+"/delete", url.Values{}, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(admin, "POST", "/admin/sections/"+id+"/delete", url.Values{}, nil)
	expect(t, res, http.StatusSeeOther)
	_, page = e.do(guest, "GET", "/", nil, nil)
	contains(t, "删掉以后", page, "/b/movies")
	lacksText(t, "删掉以后", page, "视听")
	res, _ = e.do(admin, "POST", "/admin/sections/"+id+"/delete", url.Values{}, nil)
	expect(t, res, http.StatusNotFound)
}

// TestBoardIcon：没选图标的版块自动配一个，站长在后台或者用接口能换，乱填的当作自动。
func TestBoardIcon(t *testing.T) {
	e := newEnv(t)
	admin := regUser(t, e, "阿猫")
	ctx := context.Background()
	icon := func() string {
		t.Helper()
		b, err := e.svc.BoardBySlug(ctx, "movies")
		if err != nil {
			t.Fatal(err)
		}
		return b.Icon
	}
	form := url.Values{"slug": {"movies"}, "name": {"电影"}, "color": {"red"}, "position": {"1"}}
	res, _ := e.do(admin, "POST", "/admin/boards", form, nil)
	expect(t, res, http.StatusSeeOther)
	if icon() != "" {
		t.Fatalf("没选图标时应该存空的（自动）：%q", icon())
	}
	b, _ := e.svc.BoardBySlug(ctx, "movies")
	edit := "/admin/boards/" + strconv.Itoa(b.ID)
	_, page := e.do(admin, "GET", edit, nil, nil)
	contains(t, "修改版块", page, `name="icon" value="" checked`, `name="icon" value="moon"`, `title="月亮"`)

	form.Set("icon", "moon")
	res, _ = e.do(admin, "POST", edit, form, nil)
	expect(t, res, http.StatusSeeOther)
	if icon() != "moon" {
		t.Fatalf("选了月亮，存的是 %q", icon())
	}
	_, page = e.do(admin, "GET", edit, nil, nil)
	contains(t, "再打开时", page, `name="icon" value="moon" checked`)
	form.Set("icon", `"><script>`)
	res, _ = e.do(admin, "POST", edit, form, nil)
	expect(t, res, http.StatusSeeOther)
	if icon() != "" {
		t.Fatalf("乱填的图标应该当作自动：%q", icon())
	}
}

// TestTideSea：潮汐首页没有能画鲸鱼的今日卡时有一条横幅，排在今日话题、今日最佳下面（沉星卡的位置）；版块页没有。
func TestTideSea(t *testing.T) {
	e := newEnv(t)
	c := regUser(t, e, "阿猫")
	ctx := context.Background()
	admin, err := e.db.User.Query().First(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const sea = `class="tide-sea"`
	set := func(topics ...string) {
		t.Helper()
		if err := e.svc.SetDailyTopics(ctx, admin, topics); err != nil {
			t.Fatal(err)
		}
		e.web.ForgetCaches()
	}
	set()
	e.do(c, "GET", "/skin/tide?next=/", nil, nil) // 这个客户端不跟着跳转
	_, page := e.do(c, "GET", "/", nil, nil)
	contains(t, "没有今日卡", page, sea)
	_, page = e.do(c, "GET", "/b/chat", nil, nil)
	lacksText(t, "版块页", page, sea)
	set("最近单曲循环的一首歌是什么？")
	_, page = e.do(c, "GET", "/", nil, nil)
	contains(t, "只有一张今日话题", page, "today-topic")
	lacksText(t, "只有一张今日话题时鲸鱼画在那张卡上", page, sea)

	bob := regUser(t, e, "bob")
	res, _ := e.do(bob, "POST", "/new", url.Values{"board": {"1"}, "title": {"有人喜欢的帖子"}, "body": {"正文"}}, nil)
	op, err := e.svc.PostAt(ctx, mustAtoi(t, strings.TrimPrefix(res.Header.Get("Location"), "/t/")), 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ToggleReaction(ctx, admin, op.ID, "👍"); err != nil {
		t.Fatal(err)
	}
	e.web.ForgetCaches()
	_, page = e.do(c, "GET", "/", nil, nil)
	topic, best, whale, list := strings.Index(page, "today-topic"), strings.Index(page, "today-best"), strings.Index(page, sea), strings.Index(page, `class="tide-panel"`)
	if topic < 0 || best < topic || whale < best || list < whale {
		t.Fatalf("鲸鱼横幅要在两张今日卡下面、列表上面：话题 %d，最佳 %d，鲸鱼 %d，列表 %d", topic, best, whale, list)
	}
}
