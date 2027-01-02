package forum

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/pic"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/markdown"
)

// ErrHasReplies 表示主题里已经有别人的回复，作者不能自己删掉整个主题（会连带删掉别人的内容）。
var ErrHasReplies = errors.New("forum: thread has replies from others")

// ErrHasBets 表示主题里的竞猜有别人押了星砂、还没开奖，作者不能自己删掉整个主题：押的星砂会跟着不见，要先开奖或者作废。
var ErrHasBets = errors.New("forum: thread has open bets from others")

// CanModerate 表示能管理所有版块的帖子：全站版主和管理员。只管某几个版块的版块版主见 CanModerateBoard。
func CanModerate(u *ent.User) bool {
	return u != nil && (u.Role == user.RoleModerator || u.Role == user.RoleAdmin)
}

// CanDelete 表示 u 能删这层楼：能编辑的就能删，被采纳的回复作者自己不能删（见 help.go）。
func CanDelete(u *ent.User, t *ent.Thread, p *ent.Post) bool {
	return CanEdit(u, t, p) && (t.AnswerID == nil || *t.AnswerID != p.ID || CanModerateThread(u, t))
}

// CanEdit 表示 u 能编辑或删除这层楼：作者本人（主题没锁），或者管得了这个版块的版主。已删除的楼层不能编辑。
func CanEdit(u *ent.User, t *ent.Thread, p *ent.Post) bool {
	switch {
	case u == nil || p.DeletedAt != nil || t.DeletedAt != nil:
		return false
	case CanModerateThread(u, t):
		return true
	}
	return p.AuthorID == u.ID && !t.Locked
}

// ThreadFor 按 ID 取主题给 viewer（游客是 nil）看。看不到这个版块的当作不存在，登录就能看的返回 ErrLogin（见 access.go）；
// 已删除的主题只有管得了这个版块的版主和管理员能看到，其他人也当作不存在。彻底删除了的（见 purge.go）谁都看不到；
// 放回原来的主题、并到别的主题去了的也是，去处见 MergedInto。
func (s *Service) ThreadFor(ctx context.Context, id int, viewer *ent.User) (*ent.Thread, error) {
	t, err := s.Thread(ctx, id)
	if err != nil {
		return nil, err
	}
	if Merged(t) || t.PurgedAt != nil || t.DeletedAt != nil && !CanModerateThread(viewer, t) {
		return nil, ErrNotFound
	}
	if err := s.threadErr(viewer, t); err != nil {
		return nil, err
	}
	return t, nil
}

