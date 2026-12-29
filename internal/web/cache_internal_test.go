package web

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// older 把一份缓存往前挪，装作过了这么久。
func (c *cache[K, V]) older(key K, d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[key].at = c.m[key].at.Add(-d)
}

func TestCache(t *testing.T) {
	ctx := context.Background()
	var n atomic.Int32
	count := func(context.Context) (int32, error) { return n.Add(1), nil }
	c := newCache[string, int32](time.Minute, 3, 2)
	want := func(what, key string, v int32) {
		t.Helper()
		if got, err := c.get(ctx, key, count); got != v || err != nil {
			t.Fatalf("%s：%d %v，应该是 %d", what, got, err, v)
		}
	}
	want("第一次要算", "a", 1)
	want("没过期用存着的", "a", 1)

	// 算得快的过期了就等新的。
	c.older("a", 61*time.Second)
	want("快的不给旧的", "a", 2)
	// 算得慢的（装作花了 0.2 秒）过期了：先给旧的，后台算好以后给新的。
	c.m["a"].cost = 200 * time.Millisecond
	c.older("a", 61*time.Second)
	want("慢的先给旧的", "a", 2)
	for i := 0; n.Load() < 3 && i < 200; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	for i := 0; ; i++ {
		if v, _ := c.get(ctx, "a", count); v == 3 {
			break
		} else if i > 200 {
			t.Fatal("后台应该算好新的了")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// 旧过了头：等新的。
	c.m["a"].cost = 200 * time.Millisecond
	c.older("a", 3*time.Minute)
	want("太旧了要等新的", "a", 4)
	// forget 以后重算。
	c.forget()
	want("扔掉以后重算", "a", 5)

	// expire 以后：算得慢的先给旧的，后台重算；算得快的马上重算。
	c.m["a"].cost = 200 * time.Millisecond
	c.expire()
	want("慢的过期了先给旧的", "a", 5)
	for i := 0; ; i++ {
		if v, _ := c.get(ctx, "a", count); v == 6 {
			break
		} else if i > 200 {
			t.Fatal("过期以后后台应该算好新的")
		}
		time.Sleep(5 * time.Millisecond)
	}
	c.expire()
	want("快的过期了马上重算", "a", 7)

	// 满了扔最旧的。
	c.older("a", time.Second)
	want("b", "b", 8)
	want("c", "c", 9)
	c.mu.Lock()
	_, a := c.m["a"]
	size := len(c.m)
	c.mu.Unlock()
	if a || size != 2 {
		t.Fatalf("应该扔掉最旧的 a，剩 2 份：%v %d", a, size)
	}

	// 算得慢的隔久一点再算：花了 10 秒的，8 分钟以内都不重算。
	c.m["c"].cost = 10 * time.Second
	c.older("c", 8*time.Minute)
	want("慢的不急着重算", "c", 9)
	if c.m["c"].busy != nil {
		t.Fatal("还没到时候，不该重算")
	}

	// 出错不存，崩溃也只算出错，不会让程序退出。
	bad := errors.New("坏了")
	if _, err := c.get(ctx, "x", func(context.Context) (int32, error) { return 0, bad }); err != bad {
		t.Fatalf("应该把错误带出来：%v", err)
	}
	if _, err := c.get(ctx, "x", func(context.Context) (int32, error) { panic("炸了") }); err == nil || !strings.Contains(err.Error(), "炸了") {
		t.Fatalf("崩溃应该变成错误：%v", err)
	}
	want("出过错的下次再算", "x", 10)
}

func TestCacheTogether(t *testing.T) {
	ctx := context.Background()
	c := newCache[int, int](time.Minute, 3, 10)
	var n atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	slow := func(ctx context.Context) (int, error) {
		if n.Add(1) == 1 {
			close(started)
		}
		<-release
		return int(n.Load()), ctx.Err()
	}

	// 一起来的只算一次；先来的人走了，不影响别人。
	leave, cancel := context.WithCancel(ctx)
	gone := make(chan error)
	go func() {
		_, err := c.get(leave, 1, slow)
		gone <- err
	}()
	<-started
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if v, err := c.get(ctx, 1, slow); v != 1 || err != nil {
				t.Errorf("等着的人：%d %v", v, err)
			}
		})
	}
	cancel()
	if err := <-gone; !errors.Is(err, context.Canceled) {
		t.Fatalf("走了的人马上放手：%v", err)
	}
	close(release)
	wg.Wait()
	if n.Load() != 1 {
		t.Fatalf("只该算一次，算了 %d 次", n.Load())
	}

	// 算到一半被 forget：这一份不能存，也不能给等着的人，要重算。
	started, release = make(chan struct{}), make(chan struct{})
	var hidden atomic.Bool
	var calls atomic.Int32
	load := func(context.Context) (int, error) {
		saw := hidden.Load()
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		if saw {
			return 0, nil
		}
		return 99, nil
	}
	got := make(chan int)
	go func() {
		v, _ := c.get(ctx, 2, load)
		got <- v
	}()
	<-started
	hidden.Store(true)
	c.forget()
	close(release)
	if v := <-got; v != 0 {
		t.Fatalf("拿到了 forget 之前算的：%d", v)
	}
	if v, _ := c.get(ctx, 2, load); v != 0 || calls.Load() != 2 {
		t.Fatalf("存下来的应该是后来算的：%d，算了 %d 次", v, calls.Load())
	}
}

