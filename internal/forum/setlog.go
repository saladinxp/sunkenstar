package forum

import (
	"cmp"
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/user"
)

// 后台改设置也记进管理日志：哪一页、哪几项、从什么改成了什么。只有管理员看得到（见 LogFilter）。
//
// 日志里存的是代号（SetChange.Key），页面上按看的人的语言写成"注册时要验证"，见 i18n 的 setlog.<代号>（TestSetLogWords 查有没有漏写）。
// 密码、密钥只记"换了一个"，不记内容。

// SetChange 是一项设置从什么改成了什么。
type SetChange struct {
	Key  string `json:"k"`
	Of   string `json:"o,omitempty"` // 同一项有好几个时是哪一个，比如 GitHub 登录
	Kind string `json:"t,omitempty"` // 两个值怎么看，见 SetText 这几种
	Old  string `json:"a,omitempty"`
	New  string `json:"b,omitempty"`
}

// SetChange.Kind 的几种。
const (
	SetText   = ""     // 照着写
	SetDid    = "did"  // 不是改了一个值，是做了一件事：New 是加的、改的，Old 是删掉的
	SetBool   = "on"   // "1" 是开
	SetWord   = "word" // 是 i18n 的键
	SetSecret = "key"  // 密码、密钥：只有"1"（有）和空的
	SetLong   = "long" // 很长的，或者说不清的：只有"1"（有）和空的
	SetList   = "list" // 名单：Old 是去掉的、New 是加上的，一行一个
	SetTime   = "time" // RFC3339
)

// maxSetValue 是一个值最多记多少个字，maxSetItems 是名单最多记几个。
const (
	maxSetValue = 200
	maxSetItems = 8
)

// SetDiff 逐项比较两份设置（同一种结构），返回不一样的几项。代号是 prefix 加上字段的 json 名字（没有的用小写的字段名）。
// 字段上可以用 log 标签说明怎么记：- 是不记，secret 是密钥，long 是只说改了，word:xxx. 是选项（i18n 的键是 xxx. 加上值，word:xxx.|yyy 是空着时当作 yyy）。
func SetDiff(prefix string, old, now any) []SetChange {
	a, b := reflect.ValueOf(old), reflect.ValueOf(now)
	var out []SetChange
	for i := range a.NumField() {
		f := a.Type().Field(i)
		how := f.Tag.Get("log")
		if !f.IsExported() || how == "-" {
			continue
		}
		c, ok := setChange(how, a.Field(i).Interface(), b.Field(i).Interface())
		if ok {
			c.Key = prefix + "." + setName(f)
			out = append(out, c)
		}
	}
	return out
}

// setName 是一项设置在代号里的名字。
func setName(f reflect.StructField) string {
	if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name != "" {
		return name
	}
	return strings.ToLower(f.Name)
}

func setChange(how string, old, now any) (c SetChange, ok bool) {
	word, isWord := strings.CutPrefix(how, "word:")
	switch old := old.(type) {
	case bool:
		return OnOff("", old, now.(bool)), old != now
	case int:
		return SetChange{Old: strconv.Itoa(old), New: strconv.Itoa(now.(int))}, old != now
	case time.Time:
		now := now.(time.Time)
		return SetChange{Kind: SetTime, Old: setTime(old), New: setTime(now)}, !old.Equal(now)
	case []string:
		return ListChange("", old, now.([]string))
	case []WordSub:
		return ListChange("", strings.Split(WordSubText(old), "\n"), strings.Split(WordSubText(now.([]WordSub)), "\n"))
	case []SiteLink:
		return ListChange("", linkTexts(old), linkTexts(now.([]SiteLink)))
	}
	a, b := reflect.ValueOf(old), reflect.ValueOf(now)
	switch {
	case reflect.DeepEqual(old, now):
		return c, false
	case how == "secret":
		c.Kind = SetSecret
	case how == "long" || a.Kind() != reflect.String:
		c.Kind = SetLong
	case isWord:
		word, empty, _ := strings.Cut(word, "|")
		key := func(v string) string {
			if v = cmp.Or(v, empty); v == "" {
				return ""
			}
			return word + v
		}
		return SetChange{Kind: SetWord, Old: key(a.String()), New: key(b.String())}, true
	default:
		return SetChange{Old: a.String(), New: b.String()}, true
	}
	if !a.IsZero() {
		c.Old = "1"
	}
	if !b.IsZero() {
		c.New = "1"
	}
	return c, true
}