// PostFor 按 ID 取楼层和它所在的主题给 viewer 看。看不到这个版块时和 ThreadFor 一样；删没删由调用方自己看。
func (s *Service) PostFor(ctx context.Context, id int, viewer *ent.User) (*ent.Post, *ent.Thread, error) {
	p, t, err := s.PostWithThread(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if err := s.threadErr(viewer, t); err != nil {
		return nil, nil, err
	}
	return p, t, nil
}

// PostWithThread 按 ID 取楼层和它所在的主题，不管谁看得到（要给人看的用 PostFor）。挪走的空位、彻底删除了的当作没有。
func (s *Service) PostWithThread(ctx context.Context, id int) (*ent.Post, *ent.Thread, error) {
	p, err := s.db.Post.Get(ctx, id)
	if ent.IsNotFound(err) || Vacant(p) || err == nil && p.PurgedAt != nil {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	t, err := s.Thread(ctx, p.ThreadID)
	if err != nil {
		return nil, nil, err
	}
	return p, t, nil
}

// UsersByID 返回一批用户，只有用户名、头像和是不是注销了（页面上显示"谁删除的""谁封禁的"用）。
func (s *Service) UsersByID(ctx context.Context, ids []int) (map[int]*ent.User, error) {
	out := map[int]*ent.User{}
	if len(ids) == 0 {
		return out, nil
	}
	us, err := s.db.User.Query().Where(user.IDIn(ids...)).Select(user.FieldUsername, user.FieldAvatar, user.FieldDeletedAt).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, u := range us {
		out[u.ID] = u
	}
	return out, nil
}

const maxLogDetail = 500 // 管理日志里保存的原文最多多少个字

// excerpt 截取前 n 个字，超出时加省略号。
func excerpt(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

// modLog 在事务里写一条管理日志。
type modLog struct {
	action     modlog.Action
	thread     *ent.Thread
	floor      int
	targetUser int
	subject    string
	detail     string
	whole      bool // detail 是程序写的 JSON，不能截短（见 setlog.go）
	bare       bool // 不写主题的标题（彻底删除，见 purge.go）
}

func (s *Service) writeLog(ctx context.Context, tx *ent.Tx, actor *ent.User, l modLog) error {
	if !l.whole {
		l.detail = truncate(excerpt(l.detail, maxLogDetail), 4000)
	}
	c := tx.ModLog.Create().
		SetActorID(actor.ID).
		SetAction(l.action).
		SetCreatedAt(s.Now()).
		SetDetail(l.detail)
	subject := l.subject
	if l.thread != nil {
		c.SetThreadID(l.thread.ID)
		if subject == "" && !l.bare {
			subject = l.thread.Title
		}
	}
	c.SetSubject(truncate(subject, 480))
	if l.floor > 0 {
		c.SetFloor(l.floor)
	}
	if l.targetUser > 0 {
		c.SetTargetUserID(l.targetUser)
	}
	return c.Exec(ctx)
}

// EditPost 修改一层楼的内容。作者本人能改（主题锁定后、休息时间里不能），版主能改任何人的。
// 1 楼同时可以改主题标题。内容和标题都没变时什么也不做。
// 版主改别人的内容会写管理日志，被改掉的原文截取一段存在日志里。
// 改之前的内容存成旧版本（编辑历史，见 PostHistory）；发帖后 EditGrace 以内作者自己改不存。
func (s *Service) EditPost(ctx context.Context, actor *ent.User, postID int, title, body string) (*ent.Post, error) {
	return s.EditPostIn(ctx, actor, postID, EditInput{Title: title, Body: body})
}

// EditInput 是编辑一层楼时填的东西。
type EditInput struct {
	Title, Body string // 标题只有 1 楼用
	Tag         *int   // 1 楼：换成哪个标签（见 boardtags.go），0 是去掉，空着是不动
}

// EditPostIn 和 EditPost 一样，1 楼还可以换主题的标签。
func (s *Service) EditPostIn(ctx context.Context, actor *ent.User, postID int, in EditInput) (*ent.Post, error) {
	title, body := in.Title, in.Body
	if err := s.CheckWrite(actor); err != nil {
		return nil, err
	}
	body = normalizeBody(body)
	title = strings.Join(strings.Fields(title), " ")
	ws := s.screen(ctx, actor) // 词表和发言时段在事务外面读
	site, err := s.HoursSettings(ctx)
	if err != nil {
		return nil, err
	}
	check, err := s.wouldCheck(ctx, actor)
	if err != nil {
		return nil, err
	}
	watch, err := s.watchPics(ctx, actor, false)
	if err != nil {
		return nil, err
	}
	rules, err := s.Rules(ctx)
	if err != nil {
		return nil, err
	}
	var p *ent.Post
	err = s.tx(ctx, func(tx *ent.Tx) error {
		var t *ent.Thread
		var err error
		if p, t, err = s.postAndThread(ctx, tx, postID, actor); err != nil {
			return err
		}
		if p.DeletedAt != nil || t.DeletedAt != nil {
			return ErrNotFound
		}
		if !CanModerateThread(actor, t) {
			if p.AuthorID != actor.ID {
				return ErrForbidden
			}
			if t.Locked {
				return ErrLocked
			}
			if d := s.EditDenied(actor, t.Edges.Board, site); d != nil {
				return d
			}
			if rules.EditLate(actor, t, p, s.Now()) {
				return rules.LateErr()
			}
		}
		fe := FormError{}
		checkBody(fe, "body", body)
		if p.Floor == 1 {
			if n := utf8.RuneCountInString(title); n < minTitle || n > maxTitle {
				fe["title"] = "err.title_length"
			}
			ws.text(fe, "title", &title)
		}
		ws.text(fe, "body", &body)
		if len(fe) > 0 {
			return fe
		}
		if in.Tag != nil && p.Floor == 1 {
			if err := s.setTag(ctx, tx, actor, t, *in.Tag); err != nil {
				return err
			}
		}
		bodyChanged := body != p.Body
		titleChanged := p.Floor == 1 && title != t.Title
		if !bodyChanged && !titleChanged {
			return nil
		}
		now := s.Now()
		byOther := actor.ID != p.AuthorID
		// 骰子掷出来就定了：骰子行要和发帖时一模一样（写法不对的 /roll 也不让加）。
		var rolls []markdown.Roll
		if bodyChanged {
			if err := checkReplyOnly(t, p.AuthorID, body, p.Body); err != nil {
				return err
			}
			dfe := FormError{}
			dice := checkDice(dfe, "body", body)
			if len(dfe) > 0 {
				return dfe
			}
			var err error
			if rolls, err = postRolls(ctx, tx.Client(), p.ID); err != nil {
				return err
			}
			if !sameDice(dice, rolls) {
				return FormError{"body": "err.dice_edit"}
			}
		}
		// 改之前的样子存成一个旧版本。发帖后 EditGrace 以内作者自己改（还没被标过"已编辑"）算改错字：
		// 不存旧版本，也不标"已编辑"。
		grace := !byOther && p.EditedAt == nil && now.Sub(p.CreatedAt) < EditGrace
		if !grace {
			rev := tx.PostRevision.Create().SetPostID(p.ID).SetEditorID(actor.ID).SetBody(p.Body).SetCreatedAt(now)
			if p.Floor == 1 {
				rev.SetTitle(t.Title)
			}
			if err := rev.Exec(ctx); err != nil {
				return err
			}
		}
		if titleChanged {
			if err := tx.Thread.UpdateOneID(t.ID).SetTitle(title).Exec(ctx); err != nil {
				return err
			}
			if byOther {
				if err := s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionThreadEdit, thread: t, floor: 1, targetUser: p.AuthorID, subject: title, detail: t.Title}); err != nil {
					return err
				}
			}
		}
		if bodyChanged {
			r, err := render(ctx, tx.Client(), body, rolls)
			if err != nil {
				return err
			}
			old := p.Body
			upd := tx.Post.UpdateOneID(p.ID).SetBody(body).SetBodyHTML(r.html)
			if !grace {
				upd.SetEditedAt(now)
			}
			if p, err = upd.Save(ctx); err != nil {
				return err
			}
			if err := bindFiles(ctx, tx, p, actor.ID, now); err != nil {
				return err
			}
			if err := s.savePics(ctx, tx, p, t.BoardID, body, false); err != nil {
				return err
			}
			// 改 1 楼时重新看是不是视频帖：加了视频就成了视频帖，删了就变回普通帖子。
			// 换了视频、换了第一张图时旧封面不能再用，清掉以后重新做。
			if p.Floor == 1 {
				if err := s.updateCover(ctx, tx, t, body); err != nil {
					return err
				}
			}
			// 作者自己新加的 @ 补发通知；版主改别人的帖子不发，免得通知上写着"作者 @ 了你"。
			// 原来就 @ 过的不再发：通知读过 90 天就清掉了，不能靠"已经有一条"来挡。
			if !byOther && len(r.mentions) > 0 {
				was, err := render(ctx, tx.Client(), old, rolls)
				if err != nil {
					return err
				}
				to := recipients{}
				for _, id := range r.mentions {
					if !slices.Contains(was.mentions, id) {
						to.add(id, notification.KindMention)
					}
				}
				if err := s.notify(ctx, tx, p.AuthorID, p.ID, t, now, to); err != nil {
					return err
				}
			}
			if byOther {
				if err := s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionPostEdit, thread: t, floor: p.Floor, targetUser: p.AuthorID, subject: title, detail: old}); err != nil {
					return err
				}
			}
		} else if !grace {
			if p, err = tx.Post.UpdateOneID(p.ID).SetEditedAt(now).Save(ctx); err != nil {
				return err
			}
		}
		s.tell(tx, HookEdit, Event{ThreadID: t.ID, Floor: p.Floor, ActorID: actor.ID})
		if !byOther && checksIn(actor, t.Edges.Board) {
			if err := s.recheck(ctx, tx, p, check); err != nil {
				return err
			}
		}
		if err := s.autoReport(ctx, tx, p.ID, ws.flagged()); err != nil || byOther {
			return err
		}
		if err := s.picsGone(ctx, tx, actor, p); err != nil {
			return err
		}
		return watch.queue(ctx, s, tx, actor, t.Edges.Board, p)
	})
	return p, err
}

