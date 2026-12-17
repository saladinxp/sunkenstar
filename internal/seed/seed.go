// Package seed 写入演示数据，方便开发和截图。只在空库或测试库上用。
package seed

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	entboard "sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/notification"
	entthread "sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/userbadge"
	"sunkenstar/internal/forum"
)

// Password 是所有演示账号的密码。
const Password = "demo-password"

type reply struct {
	who  string
	body string
	to   int // 回复第几楼，0 表示不指定
}

// comment 是楼中楼。to 是回复这个主题里第几条评论（从 1 数），0 表示不回复谁。
type comment struct {
	floor     int
	who, body string
	to        int
}

type thread struct {
	board, who, title, body string
	tag                     string // 版块标签的名字（只有影视版有）
	hoursAgo                float64
	pinned                  bool
	replies                 []reply
	comments                []comment
	reactions               map[string][]string // 用户名 → 给 1 楼点的表情
	poll                    *poll
	draw                    *draw // 最后由楼主抽一次楼
	// critReply 是第几条回复（从 1 数）的骰子全掷出最大点，演示"大成功"勋章；0 表示都随机掷。
	critReply int
	// topic 表示这是今天的话题帖（聊 zhTopics / enTopics 的第一个）。发帖时间放到今天零点以后。
	topic bool
	// bookmarks 是收藏了这个主题的人。
	bookmarks []string
	// quietDays 是最后一条回复之后安静了几天（沉下去的老帖子）；0 表示回复一直排到现在。
	quietDays float64
	// tips 是给 1 楼打赏的人和数额（星砂不够、或者是楼主自己时跳过）。
	tips map[string]int
	// wager 是竞猜（和 poll 二选一）。
	wager *wagerSeed
	// watchers 是发帖以后马上关注了这个主题的人（后面的回复会提醒他们）。
	watchers []string
	// edits 是后来对 1 楼的修改（演示编辑历史），按时间先后。
	edits []edit
	// help 表示这是求助帖。
	help *helpSeed
}

// helpSeed 是演示用的求助：悬赏多少星砂（余额不够有多少挂多少），楼主采纳第几条回复（从 1 数，0 表示还没解决）。
type helpSeed struct{ bounty, accept int }

// edit 是对 1 楼的一次修改：at 是在发帖到现在（沉下去的帖子是到安静下来）这段时间里的位置（0 到 1），
// who 是谁改的（不是楼主就是版主改的），title 为空表示标题不变。
type edit struct {
	who, title, body string
	at               float64
}

// wagerSeed 是演示用的竞猜：发帖以后 closes 小时封盘，下注的人在封盘以前押（用户名 → 选项和数额），
// settle 不小于 0 时楼主在封盘以后两小时开奖，押中的是第几个选项（从 0 数）。
type wagerSeed struct {
	question string
	options  []string
	closes   float64
	bets     map[string][2]int
	settle   int
}

// draw 是演示用的抽楼层：楼主在最后一条回复之后抽。
type draw struct {
	count      int
	onePerUser bool
	skipAuthor bool
}

// poll 是演示用的投票。votes 是用户名 → 选了第几个选项（从 0 数）。
type poll struct {
	question string
	options  []string
	max      int
	days     int
	show     bool
	votes    map[string][]int
}

// Run 写入演示数据。数据库里已经有主题时什么都不做。
func Run(ctx context.Context, svc *forum.Service, lang string) error {
	if n, err := svc.DB().Thread.Query().Count(ctx); err != nil {
		return err
	} else if n > 0 {
		return errors.New("数据库里已经有帖子了，演示数据只能写进空库")
	}
	users, threads := zhUsers, zhThreads
	if lang == "en" {
		users, threads = enUsers, enThreads
	}

	realNow := svc.Now
	defer func() { svc.Now = realNow }()
	now := realNow()

	accounts := map[string]*ent.User{}
	var groupCode string // 站长发到群里的邀请码，第二个和第四个人用它注册
	for i, name := range users {
		// 注册时间放在第一次签到之前，也早于最老的演示帖子（沉下去的那几个）。
		svc.Now = func() time.Time { return now.AddDate(0, 0, -checkinDaysOf(i, len(users))-7-i-240) }
		code := ""
		if i == 1 || i == 3 {
			code = groupCode
		}
		u, err := svc.Register(ctx, name, fmt.Sprintf("demo%d@example.com", i+1), Password, code)
		if err != nil {
			return fmt.Errorf("创建用户 %s：%w", name, err)
		}
		accounts[name] = u
		if i == 0 {
			svc.Now = func() time.Time { return u.CreatedAt.Add(24 * time.Hour) }
			if groupCode, err = seedGroupInvite(ctx, svc, u, lang); err != nil {
				return err
			}
		}
	}
	if err := seedInvites(ctx, svc, accounts[users[0]], lang, now); err != nil {
		return err
	}
	boards, err := svc.Boards(ctx)
	if err != nil {
		return err
	}
	boardID := map[string]int{}
	for _, b := range boards {
		boardID[b.Slug] = b.ID
	}
	// 匿名版块"树洞"：在里面发的帖子、回帖都用代号。
	hole := zhHole
	if lang == "en" {
		hole = enHole
	}
	hb, err := svc.CreateBoardIn(ctx, forum.BoardInput{Slug: "treehole", Name: hole[0], Description: hole[1], Color: "teal", Position: (len(boards) + 1) * 10, Anonymous: true})
	if err != nil {
		return fmt.Errorf("创建匿名版块：%w", err)
	}
	boardID[hb.Slug] = hb.ID
	// 公告版（只有版主发主题，谁都能回帖）排在最前面，版主办公室（只有版主看得到）排在最后。
	extra := zhBoards
	if lang == "en" {
		extra = enBoards
	}
	for i, in := range []forum.BoardInput{
		{Slug: "news", Color: "gold", Position: 5, Thread: entboard.ThreadAccessStaff},
		{Slug: "office", Color: "ink", Position: (len(boards) + 2) * 10, View: entboard.ViewAccessStaff},
	} {
		in.Name, in.Description = extra[i][0], extra[i][1]
		b, err := svc.CreateBoardIn(ctx, in)
		if err != nil {
			return fmt.Errorf("创建版块 %s：%w", in.Slug, err)
		}
		boardID[b.Slug] = b.ID
	}

	// 游戏版打开回复可见：里面有一个帖子把过法藏着，回过帖才看得到。
	if err := svc.DB().Board.UpdateOneID(boardID["games"]).SetReplyToView(true).Exec(ctx); err != nil {
		return fmt.Errorf("打开回复可见：%w", err)
	}

	// 影视版分三个标签，版块页上能只看一类。
	names := []string{"电影", "剧集", "动画"}
	if lang == "en" {
		names = []string{"Movies", "Series", "Animation"}
	}
	var tags forum.TagsInput
	for _, n := range names {
		tags.List = append(tags.List, forum.BoardTag{Name: n})
	}
	screen, err := svc.SetBoardTags(ctx, boardID["screen"], tags)
	if err != nil {
		return fmt.Errorf("给影视版加标签：%w", err)
	}

	// 签到：每个人签了不同的天数，等级有高有低。第一个人（站长）今天也签过了，其他人签到昨天。
	for i, name := range users {
		days := checkinDaysOf(i, len(users))
		last := 1
		if i == 0 {
			last = 0
		}
		for k := days + last - 1; k >= last; k-- {
			svc.Now = func() time.Time { return now.AddDate(0, 0, -k) }
			if _, err := svc.Checkin(ctx, accounts[name]); err != nil {
				return fmt.Errorf("%s 签到：%w", name, err)
			}
		}
	}
	svc.Now = realNow

	admin := accounts[users[0]]
	if err := seedTopics(ctx, svc, admin, lang); err != nil {
		return err
	}
	if err := seedFollows(ctx, svc, accounts, lang, now); err != nil {
		return err
	}
	midnight := svc.PeriodStart(forum.PeriodDay)

	for _, t := range threads {
		start := now.Add(-time.Duration(t.hoursAgo * float64(time.Hour)))
		if t.topic && start.Before(midnight) {
			// 刚过零点时跑演示数据：话题帖按原来的先后挤在零点到现在这一小段里。
			f := 1 - min(t.hoursAgo, 3.6)/4
			start = midnight.Add(time.Duration(float64(now.Sub(midnight)) * f))
		}
		at := func(d time.Duration) func() time.Time { return func() time.Time { return start.Add(d) } }

		svc.Now = at(0)
		in := forum.ThreadInput{BoardID: boardID[t.board], Title: t.title, Body: t.body}
		if t.tag != "" {
			tag, _ := forum.TagsOf(screen).Named(t.tag)
			in.Tag = tag.ID
		}
		if t.poll != nil {
			in.Poll = &forum.PollInput{Question: t.poll.question, Options: t.poll.options, MaxChoices: t.poll.max, Days: t.poll.days, ShowResults: t.poll.show}
		}
		if w := t.wager; w != nil {
			in.Wager = &forum.WagerInput{Question: w.question, Options: w.options, Closes: svc.WagerTimeValue(start.Add(time.Duration(w.closes * float64(time.Hour))))}
		}
		if t.topic {
			tp, ok, err := svc.TodayTopic(ctx)
			if err != nil {
				return err
			}
			if ok {
				in.TopicDay = tp.Day
			}
		}
		author := accounts[t.who]
		if t.help != nil {
			// 余额在别的地方变过，按库里的算；不够就有多少挂多少。
			if author, err = svc.DB().User.Get(ctx, author.ID); err != nil {
				return err
			}
			in.Help = &forum.HelpInput{Bounty: min(t.help.bounty, author.Coins)}
		}
		th, err := svc.CreateThreadIn(ctx, author, in)
		if err != nil {
			return fmt.Errorf("发帖 %q：%w", t.title, err)
		}
		for _, who := range t.watchers {
			if err := svc.SetWatch(ctx, accounts[who], th.ID, true); err != nil {
				return fmt.Errorf("关注 %q：%w", t.title, err)
			}
		}
		// 回复均匀分布在发帖之后、现在之前的这段时间里；沉下去的老帖子排到安静下来之前。
		span := now.Sub(start) - time.Duration(t.quietDays*24*float64(time.Hour))
		for i, r := range t.replies {
			svc.Now = at(span * time.Duration(i+1) / time.Duration(len(t.replies)+1))
			if i+1 == t.critReply {
				svc.Rand = func(n int) int { return n - 1 }
			}
			_, err := svc.Reply(ctx, accounts[r.who], th.ID, r.body, r.to)
			svc.Rand = nil
			if err != nil {
				return fmt.Errorf("回帖 %q：%w", t.title, err)
			}
		}
		posts, err := svc.Posts(ctx, th, 1)
		if err != nil {
			return err
		}
		title := t.title
		for _, e := range t.edits {
			svc.Now = at(time.Duration(float64(span) * e.at))
			if e.title != "" {
				title = e.title
			}
			if _, err := svc.EditPost(ctx, accounts[e.who], posts[0].ID, title, e.body); err != nil {
				return fmt.Errorf("编辑 %q：%w", t.title, err)
			}
		}
		for who, emojis := range t.reactions {
			for _, e := range emojis {
				svc.Now = at(span / 2)
				if _, err := svc.ToggleReaction(ctx, accounts[who], posts[0].ID, e); err != nil {
					return err
				}
			}
		}
		for who, n := range t.tips {
			svc.Now = at(span / 2)
			if err := tryTip(ctx, svc, accounts[who], posts[0].ID, n); err != nil {
				return fmt.Errorf("打赏 %q：%w", t.title, err)
			}
		}
		for _, who := range t.bookmarks {
			svc.Now = at(span / 2)
			if _, err := svc.SetBookmark(ctx, accounts[who], th.ID, true); err != nil {
				return fmt.Errorf("收藏 %q：%w", t.title, err)
			}
		}
		if t.poll != nil {
			pv, err := svc.Poll(ctx, th, nil)
			if err != nil {
				return err
			}
			svc.Now = at(span / 3)
			for who, picks := range t.poll.votes {
				ids := make([]int, len(picks))
				for i, k := range picks {
					ids[i] = pv.Options[k].ID
				}
				if err := svc.Vote(ctx, accounts[who], th.ID, ids); err != nil {
					return fmt.Errorf("投票 %q：%w", t.title, err)
				}
			}
		}
		if w := t.wager; w != nil {
			if err := seedWager(ctx, svc, accounts, accounts[t.who], th, w, start); err != nil {
				return fmt.Errorf("竞猜 %q：%w", t.title, err)
			}
		}
		if h := t.help; h != nil && h.accept > 0 {
			svc.Now = at(span * time.Duration(h.accept*2+1) / time.Duration(2*(len(t.replies)+1)))
			if _, _, err := svc.AcceptAnswer(ctx, author, posts[h.accept].ID); err != nil {
				return fmt.Errorf("采纳 %q：%w", t.title, err)
			}
		}
		// 给回复也点一些表情、打赏一点，让页面看起来像真的有人在玩。
		for i, p := range posts[1:] {
			if i%3 == 0 {
				who := users[(i+1)%len(users)]
				if _, err := svc.ToggleReaction(ctx, accounts[who], p.ID, forum.ReactionKinds[i%len(forum.ReactionKinds)].Emoji); err != nil {
					return err
				}
			}
			if i%4 == 1 {
				svc.Now = at(span * time.Duration(i+2) / time.Duration(len(t.replies)+1))
				if err := tryTip(ctx, svc, accounts[users[(i+2)%len(users)]], p.ID, forum.TipAmounts[i%2+1]); err != nil {
					return fmt.Errorf("打赏 %q：%w", t.title, err)
				}
			}
		}
		// 楼中楼放在最后一条回复之后。
		var made []*ent.Comment
		for i, c := range t.comments {
			svc.Now = at(span * time.Duration(len(t.replies)*10+i+1) / time.Duration((len(t.replies)+1)*10))
			to := 0
			if c.to > 0 {
				to = made[c.to-1].ID
			}
			cm, err := svc.AddComment(ctx, accounts[c.who], posts[c.floor-1].ID, c.body, to)
			if err != nil {
				return fmt.Errorf("楼中楼 %q：%w", t.title, err)
			}
			made = append(made, cm)
		}
		if t.draw != nil {
			svc.Now = at(span * 19 / 20)
			in := forum.DrawInput{Count: t.draw.count, OnePerUser: t.draw.onePerUser, SkipAuthor: t.draw.skipAuthor}
			if _, err := svc.Draw(ctx, accounts[t.who], th.ID, in); err != nil {
				return fmt.Errorf("抽楼 %q：%w", t.title, err)
			}
		}
		if t.pinned {
			if err := svc.DB().Thread.UpdateOneID(th.ID).SetPinned(true).Exec(ctx); err != nil {
				return err
			}
		}
	}
	// 今日沉星：前三天每天捞起一个（排行榜页的往日沉星），今天再捞一个（首页的今日看点）。
	for k := 3; k >= 0; k-- {
		svc.Now = func() time.Time { return now.AddDate(0, 0, -k) }
		if _, err := svc.TodaySalvage(ctx); err != nil {
			return fmt.Errorf("今日沉星：%w", err)
		}
	}
	svc.Now = realNow
	if err := seedFrames(ctx, svc, admin, accounts, users, lang); err != nil {
		return err
	}
	if err := tidyNightOwl(ctx, svc, accounts, lang); err != nil {
		return err
	}
	if err := seedSiteBadge(ctx, svc, admin, users, lang); err != nil {
		return err
	}
	if err := seedMessages(ctx, svc, admin, accounts, users, lang, now); err != nil {
		return err
	}
	if err := seedBlock(ctx, svc, accounts, lang, now); err != nil {
		return err
	}
	if err := seedBoardMods(ctx, svc, admin, accounts, users, boardID, now); err != nil {
		return err
	}
	if err := seedFeatured(ctx, svc, admin, now); err != nil {
		return err
	}
	// 头衔：一个是站长给的（锁定），一个是最后那个人自己设的（到了 6 级）。
	titles := zhTitles
	if lang == "en" {
		titles = enTitles
	}
	if _, err := svc.SetTitle(ctx, admin, accounts[users[2]].ID, titles[0]); err != nil {
		return fmt.Errorf("设置头衔：%w", err)
	}
	if me := accounts[users[len(users)-1]]; forum.UserLevel(me).N >= forum.TitleMinLevel {
		if _, err := svc.SetTitle(ctx, me, me.ID, titles[1]); err != nil {
			return fmt.Errorf("设置头衔：%w", err)
		}
	}
	if err := seedGoneUser(ctx, svc, admin, groupCode, lang, now); err != nil {
		return err
	}
	if err := seedWords(ctx, svc, admin, accounts[users[4]], lang, now); err != nil {
		return err
	}
	if err := seedReview(ctx, svc, admin, lang, now); err != nil {
		return err
	}
	_, err = svc.RecomputeHot(ctx)
	return err
}

