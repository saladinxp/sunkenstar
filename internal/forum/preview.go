package forum

import (
	"context"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/markdown"
)

// Preview 把还没发出去的正文渲染成发出去以后的样子：提及、表情、剧透、视频都照样，敏感词该替换的替换掉。
// 发不出去的（空的、太长、骰子写错了、有禁止词）返回和真发时一样的 FormError。什么都不存，也不通知被 @ 的人。
//
// 骰子要发出去才掷，预览里点数是问号。postID 不为 0 时是在改这一层楼：骰子已经掷过了，用存着的点数，
// 骰子行改了也和真改时一样报错。
func (s *Service) Preview(ctx context.Context, u *ent.User, postID int, body string) (string, error) {
	body = normalizeBody(body)
	fe := FormError{}
	checkBody(fe, "body", body)
	dice := checkDice(fe, "body", body)
	s.screen(ctx, u).text(fe, "body", &body)
	if len(fe) > 0 {
		return "", fe
	}
	var rolls []markdown.Roll
	if postID > 0 {
		p, t, err := s.PostFor(ctx, postID, u)
		if err != nil {
			return "", err
		}
		if !CanEdit(u, t, p) {
			return "", ErrNotFound
		}
		if rolls, err = postRolls(ctx, s.db, p.ID); err != nil {
			return "", err
		}
		if !sameDice(dice, rolls) {
			return "", FormError{"body": "err.dice_edit"}
		}
	}
	r, err := render(ctx, s.db, body, rolls)
	return r.html, err
}