// DeletePost 删除一层楼。删除是软删除：楼层号保持连续，页面上显示"已删除"，版主还能看到原文、能恢复。
// 1 楼代表整个主题，转给 DeleteThread。这层楼上没处理的举报一起标成已处理。返回这层楼和它所在的主题。
// AI 先藏起来的楼层，版主再点删除就是确认：记成他删的，从举报队列里拿掉。
func (s *Service) DeletePost(ctx context.Context, actor *ent.User, postID int, reason string) (*ent.Post, *ent.Thread, error) {
	p, t, err := s.PostFor(ctx, postID, actor)
	if err != nil {
		return nil, nil, err
	}
	if p.Floor == 1 {
		t, err = s.DeleteThread(ctx, actor, t.ID, reason)
		return p, t, err
	}
	err = s.tx(ctx, func(tx *ent.Tx) error {
		if p, t, err = s.postAndThread(ctx, tx, postID, actor); err != nil {
			return err
		}
		if p.Floor == 1 {
			return errFirstNow
		}
		mod := CanModerateThread(actor, t)
		if t.DeletedAt != nil && !mod {
			return ErrNotFound
		}
		if !mod {
			if p.AuthorID != actor.ID {
				return ErrForbidden
			}
			if t.Locked {
				return ErrLocked
			}
			if t.AnswerID != nil && *t.AnswerID == p.ID {
				return ErrAnswerKept // 悬赏也许已经拿了，不能拿了就删
			}
		}
		switch {
		case p.DeletedAt == nil:
			p, err = s.softDeletePost(ctx, tx, actor, t, p)
		case mod && Hidden(t, p):
			if p, err = tx.Post.UpdateOneID(p.ID).SetDeletedBy(actor.ID).Save(ctx); err == nil {
				err = s.resolveReports(ctx, tx, actor, post.ID(p.ID))
			}
		default:
			return nil
		}
		if err != nil {
			return err
		}
		if actor.ID != p.AuthorID {
			return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionPostDelete, thread: t, floor: p.Floor, targetUser: p.AuthorID, detail: strings.TrimSpace(reason)})
		}
		return nil
	})
	if errors.Is(err, errFirstNow) {
		return s.DeletePost(ctx, actor, postID, reason)
	}
	return p, t, err
}

