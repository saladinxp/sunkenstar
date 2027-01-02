package forum

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/bookmark"
	"sunkenstar/internal/ent/draw"
	"sunkenstar/internal/ent/drawwinner"
	"sunkenstar/internal/ent/heldpost"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/pic"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/reaction"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/threadwatch"
	"sunkenstar/internal/markdown"
)

// 拆帖（版主）：把几层楼挪到新主题或者已有的主题（MovePosts），拆错了整个放回去（PutBack）。
// 两个不相干的主题不能并成一个：那等于把其中一个人的帖子弄没了。v0.9.4 能并，已经并走的旧地址照样转过去（MergedInto）。
//
// 楼层号是连续的，分页、回复第几楼、别人贴出去的地址都靠它，所以别的楼层一律不重新编号：
//   - 挪走的那一行（连同表态、楼中楼、打赏、举报、编辑历史，它们都跟着楼层 ID）改成新主题里的楼层；
//   - 原处补一行空位（moved_to 不为空，算删掉的），页面上写"移到了哪里"；
//   - 挪到已有的主题时接在最后面，按原来的先后；发言时间不变。
//
// 挪错了再挪回去，会回到原来的空位上，和没挪过一样。
// 匿名主题的楼层不能挪出去也不能挪进来：代号是按主题分的，挪了就露出名字了。

// MaxMove 是一次最多挪多少层楼：SQLite 写的时候别人都要等。
const MaxMove = 1000

// Vacant 表示这一行是楼层挪走以后留下的空位。
func Vacant(p *ent.Post) bool { return p != nil && p.MovedTo != nil }

// Merged 表示主题整个去了别的主题：拆出来又放回去的（PutBack），或者 v0.9.4 并走的。
func Merged(t *ent.Thread) bool { return t != nil && t.MovedTo != nil }

// MoveInput 是挪楼层时填的东西。To 为 0 时新开一个主题。
type MoveInput struct {
	Floors  []int
	To      int
	Title   string
	BoardID int
}

// ParseFloors 把"3、5-8, 12"这样的写法变成楼层号（从小到大，不重复）。last 是最后一层，"5-"是从 5 楼到最后。
// 写得不对时 ok 是 false。
func ParseFloors(s string, last int) (floors []int, ok bool) {
	s = strings.Map(func(r rune) rune {
		switch {
		case r >= '０' && r <= '９':
			return r - '０' + '0'
		case slices.Contains([]rune{'，', '、', '；', ';', '\n', '\t', '\u3000'}, r):
			return ','
		case slices.Contains([]rune{'–', '—', '－', '~', '～', '到', '至'}, r):
			return '-'
		case slices.Contains([]rune{'#', '楼', '层'}, r):
			return -1
		}
		return r
	}, s)
	for strings.Contains(s, " -") || strings.Contains(s, "- ") {
		s = strings.ReplaceAll(strings.ReplaceAll(s, " -", "-"), "- ", "-")
	}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		a, b, ranged := strings.Cut(f, "-")
		from, err := strconv.Atoi(a)
		if err != nil || from < 1 {
			return nil, false
		}
		to := from
		if ranged {
			if to = last; b != "" {
				if to, err = strconv.Atoi(b); err != nil {
					return nil, false
				}
			}
		}
		to = min(to, last)
		for n := from; n <= to; n++ {
			floors = append(floors, n)
		}
		if to < from && ranged && b != "" && from <= last {
			return nil, false // 写反了
		}
	}
	slices.Sort(floors)
	return slices.Compact(floors), true
}

