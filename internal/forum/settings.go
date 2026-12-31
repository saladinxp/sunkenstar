package forum

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/setting"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/upload"
)

// 站点设置存在 settings 表里，一个设置一行，值是 JSON。管理员在后台改，改了马上生效。
// 读得很频繁（首页每次都要读），所以在内存里缓存一会儿；本进程里改设置会立刻清掉缓存，
// 缓存过期时间只是给"别的进程改了数据库"（比如命令行恢复备份）留的后路。
const settingCacheTTL = time.Minute

type settingCache struct {
	mu sync.Mutex
	m  map[string]cachedSetting
}

type cachedSetting struct {
	value string
	at    time.Time
}

// setting 读一个设置的原始值，没有这一行时返回空字符串。
func (s *Service) setting(ctx context.Context, key string) (string, error) {
	c := &s.settings
	c.mu.Lock()
	if v, ok := c.m[key]; ok && time.Since(v.at) < settingCacheTTL {
		c.mu.Unlock()
		return v.value, nil
	}
	c.mu.Unlock()

	row, err := s.db.Setting.Query().Where(setting.Key(key)).Only(ctx)
	value := ""
	switch {
	case ent.IsNotFound(err):
	case err != nil:
		return "", err
	default:
		value = row.Value
	}
	c.mu.Lock()
	if c.m == nil {
		c.m = map[string]cachedSetting{}
	}
	c.m[key] = cachedSetting{value: value, at: time.Now()}
	c.mu.Unlock()
	return value, nil
}

// ImportedFrom 是论坛从哪里导入的（discuz、phpbb、flarum，没导入过是空的），和改了 slug 的版块（JSON）。
// 键和 importer.SourceSetting、importer.SlugsSetting 一样；访问旧地址的人靠它跳到新地址。
func (s *Service) ImportedFrom(ctx context.Context) (kind, slugs string) {
	kind, _ = s.setting(ctx, "import.source")
	if kind != "" {
		slugs, _ = s.setting(ctx, "import.slugs")
	}
	return kind, slugs
}

// putSetting 在事务里写一个设置，值为空字符串时删掉这一行。
func (s *Service) putSetting(ctx context.Context, tx *ent.Tx, key, value string) error {
	if err := s.lockSettings(ctx, tx, key); err != nil {
		return err
	}
	row, err := tx.Setting.Query().Where(setting.Key(key)).Only(ctx)
	switch {
	case ent.IsNotFound(err):
		if value == "" {
			return nil
		}
		return tx.Setting.Create().SetKey(key).SetValue(value).SetUpdatedAt(s.Now()).Exec(ctx)
	case err != nil:
		return err
	case value == "":
		return tx.Setting.DeleteOne(row).Exec(ctx)
	case value == row.Value:
		return nil
	default:
		return row.Update().SetValue(value).SetUpdatedAt(s.Now()).Exec(ctx)
	}
}

// forgetSetting 清掉一个设置的缓存。在事务提交之后调用，免得别人在提交前又把旧值读进缓存。
func (s *Service) forgetSetting(key string) {
	s.settings.mu.Lock()
	delete(s.settings.m, key)
	s.settings.mu.Unlock()
}

// 首屏插画的布局和焦点。
const (
	HeroSide  = "side"  // 放在首屏右边，往左渐渐融进背景
	HeroCover = "cover" // 铺满整个首屏，文字下面压一层暗色

	FocusTop    = "top"
	FocusCenter = "center"
	FocusBottom = "bottom"
)

var (
	HeroLayouts = []string{HeroSide, HeroCover}
	HeroFocuses = []string{FocusTop, FocusCenter, FocusBottom}
)

const (
	settingExpBackfill = "exp_backfill" // 给老帖补经验做过了（值是做的时间），见 BackfillExp
	heroKey            = "hero"
	maxHeroImage       = 1000
	maxHeroCredit      = 60
	maxHeroCreditURL   = 500
)

// HeroArt 是首页首屏的插画（缪斯和纳米风格显示，简洁风格没有首屏）。Image 为空表示不放插画。
type HeroArt struct {
	// Image 是图片地址：论坛自己的图片（/uploads/…）或者 https 外链。
	Image string `json:"image" log:"long"`
	// Layout 是 HeroSide 或 HeroCover。
	Layout string `json:"layout" log:"word:hero.layout."`
	// Focus 是图片裁切时保留哪一部分：人物插画一般是脸在上面，默认靠上。
	Focus string `json:"focus" log:"word:hero.focus."`
	// Credit 是画师署名，CreditURL 是署名的链接，都可以不填。
	Credit    string `json:"credit,omitempty"`
	CreditURL string `json:"credit_url,omitempty"`
	// Follow 是缪斯首屏的底色跟着白天黑夜变。默认一直是深色的，没放插画时也管用。
	Follow bool `json:"follow,omitempty"`
}

