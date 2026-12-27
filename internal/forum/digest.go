package forum

import (
	"context"
	"math/rand/v2"
	"slices"
	"strconv"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/digest"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
)

// ---- 热帖邮件 ----
//
// 很久没来的用户，把大家最近聊得多的几个帖子发一封给他。站长在后台打开才有，默认关着。
//
// 怎样不烦人：
//   - 多久没来才发，站长定（7、14、30 天）；走了以后一个月最多一封，连着最多 DigestMax 封，还不来就不再发；
//   - 凑不够 digestMin 个有人聊的帖子不发；只在站点时间的白天发；
//   - 每个人能自己关，信里有退订。以前退订过提醒邮件的人，没有再选过就当他也不要这个；
//   - 只发给打开以后来过的人，和打开时还登录着的人：导入的旧账号、走了很多年的人不会突然收到信；
//   - 和提醒邮件共用一天的数量，最多用一半，剩下的留给提醒。
//
// 上次什么时候来的记在 digests 表里，没打开时不记，关掉就删。

const (
	digestKey = "digest.days" // 多少天没来才发，空的是关着

	digestGap   = 30 * 24 * time.Hour // 他一直没来，隔这么久才有下一封
	digestRetry = 24 * time.Hour      // 没发出去、帖子不够，隔这么久再看
	digestSeen  = time.Hour           // 离上次记不到这么久的不写

	digestMin  = 3 // 至少有这么多个帖子才发
	digestShow = 5 // 一封信里最多几个
	digestPool = 40

	digestFrom, digestTo = 9, 21 // 站点时间几点到几点发

	// DigestMax 是一直没来的人最多连着收几封。
	DigestMax = 3
	// DigestDaysDefault 是刚打开时填着的天数。
	DigestDaysDefault = 14
)

// DigestChoices 是后台能选的"多久没来"。
var DigestChoices = []int{7, 14, 30}

// DigestDays 返回多少天没来才发热帖邮件，0 是没打开。
func (s *Service) DigestDays(ctx context.Context) (int, error) {
	v, err := s.setting(ctx, digestKey)
	if err != nil || v == "" {
		return 0, err
	}
	n, _ := strconv.Atoi(v)
	if !slices.Contains(DigestChoices, n) {
		n = DigestDaysDefault
	}
	return n, nil
}

// SetDigest 打开热帖邮件（days 天没来才发），0 是关掉。只有管理员能改。
func (s *Service) SetDigest(ctx context.Context, actor *ent.User, days int) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	if days != 0 && !slices.Contains(DigestChoices, days) {
		days = DigestDaysDefault
	}
	old, err := s.DigestDays(ctx)
	if err != nil || old == days {
		return err
	}
	value := ""
	if days > 0 {
		value = strconv.Itoa(days)
	}
	if err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.logSetting(ctx, tx, actor, "mail", []SetChange{{Key: "digest.days", Old: strconv.Itoa(old), New: strconv.Itoa(days)}}); err != nil {
			return err
		}
		if err := s.putSetting(ctx, tx, digestKey, value); err != nil || old > 0 && days > 0 {
			return err
		}
		if _, err := tx.Digest.Delete().Exec(ctx); err != nil || days == 0 {
			return err
		}
		// 刚打开：上次来是什么时候，从还没过期的登录里抄
		_, err := tx.ExecContext(ctx, "INSERT INTO digests (user_id, seen_at, times, skipped) "+
			"SELECT user_id, MAX(last_seen_at), 0, false FROM sessions WHERE last_seen_at IS NOT NULL GROUP BY user_id")
		return err
	}); err != nil {
		return err
	}
	s.forgetSetting(digestKey)
	return nil
}

// digestVisit 记下 userID 刚刚来过。没打开热帖邮件时什么都不做。
func (s *Service) digestVisit(ctx context.Context, userID int) error {
	if days, err := s.DigestDays(ctx); err != nil || days == 0 {
		return err
	}
	now := s.Now()
	last, err := s.db.Digest.Query().Where(digest.UserID(userID)).Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return err
	}
	if last != nil && last.SeenAt.After(now.Add(-digestSeen)) { // 刚记过，大多数时候到这里就完了
		return nil
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		n, err := tx.Digest.Update().Where(digest.UserID(userID)).SetSeenAt(now).ClearTriedAt().SetTimes(0).SetSkipped(false).Save(ctx)
		if err != nil || n > 0 {
			return err
		}
		// 同一个人两个请求一起来时，另一个可能刚好先记了：不用再记
		return ignoreConflict(tx.Digest.Create().SetUserID(userID).SetSeenAt(now).OnConflictColumns(digest.FieldUserID).DoNothing().Exec(ctx))
	})
}

// WantsDigest 表示 u 要不要热帖邮件：没选过的跟着提醒邮件。
func WantsDigest(u *ent.User) bool {
	if u.DigestMail != nil {
		return *u.DigestMail
	}
	return u.NoticeMail
}

// SetDigestMail 改一个人要不要热帖邮件。
func (s *Service) SetDigestMail(ctx context.Context, userID int, on bool) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		return tx.User.UpdateOneID(userID).SetDigestMail(on).SetUpdatedAt(s.Now()).Exec(ctx)
	})
}

// DigestRun 是一遍热帖邮件：可能要发的人，和给大家挑的帖子（只取一次）。
type DigestRun struct {
	IDs []int // 顺序是打乱的

	s     *Service
	days  int
	limit int
	pools map[int][]*ent.Thread
}

