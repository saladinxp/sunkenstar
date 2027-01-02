package forum

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/comment"
	"sunkenstar/internal/ent/conversation"
	"sunkenstar/internal/ent/footprint"
	"sunkenstar/internal/ent/message"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/samecheck"
	"sunkenstar/internal/ent/samepair"
	"sunkenstar/internal/ent/setting"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
)

// 是不是同一个人：有人用两个号一唱一和骗人（自己给自己作保；一个号低价卖、另一个号高价收，等人买了再说"收到了"），
// 所以记下每个号在哪个浏览器、哪个网络上登录过，拿来比两个号像不像一个人。
//
// 记什么：登录时、翻页时（十分钟最多一次）写一行 footprints：浏览器编号的哈希（编号是随机的，放在那个浏览器的 Cookie 里）、
// 网络地址带密钥的哈希、哪一天。看不出是哪里、什么设备，只能比一不一样。留 SameDays 天。网站看不到网卡地址，
// 换一部手机、清掉 Cookie 就对不上了，所以"没看出来"不等于不是。
//
// 怎么看：
//   - 很像：同一个浏览器上登录过这两个号。一个浏览器上登录过的号太多（超过 SharedMax 个）的是公用电脑，不算；
//   - 有点像：最近 NetDays 天里有 NetSame 天以上用的是同一个网络，而那个网络上只有几个人（不超过 NetMax 个）。
//     宿舍、公司、手机流量也会这样，所以只能算有点像，也不会自动提醒；
//   - 版主看过的（same_pairs）照版主说的：是，或者不是。
//
// 谁能查：版主查普通成员，看得到凭什么说像（见 SameEvidence）。普通用户只看得到像不像，一天查 SameChecks 次，
// 而且只能查有来往的：两个人在同一个帖子里说过话，或者两个人都和自己有来往（给自己发过私信，或者在交易版块里说过话）；
// 不能查自己、版主和机器人。
// 匿名主题里说的话一律不算，不会把匿名的人查出来。
//
// 站长能只关掉普通用户查，也能整个关掉：不记、不查，记下的也删掉。

const (
	sameKey       = "same_people"
	sameSecretKey = "same_secret"

	// SameDays 是记下的留多少天，NetDays 是比网络时往回看多少天。
	SameDays = 90
	NetDays  = 30
	// NetSame 是几天用同一个网络才算有点像，NetMax 是那个网络上最多几个号，SharedMax 是一个浏览器上最多几个号。
	NetSame   = 3
	NetMax    = 5
	SharedMax = 10
	// SameChecks 是普通用户一天能查几次。同一样东西一天里再查不另外算。
	SameChecks = 10

	// footScan 是一个人最多往回看多少行，footChunk 是一次查几个浏览器、几个网络。
	footScan  = 5000
	footChunk = 200
)

var (
	// ErrSameOff 表示站长关掉了，或者没开给普通用户。
	ErrSameOff = errors.New("forum: same-person checks are off")
	// ErrSameLimit 表示今天查满了。
	ErrSameLimit = errors.New("forum: no same-person checks left today")
)

// SameSet 是后台的设置。
type SameSet struct {
	On    bool `json:"on"`    // 记不记、能不能查
	Users bool `json:"users"` // 普通用户能不能查，交易版块里要不要自动提醒
}

// SameDefault 是没设置过时用的：都开着。
var SameDefault = SameSet{On: true, Users: true}

// SameSet 返回现在的设置。整个关掉时 Users 也是关着的。
func (s *Service) SameSet(ctx context.Context) (SameSet, error) {
	raw, err := s.setting(ctx, sameKey)
	if err != nil {
		return SameSet{}, err
	}
	set := SameDefault
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &set); err != nil {
			return SameSet{}, err
		}
	}
	set.Users = set.Users && set.On
	return set, nil
}

// SetSameSet 保存设置（管理员）。整个关掉时把记下的都删掉，版主下过的结论留着。
func (s *Service) SetSameSet(ctx context.Context, actor *ent.User, set SameSet) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	set.Users = set.Users && set.On
	value := ""
	if set != SameDefault {
		b, err := json.Marshal(set)
		if err != nil {
			return err
		}
		value = string(b)
	}
	old, err := s.SameSet(ctx)
	if err != nil {
		return err
	}
	if err := s.saveSettings(ctx, actor, "same", SetDiff("same", old, set), sameKey, value); err != nil || set.On {
		return err
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		if _, err := tx.SameCheck.Delete().Exec(ctx); err != nil { // 谁查过谁
			return err
		}
		_, err := tx.Footprint.Delete().Exec(ctx)
		return err
	})
}

