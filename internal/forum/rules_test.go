package forum_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/explog"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// fieldErr 是表单错误里 field 那一栏的文案，没有时是空的。
func fieldErr(err error, field string) string {
	var fe forum.FormError
	if errors.As(err, &fe) {
		return i18n.T(context.Background(), fe[field])
	}
	return ""
}

func TestRegisterRules(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, _ := setup(t, s)
		ann := register(t, s, "ann")
		in := forum.RegisterRulesInput{Names: " Admin* \n\n*客服*\nroot\nROOT\na*c*e", MailDeny: "@Mailinator.com\n*.temp.org"}
		if err := s.SetRegisterRules(ctx, ann, in); err != forum.ErrForbidden {
			t.Fatal("只有管理员能改", err)
		}
		if err := s.SetRegisterRules(ctx, admin, in); err != nil {
			t.Fatal(err)
		}
		r, err := s.Rules(ctx)
		if err != nil || strings.Join(r.Names, "|") != "admin*|*客服*|root|a*c*e" || strings.Join(r.MailDeny, "|") != "mailinator.com|temp.org" {
			t.Fatal(r, err)
		}
		for name, ok := range map[string]bool{"ADMIN2": false, "官方客服01": false, "Root": false, "root1": true, "abcde": false, "ace": false, "acd": true, "myadmin": true} {
			_, err := s.Register(ctx, name, "u"+name+"@example.com", "password123", "")
			if name == "官方客服01" {
				_, err = s.Register(ctx, name, "kf@example.com", "password123", "")
			}
			if got := fieldErr(err, "username") == ""; got != ok {
				t.Errorf("用户名 %s：%v", name, err)
			}
		}
		for mail, ok := range map[string]bool{"a@mailinator.com": false, "a@x.mailinator.com": false, "a@notmailinator.com": true, "b@temp.org": false} {
			_, err := s.Register(ctx, strings.NewReplacer("@", "_", ".", "_").Replace(mail)[:8], mail, "password123", "")
			if got := fieldErr(err, "email") == ""; got != ok {
				t.Errorf("邮箱 %s：%v", mail, err)
			}
		}
		// 第三方注册也一样
		if _, err := s.RegisterIdentity(ctx, forum.Identity{Provider: "github", Subject: "9"}, "admin9", "a9@mailinator.com", ""); fieldErr(err, "username") == "" || fieldErr(err, "email") == "" {
			t.Fatal("第三方注册也要按规则", err)
		}
		// 只收这几个
		if err := s.SetRegisterRules(ctx, admin, forum.RegisterRulesInput{MailOnly: "qq.com\ngmail.com"}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Register(ctx, "only1", "x@example.com", "password123", ""); !strings.Contains(fieldErr(err, "email"), "qq.com、gmail.com") {
			t.Fatal(err)
		}
		if _, err := s.Register(ctx, "only2", "x@qq.com", "password123", ""); err != nil {
			t.Fatal(err)
		}
		// 前后多写一个点的也认：.edu.cn 是"这个后缀都行"的常见写法
		if err := s.SetRegisterRules(ctx, admin, forum.RegisterRulesInput{MailOnly: ".edu.cn\nqq.com."}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Register(ctx, "only3", "x@pku.edu.cn", "password123", ""); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Register(ctx, "only4", "y@qq.com", "password123", ""); err != nil {
			t.Fatal(err)
		}
		if err := s.SetRegisterRules(ctx, admin, forum.RegisterRulesInput{MailOnly: "qq.com\ngmail.com"}); err != nil {
			t.Fatal(err)
		}
		// 填错的
		for _, bad := range []forum.RegisterRulesInput{{Names: "**"}, {MailDeny: "a@b.com"}, {MailOnly: "qq"}, {RegPerIP: -1}, {Names: strings.Repeat("长", 101)}} {
			if err := s.SetRegisterRules(ctx, admin, bad); !errors.As(err, &forum.FormError{}) {
				t.Errorf("%+v 应该不行：%v", bad, err)
			}
		}
		// 发帖限制单独存，互相不影响
		if err := s.SetPostRules(ctx, admin, forum.PostRulesInput{Gap: 5}); err != nil {
			t.Fatal(err)
		}
		if r, _ := s.Rules(ctx); r.Gap != 5 || len(r.MailOnly) != 2 {
			t.Fatal(r)
		}
	})
}

