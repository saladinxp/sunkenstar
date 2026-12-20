package forum

import (
	"context"
	"slices"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/draw"
	"sunkenstar/internal/ent/drawwinner"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/user"
)

// 抽楼层：楼主或版主从回复里随机抽几层（"回复本帖，周五抽三楼送书"）。
// 可以只算某一层以前的回复、每人只算一次、不算楼主自己的回复。结果公开显示在 1 楼下面，谁抽的、什么时候、
// 按什么条件、从多少层里抽的都写着；抽了不能撤销，再抽一次也会留下记录，想"抽到满意为止"大家都看得见。
// 随机数用 crypto/rand。被抽中的人收到通知。

const (
	MaxDrawCount = 50 // 一次最多抽几层
	MaxDraws     = 20 // 一个主题最多抽几次
)

// DrawInput 是抽楼时填的条件。
type DrawInput struct {
	Count      int
	MaxFloor   int  // 只从这一层以前的回复里抽；0 表示到最新的一层，填得比最新的还大时也按最新的算
	OnePerUser bool // 每人只算一次（一个人回了好几层时，算他最早的那层）
	SkipAuthor bool // 不算楼主自己的回复
}

// CanDraw 表示 u 能在主题 t 里抽楼：楼主或管得了这个版块的版主，主题没删。
func CanDraw(u *ent.User, t *ent.Thread) bool {
	return u != nil && t != nil && t.DeletedAt == nil && (u.ID == t.AuthorID || CanModerateThread(u, t))
}

type drawCand struct{ postID, floor, userID int }

// Draw 在主题 threadID 里抽楼。条件不对、没有符合条件的回复、抽的次数到了上限时返回 FormError。
func (s *Service) Draw(ctx context.Context, actor *ent.User, threadID int, in DrawInput) (*ent.Draw, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	if err := s.CheckWrite(actor); err != nil {
		return nil, err
	}
	var d *ent.Draw
	err := s.tx(ctx, func(tx *ent.Tx) error {
		t, err := s.threadTx(ctx, tx, threadID, actor)
		if err != nil {
			return err
		}
		if t.DeletedAt != nil {
			return ErrNotFound
		}
		if !CanDraw(actor, t) {
			return ErrForbidden
		}
		fe := FormError{}
		if in.Count < 1 || in.Count > MaxDrawCount {
			fe["count"] = "err.draw_count"
		}
		latest := t.ReplyCount + 1
		maxFloor := in.MaxFloor
		switch {
		case maxFloor == 0 || maxFloor > latest:
			maxFloor = latest
		case maxFloor < 2:
			fe["max_floor"] = "err.draw_floor"
		}
		n, err := tx.Draw.Query().Where(draw.ThreadID(t.ID)).Count(ctx)
		if err != nil {
			return err
		}
		if n >= MaxDraws {
			fe["draw"] = "err.draw_limit"
		}
		if len(fe) > 0 {
			return fe
		}

		q := tx.Post.Query().Where(post.ThreadID(t.ID), post.FloorGTE(2), post.FloorLTE(maxFloor), post.DeletedAtIsNil(),
			post.HasAuthorWith(user.DeletedAtIsNil())) // 注销了的人抽中也没用
		if in.SkipAuthor {
			q.Where(post.AuthorIDNEQ(t.AuthorID))
		}
		ps, err := q.Order(ent.Asc(post.FieldFloor)).Select(post.FieldID, post.FieldFloor, post.FieldAuthorID).All(ctx)
		if err != nil {
			return err
		}
		var cands []drawCand
		seen := map[int]bool{}
		for _, p := range ps {
			if in.OnePerUser {
				if seen[p.AuthorID] {
					continue
				}
				seen[p.AuthorID] = true
			}
			cands = append(cands, drawCand{p.ID, p.Floor, p.AuthorID})
		}
		if len(cands) == 0 {
			return FormError{"draw": "err.draw_none"}
		}

		// 洗牌只洗前 k 个（Fisher–Yates）：第 i 个从剩下的里面等概率挑。
		k := min(in.Count, len(cands))
		for i := range k {
			j := i + s.randN(len(cands)-i)
			cands[i], cands[j] = cands[j], cands[i]
		}
		won := cands[:k]

		now := s.Now()
		d, err = tx.Draw.Create().
			SetThreadID(t.ID).SetUserID(actor.ID).SetCount(in.Count).SetMaxFloor(maxFloor).
			SetOnePerUser(in.OnePerUser).SetSkipAuthor(in.SkipAuthor).SetCandidates(len(cands)).
			SetCreatedAt(now).
			Save(ctx)
		if err != nil {
			return err
		}
		bulk := make([]*ent.DrawWinnerCreate, len(won))
		for i, w := range won {
			bulk[i] = tx.DrawWinner.Create().
				SetDrawID(d.ID).SetPostID(w.postID).SetUserID(w.userID).SetFloor(w.floor).SetPosition(i)
		}
		if err := tx.DrawWinner.CreateBulk(bulk...).Exec(ctx); err != nil {
			return err
		}
		for _, w := range won {
			if t.Anonymous {
				break // 匿名主题里不发欧皇（见 postBadges）
			}
			if err := s.award(ctx, tx, w.userID, BadgeLucky, w.postID, now); err != nil {
				return err
			}
		}

		// 通知被抽中的人（抽的人自己除外）。通知挂在他被抽中的那层楼上；那层楼原来有通知（比如有人评论）时换成这条。
		var nb []*ent.NotificationCreate
		var uids []int
		for _, w := range won {
			if w.userID == actor.ID {
				continue
			}
			uids = append(uids, w.userID)
			nb = append(nb, tx.Notification.Create().
				SetUserID(w.userID).SetActorID(actor.ID).SetPostID(w.postID).
				SetKind(notification.KindDraw).SetCreatedAt(now))
		}
		if len(nb) == 0 {
			return nil
		}
		slices.Sort(uids)
		s.emit(tx, Event{Kind: EventNotify, ActorID: actor.ID, Users: slices.Compact(uids)})
		return tx.Notification.CreateBulk(nb...).
			OnConflictColumns(notification.FieldUserID, notification.FieldPostID).
			Update(func(u *ent.NotificationUpsert) {
				u.UpdateActorID().UpdateKind().UpdateCreatedAt().ClearCommentID().ClearReadAt()
			}).
			Exec(ctx)
	})
	if err != nil {
		return nil, err
	}
	return d, nil
}

// Draws 是主题 threadID 抽过的楼，先抽的在前。每次带着抽的人，被抽中的楼层按楼层号排，带着楼层的作者。
func (s *Service) Draws(ctx context.Context, threadID int) ([]*ent.Draw, error) {
	return s.db.Draw.Query().Where(draw.ThreadID(threadID)).
		WithUser().
		WithWinners(func(q *ent.DrawWinnerQuery) {
			q.WithUser().Order(ent.Asc(drawwinner.FieldFloor))
		}).
		Order(ent.Asc(draw.FieldCreatedAt), ent.Asc(draw.FieldID)).
		All(ctx)
}

// DrawnPosts 是主题 threadID 里被抽中过的楼层（楼层 ID 的集合），帖子页给这些楼层标上"抽中"。
func (s *Service) DrawnPosts(ctx context.Context, threadID int) (map[int]bool, error) {
	ids, err := s.db.DrawWinner.Query().
		Where(drawwinner.HasDrawWith(draw.ThreadID(threadID))).
		Select(drawwinner.FieldPostID).Ints(ctx)
	if err != nil {
		return nil, err
	}
	m := make(map[int]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m, nil
}