// FloorsText 把楼层号写成"#3 #5-8"，管理日志里用。
func FloorsText(floors []int) string {
	var b strings.Builder
	for i := 0; i < len(floors); {
		j := i
		for j+1 < len(floors) && floors[j+1] == floors[j]+1 {
			j++
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString("#" + strconv.Itoa(floors[i]))
		if j > i {
			b.WriteString("-" + strconv.Itoa(floors[j]))
		}
		i = j + 1
	}
	return b.String()
}

// movable 检查 actor 能不能从主题 t 里往外挪、往里面挪。
func movable(actor *ent.User, t *ent.Thread) error {
	switch {
	case t.DeletedAt != nil:
		return ErrNotFound
	case !CanModerateThread(actor, t):
		return ErrForbidden
	}
	return nil
}

// moveTarget 读出要挪过去的主题 id（已经锁住了）。不行的时候说清楚是哪里不行。
func (s *Service) moveTarget(ctx context.Context, tx *ent.Tx, actor *ent.User, from *ent.Thread, id int) (*ent.Thread, error) {
	if id == from.ID {
		return nil, FormError{"to": "err.move_same"}
	}
	to, err := s.threadTx(ctx, tx, id, actor)
	if err != nil {
		if ent.IsNotFound(err) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrLogin) {
			return nil, FormError{"to": "err.move_gone"}
		}
		return nil, err
	}
	switch movable(actor, to) {
	case ErrNotFound:
		return nil, FormError{"to": "err.move_gone"}
	case ErrForbidden:
		return nil, FormError{"to": "err.move_not_yours"}
	}
	if to.Anonymous {
		return nil, FormError{"to": "err.move_anon"}
	}
	return to, nil
}

// MovePosts 把主题 threadID 里的几层楼挪走（管得了两边的版主），返回挪到了哪个主题、挪过去的第一层。
// 挑的楼层里已经删掉的、早就挪走了的跳过。新开主题时，最前面的那层楼成为 1 楼，它的作者就是楼主。
func (s *Service) MovePosts(ctx context.Context, actor *ent.User, threadID int, in MoveInput) (*ent.Thread, *ent.Post, error) {
	if !IsModerator(actor) {
		return nil, nil, ErrForbidden
	}
	title := strings.Join(strings.Fields(in.Title), " ")
	var to *ent.Thread
	var first *ent.Post
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockRows(ctx, tx, thread.Table, forNoKeyUpdate, threadID, in.To); err != nil {
			return err
		}
		from, err := s.threadTx(ctx, tx, threadID, actor)
		if err != nil {
			return err
		}
		if err := movable(actor, from); err != nil {
			return err
		}
		if from.Anonymous {
			return FormError{"floors": "err.move_anon"}
		}
		ps, err := s.pickPosts(ctx, tx, from, in.Floors)
		if err != nil {
			return err
		}
		next, born := 0, in.To == 0
		if born {
			if to, err = s.splitOff(ctx, tx, actor, title, in.BoardID, ps[0]); err != nil {
				return err
			}
			next = 1
		} else {
			if to, err = s.moveTarget(ctx, tx, actor, from, in.To); err != nil {
				return err
			}
			next = to.ReplyCount + 2
		}
		floors := make([]int, len(ps))
		for i, p := range ps {
			floors[i] = p.Floor
		}
		if ps, err = s.relocate(ctx, tx, actor, from, to, ps, next, true); err != nil {
			return err
		}
		first = ps[0]
		// 原来的主题：最后发言的人和热度按留下来的算。
		if err := s.retally(ctx, tx, from.ID); err != nil {
			return err
		}
		if err := s.retally(ctx, tx, to.ID); err != nil {
			return err
		}
		if to, err = tx.Thread.Query().Where(thread.ID(to.ID)).WithBoard().Only(ctx); err != nil {
			return err
		}
		if err := s.movedNotes(ctx, tx, actor, to, ps); err != nil {
			return err
		}
		if born {
			if to.VideoURL != "" || to.ImageTodo == ImageMake {
				s.emit(tx, Event{Kind: EventCover, ThreadID: to.ID})
			}
			if err := tx.Board.UpdateOneID(to.BoardID).AddThreadCount(1).Exec(ctx); err != nil {
				return err
			}
		}
		l := modLog{action: modlog.ActionPostMove, thread: from, detail: FloorsText(floors) + " → " + to.Title + " (/t/" + strconv.Itoa(to.ID) + ")", floor: floors[0]}
		if len(ps) == 1 {
			l.targetUser = ps[0].AuthorID
		}
		return s.writeLog(ctx, tx, actor, l)
	})
	if err != nil {
		return nil, nil, err
	}
	return to, first, nil
}

