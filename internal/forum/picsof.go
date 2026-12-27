package forum

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/pic"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/markdown"
)

// 星图的几种看法：按版块看、一个帖子的（看大图时接着翻）、一个人的（个人主页上的"星图"）。
// 能不能放和整面墙一样（见 pics.go 开头），个人星图连自己看也一样：匿名发的图放进去，截张图就露了。

// ---- 数有几张 ----

// picsOpen 给查 pics 的语句接上"现在能给所有人看"的条件，和 openPosts 说的是一回事，用来数有几张，不用把楼层都取出来。
// 返回的函数接上楼层表和主题表，把楼层表给出来。
func (s *Service) picsOpen(ctx context.Context) (func(*entsql.Selector) *entsql.SelectTable, error) {
	set, err := s.PicSettings(ctx)
	if err != nil {
		return nil, err
	}
	ids, err := s.db.Board.Query().
		Where(board.ViewAccessEQ(board.ViewAccessAll), board.Anonymous(false), board.IDNotIn(set.Skip...)).IDs(ctx)
	if err != nil {
		return nil, err
	}
	boards := make([]any, len(ids))
	for i, id := range ids {
		boards[i] = id
	}
	return func(sel *entsql.Selector) *entsql.SelectTable {
		d := entsql.Dialect(sel.Dialect())
		p, t := d.Table(post.Table), d.Table(thread.Table)
		op, r := d.Table(post.Table).As("op"), d.Table(report.Table)
		sel.Join(p).On(sel.C(pic.FieldPostID), p.C(post.FieldID)).
			Join(t).On(p.C(post.FieldThreadID), t.C(thread.FieldID))
		sel.Where(entsql.And(
			entsql.IsNull(p.C(post.FieldDeletedAt)),
			entsql.EQ(p.C(post.FieldPicsOff), PicsOn),
			entsql.IsNull(t.C(thread.FieldDeletedAt)),
			entsql.EQ(t.C(thread.FieldAnonymous), false),
			entsql.In(t.C(thread.FieldBoardID), boards...),
			entsql.NotExists(d.Select(r.C(report.FieldID)).From(r).Where(entsql.And(
				entsql.ColumnsEQ(r.C(report.FieldPostID), p.C(post.FieldID)),
				entsql.EQ(r.C(report.FieldStatus), report.StatusOpen)))),
			// 1 楼自己有回复可见的，本来就没记它的图；回帖的图要看 1 楼。
			entsql.Or(entsql.EQ(p.C(post.FieldFloor), 1),
				entsql.NotExists(d.Select(op.C(post.FieldID)).From(op).Where(entsql.And(
					entsql.ColumnsEQ(op.C(post.FieldThreadID), p.C(post.FieldThreadID)),
					entsql.EQ(op.C(post.FieldFloor), 1),
					has(op.C(post.FieldBodyHTML), markdown.ReplyOnlyTag))))),
		))
		return p
	}, nil
}

// has 是 col 里有没有 s，区分大小写。比 LIKE 快几倍：要一层层看正文，LIKE 不分大小写，慢在这里。
func has(col, s string) *entsql.Predicate {
	return entsql.P(func(b *entsql.Builder) {
		if b.Dialect() == dialect.Postgres {
			b.WriteString("strpos(")
		} else {
			b.WriteString("instr(")
		}
		b.Ident(col).Comma().Arg(s).WriteString(") > 0")
	})
}

// BoardPics 是每个版块在星图上有几张，没有的不在里面。
//
// 一个版块一个版块地数：这样顺着（版块、状态、楼层）的索引走就行，合在一条里分组，图多时要慢好几倍。
func (s *Service) BoardPics(ctx context.Context) (map[int]int, error) {
	open, err := s.picsOpen(ctx)
	if err != nil {
		return nil, err
	}
	bs, err := s.db.Board.Query().IDs(ctx)
	if err != nil {
		return nil, err
	}
	out := map[int]int{}
	for _, b := range bs {
		n, err := countPics(ctx, s.db.Pic.Query().Where(pic.BoardID(b), pic.State(picGood)), open)
		if err != nil {
			return nil, err
		}
		if n > 0 {
			out[b] = n
		}
	}
	return out, nil
}

