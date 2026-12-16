package forum_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// TestWordMatching 测命中规则：中文词忽略中间的空格标点和零宽字符、不分全角半角大小写；
// 英文词要整词；替换以后再找禁止词和标记词。
func TestWordMatching(t *testing.T) {
	s := forum.New(nil, "sqlite")
	r := forum.WordRules{
		Block:   []string{"傻逼", "spam", "buy now", "ＶＸ号"},
		Flag:    []string{"加微信", "casino"},
		Replace: []forum.WordSub{{From: "草泥马"}, {From: "damn", To: "darn"}, {From: "泥马", To: "XX"}},
	}
	for _, c := range []struct {
		in           string
		block, flag  []string
		out          string
		replacedSome bool
	}{
		{in: "你是傻 逼吗", block: []string{"傻逼"}},
		{in: "傻.逼", block: []string{"傻逼"}},
		{in: "傻\u200b逼", block: []string{"傻逼"}},
		{in: "傻子逼急了", block: nil},
		{in: "SPAM here", block: []string{"spam"}},
		{in: "Ｓｐａｍ!", block: []string{"spam"}},
		{in: "no-spam-please", block: []string{"spam"}},
		{in: "spammer and antispam", block: nil},
		{in: "BUY   NOW", block: []string{"buy now"}},
		{in: "buynow", block: nil},
		{in: "我的vx号是", block: []string{"ＶＸ号"}},
		// 换个写法也躲不过：数学字体、带圈的字、叠上去的符号、重音、连字、兼容汉字。
		{in: "𝐬𝐩𝐚𝐦!", block: []string{"spam"}},
		{in: "ⓢⓟⓐⓜ", block: []string{"spam"}},
		{in: "s\u0332p\u0332a\u0332m\u0332", block: []string{"spam"}},
		{in: "spám", block: []string{"spam"}},
		{in: "s\u0336p\u0336a\u0336mmer", block: nil},
		{in: "傻\u0336逼\u0336", block: []string{"傻逼"}},
		{in: "傻\ufe0f逼", block: []string{"傻逼"}},
		{in: "我的ⅴⅹ号", block: []string{"ＶＸ号"}},
		{in: "加㊙微信", flag: nil},
		{in: "加 微 信 看看", flag: []string{"加微信"}},
		{in: "Casino night", flag: []string{"casino"}},
		{in: "草 泥 马！", out: "＊＊＊！", replacedSome: true},
		{in: "Damn it, DAMN", out: "darn it, darn", replacedSome: true},
		{in: "你泥马的", out: "你XX的", replacedSome: true},
		{in: "é d\u0332a\u0332mn\u0301! é", out: "é darn! é", replacedSome: true}, // 只换命中的，别的原样
		{in: "①草\u0336泥\u0336马\u0336②", out: "①＊＊＊②", replacedSome: true},
		{in: "完全正常的一句话 class pass", out: "完全正常的一句话 class pass"},
		// 拆开来各加各的颜色、大小也躲不过；不是记号的 {…} 是正文，照旧算字。
		{in: "你是[傻]{red}[逼]{blue}吗", block: []string{"傻逼"}},
		{in: "[傻]{red big}逼", block: []string{"傻逼"}},
		{in: "[傻]{随便}逼", block: nil},
		{in: "[草泥马]{red}！", out: "[＊＊＊]{red}！", replacedSome: true},
	} {
		res := s.TestWords(r, c.in)
		if !slices.Equal(res.Block, c.block) || !slices.Equal(res.Flag, c.flag) {
			t.Errorf("%q: block=%q flag=%q, want %q %q", c.in, res.Block, res.Flag, c.block, c.flag)
		}
		if c.out != "" && res.Text != c.out {
			t.Errorf("%q → %q, want %q", c.in, res.Text, c.out)
		}
		if (len(res.Replace) > 0) != c.replacedSome {
			t.Errorf("%q: replaced %q", c.in, res.Replace)
		}
	}
	// 日文的浊点、泰文的元音也是组合字符，去掉就成了别的字：不能乱去。半角假名算同一个词。
	r4 := forum.WordRules{Block: []string{"ばか", "ガチャ", "น้ำ"}}
	for in, hit := range map[string]bool{"はか参り": false, "ばかだ": true, "は\u3099か": true, "カチャカチャ": false, "ｶﾞﾁｬ": true, "น้ำ": true, "นำ": false} {
		if res := s.TestWords(r4, in); (len(res.Block) > 0) != hit {
			t.Errorf("%q: block=%q", in, res.Block)
		}
	}
	// 替换以后才找禁止词：换掉的就不算了。
	r2 := forum.WordRules{Block: []string{"坏词"}, Replace: []forum.WordSub{{From: "坏词", To: "好词"}}}
	if res := s.TestWords(r2, "坏词"); res.Text != "好词" || len(res.Block) != 0 {
		t.Errorf("先替换再找：%+v", res)
	}

	// "试一试"标出每一处命中：替换成的字、禁止词、标记词；一样的词出现几次标几次，
	// 中文词连中间夹的标点一起标；重叠时禁止盖过标记。
	r3 := forum.WordRules{
		Block:   []string{"傻逼", "微信"},
		Flag:    []string{"加微信"},
		Replace: []forum.WordSub{{From: "草泥马"}},
	}
	type seg = forum.WordSeg
	segs := s.TestWords(r3, "草泥马，你傻.逼，加微信，傻逼").Segments()
	want := []seg{
		{"＊＊＊", "replace"}, {"，你", ""}, {"傻.逼", "block"}, {"，", ""},
		{"加", "flag"}, {"微信", "block"}, {"，", ""}, {"傻逼", "block"},
	}
	if !slices.Equal(segs, want) {
		t.Errorf("Segments = %q, want %q", segs, want)
	}
	if segs := s.TestWords(r3, "普通的话").Segments(); !slices.Equal(segs, []seg{{"普通的话", ""}}) {
		t.Errorf("没命中：%q", segs)
	}
	if segs := s.TestWords(forum.WordRules{}, "x").Segments(); !slices.Equal(segs, []seg{{"x", ""}}) {
		t.Errorf("空词表：%q", segs)
	}
	if segs := s.TestWords(r3, "").Segments(); segs != nil {
		t.Errorf("空文字：%q", segs)
	}

	// 拆词表：去空白、注释、重复（大小写和中间的标点不同也算重复）。
	if got := forum.WordLines(" Spam \nspam\n# 注释\n\n傻  逼\n傻逼\nＳＰＡＭ"); !slices.Equal(got, []string{"Spam", "傻 逼"}) {
		t.Errorf("WordLines = %q", got)
	}
	subs := forum.WordSubLines("草泥马\ndamn = darn\n=没有词\n草 泥 马=重复")
	if len(subs) != 2 || subs[0] != (forum.WordSub{From: "草泥马"}) || subs[1] != (forum.WordSub{From: "damn", To: "darn"}) {
		t.Errorf("WordSubLines = %+v", subs)
	}
	if forum.WordSubText(subs) != "草泥马\ndamn=darn" {
		t.Errorf("WordSubText = %q", forum.WordSubText(subs))
	}
}

