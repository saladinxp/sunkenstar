package forum

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/bookmark"
	"sunkenstar/internal/ent/comment"
	"sunkenstar/internal/ent/conversation"
	"sunkenstar/internal/ent/heldpost"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/ent/wager"
	"sunkenstar/internal/ent/wagerbet"
)

// 行锁。
//
// SQLite 的写事务一开始就占住整个库（BEGIN IMMEDIATE），一个一个来，这里什么都不用做。
// PostgreSQL 的事务是同时跑的（READ COMMITTED）："先查再改"的地方，两个请求会查到同样的旧数据，
// 各改各的：主题数减两次、经验扣两次、上限被冲破。所以查之前先把那一行锁住，后来的等前面的提交了再查，
// 查到的就是新的。
//
// 一个事务要锁好几行时，先后要一样，不然两个事务各拿着一半、互相等（死锁，PostgreSQL 会让其中一个报错）：
//
//	管理员名单 → 待审核的帖子 → 主题 → 商城的商品 → 用户（几个用户按 ID 从小到大）→ 版块（几个版块按 ID 从小到大）
//	→ 图片审查的记录（几张图按 key 从小到大，见 picreview.go）
//
// 楼层、楼中楼、表情回应、收藏都算在主题这把锁里，不另外锁；竞猜和投票用自己那一行（见 lockWager、Vote），
// 排在用户前面；私信的对话排在用户后面。改数字（星砂、经验、主题数）的 UPDATE 也会锁住那一行，同样要按这个先后来。

// lockAdminsKey 是管理员名单那把锁（pg_advisory_xact_lock）的编号，随便定的，不和别处重复就行。
const lockAdminsKey = 0x5357414400000001

// lockSettingsKey 是设置那几把锁的头一个编号，后一个是设置的名字算出来的。两个编号的锁和一个编号的不会撞上。
const lockSettingsKey = 0x53574553

// lockRows 锁住 table 里的这些行，到事务结束。不存在的行不管。
// 用 FOR NO KEY UPDATE：别的事务往外键指着这一行的表里插数据（比如给这个人发通知）不用等。
func (s *Service) lockRows(ctx context.Context, tx *ent.Tx, table, mode string, ids ...int) error {
	if s.dialect != "postgres" || len(ids) == 0 {
		return nil
	}
	ids = slices.Clone(ids)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	for part := range slices.Chunk(ids, 1000) {
		ph := make([]string, len(part))
		args := make([]any, len(part))
		for i, id := range part {
			ph[i], args[i] = "$"+strconv.Itoa(i+1), id
		}
		q := "SELECT id FROM " + table + " WHERE id IN (" + strings.Join(ph, ", ") + ") ORDER BY id " + mode
		if err := drain(ctx, tx, q, args...); err != nil {
			return err
		}
	}
	return nil
}

const (
	forNoKeyUpdate = "FOR NO KEY UPDATE"
	forKeyShare    = "FOR KEY SHARE" // 只挡住 forUpdate：和往引用它的表里插东西时加的一样
	forUpdate      = "FOR UPDATE"    // 连外键的引用也挡住：要改用户名、邮箱这种唯一的列时用
)

// drain 执行一条只为了加锁的查询，把结果读完。
func drain(ctx context.Context, tx *ent.Tx, q string, args ...any) error {
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
	}
	return rows.Err()
}

// lockAdmins 锁住"谁是管理员"：改身份、注销账号、第一个人注册时，一个一个来，
// 免得两边都以为还有别的管理员。要在事务里最先调用。
func (s *Service) lockAdmins(ctx context.Context, tx *ent.Tx) error {
	if s.dialect != "postgres" {
		return nil
	}
	return drain(ctx, tx, "SELECT pg_advisory_xact_lock($1)", int64(lockAdminsKey))
}

// lockSettings 锁住这几个设置。设置可能还没有那一行，锁不了行，用按名字算的咨询锁。读出来改了再写回去的
// （今天发了几封、第一次用到时生成的密钥），要在读之前调用；只是写的不用管，putSetting 里会锁。
func (s *Service) lockSettings(ctx context.Context, tx *ent.Tx, keys ...string) error {
	if s.dialect != "postgres" {
		return nil
	}
	keys = slices.Clone(keys)
	slices.Sort(keys)
	for _, k := range slices.Compact(keys) {
		if err := drain(ctx, tx, "SELECT pg_advisory_xact_lock($1, hashtext($2))", lockSettingsKey, k); err != nil {
			return err
		}
	}
	return nil
}

