package forum

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/modnote"
	"sunkenstar/internal/ent/user"
)

// 前科和内部备注：版主看一个人的主页时，版务卡最上面写着他以前被处罚过几次、最近几条是什么，
// 下面能给别的版主留一句话。只有全站版主和管理员看得到，本人和版块版主都看不到。
//
// 以前的记录就是管理日志里对着他的那些（mod_logs.target_user_id，一直都记着），不另外存；备注在 mod_notes。

const (
	// PastShown 是版务卡里列最近几条记录。
	PastShown = 4
	// MaxModNote 是一条备注最多多少个字，MaxModNotes 是一个人身上最多记几条。
	MaxModNote  = 300
	MaxModNotes = 100
	// pastScan 是数前科时最多往回看多少条日志：被删过上千次帖子的人，多几条少几条都一样。
	pastScan = 2000
)

// pastActions 是算前科的几种操作，列在版务卡里。“是同一个人”的结论不算：能收回，现在的写在下面一行（matesBox）。
var pastActions = []modlog.Action{
	modlog.ActionUserMute, modlog.ActionUserBan, modlog.ActionUserUnban, modlog.ActionUserPurge,
	modlog.ActionThreadDelete, modlog.ActionPostDelete, modlog.ActionCommentDelete, modlog.ActionReviewReject,
	modlog.ActionUserAvatarOff, modlog.ActionPicRemove,
}

// CanSeePast 表示 actor 看得到 u 以前的记录和备注：版主看普通成员的，管理员看别人的。自己的看不到，版主之间也看不到。
func CanSeePast(actor, u *ent.User) bool {
	return CanModerate(actor) && u != nil && !IsDeleted(u) && actor.ID != u.ID && (actor.Role == user.RoleAdmin || u.Role == user.RoleMember)
}

// Past 是一个人以前的记录。
type Past struct {
	Mutes, Bans int
	Removed     int           // 帖子、楼中楼被版主删了几条，后来又恢复了的不算
	Rejected    int           // 没过审核的有几条
	Logs        []*ent.ModLog // 最近 PastShown 条，最新的在前，带着是谁做的
	All         int           // 管理日志里和他有关的一共几条
	Notes       []*ent.ModNote
	NoteBy      map[int]*ent.User
}

// PastOf 是 u 以前的记录和备注，看不到的返回 ErrForbidden（见 CanSeePast）。
func (s *Service) PastOf(ctx context.Context, actor, u *ent.User) (*Past, error) {
	if !CanSeePast(actor, u) {
		return nil, ErrForbidden
	}
	p := &Past{}
	logs, err := s.db.ModLog.Query().
		Where(modlog.TargetUserID(u.ID), modlog.ActionIn(append(slices.Clone(pastActions), modlog.ActionThreadRestore, modlog.ActionPostRestore)...)).
		Select(modlog.FieldAction, modlog.FieldThreadID, modlog.FieldFloor, modlog.FieldDetail).
		Order(modlog.ByID(entsql.OrderDesc())).Limit(pastScan).All(ctx)
	if err != nil {
		return nil, err
	}
	p.count(logs)
	if p.Logs, err = s.db.ModLog.Query().Where(modlog.TargetUserID(u.ID), modlog.ActionIn(pastActions...)).
		WithActor().Order(modlog.ByID(entsql.OrderDesc())).Limit(PastShown).All(ctx); err != nil {
		return nil, err
	}
	f := LogFilter{Of: u.ID, Settings: actor.Role == user.RoleAdmin}
	if p.All, err = s.db.ModLog.Query().Where(f.where()...).Count(ctx); err != nil {
		return nil, err
	}
	if p.Notes, err = s.db.ModNote.Query().Where(modnote.UserID(u.ID)).Order(modnote.ByID(entsql.OrderDesc())).All(ctx); err != nil {
		return nil, err
	}
	var ids []int
	for _, n := range p.Notes {
		ids = append(ids, n.AuthorID)
	}
	p.NoteBy, err = s.UsersByID(ctx, ids)
	return p, err
}

