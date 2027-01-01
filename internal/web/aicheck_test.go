package web_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/ent/aicheck"
	"sunkenstar/internal/forum"
)

// fakeAI 是一个假的、兼容 OpenAI 接口的服务：正文里有"加微信"的说是广告，有"违规"的说违反规矩，别的没问题。
type fakeAI struct {
	*httptest.Server
	mu     sync.Mutex
	status int // 不是 0 就一直回这个状态码
	dumb   bool
	seen   []map[string]string // 收到的帖子
	keys   []string
	system string
}

func newFakeAI(t *testing.T) *fakeAI {
	f := &fakeAI{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var q struct {
			Messages []struct{ Content string }
		}
		var post map[string]string
		if err := json.Unmarshal(raw, &q); err != nil || len(q.Messages) != 2 || json.Unmarshal([]byte(q.Messages[1].Content), &post) != nil {
			t.Errorf("请求不对：%s", raw)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.status != 0 {
			w.WriteHeader(f.status)
			_, _ = io.WriteString(w, `{"error":{"message":"<b>nope</b>"}}`)
			return
		}
		f.seen, f.keys, f.system = append(f.seen, post), append(f.keys, r.Header.Get("Authorization")), q.Messages[0].Content
		kind := "ok"
		switch {
		case f.dumb:
		case strings.Contains(post["body"], "加微信"):
			kind = "spam"
		case strings.Contains(post["body"], "违规"):
			kind = "rule"
		}
		out, _ := json.Marshal(map[string]string{"reason": "留了联系方式 <拉人>", "verdict": kind})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": string(out)}, "finish_reason": "stop"}},
			"usage":   map[string]int{"prompt_tokens": 400, "completion_tokens": 20},
		})
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeAI) set(status int, dumb bool) {
	f.mu.Lock()
	f.status, f.dumb = status, dumb
	f.mu.Unlock()
}

func (f *fakeAI) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.seen)
}

func (f *fakeAI) form(kv ...string) url.Values {
	v := url.Values{"provider": {"other"}, "url": {f.URL + "/v1"}, "key": {"sk-secret-1"}, "model": {"small"}}
	for i := 0; i < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	return v
}

// waitAI 等后台查完。
func (e *env) waitAI() {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	e.web.WaitAI(ctx)
	if ctx.Err() != nil {
		e.t.Fatal("后台查了很久没查完")
	}
}

