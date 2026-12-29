package forum_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

func TestMentionPicks(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		_, b := setup(t, s)
		me, op := register(t, s, "我自己"), register(t, s, "大阿猫")
		early, late := register(t, s, "先来的"), register(t, s, "后到的")
		friend, cat := register(t, s, "关注的猫"), register(t, s, "阿猫")
		foe, gone := register(t, s, "讨厌的猫"), register(t, s, "删楼的")
		th, err := s.CreateThread(ctx, op, b.ID, "一个帖子", "来聊")
		if err != nil {
			t.Fatal(err)
		}
		say := func(u *ent.User, body string) *ent.Post {
			t.Helper()
			p, err := s.Reply(ctx, u, th.ID, body, 0)
			if err != nil {
				t.Fatal(err)
			}
			return p
		}
		p2 := say(early, "二楼")
		say(foe, "三楼")
		say(me, "四楼")
		say(late, "五楼")
		p6 := say(gone, "六楼")
		if _, _, err := s.DeletePost(ctx, gone, p6.ID, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddComment(ctx, op, p2.ID, "楼中楼", 0); err != nil {
			t.Fatal(err)
		}
		for _, err := range []error{s.SetFollow(ctx, me, friend, true), s.SetFollow(ctx, me, late, true), s.SetBlock(ctx, me, foe, true), s.SetBlock(ctx, cat, me, true)} {
			if err != nil {
				t.Fatal(err)
			}
		}
		check := func(name string, th *ent.Thread, post int, typed string, want ...string) {
			t.Helper()
			ps, err := s.MentionPicks(ctx, me, th, post, typed)
			if err != nil {
				t.Fatal(name, err)
			}
			got := []string{}
			for _, p := range ps {
				got = append(got, strings.TrimRight(p.User.Username+" "+p.Why, " "))
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s：得到 %q，应该 %q", name, got, want)
			}
		}
		// 自己、屏蔽的、只剩删掉的楼的，都不在；帖子里说过话的又是关注的，算帖子里的
		check("刚打 @", th, 0, "", "后到的 here", "先来的 here", "大阿猫 op", "关注的猫 follow")
		check("楼中楼里，这一层的人在前", th, p2.ID, "", "大阿猫 op", "先来的 here", "后到的 here", "关注的猫 follow")
		check("别的帖子的楼层号", th, p2.ID+1000, "", "后到的 here", "先来的 here", "大阿猫 op", "关注的猫 follow")
		// 阿猫屏蔽了我，照样列着：少了他就等于告诉我了
		check("名字一样的最前面", th, 0, "阿猫", "阿猫", "大阿猫 op")
		check("帖子里的、关注的、全站的", th, 0, "猫", "大阿猫 op", "关注的猫 follow", "阿猫")
		check("发新帖", nil, 0, "", "后到的 follow", "关注的猫 follow")
		check("没有这个人", th, 0, "查无此人")
		check("通配符当普通字", th, 0, "%")
		check("太长", th, 0, strings.Repeat("猫", 21))
		anon := *th
		anon.Anonymous = true
		check("匿名帖里不说谁在里面", &anon, p2.ID, "", "后到的 follow", "关注的猫 follow")

		// 楼主在很多层以前说的话也找得到；最多列六个
		for i := range 8 {
			say(register(t, s, fmt.Sprintf("路过%d", i)), "路过")
		}
		ps, err := s.MentionPicks(ctx, me, th, 0, "")
		if err != nil || len(ps) != forum.MaxMentionPicks || ps[0].User.Username != "路过7" {
			t.Errorf("人很多时：%d 个，%v", len(ps), err)
		}
		check("楼主", th, 0, "大", "大阿猫 op")
	})
}
