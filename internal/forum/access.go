package forum

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
)

// 版块权限：每个版块能单独设谁能看、谁能发主题、谁能回帖（楼中楼跟着回帖走）。默认都是所有人。
//
//   - 谁能看：所有人、登录的人、会员、指定的人（见 boardguests.go）、只有版主。看不到的版块当作不存在（404），
//     登录就能看的让游客先登录，会员版块列得出标题，点进去说"会员才能看"（见 vip.go）；
//   - 谁能发主题、谁能回帖：所有人、达到门槛的人（等级、注册天数）、只有版主。公告版就是"主题只有版主能发"；
//   - 版主指管理员、全站版主和这个版块的版块版主，他们在这个版块里什么限制都没有；
//   - 不是所有人都能看的版块不进订阅、站点地图、排行榜、今日看点和沉星（这些对谁都是同一份），
//     列表、搜索、个人主页、收藏、关注、通知里只有看得到的人才列出来；
//   - 看得到就能点表情、投票、押竞猜、打赏、收藏、举报，不能回帖的版块（公告）里也行。
//
// 过了这一关，还要看现在是不是发言时段（见 hours.go）。
//
// 每次都查数据库里现在的设置，不缓存：改了马上生效，收紧权限以后没有一个旧的副本还放人进去。
// 受限的版块没几个，一条小查询就够。

// ErrLogin 表示登录以后才能看（"登录可见"的版块，游客打开时）。网页上跳到登录页。
var ErrLogin = errors.New("forum: login required")

// 版块权限的选项，后台表单按这个顺序列。
var (
	ViewAccesses   = []board.ViewAccess{board.ViewAccessAll, board.ViewAccessMembers, board.ViewAccessVip, board.ViewAccessGuests, board.ViewAccessStaff}
	ThreadAccesses = []board.ThreadAccess{board.ThreadAccessAll, board.ThreadAccessTrusted, board.ThreadAccessStaff}
	ReplyAccesses  = []board.ReplyAccess{board.ReplyAccessAll, board.ReplyAccessTrusted, board.ReplyAccessStaff}
)

// MaxBoardDays 是门槛里注册天数最多填多少。
const MaxBoardDays = 3650

// BoardDenied 说明一个人为什么不能在某个版块发主题或者回帖。
type BoardDenied struct {
	Reply    bool // 说的是回帖（楼中楼也算），不然是发主题
	Staff    bool // 只有版主能发；不然是没到下面的门槛
	VIP      bool // 会员版块，他不是会员（或者到期了）
	MinLevel int  // 要达到的等级，0 表示不看
	MinDays  int  // 要注册满的天数，0 表示不看
	Level    int  // 这个人现在的等级，游客是 0
	Days     int  // 这个人注册满了几天

	// 上面的都没问题，只是现在是休息时间（见 hours.go）。
	Resting  bool
	OwnHours bool      // 时段是版块自己的，不是全站的
	Hours    WeekHours // 能发言的时段
	Now      time.Time // 查的时候是几点（站点时区）
	Opens    time.Time // 下一次什么时候能发言（站点时区）
}

func (d *BoardDenied) Error() string {
	if d.Resting {
		return "forum: outside posting hours"
	}
	if d.VIP {
		return "forum: only premium members can post in this board"
	}
	if d.Staff {
		return "forum: only moderators can post in this board"
	}
	return "forum: below the threshold of this board"
}

// CanViewBoard 表示 u（游客是 nil）在 now 这个时候看不看得到版块 b。会员会到期，所以要看时间。
func CanViewBoard(u *ent.User, b *ent.Board, now time.Time) bool {
	switch b.ViewAccess {
	case board.ViewAccessAll:
		return true
	case board.ViewAccessMembers:
		return u != nil
	case board.ViewAccessVip:
		if IsVIP(u, now) {
			return true
		}
	case board.ViewAccessGuests:
		if u != nil && strings.Contains(u.SeeBoards, boardKey(b.ID)) {
			return true
		}
	}
	return CanModerateBoard(u, b.ID)
}

// CanView 表示 u（游客是 nil）现在看不看得到版块 b。
func (s *Service) CanView(u *ent.User, b *ent.Board) bool { return CanViewBoard(u, b, s.Now()) }

// BoardPublic 表示谁都能看这个版块（游客也行）：能进订阅、站点地图这些对谁都一样的地方。
func BoardPublic(b *ent.Board) bool { return b != nil && b.ViewAccess == board.ViewAccessAll }

// viewErr 是看不到版块 b 时该返回的错误，看得到时是 nil。会员版块返回 *VIPError。
func (s *Service) viewErr(u *ent.User, b *ent.Board) error {
	switch {
	case s.CanView(u, b):
		return nil
	case u == nil && b.ViewAccess == board.ViewAccessMembers:
		return ErrLogin
	case IsVIPBoard(b):
		return &VIPError{Board: b}
	}
	return ErrNotFound
}

