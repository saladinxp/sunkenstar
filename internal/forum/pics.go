package forum

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"net/url"
	"slices"
	"strconv"
	"strings"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/pic"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/setting"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/markdown"
)

// 星图（/pics）：各个帖子里的图按天放在一起，点开先看大图，再去那层楼。按版块看、一个人的星图见 picsof.go。
//
// pics 表一层楼一张图一行，发帖、改帖时跟着写；小图在后台做（web 包 pics.go）。以前的帖子从新到旧慢慢补。
//
// 有限制的一律不放：
//   - 匿名主题；要登录、只有版主能看的版块；站长在后台勾掉的版块；
//   - 有回复可见内容的楼层，1 楼有回复可见的整个主题；剧透里的；引用别人的；
//   - 删掉的、等审核的（还没进楼层表）、有人举报还没处理的；
//   - 作者选了不放的、版主拿掉的（post.pics_off）；看的人屏蔽了的人发的。
//
// 自带表情和站长加的表情不是图片语法，本来就不在里面；太小、太长的图也不要（upload.FitTile）。
// 这些大多在看的时候查，不记在 pics 表里：移版、删帖、改版块设置以后马上就对。

const (
	picsKey     = "pics"      // 星图的设置（JSON，见 PicSettings）
	picsScanKey = "pics.scan" // 以前的楼层找到哪了：这个编号往下的还没找，"0" 是都找过了，空的是还没开始

	picsPerPost = 6    // 一层楼最多记几张
	PicsShown   = 3    // 一层楼最多放几张
	picsThread  = 4    // 同一个主题在一批里最多几张
	picsRows    = 120  // 一次从表里取多少行
	picsRounds  = 12   // 一批最多取几次：都是不能放的时候别一直找下去
	picsWindow  = 2000 // 补以前的：一次看多少个楼层编号

	// PicsBatch 是星图一批大约多少张（同一层楼的不拆开，会多一两张）。
	PicsBatch = 30
)

// pic.state 的值。
const (
	picTodo = 0
	picGood = 1
	picBad  = 2
	picSame = 3 // 和别处放着的一样；小图留着，那张不在了由它顶上，也放在自己的个人星图里
)

// post.pics_off 的值。
const (
	PicsOn       = 0
	PicsOffByOP  = 1 // 作者不让放
	PicsOffByMod = 2 // 版主拿掉的，作者放不回来
)

// PicSettings 是星图的设置。
type PicSettings struct {
	On   bool  `json:"on,omitempty"`
	Skip []int `json:"skip,omitempty"` // 不参加的版块
}

// PicSettings 读星图的设置。
func (s *Service) PicSettings(ctx context.Context) (PicSettings, error) {
	var p PicSettings
	v, err := s.setting(ctx, picsKey)
	if err != nil || v == "" {
		return p, err
	}
	_ = json.Unmarshal([]byte(v), &p) // 坏了当作没开
	return p, nil
}

// Skips 表示版块 board 不参加。
func (p PicSettings) Skips(board int) bool { return slices.Contains(p.Skip, board) }

func (p PicSettings) encode() string {
	if !p.On && len(p.Skip) == 0 {
		return ""
	}
	b, _ := json.Marshal(p)
	return string(b)
}

// SetPics 改星图的设置，只有管理员能改。关掉时做好的小图还留着，再打开就能用。
func (s *Service) SetPics(ctx context.Context, actor *ent.User, p PicSettings) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	slices.Sort(p.Skip)
	p.Skip = slices.Compact(p.Skip)
	old, err := s.PicSettings(ctx)
	if err != nil {
		return err
	}
	var ch []SetChange
	if old.On != p.On {
		ch = append(ch, OnOff("pics.on", old.On, p.On))
	}
	if !slices.Equal(old.Skip, p.Skip) {
		bs, err := s.Boards(ctx)
		if err != nil {
			return err
		}
		names := func(ids []int) (out []string) {
			for _, b := range bs {
				if slices.Contains(ids, b.ID) {
					out = append(out, b.Name)
				}
			}
			return out
		}
		if c, ok := ListChange("pics.skip", names(old.Skip), names(p.Skip)); ok {
			ch = append(ch, c)
		}
	}
	return s.saveSettings(ctx, actor, "storage", ch, picsKey, p.encode())
}

