package forum_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

func TestUploads(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin := register(t, s, "admin") // 第一个注册的是管理员
		alice := register(t, s, "alice")
		now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }
		info := func(i int) forum.UploadInfo {
			h := fmt.Sprintf("%032x", i)
			return forum.UploadInfo{Key: "2026/12/" + h + ".png", Hash: h, URL: "/uploads/2026/12/" + h + ".png", Size: 10, Width: 2, Height: 1}
		}

		// 24 小时内最多 UploadsPerDay 张。
		for i := range forum.UploadsPerDay {
			if err := s.CheckUpload(ctx, alice); err != nil {
				t.Fatalf("第 %d 张：%v", i+1, err)
			}
			if _, err := s.RecordUpload(ctx, alice, info(i)); err != nil {
				t.Fatal(err)
			}
		}
		wantErr(t, s.CheckUpload(ctx, alice), forum.ErrUploadQuota)
		// 版主和管理员不限。
		for i := range forum.UploadsPerDay + 1 {
			if _, err := s.RecordUpload(ctx, admin, info(1000+i)); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.CheckUpload(ctx, admin); err != nil {
			t.Fatalf("管理员不该受数量限制：%v", err)
		}
		// 用 API 令牌传的按令牌算：管理员的也有上限，一个令牌满了不影响别的，也不占网页上的张数。
		for i := range forum.APIUploadsPerDay {
			in := info(5000 + i)
			in.Token = 7
			if _, err := s.RecordUpload(ctx, admin, in); err != nil {
				t.Fatalf("令牌的第 %d 张：%v", i+1, err)
			}
		}
		in := info(9000)
		in.Token = 7
		_, err := s.RecordUpload(ctx, admin, in)
		wantErr(t, err, forum.ErrUploadQuota)
		wantErr(t, s.CheckUploadBy(ctx, admin, 7), forum.ErrUploadQuota)
		for _, tok := range []int{0, 8, -7} {
			if err := s.CheckUploadBy(ctx, admin, tok); err != nil {
				t.Fatalf("令牌 %d 不该受影响：%v", tok, err)
			}
		}
		bob := register(t, s, "bob")
		for i := range forum.UploadsPerDay {
			in := info(7000 + i)
			in.Token = 8
			if _, err := s.RecordUpload(ctx, bob, in); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.CheckUpload(ctx, bob); err != nil {
			t.Fatalf("令牌传的不该占网页上的张数：%v", err)
		}
		// 过了 24 小时又能传了。
		now = now.Add(24*time.Hour + time.Second)
		if err := s.CheckUpload(ctx, alice); err != nil {
			t.Fatalf("过了一天应该能传：%v", err)
		}

		// 同一张图片（哈希相同）取最近一次的地址。
		if u, err := s.UploadedURL(ctx, "ffff"); err != nil || u != "" {
			t.Fatalf("没传过的图片：%q %v", u, err)
		}
		for _, link := range []string{"https://img.example.com/1.png", "https://img.example.com/2.png"} {
			if _, err := s.RecordUpload(ctx, alice, forum.UploadInfo{Key: "2026/12/ffff.png", Hash: "ffff", URL: link, Size: 1, Width: 1, Height: 1}); err != nil {
				t.Fatal(err)
			}
		}
		if u, err := s.UploadedURL(ctx, "ffff"); err != nil || u != "https://img.example.com/2.png" {
			t.Fatalf("应该是最近一次的地址：%q %v", u, err)
		}

		// 被禁言的不能传。
		if _, _, err := s.Restrict(ctx, admin, alice.ID, forum.RestrictInput{Kind: user.BanKindMute, Duration: "1d"}); err != nil {
			t.Fatal(err)
		}
		alice, _ = s.UserByName(ctx, "alice")
		wantErr(t, s.CheckUpload(ctx, alice), forum.ErrMuted)
	})
}