// countPics 数 q 里现在能放的有几张。
func countPics(ctx context.Context, q *ent.PicQuery, open func(*entsql.Selector) *entsql.SelectTable) (int, error) {
	var n []int
	err := q.Modify(func(sel *entsql.Selector) {
		open(sel)
		sel.Select(entsql.Count("*"))
	}).Scan(ctx, &n)
	if err != nil || len(n) == 0 {
		return 0, err
	}
	return n[0], nil
}

// picsAfter 是图 it 所在的主题里，排在它后面的还有几张。
func (s *Service) picsAfter(ctx context.Context, it PicItem, hide []int) (int, error) {
	open, err := s.picsOpen(ctx)
	if err != nil {
		return 0, err
	}
	return countPics(ctx, s.db.Pic.Query().Where(pic.State(picGood), pic.ThreadID(it.ThreadID), pic.AuthorIDNotIn(hide...),
		pic.Or(picsBefore(it.PostID), pic.And(pic.PostID(it.PostID), pic.NGT(it.N)))), open)
}

// ---- 一个人的星图 ----

// UserPic 是一个人的星图上的一张，只有排先后、数张数要用的。
type UserPic struct {
	ID     int       `sql:"id"`
	PostID int       `sql:"post_id"`
	N      int       `sql:"n"`
	Hash   string    `sql:"hash"`
	At     time.Time `sql:"at"` // 这层楼什么时候发的
}

// UserPics 是用户 id 的星图上所有的图，新发的在前。别人先发过一样的也算；自己发过两次的只算第一次；一层楼最多 PicsShown 张。
func (s *Service) UserPics(ctx context.Context, id int) ([]UserPic, error) {
	open, err := s.picsOpen(ctx)
	if err != nil {
		return nil, err
	}
	var all []UserPic
	err = s.db.Pic.Query().Where(pic.AuthorID(id), pic.StateIn(picGood, picSame)).Modify(func(sel *entsql.Selector) {
		p := open(sel)
		sel.Select(sel.C(pic.FieldID), sel.C(pic.FieldPostID), sel.C(pic.FieldN), sel.C(pic.FieldHash), entsql.As(p.C(post.FieldCreatedAt), "at"))
	}).Scan(ctx, &all)
	if err != nil {
		return nil, err
	}
	// 从最早的看起，这样留下的是第一次发的。
	slices.SortFunc(all, func(a, b UserPic) int {
		return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.PostID, b.PostID), cmp.Compare(a.N, b.N))
	})
	seen, floor, n := make(map[string]bool, len(all)), 0, 0
	all = slices.DeleteFunc(all, func(p UserPic) bool {
		if p.PostID != floor {
			floor, n = p.PostID, 0
		}
		if n == PicsShown || p.Hash != "" && seen[p.Hash] {
			return true
		}
		seen[p.Hash] = true
		n++
		return false
	})
	slices.SortFunc(all, func(a, b UserPic) int {
		return cmp.Or(b.At.Compare(a.At), cmp.Compare(b.PostID, a.PostID), cmp.Compare(a.N, b.N))
	})
	return all, nil
}

// PicsOf 取出 ps 这几张，带着主题、版块和作者，先后不变。这中间不能放了的不在里面。
func (s *Service) PicsOf(ctx context.Context, ps []UserPic) ([]PicItem, error) {
	ids, posts := make([]int, len(ps)), make([]int, len(ps))
	for i, p := range ps {
		ids[i], posts[i] = p.ID, p.PostID
	}
	rows, err := s.db.Pic.Query().Where(pic.IDIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	open, err := s.openPosts(ctx, slices.Compact(posts))
	if err != nil {
		return nil, err
	}
	of := make(map[int]*ent.Pic, len(rows))
	for _, r := range rows {
		of[r.ID] = r
	}
	items := make([]PicItem, 0, len(ps))
	for _, p := range ps {
		if r, o := of[p.ID], open[p.PostID]; r != nil && o != nil {
			items = append(items, PicItem{Pic: r, Post: o})
		}
	}
	return items, nil
}

// SetPicsHidden 改个人主页上的星图给不给别人看。
func (s *Service) SetPicsHidden(ctx context.Context, u *ent.User, hidden bool) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		return tx.User.UpdateOneID(u.ID).SetPicsHidden(hidden).SetUpdatedAt(s.Now()).Exec(ctx)
	})
}

