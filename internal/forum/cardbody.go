package forum

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/i18n"
)

// 外接应用的一张卡片里有什么。应用只给字、数和图，论坛照自己的样子画出来：没有 HTML，没有样式，没有脚本。
//
// 每一样都可以不写，写了的从上到下就按 Card 里的顺序排。上限按画出来放得下定的，超了整张不收，
// 告诉应用是哪一样：悄悄截掉的话，写应用的人看不出来。

// Card 是一张卡片的内容。
type Card struct {
	Title string `json:"title,omitempty"`
	Icon  string `json:"icon,omitempty"`  // 见 CardIcons
	Color string `json:"color,omitempty"` // 见 Palette
	Tag   string `json:"tag,omitempty"`   // 标题右边的小字，比如"第 86 题"
	Live  bool   `json:"live,omitempty"`  // 小字前面一颗绿点：开着、进行中

	Image string     `json:"image,omitempty"` // 传到论坛里的图
	Time  *time.Time `json:"time,omitempty"`  // 约在什么时候，画成日历的一页。和 Image 只能有一样

	Question string       `json:"question,omitempty"`
	Number   *CardNumber  `json:"number,omitempty"`
	Options  []CardOption `json:"options,omitempty"`
	Seats    []CardSeat   `json:"seats,omitempty"`
	Text     string       `json:"text,omitempty"`   // 几行字，**粗**，==亮==
	People   []int        `json:"people,omitempty"` // 几个人的头像，用户编号
	PeopleBy string       `json:"people_text,omitempty"`
	Buttons  []CardButton `json:"buttons,omitempty"`
	Hint     string       `json:"hint,omitempty"` // 按钮下面的小字
}

// CardNumber 是一个大数字，前后各能带几个字，下面能带一条进度。
type CardNumber struct {
	Before  string `json:"before,omitempty"`
	Value   string `json:"value"`
	After   string `json:"after,omitempty"`
	Percent *int   `json:"percent,omitempty"`
	Win     bool   `json:"win,omitempty"` // 赢了：画成金色
}

// CardOption 是选项里的一个。没有百分比时能点，点了和按钮一样；有百分比时是结果，点不了。
type CardOption struct {
	ID      string `json:"id,omitempty"`
	Text    string `json:"text"`
	Percent *int   `json:"percent,omitempty"`
	Right   bool   `json:"right,omitempty"`  // 对的那个
	Picked  bool   `json:"picked,omitempty"` // 他选的那个
}

// CardSeat 是一个座位，MemberID 是 0 时空着。
type CardSeat struct {
	MemberID int    `json:"member_id,omitempty"`
	Text     string `json:"text,omitempty"`
}

// CardButton 是一个按钮。Link 是去一个地方，Copy 是复制一段字，都没有时点了去问应用。
type CardButton struct {
	ID    string `json:"id,omitempty"`
	Text  string `json:"text"`
	Note  string `json:"note,omitempty"` // 跟在后面的小字，比如"5 星砂"
	Busy  string `json:"busy,omitempty"` // 点了以后等着的时候写什么
	Link  string `json:"link,omitempty"`
	Copy  string `json:"copy,omitempty"`
	Quiet bool   `json:"quiet,omitempty"` // 不抢眼的那种
	For   string `json:"for,omitempty"`   // 只给谁看，见 CardFor…
}

// 按钮只给谁看：在座位或者头像里的、不在里面的、把卡片放进帖子的楼主。空的是都给看。
const (
	CardForIn    = "in"
	CardForOut   = "out"
	CardForOwner = "owner"
)

const (
	maxCardJSON    = 8 << 10
	maxCardTitle   = 20
	maxCardTag     = 12
	maxCardText    = 160
	maxCardLines   = 4
	maxCardNumber  = 12
	maxCardAround  = 16
	maxCardOptions = 6
	maxCardOption  = 30
	maxCardSeats   = 8
	maxCardSeat    = 8
	maxCardPeople  = 5
	maxCardButtons = 3
	maxCardButton  = 14
	maxCardCopy    = 300
	maxCardID      = 40
)