// seedWager 在封盘以前一半的时候下注（星砂不够的跳过），要开奖的在封盘两小时以后由楼主开奖。
func seedWager(ctx context.Context, svc *forum.Service, accounts map[string]*ent.User, author *ent.User, th *ent.Thread, w *wagerSeed, start time.Time) error {
	wv, err := svc.Wager(ctx, th, nil)
	if err != nil {
		return err
	}
	closes := time.Duration(w.closes * float64(time.Hour))
	svc.Now = func() time.Time { return start.Add(closes / 2) }
	names := make([]string, 0, len(w.bets))
	for who := range w.bets {
		names = append(names, who)
	}
	slices.Sort(names) // 下注的先后固定下来，每次生成的数据一样
	for i, who := range names {
		b := w.bets[who]
		svc.Now = func() time.Time { return start.Add(closes/2 + time.Duration(i)*time.Minute) }
		u, err := svc.DB().User.Get(ctx, accounts[who].ID) // 余额在别的地方变过，按库里的算
		if err != nil {
			return err
		}
		if _, err := svc.Bet(ctx, u, th.ID, wv.Options[b[0]].ID, b[1]); err != nil && !errors.Is(err, forum.ErrCoins) {
			return err
		}
	}
	if w.settle >= 0 {
		svc.Now = func() time.Time { return start.Add(closes + 2*time.Hour) }
		return svc.SettleWager(ctx, author, th.ID, wv.Options[w.settle].ID)
	}
	return nil
}

// tryTip 演示用的打赏：星砂不够、给自己打赏、今天打赏到上限了都跳过。
func tryTip(ctx context.Context, svc *forum.Service, u *ent.User, postID, amount int) error {
	fresh, err := svc.DB().User.Get(ctx, u.ID) // 余额在别的地方变过，按库里的算
	if err != nil {
		return err
	}
	_, err = svc.Tip(ctx, fresh, postID, amount)
	if errors.Is(err, forum.ErrCoins) || errors.Is(err, forum.ErrTipSelf) || errors.Is(err, forum.ErrTipCap) {
		return nil
	}
	return err
}

// seedFrames 让几个人戴上头像框：钱不够的由站长送一点（流水里是"管理员调整"）；
// 被捞成沉星的楼主领一个沉星框。
func seedFrames(ctx context.Context, svc *forum.Service, admin *ent.User, accounts map[string]*ent.User, users []string, lang string) error {
	note := "开站纪念，送你买个头像框"
	if lang == "en" {
		note = "Launch gift for an avatar frame"
	}
	picks := []string{"lighthouse", "tide", "coral", "", "foam", "nebula"}
	for i, name := range users {
		key := picks[i%len(picks)]
		if key == "" {
			continue
		}
		f, _ := forum.FrameOf(key)
		u, err := svc.DB().User.Get(ctx, accounts[name].ID)
		if err != nil {
			return err
		}
		if f.MinLevel > 0 && forum.UserLevel(u).N < f.MinLevel {
			f, _ = forum.FrameOf("tide")
		}
		if u.Coins < f.Price {
			if u, err = svc.AdjustCoins(ctx, admin, u.ID, f.Price-u.Coins+20, note); err != nil {
				return fmt.Errorf("送星砂：%w", err)
			}
		}
		if err := svc.BuyFrame(ctx, u, f.Key); err != nil && !errors.Is(err, forum.ErrFrameOwned) {
			return fmt.Errorf("买头像框 %s：%w", f.Key, err)
		}
	}
	// 沉星框：拿到"重见天日"勋章的人里挑第一个没戴框的。
	for _, name := range users {
		u, err := svc.DB().User.Get(ctx, accounts[name].ID)
		if err != nil {
			return err
		}
		if u.Frame != "" {
			continue
		}
		err = svc.BuyFrame(ctx, u, "sunken")
		if errors.Is(err, forum.ErrFrameLocked) {
			continue
		}
		if err != nil {
			return fmt.Errorf("领沉星框：%w", err)
		}
		break
	}
	return nil
}

// seedTopics 写入每日话题，排好顺序让今天正好轮到第一个：演示的话题帖都是聊它的。
func seedTopics(ctx context.Context, svc *forum.Service, admin *ent.User, lang string) error {
	base := zhTopics
	if lang == "en" {
		base = enTopics
	}
	d := svc.PeriodStart(forum.PeriodDay)
	n := int(time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC).Unix() / 86400)
	l := len(base)
	out := make([]string, l)
	for i := range out {
		out[i] = base[((i-n)%l+l)%l]
	}
	if err := svc.SetDailyTopics(ctx, admin, out); err != nil {
		return fmt.Errorf("写每日话题：%w", err)
	}
	return nil
}

var zhTopics = []string{
	"最近单曲循环的一首歌是什么？",
	"第一次上网是在哪儿？",
	"你房间里最没用但舍不得扔的东西",
	"小时候以为是真的，长大才知道是假的事",
	"一道你能做到闭着眼睛都不失手的菜",
	"最近一次被陌生人暖到是什么时候？",
	"如果明天放假一周，你会去哪儿？",
	"你玩得最久的一款游戏",
	"说一个你坚持了一年以上的小习惯",
	"推荐一部看了三遍以上的电影或剧",
}

var enTopics = []string{
	"What song have you had on repeat lately?",
	"Where did you first go online?",
	"The most useless thing in your room you can't throw away",
	"Something you believed as a kid that turned out to be false",
	"A dish you could cook with your eyes closed",
	"When did a stranger last make your day?",
	"If you got a week off tomorrow, where would you go?",
	"The game you've played the longest",
	"A small habit you've kept for over a year",
	"A movie or show you've watched three times or more",
}

// checkinDays 是每个演示账号连续签到的天数（按 users 的顺序；最后一个人签得最多，能自己设头衔）。
var checkinDays = []int{40, 12, 25, 3, 0, 60}

func checkinDaysOf(i, n int) int {
	if i == n-1 {
		return checkinDays[len(checkinDays)-1]
	}
	return checkinDays[i%(len(checkinDays)-1)]
}

var (
	zhTitles = []string{"瓜田守望者", "猫猫教主"}
	enTitles = []string{"Gossip Warden", "Cat Overlord"}
)

// zhHole 和 enHole 是演示用的匿名版块的名字和简介。
var (
	zhHole = [2]string{"树洞", "说点不方便署名的话"}
	enHole = [2]string{"Confessions", "Say it without your name on it"}
)

