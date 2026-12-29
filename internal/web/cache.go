package web

import (
	"context"
	"fmt"
	"runtime/debug"
	"sync"
	"time"
)

// cache 存对谁都一样、算起来又费事的东西：社区数字、排行榜、今日看点、游客看的列表页。
//
//   - 过期了就重算。算得快的（不到 quick）等一下新的就好；算得慢的先给旧的，后台重算一份，不让访客等着，
//     旧过了头（fresh 的 stale 倍）才等新的。小站都算得快，不会看到过期的东西。
//   - 同一个键同时只算一次，别的人等它的结果。
//   - 算得越慢，隔得越久：至少隔算一次所花时间的 costTimes 倍。几百万楼的站数一遍全站要两秒，
//     不该每分钟都数；小站算得快，照 ttl 来。站长不用自己调。
type cache[K comparable, V any] struct {
	ttl   time.Duration
	stale int // 旧到 fresh 的几倍就不能再给了
	max   int // 最多存几份

	mu  sync.Mutex
	m   map[K]*cached[V]
	gen int // forget 一次加一：之前开始算的结果不要了
}

type cached[V any] struct {
	val  V
	at   time.Time     // 什么时候算完的；零值表示还没有
	cost time.Duration // 算了多久
	busy *call[V]      // 正在算
}

type call[V any] struct {
	done  chan struct{}
	val   V
	err   error
	gen   int
	edits []func(V) (V, bool) // 算的时候有人 edit 过，算完照着改
}

const (
	costTimes = 50
	maxFresh  = 15 * time.Minute
	quick     = 100 * time.Millisecond
	cacheWait = 5 * time.Minute // 重算最多花多久
)

func newCache[K comparable, V any](ttl time.Duration, stale, max int) *cache[K, V] {
	return &cache[K, V]{ttl: ttl, stale: stale, max: max, m: map[K]*cached[V]{}}
}

// tooOld 表示这一份太旧，不能再给人看了（或者还没有）。
func (c *cache[K, V]) tooOld(e *cached[V]) bool {
	limit := c.fresh(e)
	if e.cost >= quick {
		limit *= time.Duration(c.stale)
	}
	return e.at.IsZero() || time.Since(e.at) >= limit
}

// fresh 是这一份多久以内不用重算。
func (c *cache[K, V]) fresh(e *cached[V]) time.Duration {
	return max(c.ttl, min(costTimes*e.cost, maxFresh))
}

// get 返回 key 的那一份，没有就用 fn 算。fn 拿到的 ctx 带着请求里的值（语言之类），但不会因为这个访客走了而取消：
// 算出来的是给大家用的。
func (c *cache[K, V]) get(ctx context.Context, key K, fn func(context.Context) (V, error)) (V, error) {
	var zero V
	for {
		c.mu.Lock()
		e := c.m[key]
		if e == nil {
			c.trim()
			e = &cached[V]{}
			c.m[key] = e
		}
		if !c.tooOld(e) {
			val := e.val
			if time.Since(e.at) >= c.fresh(e) && e.busy == nil {
				c.start(ctx, key, e, fn)
			}
			c.mu.Unlock()
			return val, nil
		}
		if e.busy == nil {
			c.start(ctx, key, e, fn)
		}
		b := e.busy
		c.mu.Unlock()

		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-b.done:
		}
		if b.err != nil {
			return zero, b.err
		}
		c.mu.Lock()
		ok := b.gen == c.gen
		c.mu.Unlock()
		if ok {
			return b.val, nil
		}
		// 算的时候被 forget 了（比如版块刚改成登录可见），这一份可能带着不该看到的，重算。
	}
}

// soon 和 get 一样，只是最多等 wait：还没算好时 ok 是 false，后台接着算，下次来就有了。
func (c *cache[K, V]) soon(ctx context.Context, key K, wait time.Duration, fn func(context.Context) (V, error)) (val V, ok bool, err error) {
	short, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	val, err = c.get(short, key, fn)
	if err != nil && short.Err() != nil && ctx.Err() == nil {
		return val, false, nil
	}
	return val, err == nil, err
}

// start 开始算一份，调用时要拿着锁。
func (c *cache[K, V]) start(ctx context.Context, key K, e *cached[V], fn func(context.Context) (V, error)) {
	b := &call[V]{done: make(chan struct{}), gen: c.gen}
	e.busy = b
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cacheWait)
	go func() {
		defer cancel()
		start := time.Now()
		defer func() {
			// 不在处理请求的协程里，外层的 recoverPanics 管不到，不接住的话整个程序会退出。
			if v := recover(); v != nil {
				b.err = fmt.Errorf("panic: %v\n%s", v, debug.Stack())
			}
			c.mu.Lock()
			if e.busy == b {
				e.busy = nil
			}
			if b.err == nil {
				for _, fn := range b.edits {
					b.val, _ = fn(b.val)
				}
			}
			switch {
			case b.err == nil && b.gen == c.gen:
				e.val, e.at, e.cost = b.val, time.Now(), time.Since(start)
			case e.at.IsZero() && c.m[key] == e:
				delete(c.m, key)
			}
			c.mu.Unlock()
			close(b.done)
		}()
		b.val, b.err = fn(ctx)
	}()
}

// trim 腾出一个位置，调用时要拿着锁。先扔旧过了头的，还是满的话扔最旧的。
func (c *cache[K, V]) trim() {
	if len(c.m) < c.max {
		return
	}
	var oldest K
	var at time.Time
	found := false
	for k, e := range c.m {
		if e.busy != nil {
			continue
		}
		if c.tooOld(e) {
			delete(c.m, k)
			continue
		}
		if !found || e.at.Before(at) {
			oldest, at, found = k, e.at, true
		}
	}
	if found && len(c.m) >= c.max {
		delete(c.m, oldest)
	}
}

// expire 让所有的都过期：算得快的下次重算；算得慢的先给旧的，后台重算，没有人要等。正在算的算完也不要。
// 旧的给人看见也不要紧的用它（社区数字）；里面有不该再看到的东西，用 forget。
func (c *cache[K, V]) expire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	for _, e := range c.m {
		c.age(e)
	}
}

// age 让 e 刚好过期。调用时要拿着锁。
func (c *cache[K, V]) age(e *cached[V]) {
	if at := time.Now().Add(-c.fresh(e)); at.Before(e.at) {
		e.at = at
	}
}

// edit 改存着的每一份：从榜单里拿掉一个删了的主题，不用整份重算。fn 返回改好的和有没有改，
// 不能动原来那份（可能正有人拿着渲染），要改就复制一份。改了的顺便过期，好把空出来的位置补上；正在算的算完也照着改。
func (c *cache[K, V]) edit(fn func(V) (V, bool)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range c.m {
		if e.busy != nil {
			e.busy.edits = append(e.busy.edits, fn)
		}
		if e.at.IsZero() {
			continue
		}
		if v, changed := fn(e.val); changed {
			e.val = v
			c.age(e)
		}
	}
}

// forget 扔掉所有的，下次重算。正在算的那些算完也不要。
func (c *cache[K, V]) forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	clear(c.m)
}
