package views

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// AppCard 是画一张外接应用的卡片要的东西（见 web 包 cards.go）。
type AppCard struct {
	*forum.CardView
	Zone     *time.Location // 站点的时区，写约在什么时候用
	LoggedIn bool
	CanTake  bool // 能从帖子里拿掉
	Down     bool // 应用没有回应：画成灰的，要问它的按钮收起来
	Fresh    bool // 刚按出来的结果，读屏软件念一声
	Preview  bool // 后台里看个样子，按钮点不动

	State   string           // 按了以后不是平时的样子，见下面几种
	Press   forum.CardButton // 按的是哪个：问同意、再试一次时接着按它
	Key     string           // 这次点击的编号
	Sent    bool             // 话送到了，只是没听到回话
	Coins   bool             // 这个应用动得了他的星砂，要说扣没扣
	Charged int              // 这次扣了多少

	Need, Have int // 星砂不够：要多少，有多少
	CanCheckin bool
}

const (
	CardAsk    = "ask"    // 第一次用，先问一声
	CardPoor   = "poor"   // 星砂不够
	CardFail   = "fail"   // 应用没有回应
	CardHidden = "hidden" // 刚收起来
	CardGone   = "gone"   // 问的时候被拿掉了
)

// CardNotices 是账号设置里动了应用的卡片以后说的话，键是地址里的 ?app=。
var CardNotices = map[string]string{
	"hidden": "card.hidden_done", "shown": "card.shown_done", "card_on": "grant.card_on_done", "card_off": "grant.card_off_done",
}

// Find 找看的人按得到的那个按钮，或者选项。
func (c *AppCard) Find(id string) (forum.CardButton, bool) {
	if c.Card == nil || id == "" {
		return forum.CardButton{}, false
	}
	for _, b := range c.Buttons() {
		if b.Asks() && b.ID == id {
			return b, true
		}
	}
	for _, o := range c.Card.Options {
		if o.Asks() && o.ID == id {
			return forum.CardButton{ID: o.ID, Text: o.Text}, true
		}
	}
	return forum.CardButton{}, false
}

// asleep 是现在按了也没用：应用没回应，或者太久没更新。
func (c *AppCard) asleep() bool { return c.Down || c.Stale || c.State == CardFail }

func (c *AppCard) class() string {
	color := ""
	if c.Card != nil {
		color = c.Card.Color
	}
	if color == "" {
		color = forum.Palette[c.App.ID%len(forum.Palette)]
	}
	out := "today-card xa " + boardVar(color)
	if c.Place == forum.PlaceThread {
		out += " xa-post"
		if c.Card != nil && (c.Card.Image != "" || c.Card.Time != nil) && c.State != CardHidden {
			out += " xa-two"
		}
	}
	if c.asleep() {
		out += " off"
	}
	return out
}

func (c *AppCard) title() string {
	if c.Card != nil && c.Card.Title != "" {
		return c.Card.Title
	}
	return c.App.Name
}

// icon 没写时用应用名字的头一个字。
func (c *AppCard) icon() string {
	if c.Card == nil {
		return ""
	}
	return c.Card.Icon
}

func (c *AppCard) url(act string) string {
	u := "/apps/cards/" + itoa(c.ID)
	if act != "" {
		u += "/" + act
	}
	return u
}

func appAboutURL(a *ent.App) string { return "/apps/" + itoa(a.ID) }

// hides 说明菜单里放不放"不想看到它"：登录了才记得住。
func (c *AppCard) hides() bool { return c.LoggedIn && !c.Preview }

// whenURL 是约的那个时间，换成站点的时区。
func (c *AppCard) when() time.Time {
	t := *c.Card.Time
	if c.Zone != nil {
		t = t.In(c.Zone)
	}
	return t
}

func whenTop(ctx context.Context, t time.Time) string {
	week := i18n.T(ctx, "hours.day_"+itoa(int(t.Weekday()))+"s")
	if isEN(ctx) {
		return t.Format("Jan") + " · " + week
	}
	return t.Format("1月") + " · " + week
}

