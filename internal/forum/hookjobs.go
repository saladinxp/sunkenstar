package forum

import (
	"context"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/hookjob"
	"sunkenstar/internal/hook"
)

// 排着要发的群通知（hook_jobs 表）。什么时候发、没送到怎么办见 web/webhooks.go，这里只管存取。

const (
	MaxHookJobs = 200            // 一个地址最多排多少条，满了丢最早的
	HookJobKeep = 24 * time.Hour // 排了这么久还没发的不发了：论坛停了几天再开，群里不该冒出一堆几天前的事
)

// QueueHook 给 to 里的每个地址排上一条。to 是地址的编号，和它已经拿去发的最后一条（那些不算排着的）。
// 哪个地址排满了就丢掉它最早的，返回各丢了几条。
func (s *Service) QueueHook(ctx context.Context, to map[string]int, m hook.Message) (dropped map[string]int, err error) {
	err = s.tx(ctx, func(tx *ent.Tx) error {
		dropped = map[string]int{}
		for id, last := range to {
			if err := tx.HookJob.Create().SetHookID(id).SetEvent(m.Event).SetDelivery(m.ID).
				SetPayload(string(m.JSON)).SetMessage(m.Text).SetCreatedAt(s.Now()).Exec(ctx); err != nil {
				return err
			}
			old, err := tx.HookJob.Query().Where(hookjob.HookID(id), hookjob.IDGT(last)).
				Order(hookjob.ByID(entsql.OrderDesc())).Offset(MaxHookJobs).Limit(MaxHookJobs).IDs(ctx)
			if err != nil {
				return err
			}
			if len(old) == 0 {
				continue
			}
			if _, err := tx.HookJob.Delete().Where(hookjob.IDIn(old...)).Exec(ctx); err != nil {
				return err
			}
			dropped[id] = len(old)
		}
		return nil
	})
	return dropped, err
}

// HookJobs 是 hookID 排在 last 后面的前 n 条，按先后。
func (s *Service) HookJobs(ctx context.Context, hookID string, last, n int) ([]*ent.HookJob, error) {
	return s.db.HookJob.Query().Where(hookjob.HookID(hookID), hookjob.IDGT(last)).Order(hookjob.ByID()).Limit(n).All(ctx)
}

// DropHookJobs 删掉 hookID 到 last 为止的（发完了）；last 是 0 就全删掉（地址停用了、删掉了）。
func (s *Service) DropHookJobs(ctx context.Context, hookID string, last int) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		q := tx.HookJob.Delete().Where(hookjob.HookID(hookID))
		if last > 0 {
			q.Where(hookjob.IDLTE(last))
		}
		_, err := q.Exec(ctx)
		return err
	})
}

// ExpireHookJobs 删掉 hookID 排了太久（HookJobKeep）的，返回几条。
func (s *Service) ExpireHookJobs(ctx context.Context, hookID string) (n int, err error) {
	err = s.tx(ctx, func(tx *ent.Tx) error {
		n, err = tx.HookJob.Delete().Where(hookjob.HookID(hookID), hookjob.CreatedAtLT(s.Now().Add(-HookJobKeep))).Exec(ctx)
		return err
	})
	return n, err
}

// HookWaiting 是每个地址还排着几条，没有排着的不在里面。
func (s *Service) HookWaiting(ctx context.Context) (map[string]int, error) {
	var rows []struct {
		HookID string `json:"hook_id"`
		Count  int    `json:"count"`
	}
	if err := s.db.HookJob.Query().GroupBy(hookjob.FieldHookID).Aggregate(ent.Count()).Scan(ctx, &rows); err != nil {
		return nil, err
	}
	out := make(map[string]int, len(rows))
	for _, r := range rows {
		out[r.HookID] = r.Count
	}
	return out, nil
}
