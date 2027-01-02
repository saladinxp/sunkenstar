package forum

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/heldpost"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/pic"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/setting"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
)

// 删版块。
//
//   - 空的直接删。有东西的（主题、删掉了还能恢复的主题、等着审核的新主题）要挑一个版块，先都挪过去再删：
//     不提供"连帖子一起删"；
//   - 帖子原样挪过去：楼层、回复、表态、收藏和网址都不变，标签按名字对上，那边没有的就不带了；
//   - 老网址（/b/旧、它的订阅、接口里写的 slug、旧论坛导入前的地址）转到挪去的版块。那个版块后来也删了，跟着改到再后来的；
//   - 这个版块的版主不再管这些帖子（他也管那边的除外），版块自己的设置（谁能看、发言时段、标签……）一起没了；
//   - 最后一个版块不能删。
//
// 主题多的一批一批挪，不占着数据库：中间停了（重启、断电）没关系，挪过去的已经在那边了，再删一次接着挪剩下的。

// goneKey 存着删掉的版块转到了哪里（goneBoard 的 JSON）。importer 包的 goneSetting 和它一样。
const goneKey = "boards.gone"

// moveBatch 是一个事务挪多少个主题。
const moveBatch = 500

// goneBoard 是一个删掉的版块和它转去的版块。空版块直接删的没有。
type goneBoard struct {
	Slug string `json:"slug"`
	ID   int    `json:"id"`
	To   int    `json:"to"`
}

var errBoardBusy = errors.New("forum: threads were posted while the board was being moved")

// BoardStock 是版块里还有什么。都是 0 才能直接删。
type BoardStock struct {
	Threads int // 看得到的主题
	Replies int // 这些主题下面的回帖
	Deleted int // 删掉了、还能恢复的主题
	Held    int // 等着审核的新主题
}

func (b BoardStock) Empty() bool { return b == BoardStock{} }

// BoardStock 数一数版块 b 里还有什么。
func (s *Service) BoardStock(ctx context.Context, b *ent.Board) (BoardStock, error) {
	all, err := s.db.Thread.Query().Where(thread.BoardID(b.ID)).Count(ctx)
	if err != nil {
		return BoardStock{}, err
	}
	var live []struct {
		N int `json:"n"`
		R int `json:"r"`
	}
	if err := s.db.Thread.Query().Where(thread.BoardID(b.ID), thread.DeletedAtIsNil()).
		Aggregate(ent.As(ent.Count(), "n"), func(sel *entsql.Selector) string {
			return entsql.As("COALESCE("+entsql.Sum(sel.C(thread.FieldReplyCount))+", 0)", "r")
		}).Scan(ctx, &live); err != nil {
		return BoardStock{}, err
	}
	held, err := s.db.HeldPost.Query().Where(heldNew(b.ID)...).Count(ctx)
	return BoardStock{Threads: live[0].N, Replies: live[0].R, Deleted: all - live[0].N, Held: held}, err
}

// EmptyBoards 是 bs 里什么都没有、能直接删的版块。先看版块自己记着的主题数，大站不用把主题表数一遍。
func (s *Service) EmptyBoards(ctx context.Context, bs []*ent.Board) (map[int]bool, error) {
	out := map[int]bool{}
	for _, b := range bs {
		if b.ThreadCount > 0 {
			continue
		}
		empty, err := boardEmpty(ctx, s.db, b.ID)
		if err != nil {
			return nil, err
		}
		if empty {
			out[b.ID] = true
		}
	}
	return out, nil
}

// heldNew 是等着审核、要发到版块 id 的新主题。
func heldNew(id int) []predicate.HeldPost {
	return []predicate.HeldPost{heldpost.BoardID(id), heldpost.KindEQ(heldpost.KindThread), heldpost.StatusEQ(heldpost.StatusPending)}
}

func boardEmpty(ctx context.Context, c *ent.Client, id int) (bool, error) {
	if has, err := c.Thread.Query().Where(thread.BoardID(id)).Exist(ctx); err != nil || has {
		return false, err
	}
	has, err := c.HeldPost.Query().Where(heldNew(id)...).Exist(ctx)
	return !has, err
}

// BoardMove 是把版块 From 挪到 To 会怎么样，给确认的那一页用。
type BoardMove struct {
	From, To *ent.Board
	Stock    BoardStock
	Mods     []*ent.User // 管不了这些帖子了的版主
	Wider    bool        // 那边看得到的人更多：原来藏着的帖子会露出来
	Narrower bool        // 那边看得到的人更少
	Pics     bool        // 原来不进星图，挪过去以后图会进
}

