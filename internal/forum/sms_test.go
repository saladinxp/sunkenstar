package forum_test

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/forum"
)

// TestSMSQuota 测全站一天最多发几条：默认、改上限、到了就停、退掉、过了零点重新算、同时发不少记。
func TestSMSQuota(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		s.Loc = time.FixedZone("UTC+8", 8*3600)
		now := time.Date(2026, 12, 22, 15, 30, 0, 0, time.UTC) // 东八区 23:30
		s.Now = func() time.Time { return now }
		admin := register(t, s, "admin")
		alice := register(t, s, "alice")
		quota := func(used, limit int) {
			t.Helper()
			if u, l, err := s.SMSQuota(ctx); err != nil || u != used || l != limit {
				t.Fatalf("发了 %d 条、上限 %d（%v），应该是 %d、%d", u, l, err, used, limit)
			}
		}
		quota(0, forum.SMSLimitDefault)

		if err := s.SetSMSLimit(ctx, alice, 5); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("普通成员改上限：%v", err)
		}
		for _, n := range []int{0, -1, forum.SMSLimitMax + 1} {
			formErr(t, s.SetSMSLimit(ctx, admin, n), "limit", "err.sms_limit")
		}
		if err := s.SetSMSLimit(ctx, admin, 20); err != nil {
			t.Fatal(err)
		}
		quota(0, 20)

		// 同时来 50 个，刚好放 20 个。
		var wg sync.WaitGroup
		var mu sync.Mutex
		ok := 0
		for range 50 {
			wg.Go(func() {
				_, err := s.TakeSMS(ctx)
				mu.Lock()
				defer mu.Unlock()
				if err == nil {
					ok++
				} else if !errors.Is(err, forum.ErrSMSLimit) {
					t.Errorf("TakeSMS：%v", err)
				}
			})
		}
		wg.Wait()
		if ok != 20 {
			t.Fatalf("放了 %d 个", ok)
		}
		quota(20, 20)

		// 退一条，又能发一条。
		if err := s.ReturnSMS(ctx, "2026-12-22"); err != nil {
			t.Fatal(err)
		}
		quota(19, 20)
		day, err := s.TakeSMS(ctx)
		if err != nil || day != "2026-12-22" {
			t.Fatalf("退了以后：%q %v", day, err)
		}

		// 过了站点时区的零点重新算；昨天的那条再退也不影响今天。
		now = now.Add(time.Hour)
		quota(0, 20)
		if _, err := s.TakeSMS(ctx); err != nil {
			t.Fatal(err)
		}
		if err := s.ReturnSMS(ctx, day); err != nil {
			t.Fatal(err)
		}
		quota(1, 20)
	})
}

// TestPhoneIdentity 测手机号：打码的和完整的、换号码、被别人绑了、导出时给完整的号码。
func TestPhoneIdentity(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		alice, bob := register(t, s, "alice"), register(t, s, "bob")
		num := func(n string) forum.Identity {
			return forum.Identity{Provider: forum.Phone, Subject: "+86" + n, Login: n[:3] + "****" + n[7:]}
		}
		if err := s.LinkIdentity(ctx, alice, num("13800000001")); err != nil {
			t.Fatal(err)
		}
		formErr(t, s.LinkIdentity(ctx, bob, num("13800000001")), "form", "err.oauth_taken")
		if err := s.LinkIdentity(ctx, alice, num("13800000002")); err != nil {
			t.Fatalf("换号码：%v", err)
		}
		ids, err := s.Identities(ctx, alice.ID)
		if err != nil || len(ids) != 1 || ids[0].Login != "138****0002" {
			t.Fatalf("换号码以后：%v %v", ids, err)
		}
		// 旧号码登不进来了，别人能绑；换号码时新号码是别人的，自己的还在。
		if _, err := s.IdentityLogin(ctx, num("13800000001")); !errors.Is(err, forum.ErrNoIdentity) {
			t.Fatalf("旧号码：%v", err)
		}
		if err := s.LinkIdentity(ctx, bob, num("13800000001")); err != nil {
			t.Fatal(err)
		}
		formErr(t, s.LinkIdentity(ctx, alice, num("13800000001")), "form", "err.oauth_taken")
		if got, err := s.IdentityLogin(ctx, num("13800000002")); err != nil || got.ID != alice.ID {
			t.Fatalf("新号码登录：%v", err)
		}

		var buf bytes.Buffer
		if err := s.ExportData(ctx, alice, &buf, nil); err != nil {
			t.Fatal(err)
		}
		zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range zr.File {
			if !strings.HasSuffix(f.Name, "logins.json") {
				continue
			}
			r, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(r)
			r.Close()
			if !strings.Contains(string(b), "+8613800000002") {
				t.Errorf("导出的登录方式：%s", b)
			}
			return
		}
		t.Error("导出的文件里没有 logins.json")
	})
}
