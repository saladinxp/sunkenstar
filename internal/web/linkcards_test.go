package web_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/user"
)

// cardNet 是假的外网：地址 → 内容，记着各去了几次。
type cardNet struct {
	mu    sync.Mutex
	pages map[string]string
	hits  map[string]int
}

func (n *cardNet) RoundTrip(r *http.Request) (*http.Response, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	u := r.URL.String()
	n.hits[u]++
	b, ok := n.pages[u]
	if !ok {
		return nil, errors.New("no such host")
	}
	kind := "text/html; charset=utf-8"
	if strings.HasSuffix(u, ".png") {
		kind = "image/png"
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {kind}}, Body: io.NopCloser(strings.NewReader(b)), Request: r}, nil
}

func (n *cardNet) count(u string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.hits[u]
}

func TestLinkCards(t *testing.T) {
	const site = "http://bbs.example.com"
	e := newEnvArgs(t, "--base-url", site)
	img := image.NewRGBA(image.Rect(0, 0, 900, 500))
	for i := range img.Pix {
		img.Pix[i] = 200
	}
	img.Set(0, 0, color.Black)
	var pic bytes.Buffer
	if err := png.Encode(&pic, img); err != nil {
		t.Fatal(err)
	}
	net := &cardNet{hits: map[string]int{}, pages: map[string]string{
		"https://news.example.com/a":     `<title>x</title><meta property="og:title" content="今天的 <b>大新闻</b>"><meta property="og:description" content="说了点什么"><meta property="og:image" content="/a.png">`,
		"https://news.example.com/a.png": pic.String(),
		"https://www.example.org/b":      `<p>没有标题`,
	}}
	e.web.SetCardNet(net)
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	e.web.StartBackground(ctx)
	boss, cat, guest := joinAs(e, "站长", "boss"), joinAs(e, "阿猫", "cat"), e.client(true)

	id := openThread(e, cat, "看新闻", "看这个：\nhttps://news.example.com/a\n\nhttps://www.example.org/b\n\nhttps://down.example.net/c\n\n句子里的 https://news.example.com/inline 不算\n\n> https://news.example.com/quoted")
	path := "/t/" + strconv.Itoa(id)
	op := e.db.Post.Query().Where(post.ThreadID(id)).OnlyX(ctx)
	body := "/p/" + strconv.Itoa(op.ID) + "/body"
	var html string
	for i := 0; ; i++ { // 页面隔几秒来问：没好是 204，好了是 286
		res, h := e.do(guest, "GET", body, nil, nil)
		if res.StatusCode == 286 {
			html = h
			break
		}
		if res.StatusCode != http.StatusNoContent || i > 200 {
			t.Fatalf("%d", res.StatusCode)
		}
		time.Sleep(20 * time.Millisecond)
	}
	contains(t, "抓到以后", html, `<div class="post-body">`, `<p>看这个：</p>`, `class="lcard lcard-pic" href="https://news.example.com/a" rel="nofollow ugc noopener"`,
		"今天的 &lt;b&gt;大新闻&lt;/b&gt;", "说了点什么", `</svg>news.example.com</span>`, `<img class="lcard-img" src="/uploads/`,
		`<p><a href="https://www.example.org/b"`, `<p><a href="https://down.example.net/c"`, "<blockquote>")
	notContains(t, "抓到以后", html, "every 3s", "大新闻</b>")
	if strings.Count(html, "lcard-main") != 1 {
		t.Fatalf("只该有一张：\n%s", html)
	}
	for u, want := range map[string]int{"https://news.example.com/a": 1, "https://news.example.com/a.png": 1, "https://www.example.org/b": 1, "https://down.example.net/c": 1, "https://news.example.com/inline": 0, "https://news.example.com/quoted": 0} {
		if n := net.count(u); n != want {
			t.Errorf("%s 去了 %d 次，应为 %d", u, n, want)
		}
	}
	// 再贴一次用抓好的，不再去；没连上的先不试
	e.do(cat, "POST", path+"/reply", url.Values{"body": {"https://news.example.com/a\n\nhttps://down.example.net/c"}}, nil)
	_, html = e.do(guest, "GET", path, nil, nil)
	if strings.Count(html, "lcard-main") != 2 || strings.Contains(html, "every 3s") || net.count("https://news.example.com/a") != 1 || net.count("https://down.example.net/c") != 1 {
		t.Fatalf("第二次：%d 张，去了 %d 次", strings.Count(html, "lcard-main"), net.count("https://news.example.com/a"))
	}
	// 预览里有抓好的就显示，没有的不去抓
	_, html = e.do(cat, "POST", "/preview", url.Values{"body": {"https://news.example.com/a\n\nhttps://news.example.com/new"}}, nil)
	contains(t, "预览", html, "lcard-main", `>https://news.example.com/new</a>`)
	notContains(t, "预览", html, "every 3s")
	time.Sleep(50 * time.Millisecond)
	if net.count("https://news.example.com/new") != 0 {
		t.Fatal("预览就去抓了")
	}

	// 站内的主题：看得到的人才有标题
	own := site + path
	in := openThread(e, cat, "站内的", own+"\n\n"+own+"#f2\n\n"+site+"/about")
	_, html = e.do(guest, "GET", "/t/"+strconv.Itoa(in), nil, nil)
	contains(t, "站内", html, `class="lcard lcard-in" href="`+own+`"`, `<b class="lcard-title">看新闻</b>`, "1 回复")
	if strings.Count(html, "lcard-main") != 2 || net.count(own) != 0 {
		t.Fatalf("站内的：%d 张", strings.Count(html, "lcard-main"))
	}
	boards, _ := e.svc.Boards(ctx)
	hidden, err := e.svc.CreateBoard(ctx, "secret", "密室", "", boards[0].Color, 900)
	if err != nil {
		t.Fatal(err)
	}
	bossU := e.db.User.Query().Where(user.Username("站长")).OnlyX(ctx)
	st, err := e.svc.CreateThread(ctx, bossU, hidden.ID, "不能漏的标题", "内容")
	if err != nil {
		t.Fatal(err)
	}
	e.db.Board.UpdateOneID(hidden.ID).SetViewAccess(board.ViewAccessStaff).ExecX(ctx)
	link := openThread(e, cat, "贴个链接", site+"/t/"+strconv.Itoa(st.ID))
	if _, html = e.do(guest, "GET", "/t/"+strconv.Itoa(link), nil, nil); strings.Contains(html, "不能漏的标题") || strings.Contains(html, "lcard-main") {
		t.Fatal("漏了隐藏版块的标题")
	}
	if _, html = e.do(boss, "GET", "/t/"+strconv.Itoa(link), nil, nil); !strings.Contains(html, "不能漏的标题") {
		t.Fatal("站长看得到那个版块，该有标题")
	}

	// 站长关掉
	if res, _ := e.do(cat, "POST", "/admin/storage/cards", url.Values{}, nil); res.StatusCode < 400 {
		t.Fatalf("会员改了后台的开关：%d", res.StatusCode)
	}
	if _, html = e.do(boss, "POST", "/admin/storage/cards", url.Values{}, nil); !strings.Contains(html, "存好了，已经生效") {
		t.Fatal("没存成")
	}
	if _, html = e.do(guest, "GET", path, nil, nil); strings.Contains(html, "lcard-main") || !strings.Contains(html, `>https://news.example.com/a</a>`) {
		t.Fatal("关掉以后还是链接")
	}
	if on, _ := e.svc.LinkCardsOn(ctx); on {
		t.Fatal("没关掉")
	}
}