// ---- 看大图 ----

// PostPics 是楼层 id 在星图上的图，按先后，看大图时旁边要用。不能放了的是 ErrNotFound。
func (s *Service) PostPics(ctx context.Context, id int) (*ent.Post, []*ent.Pic, error) {
	open, err := s.openPosts(ctx, []int{id})
	if err != nil {
		return nil, nil, err
	}
	p := open[id]
	if p == nil {
		return nil, nil, ErrNotFound
	}
	ps, err := s.db.Pic.Query().Where(pic.PostID(id), pic.StateIn(picGood, picSame)).Order(pic.ByN()).Limit(PicsShown).All(ctx)
	if err != nil {
		return nil, nil, err
	}
	if len(ps) == 0 {
		return nil, nil, ErrNotFound
	}
	full, err := s.db.Post.Query().Where(post.ID(id)).Select(post.FieldBody, post.FieldBodyHTML).Only(ctx)
	if err != nil {
		return nil, nil, err
	}
	p.Body, p.BodyHTML = full.Body, full.BodyHTML
	return p, ps, nil
}

// ---- 一样的图 ----
//
// 同一张图转来转去只放一次：先做好小图的那张是 picGood，后来的是 picSame。放着的那张不在了（删帖、作者不让放、移到了
// 有限制的版块……），换一张 picSame 的顶上。这些事发生时把图的哈希发出去（freePics），网页层在后台理（SettlePics）；
// 改版块设置这种一下动很多的不发，每小时补小图时一起理。版主从星图上拿掉的不换：他不想看到的是这张图。

// movePics 把挪了地方的图改到主题 t 名下。
func (s *Service) movePics(ctx context.Context, tx *ent.Tx, t *ent.Thread, where predicate.Pic) error {
	if err := tx.Pic.Update().Where(where).SetThreadID(t.ID).SetBoardID(t.BoardID).Exec(ctx); err != nil {
		return err
	}
	return s.freePics(ctx, tx, where)
}

// freePics 说 where 这些图可能不再放在星图上了，别处有一样的就去看看要不要顶上。
func (s *Service) freePics(ctx context.Context, tx *ent.Tx, where ...predicate.Pic) error {
	hashes, err := tx.Pic.Query().Where(pic.State(picGood), pic.HashNEQ("")).Where(where...).Select(pic.FieldHash).Strings(ctx)
	if err != nil || len(hashes) == 0 {
		return err
	}
	slices.Sort(hashes)
	var same []string
	for part := range slices.Chunk(slices.Compact(hashes), 1000) {
		got, err := tx.Pic.Query().Where(pic.HashIn(part...), pic.State(picSame)).Unique(true).Select(pic.FieldHash).Strings(ctx)
		if err != nil {
			return err
		}
		same = append(same, got...)
	}
	if len(same) > 0 {
		s.emit(tx, Event{Kind: EventPicsFree, Text: strings.Join(same, " ")})
	}
	return nil
}

