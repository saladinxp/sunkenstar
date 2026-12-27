package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/web/views"
)

// fillTags 给修改版块页装上标签。没保存成时表格里已经有填的东西了，只补上每个标签有多少主题。
func (s *Server) fillTags(ctx context.Context, d *views.BoardEditData) error {
	ts := forum.TagsOf(d.Board)
	if len(ts.List) == 0 && d.TagErr == "" {
		return nil
	}
	n, err := s.svc.TagCounts(ctx, d.Board.ID)
	if err != nil {
		return err
	}
	if d.TagErr == "" {
		d.TagMust = ts.Must
		for i, t := range ts.List {
			d.TagRows = append(d.TagRows, views.TagRow{ID: t.ID, Pos: strconv.Itoa((i + 1) * 10), Name: t.Name})
		}
	}
	for i := range d.TagRows {
		d.TagRows[i].Count = n[d.TagRows[i].ID]
	}
	return nil
}

// boardTags 保存版块的标签（管理员），回到修改版块页的标签一节。
func (s *Server) boardTags(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	b, err := s.svc.Board(ctx, id)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	d := views.BoardEditData{Board: b, Form: boardFormOf(b), TagNew: r.PostFormValue("tag_new"), TagMust: r.PostFormValue("tag_must") == "1"}
	ids, pos, names := r.PostForm["tag_id"], r.PostForm["tag_pos"], r.PostForm["tag_name"]
	if len(pos) != len(ids) || len(names) != len(ids) {
		http.Error(w, "bad tags", http.StatusBadRequest)
		return
	}
	for i := range ids {
		d.TagRows = append(d.TagRows, views.TagRow{ID: atoi(ids[i], 0), Pos: pos[i], Name: names[i]})
	}
	// 按填的顺序排，一样的保持原来的先后；新加的在最后。
	rows := slices.Clone(d.TagRows)
	slices.SortStableFunc(rows, func(a, b views.TagRow) int {
		return cmp.Compare(atoi(strings.TrimSpace(a.Pos), 0), atoi(strings.TrimSpace(b.Pos), 0))
	})
	in := forum.TagsInput{Must: d.TagMust}
	for _, x := range rows {
		in.List = append(in.List, forum.BoardTag{ID: x.ID, Name: x.Name})
	}
	for line := range strings.Lines(d.TagNew) {
		in.List = append(in.List, forum.BoardTag{Name: line})
	}
	_, err = s.svc.SetBoardTags(forum.By(ctx, currentUser(ctx)), b.ID, in)
	var fe forum.FormError
	if errors.As(err, &fe) {
		d.TagErr = fe["tags"]
		s.renderBoardEdit(w, r, http.StatusUnprocessableEntity, d)
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.forgetShared()
	redirect(w, r, "/admin/boards/"+strconv.Itoa(b.ID)+"#tags")
}
