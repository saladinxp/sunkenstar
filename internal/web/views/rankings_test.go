package views

import (
	"context"
	"strings"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/markdown"
)

// 今日最佳那张卡：摘要里不带播放器上写的网站名，标题里有书名号时换成单的。
func TestBestCardText(t *testing.T) {
	zh, en := i18n.WithLang(context.Background(), "zh-CN"), i18n.WithLang(context.Background(), "en")
	v := "https://www.bilibili.com/video/BV1xx411c7mD"
	body, err := markdown.Render("前一句。\n\n" + v + "\n\n中间一句。\n\n" + v + "\n\n后一句。")
	if err != nil || !strings.Contains(body, "video-host") {
		t.Fatalf("应该渲染成播放器：%s", body)
	}
	p := &ent.Post{Floor: 1, BodyHTML: body}
	if got := bestExcerpt(zh, p); got != "前一句。 中间一句。 后一句。" {
		t.Fatalf("摘要：%q", got)
	}
	if got := Excerpt(body, 100); got != "前一句。 中间一句。 后一句。" {
		t.Fatalf("分享卡片上的摘要：%q", got)
	}
	if only, _ := markdown.Render(v); Excerpt(only, 100) == "" {
		t.Fatal("只有视频时摘要不能是空的")
	}
	p.BodyHTML = `<p>正文</p><figure class="video">没写完`
	if got := bestExcerpt(zh, p); !strings.HasPrefix(got, "正文") {
		t.Fatalf("不完整的也不能卡住：%q", got)
	}
	p.Edges.Thread = &ent.Thread{Title: "《沉星》重制版 MV"}
	b := forum.BestPost{Post: p}
	if got := bestFloor(zh, b); got != "《〈沉星〉重制版 MV》1 楼" {
		t.Fatalf("出处：%q", got)
	}
	if got := bestFloor(en, b); !strings.HasPrefix(got, "《沉星》重制版 MV") {
		t.Fatalf("英文界面标题照原样：%q", got)
	}
}
