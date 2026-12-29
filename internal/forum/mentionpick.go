package forum

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/comment"
	"sunkenstar/internal/ent/follow"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/user"
)

// 写 @ 时提示名字：打了 @ 就列几个人，点一下补全。
//
// 先是这个帖子里说过话的，再是自己关注的，打了字还不够的从全站找。名字一个字不差的排最前面：
// 帖子里有个"大阿猫"，打的是"阿猫"，要的多半是那个就叫"阿猫"的。
//
// 匿名帖里的人一个都不列，不然等于把谁在里面说了话摆出来。屏蔽了我的人照样列：少了他，就等于告诉我他屏蔽了我。

const (
	MaxMentionPicks   = 6
	mentionFloors     = 200         // 帖子里的人只看最后这么多层，几万层的帖子也一样快
	mentionSearchTime = time.Second // 全站找人最多等这么久，超过了就只给前两种
	mentionMaxRunes   = 20          // 和用户名最长一样
	mentionSpare      = 3           // 全站多找几倍，去掉屏蔽的、列过的以后还够
	MentionOP         = "op"        // 楼主
	MentionHere       = "here"      // 在这个帖子里说过话
	MentionFollow     = "follow"    // 我关注的
)

// MentionPick 是提示的一个人。Why 是为什么列他：MentionOP、MentionHere、MentionFollow，全站找来的是空的。
type MentionPick struct {
	User *ent.User
	Why  string
}

// MentionPicks 给正在写 @ 的 me 列几个人，typed 是 @ 后面已经打了的字，可以是空的。
// t 是正在哪个主题里写，调用方先看过 me 看不看得到；发新帖时是 nil。postID 不是 0 时是在这一层的楼中楼里写，里面的人排在前面。
func (s *Service) MentionPicks(ctx context.Context, me *ent.User, t *ent.Thread, postID int, typed string) ([]MentionPick, error) {
	key := strings.ToLower(typed)
	if utf8.RuneCountInString(key) > mentionMaxRunes {
		return nil, nil
	}
	blocked, err := s.BlockedIDs(ctx, me.ID)
	if err != nil {
		return nil, err
	}
	seen := map[int]bool{me.ID: true}
	for _, id := range blocked {
		seen[id] = true
	}
	var out []MentionPick
	// add 收下一组人：以打的字开头的在前，其他照原来的先后。
	add := func(us []*ent.User, why func(*ent.User) string) {
		slices.SortStableFunc(us, func(a, b *ent.User) int { return nameRank(a, key) - nameRank(b, key) })
		for _, u := range us {
			if !seen[u.ID] {
				seen[u.ID] = true
				out = append(out, MentionPick{User: u, Why: why(u)})
			}
		}
	}

	if t != nil && !t.Anonymous {
		us, err := s.threadTalkers(ctx, t, postID, key)
		if err != nil {
			return nil, err
		}
		add(us, func(u *ent.User) string {
			if u.ID == t.AuthorID {
				return MentionOP
			}
			return MentionHere
		})
	}
	if len(out) < MaxMentionPicks {
		fs, err := s.db.Follow.Query().Where(follow.FollowerID(me.ID), follow.HasFolloweeWith(user.DeletedAtIsNil(), user.UsernameKeyContains(key))).
			WithFollowee().Order(follow.ByCreatedAt(entsql.OrderDesc()), follow.ByID(entsql.OrderDesc())).Limit(FollowsPerPage).All(ctx)
		if err != nil {
			return nil, err
		}
		us := make([]*ent.User, len(fs))
		for i, f := range fs {
			us[i] = f.Edges.Followee
		}
		add(us, func(*ent.User) string { return MentionFollow })
	}
	// 名字刚好一样的要排最前面，所以打了字就去全站找一次，不管前面够不够。
	if key != "" {
		sctx, cancel := context.WithTimeout(ctx, mentionSearchTime)
		defer cancel()
		us, _, err := s.SearchUsers(sctx, key, 1, MaxMentionPicks*mentionSpare)
		switch {
		case err == nil:
			add(us, func(*ent.User) string { return "" })
		case sctx.Err() == nil || ctx.Err() != nil || len(out) == 0: // 只是找得太慢的话，有前面两种就先给前面两种
			return nil, err
		}
	}
	slices.SortStableFunc(out, func(a, b MentionPick) int { return min(nameRank(a.User, key), 1) - min(nameRank(b.User, key), 1) })
	return out[:min(len(out), MaxMentionPicks)], nil
}

// nameRank 是名字和打的字（小写）有多像：0 一样，1 以它开头，2 中间有。
func nameRank(u *ent.User, key string) int {
	switch {
	case u.UsernameKey == key:
		return 0
	case strings.HasPrefix(u.UsernameKey, key):
		return 1
	}
	return 2
}

// threadTalkers 是主题里说过话、名字里有 key 的人，最近说话的在前；postID 不是 0 时，这一层和它的楼中楼里的人在最前面。
// 楼主总在里面，帖子再长也找得到他。
func (s *Service) threadTalkers(ctx context.Context, t *ent.Thread, postID int, key string) ([]*ent.User, error) {
	var ids []int
	more := func(some []int, err error) error {
		ids = append(ids, some...)
		return err
	}
	if postID != 0 {
		in := post.And(post.ID(postID), post.ThreadID(t.ID), post.DeletedAtIsNil())
		if err := more(s.db.Comment.Query().Where(comment.PostID(postID), comment.DeletedAtIsNil(), comment.HasPostWith(in)).
			Order(ent.Desc(comment.FieldID)).Limit(mentionFloors).Select(comment.FieldAuthorID).Ints(ctx)); err != nil {
			return nil, err
		}
		if err := more(s.db.Post.Query().Where(in).Select(post.FieldAuthorID).Ints(ctx)); err != nil {
			return nil, err
		}
	}
	if err := more(s.db.Post.Query().Where(post.ThreadID(t.ID), post.DeletedAtIsNil()).
		Order(ent.Desc(post.FieldFloor)).Limit(mentionFloors).Select(post.FieldAuthorID).Ints(ctx)); err != nil {
		return nil, err
	}
	ids = append(ids, t.AuthorID)
	first := make(map[int]int, len(ids)) // 第一次出现在第几个
	for i, id := range ids {
		if _, ok := first[id]; !ok {
			first[id] = i
		}
	}
	us, err := s.db.User.Query().Where(user.IDIn(ids...), user.DeletedAtIsNil(), user.UsernameKeyContains(key)).All(ctx)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(us, func(a, b *ent.User) int { return first[a.ID] - first[b.ID] })
	return us, nil
}
