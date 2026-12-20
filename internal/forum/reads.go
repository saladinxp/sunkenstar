package forum

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/threadread"
	"sunkenstar/internal/ent/user"
)

// ---- 读到哪了 ----
//
// 登录的人看帖时，页面告诉我们他看到第几层（见 app.js"读到哪了"），列表上就能标出有几条新回复，点标题接着上次的往下看。
// 只记看到过的最大的楼层号；只有本人用得到。和看过多少次一样，先记在内存里，每分钟写一次数据库。

const (
	// ReadKeep 是多久没再打开就不记了：再打开时从头看。
	ReadKeep = 365 * 24 * time.Hour
	// freshThread 是发出来多久以内的帖子才标"还没看过"：很久没来的人回来，不会满屏都是。
	freshThread = 7 * 24 * time.Hour

	readsSinceKey = "reads_since" // 从什么时候开始记的，值是 JSON 的时间
)

type readKey struct{ user, thread int }

type threadReads struct {
	mu      sync.Mutex
	pending map[readKey]int // 还没存的：读到第几层
	saving  map[readKey]int // 正在往数据库里写的，写完以前照样要算
	save    sync.Mutex      // 同时只有一个在存
}

// MarkRead 记下 userID 把主题 t 读到了第 floor 层。比已经知道的靠前的不管。
func (s *Service) MarkRead(userID int, t *ent.Thread, floor int) {
	floor = min(floor, t.ReplyCount+1)
	if userID <= 0 || floor < 1 {
		return
	}
	r := &s.reads
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending == nil {
		r.pending = map[readKey]int{}
	}
	k := readKey{userID, t.ID}
	r.pending[k] = max(r.pending[k], floor)
}

// readOwn 是 u 刚在主题 t 里回了第 floor 层：前面的都看过了，自己这一层也算看过，不然离开得快，列表上会把自己的话写成"1 条未读"。
// 中间还有别人的没看时不动，免得跳过去。
func (s *Service) readOwn(ctx context.Context, u *ent.User, t *ent.Thread, floor int) {
	if st, err := s.ReadsOf(ctx, u, t); err == nil && st.At(t) >= floor-1 {
		s.MarkRead(u.ID, t, floor)
	}
}

// SaveReads 把记下的存进数据库。没有新的就什么都不做；正在切换服务器时先留着。
func (s *Service) SaveReads(ctx context.Context) error {
	if s.gate.Frozen() {
		return nil
	}
	r := &s.reads
	r.save.Lock()
	defer r.save.Unlock()
	if err := s.readsBegin(ctx); err != nil {
		return err
	}
	r.mu.Lock()
	todo := r.pending
	r.pending, r.saving = nil, todo
	r.mu.Unlock()
	if len(todo) == 0 {
		return nil
	}
	keys := make([]readKey, 0, len(todo))
	for k := range todo {
		keys = append(keys, k)
	}
	// 总是同样的先后，不会和别的事务互相等
	slices.SortFunc(keys, func(a, b readKey) int { return cmp.Or(a.user-b.user, a.thread-b.thread) })
	var err error
	for part := range slices.Chunk(keys, 500) {
		if err = s.saveReads(ctx, part, todo); err != nil {
			break
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.saving = nil
	if err != nil {
		// 放回去下次再存。前面几批可能已经存好了，再存一遍也是一样的。
		if r.pending == nil {
			r.pending = map[readKey]int{}
		}
		for k, f := range todo {
			r.pending[k] = max(r.pending[k], f)
		}
	}
	return err
}

func (s *Service) saveReads(ctx context.Context, keys []readKey, floors map[readKey]int) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		users, threads := map[int]bool{}, map[int]bool{}
		for _, k := range keys {
			users[k.user], threads[k.thread] = true, true
		}
		// 刚看完就注销了的人、刚从数据库里删掉的主题，不存
		uids, err := tx.User.Query().Where(user.IDIn(keysOf(users)...), user.DeletedAtIsNil()).IDs(ctx)
		if err != nil {
			return err
		}
		tids, err := tx.Thread.Query().Where(thread.IDIn(keysOf(threads)...)).IDs(ctx)
		if err != nil {
			return err
		}
		clear(users)
		clear(threads)
		for _, id := range uids {
			users[id] = true
		}
		for _, id := range tids {
			threads[id] = true
		}
		now := s.Now()
		var add []*ent.ThreadReadCreate
		for _, k := range keys {
			if users[k.user] && threads[k.thread] {
				add = append(add, tx.ThreadRead.Create().SetUserID(k.user).SetThreadID(k.thread).SetFloor(floors[k]).SetReadAt(now))
			}
		}
		if len(add) == 0 {
			return nil
		}
		return tx.ThreadRead.CreateBulk(add...).
			OnConflict(entsql.ConflictColumns(threadread.FieldUserID, threadread.FieldThreadID), entsql.ResolveWith(func(u *entsql.UpdateSet) {
				u.SetExcluded(threadread.FieldReadAt)
				u.Set(threadread.FieldFloor, entsql.ExprFunc(func(b *entsql.Builder) {
					had, now := entsql.Table(threadread.Table).C(threadread.FieldFloor), entsql.Table("excluded").C(threadread.FieldFloor)
					b.WriteString("CASE WHEN ").Ident(now).WriteString(" > ").Ident(had).
						WriteString(" THEN ").Ident(now).WriteString(" ELSE ").Ident(had).WriteString(" END")
				}))
			})).
			Exec(ctx)
	})
}

