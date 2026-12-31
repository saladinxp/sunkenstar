package web_test

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/mail/mailtest"
)

var offLinkRe = regexp.MustCompile(`https://forum\.example\.com(/mail/off/[0-9]+\.[A-Za-z0-9_-]+)`)

// 从后台打开、有人回复、发出信、退订，走一遍。
func TestMailNoteFlow(t *testing.T) {
	e, fs := mailEnv(t, mailtest.Options{})
	ctx := context.Background()
	admin, cat, dog := e.client(true), e.client(true), e.client(true)
	reg := func(name, mail string) url.Values {
		return url.Values{"username": {name}, "email": {mail}, "password": {"password-1"}}
	}
	e.do(admin, "POST", "/register", reg("站长", "boss@example.com"), from("203.0.113.1"))
	e.do(cat, "POST", "/register", reg("阿猫", "cat@example.com"), from("203.0.113.2"))
	verifyMailTo(t, fs, "cat@example.com")
	e.do(dog, "POST", "/register", reg("小狗子", "dog@example.com"), from("203.0.113.3"))
	verifyMailTo(t, fs, "dog@example.com")
	if err := e.db.User.Update().SetEmailVerified(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}

	// 没打开时：账号设置里没有这一节，到点了也不发。
	if _, html := e.do(cat, "GET", "/settings/privacy", nil, nil); strings.Contains(html, `id="notice"`) {
		t.Fatal("站长没打开，不该有这个开关")
	}
	if _, html := e.do(e.client(true), "GET", "/privacy", nil, nil); strings.Contains(html, "提醒邮件") {
		t.Fatal("没打开时隐私政策不该提")
	}
	// 普通用户改不了后台的
	if resp, _ := e.do(cat, "POST", "/admin/mail/notes", url.Values{"on": {"1"}, "limit": {"9"}}, nil); resp.StatusCode < 400 {
		t.Fatalf("普通用户不能改：%d", resp.StatusCode)
	}
	resp, html := e.do(admin, "POST", "/admin/mail/notes", url.Values{"on": {"1"}, "limit": {"abc"}}, nil)
	if resp.StatusCode != 422 || !strings.Contains(html, "请填写 1 到 100000 之间的数字") || !strings.Contains(html, `value="abc"`) {
		t.Fatalf("数量没填对：%d", resp.StatusCode)
	}
	e.do(admin, "POST", "/admin/mail/notes", url.Values{"on": {"1"}, "limit": {"30"}}, nil)
	if _, html = e.do(admin, "GET", "/admin/mail", nil, nil); !strings.Contains(html, "今天已发送 0 封，最多 30 封") {
		t.Fatal("后台该显示今天发了几封")
	}
	if _, html = e.do(e.client(true), "GET", "/privacy", nil, nil); !strings.Contains(html, "提醒邮件") {
		t.Fatal("打开以后隐私政策要写明")
	}
	if _, html = e.do(cat, "GET", "/settings/privacy", nil, nil); !strings.Contains(html, `id="notice"`) || !regexp.MustCompile(`提醒邮件\s*</h2>`).MatchString(html) || !strings.Contains(html, "发送到 cat@example.com") {
		t.Fatal("账号设置里该有提醒邮件一节")
	}

	catU := e.db.User.Query().Where(user.Username("阿猫")).OnlyX(ctx)
	dogU := e.db.User.Query().Where(user.Username("小狗子")).OnlyX(ctx)
	boards, err := e.svc.Boards(ctx)
	if err != nil {
		t.Fatal(err)
	}
	th, err := e.svc.CreateThread(ctx, catU, boards[0].ID, "猫 <b>粮</b> 怎么选", "求推荐")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond) // 打开的时间只记到秒
	if _, err := e.svc.Reply(ctx, dogU, th.ID, "这句话不能出现在信里", 0); err != nil {
		t.Fatal(err)
	}
	if err := e.web.SendNotes(ctx); err != nil {
		t.Fatal(err)
	}
	fs.None(t, 100*time.Millisecond)

	// 过了半个小时，两个人都没来过。
	now := time.Now().Add(30 * time.Minute)
	e.svc.Now = func() time.Time { return now }
	if err := e.web.SendNotes(ctx); err != nil {
		t.Fatal(err)
	}
	m := fs.Wait(t, 5*time.Second)
	p, err := m.Parse()
	if err != nil {
		t.Fatal(err)
	}
	if m.To[0] != "cat@example.com" || !strings.HasPrefix(p.Subject, "小狗子 ") || !strings.Contains(p.Subject, "猫 <b>粮</b> 怎么选 · ") {
		t.Fatalf("%v %s", m.To, p.Subject)
	}
	for _, body := range []string{p.Text, p.HTML} {
		if strings.Contains(body, "这句话不能出现在信里") || !strings.Contains(body, "小狗子") || !strings.Contains(body, "https://forum.example.com/notifications") {
			t.Fatalf("信的内容不对：\n%s", body)
		}
	}
	if strings.Contains(p.HTML, "<b>粮</b>") {
		t.Fatal("标题要转义")
	}
	link := offLinkRe.FindStringSubmatch(p.Text)
	if link == nil || !strings.Contains(p.HTML, link[0]) {
		t.Fatal("信里要有退订链接")
	}
	raw := string(m.Data)
	if !strings.Contains(raw, "List-Unsubscribe: <"+link[0]+">") || !strings.Contains(raw, "List-Unsubscribe-Post: List-Unsubscribe=One-Click") {
		t.Fatalf("信头里要有退订：\n%s", raw[:600])
	}
	if err := e.web.SendNotes(ctx); err != nil {
		t.Fatal(err)
	}
	fs.None(t, 100*time.Millisecond) // 不会再发一遍

	// 打开链接只是问一下，点了才退；不用登录。
	guest := e.client(true)
	if resp, html = e.do(guest, "GET", link[1], nil, nil); resp.StatusCode != 200 || !strings.Contains(html, "阿猫") || !e.db.User.GetX(ctx, catU.ID).NoticeMail {
		t.Fatalf("打开链接不该直接退订：%d", resp.StatusCode)
	}
	if resp.Header.Get("Referrer-Policy") != "same-origin" || !strings.Contains(html, "noindex") {
		t.Fatal("退订页不能把链接带到别处，也不能被收录")
	}
	// 邮箱自己的退订按钮：不带 Cookie、不带 Origin，直接 POST 一下。
	if resp, html = e.do(guest, "POST", link[1], url.Values{"List-Unsubscribe": {"One-Click"}}, nil); resp.StatusCode != 200 || !strings.Contains(html, "已退订") {
		t.Fatalf("退订：%d", resp.StatusCode)
	}
	if e.db.User.GetX(ctx, catU.ID).NoticeMail {
		t.Fatal("该退掉了")
	}
	if resp, _ = e.do(guest, "GET", "/mail/off/1.abcd", nil, nil); resp.StatusCode != 404 {
		t.Fatalf("假链接：%d", resp.StatusCode)
	}
	if s := e.logs.String(); strings.Contains(s, link[1]) {
		t.Fatal("退订链接不能写进日志")
	}
	// 自己在账号设置里再打开
	e.do(cat, "POST", "/settings/notice", url.Values{"notice_mail": {"1"}}, nil)
	if !e.db.User.GetX(ctx, catU.ID).NoticeMail {
		t.Fatal("该打开了")
	}
}