// viewRank 是谁能看，数字大的看得到的人少。
func viewRank(b *ent.Board) int { return slices.Index(ViewAccesses, b.ViewAccess) }

// PlanBoardMove 看看把 from 挪到 to 会怎么样。
func (s *Service) PlanBoardMove(ctx context.Context, from, to *ent.Board) (BoardMove, error) {
	m := BoardMove{From: from, To: to, Wider: viewRank(to) < viewRank(from), Narrower: viewRank(to) > viewRank(from)}
	var err error
	if m.Stock, err = s.BoardStock(ctx, from); err != nil {
		return m, err
	}
	mods, err := s.BoardMods(ctx, from.ID)
	if err != nil {
		return m, err
	}
	m.Mods = slices.DeleteFunc(mods, func(u *ent.User) bool { return CanModerateBoard(u, to.ID) })
	p, err := s.PicSettings(ctx)
	m.Pics = p.On && p.Skips(from.ID) && !p.Skips(to.ID) && to.ViewAccess == board.ViewAccessAll
	return m, err
}

// DeleteBoard 删掉版块 id（只有管理员能删），里面的东西先挪到版块 to；空的版块 to 填 0。返回挪了多少个看得到的主题。
func (s *Service) DeleteBoard(ctx context.Context, actor *ent.User, id, to int) (moved int, err error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return 0, ErrForbidden
	}
	// 一次只删一个：两个人同时把两个版块互相并过去的话，帖子会来回挪，谁也删不掉。排到后面的那个，到时要挪去的已经没了。
	done, err := s.turns.wait(ctx, turnKey{board.Table, 0})
	if err != nil {
		return 0, err
	}
	defer done()
	from, err := s.Board(ctx, id)
	if err != nil {
		return 0, err
	}
	if n, err := s.db.Board.Query().Count(ctx); err != nil {
		return 0, err
	} else if n < 2 {
		return 0, FormError{"to": "err.board_last"}
	}
	if to == 0 {
		if empty, err := boardEmpty(ctx, s.db, id); err != nil {
			return 0, err
		} else if !empty {
			return 0, FormError{"to": "err.board_not_empty"}
		}
	} else if to == id {
		return 0, FormError{"to": "err.board_missing"}
	} else if _, err := s.Board(ctx, to); errors.Is(err, ErrNotFound) {
		return 0, FormError{"to": "err.board_missing"}
	} else if err != nil {
		return 0, err
	}
	// 挪的时候还有人往里发：挪完再看一眼，又有了就接着挪。挪几回都赶不上的，让站长再点一次。
	for range 5 {
		if to != 0 {
			for {
				all, live, err := s.moveThreads(ctx, id, to)
				if err != nil {
					return moved, err
				}
				moved += live
				if all < moveBatch {
					break
				}
			}
		}
		if err = s.dropBoard(ctx, actor, from, to, moved); !errors.Is(err, errBoardBusy) {
			break
		}
		if to == 0 {
			return 0, FormError{"to": "err.board_not_empty"} // 刚看过是空的，正好有人发了一帖
		}
	}
	if err == nil {
		s.forgetSetting(goneKey)
		s.forgetSetting(picsKey)
	}
	return moved, err
}

