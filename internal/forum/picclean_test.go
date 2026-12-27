package forum_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/upload"
	"sunkenstar/internal/forum"
)

// cleanRig 是测自动清图的站：files 是"硬盘上"还有的图。
type cleanRig struct {
	*noteRig
	n     int
	files map[string]bool
	bad   string // 删到这张时出错
}

// put 传一张图，返回帖子里用的地址。
func (r *cleanRig) put(by *ent.User) string {
	r.n++
	return r.putHash(by, fmt.Sprintf("%032x", 0xabc000+r.n))
}

func (r *cleanRig) putHash(by *ent.User, hash string) string {
	r.t.Helper()
	key := r.now.Format("2006/01/") + hash + ".jpg"
	_, err := r.s.RecordUpload(context.Background(), by, forum.UploadInfo{
		Key: key, Hash: hash, URL: "/uploads/" + key, Size: 1000, Width: 10, Height: 10})
	must(r.t, err)
	r.files[key] = true
	return "/uploads/" + key
}

func (r *cleanRig) clean() forum.PicTally {
	r.t.Helper()
	c, err := r.s.CleanPics(context.Background(), func(_ context.Context, key string) error {
		if key == r.bad {
			return errors.New("不让删")
		}
		if !r.files[key] {
			r.t.Errorf("要删的图本来就没有：%s", key)
		}
		delete(r.files, key)
		return nil
	})
	must(r.t, err)
	return c
}

// want 核对几张用着的、几张还没用上、几张放一边、一共删了几张。
func (r *cleanRig) want(what string, c forum.PicTally, used, fresh, aside, gone int) {
	r.t.Helper()
	if got := [4]int{c.Used.N, c.Fresh.N, c.Aside.N, c.Gone.N}; got != [4]int{used, fresh, aside, gone} {
		r.t.Errorf("%s：用着的、还没用上、放一边、删掉了应该是 %v，得到 %v", what, [4]int{used, fresh, aside, gone}, got)
	}
	if b := c.Used.Bytes + c.Fresh.Bytes + c.Aside.Bytes; b != int64(used+fresh+aside)*1000 || c.Gone.Bytes != int64(gone)*1000 {
		r.t.Errorf("%s：大小不对：%+v", what, c)
	}
	n, err := r.s.DB().Upload.Query().Where(upload.AsideAtNotNil()).Count(context.Background())
	if must(r.t, err); n != aside {
		r.t.Errorf("%s：记着放一边的有 %d 条，应该是 %d", what, n, aside)
	}
}

func newCleanRig(t *testing.T, s *forum.Service) *cleanRig {
	r := &cleanRig{noteRig: newNoteRig(t, s), files: map[string]bool{}}
	must(t, s.SetPicClean(context.Background(), r.boss, true))
	return r
}

const picDay = 24 * time.Hour

// 传了没发的：先等 7 天，放一边，再过 30 天删掉；中间用上了就放回去。
func TestPicClean(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		r := newCleanRig(t, s)
		used, lost, later := r.put(r.cat), r.put(r.cat), r.put(r.cat)
		r.reply("看图 ![](" + used + ")")
		r.want("刚传", r.clean(), 1, 2, 0, 0)
		r.pass(7*picDay + time.Hour)
		r.want("过了 7 天", r.clean(), 1, 0, 2, 0)
		r.pass(29 * picDay)
		r.want("还差一天", r.clean(), 1, 0, 2, 0)
		r.reply("想起来还有一张 https://pic.example.com/" + strings.TrimPrefix(later, "/uploads/")) // 写成对象存储的公开地址也算
		r.pass(2 * picDay)
		r.want("用上的放回去，没用的删掉", r.clean(), 2, 0, 0, 1)
		if len(r.files) != 2 || r.files[strings.TrimPrefix(lost, "/uploads/")] {
			t.Errorf("剩下的图不对：%v", r.files)
		}
		if n, err := s.DB().Upload.Query().Count(ctx); err != nil || n != 2 {
			t.Errorf("上传记录应该剩 2 条，得到 %d（%v）", n, err)
		}
		r.pass(picDay)
		r.want("再数一遍，删掉多少接着累计", r.clean(), 2, 0, 0, 1)
	})
}

