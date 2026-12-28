package forum_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

const pressURL = "https://shop.example/forum"

func shown(t *testing.T, s *forum.Service) []*ent.App {
	t.Helper()
	as, err := s.ShownApps(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return as
}

func face(t *testing.T, s *forum.Service, boss *ent.User, a *ent.App, pos int, places ...string) *ent.App {
	t.Helper()
	a, err := s.SetAppFace(context.Background(), boss, a.ID, forum.FaceInput{Places: places, Audience: forum.CardAll, Pos: pos, URL: pressURL})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func card(t *testing.T, a *ent.App, raw string) *forum.Card {
	t.Helper()
	c, err := forum.ParseCard(a, []byte(raw))
	if err != nil {
		t.Fatal(raw, err)
	}
	return c
}

func put(t *testing.T, s *forum.Service, a *ent.App, at forum.CardAt, raw string) *ent.AppCard {
	t.Helper()
	x, err := s.SetCard(context.Background(), a, at, card(t, a, raw), nil)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func titles(vs []*forum.CardView) string {
	var out []string
	for _, v := range vs {
		out = append(out, v.Card.Title)
	}
	return strings.Join(out, ",")
}

// 卡片里哪里不对，说得出是哪一处；写错了名字的也要说，不能当作没看见。
func TestParseCard(t *testing.T) {
	a := &ent.App{HomeURL: "https://shop.example", Callbacks: "https://shop.example/cb", CardURL: pressURL}
	long := strings.Repeat("长", 200)
	for raw, field := range map[string]string{
		`{}`: "card", `[]`: "card", `{"title":"x"} {}`: "card", `{"titel":"x"}`: "card", `{"title":1}`: "card", `{"hint":"x"}`: "card",
		`{"title":"` + long + `"}`: "card.title", `{"text":"` + long + `"}`: "card.text", `{"text":"1\n2\n3\n4\n5"}`: "card.text",
		`{"title":"x","icon":"nope"}`: "card.icon", `{"title":"x","color":"#fff"}`: "card.color",
		`{"title":"x","image":"/uploads/a.png","time":"2027-01-02T20:00:00Z"}`: "card.time",
		`{"title":"x","number":{"after":"个"}}`:                                 "card.number.value",
		`{"title":"x","number":{"value":"1","percent":101}}`:                   "card.number.percent",
		`{"title":"x","options":[{"text":"甲"}]}`:                               "card.options[0].id",
		`{"title":"x","options":[{"id":"a","text":""}]}`:                       "card.options[0].text",
		`{"title":"x","buttons":[{"text":"按"}]}`:                               "card.buttons[0].id",
		`{"title":"x","buttons":[{"id":"a b","text":"按"}]}`:                    "card.buttons[0].id",
		`{"title":"x","buttons":[{"text":"去","link":"https://evil.example"}]}`: "card.buttons[0].link",
		`{"title":"x","buttons":[{"text":"去","link":"javascript:alert(1)"}]}`:  "card.buttons[0].link",
		`{"title":"x","buttons":[{"id":"a","text":"按","for":"all"}]}`:          "card.buttons[0].for",
		`{"title":"x","people":[1,2,3,4,5,6]}`:                                 "card.people",
		`{"title":"` + strings.Repeat("x", 9<<10) + `"}`:                       "card",
	} {
		_, err := forum.ParseCard(a, []byte(raw))
		var fe forum.FormError
		if !errors.As(err, &fe) || fe[field] == "" {
			t.Errorf("%.80s：%v，应该说 %s 不对", raw, err, field)
		}
	}
	c := card(t, a, `{"title":" 幸运\n转盘 ","text":"一\n\n 二 ","buttons":[{"id":"spin","text":"转"},{"text":"看看","link":"https://shop.example/x"},{"text":"抄","copy":"a b"}]}`)
	if c.Title != "幸运 转盘" || c.Text != "一\n二" || !c.Asks() {
		t.Fatalf("%+v", c)
	}
	a.CardURL = "" // 没填问哪里，要问的按钮按了没用，不收
	if _, err := forum.ParseCard(a, []byte(`{"title":"x","buttons":[{"id":"a","text":"按"}]}`)); err == nil {
		t.Fatal("没填地址也收了要问的按钮")
	}
	card(t, a, `{"title":"x","options":[{"text":"甲","percent":60,"right":true}],"buttons":[{"text":"抄","copy":"a"}]}`)
}

// 首页：站长打开了才有，最多两个应用，谁看得到、排第几、收起来，都照设置来。
func TestHomeCards(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		boss, _ := setup(t, s)
		bob, eve := register(t, s, "bob"), register(t, s, "eve")
		in := func(name string) forum.AppInput {
			x := appIn(forum.ScopeMembers)
			x.Name = name
			return x
		}
		_, a := newApp(t, s, boss, in("甲"))
		_, b := newApp(t, s, boss, in("乙"))
		_, c := newApp(t, s, boss, in("丙"))
		home := forum.CardAt{Place: forum.PlaceHome}
		if _, err := s.SetCard(ctx, a, home, card(t, a, `{"title":"甲"}`), nil); !errors.Is(err, forum.ErrAppPlace) {
			t.Fatal("没打开也放上了：", err)
		}
		if _, err := s.SetAppFace(ctx, bob, a.ID, forum.FaceInput{Places: []string{forum.PlaceHome}}); !errors.Is(err, forum.ErrForbidden) {
			t.Fatal("普通用户改得了：", err)
		}
		if _, err := s.SetAppFace(ctx, boss, a.ID, forum.FaceInput{URL: "http://169.254.169.254/"}); err == nil {
			t.Fatal("地址不对也存了")
		}
		a, b = face(t, s, boss, a, 1, forum.PlaceHome), face(t, s, boss, b, 1, forum.PlaceHome)
		var fe forum.FormError
		if _, err := s.SetAppFace(ctx, boss, c.ID, forum.FaceInput{Places: []string{forum.PlaceHome}}); !errors.As(err, &fe) || !strings.Contains(fe["places"], "乙") {
			t.Fatal("第三个也上了首页，或者没说先收哪个：", err)
		}
		put(t, s, a, home, `{"title":"甲"}`)
		put(t, s, b, home, `{"title":"乙"}`)
		see := func(u *ent.User) string {
			t.Helper()
			vs, err := s.HomeCards(ctx, shown(t, s), u)
			if err != nil {
				t.Fatal(err)
			}
			return titles(vs)
		}
		if got := see(nil); got != "乙,甲" { // 乙后设成最前面，甲让到第二个
			t.Fatal(got)
		}
		// 只给一个人看的，过了时间看回大家的
		soon := s.Now().Add(time.Hour)
		if _, err := s.SetCard(ctx, a, forum.CardAt{Place: forum.PlaceHome, Viewer: bob.ID}, card(t, a, `{"title":"bob 的"}`), &soon); err != nil {
			t.Fatal(err)
		}
		if see(bob) != "乙,bob 的" || see(eve) != "乙,甲" || see(nil) != "乙,甲" {
			t.Fatal(see(bob), see(eve), see(nil))
		}
		past := s.Now().Add(-time.Minute)
		if _, err := s.SetCard(ctx, a, forum.CardAt{Place: forum.PlaceHome, Viewer: bob.ID}, card(t, a, `{"title":"bob 的"}`), &past); err != nil {
			t.Fatal(err)
		}
		if see(bob) != "乙,甲" {
			t.Fatal("过了时间还在：", see(bob))
		}
		if n, err := s.CleanupCards(ctx); n != 1 || err != nil {
			t.Fatal(n, err)
		}
		// 他不想看，只有他看不到
		if err := s.HideApp(ctx, bob.ID, a.ID, true); err != nil {
			t.Fatal(err)
		}
		if err := s.HideApp(ctx, bob.ID, a.ID, true); err != nil { // 点两下也行
			t.Fatal(err)
		}
		if see(bob) != "乙" || see(eve) != "乙,甲" {
			t.Fatal(see(bob), see(eve))
		}
		if hs, _ := s.HiddenApps(ctx, bob.ID); len(hs) != 1 || hs[0].ID != a.ID {
			t.Fatal(hs)
		}
		if err := s.HideApp(ctx, bob.ID, a.ID, false); err != nil || see(bob) != "乙,甲" {
			t.Fatal(err, see(bob))
		}
		if err := s.HideApp(ctx, bob.ID, 9999, true); !errors.Is(err, forum.ErrNotFound) {
			t.Fatal(err)
		}
		// 谁看得到
		who := func(x string) {
			t.Helper()
			if _, err := s.SetAppFace(ctx, boss, a.ID, forum.FaceInput{Places: []string{forum.PlaceHome}, Audience: x, Pos: 2, URL: pressURL}); err != nil {
				t.Fatal(err)
			}
		}
		if who(forum.CardMembers); see(nil) != "乙" || see(eve) != "乙,甲" {
			t.Fatal(see(nil), see(eve))
		}
		if who(forum.CardStaff); see(eve) != "乙" || see(boss) != "乙,甲" {
			t.Fatal(see(eve), see(boss))
		}
		who(forum.CardAll)
		// 先收起来、停用、密钥没了
		if _, err := s.SetAppAway(ctx, boss, a.ID, true); err != nil || see(nil) != "乙" {
			t.Fatal(err, see(nil))
		}
		if _, err := s.SetAppAway(ctx, boss, a.ID, false); err != nil || see(nil) != "乙,甲" {
			t.Fatal(err, see(nil))
		}
		if _, err := s.SetAppOff(ctx, boss, b.ID, true); err != nil || see(nil) != "甲" {
			t.Fatal(err, see(nil))
		}
		// 拿掉
		if err := s.DropCard(ctx, a, home); err != nil || see(nil) != "" {
			t.Fatal(err, see(nil))
		}
		if err := s.DropCard(ctx, a, home); !errors.Is(err, forum.ErrNotFound) {
			t.Fatal(err)
		}
	})
}

// 帖子里：应用不能自己往里塞，要楼主放；座位只画得出同意过的人；只有楼主和版主拿得掉。
func TestThreadCards(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		boss, b := setup(t, s)
		bob, eve := register(t, s, "bob"), register(t, s, "eve")
		_, a := newApp(t, s, boss, appIn(forum.ScopeMembers))
		a = face(t, s, boss, a, 1, forum.PlaceThread, forum.PlaceUser)
		th, err := s.CreateThread(ctx, bob, b.ID, "缺一个辅助", "周六晚上")
		if err != nil {
			t.Fatal(err)
		}
		at := forum.CardAt{Place: forum.PlaceThread, Thread: th.ID}
		raw := fmt.Sprintf(`{"title":"发车","seats":[{"member_id":%d},{"member_id":%d},{}],"buttons":[{"id":"in","text":"上","for":"out"},{"id":"out","text":"下","for":"in"},{"id":"end","text":"散","for":"owner"}]}`, bob.ID, eve.ID)
		if _, err := s.SetCard(ctx, a, at, card(t, a, raw), nil); !errors.Is(err, forum.ErrAppSlot) {
			t.Fatal("没人放也塞进去了：", err)
		}
		if _, err := s.PlaceCard(ctx, eve, a, th); !errors.Is(err, forum.ErrForbidden) {
			t.Fatal("别人放得进去：", err)
		}
		row, err := s.PlaceCard(ctx, bob, a, th)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.PlaceCard(ctx, bob, a, th); !errors.Is(err, forum.ErrCardHas) {
			t.Fatal("放了两张：", err)
		}
		see := func(u *ent.User) *forum.CardView {
			t.Helper()
			v, err := s.ThreadCard(ctx, shown(t, s), th.ID, u)
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		if see(eve) != nil || see(bob) == nil || see(bob).Card != nil {
			t.Fatal("还没有内容时只该楼主看得到")
		}
		put(t, s, a, at, raw)
		if err := s.AllowApp(ctx, bob, a); err != nil {
			t.Fatal(err)
		}
		buttons := func(u *ent.User) string {
			out := ""
			for _, x := range see(u).Buttons() {
				out += x.ID + " "
			}
			return out
		}
		v := see(eve)
		if v.Seats[0].User == nil || v.Seats[1].User != nil || !v.Seats[1].Taken || v.Seats[2].Taken || v.In {
			t.Fatalf("没同意过的人也画出来了，或者座位不对：%+v", v.Seats)
		}
		if buttons(bob) != "out end " || buttons(eve) != "in " || buttons(nil) != "in " {
			t.Fatal(buttons(bob), buttons(eve), buttons(nil))
		}
		if _, err := s.TakeCard(ctx, eve, th, row.ID); !errors.Is(err, forum.ErrForbidden) {
			t.Fatal("别人拿得掉：", err)
		}
		if _, err := s.TakeCard(ctx, boss, th, row.ID); err != nil || see(bob) != nil {
			t.Fatal(err)
		}
		if _, err := s.SetCard(ctx, a, at, card(t, a, raw), nil); !errors.Is(err, forum.ErrAppSlot) {
			t.Fatal("拿掉了应用又放回来：", err)
		}
		anon, err := s.CreateThread(ctx, bob, b.ID, "匿名的", "正文")
		if err != nil {
			t.Fatal(err)
		}
		anon.Anonymous = true // 应用会知道楼主是谁
		if _, err := s.PlaceCard(ctx, bob, a, anon); !errors.Is(err, forum.ErrForbidden) {
			t.Fatal("匿名主题也放得进去：", err)
		}
	})
}