// On 表示设置了插画。
func (a HeroArt) On() bool { return a.Image != "" }

// HeroArt 返回首屏插画的设置。没设置过时 Image 为空，布局和焦点是默认值。
// 存的 JSON 坏了（比如被人手改过）时返回空的设置和错误：首页照常显示，只是没有插画。
func (s *Service) HeroArt(ctx context.Context) (HeroArt, error) {
	art := HeroArt{Layout: HeroSide, Focus: FocusTop}
	v, err := s.setting(ctx, heroKey)
	if err != nil || v == "" {
		return art, err
	}
	if err := json.Unmarshal([]byte(v), &art); err != nil {
		return HeroArt{Layout: HeroSide, Focus: FocusTop}, err
	}
	if !oneOf(art.Layout, HeroLayouts) {
		art.Layout = HeroSide
	}
	if !oneOf(art.Focus, HeroFocuses) {
		art.Focus = FocusTop
	}
	return art, nil
}

// SetHeroArt 保存首屏插画，只有管理员能改。Image 为空就是去掉插画（署名也一起去掉）。
// 返回整理过的设置（去掉首尾空白、填上默认值）。校验不通过时返回 FormError，字段名是 image、layout、focus、credit、credit_url。
func (s *Service) SetHeroArt(ctx context.Context, actor *ent.User, art HeroArt) (HeroArt, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return HeroArt{}, ErrForbidden
	}
	art, fe := cleanHeroArt(art)
	if len(fe) > 0 {
		return art, fe
	}
	value := ""
	if art.On() || art.Follow {
		b, err := json.Marshal(art)
		if err != nil {
			return art, err
		}
		value = string(b)
	}
	old, _ := s.HeroArt(ctx)
	return art, s.saveSettings(ctx, actor, "front", SetDiff("hero", old, art), heroKey, value)
}

func cleanHeroArt(a HeroArt) (HeroArt, FormError) {
	fe := FormError{}
	a.Image = strings.TrimSpace(a.Image)
	a.Credit = strings.TrimSpace(a.Credit)
	a.CreditURL = strings.TrimSpace(a.CreditURL)
	if a.Layout == "" {
		a.Layout = HeroSide
	}
	if a.Focus == "" {
		a.Focus = FocusTop
	}
	if !oneOf(a.Layout, HeroLayouts) {
		fe["layout"] = "err.hero_choice"
	}
	if !oneOf(a.Focus, HeroFocuses) {
		fe["focus"] = "err.hero_choice"
	}
	if a.Image == "" {
		// 去掉插画时署名没有意义，一起清掉；布局和焦点留着，下次换图时还是原来的选择。
		a.Credit, a.CreditURL = "", ""
		return a, fe
	}
	if !HeroImageOK(a.Image) {
		fe["image"] = "err.hero_image"
	}
	if utf8.RuneCountInString(a.Credit) > maxHeroCredit || strings.IndexFunc(a.Credit, unicode.IsControl) >= 0 {
		fe["credit"] = "err.hero_credit"
	}
	if a.CreditURL != "" && !webURL(a.CreditURL, maxHeroCreditURL, "http", "https") {
		fe["credit_url"] = "err.hero_credit_url"
	}
	return a, fe
}

// HeroImageOK 判断 v 能不能当首屏插画的地址：论坛自己的图片，或者 https 的外链。
// 页面的内容安全策略只允许这两种图片，http 的外链放上去也显示不出来。
func HeroImageOK(v string) bool {
	if key, ok := strings.CutPrefix(v, "/uploads/"); ok {
		return upload.IsImage(key)
	}
	return webURL(v, maxHeroImage, "https")
}

// webURL 判断 v 是不是完整的网址（协议是 schemes 之一、有域名、没有用户名密码、没有空白）。
func webURL(v string, max int, schemes ...string) bool {
	if len(v) > max || strings.IndexFunc(v, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return false
	}
	u, err := url.Parse(v)
	if err != nil || u.Host == "" || u.User != nil || u.Opaque != "" {
		return false
	}
	return oneOf(u.Scheme, schemes)
}

func oneOf(v string, list []string) bool {
	for _, x := range list {
		if v == x {
			return true
		}
	}
	return false
}

// NoteVersion 记下现在用这个数据库的是哪一版程序，迁移完就记。以后换了新程序，靠它知道要先备份（见 db.LastVersion）。
func (s *Service) NoteVersion(ctx context.Context, v string) error {
	return s.tx(ctx, func(tx *ent.Tx) error { return s.putSetting(ctx, tx, db.VersionKey, v) })
}
