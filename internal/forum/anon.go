package forum

import (
	"context"
	"hash/fnv"
	"strconv"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/anonalias"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/thread"
)

// 匿名版块：版块设成匿名以后，在里面发的主题是匿名主题（threads.anonymous，发帖时定下来，以后不变）。
// 匿名主题里每个说话的人有一个代号，页面上显示成"匿名海獭""Anonymous Otter"这样的名字，不链到个人主页，
// 不显示头像框、等级、勋章和身份标签。代号只在这个主题里有效，换一个主题就是另一个名字，别人没法把几个主题连起来。
//
// 代号怎么来：楼主是 0 号，别人按第一次在这个主题里说话（回帖、楼中楼）的先后拿 1、2、3……（anon_aliases 表）。
// 编号换算成海洋生物：每个主题按主题 ID 打乱一次顺序（见 AliasCreature），所以楼主不总是同一种；
// 超过 AnonCreatures 个人以后从头再来，名字后面加 2、3。
//
// 谁看得到是谁：版主和管理员在代号旁边看到真实的用户名（处理违规要用），本人看到一个"我"。别人看不到。
// 个人主页（本人除外）、勋章墙上的楼层链接、星砂流水里的对方名字都不会露出匿名楼层的作者。

// AnonCreatures 是代号用的海洋生物有几种，名字在界面文案里（anon.c.0 到 anon.c.31）。
const AnonCreatures = 32

// AliasKey 是一个人在一个主题里。
type AliasKey struct{ ThreadID, UserID int }

// AliasCreature 把主题里的代号编号换算成第几种生物（0 到 AnonCreatures-1）和第几轮（0 是第一轮，名字后面不加数字）。
// 每个主题的顺序不一样：起点和步长都由主题 ID 算出来，步长是奇数，和 32 互质，所以前 32 个人一定不重样。
func AliasCreature(threadID, no int) (creature, round int) {
	h := fnv.New32a()
	_, _ = h.Write([]byte("anon:" + strconv.Itoa(threadID)))
	sum := h.Sum32()
	start := int(sum % AnonCreatures)
	step := int((sum>>8)%(AnonCreatures/2))*2 + 1
	no = max(no, 0)
	return (start + no%AnonCreatures*step) % AnonCreatures, no / AnonCreatures
}

// reservedName 表示这个用户名不能用：系统保留的，像匿名代号（"匿名……""anonymous……"，免得有人冒充代号），
// 或者像注销以后的名字（deleted-……）。
func reservedName(name string) bool {
	k := strings.ToLower(name)
	return reservedNames[k] || strings.HasPrefix(k, "匿名") || strings.HasPrefix(k, "anonymous") || strings.HasPrefix(k, DeletedPrefix)
}

// ensureAlias 给 userID 在匿名主题 t 里分一个代号编号，已经有了就返回原来的。不是匿名主题时返回 -1。
// 在发帖、回帖、楼中楼的事务里调用。先查一遍（大多数时候已经有了）；没有时原子地把主题的 anon_seq 加一，
// 这一步会锁住主题这一行（PostgreSQL 锁到事务结束，SQLite 本来就一个一个写），锁住以后再查一遍：
// 同一个人同时发两条时，后一条在这里看到前一条分好的编号，用它（白白加掉的那个编号空着，不要紧）。
func ensureAlias(ctx context.Context, tx *ent.Tx, t *ent.Thread, userID int) (int, error) {
	if !t.Anonymous {
		return -1, nil
	}
	find := func() (int, bool, error) {
		a, err := tx.AnonAlias.Query().Where(anonalias.ThreadID(t.ID), anonalias.UserID(userID)).Only(ctx)
		if ent.IsNotFound(err) {
			return 0, false, nil
		}
		if err != nil {
			return 0, false, err
		}
		return a.Number, true, nil
	}
	if no, ok, err := find(); err != nil || ok {
		return no, err
	}
	locked, err := tx.Thread.UpdateOneID(t.ID).AddAnonSeq(1).Save(ctx)
	if err != nil {
		return 0, err
	}
	if no, ok, err := find(); err != nil || ok {
		return no, err
	}
	no := locked.AnonSeq
	if userID == t.AuthorID {
		no = 0 // 楼主一直是 0 号（发帖时就分好了，这里只是兜底）
	}
	return no, tx.AnonAlias.Create().SetThreadID(t.ID).SetUserID(userID).SetNumber(no).Exec(ctx)
}

// AnonPostThreads 返回 postIDs 里在匿名主题中的楼层：楼层 ID → 主题 ID（删掉的楼层也算，星砂流水里要用）。
func (s *Service) AnonPostThreads(ctx context.Context, postIDs []int) (map[int]int, error) {
	out := map[int]int{}
	if len(postIDs) == 0 {
		return out, nil
	}
	ps, err := s.db.Post.Query().
		Where(post.IDIn(postIDs...), post.HasThreadWith(thread.Anonymous(true))).
		Select(post.FieldID, post.FieldThreadID).
		All(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range ps {
		out[p.ID] = p.ThreadID
	}
	return out, nil
}

// ThreadAliases 返回一个匿名主题里所有人的代号编号：用户 ID → 编号。不是匿名主题时是空的。
func (s *Service) ThreadAliases(ctx context.Context, threadID int) (map[int]int, error) {
	list, err := s.db.AnonAlias.Query().Where(anonalias.ThreadID(threadID)).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int]int, len(list))
	for _, a := range list {
		out[a.UserID] = a.Number
	}
	return out, nil
}