// moveThreads 把版块 from 里的一批主题挪到 to，返回这一批有几个，其中看得到的几个。
func (s *Service) moveThreads(ctx context.Context, from, to int) (all, live int, err error) {
	err = s.tx(ctx, func(tx *ent.Tx) error {
		ids, err := tx.Thread.Query().Where(thread.BoardID(from)).Order(thread.ByID()).Limit(moveBatch).IDs(ctx)
		if err != nil || len(ids) == 0 {
			return err
		}
		if err := s.lockRows(ctx, tx, thread.Table, forNoKeyUpdate, ids...); err != nil {
			return err
		}
		all = len(ids)
		// 先锁住两个版块再往里挪：两个管理员同时把两个版块互相并过去时，一个一个来，后一个看得到那边已经没有了。
		if err := s.lockBoard(ctx, tx, from, to); err != nil {
			return err
		}
		a, err := tx.Board.Get(ctx, from)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		b, err := tx.Board.Get(ctx, to)
		if ent.IsNotFound(err) {
			return FormError{"to": "err.board_missing"}
		}
		if err != nil {
			return err
		}
		// 锁住以后再读：等锁的这会儿可能有版主把它移走了、删掉了。
		ts, err := tx.Thread.Query().Where(thread.IDIn(ids...), thread.BoardID(from)).
			Select(thread.FieldID, thread.FieldTag, thread.FieldDeletedAt).All(ctx)
		if err != nil {
			return err
		}
		byTag := map[int][]int{} // 到那边以后的标签 → 主题
		for _, t := range ts {
			tag := movedTag(t, a, b)
			byTag[tag] = append(byTag[tag], t.ID)
			if t.DeletedAt == nil {
				live++
			}
		}
		for tag, ids := range byTag {
			// 换个地方不算改过：更新时间不动。
			if err := tx.Thread.Update().Where(thread.IDIn(ids...)).SetBoardID(to).SetTag(tag).
				Modify(keepUpdatedAt).Exec(ctx); err != nil {
				return err
			}
			// 图跟着走。重复的图谁放着，每小时补小图时一起理（见 picsof.go）。
			if err := tx.Pic.Update().Where(pic.BoardID(from), pic.ThreadIDIn(ids...)).SetBoardID(to).Exec(ctx); err != nil {
				return err
			}
		}
		if live == 0 {
			return nil
		}
		if err := tx.Board.UpdateOneID(from).AddThreadCount(-live).Exec(ctx); err != nil {
			return err
		}
		return tx.Board.UpdateOneID(to).AddThreadCount(live).Exec(ctx)
	})
	return all, live, err
}

// keepUpdatedAt 让一次改主题不动它的更新时间。
func keepUpdatedAt(u *entsql.UpdateBuilder) {
	u.Set(thread.FieldUpdatedAt, entsql.Expr(thread.FieldUpdatedAt))
}

// dropBoard 删掉已经挪空了的版块。又有新主题了返回 errBoardBusy，什么都不改。
func (s *Service) dropBoard(ctx context.Context, actor *ent.User, from *ent.Board, to, moved int) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		// 先后见 locks.go：管理员名单（两个人同时删版块时一个一个来）→ 待审核的 → 用户 → 版块。
		if err := s.lockAdmins(ctx, tx); err != nil {
			return err
		}
		if to != 0 {
			if err := tx.HeldPost.Update().Where(heldpost.BoardID(from.ID)).SetBoardID(to).Exec(ctx); err != nil {
				return err
			}
		}
		if err := s.dropMods(ctx, tx, from.ID); err != nil {
			return err
		}
		// 连外键的引用也挡住：在这以后没有人能再往里发主题，下面查到没有就是真的没有。
		if err := s.lockRows(ctx, tx, board.Table, forUpdate, from.ID); err != nil {
			return err
		}
		// 挪去的那个只要保证还在就行。也锁这么重的话，会和正在把楼层从那边拆到这边的版主互相卡住：
		// 一个事务里把主题改两遍，PostgreSQL 会再去查一次它的版块。
		if err := s.lockRows(ctx, tx, board.Table, forKeyShare, to); err != nil {
			return err
		}
		b, err := tx.Board.Get(ctx, from.ID)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		detail := ""
		if to != 0 {
			into, err := tx.Board.Get(ctx, to)
			if ent.IsNotFound(err) {
				return FormError{"to": "err.board_missing"}
			}
			if err != nil {
				return err
			}
			detail = strconv.Itoa(moved) + " → " + into.Name
		} else if n, err := tx.Board.Query().Count(ctx); err != nil {
			return err
		} else if n < 2 {
			return FormError{"to": "err.board_last"} // 两个人同时删最后两个
		}
		if empty, err := boardEmpty(ctx, tx.Client(), from.ID); err != nil {
			return err
		} else if !empty {
			return errBoardBusy
		}
		if err := s.dropMods(ctx, tx, from.ID); err != nil { // 锁住版块以前刚加上的
			return err
		}
		if err := s.setGone(ctx, tx, b, to); err != nil {
			return err
		}
		if err := s.dropSkip(ctx, tx, b.ID); err != nil {
			return err
		}
		if err := tx.Board.DeleteOneID(b.ID).Exec(ctx); err != nil {
			return err
		}
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionBoardDelete, subject: b.Name, detail: detail})
	})
}

