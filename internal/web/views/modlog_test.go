package views

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/forum"
)

func ptr(n int) *int { return &n }

// 连着做的同一件事并成一条。
func TestJoinLogs(t *testing.T) {
	at := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	l := func(min int, actor int, a modlog.Action, who, thread, floor int, detail string) *ent.ModLog {
		x := &ent.ModLog{ActorID: actor, Action: a, Detail: detail, Subject: "x", CreatedAt: at.Add(-time.Duration(min) * time.Minute)}
		if who > 0 {
			x.TargetUserID = ptr(who)
		}
		if thread > 0 {
			x.ThreadID = ptr(thread)
		}
		if floor > 0 {
			x.Floor = ptr(floor)
		}
		return x
	}
	for name, c := range map[string]struct {
		logs []*ent.ModLog
		want []int
	}{
		"批量禁言":        {[]*ent.ModLog{l(0, 1, "user_mute", 5, 0, 0, "7d · 广告"), l(0, 1, "user_mute", 6, 0, 0, "7d · 广告"), l(1, 1, "user_mute", 7, 0, 0, "7d · 广告")}, []int{3}},
		"理由不一样":       {[]*ent.ModLog{l(0, 1, "user_mute", 5, 0, 0, "7d · 广告"), l(0, 1, "user_mute", 6, 0, 0, "1d · 骂人")}, []int{1, 1}},
		"隔太久":         {[]*ent.ModLog{l(0, 1, "user_mute", 5, 0, 0, "7d"), l(31, 1, "user_mute", 6, 0, 0, "7d")}, []int{1, 1}},
		"不是一个人做的":     {[]*ent.ModLog{l(0, 1, "user_mute", 5, 0, 0, "7d"), l(0, 2, "user_mute", 6, 0, 0, "7d")}, []int{1, 1}},
		"同一个人两次":      {[]*ent.ModLog{l(0, 1, "user_verify", 5, 0, 0, ""), l(1, 1, "user_verify", 5, 0, 0, "")}, []int{1, 1}},
		"同一个主题几层楼":    {[]*ent.ModLog{l(0, 1, "post_delete", 5, 9, 4, "广告"), l(0, 1, "post_delete", 6, 9, 3, "广告"), l(0, 1, "post_delete", 6, 8, 3, "广告")}, []int{2, 1}},
		"批量锁主题":       {[]*ent.ModLog{l(0, 1, "thread_lock", 5, 9, 0, ""), l(0, 1, "thread_lock", 5, 8, 0, ""), l(0, 1, "thread_lock", 5, 9, 0, "")}, []int{2, 1}},
		"改了两层楼的原文":    {[]*ent.ModLog{l(0, 1, "post_edit", 5, 9, 4, "原文"), l(0, 1, "post_edit", 5, 9, 3, "原文")}, []int{1, 1}},
		"添加用户顺手生成的链接": {[]*ent.ModLog{l(0, 1, "user_reset_link", 6, 0, 0, ""), l(0, 1, "user_add", 6, 0, 0, ""), l(1, 1, "user_reset_link", 5, 0, 0, ""), l(1, 1, "user_add", 5, 0, 0, "")}, []int{2}},
		"单独生成的链接":     {[]*ent.ModLog{l(0, 1, "user_reset_link", 6, 0, 0, ""), l(5, 1, "user_add", 6, 0, 0, "")}, []int{1, 1}},
		"删几个账号":       {[]*ent.ModLog{l(0, 1, "user_delete", 6, 0, 0, "#6"), l(0, 1, "user_delete", 5, 0, 0, "#5")}, []int{2}},
		"设置分两处存的":     {[]*ent.ModLog{l(0, 1, "setting", 0, 0, 0, "a"), l(0, 1, "setting", 0, 0, 0, "b"), l(2, 1, "setting", 0, 0, 0, "c")}, []int{2, 1}},
	} {
		var got []int
		for _, r := range joinLogs(c.logs) {
			got = append(got, len(r))
		}
		if len(got) != len(c.want) {
			t.Errorf("%s：并成 %v，应该是 %v", name, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s：并成 %v，应该是 %v", name, got, c.want)
			}
		}
	}
}

