package views

import (
	"context"
	"html"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// PickTag 读搜索页上选的标签（写法见 forum.TagValue）。没选版块的，标签是哪个版块的就搜哪个版块；
// 选的是别的版块的标签（换了版块、标签还没跟着换）时不算。
func (d *SearchData) PickTag(v string) {
	for _, b := range d.Boards {
		id := forum.ParseTagValue(b.ID, v)
		if t, ok := forum.TagsOf(b).Find(id); ok && (d.BoardID == 0 || d.BoardID == b.ID) {
			d.BoardID, d.Tag = b.ID, t
			return
		}
	}
}

// anyTags 表示有版块有标签，要不要显示选标签那一格。
func (d SearchData) anyTags() bool {
	for _, b := range d.Boards {
		if len(forum.TagsOf(b).List) > 0 {
			return true
		}
	}
	return false
}

// board 是选的版块。
func (d SearchData) board() *ent.Board {
	for _, b := range d.Boards {
		if b.ID == d.BoardID {
			return b
		}
	}
	return nil
}

// asked 表示搜过了：有搜索词，或者填了作者。
func (d SearchData) asked() bool { return d.Query != "" || d.Who != nil }

// sumHTML 是结果上面那句"夜猫子 在 影视 · 剧集 里发的，找到 6 处"。没限定作者、版块时是空的。
// 找到几处只有一页就放得下时才知道。
func (d SearchData) sumHTML(ctx context.Context) string {
	bold := func(s string) string { return "<b>" + html.EscapeString(s) + "</b>" }
	place := ""
	if b := d.board(); b != nil {
		if place = b.Name; d.Tag.ID > 0 {
			place += " · " + d.Tag.Name
		}
	}
	var text string
	switch {
	case d.Who != nil && place != "":
		text = i18n.T(ctx, "search.sum_both", bold(d.Who.Username), bold(place))
	case d.Who != nil:
		text = i18n.T(ctx, "search.sum_who", bold(d.Who.Username))
	case place != "":
		text = i18n.T(ctx, "search.sum_in", bold(place))
	default:
		return ""
	}
	if d.Page == 1 && !d.HasMore && len(d.Results) > 0 {
		text = i18n.T(ctx, "search.sum_found", text, bold(itoa(len(d.Results))))
	}
	return text
}

// searchClear 是清掉条件、只留搜索词的地址。
func searchClear(d SearchData) string {
	if d.Query == "" {
		return "/search"
	}
	return searchURL(SearchData{Query: d.Query}, 1)
}

// noneText 是没找到时的话。
func (d SearchData) noneText(ctx context.Context) string {
	switch {
	case strings.TrimSpace(d.Query) == "":
		return i18n.T(ctx, "search.none_by")
	case d.Who != nil || d.BoardID > 0:
		return i18n.T(ctx, "search.none_here", d.Query)
	}
	return i18n.T(ctx, "search.none", d.Query)
}