// OnOff 是一个开关从 old 变成 now。
func OnOff(key string, old, now bool) SetChange {
	c := SetChange{Key: key, Kind: SetBool}
	if old {
		c.Old = "1"
	}
	if now {
		c.New = "1"
	}
	return c
}

// filled 是很长的内容记进日志时的样子：有就是"1"。
func filled(v string) string {
	if v == "" {
		return ""
	}
	return "1"
}

func setTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func linkTexts(ls []SiteLink) []string {
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = l.Text + " " + l.URL
	}
	return out
}

// ListChange 比较两份名单：去掉了哪些、加上了哪些。只是换了顺序的记成"改了"。
func ListChange(key string, old, now []string) (SetChange, bool) {
	old, now = slices.DeleteFunc(slices.Clone(old), isBlank), slices.DeleteFunc(slices.Clone(now), isBlank)
	if slices.Equal(old, now) {
		return SetChange{}, false
	}
	gone := slices.DeleteFunc(slices.Clone(old), func(v string) bool { return slices.Contains(now, v) })
	added := slices.DeleteFunc(slices.Clone(now), func(v string) bool { return slices.Contains(old, v) })
	if len(gone)+len(added) == 0 {
		return SetChange{Key: key, Kind: SetLong, Old: "1", New: "1"}, true
	}
	return SetChange{Key: key, Kind: SetList, Old: setItems(gone), New: setItems(added)}, true
}

func isBlank(v string) bool { return v == "" }

// setItems 把名单写成一行一个，太多的最后写还有几个。
func setItems(list []string) string {
	if n := len(list) - maxSetItems; n > 0 {
		list = append(slices.Clone(list[:maxSetItems]), "+"+strconv.Itoa(n))
	}
	return strings.Join(list, "\n")
}

// encodeChanges 把改动写成日志的说明。太长时先把值截短，还不行就丢掉后面几项。
func encodeChanges(ch []SetChange) string {
	const most = 4000
	for _, n := range []int{maxSetValue, 60, 20} {
		cut := slices.Clone(ch)
		for i := range cut {
			cut[i].Old, cut[i].New = excerpt(cut[i].Old, n), excerpt(cut[i].New, n)
		}
		if b, err := json.Marshal(cut); err == nil && len(b) <= most {
			return string(b)
		}
	}
	if len(ch) > 1 {
		return encodeChanges(ch[:len(ch)/2])
	}
	return ""
}

// LogChanges 读出一条日志里的改动，不是这种日志、或者读不懂时是空的。
func LogChanges(l *ent.ModLog) []SetChange {
	switch l.Action {
	case modlog.ActionSetting, modlog.ActionBoardEdit:
	default:
		return nil
	}
	var ch []SetChange
	_ = json.Unmarshal([]byte(l.Detail), &ch)
	return ch
}

// saveSettings 在一个事务里存几个设置（kv 是键、值、键、值……），把改了的几项记进管理日志。page 是后台的哪一页（菜单里的 Key）。
func (s *Service) saveSettings(ctx context.Context, actor *ent.User, page string, ch []SetChange, kv ...string) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	var keys []string
	for i := 0; i+1 < len(kv); i += 2 {
		keys = append(keys, kv[i])
	}
	if err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockSettings(ctx, tx, keys...); err != nil { // 一次锁好，先后才都一样
			return err
		}
		for i := 0; i+1 < len(kv); i += 2 {
			if err := s.putSetting(ctx, tx, kv[i], kv[i+1]); err != nil {
				return err
			}
		}
		return s.logSetting(ctx, tx, actor, page, ch)
	}); err != nil {
		return err
	}
	for i := 0; i+1 < len(kv); i += 2 {
		s.forgetSetting(kv[i])
	}
	return nil
}

