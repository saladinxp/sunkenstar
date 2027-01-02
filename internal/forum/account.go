package forum

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/appcoin"
	"sunkenstar/internal/ent/appgrant"
	"sunkenstar/internal/ent/apphide"
	"sunkenstar/internal/ent/appnote"
	"sunkenstar/internal/ent/appvip"
	"sunkenstar/internal/ent/block"
	"sunkenstar/internal/ent/bookmark"
	"sunkenstar/internal/ent/checkin"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/digest"
	"sunkenstar/internal/ent/draft"
	"sunkenstar/internal/ent/explog"
	"sunkenstar/internal/ent/follow"
	"sunkenstar/internal/ent/footprint"
	"sunkenstar/internal/ent/heldpost"
	"sunkenstar/internal/ent/identity"
	"sunkenstar/internal/ent/mailnote"
	"sunkenstar/internal/ent/modnote"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/oldname"
	"sunkenstar/internal/ent/passkey"
	"sunkenstar/internal/ent/samecheck"
	"sunkenstar/internal/ent/samepair"
	"sunkenstar/internal/ent/session"
	"sunkenstar/internal/ent/shoporder"
	"sunkenstar/internal/ent/sitenoteto"
	"sunkenstar/internal/ent/threadread"
	"sunkenstar/internal/ent/threadwatch"
	"sunkenstar/internal/ent/twofactor"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/ent/userbadge"
	"sunkenstar/internal/ent/userframe"
	"sunkenstar/internal/ent/usertoken"
)

// 注销账号：本人在设置页里注销。用户这一行留着，因为他发的主题、回复、楼中楼和私信都还在
// （删掉会让别人的帖子和对话缺一块），作者显示成"已注销用户"；能认出他是谁、能登录的东西全部清掉：
//
//   - 名字改成 deleted-<ID>（原来的名字空出来，别人可以注册），邮箱改成一个收不到信的地址，
//     密码、Passkey、第三方账号、登录着的会话、邮件里的链接都删掉，以后谁也登录不了这个账号；
//   - 简介、头衔、头像框、角色、版主、封禁记录、经验、星砂、签到清空；
//   - 收藏、关注的帖子、关注和屏蔽（两个方向）、通知（收到的和他引起的）、签到和经验星砂流水、勋章、
//     还在等审核和被驳回的帖子删掉；
//   - 求助帖上挂着的悬赏留在帖子上，版主可以替他采纳，发给答的人；到期还没采纳就没了（没有人可以退）；
//   - 表态、投票、竞猜下注、打赏、匿名代号、举报留着：它们是别人帖子上的数字和记录，不带名字。
//
// 注销不能撤销。想留一份的话先导出（export.go）。

// DeletedPrefix 是注销以后的用户名前缀（后面跟用户 ID）。注册时不让用这个开头的名字。
const DeletedPrefix = "deleted-"

// ErrUserGone 是按名字找人时，这个人已经注销了。它也算 ErrNotFound。
var ErrUserGone = fmt.Errorf("%w: account deleted", ErrNotFound)

// IsDeleted 表示 u 已经注销了。
func IsDeleted(u *ent.User) bool { return u != nil && u.DeletedAt != nil }

// DeleteAccount 注销 u 的账号。confirm 是他在确认框里输入的用户名（不分大小写）；
// 设了密码的还要输当前密码。站里唯一的管理员不能注销，要先把别人设成管理员。
func (s *Service) DeleteAccount(ctx context.Context, u *ent.User, confirm, password string) error {
	if u == nil || IsDeleted(u) {
		return ErrForbidden
	}
	fe := FormError{}
	if !strings.EqualFold(strings.TrimSpace(confirm), u.Username) {
		fe["confirm"] = "err.delete_confirm"
	}
	if err := s.CheckPassword(u, password); err != nil {
		var pfe FormError
		if !errors.As(err, &pfe) {
			return err
		}
		for k, v := range pfe {
			fe[k] = v
		}
	}
	if len(fe) > 0 {
		return fe
	}
	return s.txAgain(ctx, func(tx *ent.Tx) error {
		// 两个管理员同时注销时，后一个要看得到前一个已经注销了。
		if err := s.lockAdmins(ctx, tx); err != nil {
			return err
		}
		if err := s.lockLeaving(ctx, tx, u.ID); err != nil {
			return err
		}
		cur, err := tx.User.Get(ctx, u.ID)
		if ent.IsNotFound(err) {
			return ErrLogin // 刚被管理员删掉了
		}
		if err != nil {
			return err
		}
		if IsDeleted(cur) {
			return nil // 连点了两下：前一个已经注销好了
		}
		if cur.Role == user.RoleAdmin {
			n, err := tx.User.Query().Where(user.RoleEQ(user.RoleAdmin), user.IDNEQ(u.ID), user.DeletedAtIsNil()).Count(ctx)
			if err != nil {
				return err
			}
			if n == 0 {
				return FormError{"form": "err.delete_last_admin"}
			}
		}
		id := u.ID
		if err := clearAccount(ctx, tx, id); err != nil {
			return err
		}
		name := DeletedPrefix + strconv.Itoa(id)
		now := s.Now()
		return tx.User.UpdateOneID(id).
			SetUsername(name).
			SetUsernameKey(name).
			SetEmail(name + "@deleted.invalid").
			ClearEmailVerified().
			SetPasswordHash("").
			SetRole(user.RoleMember).
			SetBio("").
			SetTitle("").
			SetTitleLocked(false).
			SetFrame("").
			SetAvatar("").
			ClearWebauthnID().
			SetModBoards("").
			SetSeeBoards("").
			ClearBanKind().
			ClearBanUntil().
			ClearBanAt().
			ClearBanBy().
			SetBanReason("").
			SetExp(0).
			SetCoins(0).
			SetCoinLevel(1).
			SetCheckinDay("").
			SetCheckinStreak(0).
			SetCheckinTotal(0).
			ClearVipUntil().
			SetVipStage(0).
			SetVipNote("").
			SetDmOpen(false).
			SetNoticeMail(false).
			ClearRenamedAt().
			ClearDigestMail().
			SetDeletedAt(now).
			SetUpdatedAt(now).
			Exec(ctx)
	})
}