// picSrcs 是正文里能放进星图的图，去掉重复的，和一共有几张。地址是不是本站的、图够不够大，做小图时再看。
func picSrcs(body string) (srcs []string, total int) {
	for _, raw := range markdown.Pics(body) {
		u, err := url.Parse(raw)
		if err != nil || len(raw) > imageURLMax || slices.Contains(srcs, raw) {
			continue
		}
		if u.Host == "" && !strings.HasPrefix(raw, "/") || u.Host != "" && u.Scheme != "https" && u.Scheme != "http" {
			continue
		}
		if total++; len(srcs) < picsPerPost {
			srcs = append(srcs, raw)
		}
	}
	return srcs, total
}

func newPic(tx *ent.Tx, p *ent.Post, boardID, n, total int, src string) *ent.PicCreate {
	return tx.Pic.Create().SetPostID(p.ID).SetAuthorID(p.AuthorID).SetThreadID(p.ThreadID).SetBoardID(boardID).
		SetN(n).SetTotal(total).SetSrc(src).SetShuffle(int(rand.Int32()))
}

// savePics 在发帖、改帖的事务里记下版块 boardID 里的楼层 p 的图。born 表示是新楼层，不用看原来有没有。
// 没变的图留着做好的小图。
func (s *Service) savePics(ctx context.Context, tx *ent.Tx, p *ent.Post, boardID int, body string, born bool) error {
	postID := p.ID
	srcs, total := picSrcs(body)
	var old []*ent.Pic
	if !born {
		var err error
		if old, err = tx.Pic.Query().Where(pic.PostID(postID)).Order(pic.ByN()).All(ctx); err != nil {
			return err
		}
		same := slices.EqualFunc(old, srcs, func(p *ent.Pic, src string) bool { return p.Src == src && p.Total == total })
		if same {
			return nil
		}
		if len(old) > 0 {
			if err := s.freePics(ctx, tx, pic.PostID(postID), pic.SrcNotIn(srcs...)); err != nil {
				return err
			}
			if _, err := tx.Pic.Delete().Where(pic.PostID(postID)).Exec(ctx); err != nil {
				return err
			}
		}
	}
	if len(srcs) == 0 {
		return nil
	}
	todo := false
	for n, src := range srcs {
		c := newPic(tx, p, boardID, n, total, src)
		if i := slices.IndexFunc(old, func(p *ent.Pic) bool { return p.Src == src }); i >= 0 && (old[i].State == picGood || old[i].State == picSame) {
			o := old[i]
			c.SetState(o.State).SetThumb(o.Thumb).SetBig(o.Big).SetHash(o.Hash).SetWidth(o.Width).SetHeight(o.Height).
				SetTone(o.Tone).SetMoving(o.Moving).SetShuffle(o.Shuffle)
		} else {
			todo = true
		}
		if err := c.Exec(ctx); err != nil {
			return err
		}
	}
	if todo {
		s.emit(tx, Event{Kind: EventPics, ID: postID})
	}
	return nil
}

// ScanPics 给星图功能出现以前（或者从别的论坛搬来）的楼层找图，从新到旧，一次看一段。返回还有没有没看过的。
func (s *Service) ScanPics(ctx context.Context) (more bool, err error) {
	at, err := s.picsAt(ctx)
	if err != nil || at == 0 {
		return false, err
	}
	low := max(at-picsWindow, 0)
	ps, err := s.db.Post.Query().
		Where(post.IDLT(at), post.IDGTE(low), post.BodyContains("!["), post.MovedToIsNil(), post.Not(post.HasPics())).
		WithThread(func(q *ent.ThreadQuery) { q.Select(thread.FieldID, thread.FieldBoardID) }).
		Select(post.FieldID, post.FieldBody, post.FieldAuthorID, post.FieldThreadID).All(ctx)
	if err != nil {
		return false, err
	}
	next := strconv.Itoa(low)
	if low <= 1 {
		next = "0"
	}
	err = s.tx(ctx, func(tx *ent.Tx) error {
		var add []*ent.PicCreate
		for _, p := range ps {
			srcs, total := picSrcs(p.Body)
			for n, src := range srcs {
				add = append(add, newPic(tx, p, p.Edges.Thread.BoardID, n, total, src))
			}
		}
		for part := range slices.Chunk(add, 200) {
			if err := tx.Pic.CreateBulk(part...).Exec(ctx); err != nil {
				return err
			}
		}
		return s.putSetting(ctx, tx, picsScanKey, next)
	})
	return err == nil && next != "0", err
}

