package forum

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/checkin"
	"sunkenstar/internal/ent/diceroll"
	"sunkenstar/internal/ent/drawwinner"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/reaction"
	"sunkenstar/internal/ent/shoporder"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/ent/userbadge"
	"sunkenstar/internal/markdown"
)

// 勋章：做到某件事自动发一枚，发了就不收回。有哪些勋章写在代码里（Badges），表里只记谁拿到了哪一枚。
// 站长自己做、自己发的在 sitebadges.go。
// 在发帖、回帖、点回应、签到、抽楼、注册的同一个事务里发，没拿到的人看得到条件；
// 几枚"隐藏勋章"没拿到之前连名字都不显示。新拿到的勋章算进铃铛上的数字，打开通知页算看过。

// BadgeTier 是勋章的成色：铜、银、金，越往后越难拿。楼层头部只显示银和金。
type BadgeTier int

const (
	TierBronze BadgeTier = iota
	TierSilver
	TierGold
)

func (t BadgeTier) String() string {
	switch t {
	case TierGold:
		return "gold"
	case TierSilver:
		return "silver"
	}
	return "bronze"
}

// 勋章的分组，个人主页勋章墙按这个分块。
const (
	BadgeGroupCommunity = "community"
	BadgeGroupFloors    = "floors"
	BadgeGroupCheckin   = "checkin"
	BadgeGroupFun       = "fun"
)

// BadgeGroups 是分组的显示顺序。本站的只在做了勋章以后才有。
var BadgeGroups = []string{BadgeGroupSite, BadgeGroupCommunity, BadgeGroupFloors, BadgeGroupCheckin, BadgeGroupFun}

// 勋章的代号（存在 user_badges.badge 里，改了老数据就对不上了）。
const (
	BadgePioneer     = "pioneer"      // 元老：站点的前 PioneerCount 个账号
	BadgeFirstThread = "first_thread" // 开荒：发了第一个主题
	BadgeChatterbox  = "chatterbox"   // 话痨：回帖满 ChatterboxReplies 条
	BadgePopular     = "popular"      // 人缘好：收到别人的回应满 PopularReactions 个
	BadgeHotMaker    = "hot_maker"    // 热帖制造机：自己的主题回复满 HotMakerReplies 条
	BadgeSofa        = "sofa"         // 沙发：在别人的主题里抢到 2 楼
	BadgeRoundFloor  = "round_floor"  // 整百楼：正好盖到第 100、200……楼
	BadgeStreak7     = "streak_7"     // 一周全勤：连续签到 7 天
	BadgeStreak30    = "streak_30"    // 月度全勤：连续签到 30 天
	BadgeStreak100   = "streak_100"   // 百日不辍：连续签到 100 天
	BadgePollster    = "pollster"     // 民意调查员：发了投票帖
	BadgeLucky       = "lucky"        // 欧皇：被抽楼抽中
	BadgeCrit        = "crit"         // 大成功：20 面以上的骰子全掷出最大点
	BadgeFumble      = "fumble"       // 大失败：20 面以上的骰子全掷出 1
	BadgeNightOwl    = "night_owl"    // 夜猫子：站点时间凌晨 2 点到 5 点发帖
	BadgeSalvaged    = "salvaged"     // 重见天日：沉下去的主题被"今日沉星"捞起来
	BadgeFeatured    = "featured"     // 妙笔：主题被别人加入了精华
)

// 拿勋章的门槛。
const (
	PioneerCount      = 100
	ChatterboxReplies = 100
	PopularReactions  = 100
	HotMakerReplies   = 100
	CritMinSides      = 20
)