// TestAISettings 测设置页：谁能看、填错了、先试再存、换一家要重填密钥、密钥不回显、关掉。
func TestAISettings(t *testing.T) {
	fs := newFakeAI(t)
	e := newEnv(t)
	admin, alice := e.client(false), e.client(false)
	e.do(admin, "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-1"}}, from("203.0.113.1"))
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-2"}}, from("203.0.113.2"))

	for _, c := range []*http.Client{alice, e.client(false)} {
		for _, p := range []string{"/admin/ai", "/admin/ai/off", "/admin/ai/rules", "/admin/ai/test"} {
			if res, _ := e.do(c, "POST", p, fs.form("force", "1"), nil); res.StatusCode < 300 || strings.HasPrefix(res.Header.Get("Location"), "/admin") {
				t.Fatalf("%s 不该让别人用：%d", p, res.StatusCode)
			}
		}
		if res, _ := e.do(c, "GET", "/admin/ai", nil, nil); res.StatusCode == http.StatusOK {
			t.Fatal("设置页不该让别人看")
		}
	}
	if e.configFile() != "" || fs.count() != 0 {
		t.Fatal("别人提交的不该存，也不该去连")
	}

	res, html := e.do(admin, "GET", "/admin/ai", nil, nil)
	expect(t, res, 200)
	contains(t, "没接过时的页面", html, `value="deepseek" checked`, `data-p="glm"`, "未接入", `href="/admin/ai" class="on" aria-current="page"`)
	notContains(t, "没接过时的页面", html, `action="/admin/ai/rules`, `action="/admin/ai/off"`, `action="/admin/ai/test`)
	if cc := res.Header.Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Errorf("设置页不该留在浏览器缓存里：%q", cc)
	}
	_, html = e.do(admin, "GET", "/admin/ai", nil, map[string]string{"Accept-Language": "en"})
	contains(t, "英文页面", html, `value="openai" checked`, "AI spam check")
	res, html = e.do(admin, "POST", "/admin/ai/test", url.Values{"sample": {"你好"}}, map[string]string{"HX-Request": "true"})
	expect(t, res, 200)
	contains(t, "没接时试一试", html, "未接入")

	// 填错了。
	for _, x := range []struct {
		form url.Values
		want string
	}{
		{fs.form("provider", "gemini"), "请选择服务商"},
		{fs.form("provider", "deepseek", "key", ""), "请填写密钥，中间不能有空格"},
		{fs.form("key", "sk 1"), "请填写密钥，中间不能有空格"},
		{fs.form("url", "http://api.example.com/v1"), "地址格式须为"},
		{fs.form("url", ""), "地址格式须为"},
		{fs.form("model", ""), "请按照对方文档填写型号"},
		{fs.form("model", "a b"), "请按照对方文档填写型号"},
	} {
		res, html := e.do(admin, "POST", "/admin/ai", x.form, nil)
		expect(t, res, 422)
		contains(t, "填错了的页面", html, x.want, `id="ai-err"`)
	}
	if fs.count() != 0 || e.configFile() != "" {
		t.Fatal("填错了不该去连，也不该存")
	}

	// 连上了但是判错了、对方报错：都不存，填的东西还在。
	fs.set(0, true)
	res, html = e.do(admin, "POST", "/admin/ai", fs.form(), nil)
	expect(t, res, 422)
	contains(t, "判错了", html, "small 将一条明显的广告判定为正常帖子", `name="force" value="1"`, `value="sk-secret-1"`)
	fs.set(401, false)
	res, html = e.do(admin, "POST", "/admin/ai", fs.form(), nil)
	expect(t, res, 422)
	contains(t, "密钥不对", html, "对方不接受此密钥", "401 &lt;b&gt;nope&lt;/b&gt;")
	if e.configFile() != "" {
		t.Fatal("没试成不该存")
	}
	fs.set(0, false)
	res, _ = e.do(admin, "POST", "/admin/ai", fs.form(), nil)
	expect(t, res, 303)
	if loc := res.Header.Get("Location"); loc != "/admin/ai?done=tested" {
		t.Fatal(loc)
	}
	contains(t, "配置文件", e.configFile(), "SUNKENSTAR_AI_PROVIDER=other", "SUNKENSTAR_AI_KEY=sk-secret-1", "SUNKENSTAR_AI_URL="+fs.URL+"/v1", "SUNKENSTAR_AI_MODEL=small")
	res, html = e.do(admin, "GET", "/admin/ai?done=tested", nil, nil)
	expect(t, res, 200)
	contains(t, "接上以后", html, `class="fig sc rb is-on is-k`, "已暂时隐藏", "正在使用 127.0.0.1 · small", "能够正确区分广告和普通帖子", `action="/admin/ai/rules#rules"`, `action="/admin/ai/off"`, "今天已检查 0 条，上限 300 条", "隐私政策中已自动写明")
	notContains(t, "接上以后", html, "sk-secret-1")

	// 密钥留空：没换地方就接着用存着的，换了地址、换了一家要重新填（不能把存着的密钥发给别人）。
	n := fs.count()
	res, _ = e.do(admin, "POST", "/admin/ai", fs.form("key", "", "model", "small-2"), nil)
	expect(t, res, 303)
	if fs.keys[n] != "Bearer sk-secret-1" {
		t.Fatalf("应该用存着的密钥：%q", fs.keys[n])
	}
	res, html = e.do(admin, "POST", "/admin/ai", fs.form("provider", "deepseek", "key", "", "model", ""), nil)
	expect(t, res, 422)
	contains(t, "换了一家", html, "请填写新服务商的密钥")
	n = fs.count()
	res, _ = e.do(admin, "POST", "/admin/ai", fs.form("key", "", "url", fs.URL+"/v2"), nil)
	expect(t, res, 303)
	if fs.keys[n] != "" {
		t.Fatal("换了地址，存着的密钥不能跟过去")
	}
	contains(t, "配置文件", e.configFile(), "/v2")
	notContains(t, "配置文件", e.configFile(), "sk-secret-1")
	n = fs.count()
	if res, _ = e.do(admin, "POST", "/admin/ai", fs.form("key", "", "url", fs.URL+"/v2"), nil); res.Header.Get("Location") != "/admin/ai?done=saved" || fs.count() != n {
		t.Fatal("什么都没改就不用再试")
	}
	fs.set(500, false)
	if res, _ = e.do(admin, "POST", "/admin/ai", fs.form("force", "1"), nil); res.Header.Get("Location") != "/admin/ai?done=saved" {
		t.Fatal("先不管也能存")
	}
	fs.set(0, false)

	// 怎么查。
	res, html = e.do(admin, "POST", "/admin/ai/rules", url.Values{"posts": {"0"}, "days": {""}, "per_day": {"abc"}, "act": {"x"}, "notes": {"将保留"}}, nil)
	expect(t, res, 422)
	contains(t, "怎么查填错了", html, "两项均为 0 时不会审查任何用户", "须在 1 到 100000 之间", "请选择一项。", ">将保留</textarea>")
	res, _ = e.do(admin, "POST", "/admin/ai/rules", url.Values{"posts": {"7"}, "days": {"0"}, "per_day": {"20"}, "act": {"flag"}, "notes": {"除二手版外禁止出售商品"}}, nil)
	expect(t, res, 303)
	if a, _ := e.svc.AISettings(context.Background()); a != (forum.AISettings{Posts: 7, PerDay: 20, Act: forum.AIFlag, Notes: "除二手版外禁止出售商品"}) {
		t.Fatalf("%+v", a)
	}

	// 试一试：带着站里的规矩去问，没 JS 时整页回来。
	res, html = e.do(admin, "POST", "/admin/ai/test", url.Values{"sample": {"这是违规的"}}, map[string]string{"HX-Request": "true"})
	expect(t, res, 200)
	contains(t, "试一试", html, "words-v-flag", "违反本站规则", "留了联系方式 &lt;拉人&gt;", "400 输入、20 输出")
	if !strings.Contains(fs.system, "除二手版外禁止出售商品") {
		t.Fatal("要带上站里的规矩")
	}
	res, html = e.do(admin, "POST", "/admin/ai/test", url.Values{"sample": {"加微信领钱"}}, nil)
	expect(t, res, 200)
	contains(t, "没 JS 时试一试", html, "<!doctype html>", "words-v-block", ">加微信领钱</textarea>")

	// 站长自己写了隐私政策：把要加的那一段给他。
	if err := e.svc.SetPolicy(context.Background(), mustUser(t, e, "阿猫"), forum.PolicyPrivacy, "我们很重视隐私。"); err != nil {
		t.Fatal(err)
	}
	_, html = e.do(admin, "GET", "/admin/ai", nil, nil)
	contains(t, "自己写了隐私政策", html, "请将这一段加入其中", "会自动发给127.0.0.1")

	res, _ = e.do(admin, "POST", "/admin/ai/off", url.Values{}, nil)
	expect(t, res, 303)
	if strings.Contains(e.configFile(), "SUNKENSTAR_AI") || e.svc.AIOn.Load() {
		t.Fatal("关掉以后设置要删掉")
	}
	if strings.Contains(e.logs.String(), "sk-secret") {
		t.Fatal("日志里不能有密钥")
	}
}