// picsAt 是以前的楼层找到哪了：这个编号往下的还没找，0 是都找过了。不走设置的缓存。
func (s *Service) picsAt(ctx context.Context) (int, error) {
	row, err := s.db.Setting.Query().Where(setting.Key(picsScanKey)).Only(ctx)
	if err == nil {
		return strconv.Atoi(row.Value)
	}
	if !ent.IsNotFound(err) {
		return 0, err
	}
	last, err := s.db.Post.Query().Order(post.ByID(entsql.OrderDesc())).FirstID(ctx)
	if ent.IsNotFound(err) {
		return 0, nil // 一层楼都没有，以后发的会自己记
	}
	return last + 1, err
}

// PicJob 是一层楼要做的小图。
type PicJob struct {
	PostID int
	Pics   []*ent.Pic // 按先后，做过的也在里面
}

// Have 是这层楼已经有几张能放的。
func (j PicJob) Have() int {
	n := 0
	for _, p := range j.Pics {
		if p.State == picGood {
			n++
		}
	}
	return n
}

// PicTodo 返回有小图要做的楼层，新的在前，楼层编号小于 before（0 是从最新的开始）。
// next 是下次的 before，0 表示后面没有了。不能放的楼层不在里面，以后能放了（移到公开的版块）再做。
func (s *Service) PicTodo(ctx context.Context, before int) (jobs []PicJob, next int, err error) {
	q := s.db.Pic.Query().Where(pic.State(picTodo))
	if before > 0 {
		q.Where(picsBefore(before))
	}
	ids, err := q.Order(pic.ByPostID(entsql.OrderDesc())).Limit(picsRows).Select(pic.FieldPostID).Ints(ctx)
	if err != nil || len(ids) == 0 {
		return nil, 0, err
	}
	if len(ids) == picsRows {
		next = ids[len(ids)-1]
	}
	for _, id := range slices.Compact(ids) {
		if id == next {
			next++ // 最后一层楼可能只取到一部分，下次从它开始
			break
		}
		jobs = append(jobs, PicJob{PostID: id})
	}
	return s.fillJobs(ctx, jobs, next)
}

// PicTodoOf 是刚发、刚改的一层楼要做的小图，没有要做的、不能放的是空的。
func (s *Service) PicTodoOf(ctx context.Context, postID int) ([]PicJob, error) {
	jobs, _, err := s.fillJobs(ctx, []PicJob{{PostID: postID}}, 0)
	return jobs, err
}

func (s *Service) fillJobs(ctx context.Context, jobs []PicJob, next int) ([]PicJob, int, error) {
	ids := make([]int, len(jobs))
	for i, j := range jobs {
		ids[i] = j.PostID
	}
	open, err := s.openPosts(ctx, ids)
	if err != nil {
		return nil, 0, err
	}
	ps, err := s.db.Pic.Query().Where(pic.PostIDIn(ids...)).Order(pic.ByN()).All(ctx)
	if err != nil {
		return nil, 0, err
	}
	of := map[int][]*ent.Pic{}
	for _, p := range ps {
		of[p.PostID] = append(of[p.PostID], p)
	}
	jobs = slices.DeleteFunc(jobs, func(j PicJob) bool { return open[j.PostID] == nil })
	for i := range jobs {
		jobs[i].Pics = of[jobs[i].PostID]
	}
	return jobs, next, nil
}