// zhBoards 和 enBoards 是演示用的公告版、版主办公室的名字和简介。
var (
	zhBoards = [2][2]string{{"公告", "规则、更新和活动都在这里通知"}, {"版主办公室", "只有版主看得到，商量处理中的事"}}
	enBoards = [2][2]string{{"Announcements", "Rules, updates and events"}, {"Mod office", "Only moderators can see this. For cases in progress"}}
)

// openThread 是谁都能看、谁都能回的主题：演示用的回帖、待审核只挂在这样的主题上。
var openThread = entthread.HasBoardWith(entboard.ViewAccessEQ(entboard.ViewAccessAll), entboard.ThreadAccessEQ(entboard.ThreadAccessAll), entboard.ReplyAccessEQ(entboard.ReplyAccessAll))

var zhUsers = []string{"阿猫", "小狗子", "吃瓜群众", "夜猫子", "路人甲", "Mochi"}

var zhThreads = []thread{
	{
		board: "news", who: "阿猫", hoursAgo: 52,
		title: "版规 2.0：剧透要盖住，二手交易放到专门的帖子里",
		body:  "从今天起三条新规矩：\n\n1. 聊剧情、比分、谜底的时候把剧透盖住，标题里也别写。\n2. 二手交易统一放在每月的交易帖里，不单独开帖。\n3. 举报以后一天内会有人处理，不用在帖子里吵。\n\n有意见在下面回，这个月底看情况再改。",
		replies: []reply{
			{"路人甲", "第一条早该有了，上周有人在标题里把结局写出来了", 0},
			{"Mochi", "交易帖能不能置顶？翻起来太累", 0},
			{"阿猫", "可以，下个月的开出来就置顶", 2},
		},
		reactions: map[string][]string{"小狗子": {"👍"}, "Mochi": {"👍"}, "夜猫子": {"👍"}},
	},
	{
		board: "office", who: "阿猫", hoursAgo: 20,
		title: "这周的举报处理情况",
		body:  "一共 7 条，5 条是同一个号发的广告，已经封了。剩下两条是吵架，双方都提醒过了，先观察。\n\n谁处理了新的在下面记一笔，免得重复。",
	},
	{
		board: "treehole", who: "夜猫子", hoursAgo: 5,
		title:     "工作第三年，突然一点都不想干了",
		body:      "没什么具体的事，同事人都不错，工资也还行。\n\n就是每天早上醒来第一个念头是“又要上班了”，周日晚上开始胃疼。想过辞职歇半年，又怕歇完更不想回去。\n\n在这儿说说，不想让认识的人知道。",
		bookmarks: []string{"路人甲"},
		replies: []reply{
			{"路人甲", "周日晚上胃疼太真实了，我是周日下午就开始", 0},
			{"Mochi", "我辞过一次，歇了四个月。回去以后反而轻松了，因为知道自己随时可以走", 0},
			{"夜猫子", "这句“随时可以走”有被安慰到", 3},
			{"小狗子", "先请一周年假试试？不用一步到位", 0},
			{"吃瓜群众", "存够半年的钱再说，有底气心态完全不一样", 0},
			{"夜猫子", "谢谢大家，先把年假请了，回来再更新", 0},
		},
		comments: []comment{
			{3, "阿猫", "同意，知道有退路就不慌了", 0},
			{3, "Mochi", "对，就是这个感觉", 1},
		},
		reactions: map[string][]string{"路人甲": {"👍"}, "Mochi": {"👍"}, "小狗子": {"😮"}},
		tips:      map[string]int{"阿猫": 10},
	},
	{
		board: "treehole", who: "小狗子", hoursAgo: 30,
		title: "说一个从来没跟别人讲过的小秘密",
		body:  "我到现在都分不清左右。\n\n每次别人说“左转”，我得先想一下哪只手拿筷子。考驾照的时候教练喊左，我打了右，差点撞上花坛。\n\n你们呢？",
		replies: []reply{
			{"吃瓜群众", "我不会骑自行车，一直说是懒得骑", 0},
			{"阿猫", "我看恐怖片会把声音关掉", 0},
			{"路人甲", "分不清左右 +1，我是看手表戴在哪只手", 0},
			{"Mochi", "我其实不喜欢吃寿司", 0},
			{"小狗子", "楼上这个有点严重了", 5},
			{"夜猫子", "我到现在不敢一个人去理发店", 0},
		},
		reactions: map[string][]string{"吃瓜群众": {"😂"}, "阿猫": {"😂"}, "夜猫子": {"😂", "👍"}},
	},
	{
		board: "meta", who: "阿猫", hoursAgo: 96, pinned: true,
		title:     "欢迎来到沉星，先来报个到吧",
		body:      "这里是**沉星**。\n\n名字的意思是：沉在海底的星星，蛰伏着，等哪天一鸣惊人。每个人都可能是那颗星。\n\n几条简单的规矩：\n\n1. 友善一点，吵架可以，别人身攻击\n2. 吃瓜请注明来源\n3. 盖楼欢迎，水贴适度\n\n回复报个到，说说你从哪儿来、平时喜欢玩什么。",
		bookmarks: []string{"小狗子", "路人甲"},
		replies: []reply{
			{"小狗子", "报到！温哥华，平时打打游戏。", 0},
			{"吃瓜群众", "报到，主要是来吃瓜的 :melon:", 0},
			{"夜猫子", "凌晨三点报到，时差党 :sleepy:", 0},
			{"Mochi", "Hello from Tokyo. 中文还在学，请多指教！", 0},
			{"路人甲", "路过，顺手报个到。", 0},
			{"阿猫", "欢迎欢迎，@Mochi 中文已经很好了", 4},
		},
		reactions: map[string][]string{"小狗子": {"👍"}, "吃瓜群众": {"👍", "🔥"}, "夜猫子": {"👍"}, "Mochi": {"👍"}},
		tips:      map[string]int{"小狗子": 10, "Mochi": 5, "吃瓜群众": 5},
	},
	{
		board: "melon", who: "吃瓜群众", hoursAgo: 6,
		title:    "隔壁小区的猫又把快递站占领了",
		watchers: []string{"阿猫"},
		body:     "今天去拿快递，发现货架最上层趴着三只猫，快递小哥说已经赶了一个星期了，赶不走。\n\n现在大家拿快递都要先跟猫打招呼。",
		replies: []reply{
			{"阿猫", "这是我亲戚。", 0},
			{"小狗子", "@阿猫 建议快递站改名叫猫站", 0},
			{"夜猫子", "有图吗？没图不信", 0},
			{"吃瓜群众", "图明天补，今天被猫凶了不敢拍", 4},
			{"路人甲", "猫：这里是我先来的 :cool:", 0},
			{"Mochi", "日本也有猫站长，车站的那种，很有名", 0},
			{"小狗子", "那不就是招财猫上岗了", 0},
			{"夜猫子", ":starry::starry::starry:", 0},
			{"阿猫", "猫只是在帮忙看守快递，不要误会 :shy:", 0},
			{"路人甲", "快递员：工资得分一半给猫", 0},
			{"吃瓜群众", "更新：快递站给猫放了个纸箱，猫进去就不出来了", 0},
			{"Mochi", "纸箱是猫的终极弱点 :lol:", 0},
		},
		comments: []comment{
			{2, "吃瓜群众", "你家亲戚有点多", 0},
			{2, "阿猫", "整条街都是", 1},
			{2, "夜猫子", "笑死，原来是家族企业 :lol:", 0},
			{2, "小狗子", "那快递费是不是能打折", 2},
			{2, "路人甲", "建议给猫发工牌", 0},
			{12, "夜猫子", "坐等纸箱照片", 0},
			{12, "吃瓜群众", "@夜猫子 明天一起补", 6},
		},
		reactions: map[string][]string{"阿猫": {"😂", "🍉"}, "小狗子": {"😂"}, "夜猫子": {"🍉"}, "路人甲": {"🍉"}, "Mochi": {"😂", "🍉"}},
		tips:      map[string]int{"阿猫": 50, "夜猫子": 10, "Mochi": 5, "路人甲": 1},
	},
	{
		board: "chat", who: "夜猫子", hoursAgo: 11,
		title:     "番茄炒蛋到底先放番茄还是先放蛋？",
		body:      "和室友吵了一晚上，谁也说服不了谁。\n\n- 先炒蛋派：蛋嫩，最后再回锅\n- 先番茄派：汁多，蛋直接裹上汁\n\n求各位评评理。",
		bookmarks: []string{"阿猫", "Mochi", "吃瓜群众"},
		replies: []reply{
			{"小狗子", "先蛋，没有讨论空间", 0},
			{"路人甲", "先番茄，汁才够", 0},
			{"阿猫", "我选择点外卖", 0},
			{"吃瓜群众", "加不加糖才是真正的战场", 0},
			{"Mochi", "日本的做法是……我们好像不太做这个菜", 0},
			{"小狗子", "加糖的出去", 4},
			{"夜猫子", "楼上冷静 :huh:", 0},
			{"路人甲", "其实都可以，好吃就行（被两派一起骂）", 0},
		},
		reactions: map[string][]string{"小狗子": {"🔥"}, "路人甲": {"🔥"}, "吃瓜群众": {"🍉", "😂"}},
		tips:      map[string]int{"路人甲": 5},
	},
	{
		board: "screen", tag: "电影", who: "路人甲", hoursAgo: 28,
		title:     "有没有那种看完会想很久的电影？求推荐",
		watchers:  []string{"阿猫", "小狗子"},
		body:      "最近剧荒。想找那种看完不会马上忘、会在脑子里转好几天的。\n\n类型不限，别太吓人就行。",
		bookmarks: []string{"阿猫", "夜猫子"},
		replies: []reply{
			{"夜猫子", "《星际穿越》，每次看都想给家里打电话", 0},
			{"Mochi", "《千与千寻》，小时候看和长大看完全不一样", 0},
			{"阿猫", "《海上钢琴师》，想了很多年", 0},
			{"小狗子", "《楚门的世界》，看完怀疑人生", 0},
			{"路人甲", "收藏了，周末一部一部来，谢谢 @夜猫子 @阿猫", 0},
		},
		reactions: map[string][]string{"夜猫子": {"👍"}, "阿猫": {"👍"}},
	},
	{
		board: "screen", tag: "电影", who: "小狗子", hoursAgo: 25,
		title: "求片名：小时候在电视上看的，结尾两个人在火车站错过",
		body:  "黑白的，应该很老了。女的一直在等信，最后跑到车站，火车刚开走。\n\n问了家里人都不记得，搜也搜不到。",
		replies: []reply{
			{"路人甲", "是不是《一封陌生女人的来信》？那个也是等", 0},
			{"夜猫子", "听着像《雁南飞》。车站那段是送人上前线，人太多没找到他", 0},
			{"小狗子", "就是它！！刚搜了剧照，那个楼梯的镜头我记了二十年", 3},
		},
		reactions: map[string][]string{"路人甲": {"👍"}},
		help:      &helpSeed{bounty: 20, accept: 2},
	},
	{
		board: "chat", who: "夜猫子", hoursAgo: 4.2,
		title: "机械键盘空格键一按就吱吱响，怎么弄",
		body:  "用了三年，别的键都好好的，就空格响。拆下来看不出哪里坏了。\n\n不想换新的，有没有便宜的办法？",
		replies: []reply{
			{"Mochi", "卫星轴缺油了吧，点一点润滑脂试试", 0},
			{"阿猫", "我那把是垫了片医用胶布就不响了，不过撑不了太久", 0},
		},
		help: &helpSeed{bounty: 30},
	},
	{
		board: "games", who: "小狗子", hoursAgo: 2.5,
		title:    "周末开黑缺一个辅助，有人吗",
		watchers: []string{"吃瓜群众"},
		body:     "周六晚上 8 点（美西时间），三缺一，会玩辅助的来。不会也行，开心最重要。",
		replies: []reply{
			{"夜猫子", "美西 8 点是我这边的中午，可以", 0},
			{"Mochi", "我可以试试，但是我很菜", 0},
			{"小狗子", "菜没关系，我们也菜", 2},
		},
	},
	{
		board: "chat", who: "Mochi", hoursAgo: 0.6,
		title: "你们上班摸鱼都干嘛",
		body:  "我先来：假装在看文档，其实在逛论坛。",
		replies: []reply{
			{"吃瓜群众", "就是现在", 0},
		},
		reactions: map[string][]string{"吃瓜群众": {"😂"}, "路人甲": {"😂"}},
	},
	{
		board: "melon", who: "路人甲", hoursAgo: 52,
		title: "楼下装修已经第三个月了",
		body:  "每天早上九点准时开钻，比闹钟还准。\n\n问了物业，说手续齐全。我现在已经能听出来哪天是在打墙、哪天是在铺砖。",
		replies: []reply{
			{"夜猫子", "这是练出了听声辨位", 0},
			{"阿猫", "建议录下来做成白噪音", 0},
			{"吃瓜群众", "等装修完记得去参观一下，看看三个月到底装了什么", 0},
		},
		reactions: map[string][]string{"夜猫子": {"😮"}},
	},
	{
		board: "games", who: "夜猫子", hoursAgo: 9,
		title: "自己做了个推箱子，三十关，能通关的来",
		body:  "周末写着玩的，网页就能玩，不用装。前十关很简单，二十关以后开始坏心眼。\n\n:::hide 第 27 关的过法\n先把左下角的箱子推到墙边，别急着往目标上放。\n\n1. 从右边绕上去，推中间那个往下两格\n2. 回头推左下角的，正好顶到第一个目标\n3. 剩下两个照平常推就行\n:::\n\n卡关的先回个帖说卡在哪，再看过法。",
		replies: []reply{
			{"小狗子", "卡在 27 关整整一晚上", 0},
			{"Mochi", "19 关那个箱子是故意放墙角的吧，太坏了", 0},
			{"夜猫子", "@Mochi 是故意的，退一步重来就好", 2},
		},
		reactions: map[string][]string{"小狗子": {"👍"}, "Mochi": {"😂"}},
	},
	{
		board: "games", who: "夜猫子", hoursAgo: 0.2,
		title: "记录一下：连输十把之后终于赢了一把",
		body:  "没什么好说的，就是想发出来。",
	},
	{
		board: "screen", tag: "剧集", who: "夜猫子", hoursAgo: 16,
		title: "《雾港》看完了，凶手我第二集就猜到了（剧透已盖）",
		body:  "先说能不能看：能，节奏稳，八集没有一集是凑数的。\n\n凶手是||看门的老周||，第二集他说自己||从没上过船||，可手上有绳子磨的茧。\n\n:::spoiler 最后一集和彩蛋，没看完别点\n灯塔那场戏是假的，老周早就把信号灯换了。\n\n> 船会来的，只是不来接你。\n\n片尾字幕之后还有一段：\n\n- 船名改过，新名字和第一集报纸上的一样\n- 女儿手里那张照片是倒着拿的\n:::\n\n你们是第几集猜到的？",
		replies: []reply{
			{"吃瓜群众", "第五集。||他递茶的时候是左手||，我才反应过来", 0},
			{"Mochi", "还没看完，谢谢把剧透盖住 😭", 0},
			{"路人甲", ":::spoiler 关于照片\n倒着拿是因为背面写了字，暂停能看到半个地址。\n:::", 0},
			{"夜猫子", "@路人甲 真的！我回去看了一遍", 5},
		},
		comments: []comment{
			{4, "吃瓜群众", "地址是||第一集的旅馆||", 0},
		},
		reactions: map[string][]string{"Mochi": {"👍"}, "吃瓜群众": {"😮"}, "阿猫": {"👍"}},
	},
	{
		board: "screen", tag: "动画", who: "Mochi", hoursAgo: 20,
		title:     "Blender 的开源短片《大雄兔》，十几年了还是好看",
		body:      "Blender 基金会做的动画短片，从建模到渲染全用开源软件，素材也都公开了。\n\nhttps://www.youtube.com/watch?v=aqz-KE-bpKQ\n\n第一次看是在电脑城的演示机上，最近又翻出来看了一遍。十分钟，适合摸鱼。",
		bookmarks: []string{"阿猫"},
		replies: []reply{
			{"阿猫", "那只松鼠太欠揍了", 0},
			{"夜猫子", "当年拿来测显卡的片子", 0},
		},
		reactions: map[string][]string{"阿猫": {"👍"}, "夜猫子": {"👍"}},
	},
	{
		board: "screen", tag: "动画", who: "阿猫", hoursAgo: 40,
		title: "火柴人 VS 数学，看完我数学变好了吗",
		body:  "https://www.bilibili.com/video/BV1ph4y1g75E\n\n入站必刷里的老片子，一个公式都没讲，但是看得懂。",
		replies: []reply{
			{"吃瓜群众", "看到虚数那段笑出声", 0},
			{"小狗子", "数学没变好，但是想去学了", 0},
		},
		reactions: map[string][]string{"吃瓜群众": {"😂"}, "小狗子": {"😂"}},
	},
	{
		board: "chat", who: "夜猫子", hoursAgo: 9,
		title: "周六聚餐吃什么？投一票",
		body:  "人均一百以内，周六晚上，地铁能到的地方。\n\n最多选两个，投完在下面说说理由，周四晚上定。",
		poll: &poll{
			question: "周六晚上吃什么？",
			options:  []string{"火锅", "烧烤", "日料", "楼下那家沙县"},
			max:      2, days: 3,
			votes: map[string][]int{"阿猫": {0, 1}, "小狗子": {0}, "吃瓜群众": {3}, "路人甲": {0, 3}, "Mochi": {2}},
		},
		replies: []reply{
			{"小狗子", "火锅，冬天不吃火锅吃什么", 0},
			{"吃瓜群众", "沙县怎么了，沙县yyds", 0},
		},
		reactions: map[string][]string{"阿猫": {"👍"}},
	},
	{
		board: "games", who: "Mochi", hoursAgo: 20,
		title: "周日的决赛谁能赢？押星砂",
		body:  "周日晚上八点，红队对蓝队，五局三胜。\n\n比赛开打以前封盘，打完我来开奖。押中的人按押的多少分彩池，押的人越少的那边赔得越多。",
		wager: &wagerSeed{
			question: "决赛谁赢？",
			options:  []string{"红队 3:0 横扫", "红队赢，但要打满五局", "蓝队爆冷"},
			closes:   68, settle: -1,
			bets: map[string][2]int{"阿猫": {1, 50}, "小狗子": {0, 20}, "吃瓜群众": {2, 10}, "夜猫子": {1, 30}, "路人甲": {2, 5}},
		},
		replies: []reply{
			{"小狗子", "红队今年状态这么好，横扫没悬念", 0},
			{"吃瓜群众", "我就喜欢押冷门，赔率高", 0},
			{"夜猫子", "打满五局才好看，押了", 0},
		},
		reactions: map[string][]string{"阿猫": {"😂"}},
	},
	{
		board: "chat", who: "夜猫子", hoursAgo: 70,
		title: "明天会不会下雪？押一把",
		body:  "天气预报说五成可能。今晚十二点封盘，明天早上我拉开窗帘开奖。",
		wager: &wagerSeed{
			options: []string{"下", "不下"},
			closes:  20, settle: 0,
			bets: map[string][2]int{"阿猫": {0, 20}, "小狗子": {1, 40}, "Mochi": {0, 30}, "吃瓜群众": {1, 10}},
		},
		replies: []reply{
			{"小狗子", "五成就是不下，稳了", 0},
			{"Mochi", "雪が見たい！押下", 0},
			{"夜猫子", "开奖：窗外白了一片，下了！押“下”的分彩池", 0},
			{"小狗子", "我的 40 星砂……", 0},
		},
		reactions: map[string][]string{"Mochi": {"😂"}, "阿猫": {"👍"}},
	},
	{
		board: "games", who: "小狗子", hoursAgo: 4,
		title: "谁点数最小谁请奶茶",
		body:  "规矩很简单：每人回帖掷一次 1 到 100，点数最小的周五请全组喝奶茶。骰子是服务器掷的，编辑也改不了，别想赖。\n\n我先来：\n/roll",
		replies: []reply{
			{"夜猫子", "来了\n/roll", 0},
			{"吃瓜群众", "求求了别是我\n/roll", 0},
			{"路人甲", "路过也要掷吗？行吧\n/roll", 0},
			{"Mochi", "がんばれ自分\n/roll", 0},
			{"阿猫", "我不参加，顺便测一下跑团的先攻\n/roll 1d20+3", 0},
			{"小狗子", "天然 20？？这运气留着打 boss 啊，浪费在这儿 :wow:", 6},
		},
		critReply: 5,
		reactions: map[string][]string{"夜猫子": {"😂"}, "吃瓜群众": {"😂"}},
		edits: []edit{
			{who: "小狗子", at: .12, body: "规矩很简单：每人回帖掷一次 1 到 100，点数最小的周五下午请全组喝奶茶（大杯，加料随意）。骰子是服务器掷的，编辑也改不了，别想赖。\n\n我先来：\n/roll"},
			{who: "阿猫", at: .3, title: "【周五奶茶】谁点数最小谁请", body: "规矩很简单：每人回帖掷一次 1 到 100，点数最小的周五下午请全组喝奶茶（大杯，加料随意）。骰子是服务器掷的，编辑也改不了，别想赖。\n\n我先来：\n/roll\n\n> 版主注：周四晚上十点截止，过时不候。"},
			{who: "小狗子", at: .55, body: "规矩很简单：每人回帖掷一次 1 到 100，点数最小的周五下午请全组喝奶茶（大杯，加料随意，但不许点最贵的那款）。骰子是服务器掷的，编辑也改不了，别想赖。\n\n我先来：\n/roll\n\n> 版主注：周四晚上十点截止，过时不候。"},
		},
	},
	{
		board: "meta", who: "阿猫", hoursAgo: 30,
		title: "回复本帖，抽三位送沉星贴纸",
		body:  "做了一批沉星的贴纸，防水的那种，送三位。\n\n回复就算参加，一人只算一次，周五晚上抽，结果会贴在这一楼下面。",
		replies: []reply{
			{"小狗子", "我要我要", 0},
			{"吃瓜群众", "贴笔记本上正好", 0},
			{"夜猫子", "参加", 0},
			{"路人甲", "分母加一", 0},
			{"Mochi", "日本能寄吗？", 0},
			{"小狗子", "再顶一下（知道一人只算一次）", 0},
			{"阿猫", "@Mochi 能寄，抽到了私信我地址", 6},
		},
		draw:      &draw{count: 3, onePerUser: true, skipAuthor: true},
		reactions: map[string][]string{"小狗子": {"🔥"}, "Mochi": {"👍"}, "路人甲": {"👍"}},
	},
	{
		board: "chat", who: "夜猫子", hoursAgo: 3.2, topic: true,
		title: "最近单曲循环的一首歌是什么？",
		body:  "今日话题，我先来。\n\n最近在循环一首很老的粤语歌，凌晨三点写代码的时候听，整个人都安静下来。歌名先不说，猜对的送一个赞。",
		replies: []reply{
			{"吃瓜群众", "是不是《富士山下》", 0},
			{"夜猫子", "@吃瓜群众 不是，再猜", 1},
			{"阿猫", "凌晨三点听粤语歌，你这是要出事", 0},
		},
		reactions: map[string][]string{"阿猫": {"😂"}, "吃瓜群众": {"👍"}},
	},
	{
		board: "chat", who: "Mochi", hoursAgo: 1.4, topic: true,
		title: "单曲循环：一首 city pop",
		body:  "最近每天通勤都在听八十年代的 city pop，电车上听特别有感觉。\n\n有没有人也喜欢这种？求推荐类似的。",
		replies: []reply{
			{"路人甲", "推荐你去翻翻那几年的动画片尾曲，好多都是这个味儿", 0},
			{"小狗子", "电车 + city pop，画面感有了", 0},
		},
	},
	{
		board: "games", who: "小狗子", hoursAgo: 0.4, topic: true,
		title: "游戏原声算吗？我循环的是一首 BOSS 战音乐",
		body:  "打完那个 BOSS 已经一个月了，音乐还在脑子里。上班听，打字速度都快了。",
		replies: []reply{
			{"夜猫子", "算！BOSS 战音乐是提神神器", 0},
		},
	},
	// 沉下去的老帖子：几十上百天没人回了，演示"今日沉星"。前三天各捞一个，今天捞分数最低的那个。
	{
		board: "chat", who: "夜猫子", hoursAgo: 24 * 98, quietDays: 72,
		title: "自己搭的 RSS 阅读器用了五年，说说我的订阅怎么分组",
		body:  "一直有人问我每天从哪看新闻，其实就是 RSS。说说我的分组：\n\n- **每天必看**：十几个博客，更新慢但质量高\n- **新闻**：只订摘要，标题扫一眼就过\n- **稍后读**：长文，周末集中看\n- **安静区**：一年才更新一两次的老博客，有更新就是惊喜\n\n最后这组是我最喜欢的。",
		replies: []reply{
			{"Mochi", "安静区这个分组好，我要抄", 0},
			{"吃瓜群众", "求推荐几个安静区的博客", 0},
			{"夜猫子", "回楼上，我整理一下下次发", 3},
			{"路人甲", "用的哪个阅读器？", 0},
			{"夜猫子", "自己搭的 Miniflux，跑在家里的小主机上", 5},
		},
		reactions: map[string][]string{"阿猫": {"👍"}, "Mochi": {"🔥"}, "路人甲": {"👍"}},
		tips:      map[string]int{"阿猫": 10, "Mochi": 10},
		bookmarks: []string{"阿猫", "Mochi", "吃瓜群众", "路人甲"},
	},
	{
		board: "games", who: "小狗子", hoursAgo: 24 * 64, quietDays: 45,
		title: "冷门独立游戏清单，都是自己通关过的",
		body:  "写名字容易被说打广告，就写类型和我玩了多久吧，想要名字的楼下问：\n\n1. 一个只有灯塔的解谜游戏，三小时，结尾哭了\n2. 开卡车送货的模拟游戏，四十小时，非常解压\n3. 种地加打铁，一百小时了还没腻\n4. 像素风钓鱼，每条鱼都有图鉴",
		replies: []reply{
			{"夜猫子", "第一个是不是那个……算了不剧透", 0},
			{"吃瓜群众", "卡车那个我也玩过，半夜开着开着就睡着了", 0},
			{"Mochi", "求钓鱼游戏的名字！", 0},
			{"小狗子", "@Mochi 私信你了", 4},
		},
		reactions: map[string][]string{"阿猫": {"🔥"}, "夜猫子": {"👍"}, "Mochi": {"👍"}},
		bookmarks: []string{"阿猫", "吃瓜群众", "Mochi"},
	},
	{
		board: "screen", tag: "电影", who: "Mochi", hoursAgo: 24 * 40, quietDays: 21,
		title: "推荐几部适合下雨天看的电影，不要求新",
		body:  "最近一直下雨，整理了一下自己下雨天会重看的片子：节奏慢、对白少、看完心里很平静的那种。\n\n不写片名了，说几个关键词你们猜：便利店夜班、海边小镇、一只猫和一个老人、火车上的十二小时。",
		replies: []reply{
			{"路人甲", "火车上的十二小时，我猜到了", 0},
			{"吃瓜群众", "一只猫和一个老人，这个我知道！", 0},
			{"夜猫子", "收藏了，周末下雨就看", 0},
			{"阿猫", "便利店夜班那部我也很喜欢", 0},
		},
		reactions: map[string][]string{"夜猫子": {"👍"}, "路人甲": {"😮"}},
		bookmarks: []string{"阿猫", "夜猫子", "路人甲"},
	},
	{
		board: "screen", tag: "动画", who: "路人甲", hoursAgo: 24 * 190, quietDays: 150,
		title: "翻到一张 2019 年的追番表，那时候一季能追二十部",
		body:  "整理旧电脑翻出来的，当年用表格记每部周几更新、看到第几集。\n\n周一三部，周三五部，周末八部。那时候放学回家第一件事就是看更新。\n\n现在一季能追完三部就不错了。是番变少了，还是人老了？",
		replies: []reply{
			{"吃瓜群众", "二十部是真的猛，我那时候顶多十部", 0},
			{"夜猫子", "人老了 +1，现在看到 24 集就开始犹豫", 0},
			{"Mochi", "表格党握手，我还给每集打过分", 0},
			{"小狗子", "那时候每周等字幕组的感觉，现在没有了", 0},
		},
		reactions: map[string][]string{"吃瓜群众": {"👍"}, "夜猫子": {"😂"}},
		bookmarks: []string{"阿猫", "Mochi"},
	},
}

