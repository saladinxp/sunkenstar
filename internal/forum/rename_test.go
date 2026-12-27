package forum_test

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

func nameErr(t *testing.T, err error, key string) {
	t.Helper()
	var fe forum.FormError
	if !errors.As(err, &fe) || !strings.HasPrefix(fe["username"], key) {
		t.Errorf("应该是 %s，得到 %v", key, err)
	}
}

// val 是 v，err 不是空的就停下。
func val[T any](t *testing.T) func(v T, err error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// 自己改名：格式、撞名、不让注册的、隔多少天；老名字留着，改回去就没了。
func TestRename(t *testing.T) {
	forEachDB(t, testRename)
}

func testRename(t *testing.T, s *forum.Service) {
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	boss, amy, bob := register(t, s, "boss"), register(t, s, "amy"), register(t, s, "Bob")
	b, err := s.CreateBoardIn(ctx, forum.BoardInput{Slug: "chat", Name: "闲聊", Color: "blue"})
	must(t, err)
	th, err := s.CreateThread(ctx, amy, b.ID, "标题", "正文")
	must(t, err)

	for name, want := range map[string]string{"x": "err.username_invalid", "a b": "err.username_invalid", "amy": "err.name_same", "BOB": "err.username_taken", "客服小王": "err.name_reserved", "deleted": "err.username_invalid"} {
		_, err := s.Rename(ctx, amy, name)
		nameErr(t, err, want)
		nameErr(t, s.CheckRename(ctx, amy, name), want)
	}
	got, err := s.Rename(ctx, amy, " 小艾 ")
	if err != nil || got.Username != "小艾" || got.UsernameKey != "小艾" || got.RenamedAt == nil {
		t.Fatalf("%v %v", got, err)
	}
	// 老名字还找得到人，别人注册不了、改不成，也不会推荐给别人
	if u, err := s.UserByName(ctx, "AMY"); err != nil || u.ID != amy.ID {
		t.Errorf("按老名字找：%v %v", u, err)
	}
	if n := val[string](t)(s.FormerName(ctx, got)); n != "amy" {
		t.Errorf("原来叫 %q", n)
	}
	_, err = s.Register(ctx, "Amy", "x@example.com", "password123", "")
	nameErr(t, err, "err.name_kept")
	_, err = s.Rename(ctx, bob, "AMY")
	nameErr(t, err, "err.name_kept")
	if n := val[string](t)(s.SuggestUsername(ctx, "amy")); n != "amy2" {
		t.Errorf("推荐的名字 %q", n)
	}
	if _, _, err := s.CreateAPIToken(ctx, boss, forum.APITokenInput{Name: "amy", Scopes: []string{forum.ScopePost}, Days: 7, OwnName: true}); err == nil {
		t.Error("机器人不该能用别人的老名字")
	}
	// 帖子跟着换名字，编辑时 @老名字 还算他
	if x := s.DB().Thread.Query().WithAuthor().OnlyX(ctx); x.ID != th.ID || x.Edges.Author.Username != "小艾" {
		t.Error("帖子的作者名没跟着换")
	}
	re, err := s.Reply(ctx, bob, th.ID, "@amy 在吗", 0)
	must(t, err)
	if !strings.Contains(re.BodyHTML, `/u/%E5%B0%8F%E8%89%BE">@amy</a>`) {
		t.Errorf("@老名字：%s", re.BodyHTML)
	}

	// 90 天里只能一次；只改大小写也算
	now = now.AddDate(0, 0, 89)
	_, err = s.Rename(ctx, got, "艾米")
	nameErr(t, err, "err.rename_wait")
	if n := val[string](t)(s.FormerName(ctx, got)); n != "" {
		t.Errorf("30 天以后不写原来叫什么：%q", n)
	}
	now = now.AddDate(0, 0, 1)
	if got, err = s.Rename(ctx, got, "amy"); err != nil { // 改回去
		t.Fatal(err)
	}
	if n := val[[]string](t)(s.OldNames(ctx, amy.ID)); !slices.Equal(n, []string{"小艾"}) {
		t.Errorf("改回去以后留着 %v", n)
	}
	now = now.AddDate(0, 0, 90)
	if got, err = s.Rename(ctx, got, "Amy"); err != nil || got.UsernameKey != "amy" {
		t.Fatal(got, err)
	}
	if n := val[[]string](t)(s.OldNames(ctx, amy.ID)); len(n) != 1 {
		t.Errorf("只改大小写不留老名字：%v", n)
	}
	if n := val[string](t)(s.FormerName(ctx, got)); n != "" {
		t.Errorf("只改大小写不写原来叫什么：%q", n)
	}

	// 站长关掉；换成 30 天
	set := func(v string) {
		t.Helper()
		if err := s.SetRegisterRules(ctx, boss, forum.RegisterRulesInput{Names: "*客服*", Rename: v}); err != nil {
			t.Fatal(err)
		}
	}
	set("off")
	now = now.AddDate(1, 0, 0)
	_, err = s.Rename(ctx, got, "艾米")
	nameErr(t, err, "err.rename_off")
	set("30")
	if got, err = s.Rename(ctx, got, "艾米"); err != nil {
		t.Fatal(err)
	}
	if rule := val[forum.RenameRule](t)(s.RenameRule(ctx, got)); rule.Off || rule.Days != 30 || !rule.Next.Equal(now.AddDate(0, 0, 30)) {
		t.Errorf("%+v", rule)
	}
	if err := s.SetRegisterRules(ctx, boss, forum.RegisterRulesInput{Rename: "7"}); !errors.Is(err, forum.ErrForbidden) {
		t.Errorf("乱填的天数：%v", err)
	}
	ch := s.DB().ModLog.Query().Where(modlog.ActionEQ(modlog.ActionSetting)).Order(ent.Desc(modlog.FieldID)).FirstX(ctx)
	if !strings.Contains(ch.Detail, `"rename.off"`) || !strings.Contains(ch.Detail, `"rename.30"`) {
		t.Errorf("设置日志：%s", ch.Detail)
	}

	// 禁言的人不能换个名字接着来
	s.DB().User.UpdateOneID(bob.ID).SetBanKind(user.BanKindMute).SetBanAt(now).ExecX(ctx)
	if _, err := s.Rename(ctx, s.DB().User.GetX(ctx, bob.ID), "老鲍"); !errors.Is(err, forum.ErrMuted) {
		t.Errorf("禁言的人改名：%v", err)
	}
	// 注销以后老名字空出来
	pw := s.DB().User.GetX(ctx, amy.ID)
	if err := s.DeleteAccount(ctx, pw, "艾米", "password123"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UserByName(ctx, "amy"); !errors.Is(err, forum.ErrNotFound) {
		t.Errorf("注销以后老名字：%v", err)
	}
	if _, err := s.Register(ctx, "小艾", "y@example.com", "password123", ""); err != nil {
		t.Errorf("注销以后老名字能注册：%v", err)
	}
}

// 站长替人改：不受天数和名单限制，告诉本人、记日志，用老名字还能登录。
func TestAdminRename(t *testing.T) {
	forEachDB(t, testAdminRename)
}

func testAdminRename(t *testing.T, s *forum.Service) {
	ctx := context.Background()
	boss := register(t, s, "boss")
	amy, err := s.Register(ctx, "Amy", "amy@example.com", "password123", "")
	must(t, err)
	if _, err := s.AdminRename(ctx, amy, boss.ID, "x1"); !errors.Is(err, forum.ErrForbidden) {
		t.Errorf("不是站长：%v", err)
	}
	_, err = s.AdminRename(ctx, boss, amy.ID, "BOSS")
	nameErr(t, err, "err.username_taken")
	for _, name := range []string{"官方客服", "艾米"} { // 连着改两次
		if _, err := s.AdminRename(ctx, boss, amy.ID, name); err != nil {
			t.Fatal(err)
		}
	}
	if l := s.DB().ModLog.Query().Where(modlog.ActionEQ(modlog.ActionUserName)).Order(ent.Asc(modlog.FieldID)).FirstX(ctx); l.Subject != "官方客服" || l.Detail != "Amy → 官方客服" || *l.TargetUserID != amy.ID {
		t.Errorf("日志 %+v", l)
	}
	if n := val[int](t)(s.UnreadSiteNotes(ctx, amy.ID)); n != 2 {
		t.Errorf("铃铛 %d", n)
	}
	ns := val[[]*ent.SiteNoteTo](t)(s.SiteNotesOf(ctx, amy.ID, true))
	if len(ns) != 2 || !forum.IsRenameNote(ns[0].Edges.Note) || ns[0].Edges.Note.Title != "艾米" || ns[0].Edges.Note.Body != "官方客服" {
		t.Errorf("通知 %+v", ns)
	}
	for _, name := range []string{"amy", "官方客服", "艾米", "amy@example.com"} {
		if u, err := s.Authenticate(ctx, name, "password123"); err != nil || u.ID != amy.ID {
			t.Errorf("用 %s 登录：%v", name, err)
		}
	}
	var buf bytes.Buffer
	must(t, s.ExportData(ctx, s.DB().User.GetX(ctx, amy.ID), &buf, nil))
	z, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	must(t, err)
	f, err := z.Open("account.json")
	must(t, err)
	if acc, _ := io.ReadAll(f); !strings.Contains(string(acc), `"Amy"`) || !strings.Contains(string(acc), `"官方客服"`) {
		t.Errorf("导出里没有以前的名字：%s", acc)
	}
	// 主页上不写"原来叫官方客服"：站长不让注册的名字
	if n := val[string](t)(s.FormerName(ctx, s.DB().User.GetX(ctx, amy.ID))); n != "" {
		t.Errorf("原来叫 %q", n)
	}
	if us, _, err := s.FindUsers(ctx, boss, forum.UserFilter{Query: "amy"}); err != nil || len(us) != 1 {
		t.Errorf("用户管理按老名字找：%v %v", us, err)
	}
	if rule := val[forum.RenameRule](t)(s.RenameRule(ctx, boss)); rule != (forum.RenameRule{}) {
		t.Errorf("站长自己不限：%+v", rule)
	}
	if _, err := s.Rename(ctx, boss, "站长本人"); err != nil {
		t.Error(err)
	}
}
