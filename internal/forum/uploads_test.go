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