func keysOf(m map[int]bool) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// CleanupReads 删掉很久没再打开的。
func (s *Service) CleanupReads(ctx context.Context) (n int, err error) {
	err = s.tx(ctx, func(tx *ent.Tx) error {
		n, err = tx.ThreadRead.Delete().Where(threadread.ReadAtLT(s.Now().Add(-ReadKeep))).Exec(ctx)
		return err
	})
	return n, err
}

// readsBegin 第一次存的时候记下是从什么时候开始记的：以前的帖子看没看过不知道，不能都标成"还没看过"。
func (s *Service) readsBegin(ctx context.Context) error {
	if at, err := s.readsSince(ctx); err != nil || !at.IsZero() {
		return err
	}
	at, _ := json.Marshal(s.Now().UTC().Truncate(time.Second)) // 设置的值都是 JSON
	if err := s.tx(ctx, func(tx *ent.Tx) error { return s.putSetting(ctx, tx, readsSinceKey, string(at)) }); err != nil {
		return err
	}
	s.forgetSetting(readsSinceKey)
	return nil
}

// readsSince 是从什么时候开始记的，还没开始是零值。
func (s *Service) readsSince(ctx context.Context) (at time.Time, err error) {
	v, err := s.setting(ctx, readsSinceKey)
	if err != nil || v == "" {
		return at, err
	}
	if json.Unmarshal([]byte(v), &at) != nil {
		return time.Time{}, nil // 看不懂就当作没有，重新记
	}
	return at, nil
}

// ReadState 是一个人把几个主题各读到了哪里，列表和帖子页用。nil 是没登录：什么都不标。
type ReadState struct {
	user   int
	since  time.Time   // 这以后发的才标"还没看过"
	floors map[int]int // 主题 ID → 读到第几层
}

// ReadsOf 查 u 把 ts 里的主题各读到了第几层。没登录时返回 nil。
func (s *Service) ReadsOf(ctx context.Context, u *ent.User, ts ...*ent.Thread) (*ReadState, error) {
	if u == nil {
		return nil, nil
	}
	begin, err := s.readsSince(ctx)
	if err != nil {
		return nil, err
	}
	now := s.Now()
	if begin.IsZero() {
		begin = now // 刚升级上来，还没开始记
	}
	st := &ReadState{user: u.ID, since: now.Add(-freshThread), floors: map[int]int{}}
	for _, at := range []time.Time{begin, u.CreatedAt} {
		if at.After(st.since) {
			st.since = at
		}
	}
	if len(ts) == 0 {
		return st, nil
	}
	ids := make([]int, len(ts))
	for i, t := range ts {
		ids[i] = t.ID
	}
	// 先看内存里的再查数据库：反过来的话，正好在中间存进去的两边都看不到。
	s.reads.mu.Lock()
	for _, id := range ids {
		k := readKey{u.ID, id}
		if f := max(s.reads.pending[k], s.reads.saving[k]); f > 0 {
			st.floors[id] = f
		}
	}
	s.reads.mu.Unlock()
	rows, err := s.db.ThreadRead.Query().Where(threadread.UserID(u.ID), threadread.ThreadIDIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, x := range rows {
		st.floors[x.ThreadID] = max(st.floors[x.ThreadID], x.Floor)
	}
	return st, nil
}

// At 是读到了第几层，没打开过是 0。
func (r *ReadState) At(t *ent.Thread) int {
	if r == nil {
		return 0
	}
	return min(r.floors[t.ID], t.ReplyCount+1)
}

// Unread 是后面还有几层没看过。没打开过的是 0（那是 Unseen）。
func (r *ReadState) Unread(t *ent.Thread) int {
	if at := r.At(t); at > 0 {
		return t.ReplyCount + 1 - at
	}
	return 0
}

// Unseen 表示这个主题还没打开过，要标出来。太早的、刚开始记以前的、自己发的不标。
func (r *ReadState) Unseen(t *ent.Thread) bool {
	return r != nil && r.floors[t.ID] == 0 && t.AuthorID != r.user && t.CreatedAt.After(r.since)
}

// Done 表示看完了，也没有新回复。
func (r *ReadState) Done(t *ent.Thread) bool { return r.At(t) == t.ReplyCount+1 }

// Next 是打开主题时该从第几层看起：没看完的接着看，没打开过的、看完了的从头看，是 1。
func (r *ReadState) Next(t *ent.Thread) int {
	if at := r.At(t); at > 0 && at <= t.ReplyCount {
		return at + 1
	}
	return 1
}
