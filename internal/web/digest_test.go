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

var offDigestRe = regexp.MustCompile(`https://forum\.example\.com(/mail/off/d[0-9]+\.[A-Za-z0-9_-]+)`)

// 从后台打开、很久没来、发出信、退订，走一遍。
func TestDigestFlow(t *testing.T) {
	e, fs := mailEnv(t, mailtest.Options{}, "--verify-email=false")
	ctx := context.Background()
	admin, cat, dog := e.client(true), e.client(true), e.client(true)
	reg := func(name, mail string) url.Values {
		return url.Values{"username": {name}, "email": {mail}, "password": {"password-1"}}
	}
	e.do(admin, "POST", "/register", reg("站长", "boss@example.com"), from("203.0.113.1"))
	e.do(cat, "POST", "/register", reg("阿猫", "cat@example.com"), from("203.0.113.2"))
	e.do(dog, "POST", "/register", reg("小狗子", "dog@example.com"), from("203.0.113.3"))
	if _, html := e.do(e.client(true), "GET", "/privacy", nil, nil); strings.Contains(html, "热帖邮件") {
		t.Fatal("没打开时隐私政策不该提")
	}
	// 只打开热帖，不打开提醒
	set := url.Values{"digest": {"1"}, "days": {"7"}, "limit": {"30"}}
	if resp, _ := e.do(cat, "POST", "/admin/mail/notes", set, nil); resp.StatusCode < 400 {
		t.Fatalf("普通用户不能改：%d", resp.StatusCode)
	}
	bad := url.Values{"digest": {"1"}, "days": {"30"}, "limit": {"abc"}}
	if resp, html := e.do(admin, "POST", "/admin/mail/notes", bad, nil); resp.StatusCode != 422 || !strings.Contains(html, `name="days" value="30" checked`) {
		t.Fatalf("数量没填对时，选了的要留着：%d", resp.StatusCode)
	}
	e.do(admin, "POST", "/admin/mail/notes", set, nil)
	if _, html := e.do(admin, "GET", "/admin/mail", nil, nil); !strings.Contains(html, `name="days" value="7" checked`) || !strings.Contains(html, "今天已发送 0 封，最多 30 封") {
		t.Fatal("后台该显示选了 7 天")
	}
	if _, html := e.do(e.client(true), "GET", "/privacy", nil, nil); !strings.Contains(html, "你 7 天未访问时") || strings.Contains(html, "提醒邮件") {
		t.Fatal("打开以后隐私政策要写明")
	}
	_, html := e.do(cat, "GET", "/settings/privacy", nil, nil)
	if !strings.Contains(html, `name="digest_mail" value="1" checked`) || strings.Contains(html, `name="notice_mail"`) || !strings.Contains(html, "7 天未访问才会发送") {
		t.Fatal("账号设置里该只有热帖一项，默认开着")
	}

	catU := e.db.User.Query().Where(user.Username("阿猫")).OnlyX(ctx)
	dogU := e.db.User.Query().Where(user.Username("小狗子")).OnlyX(ctx)
	boards, err := e.svc.Boards(ctx)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.SetZone(time.UTC)
	noon := time.Now().UTC().Truncate(24 * time.Hour).Add(6*24*time.Hour + 12*time.Hour)
	e.svc.Now = func() time.Time { return noon }
	for _, title := range []string{"猫 <b>粮</b> 怎么选", "周末去哪", "第三个"} {
		th, err := e.svc.CreateThread(ctx, dogU, boards[0].ID, title, "这句话不能出现在信里")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Reply(ctx, dogU, th.ID, "自己顶一下", 0); err != nil {
			t.Fatal(err)
		}
	}
	e.do(dog, "GET", "/", nil, nil) // 小狗子还在
	e.do(admin, "GET", "/", nil, nil)
	if err := e.web.SendNotes(ctx); err != nil {
		t.Fatal(err)
	}
	fs.None(t, 100*time.Millisecond)
	noon = noon.Add(48 * time.Hour)
	if err := e.web.SendNotes(ctx); err != nil {
		t.Fatal(err)
	}
	m := fs.Wait(t, 5*time.Second)
	p, err := m.Parse()
	if err != nil {
		t.Fatal(err)
	}
	if len(m.To) != 1 || !strings.Contains(m.To[0], "cat@example.com") || !strings.Contains(p.Subject, "你离开期间的热门讨论") {
		t.Fatalf("发给 %v：%s", m.To, p.Subject)
	}
	for _, body := range []string{p.Text, p.HTML} {
		if !strings.Contains(body, "怎么选") || !strings.Contains(body, "周末去哪") || !strings.Contains(body, boards[0].Name+" · 1 条回复") ||
			!strings.Contains(body, "https://forum.example.com/t/") || strings.Contains(body, "不能出现") {
			t.Fatalf("信的内容不对：\n%s", body)
		}
	}
	if strings.Contains(p.HTML, "<b>粮</b>") {
		t.Fatal("标题要转义")
	}
	link := offDigestRe.FindStringSubmatch(p.Text)
	if link == nil || !strings.Contains(p.HTML, link[0]) || !strings.Contains(string(m.Data), "List-Unsubscribe: <"+link[0]+">") {
		t.Fatal("信里和信头里都要有退订链接")
	}
	if err := e.web.SendNotes(ctx); err != nil {
		t.Fatal(err)
	}
	fs.None(t, 100*time.Millisecond) // 不会再发一遍

	guest := e.client(true)
	if resp, html := e.do(guest, "GET", link[1], nil, nil); resp.StatusCode != 200 || !strings.Contains(html, "退订热帖邮件") || e.db.User.GetX(ctx, catU.ID).DigestMail != nil {
		t.Fatalf("打开链接不该直接退订：%d", resp.StatusCode)
	}
	if resp, html := e.do(guest, "POST", link[1], url.Values{"List-Unsubscribe": {"One-Click"}}, nil); resp.StatusCode != 200 || !strings.Contains(html, "已退订") {
		t.Fatalf("退订：%d", resp.StatusCode)
	}
	if u := e.db.User.GetX(ctx, catU.ID); u.DigestMail == nil || *u.DigestMail || !u.NoticeMail {
		t.Fatal("只退热帖，不动提醒邮件")
	}
	if s := e.logs.String(); strings.Contains(s, link[1]) || !strings.Contains(s, "发了热帖邮件") {
		t.Fatal("日志里该有发了几封，不能有退订链接")
	}
	// 自己在账号设置里再打开；勾掉时表单里只剩下 0
	e.do(cat, "POST", "/settings/notice", url.Values{"digest_mail": {"1", "0"}}, nil)
	if u := e.db.User.GetX(ctx, catU.ID); u.DigestMail == nil || !*u.DigestMail || !u.NoticeMail {
		t.Fatal("该打开了")
	}
	e.do(cat, "POST", "/settings/notice", url.Values{"digest_mail": {"0"}}, nil)
	if u := e.db.User.GetX(ctx, catU.ID); *u.DigestMail {
		t.Fatal("该关掉了")
	}
}
