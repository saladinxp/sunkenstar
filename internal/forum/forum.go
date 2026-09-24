// Package forum 是论坛的业务逻辑：用户、会话、版块、主题、楼层、表情回应、热度。
// HTTP 层只负责解析请求和渲染页面，规则都放在这里，方便测试，也方便以后加 API。
package forum

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"sunkenstar/internal/ent"
)

var (
	ErrNotFound  = errors.New("forum: not found")
	ErrForbidden = errors.New("forum: forbidden")
	ErrLocked    = errors.New("forum: thread locked")
)

// FormError 是表单校验错误：字段名 → 文案键（见 i18n）。
type FormError map[string]string

func (e FormError) Error() string {
	keys := make([]string, 0, len(e))
	for k, v := range e {
		keys = append(keys, k+"="+v)
	}
	sort.Strings(keys)
	return "forum: invalid form: " + strings.Join(keys, ", ")
}

// Service 是业务逻辑的入口。
type Service struct {
	db      *ent.Client
	dialect string
	// Now 返回当前时间。测试和生成演示数据时可以替换它。
	Now func() time.Time
	// VerifyEmail 表示新注册的人要先验证邮箱才能发帖。站点配好了邮件才打开（网页层启动时设置），
	// 关掉以后还没验证的人也不再受限制：收不到信的站不能把人卡住。
	VerifyEmail bool
	// Loc 是站点时区，签到和"每天的经验上限"按它换日。为空时用服务器的时区。
	Loc *time.Location

	settings settingCache
}

// New 创建 Service。dialect 是 "sqlite" 或 "postgres"。
func New(db *ent.Client, dialect string) *Service {
	return &Service{db: db, dialect: dialect, Now: func() time.Time { return time.Now().UTC() }}
}

// DB 返回底层的 Ent 客户端（给管理页、命令行工具用）。
func (s *Service) DB() *ent.Client { return s.db }

// Dialect 返回数据库类型。
func (s *Service) Dialect() string { return s.dialect }

// tx 在事务里执行 fn。所有写操作都应该走这里，这样变更日志和数据变更才能一起提交或回滚。
func (s *Service) tx(ctx context.Context, fn func(tx *ent.Tx) error) (err error) {
	tx, err := s.db.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if v := recover(); v != nil {
			_ = tx.Rollback()
			panic(v)
		}
	}()
	if err := fn(tx); err != nil {
		if rerr := tx.Rollback(); rerr != nil {
			return fmt.Errorf("%w (rollback: %v)", err, rerr)
		}
		return err
	}
	return tx.Commit()
}

// HotGravity 是热度公式里的重力系数，越大旧帖沉得越快。
const HotGravity = 1.2

// HotScore 计算热度：(回复数 + 0.5 × 表情回应数 + 1) / (发帖后的小时数 + 2) ^ 1.2。
// 参考 Hacker News 的公式。社区论坛人少、节奏慢，重力系数用 1.2，热闹的帖子能在前面多待一会儿。
func HotScore(replies, reactions int, created, now time.Time) float64 {
	points := float64(replies) + 0.5*float64(reactions) + 1
	hours := now.Sub(created).Hours()
	if hours < 0 {
		hours = 0
	}
	return points / math.Pow(hours+2, HotGravity)
}

// normalizeBody 统一换行、去掉首尾空白。
func normalizeBody(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.TrimSpace(s)
}

const (
	maxBodyRunes = 20000
	minTitle     = 2
	maxTitle     = 120
)

func checkBody(fe FormError, field, body string) {
	switch n := utf8.RuneCountInString(body); {
	case n == 0:
		fe[field] = "err.body_empty"
	case n > maxBodyRunes:
		fe[field] = "err.body_long"
	}
}

// truncate 按字节截断字符串，不会切断 UTF-8 字符。
func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max]
}
