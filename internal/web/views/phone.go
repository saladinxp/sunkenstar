package views

import "net/url"

// PhonePath 是手机号那几页的地址：link 是在账号设置里绑定，不然是登录。
func PhonePath(link bool) string {
	if link {
		return "/settings/phone"
	}
	return "/login/phone"
}

// PhoneData 是填手机号的页面。
type PhoneData struct {
	Link    bool   // 登录了的人来绑定
	Next    string // 登录以后去哪
	Phone   string // 刚才填的
	Current string // 绑定时：现在绑的是哪个（打了码），没有时为空
	Errors  map[string]string
}

// Title 是页面标题的文案键。
func (d PhoneData) Title() string {
	if d.Link {
		return "phone.link_heading"
	}
	return "phone.heading"
}

// PhoneCodeData 是填短信验证码的页面。
type PhoneCodeData struct {
	Link   bool
	Next   string
	Phone  string // 发到哪了，写全，好看看有没有填错
	Wait   int    // 还有几秒才能再发一条
	Sent   bool   // 刚又发了一条
	Errors map[string]string
}

// SMSData 是管理页"短信登录"区块。
type SMSData struct {
	On       bool
	Provider string // 见 sms.Providers
	Sign     string
	Template string

	Used, Limit int    // 今天发了几条、一天最多几条
	LimitInput  string // 刚才填的、没存上的上限
	Saved       bool
	Errors      map[string]string

	Tested    bool   // 刚发了一条试试（没开脚本时整页回来）
	TestErr   string // 没发出去的原因
	TestPhone string

	Conf ConfForm
}

// LimitValue 是"每天最多发几条"输入框里的值。
func (d SMSData) LimitValue() string {
	if d.LimitInput != "" {
		return d.LimitInput
	}
	return itoa(d.Limit)
}

// phoneChangeURL 是"换个号码"：回到填手机号那一页。
func phoneChangeURL(link bool, next string) string {
	if link || next == "" || next == "/" {
		return PhonePath(link)
	}
	return PhonePath(link) + "?next=" + url.QueryEscape(next)
}
