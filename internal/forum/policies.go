package forum

import (
	"context"
	"slices"
	"unicode/utf8"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/user"
)

// 隐私政策和用户协议：/privacy 和 /terms 两个页面。没改过时显示自带的默认文本（界面语言的那一份，
// 里面填上站名）；站长可以在后台换成自己写的 Markdown，存在设置表里（page.privacy、page.terms），
// 清空就回到默认文本。

const (
	PolicyPrivacy = "privacy"
	PolicyTerms   = "terms"

	// MaxPolicyRunes 是自己写的条款最长多少字，和一层楼一样。
	MaxPolicyRunes = maxBodyRunes
)

// Policies 是能改的条款页面，顺序就是后台和页脚里的顺序。
var Policies = []string{PolicyPrivacy, PolicyTerms}

func policyKey(name string) string { return "page." + name }

// Policy 是站长自己写的条款（Markdown）；没写过、或者 name 不对时返回空串，页面用默认文本。
func (s *Service) Policy(ctx context.Context, name string) (string, error) {
	if !slices.Contains(Policies, name) {
		return "", nil
	}
	return s.setting(ctx, policyKey(name))
}

// SetPolicy 保存站长写的条款。只有管理员能改；body 为空表示用回默认文本。
func (s *Service) SetPolicy(ctx context.Context, actor *ent.User, name, body string) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	if !slices.Contains(Policies, name) {
		return ErrNotFound
	}
	body = normalizeBody(body)
	if utf8.RuneCountInString(body) > MaxPolicyRunes {
		return FormError{"body": "err.policy_long"}
	}
	key := policyKey(name)
	old, err := s.Policy(ctx, name)
	if err != nil {
		return err
	}
	var ch []SetChange
	if old != body {
		ch = []SetChange{{Key: "policy." + name, Kind: SetLong, Old: filled(old), New: filled(body)}}
	}
	return s.saveSettings(ctx, actor, "policies", ch, key, body)
}
