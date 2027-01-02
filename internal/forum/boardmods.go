package forum

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/user"
)

// 版块版主：管理员可以让一个普通用户只管某几个版块。
//
// 全站版主（role=moderator）和管理员管所有版块。版块版主只在自己的版块里能做版主的事：编辑、删除、恢复
// 楼层和主题，删楼中楼，置顶、锁定、把主题移到别的版块，在锁了的主题里照样回复，处理举报，替楼主抽楼、
// 结束投票、管竞猜，在匿名版块里看到代号背后是谁。禁言、封禁、改身份、看管理日志和处罚名单、
// 私信和上传的特权这些全站的事，还是只归全站版主和管理员。
//
// 记在 users.mod_boards 里，存成 ",3,7," 这样前后带逗号的版块 ID：判断权限只看登录的人这一行，
// 不用再查别的表；一个版块的版主名单用 LIKE '%,3,%' 查（有这个字段的人不会多）。改了写变更日志和管理日志。

// MaxBoardMods 是一个版块最多几个版块版主。
const MaxBoardMods = 20

var (
	ErrBoardModLimit = errors.New("forum: too many moderators for this board")
	ErrBoardModStaff = errors.New("forum: user already moderates every board")
)

func boardKey(id int) string { return "," + strconv.Itoa(id) + "," }

// CanModerateBoard 表示 u 能管理这个版块的帖子：全站版主、管理员，或者这个版块的版块版主。
func CanModerateBoard(u *ent.User, boardID int) bool {
	return CanModerate(u) || (u != nil && strings.Contains(u.ModBoards, boardKey(boardID)))
}

// CanModerateThread 是 CanModerateBoard 的主题版：管不管得了这个主题所在的版块。
func CanModerateThread(u *ent.User, t *ent.Thread) bool {
	return t != nil && CanModerateBoard(u, t.BoardID)
}

// IsModerator 表示 u 是全站版主、管理员或者哪个版块的版主：能进举报队列，帖子页能看到版务菜单（在自己的版块里）。
func IsModerator(u *ent.User) bool {
	return CanModerate(u) || (u != nil && u.ModBoards != "")
}

// ModBoardIDs 是 u 当版块版主的版块，从小到大。
func ModBoardIDs(u *ent.User) []int {
	if u == nil {
		return nil
	}
	return splitBoards(u.ModBoards)
}

// splitBoards 读 ",3,7,"。
func splitBoards(s string) []int {
	if s == "" {
		return nil
	}
	var ids []int
	for f := range strings.SplitSeq(strings.Trim(s, ","), ",") {
		if id, err := strconv.Atoi(f); err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	return ids
}

// joinBoards 把版块 ID 写回 ",3,7," 的样子（去重、排好序）；一个都没有时是空串。
func joinBoards(ids []int) string {
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) == 0 {
		return ""
	}
	var b strings.Builder
	for _, id := range ids {
		b.WriteString(",")
		b.WriteString(strconv.Itoa(id))
	}
	b.WriteString(",")
	return b.String()
}

// isBoardMod 是在哪个版块当着版块版主的人。写成"大于空"，数据库才会用索引：绝大多数人都是空的。
func isBoardMod() predicate.User { return user.ModBoardsGT("") }

// BoardMods 是这个版块的版块版主（不算全站版主和管理员），按用户名排。
func (s *Service) BoardMods(ctx context.Context, boardID int) ([]*ent.User, error) {
	us, err := s.db.User.Query().Where(isBoardMod(), user.ModBoardsContains(boardKey(boardID))).All(ctx)
	sortByName(us)
	return us, err
}

// sortByName 按用户名排。不让数据库排：SQLite 会顺着用户名的索引把所有人翻一遍，一百万人要 0.3 秒。
func sortByName(us []*ent.User) {
	slices.SortFunc(us, func(a, b *ent.User) int { return strings.Compare(a.UsernameKey, b.UsernameKey) })
}

// AllBoardMods 是每个版块的版块版主（后台的版块列表用）：版块 ID → 版主，按用户名排。
func (s *Service) AllBoardMods(ctx context.Context) (map[int][]*ent.User, error) {
	us, err := s.db.User.Query().Where(isBoardMod()).All(ctx)
	if err != nil {
		return nil, err
	}
	sortByName(us)
	m := map[int][]*ent.User{}
	for _, u := range us {
		for _, id := range ModBoardIDs(u) {
			m[id] = append(m[id], u)
		}
	}
	return m, nil
}

// SetBoardMod 让 target 当（on 为 true）或者不再当这个版块的版主（只有管理员能改）。
// 全站版主和管理员本来就管所有版块，不用再加；一个版块最多 MaxBoardMods 个。
func (s *Service) SetBoardMod(ctx context.Context, actor *ent.User, boardID int, target *ent.User, on bool) (*ent.User, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return nil, ErrForbidden
	}
	if target == nil {
		return nil, ErrNotFound
	}
	var u *ent.User
	err := s.tx(ctx, func(tx *ent.Tx) error {
		// 锁住人（他管哪几个版块存在用户表上）和版块（数这个版块有几个版主）。
		if err := s.lockUser(ctx, tx, target.ID); err != nil {
			return err
		}
		if err := s.lockBoard(ctx, tx, boardID); err != nil {
			return err
		}
		b, err := tx.Board.Get(ctx, boardID)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if u, err = tx.User.Get(ctx, target.ID); ent.IsNotFound(err) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if IsDeleted(u) {
			return ErrUserGone
		}
		ids := ModBoardIDs(u)
		has := slices.Contains(ids, boardID)
		switch {
		case has == on:
			return nil
		case on && CanModerate(u):
			return ErrBoardModStaff
		case on:
			n, err := tx.User.Query().Where(isBoardMod(), user.ModBoardsContains(boardKey(boardID))).Count(ctx)
			if err != nil {
				return err
			}
			if n >= MaxBoardMods {
				return ErrBoardModLimit
			}
			ids = append(ids, boardID)
		default:
			ids = slices.DeleteFunc(ids, func(id int) bool { return id == boardID })
		}
		if u, err = tx.User.UpdateOneID(u.ID).SetModBoards(joinBoards(ids)).Save(ctx); err != nil {
			return err
		}
		action := modlog.ActionBoardModRemove
		if on {
			action = modlog.ActionBoardModAdd
		}
		return s.writeLog(ctx, tx, actor, modLog{action: action, targetUser: u.ID, subject: u.Username, detail: b.Name})
	})
	return u, err
}

// ModBoardsOf 是 u 当版块版主的版块（个人主页上列出来），按版块的排序。
func (s *Service) ModBoardsOf(ctx context.Context, u *ent.User) ([]*ent.Board, error) {
	ids := ModBoardIDs(u)
	if len(ids) == 0 {
		return nil, nil
	}
	bs, err := s.Boards(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(bs, func(b *ent.Board) bool { return !slices.Contains(ids, b.ID) }), nil
}
