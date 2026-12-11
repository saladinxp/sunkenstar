package sms

import (
	"regexp"
	"strings"
	"unicode"
)

var phoneRe = regexp.MustCompile(`^1[3-9][0-9]{9}$`)

// ParsePhone 认中国大陆的手机号，返回 11 位数字。前面带 +86、0086、86，中间有空格、横线，全角数字都行。
func ParsePhone(s string) (string, bool) {
	s = strings.Map(func(r rune) rune {
		switch {
		case r >= '０' && r <= '９':
			return r - '０' + '0'
		case r == '＋':
			return '+'
		case unicode.IsSpace(r), unicode.Is(unicode.Cf, r), unicode.Is(unicode.Pd, r), r == '(', r == ')', r == '（', r == '）':
			return -1 // 从通讯录里复制出来的，前后可能带着看不见的方向标记
		}
		return r
	}, s)
	for _, p := range []string{"+86", "0086", "86"} {
		if rest, ok := strings.CutPrefix(s, p); ok {
			s = rest
			break
		}
	}
	return s, phoneRe.MatchString(s)
}

// Mask 把中间四位换成星号，用在日志和页面上：138****0000。
func Mask(phone string) string {
	if len(phone) != 11 {
		return "****"
	}
	return phone[:3] + "****" + phone[7:]
}

// Format 分成三段，好对着看有没有填错：138 0000 0000。
func Format(phone string) string {
	if len(phone) != 11 {
		return phone
	}
	return phone[:3] + " " + phone[3:7] + " " + phone[7:]
}
