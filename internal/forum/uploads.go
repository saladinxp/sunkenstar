package forum

import (
	"context"
	"errors"
	"net/url"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/upload"
)

// UploadsPerDay 是普通成员 24 小时内最多能传几张图片。版主和管理员不限。
const UploadsPerDay = 50

// APIUploadsPerDay 是一个 API 令牌、一个外接应用 24 小时内最多能传几张图片。令牌都是管理员的，照人算就等于不限；
// 没用上的图默认不会自己清掉（见 picclean.go），打开了也要一个多月以后，令牌丢了硬盘能被塞满，所以另外数。
const APIUploadsPerDay = 200

// ErrUploadQuota 表示 24 小时内传的图片到上限了。
var ErrUploadQuota = errors.New("forum: upload quota reached")

// CheckUpload 检查 u 现在能不能传图片：被禁言的、还没验证邮箱的不能，24 小时内传满 UploadsPerDay 张的也不能。
// 在处理图片之前调用，免得白白处理一遍。
func (s *Service) CheckUpload(ctx context.Context, u *ent.User) error {
	return s.CheckUploadBy(ctx, u, 0)
}

// CheckUploadBy 和 CheckUpload 一样，token 是用哪个 API 令牌传（外接应用是负的，见 AppToken），这时数的是这个令牌传了几张。
func (s *Service) CheckUploadBy(ctx context.Context, u *ent.User, token int) error {
	if err := s.CheckWrite(u); err != nil {
		return err
	}
	return s.uploadQuota(ctx, s.db.Upload.Query(), u, token)
}

// uploadQuota 看 u（或者令牌 token）最近 24 小时传的图到上限没有。
func (s *Service) uploadQuota(ctx context.Context, q *ent.UploadQuery, u *ent.User, token int) error {
	max := UploadsPerDay
	switch {
	case token != 0:
		q, max = q.Where(upload.TokenID(token)), APIUploadsPerDay
	case CanModerate(u):
		return nil
	default:
		q = q.Where(upload.UserID(u.ID), upload.TokenIDIsNil())
	}
	n, err := q.Where(upload.CreatedAtGT(s.Now().Add(-24 * time.Hour))).Count(ctx)
	if err != nil {
		return err
	}
	if n >= max {
		return ErrUploadQuota
	}
	return nil
}

// UploadHosts 是最近传的图片存在哪些网站上（站长设了外部图床时）。存在本地和对象存储的地址是 /uploads/…，不在里面。
func (s *Service) UploadHosts(ctx context.Context) (map[string]bool, error) {
	links, err := s.db.Upload.Query().Order(ent.Desc(upload.FieldID)).Limit(20).Select(upload.FieldURL).Strings(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, l := range links {
		if u, err := url.Parse(l); err == nil && u.Scheme == "https" && u.Host != "" {
			out[u.Host] = true
		}
	}
	return out, nil
}

// UploadedURL 返回同一张图片（内容哈希相同）最近一次存下的地址，没有时返回空字符串。
func (s *Service) UploadedURL(ctx context.Context, hash string) (string, error) {
	u, err := s.db.Upload.Query().
		Where(upload.Hash(hash)).
		Order(upload.ByID(entsql.OrderDesc())).
		First(ctx)
	if ent.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return u.URL, nil
}

// UploadInfo 是一次上传的信息。
type UploadInfo struct {
	Key, Hash     string
	URL           string
	Size          int
	Width, Height int
	Token         int // 用哪个 API 令牌传的（见 CheckUploadBy），网页上传的是 0
}

// RecordUpload 记下 u 传的一张图片。在事务里再数一遍：同时传很多张时，CheckUploadBy 都看不到别的，
// 超过上限的到这里返回 ErrUploadQuota。
func (s *Service) RecordUpload(ctx context.Context, u *ent.User, in UploadInfo) (*ent.Upload, error) {
	var rec *ent.Upload
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if in.Token != 0 || !CanModerate(u) {
			if err := s.lockUser(ctx, tx, u.ID); err != nil { // 一个令牌用的是同一个名字，锁住这个人就行
				return err
			}
			if err := s.uploadQuota(ctx, tx.Upload.Query(), u, in.Token); err != nil {
				return err
			}
		}
		var token *int
		if in.Token != 0 {
			token = &in.Token
		}
		var err error
		rec, err = tx.Upload.Create().SetNillableTokenID(token).
			SetUserID(u.ID).SetKey(in.Key).SetHash(in.Hash).SetURL(in.URL).
			SetSize(in.Size).SetWidth(in.Width).SetHeight(in.Height).
			SetCreatedAt(s.Now()).
			Save(ctx)
		return err
	})
	return rec, err
}