var enUsers = []string{"mochi", "nightowl", "pixel", "juniper", "sam"}

// 夜猫子勋章看发帖时间，演示数据的时间跟着运行的时刻走，谁拿到说不准：写完以后只留给这个名字的人。
const (
	zhNightOwl = "夜猫子"
	enNightOwl = "nightowl"
)

var enThreads = []thread{
	{
		board: "news", who: "mochi", hoursAgo: 52,
		title: "House rules 2.0: hide your spoilers, trades go in one thread",
		body:  "Three new rules starting today:\n\n1. Hide spoilers when you talk about plots, scores or puzzle answers, and keep them out of titles.\n2. Second-hand trades go in the monthly trade thread, not in threads of their own.\n3. Reports get looked at within a day, so there's no need to argue in the thread.\n\nReply below if you disagree. We'll revisit at the end of the month.",
		replies: []reply{
			{"juniper", "Rule 1 was overdue. Someone put an ending in a title last week", 0},
			{"pixel", "Could the trade thread be pinned? Scrolling for it is a pain", 0},
			{"mochi", "Sure, next month's one will be", 2},
		},
		reactions: map[string][]string{"pixel": {"👍"}, "sam": {"👍"}, "nightowl": {"👍"}},
	},
	{
		board: "office", who: "mochi", hoursAgo: 20,
		title: "This week's reports",
		body:  "Seven in total. Five were ads from the same account, now banned. The other two were an argument; both sides have been warned, so let's watch it.\n\nIf you handle a new one, note it below so we don't do it twice.",
	},
	{
		board: "treehole", who: "sam", hoursAgo: 5,
		title:     "Three years into my job and I suddenly don't want to do it at all",
		body:      "Nothing specific. Coworkers are nice, pay is fine.\n\nBut my first thought every morning is \"ugh, work\", and my stomach starts hurting on Sunday evening. I've thought about quitting for six months, but I'm scared I'd never want to go back.\n\nSaying it here because I don't want people I know to find out.",
		bookmarks: []string{"juniper"},
		replies: []reply{
			{"juniper", "Sunday stomach ache is so real. Mine starts Sunday afternoon", 0},
			{"mochi", "I quit once and took four months off. Going back was easier, because I knew I could leave anytime", 0},
			{"sam", "\"Could leave anytime\" actually helps a lot", 3},
			{"pixel", "Try a week of PTO first? No need to go all in", 0},
			{"nightowl", "Save six months of expenses first. It changes how everything feels", 0},
			{"sam", "Thanks all. Booking the week off, will update after", 0},
		},
		comments: []comment{
			{3, "nightowl", "Agreed, having a way out makes it less scary", 0},
			{3, "mochi", "Exactly that", 1},
		},
		reactions: map[string][]string{"juniper": {"👍"}, "mochi": {"👍"}, "pixel": {"😮"}},
		tips:      map[string]int{"mochi": 10},
	},
	{
		board: "treehole", who: "pixel", hoursAgo: 30,
		title: "Tell a tiny secret you've never told anyone",
		body:  "I still can't tell left from right.\n\nWhenever someone says \"turn left\" I have to think about which hand I write with. In my driving test the instructor said left, I went right and nearly hit a flower bed.\n\nYou?",
		replies: []reply{
			{"nightowl", "I can't ride a bike. I always say I just don't feel like it", 0},
			{"mochi", "I watch horror movies on mute", 0},
			{"juniper", "Left/right +1. I check which wrist my watch is on", 0},
			{"sam", "I don't actually like sushi", 0},
			{"pixel", "Okay, that one is serious", 5},
			{"nightowl", "I still can't go to a barber alone", 0},
		},
		reactions: map[string][]string{"nightowl": {"😂"}, "mochi": {"😂"}, "sam": {"😂", "👍"}},
	},
	{
		board: "meta", who: "mochi", hoursAgo: 96, pinned: true,
		title:     "Welcome to SunkenStar, say hi",
		body:      "This is **SunkenStar**. Sunken, not lost: every hidden star gets its moment.\n\nA few ground rules:\n\n1. Be kind\n2. Cite your gossip\n3. Long threads welcome\n\nReply and tell us where you're from.",
		bookmarks: []string{"nightowl"},
		replies: []reply{
			{"nightowl", "Hi from Vancouver, 3am as usual :sleepy:", 0},
			{"pixel", "Here for the games board.", 0},
			{"juniper", "Hello! Lurker turned poster. Thanks for the invite @mochi :hi:", 0},
		},
		reactions: map[string][]string{"nightowl": {"👍"}, "pixel": {"👍"}},
		tips:      map[string]int{"nightowl": 10, "pixel": 5},
	},
	{
		board: "chat", who: "nightowl", hoursAgo: 5,
		title:     "Pineapple on pizza: final answer?",
		watchers:  []string{"mochi"},
		body:      "Settle it once and for all.",
		bookmarks: []string{"mochi", "sam"},
		replies: []reply{
			{"pixel", "Yes. Next question. :cool:", 0},
			{"sam", "Absolutely not.", 0},
			{"juniper", "Only with jalapeños.", 0},
			{"mochi", ":melon::melon::melon:", 0},
		},
		comments: []comment{
			{3, "sam", "jalapeños make everything acceptable :love:", 0},
			{3, "juniper", "exactly my point", 1},
		},
		reactions: map[string][]string{"mochi": {"🍉", "😂"}, "sam": {"🔥"}},
		tips:      map[string]int{"mochi": 50, "sam": 5, "juniper": 1},
	},
	{
		board: "screen", tag: "Movies", who: "sam", hoursAgo: 25,
		title: "What's this old movie? Two people miss each other at a train station",
		body:  "Black and white, very old. She keeps waiting for a letter, and at the end she runs to the station but it's too crowded to find him.\n\nNobody in my family remembers it.",
		replies: []reply{
			{"juniper", "Letter from an Unknown Woman? She waits a lot in that one too", 0},
			{"mochi", "Sounds like The Cranes Are Flying. The station scene is him leaving for the front", 0},
			{"sam", "That's it!! I've remembered that staircase shot for twenty years", 3},
		},
		help: &helpSeed{bounty: 20, accept: 2},
	},
	{
		board: "chat", who: "mochi", hoursAgo: 4.2,
		title: "My spacebar squeaks every time I press it. Cheap fix?",
		body:  "Three-year-old mechanical keyboard, every other key is fine. I took it off and nothing looks broken.\n\nI'd rather not buy a new one.",
		replies: []reply{
			{"pixel", "Dry stabilizer. A tiny bit of grease should do it", 0},
			{"sam", "I put a strip of cloth tape under mine. Works, but not forever", 0},
		},
		help: &helpSeed{bounty: 30},
	},
	{
		board: "games", who: "nightowl", hoursAgo: 9,
		title: "I made a box-pushing puzzle with thirty levels. Try it",
		body:  "A weekend project that runs in the browser. The first ten levels are easy. After twenty it gets mean.\n\n:::hide How to beat level 27\nPush the bottom left box to the wall first. Don't rush it onto a target.\n\n1. Go around the right side and push the middle box down two squares\n2. Come back for the bottom left box, which now lines up with the first target\n3. Push the last two as usual\n:::\n\nIf you're stuck, reply and tell me where, then read the solution.",
		replies: []reply{
			{"pixel", "Level 27 took my whole evening", 0},
			{"mochi", "You put that box in the corner on level 19 on purpose, didn't you", 0},
			{"nightowl", "@mochi I did. Undo one step and try again", 2},
		},
		reactions: map[string][]string{"pixel": {"👍"}, "mochi": {"😂"}},
	},
	{
		board: "games", who: "pixel", hoursAgo: 0.3,
		title: "Finally won after ten losses in a row",
		body:  "That's it. That's the post.",
	},
	{
		board: "screen", tag: "Series", who: "nightowl", hoursAgo: 16,
		title: "Finished Fog Harbour. I had the killer by episode two (spoilers hidden)",
		body:  "Is it worth it? Yes. Steady pace, and none of the eight episodes is filler.\n\nThe killer is ||old Joe the gatekeeper||. In episode two he says he has ||never set foot on a boat||, yet he has rope calluses.\n\n:::spoiler The finale and the extra scene\nThe lighthouse scene is a setup. Joe had already swapped the signal lamp.\n\n> The boat will come. Just not for you.\n\nThere is one more scene after the credits:\n\n- The boat was renamed, and the new name is in the newspaper from episode one\n- The daughter is holding the photo upside down\n:::\n\nWhich episode gave it away for you?",
		replies: []reply{
			{"pixel", "Five. ||He pours the tea with his left hand|| and it clicked", 0},
			{"mochi", "Still watching, thank you for hiding the spoilers 😭", 0},
			{"sam", ":::spoiler About the photo\nIt's upside down because there's writing on the back. Pause and you can read half an address.\n:::", 0},
			{"nightowl", "@sam You're right! I went back and checked", 5},
		},
		comments: []comment{
			{4, "pixel", "The address is ||the inn from episode one||", 0},
		},
		reactions: map[string][]string{"mochi": {"👍"}, "pixel": {"😮"}, "juniper": {"👍"}},
	},
	{
		board: "screen", tag: "Animation", who: "juniper", hoursAgo: 20,
		title:     "Big Buck Bunny still holds up",
		body:      "The Blender Foundation's open movie, made entirely with open source tools.\n\nhttps://www.youtube.com/watch?v=aqz-KE-bpKQ\n\nTen minutes, perfect for a coffee break.",
		bookmarks: []string{"mochi", "juniper"},
		replies: []reply{
			{"nightowl", "That squirrel had it coming :lol:", 0},
		},
		reactions: map[string][]string{"nightowl": {"👍"}},
	}, {
		board: "games", who: "sam", hoursAgo: 7,
		title:    "When should we do game night?",
		watchers: []string{"mochi", "juniper"},
		body:     "Thinking of a weekly session. Pick the slot that works for you.",
		poll: &poll{
			options: []string{"Friday 8pm", "Saturday afternoon", "Sunday evening"},
			max:     1, days: 7, show: true,
			votes: map[string][]int{"mochi": {0}, "nightowl": {0}, "pixel": {2}, "juniper": {1}},
		},
		replies: []reply{
			{"nightowl", "Friday, obviously. Nobody sleeps anyway.", 0},
			{"pixel", "If Saturday and Sunday tie, let the dice decide:\n/roll 1d2", 0},
			{"sam", "Practising my initiative roll for Friday\n/roll 1d20", 0},
		},
		critReply: 3,
		edits: []edit{
			{who: "sam", at: .15, body: "Thinking of a weekly session, about three hours each. Pick the slot that works for you."},
			{who: "mochi", at: .4, title: "[Weekly] When should we do game night?", body: "Thinking of a weekly session, about three hours each. Pick the slot that works for you.\n\n> Mod note: voting closes Thursday night."},
		},
	},
	{
		board: "games", who: "pixel", hoursAgo: 14,
		title: "Will the speedrun record fall this weekend?",
		body:  "Juniper says the new route saves eleven seconds. Betting closes Saturday noon, and I'll settle it after the stream.\n\nWinners split the pool by stake, so the long shots pay more.",
		wager: &wagerSeed{
			question: "Who holds the record on Sunday night?",
			options:  []string{"Juniper's new route", "The old record survives", "Someone else entirely"},
			closes:   60, settle: -1,
			bets: map[string][2]int{"mochi": {0, 30}, "nightowl": {1, 20}, "sam": {0, 10}, "juniper": {2, 5}},
		},
		replies: []reply{
			{"juniper", "Betting on someone else so I win either way", 0},
			{"nightowl", "Eleven seconds is a lot. The old record holds.", 0},
		},
	},
	{
		board: "chat", who: "sam", hoursAgo: 56,
		title: "Will the coffee machine be fixed by Friday?",
		body:  "Facilities said this week. Betting closes tonight; I'll settle on Friday at five.",
		wager: &wagerSeed{
			options: []string{"Yes, by Friday", "No chance"},
			closes:  10, settle: 1,
			bets: map[string][2]int{"mochi": {0, 20}, "nightowl": {1, 30}, "pixel": {1, 10}, "juniper": {0, 15}},
		},
		replies: []reply{
			{"nightowl", "Bringing my own kettle just in case", 0},
			{"sam", "Settled: still broken. No chance wins.", 0},
		},
		reactions: map[string][]string{"pixel": {"😂"}},
	},
	{
		board: "meta", who: "mochi", hoursAgo: 26,
		title: "Sticker giveaway: reply to enter",
		body:  "We printed a batch of SunkenStar stickers. Reply to enter, one entry per person. I'll draw two winners tonight and the result shows up right under this post.",
		replies: []reply{
			{"nightowl", "In!", 0},
			{"pixel", "Going on my laptop lid.", 0},
			{"juniper", "Count me in", 0},
			{"sam", "Entering, and bumping for visibility", 0},
		},
		draw: &draw{count: 2, onePerUser: true, skipAuthor: true},
	},
	{
		board: "chat", who: "nightowl", hoursAgo: 3.2, topic: true,
		title: "What song have you had on repeat lately?",
		body:  "Today's topic, so I'll go first.\n\nAn old synth track I found at 3am while debugging. It's the only thing that keeps me calm when the tests are red. First person to guess the decade gets a like.",
		replies: []reply{
			{"pixel", "80s, has to be", 0},
			{"nightowl", "@pixel close, but no", 1},
			{"mochi", "3am debugging soundtrack, a genre of its own", 0},
		},
		reactions: map[string][]string{"mochi": {"😂"}, "pixel": {"👍"}},
	},
	{
		board: "chat", who: "juniper", hoursAgo: 1.4, topic: true,
		title: "On repeat: a lo-fi playlist that never ends",
		body:  "Not one song, but the same lo-fi stream has been running in my kitchen for a week. Does that count?",
		replies: []reply{
			{"sam", "Counts. Mine is rain sounds, no shame", 0},
		},
	},
	{
		board: "games", who: "sam", hoursAgo: 0.4, topic: true,
		title: "Does a boss fight theme count?",
		body:  "Beat that boss a month ago and the music is still stuck in my head. My typing speed went up, honestly.",
		replies: []reply{
			{"nightowl", "Boss music is the best productivity tool", 0},
		},
	},
	// Old threads that sank weeks or months ago, for the Sunken star demo.
	{
		board: "chat", who: "nightowl", hoursAgo: 24 * 98, quietDays: 72,
		title: "Five years on my self-hosted RSS reader: how I group feeds",
		body:  "People keep asking where I read news. It's just RSS. Here's how I group things:\n\n- **Daily**: a dozen blogs, slow but good\n- **News**: headlines only, skim and move on\n- **Later**: long reads for the weekend\n- **Quiet**: old blogs that post once or twice a year. An update there feels like a gift\n\nThe last group is my favorite.",
		replies: []reply{
			{"juniper", "Stealing the Quiet group idea", 0},
			{"pixel", "Any quiet blogs to recommend?", 0},
			{"nightowl", "Putting a list together, will post it", 3},
			{"sam", "Which reader do you use?", 0},
			{"nightowl", "Miniflux on a little box at home", 5},
		},
		reactions: map[string][]string{"mochi": {"👍"}, "juniper": {"🔥"}, "sam": {"👍"}},
		bookmarks: []string{"mochi", "juniper", "pixel", "sam"},
	},
	{
		board: "games", who: "pixel", hoursAgo: 24 * 64, quietDays: 45,
		title: "Obscure indie games I've actually finished",
		body:  "Skipping names so nobody calls it an ad. Genre and hours instead, ask below if you want a name:\n\n1. A puzzle game with just a lighthouse. Three hours, cried at the end\n2. A trucking sim. Forty hours, very calming\n3. Farming plus blacksmithing. A hundred hours and not bored yet\n4. A pixel-art fishing game where every fish gets a journal entry",
		replies: []reply{
			{"nightowl", "Is the first one the... no, no spoilers", 0},
			{"sam", "The trucking one put me to sleep at 2am, in a good way", 0},
			{"juniper", "Name of the fishing game, please!", 0},
			{"pixel", "@juniper sent you a message", 4},
		},
		reactions: map[string][]string{"mochi": {"🔥"}, "nightowl": {"👍"}, "juniper": {"👍"}},
		bookmarks: []string{"mochi", "sam", "juniper"},
	},
	{
		board: "screen", tag: "Movies", who: "sam", hoursAgo: 24 * 40, quietDays: 21,
		title: "Movies for a rainy day, old ones welcome",
		body:  "It's been raining all week, so here's what I rewatch on days like this: slow, quiet, and calm by the end.\n\nNo titles, just hints. Guess away: a convenience store night shift, a small seaside town, a cat and an old man, twelve hours on a train.",
		replies: []reply{
			{"juniper", "Got the train one", 0},
			{"pixel", "A cat and an old man, I know this one!", 0},
			{"nightowl", "Saved for the next rainy weekend", 0},
			{"mochi", "The night shift one is a favorite of mine too", 0},
		},
		reactions: map[string][]string{"nightowl": {"👍"}, "juniper": {"😮"}},
		bookmarks: []string{"mochi", "nightowl", "juniper"},
	},
	{
		board: "screen", tag: "Animation", who: "juniper", hoursAgo: 24 * 190, quietDays: 150,
		title: "Found my 2019 anime spreadsheet. I followed twenty shows a season",
		body:  "Cleaning up an old laptop and there it was: a spreadsheet with air days and the episode I was on.\n\nThree on Monday, five on Wednesday, eight over the weekend. Checking for new episodes was the first thing I did after school.\n\nThese days I'm happy if I finish three shows a season. Did shows get worse, or did I get old?",
		replies: []reply{
			{"pixel", "Twenty is wild. Ten was my max", 0},
			{"nightowl", "Getting old +1. I see 24 episodes and hesitate", 0},
			{"sam", "Fellow spreadsheet person. I rated every episode", 0},
			{"mochi", "Waiting for subs every week was a whole ritual", 0},
		},
		reactions: map[string][]string{"pixel": {"👍"}, "nightowl": {"😂"}},
		bookmarks: []string{"mochi", "sam"},
	},
}