// Badge 是一枚勋章的定义。名字和条件的文案在 i18n 里：badge.<Key>.name / badge.<Key>.desc。
type Badge struct {
	Key   string
	Group string
	Tier  BadgeTier
	// Secret 表示隐藏勋章：没拿到的人看不到名字和条件。
	Secret bool
	// Goal 是要攒够的数量（回帖数、回应数、连续签到天数……），0 表示做到一次就行。勋章墙上用来显示进度。
	Goal int

	// 下面几项只有本站的勋章（sitebadges.go）有。
	Site        int    // site_badges 的 ID
	Name, About string // 站长写的名字和怎么拿
	Glyph       string // 章面中间的图案，BadgeGlyphs 里的一个
	Image       string // 自己传的图，有它时整枚就是这张图
}

// Badges 是全部勋章，按勋章墙上的顺序排。
var Badges = []Badge{
	{Key: BadgePioneer, Group: BadgeGroupCommunity, Tier: TierGold},
	{Key: BadgeFirstThread, Group: BadgeGroupCommunity, Tier: TierBronze},
	{Key: BadgeChatterbox, Group: BadgeGroupCommunity, Tier: TierSilver, Goal: ChatterboxReplies},
	{Key: BadgePopular, Group: BadgeGroupCommunity, Tier: TierSilver, Goal: PopularReactions},
	{Key: BadgeHotMaker, Group: BadgeGroupCommunity, Tier: TierGold, Goal: HotMakerReplies},
	{Key: BadgeSalvaged, Group: BadgeGroupCommunity, Tier: TierSilver},
	{Key: BadgeFeatured, Group: BadgeGroupCommunity, Tier: TierGold},
	{Key: BadgeSofa, Group: BadgeGroupFloors, Tier: TierBronze},
	{Key: BadgeRoundFloor, Group: BadgeGroupFloors, Tier: TierSilver},
	{Key: BadgeStreak7, Group: BadgeGroupCheckin, Tier: TierBronze, Goal: 7},
	{Key: BadgeStreak30, Group: BadgeGroupCheckin, Tier: TierSilver, Goal: 30},
	{Key: BadgeStreak100, Group: BadgeGroupCheckin, Tier: TierGold, Goal: 100},
	{Key: BadgePollster, Group: BadgeGroupFun, Tier: TierBronze},
	{Key: BadgeLucky, Group: BadgeGroupFun, Tier: TierSilver},
	{Key: BadgeCrit, Group: BadgeGroupFun, Tier: TierGold, Secret: true},
	{Key: BadgeFumble, Group: BadgeGroupFun, Tier: TierSilver, Secret: true},
	{Key: BadgeNightOwl, Group: BadgeGroupFun, Tier: TierBronze, Secret: true},
}

var badgeIndex = func() map[string]int {
	m := make(map[string]int, len(Badges))
	for i, b := range Badges {
		m[b.Key] = i
	}
	return m
}()

// BadgeOf 按代号找勋章。代码里已经删掉的勋章返回 false。
func BadgeOf(key string) (Badge, bool) {
	i, ok := badgeIndex[key]
	if !ok {
		return Badge{}, false
	}
	return Badges[i], true
}

// streakBadges 是连续签到的勋章，从低到高。
var streakBadges = []struct {
	key  string
	days int
}{{BadgeStreak7, 7}, {BadgeStreak30, 30}, {BadgeStreak100, 100}}

// EarnedBadge 是一个人拿到的一枚勋章。
type EarnedBadge struct {
	Badge
	At   time.Time
	Seen bool
	// ThreadID 和 Floor 是在哪层楼拿到的，链接用；和楼层无关、或者那层楼已经删了时为 0。
	ThreadID, Floor int
}

// hasBadge 表示 userID 已经有这枚勋章。
func hasBadge(ctx context.Context, tx *ent.Tx, userID int, key string) (bool, error) {
	return tx.UserBadge.Query().Where(userbadge.UserID(userID), userbadge.Badge(key)).Exist(ctx)
}

