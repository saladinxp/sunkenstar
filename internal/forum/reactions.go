package forum

import (
	"context"
	"errors"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/reaction"
)

// ReactionKind 是一种表情回应。Key 对应 i18n 里的 reaction.<key>。
type ReactionKind struct{ Emoji, Key string }

// ReactionKinds 是可用的表情回应，顺序就是显示顺序。以后做自定义表情时改成从数据库读。
var ReactionKinds = []ReactionKind{
	{"👍", "like"},
	{"😂", "lol"},
	{"🍉", "melon"},
	{"🔥", "fire"},
	{"😮", "wow"},
}

func reactionKey(emoji string) (string, bool) {
	for _, k := range ReactionKinds {
		if k.Emoji == emoji {
			return k.Key, true
		}
	}
	return "", false
}

// ReactionCount 是某层楼某个表情的统计。
type ReactionCount struct {
	ReactionKind
	Count int
	Mine  bool // 当前用户是否点过
}

var errAlreadyReacted = errors.New("already reacted")

// ToggleReaction 点或取消表情回应，返回这层楼。
func (s *Service) ToggleReaction(ctx context.Context, u *ent.User, postID int, emoji string) (*ent.Post, error) {
	return s.react(ctx, u, postID, emoji, nil)
}

// SetReaction 点上（on）或者取消一个表情回应，已经是这样时什么都不变。接口用它：程序没收到回应会原样再发一遍，
// 用 ToggleReaction 的话第二遍就变成取消了。
func (s *Service) SetReaction(ctx context.Context, u *ent.User, postID int, emoji string, on bool) (*ent.Post, error) {
	return s.react(ctx, u, postID, emoji, &on)
}

// react 是上面两个共用的部分。want 是空的表示换成相反的。
func (s *Service) react(ctx context.Context, u *ent.User, postID int, emoji string, want *bool) (*ent.Post, error) {
	if err := s.CheckWrite(u); err != nil {
		return nil, err
	}
	userID := u.ID
	if _, ok := reactionKey(emoji); !ok {
		return nil, FormError{"emoji": "err.forbidden"}
	}
	var p *ent.Post
	err := s.txTurn(ctx, post.Table, postID, func(tx *ent.Tx) error {
		var t *ent.Thread
		var err error
		if p, t, err = s.postAndThread(ctx, tx, postID, u); err != nil {
			return err
		}
		if p.DeletedAt != nil || t.DeletedAt != nil {
			return ErrNotFound
		}
		existing, err := tx.Reaction.Query().
			Where(reaction.PostID(postID), reaction.UserID(userID), reaction.Emoji(emoji)).
			Only(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		if want != nil && *want == (err == nil) {
			return nil // 已经是这样了
		}
		delta := 1
		if err == nil {
			if err := tx.Reaction.DeleteOne(existing).Exec(ctx); err != nil {
				return err
			}
			delta = -1
		} else {
			err := tx.Reaction.Create().SetPostID(postID).SetUserID(userID).SetEmoji(emoji).SetCreatedAt(s.Now()).Exec(ctx)
			if ent.IsConstraintError(err) {
				return errAlreadyReacted // 连点两下时的并发情况，当作已经点过
			}
			if err != nil {
				return err
			}
		}
		if delta > 0 {
			if err := s.reactionBadges(ctx, tx, p, userID); err != nil {
				return err
			}
			s.tell(tx, HookReact, Event{ThreadID: t.ID, Floor: p.Floor, ActorID: userID, Text: emoji})
		}
		return tx.Thread.UpdateOneID(t.ID).
			AddReactionCount(delta).
			SetHotScore(HotScore(t.ReplyCount, max(0, t.ReactionCount+delta), t.CreatedAt, s.Now())).
			Exec(ctx)
	})
	if errors.Is(err, errAlreadyReacted) {
		return s.db.Post.Get(ctx, postID)
	}
	return p, err
}

// ReactionSummary 统计一批楼层的表情回应。viewerID 为 0 表示游客。
func (s *Service) ReactionSummary(ctx context.Context, postIDs []int, viewerID int) (map[int][]ReactionCount, error) {
	out := make(map[int][]ReactionCount, len(postIDs))
	if len(postIDs) == 0 {
		return out, nil
	}
	var rows []struct {
		PostID int    `json:"post_id"`
		Emoji  string `json:"emoji"`
		Count  int    `json:"count"`
	}
	if err := s.db.Reaction.Query().
		Where(reaction.PostIDIn(postIDs...)).
		GroupBy(reaction.FieldPostID, reaction.FieldEmoji).
		Aggregate(ent.Count()).
		Scan(ctx, &rows); err != nil {
		return nil, err
	}
	type pe struct {
		post  int
		emoji string
	}
	counts := make(map[pe]int, len(rows))
	for _, r := range rows {
		counts[pe{r.PostID, r.Emoji}] = r.Count
	}
	mine := map[pe]bool{}
	if viewerID != 0 {
		own, err := s.db.Reaction.Query().
			Where(reaction.PostIDIn(postIDs...), reaction.UserID(viewerID)).
			Select(reaction.FieldPostID, reaction.FieldEmoji).
			All(ctx)
		if err != nil {
			return nil, err
		}
		for _, r := range own {
			mine[pe{r.PostID, r.Emoji}] = true
		}
	}
	for _, id := range postIDs {
		for _, k := range ReactionKinds {
			if n := counts[pe{id, k.Emoji}]; n > 0 {
				out[id] = append(out[id], ReactionCount{ReactionKind: k, Count: n, Mine: mine[pe{id, k.Emoji}]})
			}
		}
	}
	return out, nil
}