// dropMods 把版块从它的版主管着的、能看它的人的名单里去掉。
func (s *Service) dropMods(ctx context.Context, tx *ent.Tx, id int) error {
	mods := func() ([]*ent.User, error) {
		return tx.User.Query().Where(user.Or(user.And(isBoardMod(), user.ModBoardsContains(boardKey(id))), isGuestOf(id))).Order(user.ByID()).All(ctx)
	}
	us, err := mods()
	if err != nil || len(us) == 0 {
		return err
	}
	ids := make([]int, len(us))
	for i, u := range us {
		ids[i] = u.ID
	}
	if err := s.lockUser(ctx, tx, ids...); err != nil {
		return err
	}
	if us, err = mods(); err != nil { // 锁住以后再读一遍
		return err
	}
	for _, u := range us {
		left := func(ids []int) string { return joinBoards(slices.DeleteFunc(ids, func(b int) bool { return b == id })) }
		if err := tx.User.UpdateOneID(u.ID).SetModBoards(left(ModBoardIDs(u))).SetSeeBoards(left(GuestBoardIDs(u))).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

// dropSkip 把版块从"不进星图"的名单里去掉。
func (s *Service) dropSkip(ctx context.Context, tx *ent.Tx, id int) error {
	v, err := s.settingTx(ctx, tx, picsKey)
	if err != nil || v == "" {
		return err
	}
	var p PicSettings
	_ = json.Unmarshal([]byte(v), &p)
	if !p.Skips(id) {
		return nil
	}
	p.Skip = slices.DeleteFunc(slices.Clone(p.Skip), func(b int) bool { return b == id })
	return s.putSetting(ctx, tx, picsKey, p.encode())
}

// ---- 老网址 ----

func parseGone(v string) (gs []goneBoard) {
	if v != "" {
		_ = json.Unmarshal([]byte(v), &gs) // 坏了当作没有
	}
	return gs
}

func (s *Service) goneBoards(ctx context.Context) ([]goneBoard, error) {
	v, err := s.setting(ctx, goneKey)
	return parseGone(v), err
}

// settingTx 在事务里读一个设置，不走缓存：读出来改了再写回去时用。
func (s *Service) settingTx(ctx context.Context, tx *ent.Tx, key string) (string, error) {
	if err := s.lockSettings(ctx, tx, key); err != nil {
		return "", err
	}
	row, err := tx.Setting.Query().Where(setting.Key(key)).Only(ctx)
	if ent.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return row.Value, nil
}

func (s *Service) putGone(ctx context.Context, tx *ent.Tx, gs []goneBoard) error {
	v := ""
	if len(gs) > 0 {
		b, err := json.Marshal(gs)
		if err != nil {
			return err
		}
		v = string(b)
	}
	return s.putSetting(ctx, tx, goneKey, v)
}

// setGone 记下 b 转到了哪里。以前转到 b 的跟着改；to 是 0 时没有去处，都不要了。
func (s *Service) setGone(ctx context.Context, tx *ent.Tx, b *ent.Board, to int) error {
	v, err := s.settingTx(ctx, tx, goneKey)
	if err != nil {
		return err
	}
	gs := parseGone(v)
	for i := range gs {
		if gs[i].To == b.ID {
			gs[i].To = to
		}
	}
	gs = slices.DeleteFunc(gs, func(g goneBoard) bool { return g.To == 0 || g.Slug == b.Slug })
	if to != 0 {
		gs = append(gs, goneBoard{Slug: b.Slug, ID: b.ID, To: to})
	}
	return s.putGone(ctx, tx, gs)
}

// takeSlug 是新建的版块用了一个删掉的版块的 slug：老网址归新的。
func (s *Service) takeSlug(ctx context.Context, tx *ent.Tx, slug string) error {
	v, err := s.settingTx(ctx, tx, goneKey)
	if err != nil || v == "" {
		return err
	}
	return s.putGone(ctx, tx, slices.DeleteFunc(parseGone(v), func(g goneBoard) bool { return g.Slug == slug }))
}

// GoneBoard 是删掉了的版块（按 slug）转去的版块。没有，或者 u 不该知道有那个版块时返回 nil。
func (s *Service) GoneBoard(ctx context.Context, slug string, u *ent.User) (*ent.Board, error) {
	gs, err := s.goneBoards(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(gs, func(g goneBoard) bool { return g.Slug == slug })
	if i < 0 {
		return nil, nil
	}
	b, err := s.Board(ctx, gs[i].To)
	if errors.Is(err, ErrNotFound) || err == nil && errors.Is(s.viewErr(u, b), ErrNotFound) && !IsVIPBoard(b) {
		return nil, nil
	}
	return b, err
}

// boardNow 是版块 id 现在的编号：删掉了的换成转去的那个。
func (s *Service) boardNow(ctx context.Context, id int) int {
	gs, _ := s.goneBoards(ctx)
	for _, g := range gs {
		if g.ID == id {
			return g.To
		}
	}
	return id
}
