package db

import (
	"context"

	entgo "entgo.io/ent"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/changelog"
)

// 不记录变更的实体：会话和邮件令牌是临时数据，变更日志本身也不记。
// 通知改动很频繁（每次打开帖子都可能标记已读），又不是什么要紧的数据，也不记；
// 备份和搬家时通知照样带上，只是以后做增量同步时，同步期间新来的通知不会跟过去。
// 主题被看过多少次、各人读到第几层、没发出去的草稿也一样：一直在变。
var skipChangeLog = map[string]bool{
	ent.TypeChangeLog:    true,
	ent.TypeSession:      true,
	ent.TypePushSub:      true, // 跟着会话走的
	ent.TypeUserToken:    true,
	ent.TypeNotification: true,
	ent.TypeThreadView:   true,
	ent.TypeThreadRead:   true,
	ent.TypeDraft:        true, // 写的时候几秒存一次
	ent.TypeLinkCard:     true, // 丢了会再抓
	ent.TypePic:          true, // 丢了会从正文里再找出来
	ent.TypeHookJob:      true, // 排上几秒就发出去删掉了
	ent.TypeFootprint:    true, // 谁在哪个浏览器上登录着，一直在变
	ent.TypeSameCheck:    true, // 今天查过几次，过两天就删
}

// changeLogHook 在每次增删改之后写一条 change_logs 记录。
// 它用的是"变更所在的客户端"：变更在事务里时，日志也写在同一个事务里，要么都成功，要么都回滚。
// 所以业务代码里的写操作都应该放在事务里（见 forum.Service.tx）。
func changeLogHook() entgo.Hook {
	type idsGetter interface {
		IDs(context.Context) ([]int, error)
	}
	type idGetter interface{ ID() (int, bool) }
	type clientGetter interface{ Client() *ent.Client }

	return func(next entgo.Mutator) entgo.Mutator {
		return entgo.MutateFunc(func(ctx context.Context, m entgo.Mutation) (entgo.Value, error) {
			if skipChangeLog[m.Type()] {
				return next.Mutate(ctx, m)
			}
			var op changelog.Op
			switch {
			case m.Op().Is(entgo.OpCreate):
				op = changelog.OpCreate
			case m.Op().Is(entgo.OpUpdate | entgo.OpUpdateOne):
				op = changelog.OpUpdate
			default:
				op = changelog.OpDelete
			}

			// 修改和删除要在执行前取 ID（删除之后就查不到了）。
			var ids []int
			if op != changelog.OpCreate {
				if g, ok := m.(idsGetter); ok {
					var err error
					if ids, err = g.IDs(ctx); err != nil {
						return nil, err
					}
				}
			}

			v, err := next.Mutate(ctx, m)
			if err != nil {
				return v, err
			}

			if op == changelog.OpCreate {
				if g, ok := m.(idGetter); ok {
					if id, ok := g.ID(); ok {
						ids = []int{id}
					}
				}
			}
			cg, ok := m.(clientGetter)
			if !ok || len(ids) == 0 {
				return v, nil
			}
			c := cg.Client()
			builders := make([]*ent.ChangeLogCreate, len(ids))
			for i, id := range ids {
				builders[i] = c.ChangeLog.Create().SetEntity(m.Type()).SetRowID(id).SetOp(op)
			}
			if err := c.ChangeLog.CreateBulk(builders...).Exec(ctx); err != nil {
				return nil, err
			}
			return v, nil
		})
	}
}