// clearAccount 删掉只跟这个人自己有关的东西：登录用的、收藏和关注、通知、签到、经验和星砂流水、勋章、还没通过的帖子……
// 注销（上面）和管理员删账号（removeuser.go）都用它，以后加了记着用户的表，两边一起想到。
func clearAccount(ctx context.Context, tx *ent.Tx, id int) error {
	dels := []func() (int, error){
		func() (int, error) { return tx.Session.Delete().Where(session.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.UserToken.Delete().Where(usertoken.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.OldName.Delete().Where(oldname.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.SiteNoteTo.Delete().Where(sitenoteto.UserID(id)).Exec(ctx) },
		func() (int, error) { return 0, dropAPITokens(ctx, tx, id) },
		func() (int, error) { return tx.Passkey.Delete().Where(passkey.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.TwoFactor.Delete().Where(twofactor.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.Identity.Delete().Where(identity.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.Bookmark.Delete().Where(bookmark.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.ThreadWatch.Delete().Where(threadwatch.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.ThreadRead.Delete().Where(threadread.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.Draft.Delete().Where(draft.UserID(id)).Exec(ctx) },
		func() (int, error) {
			return tx.Follow.Delete().Where(follow.Or(follow.FollowerID(id), follow.FolloweeID(id))).Exec(ctx)
		},
		func() (int, error) {
			return tx.Block.Delete().Where(block.Or(block.UserID(id), block.BlockedID(id))).Exec(ctx)
		},
		func() (int, error) {
			return tx.Notification.Delete().Where(notification.Or(notification.UserID(id), notification.ActorID(id))).Exec(ctx)
		},
		func() (int, error) { return tx.Checkin.Delete().Where(checkin.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.ExpLog.Delete().Where(explog.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.CoinLog.Delete().Where(coinlog.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.UserBadge.Delete().Where(userbadge.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.UserFrame.Delete().Where(userframe.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.HeldPost.Delete().Where(heldpost.AuthorID(id)).Exec(ctx) },
		func() (int, error) { return tx.MailNote.Delete().Where(mailnote.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.Digest.Delete().Where(digest.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.AppNote.Delete().Where(appnote.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.AppCoin.Delete().Where(appcoin.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.AppVIP.Delete().Where(appvip.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.AppGrant.Delete().Where(appgrant.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.AppHide.Delete().Where(apphide.UserID(id)).Exec(ctx) },
		func() (int, error) { return dropCards(ctx, tx, id, 0) },
		func() (int, error) { return tx.ShopOrder.Delete().Where(shoporder.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.ModNote.Delete().Where(modnote.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.Footprint.Delete().Where(footprint.UserID(id)).Exec(ctx) },
		func() (int, error) { return tx.SameCheck.Delete().Where(samecheck.UserID(id)).Exec(ctx) },
		func() (int, error) {
			return tx.SamePair.Delete().Where(samepair.Or(samepair.UserA(id), samepair.UserB(id))).Exec(ctx)
		},
	}
	for _, del := range dels {
		if _, err := del(); err != nil {
			return err
		}
	}
	return nil
}

// deletedUsers 是 ids 里注销了的人，被管理员删掉了、没有这一行的也算。
func deletedUsers(ctx context.Context, tx *ent.Tx, ids ...int) (map[int]bool, error) {
	ids = slices.Clone(ids)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	gone := map[int]bool{}
	for part := range slices.Chunk(ids, notifyChunk) {
		left, err := tx.User.Query().Where(user.IDIn(part...), user.DeletedAtIsNil()).IDs(ctx)
		if err != nil {
			return nil, err
		}
		for _, id := range part {
			gone[id] = true
		}
		for _, id := range left {
			delete(gone, id)
		}
	}
	return gone, nil
}

// dropDeleted 从通知名单里去掉注销了的人（比如回复了一个注销了的人的主题）。先锁住再看：插通知时反正要锁（外键），
// 先看再锁的话，刚好在这中间被删掉的人会让整条回帖发不出去。
func (s *Service) dropDeleted(ctx context.Context, tx *ent.Tx, to recipients) error {
	ids := slices.Collect(maps.Keys(to))
	if err := s.lockRows(ctx, tx, user.Table, forKeyShare, ids...); err != nil {
		return err
	}
	gone, err := deletedUsers(ctx, tx, ids...)
	for id := range gone {
		delete(to, id)
	}
	return err
}