// 主页上的一行：本人同意过才有，能关掉，取消同意、注销就没了。
func TestUserCards(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		boss, _ := setup(t, s)
		bob, eve := register(t, s, "bob"), register(t, s, "eve")
		_, a := newApp(t, s, boss, appIn(forum.ScopeMembers))
		a = face(t, s, boss, a, 1, forum.PlaceUser)
		at := forum.CardAt{Place: forum.PlaceUser, Member: bob.ID}
		line := `{"title":"生存服","text":"一共玩了","number":{"value":"213","after":"小时"}}`
		if _, err := s.SetCard(ctx, a, at, card(t, a, line), nil); !errors.Is(err, forum.ErrAppGrant) {
			t.Fatal("没同意也写上了：", err)
		}
		if err := s.AllowApp(ctx, bob, a); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetCard(ctx, a, at, card(t, a, `{"title":"x","people":[1]}`), nil); err == nil {
			t.Fatal("一行里放不下的也收了")
		}
		put(t, s, a, at, line)
		see := func() string {
			t.Helper()
			vs, err := s.UserCards(ctx, shown(t, s), bob.ID, eve)
			if err != nil {
				t.Fatal(err)
			}
			return titles(vs)
		}
		if see() != "生存服" {
			t.Fatal(see())
		}
		if err := s.ShowProfileCard(ctx, bob.ID, a.ID, false); err != nil || see() != "" {
			t.Fatal(err, see())
		}
		put(t, s, a, at, line) // 关掉了，应用再发也不露出来
		if m, err := s.ProfileCards(ctx, bob.ID); err != nil || see() != "" || len(m) != 1 || m[a.ID] {
			t.Fatal(m, err, see())
		}
		if err := s.ShowProfileCard(ctx, bob.ID, a.ID, true); err != nil || see() != "生存服" {
			t.Fatal(err, see())
		}
		if err := s.DropGrant(ctx, bob.ID, a.ID); err != nil || see() != "" {
			t.Fatal(err, see())
		}
		if n, _ := s.DB().AppCard.Query().Count(ctx); n != 0 {
			t.Fatal("取消同意以后还留着：", n)
		}
		if err := s.AllowApp(ctx, bob, a); err != nil {
			t.Fatal(err)
		}
		put(t, s, a, at, line)
		if _, err := s.DeleteApp(ctx, boss, a.ID); err != nil {
			t.Fatal(err)
		}
		if n, _ := s.DB().AppCard.Query().Count(ctx); n != 0 {
			t.Fatal("应用删了卡片还在：", n)
		}
	})
}

