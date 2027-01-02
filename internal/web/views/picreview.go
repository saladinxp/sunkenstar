package views

import (
	"context"
	_ "embed"
	"strconv"
	"time"

	"sunkenstar/internal/config"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/picscan"
)

// 后台的"图片审查"页（见 forum 包 picreview.go）。最上面是海底一只章鱼，拿着放大镜一张一张看照片：
// 没接入时抱着照片睡着，接上了在看，上次没查成时放下放大镜挠头。

//go:embed art/octo-defs.svg
var octoDefs string

//go:embed art/octo-off.svg
var octoOff string

//go:embed art/octo-on.svg
var octoOn string

//go:embed art/octo-bad.svg
var octoBad string

// 判定为色情时怎么办，表单里 act 的值。
const (
	PicHide = "hide" // 帖子先隐藏，等版主处理
	PicBlur = "blur" // 只把图片盖住
)

// PicReviewForm 是接哪一家的表单。密钥留空就是不改。
type PicReviewForm struct{ Provider, ID, Key, Region string }

// NewPicReviewForm 是打开页面时填好的，密钥和它的编号不填（见 picKeyHint）。没接过时先选一家：英文的界面选 OpenAI，别的选腾讯云。
func NewPicReviewForm(set config.PicSettings, english bool) PicReviewForm {
	f := PicReviewForm{Provider: set.Provider, Region: set.Region}
	if f.Provider == "" {
		f.Provider = picscan.Tencent
		if english {
			f.Provider = picscan.OpenAI
		}
	}
	if f.Region == "" {
		f.Region = picscan.Regions()[0]
	}
	return f
}

// PicRulesForm 是看哪些图、看什么、怎么处理。
type PicRulesForm struct {
	Posts, Avatars, Sexy, Violence bool
	PerDay, Act                    string
}

// NewPicRulesForm 用现在的设置填好表单。
func NewPicRulesForm(set forum.PicReview) PicRulesForm {
	f := PicRulesForm{Posts: set.Posts, Avatars: set.Avatars, Sexy: set.Sexy, Violence: set.Violence, PerDay: strconv.Itoa(set.PerDay), Act: PicBlur}
	if set.Hide {
		f.Act = PicHide
	}
	return f
}

// PicReviewData 是后台的"图片审查"页。
type PicReviewData struct {
	On       bool
	Provider string   // 现在接着哪家，picscan.Keys 里的一个
	Locked   []string // 用环境变量或命令行设的，这里不能改
	File     string   // 设置存在哪个文件里
	Policy   string   // 站长自己写了隐私政策时，要加进去的那一段

	Stats   forum.PicStats
	Used    int // 今天看了几张
	PerDay  int
	LastErr string // 上次没看成的原因，后来看成了就没有
	ErrAt   time.Time

	Form    PicReviewForm
	HasKey  bool // 存着密钥，留空就是不改
	Errors  map[string]string
	Fail    string // 保存前没试成的原因
	SaveErr string // 写配置文件失败
	Done    string // 刚做完什么：tested、saved、off、rules

	Rules    PicRulesForm
	RuleErrs map[string]string
}

// state 是图画成哪一种。
func (d PicReviewData) state() string {
	switch {
	case !d.On:
		return "off"
	case d.LastErr != "":
		return "bad"
	}
	return "on"
}

func (d PicReviewData) art() string {
	return map[string]string{"off": octoOff, "on": octoOn, "bad": octoBad}[d.state()]
}

func (d PicReviewData) company(ctx context.Context) string {
	return i18n.T(ctx, "picreview.company."+d.Provider)
}

// keeps 说明选中 k 这一家时，密钥留空就是接着用存着的。
func (d PicReviewData) keeps(k string) bool { return d.HasKey && k == d.Provider }

// usage 是今天看了多少，还有几张在等、几张没看成。
func (d PicReviewData) usage(ctx context.Context) string {
	out := []string{i18n.T(ctx, "picreview.s_today", d.Used, d.PerDay)}
	if d.Stats.Waiting > 0 {
		out = append(out, i18n.T(ctx, "picreview.s_waiting", d.Stats.Waiting))
	}
	if d.Stats.Missed > 0 {
		out = append(out, i18n.T(ctx, "picreview.s_missed", d.Stats.Missed))
	}
	return sentences(ctx, out...)
}

// privacy 是图片会发给谁。站长没自己写隐私政策时，政策里已经有了。
func (d PicReviewData) privacy(ctx context.Context) string {
	s := i18n.T(ctx, "picreview.privacy", d.company(ctx))
	if d.Policy == "" {
		s = sentences(ctx, s, i18n.T(ctx, "ai.privacy_done"))
	}
	return s
}