// lockUser 锁住一个或几个用户：改余额和经验、数这个人有多少样东西（上限）之前调用。
func (s *Service) lockUser(ctx context.Context, tx *ent.Tx, userIDs ...int) error {
	return s.lockRows(ctx, tx, user.Table, forNoKeyUpdate, userIDs...)
}

// lockSelf 锁住正在操作的 u，返回他现在的样子。页面打开以后、排队等锁的这会儿里，他可能已经注销了、被删掉了：返回 ErrLogin，
// 不然注销的人会留下东西。
func (s *Service) lockSelf(ctx context.Context, tx *ent.Tx, u *ent.User) (*ent.User, error) {
	if err := s.lockUser(ctx, tx, u.ID); err != nil {
		return nil, err
	}
	cur, err := tx.User.Get(ctx, u.ID)
	if ent.IsNotFound(err) || err == nil && IsDeleted(cur) {
		return nil, ErrLogin
	}
	return cur, err
}

// lockAuthor 锁住要发东西的 u，再看一遍他现在还能不能发（刚好被禁言、封禁了的也不行）。发主题、回帖、评论、送审，
// 都在写第一样东西之前调用：后面插的行引用着他，先插再锁的话，同一个人同时发两处会互相卡住。
// u 的身份可能是借来的（见 TokenPoster），所以只拿它的编号。
func (s *Service) lockAuthor(ctx context.Context, tx *ent.Tx, u *ent.User) error {
	cur, err := s.lockSelf(ctx, tx, u)
	if err != nil {
		return err
	}
	return s.CheckWrite(cur)
}

// lockBoard 锁住版块。要往里放主题的，先锁住再看它还在不在：管理员可能正好在删它（见 boardgone.go）。
func (s *Service) lockBoard(ctx context.Context, tx *ent.Tx, boardIDs ...int) error {
	return s.lockRows(ctx, tx, board.Table, forNoKeyUpdate, boardIDs...)
}

// lockConversation 锁住一个私信对话。
func (s *Service) lockConversation(ctx context.Context, tx *ent.Tx, id int) error {
	return s.lockRows(ctx, tx, conversation.Table, forNoKeyUpdate, id)
}

// threadTx 在事务里锁住主题再读出来，带着版块。viewer 是在操作的人：看不到这个版块时当作没有这个主题（见 access.go）。
func (s *Service) threadTx(ctx context.Context, tx *ent.Tx, id int, viewer *ent.User) (*ent.Thread, error) {
	if err := s.lockRows(ctx, tx, thread.Table, forNoKeyUpdate, id); err != nil {
		return nil, err
	}
	t, err := tx.Thread.Get(ctx, id)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if Merged(t) || t.PurgedAt != nil {
		return nil, ErrNotFound // 放回原来的主题去了、彻底删除了，里面什么都没有了（见 moveposts.go、purge.go）
	}
	if err := s.seeThread(ctx, tx.Client(), viewer, t); err != nil {
		return nil, err
	}
	return t, nil
}

// postAndThread 在事务里锁住楼层所在的主题，再把楼层和主题读出来。viewer 看不到时和 threadTx 一样当作没有，
// 楼层挪走以后留下的空位、彻底删除了的楼层也是。
func (s *Service) postAndThread(ctx context.Context, tx *ent.Tx, postID int, viewer *ent.User) (*ent.Post, *ent.Thread, error) {
	p, err := tx.Post.Get(ctx, postID)
	if ent.IsNotFound(err) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	t, err := s.threadTx(ctx, tx, p.ThreadID, viewer)
	if err != nil {
		return nil, nil, err
	}
	if s.dialect == "postgres" {
		// 等锁的时候别人可能改过这层楼（删了、编辑了），重新读一遍。
		if p, err = tx.Post.Get(ctx, postID); err != nil {
			return nil, nil, err
		}
		if p.ThreadID != t.ID {
			return s.postAndThread(ctx, tx, postID, viewer) // 等锁的时候被挪到别的主题去了，锁那边的
		}
	}
	if Vacant(p) || p.PurgedAt != nil {
		return nil, nil, ErrNotFound
	}
	return p, t, nil
}