// threadErr 和 viewErr 一样，看的是主题 t（带着版块）。自己在会员版块里开的主题，会员到期以后也看得到。
func (s *Service) threadErr(u *ent.User, t *ent.Thread) error {
	b := t.Edges.Board
	if IsVIPBoard(b) && u != nil && t.AuthorID == u.ID {
		return nil
	}
	err := s.viewErr(u, b)
	if v, ok := err.(*VIPError); ok {
		if t.DeletedAt != nil {
			return ErrNotFound // 列表里已经没有了，标题也不能再露出来
		}
		v.Thread = t
	}
	return err
}

// ThreadDenied 说明 u 现在为什么不能在版块 b 发主题，能发时返回 nil。游客按没到门槛算。
// site 是全站的发言时段（HoursSettings）。权限和时段都过不去时说权限：等到开放了也还是不能发。
func (s *Service) ThreadDenied(u *ent.User, b *ent.Board, site HoursSettings) *BoardDenied {
	if d := s.denied(u, b, string(b.ThreadAccess), false); d != nil {
		return d
	}
	return s.resting(u, b, site, false)
}

// ReplyDenied 说明 u 现在为什么不能在版块 b 回帖、发楼中楼，能回时返回 nil。
func (s *Service) ReplyDenied(u *ent.User, b *ent.Board, site HoursSettings) *BoardDenied {
	if d := s.denied(u, b, string(b.ReplyAccess), true); d != nil {
		return d
	}
	return s.resting(u, b, site, true)
}

// CanMoveTo 表示 u 能把主题移到版块 b：看得到，也能在那里发主题。移动不算发言，不看发言时段。
func (s *Service) CanMoveTo(u *ent.User, b *ent.Board) bool {
	return s.CanView(u, b) && s.ThreadDenied(u, b, anyTime) == nil
}

func (s *Service) denied(u *ent.User, b *ent.Board, access string, reply bool) *BoardDenied {
	if IsVIPBoard(b) && !s.CanView(u, b) {
		return &BoardDenied{Reply: reply, VIP: true}
	}
	if access == string(board.ThreadAccessAll) || CanModerateBoard(u, b.ID) {
		return nil
	}
	d := &BoardDenied{Reply: reply, Staff: access != string(board.ThreadAccessTrusted)}
	if d.Staff {
		return d
	}
	d.MinLevel, d.MinDays = b.MinLevel, b.MinDays
	if u == nil {
		return d
	}
	d.Level = UserLevel(u).N
	d.Days = max(int(s.Now().Sub(u.CreatedAt)/(24*time.Hour)), 0)
	if d.Level >= d.MinLevel && d.Days >= d.MinDays {
		return nil
	}
	return d
}

// BoardFor 按路径查版块给 u 看。看不到时返回 ErrLogin、ErrNotFound 或者 *VIPError（带着版块）。
func (s *Service) BoardFor(ctx context.Context, slug string, u *ent.User) (*ent.Board, error) {
	b, err := s.BoardBySlug(ctx, slug)
	if err != nil {
		return nil, err
	}
	if err := s.viewErr(u, b); err != nil {
		return nil, err
	}
	return b, nil
}