// 站长没存过名单时用自带的：容易让人当成管理员的名字不让注册，第一个注册的站长自己叫什么都行。
func TestStaffNames(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, err := s.Register(ctx, "admin", "boss@example.com", "password123", "")
		if err != nil || admin.Role != user.RoleAdmin {
			t.Fatal("站长自己可以叫 admin", err)
		}
		n := 0
		try := func(name string) string {
			n++
			_, err := s.Register(ctx, name, fmt.Sprintf("n%d@example.com", n), "password123", "")
			if msg := fieldErr(err, "username"); msg != "" {
				return msg
			}
			if err != nil {
				t.Fatal(name, err)
			}
			return ""
		}
		for _, name := range []string{"Admin2", "Administrator", "site_admin", "网站管理员", "论坛站長", "官方客服", "ROOT", "Moderator1"} {
			if try(name) == "" {
				t.Errorf("%s 注册上了", name)
			}
		}
		for _, name := range []string{"badminton", "羽毛球", "rooter", "supporter", "小站"} {
			if msg := try(name); msg != "" {
				t.Errorf("%s 不该拦：%s", name, msg)
			}
		}
		// 第三方注册不推荐这种名字，后台加的人不受限制
		if name, err := s.SuggestUsername(ctx, "admin-zhang"); err != nil || name != "" {
			t.Errorf("推荐了 %q %v", name, err)
		}
		if _, err := s.AddUser(ctx, admin, "客服小王", "kf@example.com"); err != nil {
			t.Error("站长自己加的客服", err)
		}
		// 只改发帖限制，名单还是自带的；存过名单以后听站长的，删空了就是不拦
		if err := s.SetPostRules(ctx, admin, forum.PostRulesInput{Gap: 5}); err != nil {
			t.Fatal(err)
		}
		if r, err := s.Rules(ctx); err != nil || len(r.Names) != 0 || try("admin3") == "" {
			t.Errorf("改了发帖限制以后：%v %v", r, err)
		}
		if err := s.SetRegisterRules(ctx, admin, forum.RegisterRulesInput{}); err != nil {
			t.Fatal(err)
		}
		if r, _ := s.Rules(ctx); r.Gap != 5 {
			t.Error("发帖限制丢了", r)
		}
		if msg := try("admin4"); msg != "" {
			t.Error("名单删空了还拦", msg)
		}
		if err := s.SetPostRules(ctx, admin, forum.PostRulesInput{}); err != nil {
			t.Fatal(err)
		}
		if msg := try("admin5"); msg != "" {
			t.Error("别的都清零以后，删空的名单又变回自带的了", msg)
		}
	})
}

func TestPostRules(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		now := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
		s.Now, s.Loc = func() time.Time { return now }, time.UTC
		admin, b := setup(t, s)
		ann := register(t, s, "ann")
		set := func(in forum.PostRulesInput) {
			t.Helper()
			if err := s.SetPostRules(ctx, admin, in); err != nil {
				t.Fatal(err)
			}
		}
		post := func(u *ent.User) error {
			_, err := s.CreateThread(ctx, u, b.ID, "一个主题", "正文")
			return err
		}
		// 刚注册的先等一会儿：发帖、私信都不行，给版主的私信可以
		set(forum.PostRulesInput{Wait: 10})
		if err := post(ann); !strings.Contains(fieldErr(err, "body"), "还需 10 分钟") {
			t.Fatal(err)
		}
		bob := register(t, s, "bob")
		if _, _, err := s.SendMessage(ctx, ann, bob, "在吗"); fieldErr(err, "body") == "" {
			t.Fatal("私信也要等", err)
		}
		if _, _, err := s.SendMessage(ctx, ann, admin, "站长好"); err != nil {
			t.Fatal("给版主的不用等", err)
		}
		if err := post(admin); err != nil {
			t.Fatal("管理员不受限制", err)
		}
		now = now.Add(10 * time.Minute)
		if err := post(ann); err != nil {
			t.Fatal(err)
		}
		// 两次之间隔一会儿，楼中楼也算
		set(forum.PostRulesInput{Gap: 30})
		th, err := s.CreateThread(ctx, bob, b.ID, "另一个主题", "正文")
		if err != nil {
			t.Fatal(err)
		}
		now = now.Add(12 * time.Second)
		if _, err := s.Reply(ctx, bob, th.ID, "自己顶", 0); !strings.Contains(fieldErr(err, "body"), "请 18 秒后再试") {
			t.Fatal(err)
		}
		now = now.Add(18 * time.Second)
		p, err := s.Reply(ctx, bob, th.ID, "自己顶", 0)
		if err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Second)
		if _, err := s.AddComment(ctx, bob, p.ID, "楼中楼", 0); fieldErr(err, "body") == "" {
			t.Fatal("楼中楼也要隔", err)
		}
		// 每天最多：删掉的也算，第二天重新数
		set(forum.PostRulesInput{Threads: 2, Replies: 2})
		if err := post(bob); err != nil {
			t.Fatal(err)
		}
		if err := post(bob); !strings.Contains(fieldErr(err, "body"), "每天最多 2 个") {
			t.Fatal(err)
		}
		if _, err := s.AddComment(ctx, bob, p.ID, "楼中楼", 0); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.DeletePost(ctx, bob, p.ID, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Reply(ctx, bob, th.ID, "再顶", 0); !strings.Contains(fieldErr(err, "body"), "每天最多 2 次") {
			t.Fatal(err)
		}
		now = now.Add(24 * time.Hour)
		if err := post(bob); err != nil {
			t.Fatal(err)
		}
		p, err = s.Reply(ctx, bob, th.ID, "第二天", 0)
		if err != nil {
			t.Fatal(err)
		}
		// 发出去太久不能再改，版主可以
		set(forum.PostRulesInput{Edit: 15})
		now = now.Add(15 * time.Minute)
		if _, err := s.EditPost(ctx, bob, p.ID, "", "改一下"); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Second)
		if _, err := s.EditPost(ctx, bob, p.ID, "", "再改一下"); !strings.Contains(fieldErr(err, "body"), "15 分钟") {
			t.Fatal(err)
		}
		if _, err := s.EditPost(ctx, admin, p.ID, "", "版主改的"); err != nil {
			t.Fatal(err)
		}
		if err := s.SetPostRules(ctx, admin, forum.PostRulesInput{Gap: forum.MaxRuleNumber + 1}); fieldErr(err, "gap") == "" {
			t.Fatal(err)
		}
	})
}

