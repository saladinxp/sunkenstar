package forum

import (
	"context"
	"errors"
	"slices"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/userframe"
)

// Frame 是一种头像框。名字和介绍在语言包里（frame.<key>.name、frame.<key>.desc），样子是 CSS（.fr-<key>）。
// 有的要到一定等级才能买；有的不卖：到了等级免费送（超新星、不落星），或者拿到某枚勋章免费领（沉星）。
type Frame struct {
	Key      string
	Price    int    // 要花多少星砂，0 是免费
	MinLevel int    // 要到第几级才能买（免费的是才能领），0 表示不限
	Badge    string // 要有这枚勋章才能领，空表示不要
}

// Frames 是所有头像框，顺序就是钱包页上的顺序。名字跟着站名走：从海面的浪花一路沉到深海，再升到天上。
var Frames = []Frame{
	{Key: "foam", Price: 60},
	{Key: "coral", Price: 150},
	{Key: "tide", Price: 300},
	{Key: "firefly", Price: 400, MinLevel: 3},
	{Key: "lighthouse", Price: 600, MinLevel: 5},
	{Key: "abyss", Price: 900},
	{Key: "comet", Price: 1200, MinLevel: 7},
	{Key: "nebula", Price: 2000, MinLevel: 10},
	{Key: "supernova", MinLevel: 15},
	{Key: "everstar", MinLevel: MaxLevel}, // 满级送的，和框底那颗沉星对着：星在顶上
	{Key: "sunken", Badge: BadgeSalvaged},
}

// LevelGift 表示这个头像框是到了等级就免费送的。
func (f Frame) LevelGift() bool { return f.Price == 0 && f.MinLevel > 0 && f.Badge == "" }

// FrameOf 按代号找头像框。
func FrameOf(key string) (Frame, bool) {
	for _, f := range Frames {
		if f.Key == key {
			return f, true
		}
	}
	return Frame{}, false
}

// WornFrame 是 u 戴着的头像框代号；没戴、或者代码里已经没有这个头像框时返回 ""。
func WornFrame(u *ent.User) string {
	if u == nil || u.Frame == "" {
		return ""
	}
	if _, ok := FrameOf(u.Frame); !ok {
		return ""
	}
	return u.Frame
}

// OwnedFrames 是 userID 有的头像框（代号的集合）。
func (s *Service) OwnedFrames(ctx context.Context, userID int) (map[string]bool, error) {
	keys, err := s.db.UserFrame.Query().Where(userframe.UserID(userID)).Select(userframe.FieldFrame).Strings(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(keys))
	for _, k := range keys {
		out[k] = true
	}
	return out, nil
}

// GiftFrames 是 u 到了等级、还没领的头像框（在自己的主页上提醒）。
func (s *Service) GiftFrames(ctx context.Context, u *ent.User) ([]Frame, error) {
	var out []Frame
	for _, f := range Frames {
		if f.LevelGift() && UserLevel(u).N >= f.MinLevel {
			out = append(out, f)
		}
	}
	if len(out) == 0 { // 绝大多数人到这里就完了，不用查库
		return nil, nil
	}
	owned, err := s.OwnedFrames(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(out, func(f Frame) bool { return owned[f.Key] }), nil
}

var errFrameRace = errors.New("forum: frame race")

// BuyFrame 买下（或者领取）一个头像框并马上戴上。已经有了返回 ErrFrameOwned；等级不够或者没有要的勋章返回
// ErrFrameLocked；星砂不够返回 ErrCoins。
func (s *Service) BuyFrame(ctx context.Context, u *ent.User, key string) error {
	if u == nil {
		return ErrForbidden
	}
	f, ok := FrameOf(key)
	if !ok {
		return ErrNotFound
	}
	now := s.Now()
	err := s.tx(ctx, func(tx *ent.Tx) error {
		cur, err := tx.User.Get(ctx, u.ID)
		if err != nil {
			return err
		}
		if f.MinLevel > 0 && UserLevel(cur).N < f.MinLevel {
			return ErrFrameLocked
		}
		if f.Badge != "" {
			has, err := hasBadge(ctx, tx, u.ID, f.Badge)
			if err != nil {
				return err
			}
			if !has {
				return ErrFrameLocked
			}
		}
		if owned, err := tx.UserFrame.Query().Where(userframe.UserID(u.ID), userframe.Frame(key)).Exist(ctx); err != nil {
			return err
		} else if owned {
			return ErrFrameOwned
		}
		if f.Price > 0 {
			bal, err := s.changeCoins(ctx, tx, u.ID, -f.Price, coinlog.ReasonFrame, coinEntry{note: key}, now)
			if err != nil {
				return err
			}
			u.Coins = bal
		}
		err = tx.UserFrame.Create().SetUserID(u.ID).SetFrame(key).SetPrice(f.Price).SetCreatedAt(now).Exec(ctx)
		if ent.IsConstraintError(err) {
			return errFrameRace // 连点两下：回滚，前一个请求已经买下了
		}
		if err != nil {
			return err
		}
		return tx.User.UpdateOneID(u.ID).SetFrame(key).Exec(ctx)
	})
	if errors.Is(err, errFrameRace) {
		return ErrFrameOwned
	}
	if err == nil {
		u.Frame = key
	}
	return err
}

// WearFrame 戴上一个已经有的头像框；key 为空表示摘下来。没有这个头像框返回 ErrNoFrame。
func (s *Service) WearFrame(ctx context.Context, u *ent.User, key string) error {
	if u == nil {
		return ErrForbidden
	}
	if key != "" {
		if _, ok := FrameOf(key); !ok {
			return ErrNoFrame
		}
		owned, err := s.db.UserFrame.Query().Where(userframe.UserID(u.ID), userframe.Frame(key)).Exist(ctx)
		if err != nil {
			return err
		}
		if !owned {
			return ErrNoFrame
		}
	}
	if err := s.tx(ctx, func(tx *ent.Tx) error { return tx.User.UpdateOneID(u.ID).SetFrame(key).Exec(ctx) }); err != nil {
		return err
	}
	u.Frame = key
	return nil
}