// pickPosts 取出要挪的楼层，从小到大。
func (s *Service) pickPosts(ctx context.Context, tx *ent.Tx, from *ent.Thread, floors []int) ([]*ent.Post, error) {
	switch {
	case len(floors) == 0:
		return nil, FormError{"floors": "err.move_none"}
	case slices.Contains(floors, 1):
		return nil, FormError{"floors": "err.move_first"}
	case len(floors) > MaxMove:
		return nil, FormError{"floors": "err.move_many"}
	}
	ps, err := tx.Post.Query().Where(post.ThreadID(from.ID), post.FloorIn(floors...), post.DeletedAtIsNil()).
		Order(post.ByFloor()).All(ctx)
	if err != nil {
		return nil, err
	}
	if len(ps) == 0 {
		return nil, FormError{"floors": "err.move_none"}
	}
	ids := postIDs(ps)
	if from.AnswerID != nil && slices.Contains(ids, *from.AnswerID) {
		return nil, FormError{"floors": "err.move_answer"}
	}
	if won, err := tx.DrawWinner.Query().Where(drawwinner.PostIDIn(ids...)).Exist(ctx); err != nil {
		return nil, err
	} else if won {
		return nil, FormError{"floors": "err.move_drawn"}
	}
	return ps, nil
}

func postIDs(ps []*ent.Post) []int {
	ids := make([]int, len(ps))
	for i, p := range ps {
		ids[i] = p.ID
	}
	return ids
}

// splitOff 建一个空的新主题，等着把 op 挪进去当 1 楼。
func (s *Service) splitOff(ctx context.Context, tx *ent.Tx, actor *ent.User, title string, boardID int, op *ent.Post) (*ent.Thread, error) {
	fe := FormError{}
	if n := utf8.RuneCountInString(title); n < minTitle || n > maxTitle {
		fe["title"] = "err.title_length"
	}
	if err := s.lockBoard(ctx, tx, boardID); err != nil {
		return nil, err
	}
	b, err := tx.Board.Get(ctx, boardID)
	switch {
	case ent.IsNotFound(err):
		fe["board"] = "err.board_missing"
	case err != nil:
		return nil, err
	case !s.CanMoveTo(actor, b):
		fe["board"] = "err.move_denied"
	}
	if len(fe) > 0 {
		return nil, fe
	}
	pic, pics := threadImage(op.Body)
	return tx.Thread.Create().
		SetTitle(title).SetBoardID(b.ID).SetAuthorID(op.AuthorID).
		SetLastPostAt(op.CreatedAt).SetLastPosterID(op.AuthorID).
		SetVideoURL(markdown.FirstVideo(op.Body)).
		SetImageURL(pic).SetImageCount(pics).SetImageTodo(imageTodo(pic)).
		SetCreatedAt(op.CreatedAt).SetUpdatedAt(s.Now()).
		Save(ctx)
}

