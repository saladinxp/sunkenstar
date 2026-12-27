package forum

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/setting"
	"sunkenstar/internal/ent/user"
)

// 短信验证码每条都要花钱，专门有人用机器刷。人机验证、同一个号码和同一个 IP 的限制在网页层；
// 这里管最后一道：全站一天最多发几条，到了当天就不再发。发了几条记在设置表里，重启程序也不会从头算。

const (
	smsLimitKey = "sms.limit"
	smsUsedKey  = "sms.used" // 哪天发了几条："2026-12-22 17"，按站点的时区算

	// SMSLimitDefault 是没改过时一天最多发几条，SMSLimitMax 是后台最多能填多少。
	SMSLimitDefault = 100
	SMSLimitMax     = 100000
)

// ErrSMSLimit 表示今天的短信发完了。
var ErrSMSLimit = errors.New("forum: daily sms limit reached")

// dayUsed 从 "2026-12-22 17" 里取出 day 这天发了几条，记的是别的日子就是 0。提醒邮件也这样记。
func dayUsed(v, day string) int {
	var d string
	var n int
	if _, err := fmt.Sscan(v, &d, &n); err != nil || d != day || n < 0 {
		return 0
	}
	return n
}

func smsLimit(v string) int {
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		return n
	}
	return SMSLimitDefault
}

// SMSQuota 返回今天发了几条、一天最多发几条。
func (s *Service) SMSQuota(ctx context.Context) (used, limit int, err error) {
	v, err := s.setting(ctx, smsUsedKey)
	if err != nil {
		return 0, 0, err
	}
	l, err := s.setting(ctx, smsLimitKey)
	if err != nil {
		return 0, 0, err
	}
	return dayUsed(v, s.day(s.Now())), smsLimit(l), nil
}

// SetSMSLimit 改一天最多发几条，只有管理员能改。
func (s *Service) SetSMSLimit(ctx context.Context, actor *ent.User, n int) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	if n < 1 || n > SMSLimitMax {
		return FormError{"limit": "err.sms_limit"}
	}
	_, was, err := s.SMSQuota(ctx)
	if err != nil {
		return err
	}
	var ch []SetChange
	if was != n {
		ch = []SetChange{{Key: "sms.limit", Old: strconv.Itoa(was), New: strconv.Itoa(n)}}
	}
	return s.saveSettings(ctx, actor, "signin", ch, smsLimitKey, strconv.Itoa(n))
}

// TakeSMS 在发短信以前记一条，返回记在哪天；今天的发完了返回 ErrSMSLimit。没发出去的用 ReturnSMS 退掉。
func (s *Service) TakeSMS(ctx context.Context) (day string, err error) {
	day = s.day(s.Now())
	err = s.countSMS(ctx, func(used, limit int) (string, error) {
		if used >= limit {
			return "", ErrSMSLimit
		}
		return day + " " + strconv.Itoa(used+1), nil
	}, day)
	return day, err
}

// ReturnSMS 退掉 day 那天记的一条：对方说了没发，不收钱。
func (s *Service) ReturnSMS(ctx context.Context, day string) error {
	return s.countSMS(ctx, func(used, _ int) (string, error) {
		if used < 1 {
			return "", nil // 已经是第二天了，不用退
		}
		return day + " " + strconv.Itoa(used-1), nil
	}, day)
}

// countSMS 读出 day 这天发了几条，按 next 说的改；next 返回空串时不改。一次一个，免得同时发的少记了。
func (s *Service) countSMS(ctx context.Context, next func(used, limit int) (string, error), day string) error {
	s.smsMu.Lock()
	defer s.smsMu.Unlock()
	if err := s.tx(ctx, func(tx *ent.Tx) error {
		rows, err := tx.Setting.Query().Where(setting.KeyIn(smsUsedKey, smsLimitKey)).All(ctx)
		if err != nil {
			return err
		}
		vals := map[string]string{}
		for _, r := range rows {
			vals[r.Key] = r.Value
		}
		v, err := next(dayUsed(vals[smsUsedKey], day), smsLimit(vals[smsLimitKey]))
		if err != nil || v == "" {
			return err
		}
		return s.putSetting(ctx, tx, smsUsedKey, v)
	}); err != nil {
		return err
	}
	s.forgetSetting(smsUsedKey)
	return nil
}
