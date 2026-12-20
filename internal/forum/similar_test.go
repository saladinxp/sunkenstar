package forum_test

import (
	"context"
	"slices"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/forum"
)

// 一批像真的标题：前面几个是要找出来的，后面是凑数的。
var similarTitles = []string{
	"升级之后登录不了了",
	"机械键盘空格键一按就吱吱响，怎么弄",
	"有没有那种看完会想很久的电影？求推荐",
	"Docker 部署一直连不上数据库",
	"请问怎么修改用户名",
	"番茄炒蛋到底先放番茄还是先放蛋？",
	"周末开黑缺一个辅助，有人吗",
	"你们上班摸鱼都干嘛",
	"隔壁小区的猫又把快递站占领了",
	"求片名：小时候在电视上看的，结尾两个人在火车站错过",
	"单曲循环：一首 city pop",
	"最近单曲循环的一首歌是什么？",
	"楼下装修已经第三个月了",
	"工作第三年，突然一点都不想干了",
	"周六聚餐吃什么？投一票",
	"自己做了个推箱子，三十关，能通关的来",
	"记录一下：连输十把之后终于赢了一把",
	"画了个新头像，大家看看像不像我",
	"昨晚在楼顶拍的晚霞，一共四张",
	"请问怎么发图片",
	"有没有人知道哪里能买到老式磁带",
	"大家有什么好用的笔记软件推荐吗",
	"新人报到，请多关照",
	"NAS 硬盘选几 T 的合适",
	"帖子可以改标题吗",
	"安卓手机推送收不到",
}

func TestSimilar(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		u, b := setup(t, s)
		var ts []*ent.Thread
		for _, title := range similarTitles {
			th, err := s.CreateThread(ctx, u, b.ID, title, "内容")
			if err != nil {
				t.Fatal(err)
			}
			ts = append(ts, th)
		}
		find := func(title string, viewer int) []string {
			t.Helper()
			ix, err := s.TitleIndex(ctx)
			if err != nil {
				t.Fatal(err)
			}
			got, err := s.Similar(ctx, ix, title, viewer)
			if err != nil {
				t.Fatal(err)
			}
			out := []string{}
			for _, x := range got {
				if x.Edges.Board == nil {
					t.Fatal("没带版块")
				}
				out = append(out, x.Title)
			}
			return out
		}
		for _, c := range []struct {
			title string
			first int // 第一个该是哪一条，-1 是一条都不该有
		}{
			{"升级以后登录不上了怎么办", 0},
			{"键盘空格键吱吱响", 1},
			{"键盘空格响，有办法吗", 1},
			{"看完会想很久的电影有哪些", 2},
			{"docker 连不上数据库", 3},
			{"用 Docker 装，数据库连不上", 3},
			{"怎么修改用户名？", 4},
			{"用户名能改吗", 4},
			{"番茄炒蛋先放什么", 5},
			{"周末开黑", 6},
			{"DOCKER", 3},
			{"请问怎么", -1},
			{"有没有什么推荐", -1},
			{"怎么把旧论坛的附件搬过来", -1},
			{"今天天气不错", -1},
			{"求推荐一款适合学生的耳机", -1},
			{"大家怎么看这次的比赛", -1},
			{"周末去哪里玩比较好", -1},
			{"请问怎么看自己的等级", -1},
			{"手机壳推荐", -1},
			{"新电脑到了，晒一下", -1},
			{"硬盘坏了还能救吗", -1},
			{"有人一起看电影吗", -1},
			{"怎么换头像", -1},
			{"NAS 用什么硬盘", 23},
			{"发图片发不出去", 19},
			{"安卓收不到推送", 25},
			{"标题写错了可以改吗", 24},
			{"啊", -1},
			{"？？？", -1},
			{"", -1},
		} {
			got := find(c.title, u.ID)
			t.Logf("%s → %q", c.title, got)
			if c.first < 0 && len(got) > 0 || c.first >= 0 && (len(got) == 0 || got[0] != similarTitles[c.first]) {
				t.Errorf("%q 找到 %q", c.title, got)
			}
		}

		// 屏蔽的人发的、看不到的版块里的、删掉的不列。
		other, err := s.Register(ctx, "别人", "other@example.com", "password123", "")
		if err != nil {
			t.Fatal(err)
		}
		same := "哪里能修老式收音机"
		th, err := s.CreateThread(ctx, other, b.ID, same, "内容")
		if err != nil {
			t.Fatal(err)
		}
		has := func(viewer int) bool { return slices.Contains(find(same, viewer), same) }
		if !has(u.ID) || !has(other.ID) {
			t.Fatal("一样的标题找不到")
		}
		if err := s.SetBlock(ctx, u, other, true); err != nil {
			t.Fatal(err)
		}
		if has(u.ID) {
			t.Error("屏蔽的人发的也列了")
		}
		if err := s.SetBlock(ctx, u, other, false); err != nil {
			t.Fatal(err)
		}
		if err := s.DB().Board.UpdateOneID(b.ID).SetViewAccess(board.ViewAccessStaff).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if has(other.ID) || !has(u.ID) {
			t.Error("看不到的版块里的也列了，或者看得到的没列")
		}
		ix, err := s.TitleIndex(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.DB().Thread.UpdateOneID(th.ID).SetDeletedAt(s.Now()).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		// 用的还是删掉以前读的标题
		if got, err := s.Similar(ctx, ix, same, u.ID); err != nil || slices.ContainsFunc(got, func(x *ent.Thread) bool { return x.ID == th.ID }) {
			t.Errorf("删掉的也列了：%v", err)
		}
	})
}