// tidyNightOwl 让夜猫子勋章只留给叫"夜猫子"的那个人（见 zhNightOwl），没有的话补给他一枚。
func tidyNightOwl(ctx context.Context, svc *forum.Service, accounts map[string]*ent.User, lang string) error {
	name := zhNightOwl
	if lang == "en" {
		name = enNightOwl
	}
	owl := accounts[name]
	if owl == nil {
		return nil
	}
	if _, err := svc.DB().UserBadge.Delete().
		Where(userbadge.Badge(forum.BadgeNightOwl), userbadge.UserIDNEQ(owl.ID)).
		Exec(ctx); err != nil {
		return err
	}
	return svc.DB().UserBadge.Create().
		SetUserID(owl.ID).SetBadge(forum.BadgeNightOwl).SetCreatedAt(svc.Now().Add(-20*time.Hour)).
		OnConflictColumns(userbadge.FieldUserID, userbadge.FieldBadge).Ignore().
		Exec(ctx)
}

// seedSiteBadge 做一枚本站自己的勋章，发给最早来的几个人。
func seedSiteBadge(ctx context.Context, svc *forum.Service, admin *ent.User, users []string, lang string) error {
	in := forum.SiteBadgeInput{Name: "内测功臣", About: "内测的时候帮忙找过问题。", Tier: "silver", Glyph: "rocket"}
	if lang == "en" {
		in.Name, in.About = "Beta tester", "Helped find bugs before launch."
	}
	b, err := svc.SaveSiteBadge(ctx, admin, 0, in)
	if err != nil {
		return err
	}
	_, err = svc.GiveBadge(ctx, admin, b.Site, strings.Join(users[1:4], " "))
	return err
}

