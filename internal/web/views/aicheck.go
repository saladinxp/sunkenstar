package views

import (
	"context"
	"strconv"
	"time"

	"sunkenstar/internal/ai"
	"sunkenstar/internal/config"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/aicheck"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// AISampleMax 是后台"试一试"最多贴多少个字。
const AISampleMax = 4000

// AIForm 是"AI 审查"页上接哪一家的表单。
type AIForm struct {
	Provider string
	URL      string
	Key      string // 只有刚填了、没存成时才有；存着的密钥从不放回页面上
	Model    string
}

// NewAIForm 按现在的设置填表单。没接过时先选中一家。
func NewAIForm(a config.AISettings, english bool) AIForm {
	f := AIForm{Provider: a.Provider, URL: a.URL, Model: a.Model}
	if f.Provider == "" {
		f.Provider = ai.DeepSeek
		if english {
			f.Provider = ai.OpenAI
		}
	}
	return f
}

// AIRulesForm 是"怎么查"的表单。
type AIRulesForm struct {
	Posts, Days, PerDay string
	Act                 string
	Notes               string
}

// NewAIRulesForm 按现在的设置填表单。
func NewAIRulesForm(a forum.AISettings) AIRulesForm {
	return AIRulesForm{Posts: strconv.Itoa(a.Posts), Days: strconv.Itoa(a.Days), PerDay: strconv.Itoa(a.PerDay), Act: a.Act, Notes: a.Notes}
}

// AITry 是"试一试"的结果。
type AITry struct {
	Text    string
	Verdict *ai.Verdict
	Err     string
}

// AIData 是后台的"AI 审查"页。
type AIData struct {
	On       bool
	Provider string // 现在接着哪家，ai.Providers 里的一个
	Company  string // 帖子发给谁
	Model    string
	Locked   []string // 用环境变量或命令行设的，这里不能改
	File     string   // 设置存在哪个文件里
	Policy   string   // 站长自己写了隐私政策时，要加进去的那一段

	Stats   forum.AIStats
	Used    int // 今天查了几条
	PerDay  int
	LastErr string // 上次没问成的原因，后来问成了就没有
	ErrAt   time.Time

	Form    AIForm
	HasKey  bool // 存着密钥，留空就是不改
	Errors  map[string]string
	Fail    string // 保存前没试成的原因
	SaveErr string // 写配置文件失败
	Done    string // 刚做完什么：tested、saved、off、rules

	Rules    AIRulesForm
	RuleErrs map[string]string
	Try      *AITry
}

// name 是图上写的服务商名字，接的是"其他"时用地址。
func (d AIData) name(ctx context.Context) string {
	if d.Provider == ai.Other || d.Provider == "" {
		return d.Company
	}
	return i18n.T(ctx, "ai.p."+d.Provider)
}

// figClass 是那张图的样式：接上了没有、插头在第几个插座上、上次问成了没有。
func (d AIData) figClass() string {
	if !d.On {
		return "is-off"
	}
	s := "is-on"
	for i, p := range ai.Providers {
		if p.Key == d.Provider {
			s += " is-k" + strconv.Itoa(i+1)
		}
	}
	if d.LastErr != "" {
		s += " is-bad"
	}
	return s
}

// aiPostAv 是图里那条帖子的头像颜色。
func aiPostAv(kind string) string {
	return map[string]string{"ok": "av-5", "ad": "av-4", "sell": "av-6"}[kind]
}

// aiWire 是从第 i 个插座到中间那口潜水钟的一根电缆，画在 700×90 的格子里。
func aiWire(i int) string {
	x := strconv.Itoa((2*i + 1) * 700 / (2 * len(ai.Providers)))
	return "M" + x + " 26V34C" + x + " 78 350 44 350 90"
}

func (d AIData) keyHint(ctx context.Context) string {
	if d.HasKey {
		return i18n.T(ctx, "mail.pass_keep")
	}
	return ""
}

// usage 是查了多少、用了多少 token。
func (d AIData) usage(ctx context.Context) string {
	out := []string{
		i18n.T(ctx, "ai.s_today", d.Used, d.PerDay),
		i18n.T(ctx, "ai.s_tokens", fmtNum(ctx, d.Stats.In), fmtNum(ctx, d.Stats.Out)),
	}
	if d.Stats.Waiting > 0 {
		out = append(out, i18n.T(ctx, "ai.s_waiting", d.Stats.Waiting))
	}
	if d.Stats.Missed > 0 {
		out = append(out, i18n.T(ctx, "ai.s_missed", d.Stats.Missed))
	}
	return sentences(ctx, out...)
}

// privacy 说清楚发出去的是什么。隐私政策是默认的那一份时，里面已经写上了。
func (d AIData) privacy(ctx context.Context) string {
	s := i18n.T(ctx, "ai.privacy", d.Company)
	if d.Policy == "" {
		s = sentences(ctx, s, i18n.T(ctx, "ai.privacy_done"))
	}
	return s
}

// aiTip 是选中一家时下面的说明：去哪拿密钥，型号留空时用哪个。
func aiTip(ctx context.Context, p ai.Provider) string {
	tip := i18n.T(ctx, "ai.p."+p.Key+"_tip")
	if p.Model != "" {
		return sentences(ctx, tip, i18n.T(ctx, "ai.tip_model", p.Model))
	}
	return tip
}

func aiSample(t *AITry) string {
	if t == nil {
		return ""
	}
	return t.Text
}

// aiTone 是"试一试"结果的颜色，和敏感词用一套。
func aiTone(kind string) string {
	switch kind {
	case ai.Spam:
		return "block"
	case ai.Rule:
		return "flag"
	}
	return "clean"
}

// ---- 先藏起来的帖子 ----

// hidden 是主题 t 的第 floor 层现在藏着（1 就是整个主题）时的情况，只有版主有（见 viewerFor）。
func (v Viewer) hidden(floor int) (forum.HiddenCheck, bool) {
	h, ok := v.Hidden[floor]
	return h, ok
}

// hiddenRemoved 表示"我的待审核"里的这一条，版主看过以后删掉了。
func hiddenRemoved(c *ent.AICheck) bool { return c.Status == aicheck.StatusRemoved }

// hiddenNote 是告诉作者为什么藏起来的那句话。
func hiddenNote(c *ent.AICheck) string {
	if c.HiddenBy == aicheck.HiddenByReports {
		return "held.reports_note"
	}
	if c.HiddenBy == aicheck.HiddenByImages {
		return "held.images_note"
	}
	return "held.ai_note"
}

// hiddenBar 表示页头下面要不要提醒"有帖子先藏起来了"。
func (p Page) hiddenBar() bool { return p.HiddenNew > 0 && !p.onPending() }
