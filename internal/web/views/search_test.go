package views

import (
	"net/url"
	"strings"
	"testing"

	"sunkenstar/internal/forum"
)

// 翻页、换成不限时间再搜，都带着作者和标签。
func TestSearchURLKeeps(t *testing.T) {
	d := SearchData{Query: "x", BoardID: 3, Tag: forum.BoardTag{ID: 2}, Author: "阿猫", When: forum.SpanWeek, Page: 1, HasMore: true}
	for name, u := range map[string]string{"下一页": searchNext(d), "不限时间": searchAnyTime(d)} {
		got, _ := url.QueryUnescape(u)
		if !strings.Contains(got, "tag=3-2") || !strings.Contains(got, "board=3") || !strings.Contains(got, "author=阿猫") {
			t.Errorf("%s %s", name, got)
		}
	}
	if got := searchClear(d); got != "/search?q=x" {
		t.Errorf("清掉条件 %s", got)
	}
}