// count 数各种有几次。logs 最新的在前。
func (p *Past) count(logs []*ent.ModLog) {
	gone := map[[2]int]bool{} // 哪个主题的第几层现在是删掉的，0 是整个主题
	for _, l := range slices.Backward(logs) {
		var at [2]int
		if l.ThreadID != nil {
			at[0] = *l.ThreadID
		}
		if l.Floor != nil {
			at[1] = *l.Floor
		}
		switch l.Action {
		case modlog.ActionUserMute:
			p.Mutes++
		case modlog.ActionUserBan:
			p.Bans++
		case modlog.ActionReviewReject:
			p.Rejected++
		case modlog.ActionCommentDelete:
			p.Removed++
		case modlog.ActionUserPurge: // 处罚时顺便删掉的，一次记一条，写着删了几条
			n, _ := strconv.Atoi(l.Detail)
			p.Removed += n
		case modlog.ActionThreadDelete, modlog.ActionPostDelete:
			gone[at] = true
		case modlog.ActionThreadRestore, modlog.ActionPostRestore:
			delete(gone, at)
		}
	}
	p.Removed += len(gone)
}

// Punished 是以前被处罚过几次，用在举报队列里。
type Punished struct{ Mutes, Bans int }

// PunishedOf 是这些人以前各被禁言、封禁过几次，没有过的不在里面。
func (s *Service) PunishedOf(ctx context.Context, ids []int) (map[int]Punished, error) {
	out := map[int]Punished{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []struct {
		User   int           `json:"target_user_id"`
		Action modlog.Action `json:"action"`
		Count  int           `json:"count"`
	}
	err := s.db.ModLog.Query().
		Where(modlog.TargetUserIDIn(ids...), modlog.ActionIn(modlog.ActionUserMute, modlog.ActionUserBan)).
		GroupBy(modlog.FieldTargetUserID, modlog.FieldAction).Aggregate(ent.Count()).Scan(ctx, &rows)
	for _, r := range rows {
		x := out[r.User]
		if r.Action == modlog.ActionUserMute {
			x.Mutes = r.Count
		} else {
			x.Bans = r.Count
		}
		out[r.User] = x
	}
	return out, err
}

// AddModNote 给别的版主留一句关于 userID 的话。
func (s *Service) AddModNote(ctx context.Context, actor *ent.User, userID int, body string) (*ent.ModNote, error) {
	if !CanModerate(actor) {
		return nil, ErrForbidden
	}
	body = strings.Join(strings.Fields(body), " ")
	switch {
	case body == "":
		return nil, FormError{"note": "err.modnote_empty"}
	case utf8.RuneCountInString(body) > MaxModNote:
		return nil, FormError{"note": "err.modnote_long"}
	}
	var n *ent.ModNote
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockUser(ctx, tx, userID); err != nil { // 正好在注销时，不留下没人清的备注
			return err
		}
		u, err := tx.User.Get(ctx, userID)
		if ent.IsNotFound(err) || err == nil && IsDeleted(u) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !CanSeePast(actor, u) {
			return ErrForbidden
		}
		if has, err := tx.ModNote.Query().Where(modnote.UserID(userID)).Count(ctx); err != nil {
			return err
		} else if has >= MaxModNotes {
			return FormError{"note": "err.modnote_many"}
		}
		n, err = tx.ModNote.Create().SetUserID(userID).SetAuthorID(actor.ID).SetBody(body).SetCreatedAt(s.Now()).Save(ctx)
		return err
	})
	return n, err
}

// CanDropNote 表示 actor 能不能删这条备注：自己写的，管理员还能删别人写的。说的是自己的不行（版主降了级又升回来）。
func CanDropNote(actor *ent.User, n *ent.ModNote) bool {
	return CanModerate(actor) && n.UserID != actor.ID && (n.AuthorID == actor.ID || actor.Role == user.RoleAdmin)
}

// DropModNote 删掉一条备注，返回它说的是谁。
func (s *Service) DropModNote(ctx context.Context, actor *ent.User, id int) (*ent.User, error) {
	var u *ent.User
	err := s.tx(ctx, func(tx *ent.Tx) error {
		n, err := tx.ModNote.Query().Where(modnote.ID(id)).WithUser().Only(ctx)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !CanDropNote(actor, n) {
			return ErrForbidden
		}
		u = n.Edges.User
		_, err = tx.ModNote.Delete().Where(modnote.ID(id)).Exec(ctx)
		return err
	})
	return u, err
}
