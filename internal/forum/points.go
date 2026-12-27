package forum

import (
	"context"
	"strconv"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/i18n"
)

// 经验和星砂给多少，后台能改，只管以后的，已经给了的不变。等级要多少经验不让改：改了老用户会掉级。

const pointsKey = "points"

// Points 是每一样给多少。0 就是不给。
type Points struct {
	ExpCheckin int `json:"exp_checkin"` // 签到
	ExpStreak  int `json:"exp_streak"`  // 连续签到每天多 1 点，最多多这么多
	ExpThread  int `json:"exp_thread"`  // 发主题
	ExpReply   int `json:"exp_reply"`   // 回帖
	ExpComment int `json:"exp_comment"` // 楼中楼
	ExpCap     int `json:"exp_cap"`     // 发帖这几样每天最多给这么多

	CoinCheckin  int `json:"coin_checkin"`  // 签到
	CoinWeek     int `json:"coin_week"`     // 连续签到满 7 天的倍数那天另给
	CoinLevel    int `json:"coin_level"`    // 升到第 N 级给 N 乘这么多
	CoinSalvage  int `json:"coin_salvage"`  // 主题被捞成今日沉星
	CoinFeatured int `json:"coin_featured"` // 主题第一次被加精
	TipCap       int `json:"tip_cap"`       // 每人每天最多打赏出去
}

// DefaultPoints 是没改过时的。
var DefaultPoints = Points{
	ExpCheckin: ExpCheckin, ExpStreak: ExpStreakBonus, ExpThread: ExpThread, ExpReply: ExpReply, ExpComment: ExpComment, ExpCap: ExpDailyPostCap,
	CoinCheckin: CoinCheckin, CoinWeek: CoinStreakBonus, CoinLevel: CoinLevelEach, CoinSalvage: CoinSalvage, CoinFeatured: CoinFeatured, TipCap: TipDailyCap,
}

// MaxPoint 是每一样最多填多少，MaxPointCap 是两个"每天最多"的。
const (
	MaxPoint    = 1000
	MaxPointCap = 100000
)

// CheckinExp 是连续签到第 streak 天得的经验。
func (p Points) CheckinExp(streak int) int { return p.ExpCheckin + min(max(streak-1, 0), p.ExpStreak) }

// CheckinCoins 是连续签到第 streak 天得的星砂，含满 7 天的倍数那天另给的。
func (p Points) CheckinCoins(streak int) int { return p.CoinCheckin + p.weekBonus(streak) }

// weekBonus 是连续签到第 streak 天另给的星砂。
func (p Points) weekBonus(streak int) int {
	if streak > 0 && streak%CoinStreakEvery == 0 {
		return p.CoinWeek
	}
	return 0
}

// LevelCoins 是升到第 n 级给的星砂。
func (p Points) LevelCoins(n int) int {
	if n <= 1 {
		return 0
	}
	return n * p.CoinLevel
}

// Points 是现在每一样给多少。读的是内存里的，事务里也能用。
func (s *Service) Points() Points {
	if p := s.points.Load(); p != nil {
		return *p
	}
	return DefaultPoints
}

// PointFields 是表单里的名字，按页面上的顺序。
var PointFields = []string{"exp_checkin", "exp_streak", "exp_thread", "exp_reply", "exp_comment", "exp_cap",
	"coin_checkin", "coin_week", "coin_level", "coin_salvage", "coin_featured", "tip_cap"}

// Field 是表单里叫 name 的那一样。
func (p *Points) Field(name string) *int {
	return map[string]*int{
		"exp_checkin": &p.ExpCheckin, "exp_streak": &p.ExpStreak, "exp_thread": &p.ExpThread, "exp_reply": &p.ExpReply,
		"exp_comment": &p.ExpComment, "exp_cap": &p.ExpCap, "coin_checkin": &p.CoinCheckin, "coin_week": &p.CoinWeek,
		"coin_level": &p.CoinLevel, "coin_salvage": &p.CoinSalvage, "coin_featured": &p.CoinFeatured, "tip_cap": &p.TipCap,
	}[name]
}

// PointMax 是叫 name 的那一样最多能填多少。
func PointMax(name string) int {
	if name == "exp_cap" || name == "tip_cap" {
		return MaxPointCap
	}
	return MaxPoint
}

// SetPoints 保存每一样给多少。
func (s *Service) SetPoints(ctx context.Context, actor *ent.User, p Points) error {
	fe := FormError{}
	for _, name := range PointFields {
		if n := *p.Field(name); n < 0 || n > PointMax(name) {
			fe[name] = i18n.With("err.number", strconv.Itoa(PointMax(name)))
		}
	}
	if len(fe) > 0 {
		return fe
	}
	s.pointsMu.Lock()
	defer s.pointsMu.Unlock()
	if err := s.saveJSON(ctx, actor, "points", SetDiff("points", s.Points(), p), pointsKey, p, p == DefaultPoints); err != nil {
		return err
	}
	s.points.Store(&p)
	return nil
}

// LoadRules 把每次都要用的几样设置读进内存：经验和星砂给多少，封了哪些 IP。网页层启动时、以后每隔一阵调一次。
func (s *Service) LoadRules(ctx context.Context) error {
	if err := s.loadPoints(ctx); err != nil {
		return err
	}
	s.ipMu.Lock()
	defer s.ipMu.Unlock()
	bans, err := s.IPBans(ctx)
	if err != nil {
		return err
	}
	s.setIPBans(bans)
	return nil
}

func (s *Service) loadPoints(ctx context.Context) error {
	s.pointsMu.Lock()
	defer s.pointsMu.Unlock()
	p := DefaultPoints
	if err := s.loadJSON(ctx, pointsKey, &p); err != nil {
		return err
	}
	s.points.Store(&p)
	return nil
}