// 哪些地方写着的都算用着；改掉的、旧版本里的不算；删掉的帖子还能恢复，里面的图不动。
func TestPicCleanWhere(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		r := newCleanRig(t, s)
		keep := map[string]string{}
		put := func(what string) string {
			u := r.put(r.boss)
			keep[what] = u
			return u
		}
		boards := val[[]*ent.Board](t)(s.Boards(ctx))
		th := val[*ent.Thread](t)(s.CreateThread(ctx, r.boss, boards[0].ID, "带图的", "![]("+put("主题")+")"))
		gone := val[*ent.Post](t)(s.Reply(ctx, r.boss, th.ID, "![]("+put("删掉的回复")+")", 0))
		_, _, err := s.DeletePost(ctx, r.boss, gone.ID, "测试")
		must(t, err)
		_, _, err = s.SendMessage(ctx, r.boss, r.cat, "![]("+put("私信")+")")
		must(t, err)
		must(t, s.SetAvatar(ctx, r.boss, r.boss.ID, put("头像")))
		_, err = s.SetHeroArt(ctx, r.boss, forum.HeroArt{Image: put("首页大图"), Layout: forum.HeroLayouts[0], Focus: forum.HeroFocuses[0]})
		must(t, err)
		_, err = s.SaveDraft(ctx, r.boss, "new", draftRev(1), []string{""}, draftBody("![]("+put("草稿")+")"))
		must(t, err)

		// 改帖时换下来的：旧版本还留着，图不算用着。
		old := r.put(r.boss)
		p := val[*ent.Post](t)(s.Reply(ctx, r.boss, th.ID, "![]("+old+")", 0))
		r.pass(time.Hour)
		_, err = s.EditPost(ctx, r.boss, p.ID, "", "换了一张 ![]("+put("改完的回复")+")")
		must(t, err)
		if n, err := s.DB().PostRevision.Query().Count(ctx); err != nil || n != 1 {
			t.Fatalf("应该有一个旧版本，得到 %d（%v）", n, err)
		}
		// 换下来的头像、首页大图也一样，管理日志里记着地址不算。
		r.pass(time.Hour)
		oldHero := keep["首页大图"]
		_, err = s.SetHeroArt(ctx, r.boss, forum.HeroArt{Image: put("首页大图"), Layout: forum.HeroLayouts[0], Focus: forum.HeroFocuses[0]})
		must(t, err)

		r.pass(8 * picDay)
		r.want("各处的图", r.clean(), len(keep), 0, 2, 0)
		r.pass(31 * picDay)
		r.want("各处的图，到了删的时候", r.clean(), len(keep), 0, 0, 2)
		for what, u := range keep {
			if !r.files[strings.TrimPrefix(u, "/uploads/")] {
				t.Errorf("%s里的图被删了", what)
			}
		}
		for _, u := range []string{old, oldHero} {
			if r.files[strings.TrimPrefix(u, "/uploads/")] {
				t.Errorf("换下来的图还在：%s", u)
			}
		}
	})
}

// 几个人传了一样的图是一个文件；放一边以后又传了一次的重新等；同一张图换个月份再传，有一处用着就都留着。
func TestPicCleanSame(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		r := newCleanRig(t, s)
		hash := strings.Repeat("ab", 16)
		r.putHash(r.cat, hash)
		r.putHash(r.dog, hash)
		r.want("两个人传的一样", r.clean(), 0, 1, 0, 0)
		r.pass(8 * picDay)
		c := r.clean()
		if c.Aside.N != 1 || c.Aside.Bytes != 1000 {
			t.Errorf("一样的图应该只算一张：%+v", c)
		}
		r.putHash(r.dog, hash) // 还在 12 月，是同一个文件
		r.want("又传了一次", r.clean(), 0, 1, 0, 0)
		r.pass(30 * picDay)
		if c := r.clean(); c.Aside.N != 1 || c.Gone.N != 0 {
			t.Errorf("又传过一次的要重新等：%+v", c)
		}
		again := r.putHash(r.cat, hash) // 到一月了，是另一个文件
		r.reply("![](" + again + ")")
		r.pass(31 * picDay)
		r.want("换个月份再传、发出去了", r.clean(), 2, 0, 0, 0)
	})
}