// TestAILocked 测用环境变量设的：后台只能看。
func TestAILocked(t *testing.T) {
	t.Setenv("SUNKENSTAR_AI_KEY", "sk-env-1")
	e := newEnvArgs(t, "--ai-provider", "deepseek")
	admin := e.client(false)
	e.do(admin, "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-1"}}, nil)
	res, html := e.do(admin, "GET", "/admin/ai", nil, nil)
	expect(t, res, 200)
	contains(t, "锁住的页面", html, "正在使用 DeepSeek（深度求索） · deepseek-flash", "--ai-provider", "SUNKENSTAR_AI_KEY", `action="/admin/ai/rules#rules"`)
	notContains(t, "锁住的页面", html, "sk-env-1", `name="provider"`, `action="/admin/ai/off"`)
	for _, p := range []string{"/admin/ai", "/admin/ai/off"} {
		if res, _ := e.do(admin, "POST", p, url.Values{"provider": {"other"}}, nil); res.Header.Get("Location") != "/admin/ai" || !e.svc.AIOn.Load() || e.configFile() != "" {
			t.Fatalf("%s 锁住了不该改得了", p)
		}
	}
	// 隐私政策里自动写上，关于页也打得开。
	res, html = e.do(e.client(true), "GET", "/privacy", nil, nil)
	expect(t, res, 200)
	contains(t, "隐私政策", html, "识别垃圾广告", "会自动发给DeepSeek（深度求索）")
}