// errFirstNow 是锁住以后发现，这层楼刚被拆出去、成了另一个主题的 1 楼（见 moveposts.go）：要按整个主题来做。
var errFirstNow = errors.New("forum: post became the first floor")

// RestorePost 恢复被删除的楼层（版主）。1 楼转给 RestoreThread。
func (s *Service) RestorePost(ctx context.Context, actor *ent.User, postID int) (*ent.Post, *ent.Thread, error) {
	if !IsModerator(actor) {
		return nil, nil, ErrForbidden
	}
	p, t, err := s.PostFor(ctx, postID, actor)
	if err != nil {
		return nil, nil, err
	}
	if !CanModerateThread(actor, t) {
		return nil, nil, ErrForbidden
	}
	if p.Floor == 1 {
		t, err = s.RestoreThread(ctx, actor, t.ID)
		return p, t, err
	}
	err = s.tx(ctx, func(tx *ent.Tx) error {
		if p, t, err = s.postAndThread(ctx, tx, postID, actor); err != nil {
			return err
		}
		switch {
		case p.Floor == 1:
			return errFirstNow
		case p.DeletedAt == nil:
			return nil
		}
		clear := p.DeletedBy == nil || *p.DeletedBy != p.AuthorID
		if p, err = s.restorePost(ctx, tx, actor, t, p); err != nil {
			return err
		}
		return s.picsBack(ctx, tx, actor, p, clear)
	})
	if errors.Is(err, errFirstNow) {
		return s.RestorePost(ctx, actor, postID)
	}
	return p, t, err
}