// 关掉就不动；关过一阵再打开，以前放一边的重新等 30 天。什么时候该数：打开以后马上一次，之后每天夜里一次。
func TestPicCleanSwitch(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		s.Loc = time.UTC
		r := newCleanRig(t, s)
		wantErr(t, s.SetPicClean(ctx, r.cat, false), forum.ErrForbidden)
		due := func(what string, want bool) {
			t.Helper()
			if got := val[bool](t)(s.PicCleanDue(ctx)); got != want {
				t.Errorf("%s：该数了应该是 %v，得到 %v", what, want, got)
			}
		}
		r.put(r.cat)
		r.pass(8 * picDay) // 4 点 01 分
		due("刚打开", true)
		r.want("放一边", r.clean(), 0, 0, 1, 0)
		due("刚数过", false)
		r.pass(23 * time.Hour)
		due("第二天 3 点", false)
		r.pass(time.Hour)
		due("第二天 4 点", true)

		must(t, s.SetPicClean(ctx, r.boss, false))
		due("关了", false)
		r.pass(60 * picDay)
		if c := r.clean(); !c.At.IsZero() || len(r.files) != 1 {
			t.Errorf("关着的时候不该动：%+v", c)
		}
		must(t, s.SetPicClean(ctx, r.boss, true))
		due("又打开", true)
		r.want("又打开，重新等", r.clean(), 0, 0, 1, 0)
		r.pass(31 * picDay)
		r.want("等够了", r.clean(), 0, 0, 0, 1)

		// 管理日志里有开和关
		ms := val[[]*ent.ModLog](t)(s.DB().ModLog.Query().Where(modlog.ActionEQ(modlog.ActionSetting), modlog.Subject("storage")).All(ctx))
		if len(ms) != 3 {
			t.Errorf("开、关、开应该记 3 笔，得到 %d", len(ms))
		}
	})
}

// 有一张删不掉：它和后面的留着，明天再试。
func TestPicCleanStuck(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		r := newCleanRig(t, s)
		var urls []string
		for range 120 {
			urls = append(urls, r.put(r.boss))
		}
		slices.Sort(urls)
		r.pass(8 * picDay)
		r.want("都放一边", r.clean(), 0, 0, 120, 0)
		r.pass(31 * picDay)
		r.bad = strings.TrimPrefix(urls[70], "/uploads/")
		c := r.clean()
		if r.want("卡在一张上", c, 0, 0, 50, 70); !c.Stuck {
			t.Error("没说有图没删掉")
		}
		r.bad = ""
		r.pass(picDay)
		c = r.clean()
		if r.want("第二天接着删", c, 0, 0, 0, 120); c.Stuck {
			t.Error("删完了还说没删掉")
		}
	})
}

// 数完以后、删之前正好有人把图用上了，不能删。
func TestPicCleanRace(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		r := newCleanRig(t, s)
		var urls []string
		for range 130 {
			urls = append(urls, r.put(r.boss))
		}
		slices.Sort(urls)
		r.pass(8 * picDay)
		r.clean()
		r.pass(31 * picDay)
		n := 0
		c, err := s.CleanPics(ctx, func(_ context.Context, key string) error {
			if n++; n == 1 { // 正在删第一批时，有人发了一张、有人的草稿里写了一张
				r.reply("![](" + urls[80] + ")")
				_, err := s.SaveDraft(ctx, r.dog, "new", draftRev(1), []string{""}, draftBody("![]("+urls[120]+")"))
				must(t, err)
			}
			if i := slices.Index(urls, "/uploads/"+key); i == 80 || i == 120 {
				t.Errorf("刚用上的第 %d 张被删了", i)
			}
			return nil
		})
		must(t, err)
		r.want("刚用上的留着", c, 2, 0, 0, 128)
	})
}