// TestAIFlow 从头走一遍：新人发广告，马上看得到，AI 看过以后藏起来，作者和版主各看到什么，放回去和确认删除。
func TestAIFlow(t *testing.T) {
	fs := newFakeAI(t)
	e := newEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); e.waitAI() })
	admin, alice, bob := e.client(false), e.client(false), e.client(false)
	e.do(admin, "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-1"}}, from("203.0.113.1"))
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-2"}}, from("203.0.113.2"))
	e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@example.com"}, "password": {"password-3"}}, from("203.0.113.3"))
	res, _ := e.do(admin, "POST", "/admin/ai", fs.form(), nil)
	expect(t, res, 303)
	e.web.StartBackground(ctx)
	tried := fs.count()

	boards, _ := e.svc.Boards(ctx)
	board := strconv.Itoa(boards[0].ID)
	post := func(c *http.Client, title, body string) string {
		t.Helper()
		res, _ := e.do(c, "POST", "/new", url.Values{"board": {board}, "title": {title}, "body": {body}}, nil)
		expect(t, res, 303)
		loc := res.Header.Get("Location")
		if !strings.HasPrefix(loc, "/t/") {
			t.Fatalf("应该直接发出来：%s", loc)
		}
		return strings.SplitN(loc, "#", 2)[0]
	}
	guest := e.client(false)
	ok := post(alice, "能够正确区分广告和普通帖子", "今天天气不错")
	e.waitAI()
	ad := post(alice, "轻松赚钱", "加微信 example_ad 领任务")
	e.waitAI()
	if fs.count() != tried+2 {
		t.Fatalf("问了 %d 次", fs.count()-tried)
	}
	if got := fs.seen[tried+1]; got["title"] != "轻松赚钱" || got["body"] != "加微信 example_ad 领任务" || got["board"] != boards[0].Name || strings.Contains(strings.Join([]string{got["body"], got["title"], got["about"]}, " "), "alice") {
		t.Fatalf("发过去的 %v", got)
	}

	// 别人：没有了，首页也没有。
	for _, c := range []*http.Client{guest, bob} {
		res, _ = e.do(c, "GET", ad, nil, nil)
		expect(t, res, 404)
		_, html := e.do(c, "GET", "/", nil, nil)
		contains(t, "首页", html, "能够正确区分广告和普通帖子")
		notContains(t, "首页", html, "轻松赚钱")
	}

	// 作者：页头提醒，"我的待审核"里看得到，不说 AI 的理由；看过以后不再提醒。
	_, html := e.do(alice, "GET", "/", nil, nil)
	contains(t, "作者的首页", html, "你有 1 条帖子已暂时隐藏", `href="/pending"`)
	res, html = e.do(alice, "GET", "/pending", nil, nil)
	expect(t, res, 200)
	contains(t, "我的待审核", html, "暂时隐藏", "轻松赚钱", "加微信 example_ad 领任务", "该内容被判定为广告")
	notContains(t, "我的待审核", html, "留了联系方式", "你有 1 条帖子已暂时隐藏")
	_, html = e.do(alice, "GET", "/", nil, nil)
	notContains(t, "看过以后的首页", html, "你有 1 条帖子已暂时隐藏")

	// 版主：导航上的数字、举报队列、帖子页。
	_, html = e.do(admin, "GET", "/admin/reports", nil, nil)
	contains(t, "举报队列", html, "轻松赚钱", "已暂时隐藏", "report-ai-tag", "留了联系方式 &lt;拉人&gt;", "恢复显示", "标有“已暂时隐藏”的内容当前其他用户无法查看")
	res, html = e.do(admin, "GET", ad, nil, nil)
	expect(t, res, 200)
	contains(t, "版主看藏起来的主题", html, "AI 判断此主题疑似广告", "AI 的理由：留了联系方式 &lt;拉人&gt;", `name="action" value="restore"`)
	th, _ := e.svc.ThreadFor(ctx, idFrom(t, ad), nil)
	if th != nil {
		t.Fatal("游客不该看得到")
	}
	c, err := e.db.AICheck.Query().Where(aicheck.StatusEQ(aicheck.StatusHidden)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pid := strconv.Itoa(c.PostID)

	// 开放接口：说清楚是先藏起来的，理由单独放。
	tok, _, err := e.svc.CreateAPIToken(ctx, mustUser(t, e, "阿猫"), forum.APITokenInput{Name: "test", Scopes: []string{forum.ScopeModerate}})
	if err != nil {
		t.Fatal(err)
	}
	_, body := (apiClient{e, tok}).raw("GET", "/api/v1/reports", "")
	contains(t, "接口里的举报", body, `"hidden":true`, `"ai_note":"留了联系方式 `, `"reasons":{"`)
	notContains(t, "接口里的举报", body, `"notes"`)

	// 放回去：大家又看得到了，作者收到通知。
	res, _ = e.do(admin, "POST", "/admin/reports/"+pid+"/dismiss", url.Values{}, nil)
	expect(t, res, 303)
	for _, c := range []*http.Client{guest, bob} {
		res, _ = e.do(c, "GET", ad, nil, nil)
		expect(t, res, 200)
	}
	_, html = e.do(alice, "GET", "/notifications", nil, nil)
	contains(t, "作者的通知", html, "已通过审核")

	// 回帖：版主在帖子里看到理由，点删除就是确认；作者知道被删了。
	res, _ = e.do(alice, "POST", ok+"/reply", url.Values{"body": {"想要的加微信 example_ad"}}, nil)
	expect(t, res, 303)
	e.waitAI()
	_, html = e.do(bob, "GET", ok, nil, nil)
	contains(t, "别人看这一楼", html, "此楼层已暂时隐藏，等待版主处理")
	notContains(t, "别人看这一楼", html, "example_ad", "留了联系方式")
	_, html = e.do(admin, "GET", ok, nil, nil)
	contains(t, "版主看这一楼", html, "AI 的理由：留了联系方式", "恢复显示")
	r, err := e.db.AICheck.Query().Where(aicheck.StatusEQ(aicheck.StatusHidden)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	res, _ = e.do(admin, "POST", "/p/"+strconv.Itoa(r.PostID)+"/delete", url.Values{}, nil)
	expect(t, res, 303)
	_, html = e.do(alice, "GET", "/", nil, nil)
	contains(t, "作者的首页", html, `href="/pending"`)
	_, html = e.do(alice, "GET", "/pending", nil, nil)
	contains(t, "我的待审核", html, "版主查看后已删除", "想要的加微信 example_ad</textarea>")

	// 对方出错：帖子照常显示，后台说得清楚，换好了马上接着查。
	fs.set(503, false)
	late := post(alice, "又来一条", "加微信 again")
	e.waitAI()
	res, _ = e.do(guest, "GET", late, nil, nil)
	expect(t, res, 200)
	_, html = e.do(admin, "GET", "/admin/ai", nil, nil)
	contains(t, "出错以后的设置页", html, " 请求失败，稍后会自动重试", "对方当前繁忙", "503 &lt;b&gt;nope&lt;/b&gt;", "正在排队的有 1 条", " is-bad", "帖子正常显示，不受影响")
	notContains(t, "出错时图上不画成照常隐藏", html, "已暂时隐藏", `class="rb-ok"`, `id="rb-beam"`)
	fs.set(0, false)
	res, _ = e.do(admin, "POST", "/admin/ai", fs.form("model", "small-2"), nil)
	expect(t, res, 303)
	e.waitAI()
	res, _ = e.do(guest, "GET", late, nil, nil)
	expect(t, res, 404)
	_, html = e.do(admin, "GET", "/admin/ai", nil, nil)
	contains(t, "好了以后的设置页", html, "还有 1 条待处理")
	notContains(t, "好了以后的设置页", html, " 请求失败，稍后会自动重试")
}

func idFrom(t *testing.T, path string) int {
	t.Helper()
	n, err := strconv.Atoi(strings.TrimPrefix(path, "/t/"))
	if err != nil {
		t.Fatalf("%s：%v", path, err)
	}
	return n
}
