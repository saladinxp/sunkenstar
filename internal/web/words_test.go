package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// TestWordsAdmin 测后台的敏感词页：只有管理员能进、保存以后 PRG、出错 422 留着填的内容、
// "试一试"（HTMX 只回结果，没有脚本时整页）、目录里有链接。
func TestWordsAdmin(t *testing.T) {
	e := newEnv(t)
	admin := regUser(t, e, "站长")
	alice := regUser(t, e, "alice")
	mod := regUser(t, e, "bob")
	res, _ := e.do(admin, "POST", "/u/bob/role", url.Values{"role": {"moderator"}}, nil)
	expect(t, res, http.StatusSeeOther)

	// 普通人和版主都进不了，也改不了、试不了。
	for _, c := range []*http.Client{alice, mod} {
		res, _ = e.do(c, "GET", "/admin/words", nil, nil)
		expect(t, res, http.StatusForbidden)
		res, _ = e.do(c, "POST", "/admin/words", url.Values{"block": {"x"}}, nil)
		expect(t, res, http.StatusForbidden)
		res, _ = e.do(c, "POST", "/admin/words/test", url.Values{"sample": {"x"}}, nil)
		expect(t, res, http.StatusForbidden)
	}

	res, html := e.do(admin, "GET", "/admin/words", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "空的词表页", html, "敏感词", `action="/admin/words"`, `name="block"`, `name="flag"`, `name="replace"`,
		`name="sample"`, `hx-post="/admin/words/test"`, `formaction="/admin/words/test#try"`, "怎么算命中", ">空<",
		`href="/admin/words" class="admin-nav-out on" aria-current="page"`)
	res, html = e.do(admin, "GET", "/admin/policies", nil, nil)
	contains(t, "别的后台页的目录", html, `href="/admin/words"`)

	// 保存：拆成一行一个，去掉空行和重复，PRG 到 ?saved=1。
	form := url.Values{
		"block":   {"代开发票\n\n  buy   followers \n代 开 发 票"},
		"flag":    {"加微信"},
		"replace": {"草泥马\ndamn = darn"},
	}
	res, _ = e.do(admin, "POST", "/admin/words", form, nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); loc != "/admin/words?saved=1" {
		t.Fatalf("Location = %q", loc)
	}
	res, html = e.do(admin, "GET", "/admin/words?saved=1", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "保存以后", html, "已保存", "代开发票\nbuy followers</textarea>", "草泥马\ndamn=darn</textarea>", ">2 个<", ">1 个<")
	rules, err := e.svc.WordRules(context.Background())
	if err != nil || len(rules.Block) != 2 || len(rules.Flag) != 1 || len(rules.Replace) != 2 {
		t.Fatalf("存下的词表：%+v, %v", rules, err)
	}

	// 出错：422，提示里有出错的词，三个框都留着刚才填的原样。
	long := strings.Repeat("长", 41)
	res, html = e.do(admin, "POST", "/admin/words", url.Values{"block": {"新词\n" + long}, "flag": {"新标记"}, "replace": {"x"}, "sample": {"留着"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "词太长", html, "“"+long+"”太长了", "新词\n"+long+"</textarea>", "新标记</textarea>", "留着</textarea>", `aria-invalid="true"`)
	res, html = e.do(admin, "POST", "/admin/words", url.Values{"flag": {"！！"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "只有标点", html, "“！！”里只有标点和空格")
	if r2, _ := e.svc.WordRules(context.Background()); len(r2.Block) != 2 {
		t.Fatalf("出错时词表被改了：%+v", r2)
	}

	// 试一试：用表单里的词表（还没保存的也算），HTMX 只回结果那一块。
	hx := map[string]string{"HX-Request": "true"}
	try := url.Values{"block": {"傻逼"}, "flag": {"加微信"}, "replace": {"草泥马"}, "sample": {"草泥马，加 微 信，你是傻.逼"}}
	res, html = e.do(admin, "POST", "/admin/words/test", try, hx)
	expect(t, res, http.StatusOK)
	contains(t, "试一试的结果", html, "words-v-block", "发不出去", "内容里有不允许出现的词：傻逼",
		`<mark class="wm wm-replace">＊＊＊</mark>`, `<mark class="wm wm-flag">加 微 信</mark>`, `<mark class="wm wm-block">傻.逼</mark>`,
		"<dd>加微信</dd>", "<dd>草泥马</dd>")
	notContains(t, "HTMX 只回片段", html, "<html", "admin-nav")

	res, html = e.do(admin, "POST", "/admin/words/test", url.Values{"flag": {"加微信"}, "sample": {"加微信"}}, hx)
	contains(t, "只有标记", html, "words-v-flag", "能发出去，同时进举报队列")
	res, html = e.do(admin, "POST", "/admin/words/test", url.Values{"replace": {"damn=darn"}, "sample": {"Damn it"}}, hx)
	contains(t, "只有替换", html, "words-v-replace", `<mark class="wm wm-replace">darn</mark> it`)
	res, html = e.do(admin, "POST", "/admin/words/test", url.Values{"block": {"spam"}, "sample": {"spammer & <b>"}}, hx)
	contains(t, "没命中", html, "words-v-clean", "能直接发出去", "spammer &amp; &lt;b&gt;")
	res, html = e.do(admin, "POST", "/admin/words/test", url.Values{"sample": {""}}, hx)
	contains(t, "没填文字", html, "先在上面贴一段文字")

	// 没有脚本：整页，填的内容都留着，结果在页面里。
	res, html = e.do(admin, "POST", "/admin/words/test", try, nil)
	expect(t, res, http.StatusOK)
	contains(t, "整页的试一试", html, "admin-nav", "傻逼</textarea>", "草泥马，加 微 信，你是傻.逼</textarea>", "发不出去", ">1 个<")

	// 试一试不改存着的词表。
	if r3, _ := e.svc.WordRules(context.Background()); len(r3.Block) != 2 || r3.Block[0] != "代开发票" {
		t.Fatalf("试一试改了词表：%+v", r3)
	}
}

// TestWordsPosting 测发帖时过敏感词：禁止词 422、提示里有命中的词、填的内容留着；
// 替换词保存时换掉；标记词照常发出去，举报队列里显示"自动标记"和命中的词。
func TestWordsPosting(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := regUser(t, e, "站长")
	alice := regUser(t, e, "alice")
	res, _ := e.do(admin, "POST", "/admin/words", url.Values{"block": {"代开发票"}, "flag": {"加微信"}, "replace": {"草泥马"}}, nil)
	expect(t, res, http.StatusSeeOther)
	boards, _ := e.svc.Boards(ctx)
	board := strconv.Itoa(boards[0].ID)

	// 发帖被拦：422，提示里写着命中的词，标题和正文留着。
	res, html := e.do(alice, "POST", "/new", url.Values{"board": {board}, "title": {"出售"}, "body": {"可以代 开 发 票"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "发帖被拦", html, "内容里有不允许出现的词：代开发票", "可以代 开 发 票")

	// 替换：存下的是换过的。
	res, _ = e.do(alice, "POST", "/new", url.Values{"board": {board}, "title": {"草泥马是羊驼"}, "body": {"真的，草泥马！"}}, nil)
	expect(t, res, http.StatusSeeOther)
	loc, _ := url.Parse(res.Header.Get("Location"))
	threadPath := loc.Path
	id, _ := strconv.Atoi(strings.TrimPrefix(threadPath, "/t/"))
	th, err := e.svc.Thread(ctx, id)
	if err != nil || th.Title != "＊＊＊是羊驼" {
		t.Fatalf("标题没换：%+v, %v", th, err)
	}

	// 回帖被拦：整页是 422、回复框里留着；HTMX 是把提示换进回复框上面（HTMX 不换 4xx 的内容，所以是 200）。
	res, html = e.do(alice, "POST", threadPath+"/reply", url.Values{"body": {"代开发票找我"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "回帖被拦", html, "内容里有不允许出现的词：代开发票", "代开发票找我</textarea>")
	res, html = e.do(alice, "POST", threadPath+"/reply", url.Values{"body": {"代开发票找我"}, "page": {"1"}}, map[string]string{"HX-Request": "true"})
	expect(t, res, http.StatusOK)
	if res.Header.Get("HX-Retarget") != "#reply-error" || !strings.Contains(html, "代开发票") {
		t.Fatalf("HTMX 回帖被拦：%v %q", res.Header, html)
	}

	// 标记：照常发出去，举报队列里是"自动标记"，不链到 /u/?。
	res, _ = e.do(alice, "POST", threadPath+"/reply", url.Values{"body": {"想要的加微信"}}, nil)
	expect(t, res, http.StatusSeeOther)
	res, html = e.do(admin, "GET", "/admin/reports", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "举报队列", html, "想要的加微信", `class="report-auto"`, "自动标记", `<code class="report-word">加微信</code>`, "敏感词")
	notContains(t, "没有举报人", html, `href="/u/?"`, `href="/u/%3f"`)
	res, html = e.do(admin, "GET", "/admin/reports", nil, map[string]string{"Accept-Language": "en"})
	contains(t, "英文的举报队列", html, "Auto-flagged", "Watched words")
}