// SettlePics 理一遍哈希是 hashes 的图：放着的那张不能放了，换别处一样的顶上。不给 hashes 就全部理一遍。
func (s *Service) SettlePics(ctx context.Context, hashes ...string) error {
	if len(hashes) == 0 {
		var err error
		if hashes, err = s.db.Pic.Query().Where(pic.State(picSame), pic.HashNEQ("")).Unique(true).Select(pic.FieldHash).Strings(ctx); err != nil {
			return err
		}
	}
	for part := range slices.Chunk(hashes, 200) {
		if err := s.settle(ctx, part); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) settle(ctx context.Context, hashes []string) error {
	rows, err := s.db.Pic.Query().Where(pic.HashIn(hashes...), pic.StateIn(picGood, picSame)).
		Order(pic.ByPostID(), pic.ByN()).
		Select(pic.FieldID, pic.FieldPostID, pic.FieldState, pic.FieldHash).All(ctx)
	if err != nil {
		return err
	}
	posts := make([]int, len(rows))
	of := map[string][]*ent.Pic{}
	for i, r := range rows {
		posts[i] = r.PostID
		of[r.Hash] = append(of[r.Hash], r)
	}
	slices.Sort(posts)
	posts = slices.Compact(posts)
	open, err := s.openPosts(ctx, posts)
	if err != nil {
		return err
	}
	off, err := s.db.Post.Query().Where(post.IDIn(posts...), post.PicsOff(PicsOffByMod)).IDs(ctx)
	if err != nil {
		return err
	}
	var full []struct {
		PostID int `json:"post_id"`
		Count  int `json:"count"`
	}
	if err := s.db.Pic.Query().Where(pic.PostIDIn(posts...), pic.State(picGood)).
		GroupBy(pic.FieldPostID).Aggregate(ent.Count()).Scan(ctx, &full); err != nil {
		return err
	}
	have := map[int]int{}
	for _, f := range full {
		have[f.PostID] = f.Count
	}
	var up, down []int
	for _, h := range hashes {
		var now, spare *ent.Pic // 放着的、能顶上的
		off := slices.ContainsFunc(of[h], func(r *ent.Pic) bool { return slices.Contains(off, r.PostID) })
		for _, r := range of[h] {
			switch {
			case open[r.PostID] == nil:
			case r.State == picGood && now == nil:
				now = r
			case r.State == picSame && spare == nil && have[r.PostID] < PicsShown && !off:
				spare = r
			}
		}
		if now == nil {
			if now = spare; now == nil {
				continue
			}
			up = append(up, now.ID)
			have[now.PostID]++
		}
		for _, r := range of[h] {
			if r.State == picGood && r != now {
				down = append(down, r.ID)
			}
		}
	}
	if len(up) == 0 && len(down) == 0 {
		return nil
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		if err := tx.Pic.Update().Where(pic.IDIn(down...), pic.State(picGood)).SetState(picSame).Exec(ctx); err != nil {
			return err
		}
		return tx.Pic.Update().Where(pic.IDIn(up...), pic.State(picSame)).SetState(picGood).Exec(ctx)
	})
}

// ---- 老版本记的 ----

// FillPics 给老版本记下的图补上是谁发的、在哪个主题和版块，一次补一批，返回还有没有。
// 那时和别处一样的图也记成了"不能放"，和太小的、坏了的分不出来，所以不能放的都重新看一遍，只看这一次。
func (s *Service) FillPics(ctx context.Context) (more bool, err error) {
	const batch = 1000
	ids, err := s.db.Pic.Query().Where(pic.AuthorID(0)).Limit(batch).IDs(ctx)
	if err != nil || len(ids) == 0 {
		return false, err
	}
	err = s.tx(ctx, func(tx *ent.Tx) error {
		return tx.Pic.Update().Where(pic.IDIn(ids...), pic.AuthorID(0)).Modify(func(u *entsql.UpdateBuilder) {
			u.Set(pic.FieldAuthorID, entsql.Expr("(SELECT author_id FROM posts WHERE posts.id = pics.post_id)")).
				Set(pic.FieldThreadID, entsql.Expr("(SELECT thread_id FROM posts WHERE posts.id = pics.post_id)")).
				Set(pic.FieldBoardID, entsql.Expr("(SELECT threads.board_id FROM posts JOIN threads ON threads.id = posts.thread_id WHERE posts.id = pics.post_id)")).
				Set(pic.FieldState, entsql.Expr("CASE WHEN state = 2 THEN 0 ELSE state END"))
		}).Exec(ctx)
	})
	return err == nil && len(ids) == batch, err
}