// BoardsFor 是导航里给 u 列出来的版块：看得到的，加上登录以后就能看的（游客点了会让他登录）和会员版块。
// 只有版主、指定的人能看的版块，别人连名字都看不到。
func (s *Service) BoardsFor(ctx context.Context, u *ent.User) ([]*ent.Board, error) {
	bs, err := s.Boards(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(bs, func(b *ent.Board) bool { return s.viewErr(u, b) == ErrNotFound }), nil
}

// ViewableBoards 是 u 现在就能看的版块（搜索的版块下拉框、把主题移到哪里用）。
func (s *Service) ViewableBoards(ctx context.Context, u *ent.User) ([]*ent.Board, error) {
	bs, err := s.Boards(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(bs, func(b *ent.Board) bool { return !s.CanView(u, b) }), nil
}

// hiddenFrom 是 viewer（用户 ID，游客是 0）看不到的版块。大多数站一个受限的版块都没有，这时只查一次。
func (s *Service) hiddenFrom(ctx context.Context, viewer int) ([]int, error) {
	bs, err := s.hiddenBoards(ctx, viewer)
	var ids []int
	for _, b := range bs {
		ids = append(ids, b.ID)
	}
	return ids, err
}

// hiddenBoards 和 hiddenFrom 一样，返回的是版块（只带着 ID 和谁能看）。
func (s *Service) hiddenBoards(ctx context.Context, viewer int) ([]*ent.Board, error) {
	bs, err := s.restrictedBoards(ctx)
	if err != nil || len(bs) == 0 {
		return nil, err
	}
	var u *ent.User
	if viewer > 0 {
		u, err = s.db.User.Query().Where(user.ID(viewer)).Select(viewerFields...).Only(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return nil, err
		}
	}
	return slices.DeleteFunc(bs, func(b *ent.Board) bool { return s.CanView(u, b) }), nil
}

// viewerFields 是看一个人看得到哪些版块要用的几列。
var viewerFields = []string{user.FieldID, user.FieldRole, user.FieldModBoards, user.FieldSeeBoards, user.FieldVipUntil, user.FieldDeletedAt}

// ownScope 是 viewer 看自己发过的东西时的条件：看得到的版块里的，加上自己在会员版块里开的主题（到期了也打得开，见 threadErr）。
func (s *Service) ownScope(ctx context.Context, viewer int) ([]predicate.Thread, error) {
	bs, err := s.hiddenBoards(ctx, viewer)
	if err != nil {
		return nil, err
	}
	var ids, vip []int
	for _, b := range bs {
		if ids = append(ids, b.ID); IsVIPBoard(b) {
			vip = append(vip, b.ID)
		}
	}
	if len(vip) == 0 {
		return outside(ids), nil
	}
	return []predicate.Thread{thread.Or(thread.BoardIDNotIn(ids...), thread.And(thread.BoardIDIn(vip...), thread.AuthorID(viewer)))}, nil
}

// restrictedBoards 是不是谁都能看的版块，只带着 ID 和谁能看。
func (s *Service) restrictedBoards(ctx context.Context) ([]*ent.Board, error) {
	return s.db.Board.Query().Where(board.ViewAccessNEQ(board.ViewAccessAll)).
		Select(board.FieldID, board.FieldViewAccess).All(ctx)
}

// outside 是"不在这些版块里"的主题条件，一个版块都没有时没有条件。
func outside(boards []int) []predicate.Thread {
	if len(boards) == 0 {
		return nil
	}
	return []predicate.Thread{thread.BoardIDNotIn(boards...)}
}

// seeThread 检查 u 看不看得到主题 t，看不到时返回 ErrLogin、*VIPError 或 ErrNotFound（当作没有这个主题）。
// 顺便把版块装进 t.Edges.Board。c 是要用的客户端，在事务里传事务的。
func (s *Service) seeThread(ctx context.Context, c *ent.Client, u *ent.User, t *ent.Thread) error {
	if t.Edges.Board == nil {
		b, err := c.Board.Get(ctx, t.BoardID)
		if err != nil {
			return err
		}
		t.Edges.Board = b
	}
	return s.threadErr(u, t)
}

// replyAllowed 检查 u 现在能不能在主题 t 里回帖、发楼中楼：主题锁没锁，版块让不让，是不是发言时段。
// t 要先经过 seeThread（带着版块）。
func (s *Service) replyAllowed(u *ent.User, t *ent.Thread, site HoursSettings) error {
	if t.Locked && !CanModerateThread(u, t) {
		return ErrLocked
	}
	if d := s.ReplyDenied(u, t.Edges.Board, site); d != nil {
		return d
	}
	return nil
}

// threadBoard 取要发主题的版块，并检查 u 现在能不能在那里发。没有这个版块、看不到时一样说"请选择一个版块"。
func (s *Service) threadBoard(ctx context.Context, c *ent.Client, u *ent.User, boardID int, site HoursSettings) (*ent.Board, error) {
	b, err := c.Board.Get(ctx, boardID)
	if ent.IsNotFound(err) {
		return nil, FormError{"board": "err.board_missing"}
	}
	if err != nil {
		return nil, err
	}
	if !s.CanView(u, b) && !IsVIPBoard(b) { // 会员版块大家都看得到名字，下面会说清楚为什么
		return nil, FormError{"board": "err.board_missing"}
	}
	if d := s.ThreadDenied(u, b, site); d != nil {
		return nil, d
	}
	return b, nil
}

// dropHidden 从通知名单里去掉看不到版块 boardID 的人。登录就能看的版块不用管：收通知的都是有账号的人。
func (s *Service) dropHidden(ctx context.Context, tx *ent.Tx, boardID int, to recipients) error {
	if len(to) == 0 {
		return nil
	}
	b, err := tx.Board.Get(ctx, boardID)
	if err != nil {
		return err
	}
	if b.ViewAccess == board.ViewAccessAll || b.ViewAccess == board.ViewAccessMembers {
		return nil
	}
	ids := make([]int, 0, len(to))
	for id := range to {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for part := range slices.Chunk(ids, notifyChunk) {
		us, err := tx.User.Query().Where(user.IDIn(part...)).Select(viewerFields...).All(ctx)
		if err != nil {
			return err
		}
		for _, u := range us {
			if !s.CanView(u, b) {
				delete(to, u.ID)
			}
		}
	}
	return nil
}