// PicTile 是做好的一张小图。
type PicTile struct {
	Thumb, Big    string // 小的、大一号的（可能没有）
	Hash          string
	Width, Height int // 小的那份
	Tone          string
	Moving        bool
}

// SavePic 记下图 id 的小图；t 为 nil 表示不能放，以后不再试。别处已经放着一样的图时先不放，返回 false。
func (s *Service) SavePic(ctx context.Context, id int, t *PicTile) (bool, error) {
	if t != nil && s.AnyVeiled() {
		src, err := s.db.Pic.Query().Where(pic.ID(id)).Select(pic.FieldSrc).Strings(ctx)
		if err != nil {
			return false, err
		}
		if len(src) == 0 || s.Veiled(src[0]) != nil {
			t = nil // 图片审查盖住了，放回来时会重新做（见 picreview.go）
		}
	}
	to := picBad
	if t != nil {
		to = picGood
	}
	if t != nil && t.Hash != "" {
		same, err := s.db.Pic.Query().Where(pic.Hash(t.Hash), pic.State(picGood), pic.IDNEQ(id)).Limit(picsRows).
			Select(pic.FieldPostID).Ints(ctx)
		if err != nil {
			return false, err
		}
		open, err := s.openPosts(ctx, same)
		if err != nil {
			return false, err
		}
		if len(open) > 0 {
			to = picSame
		}
	}
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if to == picGood && t.Hash != "" { // 现在不能放的那几张让出来，以后又能放了也不会放两次
			if err := tx.Pic.Update().Where(pic.Hash(t.Hash), pic.State(picGood), pic.IDNEQ(id)).SetState(picSame).Exec(ctx); err != nil {
				return err
			}
		}
		u := tx.Pic.Update().Where(pic.ID(id), pic.State(picTodo)).SetState(to)
		if t != nil {
			u.SetThumb(t.Thumb).SetBig(t.Big).SetHash(t.Hash).SetWidth(t.Width).SetHeight(t.Height).SetTone(t.Tone).SetMoving(t.Moving)
		}
		return u.Exec(ctx)
	})
	return to == picGood && err == nil, err
}