// relocate 把 ps（都在 from 里，从小到大）改到 to 里，从 next 楼开始接着排；原来就是从 to 挪出来的，回到原来的空位。
// mark 表示在原处留空位。两个主题都要先锁住。返回改好的楼层，先后和 ps 一样。
func (s *Service) relocate(ctx context.Context, tx *ent.Tx, actor *ent.User, from, to *ent.Thread, ps []*ent.Post, next int, mark bool) ([]*ent.Post, error) {
	now := s.Now()
	ids := postIDs(ps)
	homes := map[int]*ent.Post{} // 楼层 ID → 它在 to 里原来的空位
	back, err := tx.Post.Query().Where(post.ThreadID(to.ID), post.MovedToNotNil(), post.MovedToIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, v := range back {
		homes[*v.MovedTo] = v
	}
	at := map[int]int{} // 原来的楼层号 → 现在的
	out := make([]*ent.Post, len(ps))
	for i, p := range ps {
		upd := tx.Post.UpdateOneID(p.ID).SetThreadID(to.ID).SetUpdatedAt(p.UpdatedAt).ClearReplyToFloor()
		floor := next
		if v := homes[p.ID]; v != nil {
			if err := tx.Post.DeleteOneID(v.ID).Exec(ctx); err != nil {
				return nil, err
			}
			floor = v.Floor
			upd.ClearMovedFrom().SetNillableReplyToFloor(v.ReplyToFloor)
			if v.MovedFrom != nil {
				upd.SetMovedFrom(*v.MovedFrom)
			}
		} else {
			next++
			upd.SetMovedFrom(from.ID)
			// 回复的那层楼也一起挪了的，跟着改号；没挪的话"回复 3 楼"就指错了，去掉。
			if p.ReplyToFloor != nil && at[*p.ReplyToFloor] > 0 {
				upd.SetReplyToFloor(at[*p.ReplyToFloor])
			}
		}
		at[p.Floor] = floor
		if out[i], err = upd.SetFloor(floor).Save(ctx); err != nil {
			return nil, err
		}
		if !mark {
			continue
		}
		c := tx.Post.Create().
			SetThreadID(from.ID).SetFloor(p.Floor).SetAuthorID(p.AuthorID).
			SetBody("-").SetBodyHTML("").
			SetNillableReplyToFloor(p.ReplyToFloor).SetNillableMovedFrom(p.MovedFrom).
			SetMovedTo(p.ID).SetDeletedAt(now).SetDeletedBy(actor.ID).
			SetCreatedAt(p.CreatedAt).SetUpdatedAt(now)
		if err := c.Exec(ctx); err != nil {
			return nil, err
		}
	}
	n := 0
	for part := range slices.Chunk(ids, 1000) {
		k, err := tx.Reaction.Query().Where(reaction.PostIDIn(part...)).Count(ctx)
		if err != nil {
			return nil, err
		}
		n += k
		if err := s.movePics(ctx, tx, to, pic.PostIDIn(part...)); err != nil {
			return nil, err
		}
	}
	if err := tx.Thread.UpdateOneID(from.ID).SetReactionCount(max(from.ReactionCount-n, 0)).SetUpdatedAt(from.UpdatedAt).Exec(ctx); err != nil {
		return nil, err
	}
	last := max(to.ReplyCount+1, next-1)
	return out, tx.Thread.UpdateOneID(to.ID).AddReactionCount(n).SetReplyCount(last - 1).Exec(ctx)
}

// retally 按还在的楼层重新算最后一次发言和热度。
func (s *Service) retally(ctx context.Context, tx *ent.Tx, threadID int) error {
	t, err := tx.Thread.Get(ctx, threadID)
	if err != nil {
		return err
	}
	if err := s.lastPost(ctx, tx, t); err != nil {
		return err
	}
	return tx.Thread.UpdateOneID(t.ID).
		SetHotScore(hotOf(t, t.ReplyCount, t.ReactionCount, s.Now())).
		SetUpdatedAt(t.UpdatedAt).
		Exec(ctx)
}

// movedNotes 告诉挪走的楼层的作者一声，一个人只说一次（挂在他最前面的那层楼上）。
func (s *Service) movedNotes(ctx context.Context, tx *ent.Tx, actor *ent.User, to *ent.Thread, ps []*ent.Post) error {
	who := recipients{}
	at := map[int]int{}
	for _, p := range ps {
		if p.DeletedAt != nil {
			continue
		}
		who.add(p.AuthorID, notification.KindMoved)
		if at[p.AuthorID] == 0 {
			at[p.AuthorID] = p.ID
		}
	}
	uids, err := s.notifyList(ctx, tx, actor.ID, to, who)
	if err != nil {
		return err
	}
	now := s.Now()
	for part := range slices.Chunk(uids, notifyChunk) {
		bulk := make([]*ent.NotificationCreate, len(part))
		for i, id := range part {
			bulk[i] = tx.Notification.Create().
				SetUserID(id).SetActorID(actor.ID).SetPostID(at[id]).
				SetKind(notification.KindMoved).SetCreatedAt(now)
		}
		err := tx.Notification.CreateBulk(bulk...).
			OnConflictColumns(notification.FieldUserID, notification.FieldPostID).
			Update(func(u *ent.NotificationUpsert) {
				u.UpdateActorID().ClearCommentID().UpdateKind().UpdateCreatedAt().ClearReadAt()
			}).
			Exec(ctx)
		if err != nil {
			return err
		}
	}
	return nil
}

// SplitFrom 是主题 t 从哪个主题拆出来的，没有、已经不在了、viewer 管不了那边时返回 nil。
// grown 表示拆出来以后有人在这里回了新的：不能再整个放回去，不然他们回的这个帖子就没了。
func (s *Service) SplitFrom(ctx context.Context, viewer *ent.User, t *ent.Thread) (from *ent.Thread, grown bool, err error) {
	id, err := splitFrom(ctx, s.db, t.ID)
	if err != nil || id == 0 {
		return nil, false, err
	}
	from, err = s.db.Thread.Query().Where(thread.ID(id)).WithBoard().Only(ctx)
	if ent.IsNotFound(err) || err == nil && movable(viewer, from) != nil {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	grown, err = grownSince(ctx, s.db, t.ID, id)
	return from, grown, err
}

// splitFrom 是主题 id 的 1 楼从哪个主题挪来的（那边还给它留着空位），不是拆出来的返回 0。
func splitFrom(ctx context.Context, db *ent.Client, id int) (int, error) {
	op, err := db.Post.Query().Where(post.ThreadID(id), post.Floor(1)).Only(ctx)
	if ent.IsNotFound(err) || err == nil && op.MovedFrom == nil {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	kept, err := db.Post.Query().Where(post.ThreadID(*op.MovedFrom), post.MovedTo(op.ID)).Exist(ctx)
	if err != nil || !kept {
		return 0, err
	}
	return *op.MovedFrom, nil
}

// grownSince 看主题 id 里有没有不是从主题 from 挪来的楼层（删掉的不算）。
func grownSince(ctx context.Context, db *ent.Client, id, from int) (bool, error) {
	return db.Post.Query().Where(post.ThreadID(id), post.DeletedAtIsNil(), post.Or(post.MovedFromIsNil(), post.MovedFromNEQ(from))).Exist(ctx)
}

// PutBack 把拆出来的主题 id 整个放回原来的主题（管得了两边的版主），每层回到原来的楼层，返回那个主题和这里的 1 楼现在的楼层。
// 这个主题算删掉的，打开它的地址会转过去；收藏、关注它的人改成收藏、关注那边。
func (s *Service) PutBack(ctx context.Context, actor *ent.User, id int) (*ent.Thread, *ent.Post, error) {
	if !IsModerator(actor) {
		return nil, nil, ErrForbidden
	}
	var to *ent.Thread
	var first *ent.Post
	err := s.tx(ctx, func(tx *ent.Tx) error {
		home, err := splitFrom(ctx, tx.Client(), id)
		if err != nil {
			return err
		}
		if err := s.lockRows(ctx, tx, thread.Table, forNoKeyUpdate, id, home); err != nil {
			return err
		}
		from, err := s.threadTx(ctx, tx, id, actor)
		if err != nil {
			return err
		}
		if err := movable(actor, from); err != nil {
			return err
		}
		if home == 0 {
			return FormError{"back": "err.back_gone"}
		}
		if to, err = s.moveTarget(ctx, tx, actor, from, home); err != nil {
			var fe FormError
			if errors.As(err, &fe) {
				return FormError{"back": fe["to"]}
			}
			return err
		}
		if err := s.canPutBack(ctx, tx, from, home); err != nil {
			return err
		}
		// 这里的空位留着就行；删掉的楼层跟着走，版主还能看到、能恢复。
		ps, err := tx.Post.Query().Where(post.ThreadID(from.ID), post.MovedToIsNil()).Order(post.ByFloor()).All(ctx)
		if err != nil {
			return err
		}
		switch {
		case len(ps) == 0 || ps[0].Floor != 1:
			return ErrNotFound
		case len(ps) > MaxMove:
			return FormError{"back": "err.move_many"}
		}
		floors := make([]int, len(ps))
		for i, p := range ps {
			floors[i] = p.Floor
		}
		if ps, err = s.relocate(ctx, tx, actor, from, to, ps, to.ReplyCount+2, false); err != nil {
			return err
		}
		first = ps[0]
		now := s.Now()
		if err := tx.Thread.UpdateOneID(from.ID).SetMovedTo(first.ID).SetDeletedAt(now).SetDeletedBy(actor.ID).SetUpdatedAt(from.UpdatedAt).Exec(ctx); err != nil {
			return err
		}
		if err := s.moveFans(ctx, tx, from.ID, to.ID); err != nil {
			return err
		}
		if err := s.retally(ctx, tx, to.ID); err != nil {
			return err
		}
		if to, err = tx.Thread.Query().Where(thread.ID(to.ID)).WithBoard().Only(ctx); err != nil {
			return err
		}
		if err := s.movedNotes(ctx, tx, actor, to, ps); err != nil {
			return err
		}
		if err := tx.Board.UpdateOneID(from.BoardID).AddThreadCount(-1).Exec(ctx); err != nil {
			return err
		}
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionPostMove, thread: from, targetUser: from.AuthorID, floor: 1,
			detail: FloorsText(floors) + " → " + to.Title + " (/t/" + strconv.Itoa(to.ID) + ")"})
	})
	if err != nil {
		return nil, nil, err
	}
	return to, first, nil
}

// canPutBack 检查拆出来的主题 t（已经锁住了）现在还能不能整个放回主题 home。
func (s *Service) canPutBack(ctx context.Context, tx *ent.Tx, t *ent.Thread, home int) error {
	if t.AnswerID != nil {
		return FormError{"back": "err.move_answer"}
	}
	if grown, err := grownSince(ctx, tx.Client(), t.ID, home); err != nil {
		return err
	} else if grown {
		return FormError{"back": "err.back_grown"}
	}
	if drawn, err := tx.Draw.Query().Where(draw.ThreadID(t.ID)).Exist(ctx); err != nil {
		return err
	} else if drawn {
		return FormError{"back": "err.back_draw"}
	}
	// 等审核的回帖记着的是这个主题，放回去以后就通不过了。
	if held, err := tx.HeldPost.Query().Where(heldpost.ThreadID(t.ID), heldpost.StatusEQ(heldpost.StatusPending)).Exist(ctx); err != nil {
		return err
	} else if held {
		return FormError{"back": "err.back_held"}
	}
	return nil
}

// moveFans 把收藏（和定的提醒）、关注主题 from 的人改成收藏、关注 to，写到一半的回帖也跟过去。两边都收藏了的只留一份。
func (s *Service) moveFans(ctx context.Context, tx *ent.Tx, from, to int) error {
	marks, err := tx.Bookmark.Query().Where(bookmark.ThreadID(from)).Order(bookmark.ByID()).All(ctx)
	if err != nil {
		return err
	}
	for _, m := range marks {
		if err := ignoreConflict(tx.Bookmark.Create().SetUserID(m.UserID).SetThreadID(to).SetCreatedAt(m.CreatedAt).
			SetNillableRemindAt(m.RemindAt).SetRemindNote(m.RemindNote).
			OnConflictColumns(bookmark.FieldUserID, bookmark.FieldThreadID).DoNothing().Exec(ctx)); err != nil {
			return err
		}
		if m.RemindAt == nil {
			continue
		}
		// 那边也收藏了、但是没定提醒的，把这边的提醒带过去。
		if err := tx.Bookmark.Update().Where(bookmark.UserID(m.UserID), bookmark.ThreadID(to), bookmark.RemindAtIsNil()).
			SetRemindAt(*m.RemindAt).SetRemindNote(m.RemindNote).Exec(ctx); err != nil {
			return err
		}
	}
	if _, err := tx.Bookmark.Delete().Where(bookmark.ThreadID(from)).Exec(ctx); err != nil {
		return err
	}
	n, err := tx.Bookmark.Query().Where(bookmark.ThreadID(to)).Count(ctx)
	if err != nil {
		return err
	}
	if err := tx.Thread.UpdateOneID(to).SetBookmarkCount(n).Exec(ctx); err != nil {
		return err
	}
	if err := tx.Thread.UpdateOneID(from).SetBookmarkCount(0).Exec(ctx); err != nil {
		return err
	}
	watches, err := tx.ThreadWatch.Query().Where(threadwatch.ThreadID(from)).Order(threadwatch.ByID()).All(ctx)
	if err != nil {
		return err
	}
	for _, w := range watches {
		if err := ignoreConflict(tx.ThreadWatch.Create().SetUserID(w.UserID).SetThreadID(to).SetCreatedAt(w.CreatedAt).
			OnConflictColumns(threadwatch.FieldUserID, threadwatch.FieldThreadID).DoNothing().Exec(ctx)); err != nil {
			return err
		}
	}
	if _, err := tx.ThreadWatch.Delete().Where(threadwatch.ThreadID(from)).Exec(ctx); err != nil {
		return err
	}
	return moveDrafts(ctx, tx, from, to)
}

// MergedInto 是主题 id 放回去（或者 v0.9.4 并走）以后原来的 1 楼现在的楼层 ID。还在的返回 0。
func (s *Service) MergedInto(ctx context.Context, id int) (int, error) {
	t, err := s.db.Thread.Query().Where(thread.ID(id), thread.MovedToNotNil()).Only(ctx)
	if ent.IsNotFound(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return *t.MovedTo, nil
}

// MovedRef 是"移到了哪里""从哪里移来"要写的东西。看的人看不到那边时 Title 是空的。
type MovedRef struct {
	ThreadID, Floor int
	Title           string
	Gone            bool // 那个主题放回去了、并走了（见 Merged），没有地址可以去
}

// MovedTo 查空位指着的那些楼层现在在哪：楼层 ID → 去处。
func (s *Service) MovedTo(ctx context.Context, viewer *ent.User, postIDs []int) (map[int]MovedRef, error) {
	out := map[int]MovedRef{}
	if len(postIDs) == 0 {
		return out, nil
	}
	ps, err := s.db.Post.Query().Where(post.IDIn(postIDs...), post.DeletedAtIsNil()).
		WithThread(func(q *ent.ThreadQuery) { q.WithBoard() }).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range ps {
		if t := p.Edges.Thread; t != nil && t.DeletedAt == nil && s.threadErr(viewer, t) == nil {
			out[p.ID] = MovedRef{ThreadID: t.ID, Floor: p.Floor, Title: t.Title}
		}
	}
	return out, nil
}

// MovedFrom 查楼层是从哪些主题挪过来的：主题 ID → 来处。
func (s *Service) MovedFrom(ctx context.Context, viewer *ent.User, threadIDs []int) (map[int]MovedRef, error) {
	out := map[int]MovedRef{}
	if len(threadIDs) == 0 {
		return out, nil
	}
	ts, err := s.db.Thread.Query().Where(thread.IDIn(threadIDs...)).WithBoard().All(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range ts {
		if s.threadErr(viewer, t) == nil && (t.DeletedAt == nil || Merged(t)) {
			out[t.ID] = MovedRef{ThreadID: t.ID, Title: t.Title, Gone: Merged(t)}
		}
	}
	return out, nil
}

// moveListSize 是挑楼层时一页列多少层。
const moveListSize = 100

// MovePageOf 是挑楼层时第 floor 层在第几页。
func (s *Service) MovePageOf(floor int) int { return (max(floor, 1)-1)/moveListSize + 1 }

// MoveList 是主题里能挪的楼层的第 page 页（没删的，1 楼不算），带作者，以及一共几页。
func (s *Service) MoveList(ctx context.Context, t *ent.Thread, page int) ([]*ent.Post, int, error) {
	pages := s.MovePageOf(t.ReplyCount + 1)
	page = min(max(page, 1), pages)
	ps, err := s.db.Post.Query().
		Where(post.ThreadID(t.ID), post.FloorGT(max((page-1)*moveListSize, 1)), post.FloorLTE(page*moveListSize), post.DeletedAtIsNil()).
		WithAuthor().Order(post.ByFloor()).All(ctx)
	return ps, pages, err
}

// CheckMove 看能不能这样挪到 in.To，不动手；行的话返回要去的主题，带版块和作者，给版主认一下是不是它。
func (s *Service) CheckMove(ctx context.Context, actor *ent.User, threadID int, in MoveInput) (*ent.Thread, error) {
	if !IsModerator(actor) {
		return nil, ErrForbidden
	}
	var to *ent.Thread
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockRows(ctx, tx, thread.Table, forNoKeyUpdate, threadID, in.To); err != nil {
			return err
		}
		from, err := s.threadTx(ctx, tx, threadID, actor)
		if err != nil {
			return err
		}
		if err := movable(actor, from); err != nil {
			return err
		}
		if from.Anonymous {
			return FormError{"floors": "err.move_anon"}
		}
		if _, err := s.pickPosts(ctx, tx, from, in.Floors); err != nil {
			return err
		}
		to, err = s.moveTarget(ctx, tx, actor, from, in.To)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Thread(ctx, to.ID)
}