// TestPostRulesHeld：开了先审后发时，还在等审核的也算次数，不然能一口气攒好几篇，通过以后一起发出来。
func TestPostRulesHeld(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		now := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
		s.Now, s.Loc = func() time.Time { return now }, time.UTC
		admin, b := setup(t, s)
		ann := register(t, s, "ann")
		th, err := s.CreateThread(ctx, admin, b.ID, "站长的主题", "正文")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetReviewSettings(ctx, admin, forum.ReviewSettings{Mode: forum.ReviewAll}); err != nil {
			t.Fatal(err)
		}
		post := func() error {
			_, err := s.CreateThread(ctx, ann, b.ID, "一个主题", "正文")
			return err
		}
		reply := func() error {
			_, err := s.Reply(ctx, ann, th.ID, "回一下", 0)
			return err
		}
		if err := s.SetPostRules(ctx, admin, forum.PostRulesInput{Gap: 30, Threads: 1, Replies: 2}); err != nil {
			t.Fatal(err)
		}
		if err := post(); !errors.Is(err, forum.ErrHeld) {
			t.Fatal(err)
		}
		now = now.Add(12 * time.Second)
		if err := reply(); !strings.Contains(fieldErr(err, "body"), "请 18 秒后再试") {
			t.Fatal("在等审核的也要隔", err)
		}
		now = now.Add(18 * time.Second)
		if err := post(); !strings.Contains(fieldErr(err, "body"), "每天最多 1 个") {
			t.Fatal("在等审核的也算一个", err)
		}
		for range 2 {
			if err := reply(); !errors.Is(err, forum.ErrHeld) {
				t.Fatal(err)
			}
			now = now.Add(time.Minute)
		}
		if err := reply(); !strings.Contains(fieldErr(err, "body"), "每天最多 2 次") {
			t.Fatal(err)
		}
		// 驳回的不算：改好了还能再发。
		hs, err := s.HeldBy(ctx, ann)
		if err != nil || len(hs) != 3 {
			t.Fatal(len(hs), err)
		}
		for _, h := range hs {
			if h.Kind == "thread" {
				if _, err := s.Reject(ctx, admin, h.ID, "标题写清楚"); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := post(); !errors.Is(err, forum.ErrHeld) {
			t.Fatal(err)
		}
		now = now.Add(24 * time.Hour)
		if err := reply(); !errors.Is(err, forum.ErrHeld) {
			t.Fatal("第二天重新数", err)
		}
	})
}