// openPosts 从楼层 ids 里挑出图片现在能给所有人看的，带着主题、版块和作者，不带正文。
func (s *Service) openPosts(ctx context.Context, ids []int) (map[int]*ent.Post, error) {
	out := map[int]*ent.Post{}
	if len(ids) == 0 {
		return out, nil
	}
	set, err := s.PicSettings(ctx)
	if err != nil {
		return nil, err
	}
	ps, err := s.db.Post.Query().
		Where(post.IDIn(ids...), post.DeletedAtIsNil(), post.PicsOff(PicsOn)).
		WithAuthor().
		WithThread(func(q *ent.ThreadQuery) { q.WithBoard() }).
		Select(post.FieldID, post.FieldThreadID, post.FieldAuthorID, post.FieldFloor, post.FieldCreatedAt).
		All(ctx)
	if err != nil {
		return nil, err
	}
	var threads []int
	for _, p := range ps {
		t := p.Edges.Thread
		if t == nil || t.DeletedAt != nil || t.Anonymous || t.Edges.Board == nil {
			continue
		}
		b := t.Edges.Board
		if b.ViewAccess != board.ViewAccessAll || b.Anonymous || set.Skips(b.ID) {
			continue
		}
		out[p.ID] = p
		threads = append(threads, t.ID)
	}
	if len(out) == 0 {
		return out, nil
	}
	reported, err := s.db.Report.Query().
		Where(report.PostIDIn(ids...), report.StatusEQ(report.StatusOpen)).Select(report.FieldPostID).Ints(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range reported {
		delete(out, id)
	}
	slices.Sort(threads)
	locked, err := s.db.Post.Query().
		Where(post.ThreadIDIn(slices.Compact(threads)...), post.Floor(1), post.BodyHTMLContains(markdown.ReplyOnlyTag)).
		Select(post.FieldThreadID).Ints(ctx)
	if err != nil || len(locked) == 0 {
		return out, err
	}
	for id, p := range out {
		if slices.Contains(locked, p.ThreadID) {
			delete(out, id)
		}
	}
	return out, nil
}

// PicAt 是星图翻到哪了。
//
//   - 最新的在前：Before 是上一批最后一层楼的编号，0 是从头；
//   - 随手翻（Mix）：按图的随机数从小到大，从 At 往后翻到头，再从 0 翻到 To。零值会随机挑一个开始的地方。
//
// Board 不是 0 时只看那个版块的，Thread 不是 0 时只看那个主题的。
type PicAt struct {
	Mix           bool
	Before        int
	At, To        int
	Board, Thread int
}

// PicItem 是星图上的一张图。
type PicItem struct {
	*ent.Pic
	Post *ent.Post // 带着主题、版块、作者
	Rest int       // 这个帖子在这一批里放够了，后面还有几张没放出来（只写在它的最后一张上）
}

// Pics 是星图的一批。hide 是看的人屏蔽的人。next 是下一批从哪开始，后面没有了是 nil。
//
// 一个主题在一批里最多 picsThread 张，免得满屏都是一个接龙帖；多出来的不会再出现在后面，所以在它的最后一张上
// 写明还有几张，点开能接着翻。随手翻每次从别的地方开始，跳过的下次能碰到，不用写。
func (s *Service) Pics(ctx context.Context, at PicAt, hide []int) ([]PicItem, *PicAt, error) {
	items, next, cut, err := s.pickPics(ctx, at, hide)
	if err != nil || at.Mix {
		return items, next, err
	}
	for id := range cut {
		for i := len(items) - 1; i >= 0; i-- {
			if items[i].Post.ThreadID == id {
				if items[i].Rest, err = s.picsAfter(ctx, items[i], hide); err != nil {
					return nil, nil, err
				}
				break
			}
		}
	}
	return items, next, nil
}

// pickPics 挑出一批，cut 是有图放不下的主题。
func (s *Service) pickPics(ctx context.Context, at PicAt, hide []int) (items []PicItem, next *PicAt, cut map[int]bool, err error) {
	cut = map[int]bool{}
	if at.Mix && at.At == 0 && at.To == 0 {
		at.To = 1 + int(rand.Int32N(1<<31-2))
		at.At = at.To
	}
	perThread := map[int]int{}
	for range picsRounds {
		rows, end, err := s.picRows(ctx, at)
		if err != nil {
			return nil, nil, nil, err
		}
		ids := make([]int, len(rows))
		for i, p := range rows {
			ids[i] = p.PostID
		}
		open, err := s.openPosts(ctx, slices.Compact(ids))
		if err != nil {
			return nil, nil, nil, err
		}
		for _, r := range rows {
			// 到数了。同一层楼的不拆开，下一批从后面一层楼开始。
			if len(items) >= PicsBatch && (at.Mix || r.PostID != at.Before) {
				return items, &at, cut, nil
			}
			at.Before, at.At = r.PostID, r.Shuffle+1
			p := open[r.PostID]
			if p == nil || slices.Contains(hide, p.AuthorID) || at.Board > 0 && p.Edges.Thread.BoardID != at.Board {
				continue
			}
			if perThread[p.ThreadID] >= picsThread && at.Thread == 0 {
				cut[p.ThreadID] = true
				continue
			}
			perThread[p.ThreadID]++
			items = append(items, PicItem{Pic: r, Post: p})
		}
		if !end {
			continue
		}
		if !at.Mix || at.At < at.To {
			return items, nil, cut, nil
		}
		at.At = 0 // 翻到头了，从头接着翻到开始的地方
	}
	return items, &at, cut, nil
}

// picRows 取一段做好的小图，end 表示这一头取完了。
func (s *Service) picRows(ctx context.Context, at PicAt) (rows []*ent.Pic, end bool, err error) {
	q := s.db.Pic.Query().Where(pic.State(picGood)).Limit(picsRows)
	if at.Board > 0 {
		q.Where(pic.BoardID(at.Board))
	}
	if at.Thread > 0 {
		q.Where(pic.ThreadID(at.Thread))
	}
	if at.Mix {
		q.Where(pic.ShuffleGTE(at.At)).Order(pic.ByShuffle(), pic.ByID())
		if at.At < at.To {
			q.Where(pic.ShuffleLT(at.To))
		}
		rows, err = q.All(ctx)
		return rows, len(rows) < picsRows, err
	}
	if at.Before > 0 {
		q.Where(picsBefore(at.Before))
	}
	rows, err = q.Order(pic.ByPostID(entsql.OrderDesc()), pic.ByN()).All(ctx)
	if err != nil || len(rows) < picsRows {
		return rows, true, err
	}
	// 最后一层楼可能只取到一部分，留给下一次（一层楼最多 picsPerPost 张，前面一定还有别的楼）。
	last := rows[len(rows)-1].PostID
	return slices.DeleteFunc(rows, func(p *ent.Pic) bool { return p.PostID == last }), false, nil
}

// PicCount 是做好了多少张小图，后台显示用。
func (s *Service) PicCount(ctx context.Context) (int, error) {
	return s.db.Pic.Query().Where(pic.State(picGood)).Count(ctx)
}

// CanHidePics 表示 u 能不能让这层楼的图不进星图：作者自己和版主。
func CanHidePics(u *ent.User, t *ent.Thread, p *ent.Post) bool {
	return u != nil && p.DeletedAt == nil && t.DeletedAt == nil && (p.AuthorID == u.ID || CanModerateThread(u, t))
}

// CanShowPics 表示 u 能不能把不放的放回来：版主拿掉的只有版主能放回来，作者自己不让放的只有作者能。
func CanShowPics(u *ent.User, t *ent.Thread, p *ent.Post) bool {
	if p.PicsOff == PicsOffByOP {
		return CanHidePics(u, t, p) && p.AuthorID == u.ID
	}
	return CanHidePics(u, t, p) && (p.PicsOff != PicsOffByMod || CanModerateThread(u, t))
}

// SetPicsOff 让楼层 postID 的图不进星图（off），或者放回去。版主动别人的会写管理日志。
func (s *Service) SetPicsOff(ctx context.Context, actor *ent.User, postID int, off bool) (*ent.Post, *ent.Thread, error) {
	if actor == nil {
		return nil, nil, ErrForbidden
	}
	var p *ent.Post
	var t *ent.Thread
	err := s.tx(ctx, func(tx *ent.Tx) (err error) {
		if p, t, err = s.postAndThread(ctx, tx, postID, actor); err != nil {
			return err
		}
		if p.DeletedAt != nil || t.DeletedAt != nil {
			return ErrNotFound
		}
		if !CanHidePics(actor, t, p) || !off && !CanShowPics(actor, t, p) {
			return ErrForbidden
		}
		to := PicsOn
		switch {
		case off && p.AuthorID == actor.ID:
			to = max(PicsOffByOP, p.PicsOff)
		case off:
			to = PicsOffByMod
		}
		if to == p.PicsOff {
			return nil
		}
		if p, err = tx.Post.UpdateOneID(p.ID).SetPicsOff(to).SetUpdatedAt(p.UpdatedAt).Save(ctx); err != nil {
			return err
		}
		if !off {
			s.emit(tx, Event{Kind: EventPics, ID: p.ID})
		} else if err := s.freePics(ctx, tx, pic.PostID(p.ID)); err != nil {
			return err
		}
		if p.AuthorID == actor.ID {
			return nil
		}
		act := modlog.ActionPicsOn
		if off {
			act = modlog.ActionPicsOff
		}
		return s.writeLog(ctx, tx, actor, modLog{action: act, thread: t, floor: p.Floor, targetUser: p.AuthorID})
	})
	return p, t, err
}

// noPics 是发帖时勾没勾"不放进星图"对应的 post.pics_off。
func noPics(off bool) int {
	if off {
		return PicsOffByOP
	}
	return PicsOn
}

// picsBefore 是楼层编号比 id 小的图（外键的列，Ent 不生成比大小的条件）。
func picsBefore(id int) predicate.Pic {
	return func(sel *entsql.Selector) { sel.Where(entsql.LT(sel.C(pic.FieldPostID), id)) }
}