// sameSecret 是算网络地址哈希用的密钥，第一次用到时生成。换了的话以前记下的就对不上了。
func (s *Service) sameSecret(ctx context.Context) (string, error) {
	key, err := s.setting(ctx, sameSecretKey)
	if err != nil || key != "" {
		return key, err
	}
	if err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockSettings(ctx, tx, sameSecretKey); err != nil {
			return err
		}
		row, err := tx.Setting.Query().Where(setting.Key(sameSecretKey)).Only(ctx)
		if err == nil && row.Value != "" {
			key = row.Value // 刚好别处生成好了
			return nil
		}
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return err
		}
		key = hex.EncodeToString(b)
		return s.putSetting(ctx, tx, sameSecretKey, key)
	}); err != nil {
		return "", err
	}
	s.forgetSetting(sameSecretKey)
	return key, nil
}

// netOf 把网络地址整理成比的时候用的样子：IPv6 只看前 64 位（后面的一台设备自己常换）。
// 内网、本机的地址返回空的：多半是反代没设好，全站的人看起来都是它。
func netOf(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ""
	}
	a = a.Unmap().WithZone("")
	if !a.IsGlobalUnicast() || a.IsPrivate() {
		return ""
	}
	if a.Is6() {
		p, err := a.Prefix(64)
		if err != nil {
			return ""
		}
		return p.String()
	}
	return a.String()
}

func shortHash(b []byte) string { return hex.EncodeToString(b)[:32] }

