package markdown

import "strings"

// EscapeText 让一段纯文字放进 Markdown 里还是原样：标点前面都加上反斜杠，不会变成格式、表情、@ 或者链接。
// 换行变成空格。
func EscapeText(s string) string {
	var b strings.Builder
	for _, r := range strings.Join(strings.Fields(s), " ") {
		if r < 0x80 && strings.ContainsRune("\\`*_{}[]<>()#+-!|~:@$&=\"'./", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}