// lockPurge 在清理一个人的帖子之前，把要动到的待审核帖子、主题、人按先后都锁住：清理时会先锁住这个人，
// 那时再去锁主题，就和"先主题后用户"的删帖、回帖反过来了。要放在 txAgain 里：锁住他以后再看一遍，
// 刚好在这中间又发了、又送审了的，从头再来。
func (s *Service) lockPurge(ctx context.Context, tx *ent.Tx, userID int, since time.Time) error {
	if s.dialect != "postgres" {
		return nil
	}
	held, threads, err := purgeReach(ctx, tx, userID, since)
	if err != nil {
		return err
	}
	if err := s.lockRows(ctx, tx, heldpost.Table, forNoKeyUpdate, held...); err != nil {
		return err
	}
	if err := s.lockRows(ctx, tx, thread.Table, forNoKeyUpdate, threads...); err != nil {
		return err
	}
	// 他的竞猜删掉时要把押的退回去，押过的人和他一起锁。
	bets, err := tx.WagerBet.Query().Where(wagerbet.HasWagerWith(wager.StatusEQ(wager.StatusOpen), wager.HasThreadWith(thread.AuthorID(userID)))).
		Unique(true).Select(wagerbet.FieldUserID).Ints(ctx)
	if err != nil {
		return err
	}
	if err := s.lockUser(ctx, tx, append(bets, userID)...); err != nil {
		return err
	}
	held2, threads2, err := purgeReach(ctx, tx, userID, since)
	if err != nil {
		return err
	}
	if !within(held2, held) || !within(threads2, threads) {
		return errAgain
	}
	return nil
}

// purgeReach 是清理 userID 从 since 起发的东西会动到哪些待审核的帖子、哪些主题。
func purgeReach(ctx context.Context, tx *ent.Tx, userID int, since time.Time) (held, threads []int, err error) {
	if held, err = tx.HeldPost.Query().Where(heldpost.AuthorID(userID), heldpost.StatusEQ(heldpost.StatusPending)).IDs(ctx); err != nil {
		return nil, nil, err
	}
	threads, err = tx.Thread.Query().Where(thread.HasPostsWith(post.Or(
		post.And(post.AuthorID(userID), post.CreatedAtGTE(since), post.DeletedAtIsNil()),
		post.HasCommentsWith(comment.AuthorID(userID), comment.CreatedAtGTE(since), comment.DeletedAtIsNil()),
		hiddenOf(userID),
	))).IDs(ctx)
	return held, threads, err
}

// within 表示 ids 都在 all 里。
func within(ids, all []int) bool {
	has := make(map[int]bool, len(all))
	for _, id := range all {
		has[id] = true
	}
	return !slices.ContainsFunc(ids, func(id int) bool { return !has[id] })
}

// lockLeaving 锁住要注销、要删掉的人。待审核的帖子和收藏按先后要在他前面，先删掉（主题上的收藏数跟着减）；
// 锁住以后又有了的，是刚好在这中间送审、收藏的，从头再来。要放在 txAgain 里。
func (s *Service) lockLeaving(ctx context.Context, tx *ent.Tx, id int) error {
	if _, err := tx.HeldPost.Delete().Where(heldpost.AuthorID(id)).Exec(ctx); err != nil {
		return err
	}
	kept, err := tx.Bookmark.Query().Where(bookmark.UserID(id)).Select(bookmark.FieldThreadID).Ints(ctx)
	if err != nil {
		return err
	}
	if err := s.lockRows(ctx, tx, thread.Table, forNoKeyUpdate, kept...); err != nil {
		return err
	}
	for part := range slices.Chunk(kept, 1000) {
		mine := []predicate.Bookmark{bookmark.UserID(id), bookmark.ThreadIDIn(part...)}
		// 锁住主题以后再读：等锁的时候他可能自己取消了。
		still, err := tx.Bookmark.Query().Where(mine...).Select(bookmark.FieldThreadID).Ints(ctx)
		if err != nil {
			return err
		}
		if _, err := tx.Bookmark.Delete().Where(mine...).Exec(ctx); err != nil {
			return err
		}
		if err := tx.Thread.Update().Where(thread.IDIn(still...), thread.BookmarkCountGT(0)).AddBookmarkCount(-1).
			Modify(keepUpdatedAt).Exec(ctx); err != nil {
			return err
		}
	}
	if err := s.lockRows(ctx, tx, user.Table, forUpdate, id); err != nil { // 别的事务往引用他的表里插东西也挡住
		return err
	}
	if more, err := tx.HeldPost.Query().Where(heldpost.AuthorID(id)).Exist(ctx); err != nil {
		return err
	} else if more {
		return errAgain
	}
	if more, err := tx.Bookmark.Query().Where(bookmark.UserID(id)).Exist(ctx); err != nil {
		return err
	} else if more {
		return errAgain
	}
	return nil
}
