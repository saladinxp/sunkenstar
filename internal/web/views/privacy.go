package views

import (
	"context"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

// dataManifest 是设置页"我的数据"一节列的打包清单：一类东西、ZIP 里对应的文件。
var dataManifest = []struct{ Key, Files string }{
	{"data.m_account", "account"},
	{"data.m_posts", "threads · posts · comments"},
	{"data.m_messages", "messages"},
	{"data.m_drafts", "drafts"},
	{"data.m_reactions", "reactions · votes · bets"},
	{"data.m_follow", "bookmarks · watches · following · blocking"},
	{"data.m_progress", "checkins · exp · coins · badges"},
	{"data.m_logins", "logins · sessions"},
	{"data.m_uploads", "uploads/"},
}

// userAv 是 u 头像的 class（不带头像框）：传过头像的加 av-pic，注销了的人是一个空心的灰圈。
func userAv(u *ent.User) string {
	if forum.IsDeleted(u) {
		return "av av-gone"
	}
	c := avatarClass(authorName(u))
	if u != nil && u.Avatar != "" {
		c += " av-pic"
	}
	return c
}

// userGlyph 是 u 头像里的字（传过头像的显示图片，见 face）；注销了的人没有字。
func userGlyph(u *ent.User) string {
	if forum.IsDeleted(u) {
		return ""
	}
	return initial(authorName(u))
}

// UserName 是给处理函数用的 userName（页面标题之类）。
func UserName(ctx context.Context, u *ent.User) string { return userName(ctx, u) }

// PolicyData 是隐私政策、用户协议页。
type PolicyData struct {
	Name    string // forum.PolicyPrivacy 或 forum.PolicyTerms
	HTML    string // 渲染好的正文
	Default bool   // 用的是自带的默认文本
}

// PoliciesData 是后台的"隐私和条款"页。
type PoliciesData struct {
	Rows   []PolicyRow
	Saved  string            // 刚保存的是哪一页
	Errors map[string]string // 出错的那一页的错误（"body" → 文案键）
	At     string            // Errors 属于哪一页
}

// PolicyRow 是后台的一页条款：现在存的（或者刚才填了没存上的）Markdown。
type PolicyRow struct {
	Name    string
	Body    string
	Default string // 自带的默认文本（按后台的语言，填好了站名），"用默认文本起稿"按钮把它填进输入框
}

// policyURL 是条款页的地址。
func policyURL(name string) string { return "/" + name }

// policyChip 是条款页标题上面的小字。
func policyChip(name string) string {
	if name == forum.PolicyTerms {
		return "TERMS"
	}
	return "PRIVACY"
}