// restorePost 恢复主题 t 里删掉的一层楼（不是 1 楼）。t 要先锁住。
func (s *Service) restorePost(ctx context.Context, tx *ent.Tx, actor *ent.User, t *ent.Thread, p *ent.Post) (*ent.Post, error) {
	p, err := tx.Post.UpdateOneID(p.ID).ClearDeletedAt().ClearDeletedBy().Save(ctx)
	if err != nil {
		return nil, err
	}
	if p.CreatedAt.After(LastReplyAt(t)) {
		if err := s.lastPost(ctx, tx, t); err != nil {
			return nil, err
		}
	}
	if !t.Anonymous {
		if err := s.restoreExp(ctx, tx, p.ID, s.Now()); err != nil {
			return nil, err
		}
	}
	if err := s.putBack(ctx, tx, actor, p.ID); err != nil {
		return nil, err
	}
	return p, s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionPostRestore, thread: t, floor: p.Floor, targetUser: p.AuthorID})
}

// DeleteThread 删除主题（软删除），版块的主题数减一。
// 作者自己能删，前提是主题没锁、里面没有别人还在的回复、没有别人押着的星砂；版主随时能删。AI 先藏起来的，版主再点删除就是确认（同 DeletePost）。
func (s *Service) DeleteThread(ctx context.Context, actor *ent.User, threadID int, reason string) (*ent.Thread, error) {
	var t *ent.Thread
	err := s.tx(ctx, func(tx *ent.Tx) error {
		var err error
		if t, err = s.threadTx(ctx, tx, threadID, actor); err != nil {
			return err
		}
		mod := CanModerateThread(actor, t)
		if t.DeletedAt != nil {
			if !mod {
				return ErrNotFound
			}
			if t.DeletedBy != nil {
				return nil
			}
			if t, err = tx.Thread.UpdateOneID(t.ID).SetDeletedBy(actor.ID).Save(ctx); err != nil {
				return err
			}
			if err := s.threadGone(ctx, tx, actor, t); err != nil {
				return err
			}
			return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionThreadDelete, thread: t, targetUser: t.AuthorID, detail: strings.TrimSpace(reason)})
		}
		if !mod {
			if t.AuthorID != actor.ID {
				return ErrForbidden
			}
			if t.Locked {
				return ErrLocked
			}
			others, err := othersReplied(ctx, tx.Client(), t)
			if err != nil {
				return err
			}
			if others {
				return ErrHasReplies
			}
			if betted, err := openBets(ctx, tx, t); err != nil {
				return err
			} else if slices.ContainsFunc(betted, func(id int) bool { return id != actor.ID }) {
				return ErrHasBets
			}
		}
		if t, err = s.softDeleteThread(ctx, tx, actor, t); err != nil {
			return err
		}
		if actor.ID != t.AuthorID {
			return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionThreadDelete, thread: t, targetUser: t.AuthorID, detail: strings.TrimSpace(reason)})
		}
		return nil
	})
	return t, err
}

// RestoreThread 恢复被删除的主题（版主），版块的主题数加回来。
func (s *Service) RestoreThread(ctx context.Context, actor *ent.User, threadID int) (*ent.Thread, error) {
	if !IsModerator(actor) {
		return nil, ErrForbidden
	}
	var t *ent.Thread
	err := s.tx(ctx, func(tx *ent.Tx) error {
		var err error
		if t, err = s.threadTx(ctx, tx, threadID, actor); err != nil {
			return err
		}
		if !CanModerateThread(actor, t) {
			return ErrForbidden
		}
		if t.DeletedAt == nil {
			return nil
		}
		clear := t.DeletedBy == nil || *t.DeletedBy != t.AuthorID
		if t, err = s.restoreThread(ctx, tx, actor, t); err != nil {
			return err
		}
		p, err := tx.Post.Query().Where(post.ThreadID(t.ID), post.Floor(1)).Only(ctx)
		if err != nil {
			return err
		}
		return s.picsBack(ctx, tx, actor, p, clear)
	})
	return t, err
}

// restoreThread 恢复删掉的主题 t。t 要先锁住。
func (s *Service) restoreThread(ctx context.Context, tx *ent.Tx, actor *ent.User, t *ent.Thread) (*ent.Thread, error) {
	first, err := firstPostID(ctx, tx, t.ID)
	if err != nil {
		return nil, err
	}
	if t, err = tx.Thread.UpdateOneID(t.ID).ClearDeletedAt().ClearDeletedBy().Save(ctx); err != nil {
		return nil, err
	}
	// 先还经验（锁用户）再改主题数（锁版块），先后见 locks.go。
	if !t.Anonymous {
		if err := s.restoreExp(ctx, tx, first, s.Now()); err != nil {
			return nil, err
		}
	}
	if err := tx.Board.UpdateOneID(t.BoardID).AddThreadCount(1).Exec(ctx); err != nil {
		return nil, err
	}
	if err := s.putBack(ctx, tx, actor, first); err != nil {
		return nil, err
	}
	return t, s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionThreadRestore, thread: t, targetUser: t.AuthorID})
}

