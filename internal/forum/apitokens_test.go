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
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

func TestAPITokens(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		now := time.Now().Truncate(time.Second)
		s.Now = func() time.Time { return now }
		boss, _ := setup(t, s)
		bob := register(t, s, "bob")
		all := []string{forum.ScopeModerate, "nope", forum.ScopeBoards}
		mk := func(u *ent.User, days int) (string, *ent.APIToken) {
			t.Helper()
			tok, x, err := s.CreateAPIToken(ctx, u, forum.APITokenInput{Name: " AI  助手 ", Scopes: all, Days: days})
			if err != nil {
				t.Fatal(err)
			}
			return tok, x
		}
		works := func(tok string) bool {
			t.Helper()
			x, err := s.APITokenOf(ctx, tok)
			if err != nil {
				t.Fatal(err)
			}
			return x != nil
		}

		if _, _, err := s.CreateAPIToken(ctx, bob, forum.APITokenInput{Name: "x"}); !errors.Is(err, forum.ErrForbidden) {
			t.Fatal("普通用户也能生成", err)
		}
		_, _, err := s.CreateAPIToken(ctx, boss, forum.APITokenInput{Name: " "})
		formErr(t, err, "name", "err.name_empty")
		_, _, err = s.CreateAPIToken(ctx, boss, forum.APITokenInput{Name: strings.Repeat("长", 31)})
		formErr(t, err, "name", "err.api_name")
		_, _, err = s.CreateAPIToken(ctx, boss, forum.APITokenInput{Name: "x", Days: 2})
		formErr(t, err, "days", "err.api_days")

		tok, x := mk(boss, 7)
		if x.Name != "AI 助手" || !strings.HasPrefix(tok, forum.APITokenPrefix) || !strings.HasSuffix(tok, x.Tail) || strings.Contains(x.TokenHash, tok) {
			t.Fatalf("%q %+v", tok, x)
		}
		if got := forum.TokenScopes(x); !slices.Equal(got, []string{forum.ScopeBoards, forum.ScopeModerate}) {
			t.Fatal("权限不对：", got)
		}
		got, err := s.APITokenOf(ctx, tok)
		if err != nil || got == nil || got.Edges.User.ID != boss.ID {
			t.Fatal(got, err)
		}
		for _, bad := range []string{"", tok + "x", tok[:len(tok)-1], strings.TrimPrefix(tok, forum.APITokenPrefix), x.TokenHash} {
			if works(bad) {
				t.Errorf("%q 也能用", bad)
			}
		}

		// 上次使用：十分钟内不重复写，换了 IP 除外。
		used := func() *ent.APIToken {
			t.Helper()
			x, err := s.APITokenOf(ctx, tok)
			if err != nil || x == nil {
				t.Fatal(x, err)
			}
			return x
		}
		touch := func(ip string) {
			t.Helper()
			if err := s.TouchAPIToken(ctx, used(), ip); err != nil {
				t.Fatal(err)
			}
		}
		touch("10.0.0.1")
		first := now
		now = now.Add(time.Minute)
		touch("10.0.0.1")
		if x := used(); x.LastUsedAt == nil || !x.LastUsedAt.Equal(first) || x.LastIP != "10.0.0.1" {
			t.Fatalf("%+v", x)
		}
		touch("10.0.0.2")
		if x := used(); !x.LastUsedAt.Equal(now) || x.LastIP != "10.0.0.2" {
			t.Fatalf("%+v", x)
		}

		// 过期。
		now = first.AddDate(0, 0, 7).Add(-time.Second)
		if !works(tok) {
			t.Fatal("还没到期就不能用了")
		}
		now = now.Add(time.Second)
		if works(tok) {
			t.Fatal("过期了还能用")
		}

		// 作废。
		forever, y := mk(boss, 0)
		if y.ExpiresAt != nil {
			t.Fatal("不该有到期时间")
		}
		if got := exportedFile(t, s, boss, "logins.json"); !strings.Contains(got, `"api_token"`) || !strings.Contains(got, "10.0.0.2") || strings.Contains(got, y.TokenHash) {
			t.Error("导出的个人数据里令牌不对：", got)
		}
		if xs, err := s.APITokens(ctx); err != nil || len(xs) != 2 || xs[0].ID != y.ID || xs[0].Edges.User == nil {
			t.Fatal(xs, err)
		}
		if _, err := s.DeleteAPIToken(ctx, y.ID); err != nil {
			t.Fatal(err)
		}
		if works(forever) {
			t.Fatal("作废了还能用")
		}
		if _, err := s.DeleteAPIToken(ctx, y.ID); !errors.Is(err, forum.ErrNotFound) {
			t.Fatal(err)
		}

		// 不再是管理员：令牌没了，再当上管理员也不会活过来。
		role := func(r user.Role) {
			t.Helper()
			if bob, err = s.SetRole(ctx, boss, bob.ID, r); err != nil {
				t.Fatal(err)
			}
		}
		role(user.RoleAdmin)
		bobs, _ := mk(bob, 0)
		if !works(bobs) {
			t.Fatal("管理员的令牌不能用")
		}
		role(user.RoleModerator)
		role(user.RoleAdmin)
		if works(bobs) {
			t.Fatal("降级以后令牌还在")
		}

		// 用邮件找回了密码：可能是账号被盗了，令牌跟着作废。
		bobs, _ = mk(bob, 0)
		_, reset, err := s.ResetToken(ctx, "bob")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.ResetPassword(ctx, reset, "new-password-1"); err != nil {
			t.Fatal(err)
		}
		if works(bobs) {
			t.Fatal("重置密码以后令牌还在")
		}

		// 注销。
		bobs, _ = mk(bob, 0)
		if bob, err = s.UserByName(ctx, "bob"); err != nil {
			t.Fatal(err)
		}
		if err := s.DeleteAccount(ctx, bob, "bob", "new-password-1"); err != nil {
			t.Fatal(err)
		}
		if works(bobs) {
			t.Fatal("注销以后令牌还能用")
		}
		if xs, _ := s.APITokens(ctx); len(xs) != 1 {
			t.Fatal("注销以后令牌还在", len(xs))
		}

		for n := 1; n < forum.MaxAPITokens; n++ {
			mk(boss, 0)
		}
		_, _, err = s.CreateAPIToken(ctx, boss, forum.APITokenInput{Name: "x"})
		formErr(t, err, "name", "err.api_limit")
	})
}

// exportedFile 是 u 打包下载的个人数据里叫 name 的文件。
func exportedFile(t *testing.T, s *forum.Service, u *ent.User, name string) string {
	t.Helper()
	var buf bytes.Buffer
	if err := s.ExportData(context.Background(), u, &buf, nil); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, name) {
			r, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			b, _ := io.ReadAll(r)
			return string(b)
		}
	}
	t.Fatalf("导出的文件里没有 %s", name)
	return ""
}
