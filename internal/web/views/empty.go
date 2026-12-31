package views

import "strings"

// logoStar 是站标上那颗星的轮廓，画在 32×32 的格子里。
const logoStar = "M13.63 6.92Q14.5 4.71 15.94 6.59L17.72 8.92Q18.74 10.25 20.41 10.35L23.34 10.52Q25.71 10.67 24.36 12.62L22.69 15.03Q21.74 16.41 22.17 18.03L22.9 20.87Q23.5 23.17 21.23 22.49L18.42 21.65Q16.81 21.18 15.4 22.08L12.93 23.66Q10.93 24.94 10.87 22.56L10.8 19.63Q10.76 17.96 9.46 16.89L7.2 15.03Q5.36 13.52 7.6 12.74L10.37 11.76Q11.95 11.2 12.56 9.64Z"

// emptySay 把"没有内容"的一段话拆成标题和说明：第一句是标题，去掉句号；后面的都是说明，没有就是空的。
func emptySay(text string) (title, hint string) {
	text = strings.TrimSpace(text)
	at, size := -1, 0
	for _, stop := range []string{"。", ". "} {
		if i := strings.Index(text, stop); i >= 0 && (at < 0 || i < at) {
			at, size = i, len(stop)
		}
	}
	if at < 0 {
		return strings.TrimSuffix(text, "."), ""
	}
	return text[:at], strings.TrimSpace(text[at+size:])
}