// Step 记下 userID 现在用着浏览器 browser（编号）、网络 ip。同一个浏览器上还是这个人、这个网络、这一天时只更新时间。
func (s *Service) Step(ctx context.Context, userID int, browser, ip string) error {
	if browser == "" {
		return nil
	}
	set, err := s.SameSet(ctx)
	if err != nil || !set.On {
		return err
	}
	bh := sha256.Sum256([]byte(browser))
	b, network := shortHash(bh[:]), ""
	if n := netOf(ip); n != "" {
		key, err := s.sameSecret(ctx)
		if err != nil {
			return err
		}
		m := hmac.New(sha256.New, []byte(key))
		m.Write([]byte(n))
		network = shortHash(m.Sum(nil))
	}
	now, day := s.Now(), s.Today()
	return s.tx(ctx, func(tx *ent.Tx) error {
		last, err := tx.Footprint.Query().Where(footprint.Browser(b)).Order(footprint.ByID(sql.OrderDesc())).First(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		if last != nil && last.UserID == userID && last.IP == network && last.Day == day {
			return tx.Footprint.UpdateOneID(last.ID).SetLastAt(now).Exec(ctx)
		}
		return tx.Footprint.Create().SetUserID(userID).SetBrowser(b).SetIP(network).SetDay(day).SetCreatedAt(now).SetLastAt(now).Exec(ctx)
	})
}

// CleanupSame 删掉太久以前记下的，和前几天查过什么的记录。
func (s *Service) CleanupSame(ctx context.Context) (n int, err error) {
	now := s.Now()
	err = s.tx(ctx, func(tx *ent.Tx) error {
		if _, err := tx.SameCheck.Delete().Where(samecheck.DayLT(s.day(now.AddDate(0, 0, -2)))).Exec(ctx); err != nil {
			return err
		}
		n, err = tx.Footprint.Delete().Where(footprint.DayLT(s.day(now.AddDate(0, 0, -SameDays)))).Exec(ctx)
		return err
	})
	return n, err
}

// SameLevel 是像不像一个人。
type SameLevel int

const (
	SameNone   SameLevel = iota // 没看出来
	SameMaybe                   // 有点像
	SameLikely                  // 很像
)

// Mate 是看起来和某个人是同一个人的另一个号。
type Mate struct {
	User  *ent.User
	Level SameLevel
	Pair  *ent.SamePair // 版主看过的结论，没看过是空的
}

// Sure 表示版主确认过，并且让大家都看得到。
func (m Mate) Sure() bool { return m.Pair != nil && m.Pair.Same && m.Pair.Shown }

// hiddenYes 是版主确认了、但不让大家看到的：不自动提醒。
func (m Mate) hiddenYes() bool { return m.Pair != nil && m.Pair.Same && !m.Pair.Shown }

// sameExempt 是普通用户不能查、也不自动提醒的人。
func sameExempt(u *ent.User) bool { return IsModerator(u) || u.Bot || IsDeleted(u) }

func pairOf(a, b int) predicate.SamePair {
	return samepair.And(samepair.UserA(min(a, b)), samepair.UserB(max(a, b)))
}

// matesOf 是看起来和 id 是同一个人的号，最像的在前，不含注销了的。withNet 时也比网络（比较慢，自动提醒用不着）。
func (s *Service) matesOf(ctx context.Context, id int, withNet bool) ([]Mate, error) {
	now := s.Now()
	keep := s.day(now.AddDate(0, 0, -SameDays))
	rows, err := s.db.Footprint.Query().Where(footprint.UserID(id), footprint.DayGTE(keep)).
		Order(footprint.ByID(sql.OrderDesc())).Limit(footScan).
		Select(footprint.FieldBrowser, footprint.FieldIP, footprint.FieldDay).All(ctx)
	if err != nil {
		return nil, err
	}
	level := map[int]SameLevel{}
	var browsers []string
	for _, r := range rows {
		browsers = append(browsers, r.Browser)
	}
	on, err := s.usersOn(ctx, browsers, keep)
	if err != nil {
		return nil, err
	}
	for _, us := range on {
		if len(us) > SharedMax {
			continue
		}
		for _, u := range us {
			level[u] = SameLikely
		}
	}
	if withNet {
		days, err := s.sameNetDays(ctx, rows, s.day(now.AddDate(0, 0, -NetDays)))
		if err != nil {
			return nil, err
		}
		for u, n := range days {
			if n >= NetSame && level[u] == SameNone {
				level[u] = SameMaybe
			}
		}
	}
	pairs, err := s.db.SamePair.Query().Where(samepair.Or(samepair.UserA(id), samepair.UserB(id))).All(ctx)
	if err != nil {
		return nil, err
	}
	said := map[int]*ent.SamePair{}
	for _, p := range pairs {
		other := p.UserA + p.UserB - id
		said[other] = p
		if p.Same {
			level[other] = SameLikely
		} else {
			delete(level, other)
		}
	}
	delete(level, id)
	ids := make([]int, 0, len(level))
	for u := range level {
		ids = append(ids, u)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	us, err := s.db.User.Query().Where(user.IDIn(ids...), user.DeletedAtIsNil()).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Mate, 0, len(us))
	for _, u := range us {
		out = append(out, Mate{User: u, Level: level[u.ID], Pair: said[u.ID]})
	}
	slices.SortFunc(out, func(a, b Mate) int { return cmp.Or(cmp.Compare(b.Level, a.Level), cmp.Compare(a.User.ID, b.User.ID)) })
	return out, nil
}

// usersOn 是这些浏览器上各登录过谁。
func (s *Service) usersOn(ctx context.Context, browsers []string, since string) (map[string][]int, error) {
	slices.Sort(browsers)
	out := map[string][]int{}
	for part := range slices.Chunk(slices.Compact(browsers), footChunk) {
		var rows []struct {
			Browser string `json:"browser"`
			UserID  int    `json:"user_id"`
		}
		if err := s.db.Footprint.Query().Where(footprint.BrowserIn(part...), footprint.DayGTE(since)).
			GroupBy(footprint.FieldBrowser, footprint.FieldUserID).Scan(ctx, &rows); err != nil {
			return nil, err
		}
		for _, r := range rows {
			out[r.Browser] = append(out[r.Browser], r.UserID)
		}
	}
	return out, nil
}

// sameNetDays 是每个人有几天和 rows（一个人的脚印）在同一个网络上，只算 since 以后的，只算人不多的网络。
func (s *Service) sameNetDays(ctx context.Context, rows []*ent.Footprint, since string) (map[int]int, error) {
	type at struct{ ip, day string }
	mine := map[at]bool{}
	var ips []string
	for _, r := range rows {
		if r.IP != "" && r.Day >= since {
			mine[at{r.IP, r.Day}] = true
			ips = append(ips, r.IP)
		}
	}
	slices.Sort(ips)
	seen := map[int]map[string]bool{}
	for part := range slices.Chunk(slices.Compact(ips), footChunk) {
		// 先在数据库里数每个网络上有几个号：手机流量的地址后面可能有几千人，不能都取回来。
		var few []struct {
			IP string `json:"ip"`
			N  int    `json:"n"`
		}
		if err := s.db.Footprint.Query().Where(footprint.IPIn(part...), footprint.DayGTE(since)).
			GroupBy(footprint.FieldIP).
			Aggregate(func(q *sql.Selector) string {
				n := sql.Count(sql.Distinct(q.C(footprint.FieldUserID)))
				q.Having(sql.P(func(b *sql.Builder) { b.WriteString(n).WriteString(" <= ").Arg(NetMax) }))
				return sql.As(n, "n")
			}).Scan(ctx, &few); err != nil {
			return nil, err
		}
		if len(few) == 0 {
			continue
		}
		ok := make([]string, len(few))
		for i, f := range few {
			ok[i] = f.IP
		}
		var got []struct {
			IP     string `json:"ip"`
			Day    string `json:"day"`
			UserID int    `json:"user_id"`
		}
		if err := s.db.Footprint.Query().Where(footprint.IPIn(ok...), footprint.DayGTE(since)).
			GroupBy(footprint.FieldIP, footprint.FieldDay, footprint.FieldUserID).Scan(ctx, &got); err != nil {
			return nil, err
		}
		for _, g := range got {
			if mine[at{g.IP, g.Day}] {
				if seen[g.UserID] == nil {
					seen[g.UserID] = map[string]bool{}
				}
				seen[g.UserID][g.Day] = true
			}
		}
	}
	out := make(map[int]int, len(seen))
	for u, days := range seen {
		out[u] = len(days)
	}
	return out, nil
}

// likeness 是 a 和 b 像不像，版主看过没有。
func (s *Service) likeness(ctx context.Context, a, b int) (SameLevel, *ent.SamePair, error) {
	ms, err := s.matesOf(ctx, a, true)
	if err != nil {
		return 0, nil, err
	}
	for _, m := range ms {
		if m.User.ID == b {
			return m.Level, m.Pair, nil
		}
	}
	p, err := s.db.SamePair.Query().Where(pairOf(a, b)).Only(ctx)
	if ent.IsNotFound(err) {
		return SameNone, nil, nil
	}
	return SameNone, p, err
}

// ---- 普通用户查 ----

// SameAnswer 是普通用户查两个人的结果，只有像不像。
type SameAnswer struct {
	A, B  *ent.User
	Level SameLevel
	Sure  bool // 版主确认过是同一个人，并且公开了
	No    bool // 版主看过，不是同一个人
	Left  int  // 今天还能查几次
}

// twoUsers 按名字找两个人。错的记在 FormError 的 a、b 里。
func (s *Service) twoUsers(ctx context.Context, nameA, nameB string) (a, b *ent.User, err error) {
	fe := FormError{}
	find := func(field, name string) *ent.User {
		u, e := s.UserByName(ctx, name)
		switch {
		case name == "":
			fe[field] = "err.same_name"
		case errors.Is(e, ErrNotFound) || errors.Is(e, ErrUserGone):
			fe[field] = "err.same_missing"
		case e != nil:
			err = e
		}
		return u
	}
	a, b = find("a", nameA), find("b", nameB)
	if err != nil {
		return nil, nil, err
	}
	if len(fe) > 0 {
		return nil, nil, fe
	}
	if a.ID == b.ID {
		return nil, nil, FormError{"b": "err.same_twice"}
	}
	return a, b, nil
}

// AskSame 是普通用户查两个号像不像一个人（见文件开头的规矩）。查不了的说明在 FormError 里：填错的在 a、b，别的在 form。
func (s *Service) AskSame(ctx context.Context, u *ent.User, nameA, nameB string) (*SameAnswer, error) {
	if u == nil {
		return nil, ErrLogin
	}
	set, err := s.SameSet(ctx)
	if err != nil {
		return nil, err
	}
	if !set.Users {
		return nil, ErrSameOff
	}
	a, b, err := s.twoUsers(ctx, nameA, nameB)
	if err != nil {
		return nil, err
	}
	for field, x := range map[string]*ent.User{"a": a, "b": b} {
		if x.ID == u.ID {
			return nil, FormError{field: "err.same_self"}
		}
		if sameExempt(x) {
			return nil, FormError{field: "err.same_staff"}
		}
	}
	ok, err := s.dealt(ctx, u, a.ID, b.ID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, FormError{"form": "err.same_stranger"}
	}
	out := &SameAnswer{A: a, B: b}
	if out.Left, err = s.takeCheck(ctx, u.ID, "p:"+strconv.Itoa(min(a.ID, b.ID))+"-"+strconv.Itoa(max(a.ID, b.ID))); err != nil {
		return nil, err
	}
	level, p, err := s.likeness(ctx, a.ID, b.ID)
	if err != nil {
		return nil, err
	}
	out.Level, out.No = level, p != nil && !p.Same
	out.Sure = p != nil && p.Same && p.Shown
	return out, nil
}

// CanAskAbout 表示 u 能去查 x 和别人是不是同一个人：开着、登录了，不是自己，也不是版主和机器人。
func (s *Service) CanAskAbout(ctx context.Context, u, x *ent.User) bool {
	if u == nil || x == nil || u.ID == x.ID || sameExempt(x) {
		return false
	}
	set, err := s.SameSet(ctx)
	return err == nil && set.Users
}

// ChecksLeft 是 userID 今天还能查几次。
func (s *Service) ChecksLeft(ctx context.Context, userID int) (int, error) {
	n, err := s.db.SameCheck.Query().Where(samecheck.UserID(userID), samecheck.Day(s.Today())).Count(ctx)
	return max(SameChecks-n, 0), err
}

// takeCheck 用掉一次，返回还剩几次；今天查过同一样的不另外算。用完了返回 ErrSameLimit。
func (s *Service) takeCheck(ctx context.Context, userID int, what string) (left int, err error) {
	day := s.Today()
	err = s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockUser(ctx, tx, userID); err != nil {
			return err
		}
		used, err := tx.SameCheck.Query().Where(samecheck.UserID(userID), samecheck.Day(day)).Select(samecheck.FieldWhat).Strings(ctx)
		if err != nil {
			return err
		}
		if slices.Contains(used, what) {
			left = max(SameChecks-len(used), 0)
			return nil
		}
		if len(used) >= SameChecks {
			return ErrSameLimit
		}
		left = SameChecks - len(used) - 1
		return tx.SameCheck.Create().SetUserID(userID).SetDay(day).SetWhat(what).SetCreatedAt(s.Now()).Exec(ctx)
	})
	return left, err
}