// 日志里存的代号写成字；老日志、存坏了的也不能出错。
func TestLogTexts(t *testing.T) {
	ctx := context.Background()
	u, th := ptr(5), ptr(9)
	render := func(l *ent.ModLog) string {
		t.Helper()
		var b strings.Builder
		l.Edges.Actor = &ent.User{ID: 1, Username: "阿猫"}
		if err := modLogRow(logRow{l}, nil, "12:00").Render(ctx, &b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	for name, c := range map[string]struct {
		l    *ent.ModLog
		want []string
		not  string
	}{
		"禁言":     {&ent.ModLog{Action: "user_mute", TargetUserID: u, Subject: "路人甲", Detail: "7d · 发广告"}, []string{"禁言 7 天", "/u/%E8%B7%AF%E4%BA%BA%E7%94%B2", "发广告", "lg-red"}, "7d"},
		"改身份":    {&ent.ModLog{Action: "user_role", TargetUserID: u, Subject: "路人甲", Detail: "member → moderator"}, []string{"身份", "<b>版主</b>"}, "moderator"},
		"加星砂":    {&ent.ModLog{Action: "user_coins", TargetUserID: u, Subject: "路人甲", Detail: "3 → 13：活动奖励"}, []string{"<s>3</s>", "<b>13</b>", "活动奖励"}, "："},
		"改头衔":    {&ent.ModLog{Action: "user_title", TargetUserID: u, Subject: "路人甲", Detail: "- → 潜水员"}, []string{"<s>未设置</s>", "<b>潜水员</b>"}, ""},
		"改标题":    {&ent.ModLog{Action: "thread_edit", ThreadID: th, Floor: ptr(1), Subject: "新标题", Detail: "旧标题"}, []string{"<s>旧标题</s>", "<b>新标题</b>", "/t/9"}, ""},
		"改回复":    {&ent.ModLog{Action: "post_edit", ThreadID: th, Floor: ptr(3), Subject: "标题", Detail: "<b>原文</b>"}, []string{"<details", "&lt;b&gt;原文"}, "lg-why"},
		"移动":     {&ent.ModLog{Action: "thread_move", ThreadID: th, Subject: "标题", Detail: "闲聊 → 站务"}, []string{"<s>闲聊</s>", "<b>站务</b>"}, ""},
		"挪楼":     {&ent.ModLog{Action: "post_move", ThreadID: th, Floor: ptr(2), Subject: "标题", Detail: "#2-4 → 另一个 (/t/8)"}, []string{"#2-4 → 另一个 (/t/8)"}, "lg-diff"},
		"改设置":    {&ent.ModLog{Action: "setting", Subject: "captcha", Detail: `[{"k":"captcha.register","t":"on","b":"1"},{"k":"captcha.kind","t":"word","a":"captcha.kind.auto","b":"captcha.kind.image"}]`}, []string{"人机验证", "/admin/captcha", "注册时需验证", "<s>关</s>", "<b>开</b>", "只用图形验证码"}, "captcha.kind"},
		"换密钥":    {&ent.ModLog{Action: "setting", Subject: "mail", Detail: `[{"k":"smtp.password","t":"key","a":"1","b":"1"}]`}, []string{"发信密码", "<b>已更换</b>"}, "<s>"},
		"插件页":    {&ent.ModLog{Action: "setting", Subject: "shop", Detail: `[{"k":"shop.delete","t":"did","a":"贴纸"}]`}, []string{"星砂商城", "/admin/plugins/shop", "删除商品", "<s>贴纸</s>"}, "<b>贴纸"},
		"哪一家的":   {&ent.ModLog{Action: "setting", Subject: "signin", Detail: `[{"k":"conf.oauth_id","o":"github","b":"abc"}]`}, []string{"github · 应用 ID", "<s>未设置</s>", "<b>abc</b>"}, ""},
		"名单":     {&ent.ModLog{Action: "setting", Subject: "words", Detail: `[{"k":"words.block","t":"list","a":"旧词","b":"一\n二\n+3"}]`}, []string{"<s>旧词</s>", "<b>一</b>", "<b>另有 3 个</b>"}, ""},
		"存坏了的设置": {&ent.ModLog{Action: "setting", Subject: "没有的页", Detail: `[{"k":`}, []string{"没有的页"}, "<dl"},
		"账号没了":   {&ent.ModLog{Action: "user_delete", TargetUserID: u, Subject: "路人甲", Detail: "#5"}, []string{"删除账号", "#5"}, "/u/%E8%B7%AF"},
		"发给所有人":  {&ent.ModLog{Action: "notice_send", Subject: "周六放电影", Detail: "all"}, []string{"周六放电影", "所有人"}, ">all<"},
		"发给几个人":  {&ent.ModLog{Action: "notice_send", Subject: "周六放电影", Detail: "some 路人甲 麻薯"}, []string{"路人甲", "麻薯"}, "some"},
		"驳回":     {&ent.ModLog{Action: "review_reject", Subject: "想发的帖子", Detail: "广告\n原文"}, []string{"理由和原文"}, "<a href=\"/u/%E6%83%B3"},
	} {
		html := render(c.l)
		for _, w := range c.want {
			if !strings.Contains(html, w) {
				t.Errorf("%s 里没有 %q：%s", name, w, html)
			}
		}
		if c.not != "" && strings.Contains(html, c.not) {
			t.Errorf("%s 里不该有 %q：%s", name, c.not, html)
		}
	}
	for _, a := range forum.LogActions() {
		_, icon := logLook(a)
		if logIcons[icon] == "" {
			t.Errorf("%s 没有图标", a)
		}
	}
}

// 日志里存的是后台哪一页的代号，每个都要在菜单里找得到。
func TestLogPageKeys(t *testing.T) {
	re := regexp.MustCompile(`(?:noted\(r|saveSettings\(ctx, actor|saveJSON\(ctx, actor|saveConf\(r), "([a-z]+)"`)
	n := 0
	for _, dir := range []string{"..", "../../forum"} {
		fs, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range fs {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range re.FindAllStringSubmatch(string(b), -1) {
				n++
				if _, url := adminPageName(context.Background(), m[1]); url == "" {
					t.Errorf("%s：后台没有 %s 这一页", f, m[1])
				}
			}
		}
	}
	if n < 50 {
		t.Errorf("只找到 %d 处，查找的写法是不是过时了", n)
	}
}
