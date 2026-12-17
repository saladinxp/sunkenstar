package forum

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"strconv"
	"sync"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/threadview"
)

// ---- 主题被看过多少次 ----
//
// 和访问统计一样，数在内存里，每分钟往数据库写一次。同一个人半小时里反复打开同一个主题（刷新、翻页）只算一次。
// 认人用的是加了随机盐的哈希，只在内存里，半小时换一次盐，不存。

const (
	viewWindow = 30 * time.Minute
	viewSeen   = 200_000 // 半小时里最多记这么多个"谁看过哪个主题"，再多就从头记：多算几次不要紧，不能把内存撑大
)

type threadViews struct {
	mu      sync.Mutex
	since   time.Time
	salt    [16]byte
	seen    map[uint64]struct{}
	pending map[int]int
	save    sync.Mutex // 同时只有一个在存
}

// See 记一次打开主题。who 和 Visit 的一样：登录了的按账号认。
func (s *Service) See(threadID, userID int, who string) {
	v := &s.views
	now := s.Now()
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.seen == nil || now.Sub(v.since) >= viewWindow || now.Before(v.since) || len(v.seen) >= viewSeen {
		v.since, v.seen = now, map[uint64]struct{}{}
		_, _ = rand.Read(v.salt[:]) // 不会失败
	}
	if userID > 0 {
		who = "u" + strconv.Itoa(userID)
	}
	h := sha256.New()
	h.Write(v.salt[:])
	h.Write([]byte(strconv.Itoa(threadID) + "\n" + who))
	k := binary.BigEndian.Uint64(h.Sum(nil))
	if _, ok := v.seen[k]; ok {
		return
	}
	v.seen[k] = struct{}{}
	if v.pending == nil {
		v.pending = map[int]int{}
	}
	v.pending[threadID]++
}

// SaveViews 把数到的加进数据库。没有新的就什么都不做；正在切换服务器时先留着。
func (s *Service) SaveViews(ctx context.Context) error {
	if s.gate.Frozen() {
		return nil
	}
	v := &s.views
	v.save.Lock()
	defer v.save.Unlock()
	v.mu.Lock()
	todo := v.pending
	v.pending = nil
	v.mu.Unlock()
	if len(todo) == 0 {
		return nil
	}
	ids := make([]int, 0, len(todo))
	for id := range todo {
		ids = append(ids, id)
	}
	slices.Sort(ids) // 总是同样的先后，不会和别的事务互相等
	for part := range slices.Chunk(ids, 500) {
		if err := s.addViews(ctx, part, todo); err != nil {
			// 没存进去的放回去，下次再存
			v.mu.Lock()
			if v.pending == nil {
				v.pending = map[int]int{}
			}
			for _, id := range ids {
				if n, ok := todo[id]; ok {
					v.pending[id] += n
				}
			}
			v.mu.Unlock()
			return err
		}
		for _, id := range part {
			delete(todo, id)
		}
	}
	return nil
}

func (s *Service) addViews(ctx context.Context, ids []int, n map[int]int) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		have, err := tx.ThreadView.Query().Where(threadview.ThreadIDIn(ids...)).Select(threadview.FieldThreadID).Ints(ctx)
		if err != nil {
			return err
		}
		known := make(map[int]bool, len(have))
		for _, id := range have {
			known[id] = true
		}
		var fresh []int
		for _, id := range ids {
			if !known[id] {
				fresh = append(fresh, id)
				continue
			}
			if err := tx.ThreadView.Update().Where(threadview.ThreadID(id)).AddViews(n[id]).Exec(ctx); err != nil {
				return err
			}
		}
		if len(fresh) == 0 {
			return nil
		}
		// 刚看完就从数据库里删掉了的，不加
		if fresh, err = tx.Thread.Query().Where(thread.IDIn(fresh...)).Order(ent.Asc(thread.FieldID)).IDs(ctx); err != nil {
			return err
		}
		add := make([]*ent.ThreadViewCreate, len(fresh))
		for i, id := range fresh {
			add[i] = tx.ThreadView.Create().SetThreadID(id).SetViews(n[id])
		}
		return tx.ThreadView.CreateBulk(add...).Exec(ctx)
	})
}

// ViewsOf 是这个主题被看过多少次，要先用 WithView 查出来。数字明显不全时（比回复还少：升级以前没有数过）是 0，不显示。
func ViewsOf(t *ent.Thread) int {
	if t == nil || t.Edges.View == nil || t.Edges.View.Views <= t.ReplyCount {
		return 0
	}
	return t.Edges.View.Views
}