// dealt 表示 u 有没有理由查 a 和 b：两个人在 u 看得到的同一个帖子里说过话，或者两个人都和 u 有来往——给 u 发过私信，
// 或者在 u 看得到的交易版块里说过话。只有一个给 u 发过私信的不行：不然谁找过他，他就能拿这个人和全站的人挨个比。
func (s *Service) dealt(ctx context.Context, u *ent.User, a, b int) (bool, error) {
	hidden, err := s.hiddenFrom(ctx, u.ID)
	if err != nil {
		return false, err
	}
	open := append(outside(hidden), thread.DeletedAtIsNil(), thread.Anonymous(false))
	if ok, err := s.db.Thread.Query().Where(append(slices.Clone(open), spokeIn(a), spokeIn(b))...).Exist(ctx); err != nil || ok {
		return ok, err
	}
	for _, id := range []int{a, b} {
		ok, err := s.db.Message.Query().Where(message.SenderID(id), message.HasConversationWith(
			conversation.Or(conversation.UserA(u.ID), conversation.UserB(u.ID)))).Exist(ctx)
		if err == nil && !ok {
			ok, err = s.db.Thread.Query().Where(append(slices.Clone(open), thread.HasBoardWith(board.Trade(true)), spokeIn(id))...).Exist(ctx)
		}
		if err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

// spokeIn 是 id 说过话的主题：开的、回过的、在楼中楼里说过的，删了的不算。
func spokeIn(id int) predicate.Thread {
	return thread.Or(
		thread.HasPostsWith(post.AuthorID(id), post.DeletedAtIsNil()),
		thread.HasPostsWith(post.DeletedAtIsNil(), post.HasCommentsWith(comment.AuthorID(id), comment.DeletedAtIsNil())),
	)
}

// ---- 帖子里有没有托 ----

// Shill 是在帖子里说过话、又像楼主自己的一个号。
type Shill struct {
	Mate
	Times int // 在这个帖子里说了几次
	Floor int // 头一次在几楼
}

// ShillCheck 是查一个帖子有没有托的结果。
type ShillCheck struct {
	List []Shill
	Left int
}

// CanAskShills 表示 u 能不能查主题 t 里有没有托：登录了，不是自己的帖子，不是匿名的，楼主不是版主，有人回过。
func (s *Service) CanAskShills(ctx context.Context, u *ent.User, t *ent.Thread) bool {
	if u == nil || t == nil || t.Anonymous || t.AuthorID == u.ID || t.ReplyCount == 0 || t.DeletedAt != nil {
		return false
	}
	if op := t.Edges.Author; op != nil && sameExempt(op) {
		return false
	}
	set, err := s.SameSet(ctx)
	return err == nil && set.Users
}

// AskShills 查主题 t 里有没有像楼主自己的号在说话。t 要先查过 u 看得到。
func (s *Service) AskShills(ctx context.Context, u *ent.User, t *ent.Thread) (*ShillCheck, error) {
	if !s.CanAskShills(ctx, u, t) {
		return nil, ErrSameOff
	}
	left, err := s.takeCheck(ctx, u.ID, "t:"+strconv.Itoa(t.ID))
	if err != nil {
		return nil, err
	}
	out := &ShillCheck{Left: left}
	ms, err := s.matesOf(ctx, t.AuthorID, true)
	if err != nil {
		return nil, err
	}
	out.List, err = s.shillsIn(ctx, t.ID, ms)
	return out, err
}

// shillsIn 从 ms 里挑出在主题里说过话的（版主和自己查的人除外）。
func (s *Service) shillsIn(ctx context.Context, threadID int, ms []Mate) ([]Shill, error) {
	byID := map[int]*Shill{}
	var ids []int
	for _, m := range ms {
		if !sameExempt(m.User) {
			byID[m.User.ID] = &Shill{Mate: m}
			ids = append(ids, m.User.ID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	ps, err := s.db.Post.Query().Where(post.ThreadID(threadID), post.DeletedAtIsNil(), post.AuthorIDIn(ids...)).
		Select(post.FieldAuthorID, post.FieldFloor).All(ctx)
	if err != nil {
		return nil, err
	}
	cs, err := s.db.Comment.Query().Where(comment.AuthorIDIn(ids...), comment.DeletedAtIsNil(), comment.HasPostWith(post.ThreadID(threadID), post.DeletedAtIsNil())).
		WithPost(func(q *ent.PostQuery) { q.Select(post.FieldID, post.FieldFloor) }).All(ctx)
	if err != nil {
		return nil, err
	}
	at := func(id, floor int) {
		x := byID[id]
		if x.Times++; x.Floor == 0 || floor < x.Floor {
			x.Floor = floor
		}
	}
	for _, p := range ps {
		at(p.AuthorID, p.Floor)
	}
	for _, c := range cs {
		at(c.AuthorID, c.Edges.Post.Floor)
	}
	var out []Shill
	for _, id := range ids { // 照 ms 的先后，最像的在前
		if byID[id].Times > 0 {
			out = append(out, *byID[id])
		}
	}
	return out, nil
}

// ---- 交易版块自己提醒 ----

const (
	// TradeNew 是注册不满几天的人在交易版块发帖时标出来。
	TradeNew = 30
	// tradeShown 是提醒里最多列几条另一个号发的。
	tradeShown = 3
)

// TradeOther 是楼主的另一个号在交易版块里说过的一条。
type TradeOther struct {
	Mate
	Thread *ent.Thread
	Floor  int // 1 是它开的主题，别的是在几楼回的
	At     time.Time
	Here   int // 就在这个帖子里说了几次，0 是在别的帖子里
}

// TradeWatch 是交易版块的帖子要提醒的。
type TradeWatch struct {
	Others []TradeOther // 楼主很像还有别的号，它们在交易版块说过什么
	Days   int          // 楼主注册几天了，只在不满 TradeNew 天时有
	New    bool         // 楼主注册不久
	First  bool         // 这是他发的头一个主题
}

// TradeWatch 看主题 t 要不要提醒，viewer 是看的人（nil 是游客）。不是交易版块的、匿名的返回空的。
// 只凭同一个浏览器和版主的结论，不凭网络。
func (s *Service) TradeWatch(ctx context.Context, t *ent.Thread, viewer *ent.User) (*TradeWatch, error) {
	op := t.Edges.Author
	if t.Edges.Board == nil || !t.Edges.Board.Trade || t.Anonymous || op == nil || sameExempt(op) {
		return nil, nil
	}
	set, err := s.SameSet(ctx)
	if err != nil {
		return nil, err
	}
	w := &TradeWatch{}
	if d := s.Now().Sub(op.CreatedAt); d < TradeNew*24*time.Hour {
		w.New, w.Days = true, int(d/(24*time.Hour))
		n, err := s.db.Thread.Query().Where(thread.AuthorID(op.ID), thread.IDLT(t.ID)).Limit(1).Count(ctx)
		if err != nil {
			return nil, err
		}
		w.First = n == 0
	}
	if !set.Users {
		return w, nil
	}
	ms, err := s.matesOf(ctx, op.ID, false)
	if err != nil {
		return nil, err
	}
	ms = slices.DeleteFunc(ms, func(m Mate) bool { return sameExempt(m.User) || m.hiddenYes() })
	if len(ms) == 0 {
		return w, nil
	}
	here, err := s.shillsIn(ctx, t.ID, ms)
	if err != nil {
		return nil, err
	}
	for _, x := range here {
		w.Others = append(w.Others, TradeOther{Mate: x.Mate, Thread: t, Floor: x.Floor, At: t.CreatedAt, Here: x.Times})
	}
	viewerID := 0
	if viewer != nil {
		viewerID = viewer.ID
	}
	hidden, err := s.hiddenFrom(ctx, viewerID)
	if err != nil {
		return nil, err
	}
	open := append(outside(hidden), thread.DeletedAtIsNil(), thread.Anonymous(false), thread.HasBoardWith(board.Trade(true)), thread.IDNEQ(t.ID))
	for _, m := range ms {
		if len(w.Others) >= tradeShown {
			break
		}
		x, err := s.db.Thread.Query().Where(append(slices.Clone(open), thread.AuthorID(m.User.ID))...).
			WithBoard().Order(thread.ByID(sql.OrderDesc())).First(ctx)
		if err == nil {
			w.Others = append(w.Others, TradeOther{Mate: m, Thread: x, Floor: 1, At: x.CreatedAt})
			continue
		}
		if !ent.IsNotFound(err) {
			return nil, err
		}
		p, err := s.db.Post.Query().Where(post.AuthorID(m.User.ID), post.DeletedAtIsNil(), post.HasThreadWith(open...)).
			WithThread(func(q *ent.ThreadQuery) { q.WithBoard() }).Order(post.ByID(sql.OrderDesc())).First(ctx)
		if err == nil {
			w.Others = append(w.Others, TradeOther{Mate: m, Thread: p.Edges.Thread, Floor: p.Floor, At: p.CreatedAt})
		} else if !ent.IsNotFound(err) {
			return nil, err
		}
	}
	w.Others = w.Others[:min(len(w.Others), tradeShown)]
	return w, nil
}

// SameTags 是这些人里，版主确认过和谁是同一个人、并且公开了的。
func (s *Service) SameTags(ctx context.Context, ids []int) (map[int][]*ent.User, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	ps, err := s.db.SamePair.Query().
		Where(samepair.Same(true), samepair.Shown(true), samepair.Or(samepair.UserAIn(ids...), samepair.UserBIn(ids...))).
		WithA().WithB().Order(samepair.ByID()).All(ctx)
	if err != nil || len(ps) == 0 {
		return nil, err
	}
	out := map[int][]*ent.User{}
	for _, p := range ps {
		if a, b := p.Edges.A, p.Edges.B; !IsDeleted(a) && !IsDeleted(b) {
			out[a.ID] = append(out[a.ID], b)
			out[b.ID] = append(out[b.ID], a)
		}
	}
	return out, nil
}

// ---- 版主 ----

// SameEvidence 是版主看到的：像不像，凭什么。
type SameEvidence struct {
	A, B  *ent.User
	Level SameLevel
	Pair  *ent.SamePair // 看过的结论
	By    *ent.User     // 谁定的

	Browsers int           // 几个浏览器上登录过这两个号
	Switches int           // 在这些浏览器上换过几次号
	Fastest  time.Duration // 最快的一次隔了多久
	Shared   int           // 这些浏览器里，最多的一个上面一共有几个号
	Public   bool          // 登录过两个号的浏览器都是公用电脑（号太多），不算数

	NetDays int           // 最近 NetDays 天有几天用同一个网络
	Threads []*ent.Thread // 都说过话的帖子，新的在前，最多 sameThreads 个
	Talks   int           // 一共几个，最多数到 sameTalks
}

const (
	sameThreads = 3
	sameTalks   = 50
)

// CanCheckSame 表示 actor 能查 x（见 CanSeePast：版主查普通成员，管理员查别人）。
func CanCheckSame(actor, x *ent.User) bool { return CanSeePast(actor, x) }

// SameEvidence 查两个人像不像，凭什么（版主）。
func (s *Service) SameEvidence(ctx context.Context, actor *ent.User, nameA, nameB string) (*SameEvidence, error) {
	if !CanModerate(actor) {
		return nil, ErrForbidden
	}
	if set, err := s.SameSet(ctx); err != nil {
		return nil, err
	} else if !set.On {
		return nil, ErrSameOff
	}
	a, b, err := s.twoUsers(ctx, nameA, nameB)
	if err != nil {
		return nil, err
	}
	for field, x := range map[string]*ent.User{"a": a, "b": b} {
		if !CanCheckSame(actor, x) {
			return nil, FormError{field: "err.same_no_rank"}
		}
	}
	e := &SameEvidence{A: a, B: b}
	if e.Level, e.Pair, err = s.likeness(ctx, a.ID, b.ID); err != nil {
		return nil, err
	}
	if e.Pair != nil {
		if e.By, err = s.db.User.Get(ctx, e.Pair.DecidedBy); err != nil && !ent.IsNotFound(err) {
			return nil, err
		}
	}
	if err := s.browserEvidence(ctx, e); err != nil {
		return nil, err
	}
	mine, err := s.db.Footprint.Query().Where(footprint.UserID(a.ID), footprint.DayGTE(s.day(s.Now().AddDate(0, 0, -NetDays)))).
		Select(footprint.FieldIP, footprint.FieldDay).All(ctx)
	if err != nil {
		return nil, err
	}
	days, err := s.sameNetDays(ctx, mine, s.day(s.Now().AddDate(0, 0, -NetDays)))
	if err != nil {
		return nil, err
	}
	e.NetDays = days[b.ID]
	both := []predicate.Thread{thread.DeletedAtIsNil(), thread.Anonymous(false), spokeIn(a.ID), spokeIn(b.ID)}
	if e.Threads, err = s.db.Thread.Query().Where(both...).Order(thread.ByID(sql.OrderDesc())).Limit(sameTalks).All(ctx); err != nil {
		return nil, err
	}
	e.Talks = len(e.Threads)
	e.Threads = e.Threads[:min(e.Talks, sameThreads)]
	return e, nil
}

func (s *Service) browserEvidence(ctx context.Context, e *SameEvidence) error {
	keep := s.day(s.Now().AddDate(0, 0, -SameDays))
	rows, err := s.db.Footprint.Query().Where(footprint.UserIDIn(e.A.ID, e.B.ID), footprint.DayGTE(keep)).
		Order(footprint.ByID(sql.OrderDesc())).Limit(2 * footScan).All(ctx)
	if err != nil {
		return err
	}
	slices.Reverse(rows)
	on := map[string][]*ent.Footprint{}
	for _, r := range rows {
		on[r.Browser] = append(on[r.Browser], r)
	}
	var both []string
	for b, rs := range on {
		if slices.ContainsFunc(rs, func(r *ent.Footprint) bool { return r.UserID != rs[0].UserID }) {
			both = append(both, b)
		}
	}
	if len(both) == 0 {
		return nil
	}
	all, err := s.usersOn(ctx, both, keep)
	if err != nil {
		return err
	}
	e.Public = true
	for _, b := range both {
		if n := len(all[b]); n > SharedMax {
			e.Shared = max(e.Shared, n)
			continue
		}
		if e.Public {
			e.Public, e.Shared = false, 0
		}
		e.Browsers++
		e.Shared = max(e.Shared, len(all[b]))
		rs := on[b]
		for i := 1; i < len(rs); i++ {
			if rs[i].UserID == rs[i-1].UserID {
				continue
			}
			gap := max(rs[i].CreatedAt.Sub(rs[i-1].LastAt), 0)
			if e.Switches++; e.Switches == 1 || gap < e.Fastest {
				e.Fastest = gap
			}
		}
	}
	return nil
}

// MatesOf 是很像 u 的别的号（版主看，在他主页的版务卡里）。功能关着时是空的。
func (s *Service) MatesOf(ctx context.Context, actor, u *ent.User) ([]Mate, error) {
	if !CanCheckSame(actor, u) {
		return nil, ErrForbidden
	}
	set, err := s.SameSet(ctx)
	if err != nil || !set.On {
		return nil, err
	}
	ms, err := s.matesOf(ctx, u.ID, false)
	return slices.DeleteFunc(ms, func(m Mate) bool { return !CanCheckSame(actor, m.User) }), err
}

// SameSay 是版主对两个号下的结论。
type SameSay string

const (
	SameYes  SameSay = "yes"  // 是同一个人
	SameNo   SameSay = "no"   // 不是，别再提醒
	SameUndo SameSay = "undo" // 收回以前的结论
)

// DecideSame 记下两个号是不是同一个人（版主）。shown 时在帖子里标出来，让大家都看得到。
func (s *Service) DecideSame(ctx context.Context, actor *ent.User, nameA, nameB string, say SameSay, shown bool) error {
	if !CanModerate(actor) {
		return ErrForbidden
	}
	action, ok := map[SameSay]modlog.Action{SameYes: modlog.ActionUserSame, SameNo: modlog.ActionUserSameNo, SameUndo: modlog.ActionUserSameUndo}[say]
	if !ok {
		return ErrNotFound
	}
	a, b, err := s.twoUsers(ctx, nameA, nameB)
	if err != nil {
		return err
	}
	if !CanCheckSame(actor, a) || !CanCheckSame(actor, b) {
		return ErrForbidden
	}
	if a.ID > b.ID {
		a, b = b, a
	}
	shown = shown && say == SameYes
	return s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockUser(ctx, tx, a.ID, b.ID); err != nil {
			return err
		}
		p, err := tx.SamePair.Query().Where(pairOf(a.ID, b.ID)).Only(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		switch {
		case say == SameUndo && p == nil, p != nil && say != SameUndo && p.Same == (say == SameYes) && p.Shown == shown:
			return nil // 和原来的一样
		case say == SameUndo:
			err = tx.SamePair.DeleteOne(p).Exec(ctx)
		case p == nil:
			err = tx.SamePair.Create().SetUserA(a.ID).SetUserB(b.ID).SetSame(say == SameYes).SetShown(shown).SetDecidedBy(actor.ID).SetCreatedAt(s.Now()).Exec(ctx)
		default:
			err = p.Update().SetSame(say == SameYes).SetShown(shown).SetDecidedBy(actor.ID).SetCreatedAt(s.Now()).Exec(ctx)
		}
		if err != nil {
			return err
		}
		return s.writeLog(ctx, tx, actor, modLog{action: action, targetUser: a.ID, subject: a.Username, detail: b.Username})
	})
}
