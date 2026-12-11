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
