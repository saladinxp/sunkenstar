package forum

import (
	"context"
	"crypto/rand"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/attachment"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/thread"
)

// 帖子里的附件（ZIP、PDF 这些）。传上来得到一个地址 /files/<code>，写进帖子里就跟着那一层楼：
//
//   - 看得到那层楼的人才能下载，版块不给看、楼删了就下载不了；要先登录，免得被人拿去当网盘；
//   - 还没发出去的、从帖子里删掉了的，只有传的人和版主能下载（待审核的帖子要点开看看）；
//   - 只有传的人自己发的帖子（或者他作为版主改的帖子）才算数：别人把地址抄到公开的版块里，也还是按原来那层楼的权限；
//   - code 是随机的，猜不出来：写在"回复可见"里的附件，没回过帖的人看不到地址。
//
// 文件放在哪、什么样的能传见 upload 包 file.go。

// FilesPerDay 是普通成员 24 小时内最多能传几个附件。版主和管理员不限。
const FilesPerDay = 10

// ErrFileQuota 表示 24 小时内传的附件到上限了。
var ErrFileQuota = errors.New("forum: attachment quota reached")

// FilePath 是附件的地址前缀。
const FilePath = "/files/"

var fileLinkRe = regexp.MustCompile(`/files/([0-9a-z]{26})\b`)

// FileURL 是附件的地址。
func FileURL(a *ent.Attachment) string { return FilePath + a.Code }

// CheckFile 检查 u 现在能不能传附件，和 CheckUpload 一样，在收文件之前调用。
func (s *Service) CheckFile(ctx context.Context, u *ent.User) error {
	if err := s.CheckWrite(u); err != nil {
		return err
	}
	if CanModerate(u) {
		return nil
	}
	return s.fileQuota(ctx, s.db.Attachment.Query(), u)
}

func (s *Service) fileQuota(ctx context.Context, q *ent.AttachmentQuery, u *ent.User) error {
	n, err := q.Where(attachment.UserID(u.ID), attachment.CreatedAtGT(s.Now().Add(-24*time.Hour))).Count(ctx)
	if err != nil {
		return err
	}
	if n >= FilesPerDay {
		return ErrFileQuota
	}
	return nil
}

// RecordFile 记下 u 传的一个附件，返回的 Code 是它的地址。数量在事务里再数一遍，同时传很多个的在这里拦下。
func (s *Service) RecordFile(ctx context.Context, u *ent.User, key, name string, size int64) (*ent.Attachment, error) {
	var a *ent.Attachment
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if !CanModerate(u) {
			if err := s.lockUser(ctx, tx, u.ID); err != nil {
				return err
			}
			if err := s.fileQuota(ctx, tx.Attachment.Query(), u); err != nil {
				return err
			}
		}
		var err error
		a, err = tx.Attachment.Create().
			SetUserID(u.ID).SetCode(strings.ToLower(rand.Text())).SetKey(key).SetName(name).SetSize(int(size)).
			SetCreatedAt(s.Now()).
			Save(ctx)
		return err
	})
	return a, err
}

// FileFor 按地址里的 code 取附件给 viewer 下载。没登录返回 ErrLogin，没有、不该看到的返回 ErrNotFound。
func (s *Service) FileFor(ctx context.Context, code string, viewer *ent.User) (*ent.Attachment, error) {
	a, err := s.db.Attachment.Query().Where(attachment.Code(code)).Only(ctx)
	switch {
	case ent.IsNotFound(err):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	case viewer == nil:
		return nil, ErrLogin
	case viewer.ID == a.UserID:
		return a, nil
	case a.PostID == nil:
		if IsModerator(viewer) {
			return a, nil
		}
		return nil, ErrNotFound
	}
	p, t, err := s.PostFor(ctx, *a.PostID, viewer)
	if err != nil {
		return nil, err
	}
	if (p.DeletedAt != nil || t.DeletedAt != nil) && !CanModerateThread(viewer, t) {
		return nil, ErrNotFound
	}
	return a, nil
}

// bindFiles 让正文里写着的附件跟着这层楼，删掉了的不再跟着。只管作者自己和 editor（改帖的人，发帖时就是作者）传的；
// 已经跟着别的楼的不动，除非那层楼删了（发错版块，删掉重发）。发帖和改帖时在事务里调用。
func bindFiles(ctx context.Context, tx *ent.Tx, p *ent.Post, editor int) error {
	var codes []string
	for _, m := range fileLinkRe.FindAllStringSubmatch(p.Body, -1) {
		if !slices.Contains(codes, m[1]) {
			codes = append(codes, m[1])
		}
	}
	gone := []predicate.Attachment{attachment.PostID(p.ID)}
	if len(codes) > 0 {
		gone = append(gone, attachment.CodeNotIn(codes...))
	}
	if err := tx.Attachment.Update().Where(gone...).ClearPostID().Exec(ctx); err != nil || len(codes) == 0 {
		return err
	}
	return tx.Attachment.Update().Where(
		attachment.CodeIn(codes...), attachment.UserIDIn(p.AuthorID, editor),
		attachment.Or(
			attachment.PostIDIsNil(),
			attachment.HasPostWith(post.Or(post.DeletedAtNotNil(), post.HasThreadWith(thread.DeletedAtNotNil()))),
		),
	).SetPostID(p.ID).Exec(ctx)
}