// CardIcons 是卡片能用的图标：版块的那些，加上几个应用常用的。
var CardIcons = append(slices.Clone(BoardIcons), "wheel", "cube", "trophy", "ticket", "calendar", "dice")

var cardIDRe = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,40}$`)

// CardID 说明 id 能不能当按钮的名字。
func CardID(id string) bool { return cardIDRe.MatchString(id) }

// cardErr 收集哪里不对，键是 card.buttons[0].text 这样的，写应用的人一看就知道是哪一处。
type cardErr struct{ fe FormError }

func (e cardErr) set(at, key string) {
	if _, ok := e.fe[at]; !ok {
		e.fe[at] = key
	}
}

// line 收拾一行字，太长了记下来。
func (e cardErr) line(at string, s *string, most int) {
	*s = oneLine(*s)
	if utf8.RuneCountInString(*s) > most {
		e.set(at, withN("err.card_long", most))
	}
}

func (e cardErr) percent(at string, p *int) {
	if p != nil && (*p < 0 || *p > 100) {
		e.set(at, "err.card_percent")
	}
}

// ParseCard 读应用给的一张卡片，不对时返回 FormError，键是哪一样。a 用来看链接是不是去它自己的网站。
// 图片只看是不是论坛里的地址，有没有这张图由调用的人查。
func ParseCard(a *ent.App, raw []byte) (*Card, error) {
	if len(raw) > maxCardJSON {
		return nil, FormError{"card": withN("err.card_big", maxCardJSON>>10)}
	}
	c := &Card{}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields() // 写错名字的要说，不然应用以为发上来了
	if err := dec.Decode(c); err != nil {
		return nil, FormError{"card": i18n.With("err.card_json", cardJSONErr(err))}
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, FormError{"card": i18n.With("err.card_json", "one object only")}
	}
	if fe := c.check(a); len(fe) > 0 {
		return nil, fe
	}
	return c, nil
}

// cardJSONErr 是读 JSON 出的错，只留要紧的那半句：给写应用的人看，所以是英文。
func cardJSONErr(err error) string {
	var te *json.UnmarshalTypeError
	if errors.As(err, &te) {
		return fmt.Sprintf("%s: expected %s, got %s", te.Field, te.Type, te.Value)
	}
	return strings.TrimPrefix(err.Error(), "json: ")
}

func (c *Card) check(a *ent.App) FormError {
	e := cardErr{FormError{}}
	e.line("card.title", &c.Title, maxCardTitle)
	e.line("card.tag", &c.Tag, maxCardTag)
	e.line("card.question", &c.Question, maxCardText)
	e.line("card.people_text", &c.PeopleBy, maxCardOption)
	e.line("card.hint", &c.Hint, maxCardOption)
	if c.Icon != "" && !slices.Contains(CardIcons, c.Icon) {
		e.set("card.icon", "err.card_icon")
	}
	if c.Color != "" && !slices.Contains(Palette, c.Color) {
		e.set("card.color", "err.card_color")
	}
	if c.Image != "" && c.Time != nil {
		e.set("card.time", "err.card_one")
	}
	if len(c.Image) > 1000 {
		e.set("card.image", "err.card_image")
	}
	c.checkText(e)
	if n := c.Number; n != nil {
		e.line("card.number.before", &n.Before, maxCardAround)
		e.line("card.number.value", &n.Value, maxCardNumber)
		e.line("card.number.after", &n.After, maxCardAround)
		e.percent("card.number.percent", n.Percent)
		if n.Value == "" {
			e.set("card.number.value", "err.card_empty")
		}
	}
	c.checkOptions(e)
	if len(c.Seats) > maxCardSeats {
		e.set("card.seats", withN("err.card_many", maxCardSeats))
	}
	for i := range c.Seats {
		e.line(fmt.Sprintf("card.seats[%d].text", i), &c.Seats[i].Text, maxCardSeat)
	}
	if len(c.People) > maxCardPeople {
		e.set("card.people", withN("err.card_many", maxCardPeople))
	}
	c.checkButtons(e, a)
	if len(e.fe) == 0 && c.Asks() && a.CardURL == "" {
		e.set("card.buttons", "err.card_no_url")
	}
	if len(e.fe) == 0 && c.Title == "" && c.Text == "" && c.Question == "" && c.Number == nil {
		e.set("card", "err.card_blank")
	}
	return e.fe
}

func (c *Card) checkText(e cardErr) {
	var lines []string
	for _, l := range strings.Split(c.Text, "\n") {
		if l = oneLine(l); l != "" {
			lines = append(lines, l)
		}
	}
	c.Text = strings.Join(lines, "\n")
	switch {
	case len(lines) > maxCardLines:
		e.set("card.text", withN("err.card_lines", maxCardLines))
	case utf8.RuneCountInString(c.Text) > maxCardText:
		e.set("card.text", withN("err.card_long", maxCardText))
	}
}

func (c *Card) checkOptions(e cardErr) {
	if len(c.Options) > maxCardOptions {
		e.set("card.options", withN("err.card_many", maxCardOptions))
	}
	for i := range c.Options {
		o, at := &c.Options[i], fmt.Sprintf("card.options[%d]", i)
		e.line(at+".text", &o.Text, maxCardOption)
		e.percent(at+".percent", o.Percent)
		if o.Text == "" {
			e.set(at+".text", "err.card_empty")
		}
		if o.Percent == nil && !CardID(o.ID) {
			e.set(at+".id", withN("err.card_id", maxCardID))
		}
	}
}

func (c *Card) checkButtons(e cardErr, a *ent.App) {
	if len(c.Buttons) > maxCardButtons {
		e.set("card.buttons", withN("err.card_many", maxCardButtons))
	}
	for i := range c.Buttons {
		b, at := &c.Buttons[i], fmt.Sprintf("card.buttons[%d]", i)
		e.line(at+".text", &b.Text, maxCardButton)
		e.line(at+".note", &b.Note, maxCardButton)
		e.line(at+".busy", &b.Busy, maxCardButton)
		if b.Text == "" {
			e.set(at+".text", "err.card_empty")
		}
		if utf8.RuneCountInString(b.Copy) > maxCardCopy {
			e.set(at+".copy", withN("err.card_long", maxCardCopy))
		}
		if b.Link = strings.TrimSpace(b.Link); len(b.Link) > 1000 || !appLink(a, b.Link) {
			e.set(at+".link", "err.app_link")
		}
		if b.For != "" && b.For != CardForIn && b.For != CardForOut && b.For != CardForOwner {
			e.set(at+".for", "err.card_for")
		}
		if b.Asks() && !CardID(b.ID) {
			e.set(at+".id", withN("err.card_id", maxCardID))
		}
	}
}

// Asks 说明按下去要去问应用。
func (b CardButton) Asks() bool { return b.Link == "" && b.Copy == "" }

// Asks 说明卡片上有没有要去问应用的地方。
func (c *Card) Asks() bool {
	return slices.ContainsFunc(c.Buttons, CardButton.Asks) || slices.ContainsFunc(c.Options, CardOption.Asks)
}

// Asks 说明点了这个选项要去问应用：有百分比的是结果，点不了。
func (o CardOption) Asks() bool { return o.Percent == nil }

// memberIDs 是卡片上写到的用户。
func (c *Card) memberIDs() []int {
	ids := slices.Clone(c.People)
	for _, x := range c.Seats {
		if x.MemberID > 0 {
			ids = append(ids, x.MemberID)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// encode 写成库里存的样子。
func (c *Card) encode() (string, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(c)
	return strings.TrimSpace(b.String()), err
}