// SetPinned 置顶或取消置顶（版主）。
func (s *Service) SetPinned(ctx context.Context, actor *ent.User, threadID int, on bool) (*ent.Thread, error) {
	l := modLog{action: modlog.ActionThreadUnpin}
	if on {
		l.action = modlog.ActionThreadPin
	}
	return s.modThread(ctx, actor, threadID, func(t *ent.Thread, u *ent.ThreadUpdateOne) (*modLog, error) {
		if t.Pinned == on {
			return nil, nil
		}
		u.SetPinned(on)
		return &l, nil
	})
}

// SetLocked 锁定或解锁（版主）。锁定后不能回复，作者也不能再编辑、删除；版主不受限制。
// 自己动手锁了、解了，定好的时间就作废（见 slowmode.go）。
func (s *Service) SetLocked(ctx context.Context, actor *ent.User, threadID int, on bool) (*ent.Thread, error) {
	l := modLog{action: modlog.ActionThreadUnlock}
	if on {
		l.action = modlog.ActionThreadLock
	}
	return s.modThread(ctx, actor, threadID, func(t *ent.Thread, u *ent.ThreadUpdateOne) (*modLog, error) {
		if t.Locked == on {
			return nil, nil
		}
		u.SetLocked(on).ClearTurnAt().ClearTurnBy()
		return &l, nil
	})
}

// modThread 是版主改主题的一项设置：锁住主题、看他管不管得了，change 说要改什么、记什么日志，返回空的就是不用改。
func (s *Service) modThread(ctx context.Context, actor *ent.User, threadID int, change func(*ent.Thread, *ent.ThreadUpdateOne) (*modLog, error)) (*ent.Thread, error) {
	if !IsModerator(actor) {
		return nil, ErrForbidden
	}
	var t *ent.Thread
	err := s.tx(ctx, func(tx *ent.Tx) error {
		var err error
		if t, err = s.threadTx(ctx, tx, threadID, actor); err != nil {
			return err
		}
		if !CanModerateThread(actor, t) {
			return ErrForbidden
		}
		// 不算内容更新，updated_at 保持不变。
		u := tx.Thread.UpdateOneID(t.ID).SetUpdatedAt(t.UpdatedAt)
		l, err := change(t, u)
		if err != nil || l == nil {
			return err
		}
		if t, err = u.Save(ctx); err != nil {
			return err
		}
		l.thread, l.targetUser = t, t.AuthorID
		return s.writeLog(ctx, tx, actor, *l)
	})
	return t, err
}

// MoveThread 把主题移到另一个版块（版主），两个版块的主题数跟着变。
// 版块版主能把自己版块的主题移到别的版块（移走以后就不归他管了），别的版块的主题移不过来。
// 只能移到他自己也能发主题的版块：不然往公告版里移一篇，就等于在公告版发了主题。
func (s *Service) MoveThread(ctx context.Context, actor *ent.User, threadID, boardID int) (*ent.Thread, error) {
	if !IsModerator(actor) {
		return nil, ErrForbidden
	}
	var t *ent.Thread
	err := s.tx(ctx, func(tx *ent.Tx) error {
		var err error
		if t, err = s.threadTx(ctx, tx, threadID, actor); err != nil {
			return err
		}
		if !CanModerateThread(actor, t) {
			return ErrForbidden
		}
		if t.BoardID == boardID {
			return nil
		}
		if err := s.lockBoard(ctx, tx, t.BoardID, boardID); err != nil {
			return err
		}
		from, err := tx.Board.Get(ctx, t.BoardID)
		if err != nil {
			return err
		}
		to, err := tx.Board.Get(ctx, boardID)
		if ent.IsNotFound(err) {
			return FormError{"board": "err.board_missing"}
		}
		if err != nil {
			return err
		}
		if !s.CanMoveTo(actor, to) {
			return FormError{"board": "err.move_denied"}
		}
		if t, err = tx.Thread.UpdateOneID(t.ID).SetBoardID(to.ID).SetTag(movedTag(t, from, to)).SetUpdatedAt(t.UpdatedAt).Save(ctx); err != nil {
			return err
		}
		if err := s.movePics(ctx, tx, t, pic.ThreadID(t.ID)); err != nil {
			return err
		}
		if t.DeletedAt == nil {
			if err := tx.Board.UpdateOneID(from.ID).AddThreadCount(-1).Exec(ctx); err != nil {
				return err
			}
			if err := tx.Board.UpdateOneID(to.ID).AddThreadCount(1).Exec(ctx); err != nil {
				return err
			}
		}
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionThreadMove, thread: t, targetUser: t.AuthorID, detail: from.Name + " → " + to.Name})
	})
	return t, err
}

