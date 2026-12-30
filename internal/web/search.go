package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// searchTimeout 是一次搜索最多花多久。只有几百万楼的站搜一个很少见的单字（两个字以上有索引，见
// forum/search_index.go），或者索引还没建好时才会这么久：到点就停，不让几个这样的搜索把数据库占满。
const searchTimeout = 8 * time.Second

// searchPeople 是搜帖子时上面最多列几个名字对得上的人。
const searchPeople = 4

// search 是搜索页 GET /search?q=&board=&tag=&author=&when=&in=title&page=，找人是 /search?type=user&q=&page=。
// 有搜索词，或者填了作者时才查，按 IP 限流。
func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	d := views.SearchData{
		Query:     strings.TrimSpace(q.Get("q")),
		BoardID:   atoi(q.Get("board"), 0),
		Users:     q.Get("type") == "user",
		TitleOnly: q.Get("in") == "title",
		When:      forum.ParseSpan(q.Get("when")),
		Author:    strings.TrimPrefix(strings.TrimSpace(q.Get("author")), "@"),
		Page:      min(max(atoi(q.Get("page"), 1), 1), forum.SearchPages),
	}
	me := currentUser(ctx)
	viewer := 0
	if me != nil {
		viewer = me.ID
	}
	var err error
	if d.Boards, err = s.svc.ViewableBoards(ctx, me); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Sections, err = s.svc.SectionsOf(ctx, d.Boards); err != nil {
		s.serverError(w, r, err)
		return
	}
	d.PickTag(q.Get("tag"))
	status := http.StatusOK
	title := i18n.T(ctx, "search.heading")
	if d.Users {
		d.Author = ""
	} else if d.Author != "" {
		who, err := s.svc.UserByName(ctx, d.Author)
		switch {
		case err == nil:
			d.Who, d.Author = who, who.Username // 改过名的，填原来的名字也找得到
		case errors.Is(err, forum.ErrUserGone) || errors.Is(err, forum.ErrNotFound):
			d.Err = i18n.T(ctx, "search.no_author", d.Author)
		default:
			s.serverError(w, r, err)
			return
		}
	}
	if d.Err == "" && (d.Query != "" || d.Who != nil) {
		switch {
		case d.Query != "":
			title = d.Query + " · " + title
		default:
			title = i18n.T(ctx, "search.title_by", d.Who.Username) + " · " + title
		}
		if !s.allowMe(s.searchLimit, r) {
			status, d.Err = http.StatusTooManyRequests, i18n.T(ctx, "err.rate_limited")
		} else {
			sctx, cancel := context.WithTimeout(ctx, searchTimeout)
			defer cancel()
			if d.Users {
				d.People, d.HasMore, err = s.svc.SearchUsers(sctx, d.Query, d.Page, forum.SearchPerPage)
			} else {
				after, before := d.When.Range(s.svc.Now())
				o := forum.SearchOptions{
					Query: d.Query, BoardID: d.BoardID, TitleOnly: d.TitleOnly, Page: d.Page, Viewer: viewer,
					After: after, Before: before, Tag: d.Tag.ID,
				}
				if d.Who != nil {
					o.Author = d.Who.ID
				}
				d.Results, d.Terms, d.HasMore, err = s.svc.Search(sctx, o)
				// 搜的可能是一个人：第一页上面顺带列几个名字对得上的
				if err == nil && d.Page == 1 && d.BoardID == 0 && d.Who == nil {
					d.People, d.MorePeople, err = s.svc.SearchUsers(sctx, d.Query, 1, searchPeople)
				}
			}
			switch {
			case err != nil && sctx.Err() != nil && ctx.Err() == nil:
				status, d.Err = http.StatusServiceUnavailable, i18n.T(ctx, "search.slow")
			case err != nil:
				s.serverError(w, r, err)
				return
			}
		}
	}
	s.render(w, r, status, views.SearchPage(s.page(r, title), d))
}