// 匿名帖里的人，信里只写代号，发给版主的也一样。
func TestMailNoteAnon(t *testing.T) {
	e, fs := mailEnv(t, mailtest.Options{}, "--verify-email=false")
	ctx := context.Background()
	admin, dog := e.client(true), e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"boss@example.com"}, "password": {"password-1"}}, from("203.0.113.1"))
	e.do(dog, "POST", "/register", url.Values{"username": {"小狗子"}, "email": {"dog@example.com"}, "password": {"password-1"}}, from("203.0.113.2"))
	boss := e.db.User.Query().Where(user.Username("站长")).OnlyX(ctx)
	dogU := e.db.User.Query().Where(user.Username("小狗子")).OnlyX(ctx)
	b := e.db.Board.Query().FirstX(ctx)
	e.db.Board.UpdateOne(b).SetAnonymous(true).ExecX(ctx)
	if err := e.svc.SetMailNotes(ctx, boss, true, 10); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	th, err := e.svc.CreateThread(ctx, boss, b.ID, "树洞", "内容")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Reply(ctx, dogU, th.ID, "嗯", 0); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(30 * time.Minute)
	e.svc.Now = func() time.Time { return now }
	if err := e.web.SendNotes(ctx); err != nil {
		t.Fatal(err)
	}
	p, err := fs.Wait(t, 5*time.Second).Parse()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(p.Subject+p.Text+p.HTML, "小狗子") || !strings.Contains(p.Text, "树洞") {
		t.Fatalf("匿名帖不能写真名：%s\n%s", p.Subject, p.Text)
	}
}
