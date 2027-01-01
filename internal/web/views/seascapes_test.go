package views

import (
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

// 会员页画成哪一种：看的是会员到哪天，按站点时区的日子算。
func TestVIPSky(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *ent.User { u := now.Add(d); return &ent.User{VipUntil: &u} }
	d := VIPData{Now: now}
	for name, c := range map[string]struct {
		u    *ent.User
		want vipSky
	}{
		"没登录":   {nil, skyNone},
		"没开通":   {&ent.User{}, skyNone},
		"还有一个月": {at(30 * 24 * time.Hour), skyOn},
		"明天到期":  {at(13 * time.Hour), skyOn},
		"今天到期":  {at(2 * time.Hour), skyLast},
		"过期了":   {at(-time.Hour), skyOver},
		"一直有效":  {at(forum.MaxVIPDays * 24 * time.Hour), skyLong},
	} {
		if got := d.sky(t.Context(), c.u); got != c.want {
			t.Errorf("%s：画成 %q，应该是 %q", name, got, c.want)
		}
	}
	if got := d.how(); got != "" {
		t.Errorf("没有能换的也没有说明时不该有按钮，得到 %q", got)
	}
	d.Set.About = "找站长"
	if got := d.how(); got != "#about" {
		t.Errorf("只有说明时看说明，得到 %q", got)
	}
	d.Shop.Rows = make([]forum.ShopRow, 1)
	if got := d.how(); got != "#get" {
		t.Errorf("有能换的时去换，得到 %q", got)
	}
}

// 舷窗里这台总在最前面，最多三扇，剩下的排在下面；一台都不能少。
func TestPorts(t *testing.T) {
	d := SettingsData{Device: 4}
	for _, id := range []int{1, 2, 3, 4, 5} {
		d.Devices = append(d.Devices, &ent.Session{ID: id})
	}
	top, more := d.ports()
	var got []int
	for _, x := range append(top, more...) {
		got = append(got, x.ID)
	}
	if len(top) != 3 || len(got) != 5 || got[0] != 4 || got[1] != 1 || got[4] != 5 {
		t.Errorf("排成了 %v，舷窗 %d 扇", got, len(top))
	}
	if top, more = (SettingsData{Devices: d.Devices[:1]}).ports(); len(top) != 1 || len(more) != 0 {
		t.Errorf("只有一台时：%d 扇，剩 %d 台", len(top), len(more))
	}
}

// 图上画的是词表里的第一个词；没写换成什么的，显示同样多的"＊"。
func TestFirstWord(t *testing.T) {
	for _, c := range []struct{ name, text, from, to string }{
		{"block", "", "", ""},
		{"block", "# 注释\n\n 代开  发票 \n别的", "代开 发票", ""},
		{"replace", "草泥马\n卧槽=我去", "草泥马", "＊＊＊"},
		{"replace", "卧槽 = 我去", "卧槽", "我去"},
		{"replace", "=空的", "", ""},
	} {
		if from, to := (wordList{Name: c.name, Text: c.text}).first(); from != c.from || to != c.to {
			t.Errorf("%q：画的是 %q、%q，应该是 %q、%q", c.text, from, to, c.from, c.to)
		}
	}
}

// "谁在寄邮件"认得常用的那几家，不认得的写服务器。
func TestMailBy(t *testing.T) {
	for server, want := range map[string]string{"smtp.qq.com:465": "QQ 邮箱", "SMTP.qq.com:465": "QQ 邮箱", "mail.example.com:587": "mail.example.com", "[::1]:25": "[::1]"} {
		if got := (MailData{Server: server}).by(t.Context()); got != want {
			t.Errorf("%s：%q，应该是 %q", server, got, want)
		}
	}
}

// 勋章页选中的是哪一枚：地址里说的、刚动过的、第一枚。
func TestBadgePick(t *testing.T) {
	items := []forum.Badge{{Site: 3}, {Site: 7}}
	for _, c := range []struct{ open, at, want int }{{0, 0, 3}, {7, 3, 7}, {9, 7, 7}, {0, 7, 7}, {9, 9, 3}} {
		d := SiteBadgesData{Items: items, Open: c.open, At: c.at}
		if d.Pick(); d.Open != c.want {
			t.Errorf("open=%d at=%d：选中 %d，应该是 %d", c.open, c.at, d.Open, c.want)
		}
	}
	d := SiteBadgesData{Open: 5}
	if d.Pick(); d.Open != 0 || d.view() != "new" {
		t.Errorf("一枚都没有时：选中 %d，%q", d.Open, d.view())
	}
}
