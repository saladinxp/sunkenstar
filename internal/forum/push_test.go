package forum_test

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"errors"
	"fmt"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/pushsub"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/webpush"
)

func pushSub(t *testing.T, name string) webpush.Sub {
	t.Helper()
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return webpush.Sub{Endpoint: "https://fcm.googleapis.com/fcm/send/" + name, Key: k.PublicKey().Bytes(), Auth: make([]byte, 16)}
}

func pushSession(t *testing.T, s *forum.Service, u *ent.User) *ent.Session {
	t.Helper()
	x, err := s.DB().Session.Create().SetTokenHash(fmt.Sprintf("push-%d-%d", u.ID, time.Now().UnixNano())).SetUserID(u.ID).
		SetExpiresAt(s.Now().Add(100 * time.Hour)).SetLastSeenAt(s.Now()).Save(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func TestPushSubs(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		r := newNoteRig(t, s)
		cat, dog := pushSession(t, s, r.cat), pushSession(t, s, r.dog)
		one := pushSub(t, "one")
		if err := s.AddPush(ctx, cat, one, "zh-CN"); err != nil {
			t.Fatal(err)
		}
		if err := s.AddPush(ctx, nil, one, "zh-CN"); !errors.Is(err, forum.ErrLogin) {
			t.Fatalf("没登录：%v", err)
		}
		if err := s.AddPush(ctx, cat, webpush.Sub{Endpoint: "http://10.0.0.1/"}, "zh-CN"); !errors.Is(err, webpush.ErrEndpoint) {
			t.Fatalf("地址不对也收了：%v", err)
		}
		if p, err := s.HasPush(ctx, r.cat.ID, one.Endpoint); err != nil || p == nil || forum.PushSubOf(p).Endpoint != one.Endpoint {
			t.Fatalf("存下来的不对：%v %v", p, err)
		}
		// 同一个浏览器换了人登录：地址归后来的人，不会推给前一个人
		if err := s.AddPush(ctx, dog, one, "en"); err != nil {
			t.Fatal(err)
		}
		subs, err := s.PushSubs(ctx, []int{r.cat.ID, r.dog.ID})
		if err != nil || len(subs[r.cat.ID]) != 0 || len(subs[r.dog.ID]) != 1 || subs[r.dog.ID][0].Lang != "en" {
			t.Fatalf("换人以后：%v %v", subs, err)
		}
		// 别人关不掉
		if err := s.RemovePush(ctx, r.cat.ID, one.Endpoint); err != nil {
			t.Fatal(err)
		}
		if n, err := s.CountPush(ctx, r.dog.ID); err != nil || n != 1 {
			t.Fatalf("被别人关掉了：%d %v", n, err)
		}
		// 太多了挤掉最早的
		for i := range forum.MaxPushSubs {
			if err := s.AddPush(ctx, dog, pushSub(t, fmt.Sprint("more", i)), "zh-CN"); err != nil {
				t.Fatal(err)
			}
		}
		if n, err := s.CountPush(ctx, 0); err != nil || n != forum.MaxPushSubs {
			t.Fatalf("最多 %d 台：%d %v", forum.MaxPushSubs, n, err)
		}
		if p, _ := s.HasPush(ctx, r.dog.ID, one.Endpoint); p != nil {
			t.Fatal("最早的那台该被挤掉")
		}
		// 登录过期的不推
		r.pass(200 * time.Hour)
		if subs, err = s.PushSubs(ctx, []int{r.dog.ID}); err != nil || len(subs) != 0 {
			t.Fatalf("登录过期了还推：%v %v", subs, err)
		}
		// 退出登录，设备跟着没了；再用那次登录开也开不了
		if err := s.DB().Session.DeleteOne(dog).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if n, err := s.DB().PushSub.Query().Where(pushsub.UserID(r.dog.ID)).Count(ctx); err != nil || n != 0 {
			t.Fatalf("退出登录以后：%d %v", n, err)
		}
		if err := s.AddPush(ctx, dog, one, "zh-CN"); !errors.Is(err, forum.ErrLogin) {
			t.Fatalf("已经退出的登录：%v", err)
		}
	})
}

func TestPushKeysAndSwitch(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		r := newNoteRig(t, s)
		a, err := s.PushKeys(ctx)
		if err != nil {
			t.Fatal(err)
		}
		b, err := s.PushKeys(ctx)
		if err != nil || a.Public() != b.Public() {
			t.Fatalf("第二次取的密钥变了：%v", err)
		}
		if on, err := s.PushOn(ctx); err != nil || !on {
			t.Fatalf("默认该开着：%v %v", on, err)
		}
		if err := s.SetPushOn(ctx, r.cat, false); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("用户改了站长的开关：%v", err)
		}
		for _, want := range []bool{false, true} {
			if err := s.SetPushOn(ctx, r.boss, want); err != nil {
				t.Fatal(err)
			}
			if on, err := s.PushOn(ctx); err != nil || on != want {
				t.Fatalf("%v %v", on, err)
			}
		}
	})
}