// dmSeed 是站长和一个人的私信对话。
type dmSeed struct {
	with  string // 对方
	read  bool   // 站长都看过了（否则最后几条对方发的算未读）
	lines []dmLine
}

type dmLine struct {
	mine     bool // 站长说的
	hoursAgo float64
	body     string
}

var zhDMs = []dmSeed{
	{with: "小狗子", lines: []dmLine{
		{false, 26, "猫老大，周末的线下聚会还办吗？"},
		{true, 25.8, "办的，还在老地方那家咖啡馆，下午两点。"},
		{false, 25.7, "好嘞！我把上次说的那套桌游带上"},
		{true, 25.5, "/roll 1d6\n点数小的请奶茶"},
		{false, 1.2, "刚看了天气预报，周六有雨 😂 要不要改成室内的？"},
		{false, 1.1, "我先去问问那家店有没有包间"},
	}},
	{with: "夜猫子", lines: []dmLine{
		{false, 2.5, "站长，**树洞**里今天有人刷广告，我已经举报了，麻烦看一下 🙏"},
	}},
	{with: "Mochi", read: true, lines: []dmLine{
		{false, 74, "想投一组夜景照片，帖子里贴图有尺寸要求吗？"},
		{true, 73, "单张别超过 10 MB 就行，直接拖进输入框就能传，粘贴也可以。"},
		{false, 72.5, "收到，谢谢～"},
	}},
	{with: "吃瓜群众", read: true, lines: []dmLine{
		{true, 170, "你上次说的那个开源项目，链接发我一下？"},
		{false, 169, "https://example.com 就是这个，README 写得挺清楚"},
		{true, 168, "好，我周末看看"},
	}},
}