func TestPoints(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		ann := register(t, s, "ann")
		p := forum.DefaultPoints
		p.ExpCheckin, p.CoinCheckin, p.ExpThread, p.ExpReply, p.ExpCap = 12, 0, 3, 0, 4
		if err := s.SetPoints(ctx, ann, p); err != forum.ErrForbidden {
			t.Fatal(err)
		}
		if err := s.SetPoints(ctx, admin, p); err != nil {
			t.Fatal(err)
		}
		res, err := s.Checkin(ctx, ann)
		if err != nil || res.Exp != 12 || res.Coins != 0 {
			t.Fatal(res, err)
		}
		th, err := s.CreateThread(ctx, ann, b.ID, "一个主题", "正文")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Reply(ctx, ann, th.ID, "不给经验", 0); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CreateThread(ctx, ann, b.ID, "又一个主题", "正文"); err != nil {
			t.Fatal(err)
		}
		if u, _ := s.DB().User.Get(ctx, ann.ID); u.Exp != 16 { // 12 + 3 + 0 + 剩下的 1
			t.Fatal("经验", u.Exp)
		}
		// 重新读进来还是这些
		if err := s.LoadRules(ctx); err != nil || s.Points() != p {
			t.Fatal(s.Points(), err)
		}
		p.CoinLevel = forum.MaxPoint + 1
		if err := s.SetPoints(ctx, admin, p); fieldErr(err, "coin_level") == "" {
			t.Fatal(err)
		}
		// 签到什么都不给时，照样签得上，流水里不留 0 的
		p = forum.DefaultPoints
		p.ExpCheckin, p.ExpStreak, p.CoinCheckin, p.CoinWeek = 0, 0, 0, 0
		if err := s.SetPoints(ctx, admin, p); err != nil {
			t.Fatal(err)
		}
		bob := register(t, s, "bob")
		if res, err := s.Checkin(ctx, bob); err != nil || res.Exp != 0 || res.Coins != 0 || res.Total != 1 {
			t.Fatal(res, err)
		}
		if n := s.DB().ExpLog.Query().Where(explog.UserID(bob.ID)).CountX(ctx); n != 0 {
			t.Fatal("不该记一条 0 的", n)
		}
		if err := s.SetPoints(ctx, admin, forum.DefaultPoints); err != nil || s.Points() != forum.DefaultPoints {
			t.Fatal(err)
		}
		if n, _ := s.DB().Setting.Query().Count(ctx); n > 0 {
			for _, x := range s.DB().Setting.Query().AllX(ctx) {
				if x.Key == "points" {
					t.Fatal("恢复默认以后不该再存着")
				}
			}
		}
	})
}

func TestIPBans(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		now := time.Now().UTC()
		s.Now = func() time.Time { return now }
		admin, _ := setup(t, s)
		ann := register(t, s, "ann")
		if err := s.AddIPBan(ctx, ann, forum.IPBanInput{Net: "192.0.2.1", Duration: "1d"}); err != forum.ErrForbidden {
			t.Fatal(err)
		}
		add := func(net, dur string, read bool) error {
			return s.AddIPBan(ctx, admin, forum.IPBanInput{Net: net, Duration: dur, Read: read, Mine: "192.0.2.200"})
		}
		for _, bad := range []string{"", "abc", "192.0.2.300", "10.0.0.0/7", "::/8", "192.0.2.200", "192.0.2.0/24", "::ffff:192.0.2.0/120"} {
			if err := add(bad, "1d", false); fieldErr(err, "net") == "" {
				t.Errorf("%q 应该不行：%v", bad, err)
			}
		}
		if err := add("192.0.2.1", "2d", false); fieldErr(err, "duration") == "" {
			t.Fatal("没有这个时长", err)
		}
		for _, x := range []struct {
			net  string
			dur  string
			read bool
		}{{"192.0.2.1", "1d", false}, {"198.51.100.77/24", "forever", true}, {"2001:db8:1::/64", "forever", false}, {"198.51.100.9", "forever", false}} {
			if err := add(x.net, x.dur, x.read); err != nil {
				t.Fatal(x, err)
			}
		}
		check := func(ip string, banned, read bool) {
			t.Helper()
			if b, r := s.IPBanned(ip); b != banned || r != read {
				t.Errorf("%s：%v %v", ip, b, r)
			}
		}
		check("192.0.2.1", true, false)
		check("::ffff:192.0.2.1", true, false)
		check("192.0.2.2", false, false)
		check("198.51.100.3", true, true)
		check("198.51.100.9", true, false) // 两条都中，按严的
		check("2001:db8:1::9", true, false)
		check("2001:db8:2::9", false, false)
		check("", false, false)
		// 重复封是改
		if err := add("198.51.100.0/24", "forever", false); err != nil {
			t.Fatal(err)
		}
		check("198.51.100.3", true, false)
		bans, _ := s.IPBans(ctx)
		if len(bans) != 4 || bans[0].Net != "198.51.100.0/24" || bans[0].By != admin.ID {
			t.Fatal(bans)
		}
		// 到期自己解开，下次改名单时清掉
		now = now.Add(25 * time.Hour)
		check("192.0.2.1", false, false)
		if err := s.RemoveIPBan(ctx, admin, "2001:db8:1::/64"); err != nil {
			t.Fatal(err)
		}
		check("2001:db8:1::9", false, false)
		if err := add("192.0.2.50", "7d", false); err != nil {
			t.Fatal(err)
		}
		if bans, _ = s.IPBans(ctx); len(bans) != 3 {
			t.Fatal(bans)
		}
		if err := s.LoadRules(ctx); err != nil {
			t.Fatal(err)
		}
		check("192.0.2.50", true, false)
	})
}
