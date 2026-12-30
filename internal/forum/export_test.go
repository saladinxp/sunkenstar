package forum_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

func TestExportData(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		alice, b := setup(t, s)
		bob := register(t, s, "bob")
		carol := register(t, s, "carol")

		th, err := s.CreateThread(ctx, alice, b.ID, "我的第一个主题", "楼主的话")
		if err != nil {
			t.Fatal(err)
		}
		bobPost, err := s.Reply(ctx, bob, th.ID, "bob 的回复", 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Reply(ctx, alice, th.ID, "alice 的回复", 0); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddComment(ctx, alice, bobPost.ID, "楼中楼一句", 0); err != nil {
			t.Fatal(err)
		}
		// 清空过的私信不导出：和 bob 的对话只剩后来的，和 carol 的整个没了。
		for _, to := range []*ent.User{bob, carol} {
			_, conv, err := s.SendMessage(ctx, alice, to, "清空掉的话")
			if err != nil {
				t.Fatal(err)
			}
			if conv, err = s.ConversationWith(ctx, alice.ID, to.ID); err != nil {
				t.Fatal(err)
			}
			if err := s.ClearConversation(ctx, alice.ID, conv); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := s.SendMessage(ctx, alice, bob, "你好呀"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.SendMessage(ctx, bob, alice, "嗨，好久不见"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ToggleReaction(ctx, alice, bobPost.ID, "👍"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetBookmark(ctx, alice, th.ID, true); err != nil {
			t.Fatal(err)
		}
		note := "回来看看"
		if err := s.SetReminder(ctx, alice, th.ID, s.Now().Add(time.Hour), &note); err != nil {
			t.Fatal(err)
		}
		if err := s.SetFollow(ctx, alice, bob, true); err != nil {
			t.Fatal(err)
		}
		if err := s.SetBlock(ctx, alice, carol, true); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Checkin(ctx, alice); err != nil {
			t.Fatal(err)
		}
		s.MarkRead(alice.ID, th, 1)
		if err := s.SaveReads(ctx); err != nil {
			t.Fatal(err)
		}
		tfSecret, _ := enable2FA(t, s, alice)
		if _, err := s.AddPasskey(ctx, alice, "secret-credential-id", "我的手机", []byte(`{"pub":"key-material"}`)); err != nil {
			t.Fatal(err)
		}
		if err := s.Step(ctx, alice.ID, "browser-of-alice", "203.0.113.7"); err != nil {
			t.Fatal(err)
		}
		token, _, err := s.CreateSession(ctx, alice.ID, "203.0.113.7", "TestBrowser/1.0")
		if err != nil {
			t.Fatal(err)
		}
		local := "2026/12/0123456789abcdef0123456789abcdef.webp"
		remote := "2026/12/fedcba9876543210fedcba9876543210.png"
		for _, k := range []string{local, remote} {
			if _, err := s.RecordUpload(ctx, alice, forum.UploadInfo{Key: k, Hash: k[8:40], URL: "/uploads/" + k, Size: 7, Width: 2, Height: 2}); err != nil {
				t.Fatal(err)
			}
		}
		// bob 的东西不该出现在 alice 的包里。
		if _, err := s.CreateThread(ctx, bob, b.ID, "bob 自己的主题", "不关 alice 的事"); err != nil {
			t.Fatal(err)
		}
		alice, err = s.DB().User.Get(ctx, alice.ID)
		if err != nil {
			t.Fatal(err)
		}

		pdf, err := s.RecordFile(ctx, alice, "2026/12/"+strings.Repeat("ab", 16)+".pdf", "说明书.pdf", 6)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.RecordFile(ctx, alice, pdf.Key, "另一个名字.pdf", 6); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RecordFile(ctx, bob, "2026/12/"+strings.Repeat("cd", 16)+".pdf", "bob的.pdf", 6); err != nil {
			t.Fatal(err)
		}

		if err := s.SetPlugin(ctx, alice, forum.PluginShop, true); err != nil {
			t.Fatal(err)
		}
		it, _, err := s.SaveShopItem(ctx, alice, 0, forum.ShopInput{Kind: forum.ShopManual, Name: "贴纸", Ask: "地址", Stock: -1})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.BuyShopItem(ctx, alice, it.ID, "火星 1 号", "k"); err != nil {
			t.Fatal(err)
		}

		var buf bytes.Buffer
		open := func(key string) (io.ReadCloser, error) {
			switch key {
			case local:
				return io.NopCloser(strings.NewReader("webpimg")), nil
			case pdf.Key:
				return io.NopCloser(strings.NewReader("%PDF-x")), nil
			}
			return nil, fs.ErrNotExist
		}
		if err := s.ExportData(ctx, alice, &buf, open); err != nil {
			t.Fatal(err)
		}
		zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		if err != nil {
			t.Fatal(err)
		}
		files := map[string][]byte{}
		for _, f := range zr.File {
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			data, _ := io.ReadAll(rc)
			rc.Close()
			files[f.Name] = data
		}
		all := ""
		for _, name := range forum.ExportFiles {
			data, ok := files[name]
			if !ok {
				t.Fatalf("missing %s; have %v", name, keys(files))
			}
			if !json.Valid(data) {
				t.Fatalf("%s is not JSON: %s", name, data)
			}
			all += string(data)
		}
		// 密码、Passkey 的凭据、会话令牌都不能出现。
		for _, secret := range []string{alice.PasswordHash, "secret-credential-id", "key-material", token} {
			if strings.Contains(all, secret) {
				t.Fatalf("export leaks %q", secret)
			}
		}
		has := func(name string, want ...string) {
			t.Helper()
			for _, w := range want {
				if !strings.Contains(string(files[name]), w) {
					t.Fatalf("%s lacks %q:\n%s", name, w, files[name])
				}
			}
		}
		lacks := func(name string, bad ...string) {
			t.Helper()
			for _, w := range bad {
				if strings.Contains(string(files[name]), w) {
					t.Fatalf("%s should not contain %q:\n%s", name, w, files[name])
				}
			}
		}
		has("account.json", `"username": "tester"`, `"email": "t@example.com"`, `"has_password": true`)
		has("threads.json", "我的第一个主题")
		lacks("threads.json", "bob 自己的主题")
		has("posts.json", "alice 的回复", "我的第一个主题")
		lacks("posts.json", "bob 的回复")
		has("comments.json", "楼中楼一句")
		has("messages.json", `"with": "bob"`, "你好呀", "嗨，好久不见")
		lacks("messages.json", "清空掉的话", "carol")
		has("reactions.json", "👍")
		has("bookmarks.json", `"thread_id"`, `"remind_at": "20`, `"remind_note": "回来看看"`)
		has("reads.json", `"thread_id"`, `"floor": 1`)
		has("following.json", "bob")
		has("blocking.json", "carol")
		has("checkins.json", `"created_at"`)
		has("coins.json", `"amount"`)
		has("orders.json", "贴纸", "火星 1 号")
		has("logins.json", "我的手机", "passkey", "two_factor")
		lacks("logins.json", tfSecret)
		has("sessions.json", "203.0.113.7", "TestBrowser/1.0", `"last_seen_at"`)
		has("footprints.json", `"day"`, `"browser"`, `"network"`)
		has("uploads.json", "uploads/"+local, "/uploads/"+remote)
		if got := string(files["uploads/"+local]); got != "webpimg" {
			t.Fatalf("local image = %q", got)
		}
		if _, ok := files["uploads/"+remote]; ok {
			t.Fatal("remote image should not be in the zip")
		}
		// 附件：一样的文件传了两次只放一份，别人的不带。
		has("files.json", "说明书.pdf", "另一个名字.pdf", "/files/"+pdf.Code, `"file": "uploads/`+pdf.Key+`"`)
		lacks("files.json", "bob的.pdf")
		if got := string(files["uploads/"+pdf.Key]); got != "%PDF-x" {
			t.Fatalf("attachment = %q", got)
		}

		// 没有图片读取函数时只记地址。
		buf.Reset()
		if err := s.ExportData(ctx, bob, &buf, nil); err != nil {
			t.Fatal(err)
		}
		zr, err = zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		if err != nil {
			t.Fatal(err)
		}
		if len(zr.File) != len(forum.ExportFiles) {
			t.Fatalf("bob's zip has %d files", len(zr.File))
		}
	})
}

func keys(m map[string][]byte) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
