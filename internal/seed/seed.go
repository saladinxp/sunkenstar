// Package seed 写入演示数据，方便开发和截图。只在空库或测试库上用。
package seed

import (
	"context"
	"errors"
	"fmt"
	"time"

	"sunkenstar/internal/ent"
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
	for i, name := range users {
		// 注册时间放在第一次签到之前。
		svc.Now = func() time.Time { return now.AddDate(0, 0, -checkinDaysOf(i, len(users))-7-i) }
		u, err := svc.Register(ctx, name, fmt.Sprintf("demo%d@example.com", i+1), Password)
		if err != nil {
			return fmt.Errorf("创建用户 %s：%w", name, err)
		}
		accounts[name] = u
	}
	boards, err := svc.Boards(ctx)
	if err != nil {
		return err
	}
	boardID := map[string]int{}
	for _, b := range boards {
		boardID[b.Slug] = b.ID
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
		if t.poll != nil {
			in.Poll = &forum.PollInput{Question: t.poll.question, Options: t.poll.options, MaxChoices: t.poll.max, Days: t.poll.days, ShowResults: t.poll.show}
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
		th, err := svc.CreateThreadIn(ctx, accounts[t.who], in)
		if err != nil {
			return fmt.Errorf("发帖 %q：%w", t.title, err)
		}
		// 回复均匀分布在发帖之后、现在之前的这段时间里。
		span := now.Sub(start)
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
		for who, emojis := range t.reactions {
			for _, e := range emojis {
				svc.Now = at(span / 2)
				if _, err := svc.ToggleReaction(ctx, accounts[who], posts[0].ID, e); err != nil {
					return err
				}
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
		// 给回复也点一些表情，让页面看起来像真的有人在玩。
		for i, p := range posts[1:] {
			if i%3 == 0 {
				who := users[(i+1)%len(users)]
				if _, err := svc.ToggleReaction(ctx, accounts[who], p.ID, forum.ReactionKinds[i%len(forum.ReactionKinds)].Emoji); err != nil {
					return err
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
	svc.Now = realNow
	if err := tidyNightOwl(ctx, svc, accounts, lang); err != nil {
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
	_, err = svc.RecomputeHot(ctx)
	return err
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

var zhUsers = []string{"阿猫", "小狗子", "吃瓜群众", "夜猫子", "路人甲", "Mochi"}

var zhThreads = []thread{
	{
		board: "meta", who: "阿猫", hoursAgo: 96, pinned: true,
		title: "欢迎来到沉星，先来报个到吧",
		body:  "这里是**沉星**。\n\n名字的意思是：沉在海底的星星，蛰伏着，等哪天一鸣惊人。每个人都可能是那颗星。\n\n几条简单的规矩：\n\n1. 友善一点，吵架可以，别人身攻击\n2. 吃瓜请注明来源\n3. 盖楼欢迎，水贴适度\n\n回复报个到，说说你从哪儿来、平时喜欢玩什么。",
		replies: []reply{
			{"小狗子", "报到！温哥华，平时打打游戏。", 0},
			{"吃瓜群众", "报到，主要是来吃瓜的 🍉", 0},
			{"夜猫子", "凌晨三点报到，时差党。", 0},
			{"Mochi", "Hello from Tokyo. 中文还在学，请多指教！", 0},
			{"路人甲", "路过，顺手报个到。", 0},
			{"阿猫", "欢迎欢迎，@Mochi 中文已经很好了", 4},
		},
		reactions: map[string][]string{"小狗子": {"👍"}, "吃瓜群众": {"👍", "🔥"}, "夜猫子": {"👍"}, "Mochi": {"👍"}},
	},
	{
		board: "melon", who: "吃瓜群众", hoursAgo: 6,
		title: "隔壁小区的猫又把快递站占领了",
		body:  "今天去拿快递，发现货架最上层趴着三只猫，快递小哥说已经赶了一个星期了，赶不走。\n\n现在大家拿快递都要先跟猫打招呼。",
		replies: []reply{
			{"阿猫", "这是我亲戚。", 0},
			{"小狗子", "@阿猫 建议快递站改名叫猫站", 0},
			{"夜猫子", "有图吗？没图不信", 0},
			{"吃瓜群众", "图明天补，今天被猫凶了不敢拍", 4},
			{"路人甲", "猫：这里是我先来的", 0},
			{"Mochi", "日本也有猫站长，车站的那种，很有名", 0},
			{"小狗子", "那不就是招财猫上岗了", 0},
			{"夜猫子", "坐等后续", 0},
			{"阿猫", "猫只是在帮忙看守快递，不要误会", 0},
			{"路人甲", "快递员：工资得分一半给猫", 0},
			{"吃瓜群众", "更新：快递站给猫放了个纸箱，猫进去就不出来了", 0},
			{"Mochi", "纸箱是猫的终极弱点", 0},
		},
		comments: []comment{
			{2, "吃瓜群众", "你家亲戚有点多", 0},
			{2, "阿猫", "整条街都是", 1},
			{2, "夜猫子", "笑死，原来是家族企业", 0},
			{2, "小狗子", "那快递费是不是能打折", 2},
			{2, "路人甲", "建议给猫发工牌", 0},
			{12, "夜猫子", "坐等纸箱照片", 0},
			{12, "吃瓜群众", "@夜猫子 明天一起补", 6},
		},
		reactions: map[string][]string{"阿猫": {"😂", "🍉"}, "小狗子": {"😂"}, "夜猫子": {"🍉"}, "路人甲": {"🍉"}, "Mochi": {"😂", "🍉"}},
	},
	{
		board: "chat", who: "夜猫子", hoursAgo: 11,
		title: "番茄炒蛋到底先放番茄还是先放蛋？",
		body:  "和室友吵了一晚上，谁也说服不了谁。\n\n- 先炒蛋派：蛋嫩，最后再回锅\n- 先番茄派：汁多，蛋直接裹上汁\n\n求各位评评理。",
		replies: []reply{
			{"小狗子", "先蛋，没有讨论空间", 0},
			{"路人甲", "先番茄，汁才够", 0},
			{"阿猫", "我选择点外卖", 0},
			{"吃瓜群众", "加不加糖才是真正的战场", 0},
			{"Mochi", "日本的做法是……我们好像不太做这个菜", 0},
			{"小狗子", "加糖的出去", 4},
			{"夜猫子", "楼上冷静", 0},
			{"路人甲", "其实都可以，好吃就行（被两派一起骂）", 0},
		},
		reactions: map[string][]string{"小狗子": {"🔥"}, "路人甲": {"🔥"}, "吃瓜群众": {"🍉", "😂"}},
	},
	{
		board: "screen", who: "路人甲", hoursAgo: 28,
		title: "有没有那种看完会想很久的电影？求推荐",
		body:  "最近剧荒。想找那种看完不会马上忘、会在脑子里转好几天的。\n\n类型不限，别太吓人就行。",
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
		board: "games", who: "小狗子", hoursAgo: 2.5,
		title: "周末开黑缺一个辅助，有人吗",
		body:  "周六晚上 8 点（美西时间），三缺一，会玩辅助的来。不会也行，开心最重要。",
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
		board: "games", who: "夜猫子", hoursAgo: 0.2,
		title: "记录一下：连输十把之后终于赢了一把",
		body:  "没什么好说的，就是想发出来。",
	},
	{
		board: "screen", who: "Mochi", hoursAgo: 20,
		title: "Blender 的开源短片《大雄兔》，十几年了还是好看",
		body:  "Blender 基金会做的动画短片，从建模到渲染全用开源软件，素材也都公开了。\n\nhttps://www.youtube.com/watch?v=aqz-KE-bpKQ\n\n第一次看是在电脑城的演示机上，最近又翻出来看了一遍。十分钟，适合摸鱼。",
		replies: []reply{
			{"阿猫", "那只松鼠太欠揍了", 0},
			{"夜猫子", "当年拿来测显卡的片子", 0},
		},
		reactions: map[string][]string{"阿猫": {"👍"}, "夜猫子": {"👍"}},
	},
	{
		board: "screen", who: "阿猫", hoursAgo: 40,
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
		board: "games", who: "小狗子", hoursAgo: 4,
		title: "谁点数最小谁请奶茶",
		body:  "规矩很简单：每人回帖掷一次 1 到 100，点数最小的周五请全组喝奶茶。骰子是服务器掷的，编辑也改不了，别想赖。\n\n我先来：\n/roll",
		replies: []reply{
			{"夜猫子", "来了\n/roll", 0},
			{"吃瓜群众", "求求了别是我\n/roll", 0},
			{"路人甲", "路过也要掷吗？行吧\n/roll", 0},
			{"Mochi", "がんばれ自分\n/roll", 0},
			{"阿猫", "我不参加，顺便测一下跑团的先攻\n/roll 1d20+3", 0},
			{"小狗子", "天然 20？？这运气留着打 boss 啊，浪费在这儿", 6},
		},
		critReply: 5,
		reactions: map[string][]string{"夜猫子": {"😂"}, "吃瓜群众": {"😂"}},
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
}

var enUsers = []string{"mochi", "nightowl", "pixel", "juniper", "sam"}

// 夜猫子勋章看发帖时间，演示数据的时间跟着运行的时刻走，谁拿到说不准：写完以后只留给这个名字的人。
const (
	zhNightOwl = "夜猫子"
	enNightOwl = "nightowl"
)

var enThreads = []thread{
	{
		board: "meta", who: "mochi", hoursAgo: 96, pinned: true,
		title: "Welcome to SunkenStar, say hi",
		body:  "This is **SunkenStar**. Sunken, not lost: every hidden star gets its moment.\n\nA few ground rules:\n\n1. Be kind\n2. Cite your gossip\n3. Long threads welcome\n\nReply and tell us where you're from.",
		replies: []reply{
			{"nightowl", "Hi from Vancouver, 3am as usual.", 0},
			{"pixel", "Here for the games board.", 0},
			{"juniper", "Hello! Lurker turned poster. Thanks for the invite @mochi", 0},
		},
		reactions: map[string][]string{"nightowl": {"👍"}, "pixel": {"👍"}},
	},
	{
		board: "chat", who: "nightowl", hoursAgo: 5,
		title: "Pineapple on pizza: final answer?",
		body:  "Settle it once and for all.",
		replies: []reply{
			{"pixel", "Yes. Next question.", 0},
			{"sam", "Absolutely not.", 0},
			{"juniper", "Only with jalapeños.", 0},
			{"mochi", "I'm just here to watch.", 0},
		},
		comments: []comment{
			{3, "sam", "jalapeños make everything acceptable", 0},
			{3, "juniper", "exactly my point", 1},
		},
		reactions: map[string][]string{"mochi": {"🍉", "😂"}, "sam": {"🔥"}},
	},
	{
		board: "games", who: "pixel", hoursAgo: 0.3,
		title: "Finally won after ten losses in a row",
		body:  "That's it. That's the post.",
	},
	{
		board: "screen", who: "juniper", hoursAgo: 20,
		title: "Big Buck Bunny still holds up",
		body:  "The Blender Foundation's open movie, made entirely with open source tools.\n\nhttps://www.youtube.com/watch?v=aqz-KE-bpKQ\n\nTen minutes, perfect for a coffee break.",
		replies: []reply{
			{"nightowl", "That squirrel had it coming", 0},
		},
		reactions: map[string][]string{"nightowl": {"👍"}},
	}, {
		board: "games", who: "sam", hoursAgo: 7,
		title: "When should we do game night?",
		body:  "Thinking of a weekly session. Pick the slot that works for you.",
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