var enDMs = []dmSeed{
	{with: "pixel", lines: []dmLine{
		{false, 26, "Are we still on for the meetup this weekend?"},
		{true, 25.8, "Yes — same café as last time, 2pm."},
		{false, 25.7, "Great, I'll bring the board games"},
		{true, 25.5, "/roll 1d6\nLowest roll buys the bubble tea"},
		{false, 1.2, "Forecast says rain on Saturday 😅 Indoor instead?"},
		{false, 1.1, "I'll ask the café if they have a private room"},
	}},
	{with: "nightowl", lines: []dmLine{
		{false, 2.5, "Someone's spamming ads in the **treehole** today. I've reported it — could you take a look? 🙏"},
	}},
	{with: "juniper", read: true, lines: []dmLine{
		{false, 74, "I'd like to post a set of night photos. Any size limit for images?"},
		{true, 73, "Keep each under 10 MB. Drag them into the box, or just paste."},
		{false, 72.5, "Got it, thanks!"},
	}},
	{with: "sam", read: true, lines: []dmLine{
		{true, 170, "Could you send me the link to that open-source project?"},
		{false, 169, "https://example.com — the README explains it well"},
		{true, 168, "Thanks, I'll read it this weekend"},
	}},
}

// seedMessages 给站长写几段私信：有的还没看，有的看过了；最后一个人关掉了接收私信。
func seedMessages(ctx context.Context, svc *forum.Service, admin *ent.User, accounts map[string]*ent.User, users []string, lang string, now time.Time) error {
	dms := zhDMs
	if lang == "en" {
		dms = enDMs
	}
	realNow := svc.Now
	defer func() { svc.Now = realNow }()
	for _, d := range dms {
		peer := accounts[d.with]
		if peer == nil {
			continue
		}
		var c *ent.Conversation
		for _, l := range d.lines {
			from, to := peer, admin
			if l.mine {
				from, to = admin, peer
			}
			svc.Now = func() time.Time { return now.Add(-time.Duration(l.hoursAgo * float64(time.Hour))) }
			var err error
			if _, c, err = svc.SendMessage(ctx, from, to, l.body); err != nil {
				return fmt.Errorf("私信 %s：%w", d.with, err)
			}
		}
		if d.read && c != nil {
			if _, err := svc.MarkConversationRead(ctx, admin.ID, c, c.LastMessageID); err != nil {
				return err
			}
		}
	}
	svc.Now = realNow
	if u := accounts[users[len(users)-2]]; u != nil {
		if _, err := svc.SetDMOpen(ctx, u, false); err != nil {
			return err
		}
	}
	return nil
}

// 谁关注了谁（关注的人 → 被关注的人）。关注都在发帖以前，演示帖子发出来时粉丝会收到"发了新主题"。
var zhFollows = [][2]string{
	{"阿猫", "夜猫子"}, {"阿猫", "Mochi"},
	{"小狗子", "阿猫"}, {"小狗子", "夜猫子"},
	{"吃瓜群众", "阿猫"}, {"吃瓜群众", "小狗子"}, {"吃瓜群众", "夜猫子"},
	{"夜猫子", "Mochi"}, {"夜猫子", "阿猫"},
	{"路人甲", "阿猫"},
	{"Mochi", "阿猫"}, {"Mochi", "夜猫子"},
}

var enFollows = [][2]string{
	{"mochi", "nightowl"}, {"mochi", "pixel"},
	{"nightowl", "mochi"}, {"nightowl", "pixel"},
	{"pixel", "mochi"}, {"pixel", "nightowl"}, {"pixel", "sam"},
	{"juniper", "mochi"},
	{"sam", "mochi"}, {"sam", "nightowl"},
}

// 第二个演示账号屏蔽了一个人：用他登录能看到折起来的楼层、首页少了几个主题、设置页的屏蔽名单。
var zhBlock, enBlock = [2]string{"小狗子", "路人甲"}, [2]string{"nightowl", "juniper"}

// seedFollows 写关注关系，时间排在注册以后、最老的帖子以前，一个比一个晚一点（名单按关注时间排）。
func seedFollows(ctx context.Context, svc *forum.Service, accounts map[string]*ent.User, lang string, now time.Time) error {
	follows := zhFollows
	if lang == "en" {
		follows = enFollows
	}
	realNow := svc.Now
	defer func() { svc.Now = realNow }()
	for i, f := range follows {
		svc.Now = func() time.Time { return now.AddDate(0, 0, -220+i) }
		if err := svc.SetFollow(ctx, accounts[f[0]], accounts[f[1]], true); err != nil {
			return fmt.Errorf("%s 关注 %s：%w", f[0], f[1], err)
		}
	}
	return nil
}

// seedBoardMods 分两个版块版主：第三个演示账号管吃瓜和影视两个版块，第四个管匿名的树洞（能看到代号背后是谁）。
// 用第三个演示账号登录就能看到版块版主的样子：自己的版块里有版务菜单，举报队列里只有这两个版块的举报。
func seedBoardMods(ctx context.Context, svc *forum.Service, admin *ent.User, accounts map[string]*ent.User, users []string, boardID map[string]int, now time.Time) error {
	realNow := svc.Now
	defer func() { svc.Now = realNow }()
	svc.Now = func() time.Time { return now.AddDate(0, 0, -30) }
	for _, m := range []struct {
		who   string
		board string
	}{{users[2], "melon"}, {users[2], "screen"}, {users[3], "treehole"}} {
		if _, err := svc.SetBoardMod(ctx, admin, boardID[m.board], accounts[m.who], true); err != nil {
			return fmt.Errorf("%s 当 %s 的版主：%w", m.who, m.board, err)
		}
	}
	return nil
}

// seedFeatured 让站长把表态和收藏最多的几个主题加入精华（不挑站长自己的、匿名的），加精的时间在发帖半天以后。
// 楼主照常收到通知、星砂和"妙笔"勋章。
func seedFeatured(ctx context.Context, svc *forum.Service, admin *ent.User, now time.Time) error {
	realNow := svc.Now
	defer func() { svc.Now = realNow }()
	ts, err := svc.DB().Thread.Query().
		Where(entthread.DeletedAtIsNil(), entthread.Anonymous(false), entthread.AuthorIDNEQ(admin.ID)).
		Order(entthread.ByReactionCount(entsql.OrderDesc()), entthread.ByBookmarkCount(entsql.OrderDesc()), entthread.ByID()).
		Limit(4).
		All(ctx)
	if err != nil {
		return err
	}
	for _, t := range ts {
		at := t.CreatedAt.Add(12 * time.Hour)
		if at.After(now) {
			at = now.Add(-time.Hour)
		}
		svc.Now = func() time.Time { return at }
		if _, err := svc.SetFeatured(ctx, admin, t.ID, true); err != nil {
			return fmt.Errorf("加精 %q：%w", t.Title, err)
		}
	}
	return nil
}

// seedBlock 写一条屏蔽，再把两天以前的"发了新主题"标成已读（真站上早就看过了，不用堆在未读里）。
func seedBlock(ctx context.Context, svc *forum.Service, accounts map[string]*ent.User, lang string, now time.Time) error {
	b := zhBlock
	if lang == "en" {
		b = enBlock
	}
	realNow := svc.Now
	defer func() { svc.Now = realNow }()
	svc.Now = func() time.Time { return now.Add(-26 * time.Hour) }
	if err := svc.SetBlock(ctx, accounts[b[0]], accounts[b[1]], true); err != nil {
		return fmt.Errorf("%s 屏蔽 %s：%w", b[0], b[1], err)
	}
	return svc.DB().Notification.Update().
		Where(notification.KindEQ(notification.KindFollowThread), notification.CreatedAtLT(now.Add(-48*time.Hour)), notification.ReadAtIsNil()).
		SetReadAt(now).Exec(ctx)
}

// seedGroupInvite 是站长开站第二天发到群里的邀请码：能用五次，不过期。
func seedGroupInvite(ctx context.Context, svc *forum.Service, admin *ent.User, lang string) (string, error) {
	note := "群里的朋友"
	if lang == "en" {
		note = "Friends from the group chat"
	}
	made, err := svc.CreateInvites(ctx, admin, forum.InviteInput{Count: 1, MaxUses: 5, Note: note})
	if err != nil {
		return "", fmt.Errorf("生成邀请码：%w", err)
	}
	return made[0].Code, nil
}