func (s *Service) logSetting(ctx context.Context, tx *ent.Tx, actor *ent.User, page string, ch []SetChange) error {
	if len(ch) == 0 || actor.ID == 0 { // 没有编号的不是站里的人：安装向导、测试
		return nil
	}
	return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionSetting, subject: page, detail: encodeChanges(ch), whole: true})
}

// LogSetting 记一笔不在 settings 表里的设置（配置文件里的、外接应用、接口令牌……），page 是后台的哪一页。没有改动就不记。
func (s *Service) LogSetting(ctx context.Context, actor *ent.User, page string, ch ...SetChange) error {
	if len(ch) == 0 {
		return nil
	}
	return s.tx(ctx, func(tx *ent.Tx) error { return s.logSetting(ctx, tx, actor, page, ch) })
}

// ---- 版块 ----

type byKey struct{}

// By 说明接下来的操作是谁做的。改版块、分区和标签时用，带着的才记进管理日志。
func By(ctx context.Context, u *ent.User) context.Context { return context.WithValue(ctx, byKey{}, u) }

// logBy 按 By 说的人记一条日志，没说是谁就不记（安装向导、种子数据、导入）。
func (s *Service) logBy(ctx context.Context, tx *ent.Tx, l modLog) error {
	u, _ := ctx.Value(byKey{}).(*ent.User)
	if u == nil {
		return nil
	}
	return s.writeLog(ctx, tx, u, l)
}

// boardFacts 是改版块时要记的几项。
type boardFacts struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Color       string   `json:"color" log:"word:admin.color."`
	Icon        string   `json:"icon" log:"long"`
	Position    int      `json:"position"`
	Section     string   `json:"section"`
	Anonymous   bool     `json:"anonymous"`
	Help        bool     `json:"help"`
	ReplyToView bool     `json:"reply_to_view"`
	Trade       bool     `json:"trade"`
	View        string   `json:"view" log:"word:access.opt_"`
	Thread      string   `json:"thread" log:"word:access.opt_"`
	Reply       string   `json:"reply" log:"word:access.opt_"`
	MinLevel    int      `json:"min_level"`
	MinDays     int      `json:"min_days"`
	Hours       string   `json:"hours" log:"long"`
	Tags        []string `json:"tags"`
	TagsMust    bool     `json:"tags_must"`
}

func boardFactsOf(b *ent.Board, section string) boardFacts {
	f := boardFacts{
		Name: b.Name, Description: b.Description, Color: b.Color, Icon: b.Icon, Position: b.Position, Section: section,
		Anonymous: b.Anonymous, Help: b.Help, ReplyToView: b.ReplyToView, Trade: b.Trade,
		View: string(b.ViewAccess), Thread: string(b.ThreadAccess), Reply: string(b.ReplyAccess),
		MinLevel: b.MinLevel, MinDays: b.MinDays, Hours: b.Hours,
	}
	ts := TagsOf(b)
	f.TagsMust = ts.Must
	for _, t := range ts.List {
		f.Tags = append(f.Tags, t.Name)
	}
	return f
}

// logBoard 记一次改版块，没有改动就不记。
func (s *Service) logBoard(ctx context.Context, tx *ent.Tx, old, now *ent.Board) error {
	if ctx.Value(byKey{}) == nil {
		return nil
	}
	name := func(id int) string {
		if id == 0 {
			return ""
		}
		if x, err := tx.Section.Get(ctx, id); err == nil {
			return x.Name
		}
		return "#" + strconv.Itoa(id)
	}
	from := name(old.SectionID)
	to := from
	if now.SectionID != old.SectionID {
		to = name(now.SectionID)
	}
	ch := SetDiff("board", boardFactsOf(old, from), boardFactsOf(now, to))
	if len(ch) == 0 {
		return nil
	}
	return s.logBy(ctx, tx, modLog{action: modlog.ActionBoardEdit, subject: now.Name, detail: encodeChanges(ch), whole: true})
}
