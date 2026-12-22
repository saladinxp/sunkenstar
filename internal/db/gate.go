package db

import (
	"context"
	"reflect"
	"sync"
	"time"

	entgo "entgo.io/ent"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/say"
)

// ErrFrozen 表示论坛正在切换到新服务器（或者已经搬走了），数据库暂时不接受写入。
var ErrFrozen = say.New("论坛正在切换服务器，暂时不能写入")

// Gate 管住通过 Ent 写数据库的操作，同步转移切换时用：冻结以后新的写入直接返回 ErrFrozen，
// Freeze 等已经开始的写入做完（事务提交或回滚）才返回。这样冻结以后数据库里的内容就不会再变，
// 新站同步完最后一点变化、逐表核对，看到的就是最终的样子。
//
// 不写变更日志的会话、邮件令牌和通知不管：冻结期间照样能看帖子、标记通知已读。
// 它们在切换时整表核对一遍，冻结以后的这点改动跟不过去也不要紧。
type Gate struct {
	mu     sync.Mutex
	frozen bool
	active int              // 正在写的操作：单条写入，或者已经写过的事务
	txs    map[uintptr]bool // 已经占了名额的事务
}

// Frozen 表示现在是否冻结着。nil 表示没有闸门（测试里直接建的客户端），总是 false。
func (g *Gate) Frozen() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.frozen
}

// Active 是正在进行的写入数。
func (g *Gate) Active() int {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.active
}

// Freeze 冻结写入，等已经开始的写入做完。ctx 先结束时返回错误，这时仍然是冻结的，由调用方决定要不要 Thaw。
func (g *Gate) Freeze(ctx context.Context) error {
	if g == nil {
		return say.New("没有写入闸门")
	}
	g.mu.Lock()
	g.frozen = true
	g.mu.Unlock()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		if n := g.Active(); n == 0 {
			return nil
		} else if ctx.Err() != nil {
			return say.Errorf("还有 %d 个写入没做完：%w", n, ctx.Err())
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

// Thaw 恢复写入。
func (g *Gate) Thaw() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.frozen = false
	g.mu.Unlock()
}

func (g *Gate) enter() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.frozen {
		return ErrFrozen
	}
	g.active++
	return nil
}

func (g *Gate) exit() {
	g.mu.Lock()
	g.active--
	g.mu.Unlock()
}

// holdTx 让事务第一次写数据时占一个名额，提交或回滚时放掉。冻结前已经写过的事务可以接着写完；
// 冻结以后才开始写的事务直接失败，回滚以后什么都没留下。
func (g *Gate) holdTx(tx *ent.Tx) error {
	key := txKey(tx)
	g.mu.Lock()
	if key != 0 && g.txs[key] {
		g.mu.Unlock()
		return nil
	}
	if g.frozen {
		g.mu.Unlock()
		return ErrFrozen
	}
	g.active++
	if key != 0 {
		if g.txs == nil {
			g.txs = map[uintptr]bool{}
		}
		g.txs[key] = true
	}
	g.mu.Unlock()

	var once sync.Once
	release := func() {
		once.Do(func() {
			g.mu.Lock()
			g.active--
			if key != 0 {
				delete(g.txs, key)
			}
			g.mu.Unlock()
		})
	}
	tx.OnCommit(func(next ent.Committer) ent.Committer {
		return ent.CommitFunc(func(ctx context.Context, tx *ent.Tx) error {
			defer release()
			return next.Commit(ctx, tx)
		})
	})
	tx.OnRollback(func(next ent.Rollbacker) ent.Rollbacker {
		return ent.RollbackFunc(func(ctx context.Context, tx *ent.Tx) error {
			defer release()
			return next.Rollback(ctx, tx)
		})
	})
	return nil
}

// Hold 让事务 tx 占一个写入名额，提交或回滚时放掉；冻结时返回 ErrFrozen。
// 用原始 SQL 写数据的事务（不经过 Ent 的钩子）在写之前调用。
func (g *Gate) Hold(tx *ent.Tx) error {
	if g == nil {
		return nil
	}
	return g.holdTx(tx)
}

// txKey 认出是哪个事务。Ent 每次从变更取事务都新建一个 *ent.Tx，同一个事务的这些对象共用底层的驱动，
// 拿驱动的地址当标识。取不到时返回 0：这个事务的每次写入各占一个名额，提交时一起放掉，结果一样。
func txKey(tx *ent.Tx) uintptr {
	v := reflect.ValueOf(tx).Elem().FieldByName("config")
	if !v.IsValid() {
		return 0
	}
	v = v.FieldByName("driver")
	if !v.IsValid() || v.Kind() != reflect.Interface || v.IsNil() {
		return 0
	}
	if v = v.Elem(); v.Kind() != reflect.Pointer {
		return 0
	}
	return v.Pointer()
}

func (g *Gate) hook() entgo.Hook {
	type txGetter interface {
		Tx() (*ent.Tx, error)
	}
	return func(next entgo.Mutator) entgo.Mutator {
		return entgo.MutateFunc(func(ctx context.Context, m entgo.Mutation) (entgo.Value, error) {
			if skipChangeLog[m.Type()] {
				return next.Mutate(ctx, m)
			}
			if tg, ok := m.(txGetter); ok {
				if tx, err := tg.Tx(); err == nil {
					if err := g.holdTx(tx); err != nil {
						return nil, err
					}
					return next.Mutate(ctx, m)
				}
			}
			if err := g.enter(); err != nil {
				return nil, err
			}
			defer g.exit()
			return next.Mutate(ctx, m)
		})
	}
}

var gates sync.Map // *ent.Client → *Gate

// WriteGate 返回 Open 给这个客户端装的写入闸门；不是 Open 打开的客户端返回 nil（nil 闸门的方法都能调用）。
func WriteGate(c *ent.Client) *Gate {
	if g, ok := gates.Load(c); ok {
		return g.(*Gate)
	}
	return nil
}