// Roles 是管理员能设置的身份，按权限从低到高。
var Roles = []user.Role{user.RoleMember, user.RoleModerator, user.RoleAdmin}

// SetRole 修改用户的身份（管理员）。不能改自己的，免得最后一个管理员把自己降级；
// 两个管理员同时把对方降级时，后一个这时已经不是管理员了，返回 ErrForbidden。
func (s *Service) SetRole(ctx context.Context, actor *ent.User, userID int, role user.Role) (*ent.User, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return nil, ErrForbidden
	}
	if user.RoleValidator(role) != nil {
		return nil, FormError{"role": "err.forbidden"}
	}
	if actor.ID == userID {
		return nil, ErrForbidden
	}
	var u *ent.User
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockAdmins(ctx, tx); err != nil {
			return err
		}
		if err := s.lockUser(ctx, tx, userID); err != nil {
			return err
		}
		if still, err := tx.User.Query().Where(user.ID(actor.ID), user.RoleEQ(user.RoleAdmin)).Exist(ctx); err != nil {
			return err
		} else if !still {
			return ErrForbidden
		}
		var err error
		u, err = tx.User.Get(ctx, userID)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil || u.Role == role {
			return err
		}
		if IsDeleted(u) {
			return ErrUserGone
		}
		old := u.Role
		up := tx.User.UpdateOneID(u.ID).SetRole(role)
		if role != user.RoleMember {
			// 升成全站版主或管理员就管所有版块了，原来的版块版主清掉；以后降回成员也不会悄悄变回版块版主。
			up.SetModBoards("")
		}
		if u, err = up.Save(ctx); err != nil {
			return err
		}
		if old == user.RoleAdmin {
			if err := dropAPITokens(ctx, tx, u.ID); err != nil {
				return err
			}
		}
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionUserRole, targetUser: u.ID, subject: u.Username, detail: string(old) + " → " + string(role)})
	})
	return u, err
}

// ModLogsPerPage 是管理日志每页的条数。
const ModLogsPerPage = 50

// ModLogs 返回一页管理日志，最新的在前，以及是否还有下一页。
func (s *Service) ModLogs(ctx context.Context, page, limit int) ([]*ent.ModLog, bool, error) {
	if page < 1 {
		page = 1
	}
	logs, err := s.db.ModLog.Query().
		WithActor().
		Order(modlog.ByID(entsql.OrderDesc())).
		Offset((page - 1) * limit).
		Limit(limit + 1).
		All(ctx)
	if err != nil {
		return nil, false, err
	}
	more := len(logs) > limit
	if more {
		logs = logs[:limit]
	}
	return logs, more, nil
}

// LogsGone 是这些日志说的人里，账号已经没了的（注销了，或者被删了）：不能再链到主页，名字可能被别人注册走了。
func (s *Service) LogsGone(ctx context.Context, logs []*ent.ModLog) (map[int]bool, error) {
	gone := map[int]bool{}
	var ids []int
	for _, l := range logs {
		if id := l.TargetUserID; id != nil && l.ThreadID == nil && !gone[*id] {
			gone[*id], ids = true, append(ids, *id)
		}
	}
	if len(ids) == 0 {
		return gone, nil
	}
	here, err := s.db.User.Query().Where(user.IDIn(ids...), user.DeletedAtIsNil()).IDs(ctx)
	for _, id := range here {
		delete(gone, id)
	}
	return gone, err
}