// seedInvites 再放几个不同状态的邀请码：过期没用的、发错作废的、刚生成还没用的。
func seedInvites(ctx context.Context, svc *forum.Service, admin *ent.User, lang string, now time.Time) error {
	notes := [3]string{"上次线下聚会", "发错群了", "给隔壁论坛的阿杰"}
	if lang == "en" {
		notes = [3]string{"Last meetup", "Sent to the wrong chat", "For Alex from the other forum"}
	}
	was := svc.Now
	defer func() { svc.Now = was }()
	make1 := func(daysAgo float64, in forum.InviteInput) (*ent.Invite, error) {
		svc.Now = func() time.Time { return now.Add(-time.Duration(daysAgo * 24 * float64(time.Hour))) }
		made, err := svc.CreateInvites(ctx, admin, in)
		if err != nil {
			return nil, fmt.Errorf("生成邀请码：%w", err)
		}
		return made[0], nil
	}
	if _, err := make1(20, forum.InviteInput{Count: 1, MaxUses: 3, Days: 7, Note: notes[0]}); err != nil {
		return err
	}
	wrong, err := make1(3, forum.InviteInput{Count: 1, MaxUses: 10, Days: 30, Note: notes[1]})
	if err != nil {
		return err
	}
	svc.Now = func() time.Time { return now.Add(-3*24*time.Hour + 10*time.Minute) }
	if err := svc.RevokeInvite(ctx, admin, wrong.ID); err != nil {
		return fmt.Errorf("作废邀请码：%w", err)
	}
	_, err = make1(0.1, forum.InviteInput{Count: 1, MaxUses: 1, Days: 7, Note: notes[2]})
	return err
}

// 注销过账号的人：用群里的邀请码注册，回过一个帖子、给站长发过私信，后来注销了。
// 演示站里能看到他的楼层、私信和邀请码使用记录都换成"已注销用户"。
var zhGone = [3]string{"过客", "路过，看了一圈挺喜欢这里的氛围。最近要出国一段时间，先注销了，有缘再见。", "站长好，我准备注销账号了，帖子就留着吧，谢谢这段时间的照顾。"}
var enGone = [3]string{"drifter", "Just passing through, but I really liked the vibe here. Moving abroad for a while, so I'm closing my account. Take care, everyone.", "Hi! I'm about to delete my account. Feel free to keep my posts. Thanks for running this place."}

func seedGoneUser(ctx context.Context, svc *forum.Service, admin *ent.User, code, lang string, now time.Time) error {
	g := zhGone
	if lang == "en" {
		g = enGone
	}
	// 挑一个回复多、三天以上没人回的主题，回帖时间接在最后一楼后面，不把主题的"最后回复"往回拨。
	th, err := svc.DB().Thread.Query().
		Where(entthread.AnonymousEQ(false), entthread.LockedEQ(false), entthread.DeletedAtIsNil(),
			entthread.IsWagerEQ(false), entthread.LastPostAtLT(now.Add(-72*time.Hour)), openThread).
		Order(ent.Desc(entthread.FieldReplyCount), ent.Asc(entthread.FieldID)).First(ctx)
	if ent.IsNotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	was := svc.Now
	defer func() { svc.Now = was }()
	at := th.LastPostAt.Add(3 * time.Hour)
	svc.Now = func() time.Time { return at.Add(-10 * 24 * time.Hour) }
	u, err := svc.Register(ctx, g[0], "demo-gone@example.com", Password, code)
	if err != nil {
		return fmt.Errorf("创建用户 %s：%w", g[0], err)
	}
	svc.Now = func() time.Time { return at }
	if _, err := svc.Reply(ctx, u, th.ID, g[1], 0); err != nil {
		return fmt.Errorf("%s 回帖：%w", g[0], err)
	}
	svc.Now = func() time.Time { return at.Add(time.Hour) }
	if _, _, err := svc.SendMessage(ctx, u, admin, g[2]); err != nil {
		return fmt.Errorf("%s 发私信：%w", g[0], err)
	}
	svc.Now = func() time.Time { return at.Add(2 * time.Hour) }
	if err := svc.DeleteAccount(ctx, u, g[0], Password); err != nil {
		return fmt.Errorf("%s 注销：%w", g[0], err)
	}
	return nil
}

// 敏感词：站长填的几条词表，再让一个普通人回一条带标记词的帖子，举报队列里就有一条"自动标记"。
// 词表放在所有演示内容都写完以后，前面的帖子不受影响。
var zhWords = forum.WordRules{
	Block:   []string{"代开发票", "办证刻章", "buy followers"},
	Flag:    []string{"加微信", "私聊返利"},
	Replace: []forum.WordSub{{From: "草泥马"}, {From: "卧槽", To: "我去"}},
}
var enWords = forum.WordRules{
	Block:   []string{"fake invoices", "buy followers"},
	Flag:    []string{"add me on wechat", "casino bonus"},
	Replace: []forum.WordSub{{From: "damn", To: "darn"}, {From: "crap"}},
}

const (
	zhWordsReply = "出一张闲置的显卡，九成新，价格好商量。有兴趣的加微信详聊，备注沉星。"
	enWordsReply = "Selling my old graphics card, barely used, price negotiable. Add me on WeChat if you're interested."
)

func seedWords(ctx context.Context, svc *forum.Service, admin, who *ent.User, lang string, now time.Time) error {
	rules, reply := zhWords, zhWordsReply
	if lang == "en" {
		rules, reply = enWords, enWordsReply
	}
	was := svc.Now
	defer func() { svc.Now = was }()
	svc.Now = func() time.Time { return now.Add(-4 * time.Hour) }
	if _, err := svc.SetWordRules(ctx, admin, rules); err != nil {
		return fmt.Errorf("敏感词表：%w", err)
	}
	// 回在最近有人回的主题里，时间接在最后一楼后面（不早于设好词表），不把"最后回复"往回拨。
	th, err := svc.DB().Thread.Query().
		Where(entthread.AnonymousEQ(false), entthread.LockedEQ(false), entthread.DeletedAtIsNil(), entthread.IsWagerEQ(false), openThread).
		Order(ent.Desc(entthread.FieldLastPostAt), ent.Asc(entthread.FieldID)).First(ctx)
	if ent.IsNotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	at := th.LastPostAt.Add(20 * time.Minute)
	if at.Before(now.Add(-3 * time.Hour)) {
		at = now.Add(-3 * time.Hour)
	}
	if at.After(now) {
		at = now.Add(-5 * time.Minute)
	}
	svc.Now = func() time.Time { return at }
	if _, err := svc.Reply(ctx, who, th.ID, reply, 0); err != nil {
		return fmt.Errorf("%s 回帖（标记词）：%w", who.Username, err)
	}
	return nil
}

// 先审后发：放在所有演示内容之后打开（只审新人，发过 3 篇以前），再让一个前天才注册的新人交一个新主题、
// 一条回帖、一条楼中楼（都在等审核），还有一条被站长驳回了的推广。用户名和密码和别的演示账号一样，登录他能看到"我的待审核"。
type reviewSeed struct {
	name, title, body, reply, comment, spam, reason string
}

var zhReview = reviewSeed{
	name:    "初来乍到",
	title:   "新人报到：从隔壁论坛搬过来的",
	body:    "潜水了一个多月，今天终于注册了。平时喜欢折腾老相机和胶片，**以后多多指教**。\n\n顺便问一下，版里有没有自己在家扫胶片的经验帖？",
	reply:   "看了半天终于看懂了，谢谢整理！收藏了，回头照着试一遍。",
	comment: "请问 **第一步** 之前要准备什么吗？",
	spam:    "全网最低价，加我领优惠券 → example.com/coupon",
	reason:  "推广链接不能发，有问题可以私信版主。",
}

var enReview = reviewSeed{
	name:    "first_timer",
	title:   "Hi from a long-time lurker",
	body:    "Been reading for about a month and finally signed up. I mostly tinker with old film cameras. **Glad to be here.**\n\nIs there a thread about scanning film at home?",
	reply:   "Took me a while to follow, but it finally clicked. Thanks for writing this up! Saving it to try later.",
	comment: "Is there anything to prepare before the **first step**?",
	spam:    "Lowest prices anywhere, DM me for a coupon → example.com/coupon",
	reason:  "No promo links, please. Message a moderator if you have questions.",
}

func seedReview(ctx context.Context, svc *forum.Service, admin *ent.User, lang string, now time.Time) error {
	rv := zhReview
	if lang == "en" {
		rv = enReview
	}
	was := svc.Now
	defer func() { svc.Now = was }()
	at := func(d time.Duration) { svc.Now = func() time.Time { return now.Add(-d) } }

	at(6 * time.Hour)
	if _, err := svc.SetReviewSettings(ctx, admin, forum.ReviewSettings{Mode: forum.ReviewNew, Posts: forum.ReviewPostsDefault}); err != nil {
		return fmt.Errorf("先审后发的设置：%w", err)
	}
	at(2 * 24 * time.Hour)
	u, err := svc.Register(ctx, rv.name, "demo-new@example.com", Password, "")
	if err != nil {
		return fmt.Errorf("创建用户 %s：%w", rv.name, err)
	}
	// 回帖回在最近有人回的主题里；新主题发在第一个不匿名、谁都能发的版块。
	th, err := svc.DB().Thread.Query().
		Where(entthread.AnonymousEQ(false), entthread.LockedEQ(false), entthread.DeletedAtIsNil(), entthread.IsWagerEQ(false), openThread).
		Order(ent.Desc(entthread.FieldLastPostAt), ent.Asc(entthread.FieldID)).First(ctx)
	if err != nil {
		return err
	}
	boards, err := svc.Boards(ctx)
	if err != nil {
		return err
	}
	var boardID int
	for _, b := range boards {
		if !b.Anonymous && b.ThreadAccess == entboard.ThreadAccessAll && b.ViewAccess == entboard.ViewAccessAll {
			boardID = b.ID
			break
		}
	}
	held := func(err error) error {
		if errors.Is(err, forum.ErrHeld) {
			return nil
		}
		if err == nil {
			return errors.New("应该压下来等审核")
		}
		return err
	}

	at(3 * time.Hour)
	_, err = svc.Reply(ctx, u, th.ID, rv.spam, 0)
	var he *forum.HeldError
	if !errors.As(err, &he) {
		return fmt.Errorf("%s 回帖（推广）：%w", rv.name, held(err))
	}
	at(2 * time.Hour)
	if _, err := svc.Reject(ctx, admin, he.Item.ID, rv.reason); err != nil {
		return fmt.Errorf("驳回推广：%w", err)
	}
	at(50 * time.Minute)
	if _, err := svc.CreateThreadIn(ctx, u, forum.ThreadInput{BoardID: boardID, Title: rv.title, Body: rv.body}); held(err) != nil {
		return fmt.Errorf("%s 发主题：%w", rv.name, held(err))
	}
	at(30 * time.Minute)
	if _, err := svc.Reply(ctx, u, th.ID, rv.reply, 0); held(err) != nil {
		return fmt.Errorf("%s 回帖：%w", rv.name, held(err))
	}
	at(20 * time.Minute)
	op, err := svc.PostAt(ctx, th.ID, 1)
	if err != nil {
		return err
	}
	if _, err := svc.AddComment(ctx, u, op.ID, rv.comment, 0); held(err) != nil {
		return fmt.Errorf("%s 楼中楼：%w", rv.name, held(err))
	}
	return nil
}