// 注销、管理员删账号：和他有关的卡片、他收起来的应用一起没了，别人的不动。
func TestCardsGoWithUser(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		boss, b := setup(t, s)
		_, a := newApp(t, s, boss, appIn(forum.ScopeMembers))
		a = face(t, s, boss, a, 1, forum.CardPlaces...)
		have := func(u *ent.User, th *ent.Thread) {
			t.Helper()
			if err := s.AllowApp(ctx, u, a); err != nil {
				t.Fatal(err)
			}
			put(t, s, a, forum.CardAt{Place: forum.PlaceUser, Member: u.ID}, `{"title":"一行"}`)
			put(t, s, a, forum.CardAt{Place: forum.PlaceHome, Viewer: u.ID}, `{"title":"给他看的"}`)
			if err := s.HideApp(ctx, u.ID, a.ID, true); err != nil {
				t.Fatal(err)
			}
			if th != nil {
				if _, err := s.PlaceCard(ctx, u, a, th); err != nil {
					t.Fatal(err)
				}
			}
		}
		count := func(cards, hides int) {
			t.Helper()
			c, h := s.DB().AppCard.Query().CountX(ctx), s.DB().AppHide.Query().CountX(ctx)
			if c != cards || h != hides {
				t.Fatalf("剩 %d 张卡片、%d 个收起来的，应该是 %d、%d", c, h, cards, hides)
			}
		}
		put(t, s, a, forum.CardAt{Place: forum.PlaceHome}, `{"title":"大家的"}`)
		bob, eve, dan := register(t, s, "bob"), register(t, s, "eve"), register(t, s, "dan")
		th, err := s.CreateThread(ctx, bob, b.ID, "缺一个辅助", "周六晚上")
		if err != nil {
			t.Fatal(err)
		}
		have(bob, th)
		have(eve, nil)
		have(dan, nil)
		count(8, 3)
		if err := s.DeleteAccount(ctx, bob, "bob", "password123"); err != nil {
			t.Fatal(err)
		}
		count(5, 2)
		if got, err := s.RemoveUsers(ctx, boss, []int{eve.ID}); err != nil || len(got.Names) != 1 {
			t.Fatal(got, err)
		}
		count(3, 1)
	})
}
