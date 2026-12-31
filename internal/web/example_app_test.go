package web_test

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/forum"
)

// 把 examples/lucky-draw 真的跑起来，接到测试的论坛上：登录、同意、转几次，星砂对得上。没装 python3 的机器跳过。
func TestLuckyDrawExample(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("没有 python3")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	self, dbFile := "http://127.0.0.1:"+strconv.Itoa(port), filepath.Join(t.TempDir(), "lucky.db")

	e := newEnv(t)
	ctx := context.Background()
	regUser(t, e, "站长")
	cat := regUser(t, e, "阿猫")
	key, a, err := e.svc.CreateApp(ctx, mustUser(t, e, "站长"), forum.AppInput{
		Name: "幸运转盘", HomeURL: self, Callbacks: self + "/back", Scopes: []string{forum.ScopeMembers, forum.ScopeCoins, forum.ScopeNotify}, CoinCap: 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if a, err = e.svc.SetAppFace(ctx, mustUser(t, e, "站长"), a.ID, forum.FaceInput{Places: forum.CardPlaces, Audience: forum.CardAll, URL: self + "/forum"}); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(py, "-I", "../../examples/lucky-draw/lucky.py")
	cmd.Env = append(os.Environ(), "FORUM_URL="+e.srv.URL, "CLIENT_ID="+a.ClientID, "CLIENT_SECRET="+key, "SELF_URL="+self,
		"PORT="+strconv.Itoa(port), "DB="+dbFile, "PYTHONIOENCODING=utf-8", "NO_PROXY=127.0.0.1", "no_proxy=127.0.0.1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || !strings.Contains(line, self) {
		t.Fatal("没开起来：", line, err)
	}

	jar, _ := cookiejar.New(nil)
	app := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	do := func(req *http.Request, err error) (*http.Response, string) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if req.Method == http.MethodPost {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		res, err := app.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res, string(b)
	}
	get := func(u string) (*http.Response, string) { return do(http.NewRequest("GET", u, nil)) }

	// 不是从这个浏览器出去的，不认
	res, page := get(self + "/back?code=x&state=y")
	if res.StatusCode != 400 {
		t.Fatal(res.Status, page)
	}
	// 登录：跳到论坛，点同意，跳回来
	res, _ = get(self + "/login")
	ask := res.Header.Get("Location")
	if !strings.HasPrefix(ask, e.srv.URL+"/oauth/authorize?") {
		t.Fatal(ask)
	}
	res, page = e.do(cat, "GET", strings.TrimPrefix(ask, e.srv.URL), nil, nil)
	expect(t, res, 200)
	contains(t, "同意页", page, "幸运转盘")
	f := formOf(page)
	f.Set("do", "allow")
	_, page = e.do(cat, "POST", "/oauth/authorize", f, nil)
	m := refreshRe.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("没有跳回去：", page)
	}
	res, page = get(strings.ReplaceAll(m[1], "&amp;", "&"))
	if res.StatusCode != 303 {
		t.Fatal(res.Status, page)
	}
	// 没星砂转不了，一点不扣
	me := mustUser(t, e, "阿猫")
	coins := func(n int) {
		t.Helper()
		if err := e.svc.DB().User.UpdateOneID(me.ID).SetCoins(n).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	coins(0)
	_, page = get(self + "/")
	contains(t, "登录好了", page, "阿猫，你有 0 星砂")
	form := url.Values{"form": {regexp.MustCompile(`name="form" value="([^"]+)"`).FindStringSubmatch(page)[1]}}
	spin := func() (*http.Response, string) {
		return do(http.NewRequest("POST", self+"/spin", strings.NewReader(form.Encode())))
	}
	if res, page = spin(); res.StatusCode != 409 || mustUser(t, e, "阿猫").Coins != 0 {
		t.Fatal("没星砂也转了：", res.Status, page)
	}
	// 转二十次，每次说中了多少，余额就该是多少
	have := 200
	coins(have)
	won := regexp.MustCompile(`中了 (\d+) 星砂|没中`)
	for i := range 20 {
		res, page = spin()
		if res.StatusCode != 200 {
			t.Fatal(i, res.Status, page)
		}
		w := won.FindStringSubmatch(page)
		if w == nil {
			t.Fatal("没说中没中：", page)
		}
		n, _ := strconv.Atoi(w[1])
		have += n - 5
		if got := mustUser(t, e, "阿猫").Coins; got != have {
			t.Fatalf("第 %d 次：中了 %d，应该有 %d，实际 %d", i+1, n, have, got)
		}
	}
	contains(t, "页面上的余额", page, "你有 "+strconv.Itoa(have)+" 星砂")
	// 扣了钱还没发奖时断了：下次点，用同一个 key 接着做，不会扣两回
	kill := exec.Command(py, "-I", "-c", "import sqlite3,sys;d=sqlite3.connect(sys.argv[1]);d.execute(\"insert into spins(key,who,won,step) values ('spin-broken',?,10,'new')\",(int(sys.argv[2]),));d.commit()", dbFile, strconv.Itoa(me.ID))
	if out, err := kill.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if _, _, err := e.svc.AppCoins(ctx, a, me.ID, -5, "spin-broken", "转盘"); err != nil {
		t.Fatal(err)
	}
	if _, page = spin(); !strings.Contains(page, "中了 10 星砂") || mustUser(t, e, "阿猫").Coins != have+5 {
		t.Fatalf("断了以后接不上：%d，原来 %d\n%s", mustUser(t, e, "阿猫").Coins, have, page)
	}
	have += 5
	// 首页的卡片：图传上来了，按一下就转，余额对得上；主页上多了一行
	var front string
	for range 100 {
		if _, front = e.do(cat, "GET", "/", nil, nil); strings.Contains(front, "幸运转盘") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	contains(t, "首页", front, "幸运转盘", "转一次", `<figure class="xa-art"><img src="/uploads/`)
	press := "/apps/cards/" + cardID(t, front) + "/press"
	for i := range 5 {
		_, page = e.do(cat, "POST", press, url.Values{"do": {"spin"}, "agree": {"1"}}, hx)
		w := regexp.MustCompile(`<b>(\d+)</b>\s*<span>星砂</span>|<b>没中</b>`).FindStringSubmatch(page)
		if w == nil {
			t.Fatal("卡片上没说中没中：", page)
		}
		n, _ := strconv.Atoi(w[1])
		have += n - 5
		if got := mustUser(t, e, "阿猫").Coins; got != have {
			t.Fatalf("卡片上第 %d 次：中了 %d，应该有 %d，实际 %d", i+1, n, have, got)
		}
	}
	for range 100 {
		if _, page = e.do(cat, "GET", "/u/"+url.PathEscape("阿猫"), nil, nil); strings.Contains(page, "转过 26 次") { // 前面二十次，断过的一次，再加五次
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	contains(t, "主页", page, "正在使用", "幸运转盘", "转过 26 次")
	coins(0)
	_, page = e.do(cat, "POST", press, url.Values{"do": {"spin"}}, hx)
	contains(t, "没星砂", page, "需要 5 星砂，你当前有 0")
	coins(have)
	// 别的网站替他点的不算
	if res, _ = do(http.NewRequest("POST", self+"/spin", strings.NewReader("form=x"))); res.StatusCode != 403 {
		t.Fatal(res.Status)
	}
	// 他在论坛里取消了同意：扣不了，请他重新登录
	if err := e.svc.DropGrant(ctx, me.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if res, _ = spin(); res.StatusCode != 409 || mustUser(t, e, "阿猫").Coins != have {
		t.Fatal("取消了还能扣：", res.Status)
	}
	if _, page = get(self + "/"); !strings.Contains(page, "重新登录一下") {
		t.Fatal(page)
	}
}
