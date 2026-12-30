package forum

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/user"
)

// 指定的人才能看的版块（内测群、小圈子）："谁能看"选"指定的人"，再在版块的修改页里列一份名单。
//
// 名单里的人和版主看得到，别人哪里都看不到：版块列表、搜索、个人主页都没有，有链接也打不开，和只有版主能看的一样。
// 帖子里的图和会员版块一样换成要查过才给的地址（见 PicsGuarded）。
//
// 名单记在 users.see_boards 里，写法和版块版主的 mod_boards 一样（",3,7,"），判断时只看登录的人这一行。
// 版块改成别的"谁能看"以后名单留着，改回来还是这些人。
//
// 换回没有这个功能的老版本时，它不认识 guests，当成只有版主能看：不会漏出去。

const (
	// MaxBoardGuests 是一个版块的名单最多多少人，MaxGuestsOnce 是一次最多加几个。
	MaxBoardGuests = 500
	MaxGuestsOnce  = 50
	// maxSeeBoards 是 see_boards 这一列最多多长。
	maxSeeBoards = 1000
)

// ErrGuestLimit 表示名单满了，或者这个人已经在太多版块的名单里。
var ErrGuestLimit = errors.New("forum: too many people on this board's list")

// GuestBoardIDs 是 u 在哪几个版块的名单里。
func GuestBoardIDs(u *ent.User) []int {
	if u == nil {
		return nil
	}
	return splitBoards(u.SeeBoards)
}

// isGuestOf 是在版块 id 的名单里的人。写成"大于空"，数据库才会用索引。
func isGuestOf(id int) predicate.User {
	return user.And(user.SeeBoardsGT(""), user.SeeBoardsContains(boardKey(id)))
}

// PicsGuarded 表示版块 b 里的图要换成查过才给的地址：会员版块、指定的人才能看的版块。
func PicsGuarded(b *ent.Board) bool {
	return IsVIPBoard(b) || b != nil && b.ViewAccess == board.ViewAccessGuests
}

// BoardGuests 是版块的名单，按用户名排。
func (s *Service) BoardGuests(ctx context.Context, boardID int) ([]*ent.User, error) {
	us, err := s.db.User.Query().Where(isGuestOf(boardID)).All(ctx)
	sortByName(us)
	return us, err
}

// GuestsAdded 是一次往名单里加人的结果。
type GuestsAdded struct {
	Added   []string // 加进去的
	Missing []string // 没有这个人
	Staff   []string // 本来就看得到（版主、管理员），不用加
}

// AddBoardGuests 往名单里加几个人（管理员），names 用空格、逗号、顿号或者换行隔开。没有的名字不影响别的。
func (s *Service) AddBoardGuests(ctx context.Context, actor *ent.User, boardID int, names string) (GuestsAdded, error) {
	var out GuestsAdded
	if actor == nil || actor.Role != user.RoleAdmin {
		return out, ErrForbidden
	}
	list := splitNames(names)
	if len(list) == 0 {
		return out, FormError{"guests": "err.guest_empty"}
	}
	if len(list) > MaxGuestsOnce {
		return out, FormError{"guests": "err.guest_once"}
	}
	var ids []int
	for _, name := range list {
		name = strings.TrimPrefix(name, "@")
		u, err := s.UserByName(ctx, name)
		switch {
		case errors.Is(err, ErrNotFound) || errors.Is(err, ErrUserGone):
			out.Missing = append(out.Missing, name)
		case err != nil:
			return out, err
		case !slices.Contains(ids, u.ID):
			ids = append(ids, u.ID)
		}
	}
	if len(ids) == 0 {
		return out, nil
	}
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockUser(ctx, tx, ids...); err != nil { // 先锁人再锁版块，和 SetBoardMod 一样
			return err
		}
		b, err := s.lockedBoard(ctx, tx, boardID)
		if err != nil {
			return err
		}
		has, err := tx.User.Query().Where(isGuestOf(boardID)).Count(ctx)
		if err != nil {
			return err
		}
		us, err := tx.User.Query().Where(user.IDIn(ids...), user.DeletedAtIsNil()).All(ctx)
		if err != nil {
			return err
		}
		sortByName(us)
		for _, u := range us {
			if CanModerateBoard(u, boardID) {
				out.Staff = append(out.Staff, u.Username)
				continue
			}
			now := GuestBoardIDs(u)
			if slices.Contains(now, boardID) {
				out.Added = append(out.Added, u.Username) // 本来就在名单里，不用再说一遍
				continue
			}
			list := joinBoards(append(now, boardID))
			if has++; has > MaxBoardGuests || len(list) > maxSeeBoards {
				return ErrGuestLimit
			}
			if err := tx.User.UpdateOneID(u.ID).SetSeeBoards(list).Exec(ctx); err != nil {
				return err
			}
			if err := s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionBoardGuestAdd, targetUser: u.ID, subject: u.Username, detail: b.Name}); err != nil {
				return err
			}
			out.Added = append(out.Added, u.Username)
		}
		return nil
	})
	return out, err
}

// splitNames 把一串用户名分开：空格、换行、逗号、顿号、分号都算隔开。
func splitNames(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		switch r {
		case ',', '，', '、', ';', '；':
			return true
		}
		return unicode.IsSpace(r)
	})
}

// DropBoardGuest 把一个人移出名单（管理员）。本来就不在的不算错。
func (s *Service) DropBoardGuest(ctx context.Context, actor *ent.User, boardID, userID int) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockUser(ctx, tx, userID); err != nil {
			return err
		}
		b, err := s.lockedBoard(ctx, tx, boardID)
		if err != nil {
			return err
		}
		u, err := tx.User.Get(ctx, userID)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		ids := GuestBoardIDs(u)
		if !slices.Contains(ids, boardID) {
			return nil
		}
		ids = slices.DeleteFunc(ids, func(id int) bool { return id == boardID })
		if err := tx.User.UpdateOneID(u.ID).SetSeeBoards(joinBoards(ids)).Exec(ctx); err != nil {
			return err
		}
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionBoardGuestRemove, targetUser: u.ID, subject: u.Username, detail: b.Name})
	})
}

// lockedBoard 锁住版块再读出来。
func (s *Service) lockedBoard(ctx context.Context, tx *ent.Tx, id int) (*ent.Board, error) {
	if err := s.lockBoard(ctx, tx, id); err != nil {
		return nil, err
	}
	b, err := tx.Board.Get(ctx, id)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	return b, err
}