// award 在事务里给 userID 发一枚勋章，已经有了就什么也不做。postID 是在哪层楼拿到的，没有填 0。
// 新发的勋章没看过，算进铃铛：提交以后让他的页面刷新铃铛。
func (s *Service) award(ctx context.Context, tx *ent.Tx, userID int, key string, postID int, now time.Time) error {
	if has, err := hasBadge(ctx, tx, userID, key); err != nil || has {
		return err
	}
	// 注销了的人留下的楼层还会有人回、有人点赞，不再给他发。
	if gone, err := deletedUsers(ctx, tx, userID); err != nil || gone[userID] {
		return err
	}
	c := tx.UserBadge.Create().SetUserID(userID).SetBadge(key).SetCreatedAt(now)
	if postID > 0 {
		c.SetPostID(postID)
	}
	// 两个请求同时发同一枚时唯一索引兜底；Ignore 在 PostgreSQL 上不会让整个事务失败。
	if err := c.OnConflictColumns(userbadge.FieldUserID, userbadge.FieldBadge).Ignore().Exec(ctx); err != nil {
		return err
	}
	s.emit(tx, Event{Kind: EventBadge, Users: []int{userID}})
	return nil
}

// postBadges 在发帖、回帖的事务里看看能拿哪些勋章。t 是更新过回复数的主题，p 是刚发的楼层。
func (s *Service) postBadges(ctx context.Context, tx *ent.Tx, t *ent.Thread, p *ent.Post, rolls []markdown.Roll, now time.Time) error {
	uid := p.AuthorID
	// 匿名主题里不发和某一层楼挂钩的勋章：勋章墙上写着哪天拿到的，沙发、整百楼、大成功这些一对日期就知道是哪层楼，
	// 匿名就白匿了。回帖数照算（话痨不挂在楼层上）。
	anon := t.Anonymous
	var give []string
	if anon {
		// 什么都不发
	} else if p.Floor == 1 {
		give = append(give, BadgeFirstThread)
		if t.IsPoll {
			give = append(give, BadgePollster)
		}
	} else {
		if p.Floor == 2 && t.AuthorID != uid {
			give = append(give, BadgeSofa)
		}
		if p.Floor%100 == 0 {
			give = append(give, BadgeRoundFloor)
		}
	}
	for _, r := range rolls {
		if anon || r.Dice.Sides < CritMinSides || len(r.Faces) == 0 {
			continue
		}
		if all(r.Faces, r.Dice.Sides) {
			give = append(give, BadgeCrit)
		}
		if all(r.Faces, 1) {
			give = append(give, BadgeFumble)
		}
	}
	if h := now.In(s.loc()).Hour(); h >= 2 && h < 5 && !anon {
		give = append(give, BadgeNightOwl)
	}
	for _, key := range give {
		if err := s.award(ctx, tx, uid, key, p.ID, now); err != nil {
			return err
		}
	}
	if p.Floor == 1 {
		return nil
	}

	// 话痨：数一下没删的回帖（已经有了就不数）。
	if has, err := hasBadge(ctx, tx, uid, BadgeChatterbox); err != nil {
		return err
	} else if !has {
		n, err := tx.Post.Query().Where(post.AuthorID(uid), post.FloorGT(1), post.DeletedAtIsNil()).Count(ctx)
		if err != nil {
			return err
		}
		if n >= ChatterboxReplies {
			link := p.ID
			if anon {
				link = 0
			}
			if err := s.award(ctx, tx, uid, BadgeChatterbox, link, now); err != nil {
				return err
			}
		}
	}
	// 热帖制造机发给楼主，挂在 1 楼上。
	if t.ReplyCount >= HotMakerReplies && !anon {
		if has, err := hasBadge(ctx, tx, t.AuthorID, BadgeHotMaker); err != nil || has {
			return err
		}
		first, err := tx.Post.Query().Where(post.ThreadID(t.ID), post.Floor(1)).OnlyID(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		return s.award(ctx, tx, t.AuthorID, BadgeHotMaker, first, now)
	}
	return nil
}

func all(xs []int, v int) bool {
	for _, x := range xs {
		if x != v {
			return false
		}
	}
	return true
}

// reactionBadges 在点回应的事务里看看楼层作者能不能拿"人缘好"：只算别人点的、没删的楼层上的回应。
func (s *Service) reactionBadges(ctx context.Context, tx *ent.Tx, p *ent.Post, from int) error {
	aid := p.AuthorID
	if aid == from {
		return nil
	}
	if has, err := hasBadge(ctx, tx, aid, BadgePopular); err != nil || has {
		return err
	}
	n, err := tx.Reaction.Query().
		Where(reaction.UserIDNEQ(aid), reaction.HasPostWith(post.AuthorID(aid), post.DeletedAtIsNil())).
		Count(ctx)
	if err != nil || n < PopularReactions {
		return err
	}
	return s.award(ctx, tx, aid, BadgePopular, p.ID, s.Now())
}

// checkinBadges 在签到的事务里按连续天数发勋章。
func (s *Service) checkinBadges(ctx context.Context, tx *ent.Tx, userID, streak int, now time.Time) error {
	for _, b := range streakBadges {
		if streak < b.days {
			break
		}
		if err := s.award(ctx, tx, userID, b.key, 0, now); err != nil {
			return err
		}
	}
	return nil
}

// UserBadges 返回 userID 拿到的勋章，按勋章墙的顺序。
func (s *Service) UserBadges(ctx context.Context, userID int) ([]EarnedBadge, error) {
	rows, err := s.db.UserBadge.Query().Where(userbadge.UserID(userID)).All(ctx)
	if err != nil {
		return nil, err
	}
	var postIDs []int
	for _, r := range rows {
		if r.PostID != nil {
			postIDs = append(postIDs, *r.PostID)
		}
	}
	where := map[int]*ent.Post{}
	if len(postIDs) > 0 {
		hidden, err := s.hiddenFrom(ctx, 0)
		if err != nil {
			return nil, err
		}
		ps, err := s.db.Post.Query().
			// 匿名主题里的楼层不给链接（比如"人缘好"正好在匿名楼层上凑满）：勋章墙上链过去就知道那层是谁的了。
			// 勋章墙谁都能看，所以不是谁都能看的版块里的也不给。
			Where(post.IDIn(postIDs...), post.DeletedAtIsNil(), post.HasThreadWith(append(outside(hidden), thread.DeletedAtIsNil(), thread.Anonymous(false))...)).
			Select(post.FieldThreadID, post.FieldFloor).
			All(ctx)
		if err != nil {
			return nil, err
		}
		for _, p := range ps {
			where[p.ID] = p
		}
	}
	find, err := s.badgeFinder(ctx, rows)
	if err != nil {
		return nil, err
	}
	out := make([]EarnedBadge, 0, len(rows))
	for _, r := range rows {
		b, ok := find(r.Badge)
		if !ok {
			continue
		}
		e := EarnedBadge{Badge: b, At: r.CreatedAt, Seen: r.SeenAt != nil}
		if r.PostID != nil {
			if p := where[*r.PostID]; p != nil {
				e.ThreadID, e.Floor = p.ThreadID, p.Floor
			}
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool { return badgeRank(out[i].Badge) < badgeRank(out[j].Badge) })
	return out, nil
}

// BadgeIcons 返回这些人在楼层头部显示的勋章：只要银和金，金的在前，每人最多 limit 枚。
func (s *Service) BadgeIcons(ctx context.Context, userIDs []int, limit int) (map[int][]Badge, error) {
	out := map[int][]Badge{}
	if len(userIDs) == 0 || limit <= 0 {
		return out, nil
	}
	ids := slices.Clone(userIDs)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	rows, err := s.db.UserBadge.Query().
		Where(userbadge.UserIDIn(ids...)).
		Select(userbadge.FieldUserID, userbadge.FieldBadge).
		All(ctx)
	if err != nil {
		return nil, err
	}
	find, err := s.badgeFinder(ctx, rows)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if b, ok := find(r.Badge); ok && b.Tier >= TierSilver {
			out[r.UserID] = append(out[r.UserID], b)
		}
	}
	for id, bs := range out {
		sort.Slice(bs, func(i, j int) bool {
			if bs[i].Tier != bs[j].Tier {
				return bs[i].Tier > bs[j].Tier
			}
			return badgeRank(bs[i]) < badgeRank(bs[j])
		})
		if len(bs) > limit {
			out[id] = bs[:limit]
		}
	}
	return out, nil
}

// BadgeHolders 统计每枚勋章有几个人拿到了（勋章墙上显示）。
func (s *Service) BadgeHolders(ctx context.Context) (map[string]int, error) {
	var rows []struct {
		Badge string `json:"badge"`
		Count int    `json:"count"`
	}
	if err := s.db.UserBadge.Query().GroupBy(userbadge.FieldBadge).Aggregate(ent.Count()).Scan(ctx, &rows); err != nil {
		return nil, err
	}
	out := make(map[string]int, len(rows))
	for _, r := range rows {
		out[r.Badge] = r.Count
	}
	return out, nil
}

// BadgeProgress 是 userID 离那些要攒数量的勋章还差多少：键是勋章代号，值是现在攒到的数。
// 连续签到算的是最长的一次。
//
// viewer 是在看的人（游客是 0）。看自己的是真的进度；看别人的不算匿名主题里的，也不算他看不到的版块里的：
// 不然匿名主题里多一层楼、这里就多一个，对一下就知道是谁发的。
func (s *Service) BadgeProgress(ctx context.Context, userID, viewer int) (map[string]int, error) {
	out := map[string]int{}
	threads := []predicate.Thread{thread.DeletedAtIsNil()}
	mine := []predicate.Post{post.AuthorID(userID), post.DeletedAtIsNil()}
	if viewer != userID {
		var err error
		if threads, err = s.profileThreads(ctx, userID, viewer); err != nil {
			return nil, err
		}
		mine = append(mine, post.HasThreadWith(threads...))
	}
	replies, err := s.db.Post.Query().Where(append(mine, post.FloorGT(1))...).Count(ctx)
	if err != nil {
		return nil, err
	}
	out[BadgeChatterbox] = replies
	got, err := s.db.Reaction.Query().
		Where(reaction.UserIDNEQ(userID), reaction.HasPostWith(mine...)).
		Count(ctx)
	if err != nil {
		return nil, err
	}
	out[BadgePopular] = got
	// 没有行时 MAX 是 NULL，扫进指针里当作 0。
	var hot, best []struct {
		Max *int `json:"max"`
	}
	if err := s.db.Thread.Query().
		Where(append(threads, thread.AuthorID(userID))...).
		Aggregate(ent.Max(thread.FieldReplyCount)).Scan(ctx, &hot); err != nil {
		return nil, err
	}
	if len(hot) > 0 && hot[0].Max != nil {
		out[BadgeHotMaker] = *hot[0].Max
	}
	if err := s.db.Checkin.Query().Where(checkin.UserID(userID)).
		Aggregate(ent.Max(checkin.FieldStreak)).Scan(ctx, &best); err != nil {
		return nil, err
	}
	for _, b := range streakBadges {
		if len(best) > 0 && best[0].Max != nil {
			out[b.key] = *best[0].Max
		} else {
			out[b.key] = 0
		}
	}
	return out, nil
}

// UnseenBadges 是 userID 有几枚新勋章没看过（算进铃铛）。
func (s *Service) UnseenBadges(ctx context.Context, userID int) (int, error) {
	return s.db.UserBadge.Query().Where(userbadge.UserID(userID), userbadge.SeenAtIsNil()).Count(ctx)
}

// BellCount 是铃铛上的数字：未读通知，加上没看过的新勋章、应用和站长发来的、商城处理好的和会员的提醒。
func (s *Service) BellCount(ctx context.Context, userID int) (int, error) {
	n, err := s.UnreadCount(ctx, userID)
	if err != nil {
		return 0, err
	}
	b, err := s.UnseenBadges(ctx, userID)
	if err != nil {
		return 0, err
	}
	a, err := s.UnreadAppNotes(ctx, userID)
	if err != nil {
		return 0, err
	}
	o, err := s.db.ShopOrder.Query().Where(shoporder.UserID(userID), shoporder.Unseen(true)).Count(ctx)
	if err != nil {
		return 0, err
	}
	m, err := s.UnreadSiteNotes(ctx, userID)
	if err != nil {
		return 0, err
	}
	v, err := s.db.User.Query().Where(user.ID(userID), user.VipNoteNEQ("")).Count(ctx)
	return n + b + a + o + m + v, err
}

// RecentBadges 是通知页顶上的"新勋章"：没看过的，加上最近 BadgeRecent 里拿到的，最新的在前，最多 limit 枚。
func (s *Service) RecentBadges(ctx context.Context, userID, limit int) ([]EarnedBadge, error) {
	all, err := s.UserBadges(ctx, userID)
	if err != nil {
		return nil, err
	}
	since := s.Now().Add(-BadgeRecent)
	var out []EarnedBadge
	for _, b := range all {
		if !b.Seen || b.At.After(since) {
			out = append(out, b)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// BadgeRecent 是通知页顶上的新勋章留多久。
const BadgeRecent = 7 * 24 * time.Hour

// MarkBadgesSeen 把 userID 的新勋章都标成看过了，返回标了几枚。
func (s *Service) MarkBadgesSeen(ctx context.Context, userID int) (int, error) {
	fresh := userbadge.And(userbadge.UserID(userID), userbadge.SeenAtIsNil())
	// 每次打开通知页都会来，没有新勋章时不用开事务。
	if any, err := s.db.UserBadge.Query().Where(fresh).Exist(ctx); err != nil || !any {
		return 0, err
	}
	n := 0
	err := s.tx(ctx, func(tx *ent.Tx) (err error) {
		n, err = tx.UserBadge.Update().Where(fresh).SetSeenAt(s.Now()).Save(ctx)
		return err
	})
	return n, err
}

// settingBadgeBackfill 记着给老数据补发勋章做过了（值是做的时间），见 BackfillBadges。
const settingBadgeBackfill = "badge_backfill"

// BackfillBadges 在升级到有勋章的版本后第一次启动时，按以前的帖子、签到、抽楼和骰子把该有的勋章补发上
// （夜猫子不补：以前的发帖时间按哪个时区算说不清）。补发的勋章算没看过，大家打开通知页能看到。
// 做完记一个设置项，以后不再做。返回补发了几枚。
func (s *Service) BackfillBadges(ctx context.Context) (int, error) {
	done, err := s.setting(ctx, settingBadgeBackfill)
	if err != nil || done != "" {
		return 0, err
	}
	now := s.Now()
	type grant struct {
		uid    int
		key    string
		postID int
		at     time.Time
	}
	var gs []grant
	seen := map[string]bool{}
	give := func(uid int, key string, postID int, at time.Time) {
		k := strconv.Itoa(uid) + " " + key
		if seen[k] {
			return
		}
		seen[k] = true
		gs = append(gs, grant{uid, key, postID, at})
	}
	// 匿名主题里的楼层不补（和发帖时一样，见 postBadges）。
	live := post.And(post.DeletedAtIsNil(), post.HasThreadWith(thread.DeletedAtIsNil(), thread.Anonymous(false)))

	// 元老
	us, err := s.db.User.Query().Where(user.Bot(false)).Order(user.ByID()).Limit(PioneerCount).Select(user.FieldCreatedAt).All(ctx)
	if err != nil {
		return 0, err
	}
	for _, u := range us {
		give(u.ID, BadgePioneer, 0, u.CreatedAt)
	}

	// 开荒、民意调查员（按 id 从早到晚，每人拿最早的那次），顺便记下每个主题的 1 楼给热帖制造机、妙笔用。
	firsts, err := s.db.Post.Query().Where(live, post.Floor(1)).Order(post.ByID()).
		Select(post.FieldThreadID, post.FieldAuthorID, post.FieldCreatedAt).
		WithThread(func(q *ent.ThreadQuery) {
			q.Select(thread.FieldIsPoll, thread.FieldReplyCount, thread.FieldFeaturedAt, thread.FieldFeaturedBy)
		}).
		All(ctx)
	if err != nil {
		return 0, err
	}
	for _, p := range firsts {
		give(p.AuthorID, BadgeFirstThread, p.ID, p.CreatedAt)
		if t := p.Edges.Thread; t != nil {
			if t.IsPoll {
				give(p.AuthorID, BadgePollster, p.ID, p.CreatedAt)
			}
			if t.ReplyCount >= HotMakerReplies {
				give(p.AuthorID, BadgeHotMaker, p.ID, now)
			}
			// 从别的论坛导进来的精华帖不知道是谁加的（featured_by 为空），也算。
			if t.FeaturedAt != nil && (t.FeaturedBy == nil || *t.FeaturedBy != p.AuthorID) {
				give(p.AuthorID, BadgeFeatured, p.ID, *t.FeaturedAt)
			}
		}
	}

	// 沙发
	sofas, err := s.db.Post.Query().Where(live, post.Floor(2)).Order(post.ByID()).
		Select(post.FieldThreadID, post.FieldAuthorID, post.FieldCreatedAt).
		WithThread(func(q *ent.ThreadQuery) { q.Select(thread.FieldAuthorID) }).
		All(ctx)
	if err != nil {
		return 0, err
	}
	for _, p := range sofas {
		if t := p.Edges.Thread; t != nil && t.AuthorID != p.AuthorID {
			give(p.AuthorID, BadgeSofa, p.ID, p.CreatedAt)
		}
	}

	// 整百楼
	rounds, err := s.db.Post.Query().Where(live, post.FloorGTE(100)).Order(post.ByID()).
		Select(post.FieldAuthorID, post.FieldFloor, post.FieldCreatedAt).All(ctx)
	if err != nil {
		return 0, err
	}
	for _, p := range rounds {
		if p.Floor%100 == 0 {
			give(p.AuthorID, BadgeRoundFloor, p.ID, p.CreatedAt)
		}
	}

	// 话痨
	var counts []struct {
		AuthorID int `json:"author_id"`
		Count    int `json:"count"`
	}
	if err := s.db.Post.Query().Where(post.DeletedAtIsNil(), post.FloorGT(1)).
		GroupBy(post.FieldAuthorID).Aggregate(ent.Count()).Scan(ctx, &counts); err != nil {
		return 0, err
	}
	for _, c := range counts {
		if c.Count >= ChatterboxReplies {
			give(c.AuthorID, BadgeChatterbox, 0, now)
		}
	}

	// 人缘好：先找出有回应的楼层是谁的，再一条条数别人点的回应。
	reacted, err := s.db.Post.Query().Where(post.DeletedAtIsNil(), post.HasReactions()).Select(post.FieldAuthorID).All(ctx)
	if err != nil {
		return 0, err
	}
	authorOf := make(map[int]int, len(reacted))
	for _, p := range reacted {
		authorOf[p.ID] = p.AuthorID
	}
	rs, err := s.db.Reaction.Query().Select(reaction.FieldPostID, reaction.FieldUserID).All(ctx)
	if err != nil {
		return 0, err
	}
	got := map[int]int{}
	for _, r := range rs {
		if aid, ok := authorOf[r.PostID]; ok && aid != r.UserID {
			got[aid]++
		}
	}
	for aid, n := range got {
		if n >= PopularReactions {
			give(aid, BadgePopular, 0, now)
		}
	}

	// 连续签到
	var streaks []struct {
		UserID int `json:"user_id"`
		Max    int `json:"max"`
	}
	if err := s.db.Checkin.Query().GroupBy(checkin.FieldUserID).Aggregate(ent.Max(checkin.FieldStreak)).Scan(ctx, &streaks); err != nil {
		return 0, err
	}
	for _, r := range streaks {
		for _, b := range streakBadges {
			if r.Max >= b.days {
				give(r.UserID, b.key, 0, now)
			}
		}
	}

	// 欧皇
	wins, err := s.db.DrawWinner.Query().Where(drawwinner.HasPostWith(post.HasThreadWith(thread.Anonymous(false)))).Order(drawwinner.ByID()).
		Select(drawwinner.FieldUserID, drawwinner.FieldPostID).All(ctx)
	if err != nil {
		return 0, err
	}
	for _, w := range wins {
		give(w.UserID, BadgeLucky, w.PostID, now)
	}

	// 大成功、大失败
	rolled, err := s.db.Post.Query().Where(post.DeletedAtIsNil(), post.HasDiceRolls(), post.HasThreadWith(thread.Anonymous(false))).
		Select(post.FieldAuthorID, post.FieldCreatedAt).All(ctx)
	if err != nil {
		return 0, err
	}
	rollPost := make(map[int]*ent.Post, len(rolled))
	for _, p := range rolled {
		rollPost[p.ID] = p
	}
	drs, err := s.db.DiceRoll.Query().Order(diceroll.ByID()).
		Select(diceroll.FieldPostID, diceroll.FieldExpr, diceroll.FieldFaces).All(ctx)
	if err != nil {
		return 0, err
	}
	for _, r := range drs {
		p := rollPost[r.PostID]
		d, ok := markdown.ParseDice(r.Expr)
		if p == nil || !ok || d.Sides < CritMinSides {
			continue
		}
		faces := parseFaces(r.Faces)
		if len(faces) == 0 {
			continue
		}
		if all(faces, d.Sides) {
			give(p.AuthorID, BadgeCrit, p.ID, p.CreatedAt)
		}
		if all(faces, 1) {
			give(p.AuthorID, BadgeFumble, p.ID, p.CreatedAt)
		}
	}

	n := 0
	err = s.tx(ctx, func(tx *ent.Tx) error {
		rows, err := tx.UserBadge.Query().Select(userbadge.FieldUserID, userbadge.FieldBadge).All(ctx)
		if err != nil {
			return err
		}
		have := make(map[string]bool, len(rows))
		for _, h := range rows {
			have[strconv.Itoa(h.UserID)+" "+h.Badge] = true
		}
		var bulk []*ent.UserBadgeCreate
		flush := func() error {
			if len(bulk) == 0 {
				return nil
			}
			err := tx.UserBadge.CreateBulk(bulk...).
				OnConflictColumns(userbadge.FieldUserID, userbadge.FieldBadge).Ignore().Exec(ctx)
			bulk = bulk[:0]
			return err
		}
		for _, g := range gs {
			if have[strconv.Itoa(g.uid)+" "+g.key] {
				continue
			}
			c := tx.UserBadge.Create().SetUserID(g.uid).SetBadge(g.key).SetCreatedAt(g.at)
			if g.postID > 0 {
				c.SetPostID(g.postID)
			}
			bulk = append(bulk, c)
			n++
			if len(bulk) == 200 {
				if err := flush(); err != nil {
					return err
				}
			}
		}
		if err := flush(); err != nil {
			return err
		}
		at, _ := json.Marshal(now.Format(time.RFC3339)) // 设置的值都是 JSON
		return s.putSetting(ctx, tx, settingBadgeBackfill, string(at))
	})
	return n, err
}

// parseFaces 把 dice_rolls.faces（空格隔开的点数）拆成数字，有坏的返回 nil。
func parseFaces(s string) []int {
	fs := strings.Fields(s)
	out := make([]int, 0, len(fs))
	for _, f := range fs {
		n, err := strconv.Atoi(f)
		if err != nil {
			return nil
		}
		out = append(out, n)
	}
	return out
}