// edit 只改存着的那一份，不重算；正在算的，算完照着改。
func TestCacheEdit(t *testing.T) {
	ctx := context.Background()
	c := newCache[string, []int](time.Minute, 3, 10)
	var runs atomic.Int32
	list := func(context.Context) ([]int, error) { runs.Add(1); return []int{1, 2, 3}, nil }
	drop := func(id int) func([]int) ([]int, bool) {
		return func(v []int) ([]int, bool) {
			i := slices.Index(v, id)
			if i < 0 {
				return v, false
			}
			return slices.Concat(v[:i], v[i+1:]), true
		}
	}
	old, _ := c.get(ctx, "a", list)
	c.edit(drop(9))
	if got, _ := c.get(ctx, "a", list); !slices.Equal(got, []int{1, 2, 3}) || runs.Load() != 1 {
		t.Fatalf("不在里面的不用重算：%v，算了 %d 次", got, runs.Load())
	}

	// 算得慢的：马上就没有了，不用等；后台另算一份
	c.m["a"].cost = time.Second
	release := make(chan bool)
	slow := func(context.Context) ([]int, error) { <-release; runs.Add(1); return []int{1, 2, 3}, nil }
	c.edit(drop(2))
	if got, _ := c.get(ctx, "a", slow); !slices.Equal(got, []int{1, 3}) {
		t.Fatalf("应该拿掉 2：%v", got)
	}
	if !slices.Equal(old, []int{1, 2, 3}) {
		t.Fatalf("别人拿着的那份不能动：%v", old)
	}
	// 后台那一份是删之前就开始算的，算出来还带着 3，也要拿掉
	c.edit(drop(3))
	close(release)
	for i := 0; ; i++ {
		got, _ := c.get(ctx, "a", list)
		if slices.Contains(got, 3) {
			t.Fatalf("删掉的又回来了：%v", got)
		}
		if runs.Load() >= 2 && slices.Equal(got, []int{1, 2}) {
			break
		}
		if i > 200 {
			t.Fatalf("后台应该算好了：%v，算了 %d 次", got, runs.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// 等不及的先走，后台接着算，下次来就有了；算的时候出的错照样说。
func TestCacheSoon(t *testing.T) {
	c := newCache[string, int](time.Minute, 10, 5)
	open := make(chan struct{})
	slow := func(context.Context) (int, error) { <-open; return 7, nil }
	for range 2 {
		if v, ok, err := c.soon(t.Context(), "a", 5*time.Millisecond, slow); v != 0 || ok || err != nil {
			t.Fatalf("还没算好：%d %v %v", v, ok, err)
		}
	}
	close(open)
	if v, err := c.get(t.Context(), "a", nil); v != 7 || err != nil { // 用的是刚才那一次算的
		t.Fatal(v, err)
	}
	if v, ok, err := c.soon(t.Context(), "a", time.Minute, nil); v != 7 || !ok || err != nil {
		t.Fatal(v, ok, err)
	}
	bad := errors.New("坏了")
	if _, ok, err := c.soon(t.Context(), "b", time.Minute, func(context.Context) (int, error) { return 0, bad }); ok || !errors.Is(err, bad) {
		t.Fatal(ok, err)
	}
}