// peopleText 是头像后面的字，应用没写就列名字。
func (c *AppCard) peopleText(ctx context.Context) string {
	if c.Card.PeopleBy != "" {
		return c.Card.PeopleBy
	}
	var out []string
	for _, u := range c.People {
		out = append(out, u.Username)
	}
	return strings.Join(out, i18n.T(ctx, "hook.sep"))
}

// seatName 是座位下面的名字。
func seatName(ctx context.Context, s forum.CardSeatView) string {
	switch {
	case s.Me:
		return i18n.T(ctx, "card.you")
	case s.User != nil:
		return s.User.Username
	case s.Taken:
		return i18n.T(ctx, "card.someone")
	}
	return i18n.T(ctx, "card.empty")
}

// optionLetter 是选项前面的 A B C D。
func optionLetter(i int) string { return string(rune('A' + i)) }

func percentOf(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

// cardSeg 是一行字里的一段：平常的、**粗的**、==亮的==。
type cardSeg struct {
	Text       string
	Bold, Gold bool
}

var cardMark = regexp.MustCompile(`\*\*(.+?)\*\*|==(.+?)==`)

func cardSegs(line string) []cardSeg {
	var out []cardSeg
	at := 0
	for _, m := range cardMark.FindAllStringSubmatchIndex(line, -1) {
		if m[0] > at {
			out = append(out, cardSeg{Text: line[at:m[0]]})
		}
		if m[2] >= 0 {
			out = append(out, cardSeg{Text: line[m[2]:m[3]], Bold: true})
		} else {
			out = append(out, cardSeg{Text: line[m[4]:m[5]], Gold: true})
		}
		at = m[1]
	}
	if at < len(line) {
		out = append(out, cardSeg{Text: line[at:]})
	}
	return out
}

func cardLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// away 说明链接是去别的网站：新开一页，不把论坛换掉。
func away(link string) bool { return !strings.HasPrefix(link, "/") }

// CardWhy 是应用没答好的原因，给站长和写应用的人看。卡片不对的带着是哪一处。
func CardWhy(ctx context.Context, why string) string {
	if rest, ok := strings.CutPrefix(why, "card.why_card"+i18n.ArgSep); ok {
		field, msg, _ := strings.Cut(rest, i18n.ArgSep)
		return i18n.T(ctx, "card.why_card", field, i18n.T(ctx, msg))
	}
	return i18n.T(ctx, why)
}

// PlaceData 是楼主选放哪个应用的那一页。
type PlaceData struct {
	Thread *ent.Thread
	Apps   []*ent.App
	Grants map[int]*ent.AppGrant
	At     int // 刚才选的
	Failed bool
}

// AppAbout 是"它能做什么"那一页。
type AppAbout struct {
	App   *ent.App
	Grant *ent.AppGrant // 看的人同意过什么，没同意过是 nil
	Site  string
}

// AppFace 是后台一个应用右边的预览。
type AppFace struct {
	Card  *AppCard // 还没发过是 nil
	Why   string
	WhyAt time.Time
}

// face 是露面的设置里现在填着的。
func (d AppsData) face(a *ent.App) forum.FaceInput {
	if d.FaceAt == a.ID {
		return d.Face
	}
	return forum.FaceInput{Places: forum.AppPlaces(a), Audience: a.Audience, Pos: a.HomePos, URL: a.CardURL}
}

func (d AppsData) faceErr(ctx context.Context, id int, field string) string {
	if d.FaceAt != id {
		return ""
	}
	return errText(ctx, d.Errors, field)
}

func hasPlace(in forum.FaceInput, k string) bool { return slices.Contains(in.Places, k) }

// rowClass 是个人主页上一行的颜色。
func (c *AppCard) rowClass() string {
	color := c.Card.Color
	if color == "" {
		color = forum.Palette[c.App.ID%len(forum.Palette)]
	}
	return boardVar(color)
}

func placeURL(id int) string { return "/t/" + itoa(id) + "/card" }

func freshRole(fresh bool) string {
	if fresh {
		return "status"
	}
	return "group"
}