func TestWordRules(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")

		// 只有管理员能改；词太长、只有标点、太多都不行。
		_, err := s.SetWordRules(ctx, alice, forum.WordRules{Block: []string{"x"}})
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.SetWordRules(ctx, admin, forum.WordRules{Block: []string{strings.Repeat("长", 41)}})
		formErr(t, err, "block", i18n.With("err.words_long", strings.Repeat("长", 41)))
		_, err = s.SetWordRules(ctx, admin, forum.WordRules{Flag: []string{"！！"}})
		formErr(t, err, "flag", i18n.With("err.words_empty", "！！"))
		_, err = s.SetWordRules(ctx, admin, forum.WordRules{Block: []string{"!!!"}})
		formErr(t, err, "block", i18n.With("err.words_empty", "!!!"))
		many := make([]string, forum.MaxWords+1)
		for i := range many {
			many[i] = "词" + strings.Repeat("a", i%30) + string(rune('一'+i))
		}
		_, err = s.SetWordRules(ctx, admin, forum.WordRules{Block: many})
		formErr(t, err, "block", "err.words_many")
		_, err = s.SetWordRules(ctx, admin, forum.WordRules{Replace: []forum.WordSub{{From: "a", To: strings.Repeat("长", 41)}}})
		formErr(t, err, "replace", i18n.With("err.words_long", strings.Repeat("长", 41)))

		rules := forum.WordRules{
			Block:   []string{"傻逼", "spam"},
			Flag:    []string{"加微信"},
			Replace: []forum.WordSub{{From: "草泥马"}},
		}
		if _, err := s.SetWordRules(ctx, admin, rules); err != nil {
			t.Fatal(err)
		}
		if got, err := s.WordRules(ctx); err != nil || len(got.Block) != 2 || got.Replace[0].From != "草泥马" {
			t.Fatalf("WordRules = %+v, %v", got, err)
		}

		// 发帖：标题、正文、投票选项里的禁止词都拦下来，提示里带着词。
		_, err = s.CreateThread(ctx, alice, b.ID, "傻 逼标题", "正文")
		formErr(t, err, "title", i18n.With("err.words_blocked", "傻逼"))
		_, err = s.CreateThread(ctx, alice, b.ID, "标题", "看 SPAM 和 傻逼")
		formErr(t, err, "body", i18n.With("err.words_blocked", "傻逼, spam"))
		_, err = s.CreateThreadIn(ctx, alice, forum.ThreadInput{BoardID: b.ID, Title: "投票", Body: "选一个",
			Poll: &forum.PollInput{Options: []string{"好", "spam"}, MaxChoices: 1, Days: 0}})
		formErr(t, err, "poll_options", i18n.With("err.words_blocked", "spam"))

		// 替换：存进去的就是换过的。
		th, err := s.CreateThread(ctx, alice, b.ID, "草泥马是羊驼", "草泥马很可爱")
		if err != nil {
			t.Fatal(err)
		}
		op, err := s.DB().Post.Query().Where().First(ctx)
		if err != nil {
			t.Fatal(err)
		}
		th, _ = s.DB().Thread.Get(ctx, th.ID)
		if th.Title != "＊＊＊是羊驼" || op.Body != "＊＊＊很可爱" {
			t.Fatalf("替换：%q %q", th.Title, op.Body)
		}

		// 标记：照常发出去，自动举报（没有举报人），同一层楼只有一条没处理的。
		p, err := s.Reply(ctx, bob, th.ID, "要资源的加 微 信", 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.EditPost(ctx, bob, p.ID, "", "要资源的加微信，快"); err != nil {
			t.Fatal(err)
		}
		reps, err := s.DB().Report.Query().Where(report.PostID(p.ID)).All(ctx)
		if err != nil || len(reps) != 1 || reps[0].ReporterID != nil || reps[0].Reason != report.ReasonWords || reps[0].Note != "加微信" {
			t.Fatalf("自动举报：%+v, %v", reps, err)
		}
		groups, err := s.OpenReports(ctx, admin, 10)
		if err != nil || len(groups) != 1 || groups[0].Post.ID != p.ID {
			t.Fatalf("举报队列：%+v, %v", groups, err)
		}
		if rc := groups[0].Reasons(); len(rc) != 1 || rc[0].Reason != report.ReasonWords {
			t.Fatalf("理由：%+v", rc)
		}
		// 普通人举报不能选"敏感词"。
		_, err = s.Report(ctx, alice, p.ID, report.ReasonWords, "")
		formErr(t, err, "reason", "err.report_reason")

		// 编辑也过：改成带禁止词的不行。
		_, err = s.EditPost(ctx, bob, p.ID, "", "spam spam")
		formErr(t, err, "body", i18n.With("err.words_blocked", "spam"))

		// 楼中楼、私信：禁止和替换。
		_, err = s.AddComment(ctx, bob, op.ID, "傻逼", 0)
		formErr(t, err, "body", i18n.With("err.words_blocked", "傻逼"))
		c, err := s.AddComment(ctx, bob, op.ID, "草泥马！", 0)
		if err != nil || c.Body != "＊＊＊！" {
			t.Fatalf("楼中楼替换：%+v, %v", c, err)
		}
		_, _, err = s.SendMessage(ctx, alice, bob, "spam")
		formErr(t, err, "body", i18n.With("err.words_blocked", "spam"))
		m, _, err := s.SendMessage(ctx, alice, bob, "草泥马")
		if err != nil || m.Body != "＊＊＊" {
			t.Fatalf("私信替换：%+v, %v", m, err)
		}

		// 用户名：禁止词和替换词都不让注册，第三方注册也一样。
		_, err = s.Register(ctx, "Spam_King", "k@example.com", "password123", "")
		formErr(t, err, "username", "err.words_username")
		_, err = s.Register(ctx, "草泥马", "c@example.com", "password123", "")
		formErr(t, err, "username", "err.words_username")
		_, err = s.RegisterIdentity(ctx, forum.Identity{Provider: "github", Subject: "1", Login: "x"}, "傻逼", "g@example.com", "")
		formErr(t, err, "username", "err.words_username")

		// 管理员不受限制。
		if _, err := s.CreateThread(ctx, admin, b.ID, "管理员说 spam", "引用原文：傻逼"); err != nil {
			t.Fatalf("管理员被拦：%v", err)
		}

		// 清空词表以后都放行。
		if _, err := s.SetWordRules(ctx, admin, forum.WordRules{}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Reply(ctx, alice, th.ID, "spam 傻逼 草泥马", 0); err != nil {
			t.Fatal(err)
		}
		var fe forum.FormError
		if _, err := s.Register(ctx, "spam", "s@example.com", "password123", ""); errors.As(err, &fe) {
			t.Fatalf("清空以后还拦用户名：%v", err)
		}
	})
}