func TestPushNews(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		r := newNoteRig(t, s)
		news := func(since time.Time) *forum.PushNews {
			t.Helper()
			n, err := s.PushNews(ctx, r.cat.ID, since, forum.PushMark{})
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
		start := r.now
		base, err := s.BellCount(ctx, r.cat.ID) // 发帖得的勋章也在铃铛上
		if err != nil {
			t.Fatal(err)
		}
		if news(start) != nil {
			t.Fatal("什么都没有")
		}
		r.pass(time.Minute)
		r.reply("第一条")
		if n := news(start); n == nil || n.Total != 1 || n.Unread != base+1 || n.Items[0].Edges.Actor.ID != r.dog.ID || n.Items[0].Edges.Post.Edges.Thread.ID != r.thread.ID {
			t.Fatalf("%+v", n)
		}
		r.pass(time.Minute)
		later := r.now
		r.pass(time.Second)
		if _, _, err := s.SendMessage(ctx, r.dog, r.cat, "在吗"); err != nil {
			t.Fatal(err)
		}
		// 早先那条推过了，这次只说私信；图标上的数字还是一共几条
		if n := news(later); n == nil || n.Total != 1 || len(n.Items) != 0 || len(n.Chats) != 1 || n.Chats[0].ID != r.dog.ID || n.Unread != base+2 {
			t.Fatalf("%+v", n)
		}
		n := news(start)
		if n == nil || n.Total != 2 {
			t.Fatalf("%+v", n)
		}
		// 接着推过的往后算：刚说过的不再说一遍，新来的照样有
		if n, err := s.PushNews(ctx, r.cat.ID, start, n.Mark); err != nil || n != nil {
			t.Fatalf("说过的又说了一遍：%+v %v", n, err)
		}
		r.pass(time.Second)
		r.reply("第二条")
		if n, err := s.PushNews(ctx, r.cat.ID, start, n.Mark); err != nil || n == nil || n.Total != 1 || len(n.Items) != 1 {
			t.Fatalf("新来的：%+v %v", n, err)
		}
		// 看过了就不推
		if _, err := s.MarkAllRead(ctx, r.cat.ID); err != nil {
			t.Fatal(err)
		}
		if n := news(start); n == nil || n.Total != 1 || len(n.Chats) != 1 {
			t.Fatalf("看过通知以后：%+v", n)
		}
		// 屏蔽了的人、被封的人都没有
		if err := s.DB().User.UpdateOne(r.cat).SetBanKind("ban").Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if n := news(start); n != nil {
			t.Fatalf("封禁了还推：%+v", n)
		}
	})
}

// 楼中楼里接着说：一层楼对一个人只有一条通知，后来的是改写原来那条，编号不变。刚推过也要再推一次，不然手机只响第一声。
func TestPushSameFloor(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		r := newNoteRig(t, s)
		start := r.now
		op, err := s.DB().Post.Query().Where(post.ThreadID(r.thread.ID)).First(ctx)
		if err != nil {
			t.Fatal(err)
		}
		say := func(body string) {
			t.Helper()
			r.pass(time.Second)
			if _, err := s.AddComment(ctx, r.dog, op.ID, body, 0); err != nil {
				t.Fatal(err)
			}
		}
		say("在吗")
		n, err := s.PushNews(ctx, r.cat.ID, start, forum.PushMark{})
		if err != nil || n == nil || n.Total != 1 {
			t.Fatalf("第一句：%+v %v", n, err)
		}
		first := n.Items[0].ID
		if n, err := s.PushNews(ctx, r.cat.ID, start, n.Mark); err != nil || n != nil {
			t.Fatalf("说过的又说了一遍：%+v %v", n, err)
		}
		r.pass(time.Second)
		r.reply("另外回一层") // 编号更大的先推过了，下面那条的编号还是小的
		if n, err = s.PushNews(ctx, r.cat.ID, start, n.Mark); err != nil || n == nil || n.Total != 1 {
			t.Fatalf("另一层：%+v %v", n, err)
		}
		say("怎么不理我")
		if n, err = s.PushNews(ctx, r.cat.ID, start, n.Mark); err != nil || n == nil || n.Total != 1 || n.Items[0].ID != first || n.Items[0].Edges.Comment.Body != "怎么不理我" {
			t.Fatalf("同一层第二句：%+v %v", n, err)
		}
		if n, err := s.PushNews(ctx, r.cat.ID, start, n.Mark); err != nil || n != nil {
			t.Fatalf("第二句说过了又说：%+v %v", n, err)
		}
	})
}
