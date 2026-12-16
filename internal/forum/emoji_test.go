package forum_test

import (
	"context"
	"strings"
	"testing"

	"sunkenstar/internal/ent/emoji"
	"sunkenstar/internal/forum"
)

func TestEmojiCode(t *testing.T) {
	for in, want := range map[string]string{
		"Cat Face":               "cat_face",
		"  吃瓜 ":                  "吃瓜",
		"__a--b__":               "a_b",
		"!!!":                    "",
		"2024":                   "",
		strings.Repeat("ab", 20): strings.Repeat("ab", 12),
		"😀smile":                 "smile",
		"x.y.z":                  "x_y_z",
	} {
		if got := forum.EmojiCode(in); got != want {
			t.Fatalf("EmojiCode(%q) = %q，应为 %q", in, got, want)
		}
	}
}

// 内置表情包、管理员建包传图、正文和楼中楼里的表情、改代码、停用、删除。
func TestEmojiPacks(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		bob := register(t, s, "bob")
		for range 2 {
			if err := s.EnsureBuiltinEmoji(ctx); err != nil {
				t.Fatal(err)
			}
		}
		packs, err := s.EmojiPacks(ctx, true)
		if err != nil || len(packs) != 2 || !packs[0].Builtin() || len(packs[0].Emojis) != len(forum.BuiltinStarCodes) || packs[0].Emojis[0].Code != "happy" ||
			!packs[1].Builtin() || !packs[1].Sticker() || len(packs[1].Emojis) != len(forum.BuiltinMuseCodes) || packs[1].Emojis[0].Code != "muse_hi" {
			t.Fatalf("内置表情包只写一次：%v %v", packs, err)
		}
		star := packs[0].Pack

		// 正文里的内置表情。
		th, err := s.CreateThread(ctx, bob, b.ID, "表情", "今天 :happy: 12:30:45 :nope:")
		if err != nil {
			t.Fatal(err)
		}
		op, _ := s.Posts(ctx, th, 1)
		if !strings.Contains(op[0].BodyHTML, `<img class="emoji" src="/static/emoji/happy.svg" alt=":happy:"`) || !strings.Contains(op[0].BodyHTML, "12:30:45 :nope:") {
			t.Fatalf("正文里的表情：%s", op[0].BodyHTML)
		}

		// 建包：只有管理员；名字要填。
		_, err = s.CreateEmojiPack(ctx, bob, forum.EmojiPackInput{Name: "猫猫"})
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.CreateEmojiPack(ctx, admin, forum.EmojiPackInput{Name: "  "})
		formErr(t, err, "pack_name", "err.emoji_pack_name")
		_, err = s.CreateEmojiPack(ctx, admin, forum.EmojiPackInput{Name: strings.Repeat("猫", forum.MaxEmojiPackName+1)})
		formErr(t, err, "pack_name", "err.emoji_pack_name")
		cats, err := s.CreateEmojiPack(ctx, admin, forum.EmojiPackInput{Name: " 猫猫 "})
		if err != nil || cats.Name != "猫猫" || cats.Position <= star.Position {
			t.Fatalf("新建的表情包排在最后：%+v %v", cats, err)
		}
		stickers, err := s.CreateEmojiPack(ctx, admin, forum.EmojiPackInput{Name: "大猫", Sticker: true})
		if err != nil || stickers.Position <= cats.Position {
			t.Fatal(err)
		}

		// 传图：代码来自文件名，被占了加 _2；内置的包不能加。
		add := func(packID int, code string) string {
			t.Helper()
			e, err := s.AddEmoji(ctx, admin, packID, forum.EmojiInput{Code: code, Image: "/uploads/2026/12/" + code + ".png", Width: 128, Height: 96})
			if err != nil {
				t.Fatal(err)
			}
			return e.Code
		}
		for in, want := range map[string]string{"Cat Face": "cat_face"} {
			if got := add(cats.ID, in); got != want {
				t.Fatalf("代码 %q，应为 %q", got, want)
			}
		}
		if got := add(cats.ID, "cat face"); got != "cat_face_2" {
			t.Fatalf("重名时加 _2，得到 %q", got)
		}
		if got := add(cats.ID, "happy"); got != "happy_2" {
			t.Fatalf("和内置的重名时加 _2，得到 %q", got)
		}
		if got := add(cats.ID, "!!!"); !strings.HasPrefix(got, "p") {
			t.Fatalf("变不成代码时按表情包起一个，得到 %q", got)
		}
		if got := add(stickers.ID, "big_cat"); got != "big_cat" {
			t.Fatal(got)
		}
		_, err = s.AddEmoji(ctx, admin, star.ID, forum.EmojiInput{Code: "x", Image: "/a.png"})
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.AddEmoji(ctx, bob, cats.ID, forum.EmojiInput{Code: "x", Image: "/a.png"})
		wantErr(t, err, forum.ErrForbidden)

		// 回帖里的贴纸是大图，楼中楼里是小图。
		p, err := s.Reply(ctx, bob, th.ID, ":cat_face: 和\n\n:big_cat:", 0)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(p.BodyHTML, `<img class="emoji" src="/uploads/2026/12/Cat%20Face.png" alt=":cat_face:" title=":cat_face:" width="128" height="96"`) ||
			!strings.Contains(p.BodyHTML, `<p><img class="sticker" src="/uploads/2026/12/big_cat.png"`) {
			t.Fatalf("回帖里的表情和贴纸：%s", p.BodyHTML)
		}
		c, err := s.AddComment(ctx, bob, p.ID, "哈 :big_cat: :happy:", 0)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(c.BodyHTML, "sticker") || strings.Count(c.BodyHTML, `class="emoji"`) != 2 {
			t.Fatalf("楼中楼里的贴纸是小图：%s", c.BodyHTML)
		}

		// 改代码。
		catID := s.DB().Emoji.Query().Where(emoji.Code("cat_face")).OnlyIDX(ctx)
		formErr(t, s.RenameEmoji(ctx, admin, catID, "12"), "code", "err.emoji_code")
		formErr(t, s.RenameEmoji(ctx, admin, catID, "a b"), "code", "err.emoji_code")
		formErr(t, s.RenameEmoji(ctx, admin, catID, "happy"), "code", "err.emoji_code_taken")
		if err := s.RenameEmoji(ctx, admin, catID, " :Neko: "); err != nil {
			t.Fatal(err)
		}
		if e := s.DB().Emoji.GetX(ctx, catID); e.Code != "neko" {
			t.Fatalf("改成 neko，得到 %q", e.Code)
		}
		happyID := s.DB().Emoji.Query().Where(emoji.Code("happy")).OnlyIDX(ctx)
		wantErr(t, s.RenameEmoji(ctx, admin, happyID, "smile"), forum.ErrForbidden)
		wantErr(t, s.DeleteEmoji(ctx, admin, happyID), forum.ErrForbidden)
		wantErr(t, s.RenameEmoji(ctx, bob, catID, "cat"), forum.ErrForbidden)

		// 停用：面板里没有，写了代码也不换（以前的帖子不变）。
		if err := s.SetEmojiPackEnabled(ctx, admin, cats.ID, false); err != nil {
			t.Fatal(err)
		}
		p2, _ := s.Reply(ctx, bob, th.ID, ":neko: :happy:", 0)
		if strings.Contains(p2.BodyHTML, "neko.png") || !strings.Contains(p2.BodyHTML, ":neko:") || !strings.Contains(p2.BodyHTML, "happy.svg") {
			t.Fatalf("停用的表情包不换：%s", p2.BodyHTML)
		}
		shown, _ := s.EmojiPacks(ctx, false)
		all, _ := s.EmojiPacks(ctx, true)
		if len(shown) != 3 || len(all) != 4 || shown[2].Pack.ID != stickers.ID || !shown[2].Sticker() {
			t.Fatalf("面板里只有没停用的：%d/%d", len(shown), len(all))
		}
		wantErr(t, s.SetEmojiPackEnabled(ctx, admin, 999999, false), forum.ErrNotFound)

		// 改包：内置的只改顺序。
		if err := s.UpdateEmojiPack(ctx, admin, star.ID, forum.EmojiPackInput{Name: "别的", Sticker: true, Position: 9}); err != nil {
			t.Fatal(err)
		}
		if p, _ := s.EmojiPack(ctx, star.ID); p.Name == "别的" || p.Kind != "emoji" || p.Position != 9 {
			t.Fatalf("内置的只改顺序：%+v", p)
		}
		formErr(t, s.UpdateEmojiPack(ctx, admin, cats.ID, forum.EmojiPackInput{Name: ""}), "pack_name", "err.emoji_pack_name")
		if err := s.UpdateEmojiPack(ctx, admin, cats.ID, forum.EmojiPackInput{Name: "喵", Sticker: true, Position: 3}); err != nil {
			t.Fatal(err)
		}

		// 删除：内置的不能删；删包连里面的表情一起删。
		wantErr(t, s.DeleteEmojiPack(ctx, admin, star.ID), forum.ErrForbidden)
		if err := s.DeleteEmoji(ctx, admin, catID); err != nil {
			t.Fatal(err)
		}
		if err := s.DeleteEmojiPack(ctx, admin, cats.ID); err != nil {
			t.Fatal(err)
		}
		if n := s.DB().Emoji.Query().Where(emoji.PackID(cats.ID)).CountX(ctx); n != 0 {
			t.Fatalf("删包以后还剩 %d 个表情", n)
		}
		wantErr(t, s.DeleteEmojiPack(ctx, admin, cats.ID), forum.ErrNotFound)
	})
}