// Digest 是要发给一个人的热帖邮件。
type Digest struct {
	User    *ent.User
	Threads []*ent.Thread // 带着版块
	Days    int           // 帖子是最近几天的
	Last    bool          // 连着的最后一封，还不来就不再发了
}

// Digests 看现在可能要给谁发，没打开、不是白天时返回 nil。还要一个个 Take 才知道发不发。
func (s *Service) Digests(ctx context.Context) (*DigestRun, error) {
	days, err := s.DigestDays(ctx)
	if err != nil || days == 0 {
		return nil, err
	}
	if h := s.Now().In(s.loc()).Hour(); h < digestFrom || h >= digestTo {
		return nil, nil
	}
	set, err := s.MailNotes(ctx)
	if err != nil {
		return nil, err
	}
	ids, err := s.db.Digest.Query().Where(s.digestDue(days), digest.HasUserWith(
		user.Bot(false), user.DeletedAtIsNil(),
		user.Or(user.EmailVerifiedIsNil(), user.EmailVerified(true)),
		user.Or(user.DigestMail(true), user.And(user.DigestMailIsNil(), user.NoticeMail(true))),
	)).Select(digest.FieldUserID).Ints(ctx)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	rand.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
	return &DigestRun{IDs: ids, s: s, days: days, limit: (set.Limit + 1) / 2, pools: map[int][]*ent.Thread{}}, nil
}

// digestDue 是该看一眼要不要发的：走了够久，上一封也过了够久。
func (s *Service) digestDue(days int) predicate.Digest {
	now := s.Now()
	return digest.And(
		digest.SeenAtLTE(now.AddDate(0, 0, -days)), digest.TimesLT(DigestMax),
		digest.Or(
			digest.TriedAtIsNil(),
			digest.And(digest.Skipped(true), digest.TriedAtLTE(now.Add(-digestRetry))),
			digest.And(digest.Skipped(false), digest.TriedAtLTE(now.Add(-digestGap))),
		),
	)
}

// Take 看现在该不该给 userID 发，该发就记下来（算进今天的数量）并返回要写的帖子；不该发返回 nil。
// 没发出去要调用 DigestFailed。今天的份额用完了返回 ErrMailNoteLimit。
func (r *DigestRun) Take(ctx context.Context, userID int) (*Digest, error) {
	s := r.s
	row, err := s.db.Digest.Query().Where(digest.UserID(userID), s.digestDue(r.days)).WithUser().Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil // 他刚好来了
	}
	if err != nil {
		return nil, err
	}
	u := row.Edges.User
	if !s.canMail(u) || !WantsDigest(u) {
		return nil, nil
	}
	out := &Digest{User: u, Days: r.days, Last: row.Times+1 == DigestMax}
	if row.Times > 0 {
		out.Days = int(digestGap / (24 * time.Hour)) // 上一封以后的
	}
	pool, err := r.pool(ctx, out.Days)
	if err != nil {
		return nil, err
	}
	blocked, err := s.BlockedIDs(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	for _, t := range pool {
		if len(out.Threads) < digestShow && t.AuthorID != u.ID && (t.Anonymous || !slices.Contains(blocked, t.AuthorID)) {
			out.Threads = append(out.Threads, t)
		}
	}
	if len(out.Threads) < digestMin {
		return nil, s.tx(ctx, func(tx *ent.Tx) error {
			return tx.Digest.UpdateOneID(row.ID).SetTriedAt(s.Now()).SetSkipped(true).Exec(ctx)
		})
	}
	// 发信以前记下来：万一发到一半程序停了，重启以后不会马上又发一封
	if err := s.claimMail(ctx, r.limit, func(tx *ent.Tx) error {
		return tx.Digest.UpdateOneID(row.ID).SetTriedAt(s.Now()).SetSkipped(false).AddTimes(1).Exec(ctx)
	}); err != nil {
		return nil, err
	}
	return out, nil
}

// pool 是最近 days 天发的、有人回的主题里聊得最多的，只要谁都能看的版块，置顶的（公告、版规）不算。
func (r *DigestRun) pool(ctx context.Context, days int) ([]*ent.Thread, error) {
	if ts, ok := r.pools[days]; ok {
		return ts, nil
	}
	hidden, err := r.s.hiddenFrom(ctx, 0)
	if err != nil {
		return nil, err
	}
	ts, err := r.s.db.Thread.Query().
		Where(append(outside(hidden), thread.DeletedAtIsNil(), thread.Pinned(false), thread.ReplyCountGT(0),
			thread.CreatedAtGTE(r.s.Now().AddDate(0, 0, -days)))...).
		WithBoard().
		Order(thread.ByReplyCount(entsql.OrderDesc()), thread.ByLastPostAt(entsql.OrderDesc()), thread.ByID(entsql.OrderDesc())).
		Limit(digestPool).
		All(ctx)
	if err != nil {
		return nil, err
	}
	r.pools[days] = ts
	return ts, nil
}

// DigestFailed 记下信没发出去，过一天再试。
func (s *Service) DigestFailed(ctx context.Context, d *Digest) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		return tx.Digest.Update().Where(digest.UserID(d.User.ID), digest.TimesGT(0)).AddTimes(-1).SetSkipped(true).Exec(ctx)
	})
}
