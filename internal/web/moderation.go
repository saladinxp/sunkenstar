package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/markdown"
	"sunkenstar/internal/web/views"
)

// ---- 编辑、删除和版务 ----

// editTarget 取要编辑的楼层，并检查当前用户能不能编辑它。不能编辑时已经写好了错误页，返回 ok=false。
func (s *Server) editTarget(w http.ResponseWriter, r *http.Request) (*ent.Post, *ent.Thread, bool) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return nil, nil, false
	}
	me := currentUser(r.Context())
	p, t, err := s.svc.PostFor(r.Context(), id, me)
	if err != nil {
		s.handleErr(w, r, err)
		return nil, nil, false
	}
	switch {
	case forum.CanEdit(me, t, p) && s.svc.CheckWrite(me) != nil:
		s.handleErr(w, r, s.svc.CheckWrite(me))
	case forum.CanEdit(me, t, p):
		return p, t, true
	case p.DeletedAt != nil || t.DeletedAt != nil:
		s.notFound(w, r)
	case p.AuthorID == me.ID && t.Locked:
		s.errorMsg(w, r, http.StatusForbidden, "err.locked_edit")
	default:
		s.errorPage(w, r, http.StatusForbidden)
	}
	return nil, nil, false
}

func (s *Server) editForm(w http.ResponseWriter, r *http.Request) {
	p, t, ok := s.editTarget(w, r)
	if !ok {
		return
	}
	// 休息时间里不能编辑，不用让人改完了才知道。正写着的时候到点了，提交时照样把写的留在页面上（见 editPost）。
	site, err := s.svc.HoursSettings(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if no := s.svc.EditDenied(currentUser(r.Context()), t.Edges.Board, site); no != nil {
		s.handleErr(w, r, no)
		return
	}
	rules, err := s.svc.Rules(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if rules.EditLate(currentUser(r.Context()), t, p, s.svc.Now()) {
		s.errorMsg(w, r, http.StatusForbidden, rules.LateErr()["body"])
		return
	}
	s.renderEdit(w, r, views.EditData{Thread: t, Post: p, Title: t.Title, Body: p.Body, Tag: t.Tag}, http.StatusOK)
}

func (s *Server) renderEdit(w http.ResponseWriter, r *http.Request, d views.EditData, status int) {
	d.ByMod = currentUser(r.Context()).ID != d.Post.AuthorID
	d.CanAsk = !d.ByMod && d.Post.Floor == 1 && d.Thread.Help == 0
	s.render(w, s.withDraft(r, views.DraftEdit(d.Post.ID), len(d.Errors) > 0), status, views.EditPostPage(s.page(r, i18n.T(r.Context(), "edit.heading")), d))
}

func (s *Server) editPost(w http.ResponseWriter, r *http.Request) {
	p, t, ok := s.editTarget(w, r)
	if !ok || !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	title, body := r.PostFormValue("title"), r.PostFormValue("body")
	in := forum.EditInput{Title: title, Body: body}
	tag := t.Tag
	if r.PostForm.Has("tag") {
		tag = atoi(r.PostFormValue("tag"), 0)
		in.Tag = &tag
	}
	_, err := s.svc.EditPostIn(ctx, currentUser(ctx), p.ID, in)
	var fe forum.FormError
	var denied *forum.BoardDenied
	switch {
	case errors.As(err, &denied):
		errs := forum.FormError{"body": views.DeniedText(ctx, denied)}
		s.renderEdit(w, r, views.EditData{Thread: t, Post: p, Title: title, Body: body, Tag: tag, Errors: errs}, http.StatusForbidden)
		return
	case errors.As(err, &fe):
		s.renderEdit(w, r, views.EditData{Thread: t, Post: p, Title: title, Body: body, Tag: tag, Errors: fe}, http.StatusUnprocessableEntity)
		return
	case errors.Is(err, forum.ErrLocked):
		s.errorMsg(w, r, http.StatusForbidden, "err.locked_edit")
		return
	case err != nil:
		s.handleErr(w, r, err)
		return
	}
	s.draftDone(w, r, views.DraftEdit(p.ID))
	redirect(w, r, views.FloorURL(t.ID, p.Floor))
}

func (s *Server) deletePost(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	me := currentUser(ctx)
	p, t, err := s.svc.DeletePost(ctx, me, id, r.PostFormValue("reason"))
	switch {
	case errors.Is(err, forum.ErrHasReplies):
		s.errorMsg(w, r, http.StatusConflict, "err.has_replies")
		return
	case errors.Is(err, forum.ErrHasBets):
		s.errorMsg(w, r, http.StatusConflict, "err.has_bets")
		return
	case errors.Is(err, forum.ErrAnswerKept):
		s.errorMsg(w, r, http.StatusConflict, "err.answer_kept")
		return
	case errors.Is(err, forum.ErrLocked):
		s.errorMsg(w, r, http.StatusForbidden, "err.locked_edit")
		return
	case err != nil:
		s.handleErr(w, r, err)
		return
	}
	if p.Floor == 1 { // 整个主题没了，榜单上别还挂着标题，点开是 404
		s.dropThreads(t.ID)
		if forum.CanModerateThread(me, t) {
			s.stats.expire()
			s.helped.forget()
		}
	}
	if next := r.PostFormValue("next"); next != "" {
		redirect(w, r, safeNext(next))
		return
	}
	if p.Floor == 1 && !forum.CanModerateThread(me, t) {
		// 作者删掉了自己的主题，帖子页已经看不到了，回到版块。
		redirect(w, r, s.boardPath(ctx, t.BoardID))
		return
	}
	redirect(w, r, views.FloorURL(t.ID, p.Floor))
}

func (s *Server) restorePost(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	p, t, err := s.svc.RestorePost(ctx, currentUser(ctx), id)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	redirect(w, r, views.FloorURL(t.ID, p.Floor))
}

// moderateThread 处理帖子页标题区的版务按钮：置顶、加精、锁定、移动，以及恢复已删除的主题。
func (s *Server) moderateThread(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	me := currentUser(ctx)
	var err error
	switch r.PostFormValue("action") {
	case "pin":
		_, err = s.svc.SetPinned(ctx, me, id, true)
	case "unpin":
		_, err = s.svc.SetPinned(ctx, me, id, false)
	case "feature":
		_, err = s.svc.SetFeatured(ctx, me, id, true)
	case "unfeature":
		_, err = s.svc.SetFeatured(ctx, me, id, false)
	case "lock":
		_, err = s.svc.SetLocked(ctx, me, id, true)
	case "unlock":
		_, err = s.svc.SetLocked(ctx, me, id, false)
	case "move":
		_, err = s.svc.MoveThread(ctx, me, id, atoi(r.PostFormValue("board"), 0))
	case "tag":
		_, err = s.svc.SetThreadTag(ctx, me, id, atoi(r.PostFormValue("tag"), 0))
	case "untint":
		err = s.svc.ClearTint(ctx, me, id)
	case "restore":
		_, err = s.svc.RestoreThread(ctx, me, id)
	default:
		http.Error(w, "unknown action", http.StatusBadRequest)
		return
	}
	var fe forum.FormError
	if errors.As(err, &fe) {
		if fe["board"] == "err.move_denied" {
			s.errorMsg(w, r, http.StatusForbidden, fe["board"])
			return
		}
		if fe["tag"] != "" { // 菜单开着的时候站长改了标签
			s.errorMsg(w, r, http.StatusUnprocessableEntity, fe["tag"])
			return
		}
		http.Error(w, "bad board", http.StatusBadRequest)
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	if r.PostFormValue("action") == "move" {
		s.forgetShared() // 可能移进了不是谁都能看的版块，公共的榜单马上重算
	}
	redirect(w, r, "/t/"+strconv.Itoa(id))
}

// setRole 修改用户身份（管理员，在对方的个人主页上）。
func (s *Server) setRole(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u, err := s.svc.UserByName(ctx, r.PathValue("name"))
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	_, err = s.svc.SetRole(ctx, currentUser(ctx), u.ID, user.Role(r.PostFormValue("role")))
	var fe forum.FormError
	if errors.As(err, &fe) {
		http.Error(w, "bad role", http.StatusBadRequest)
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	redirect(w, r, "/u/"+url.PathEscape(u.Username))
}

// modLog 是管理日志页，版主和管理员都能看。
func (s *Server) modLog(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	d, err := s.modLogData(ctx, r.URL.Query())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, http.StatusOK, views.ModLogPage(s.page(r, i18n.T(ctx, "log.heading")), d))
}

// modLogData 按地址里的条件找日志，数各类有几条、横幅上的几个数。
func (s *Server) modLogData(ctx context.Context, q url.Values) (d views.ModLogData, err error) {
	now, loc := s.svc.Now(), s.svc.Zone()
	today := dayStart(now, loc)
	f := forum.LogFilter{
		Kind: q.Get("kind"), Query: strings.TrimSpace(q.Get("q")), By: max(atoi(q.Get("by"), 0), 0), Before: max(atoi(q.Get("before"), 0), 0),
		Of:       max(atoi(q.Get("of"), 0), 0),
		Settings: currentUser(ctx).Role == user.RoleAdmin, // 设置、发通知只给管理员看，版主连有几条都看不到
	}
	if !slices.Contains(forum.LogKinds, f.Kind) || f.Kind == forum.LogSetting && !f.Settings {
		f.Kind = forum.LogAll
	}
	if n := atoi(q.Get("days"), 0); slices.Contains(views.LogDays, n) && n > 0 {
		d.Days, f.Since = n, today.AddDate(0, 0, 1-n)
	}
	f.Actions, f.Pages, f.Codes = views.FindLogWords(ctx, f.Query)
	if f.Of > 0 {
		who, err := s.svc.UsersByID(ctx, []int{f.Of})
		if err != nil {
			return d, err
		}
		if d.Of = who[f.Of]; d.Of == nil {
			f.Of = 0
		}
	}
	d.Filter, d.Loc = f, loc
	if d.Logs, d.More, err = s.svc.FindLogs(ctx, f, forum.ModLogsPerPage); err != nil {
		return d, err
	}
	if d.Gone, err = s.svc.LogsGone(ctx, d.Logs); err != nil {
		return d, err
	}
	if d.Counts, err = s.svc.CountLogs(ctx, f); err != nil {
		return d, err
	}
	if d.Actors, err = s.svc.LogActors(ctx, f.Settings); err != nil {
		return d, err
	}
	all := forum.LogFilter{Settings: f.Settings}
	week, end := today.AddDate(0, 0, -6), now.AddDate(1, 0, 0)
	if d.Today, err = s.svc.CountLogsIn(ctx, all, today, end); err != nil {
		return d, err
	}
	if d.Week, err = s.svc.CountLogsIn(ctx, all, week, end); err != nil {
		return d, err
	}
	if f.Settings {
		all.Kind = forum.LogSetting
		if d.Sets, err = s.svc.CountLogsIn(ctx, all, week, end); err != nil {
			return d, err
		}
	}
	if n := len(d.Logs); n > 0 { // 头一天和末一天可能有一部分在别的页上
		day := dayStart(d.Logs[0].CreatedAt, loc)
		if d.First, err = s.svc.CountLogsIn(ctx, f, day, day.AddDate(0, 0, 1)); err != nil {
			return d, err
		}
		day = dayStart(d.Logs[n-1].CreatedAt, loc)
		if d.Last, err = s.svc.CountLogsIn(ctx, f, day, day.AddDate(0, 0, 1)); err != nil {
			return d, err
		}
	}
	return d, nil
}

// dayStart 是 t 那一天在 loc 时区的零点。
func dayStart(t time.Time, loc *time.Location) time.Time {
	t = t.In(loc)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
}

// viewerFor 准备帖子页的 Viewer：楼层作者的小勋章；普通成员要知道自己举报过哪些楼层，版主要知道删除楼层的人叫什么。
func (s *Server) viewerFor(r *http.Request, t *ent.Thread, posts []*ent.Post) (views.Viewer, error) {
	ctx := r.Context()
	v := views.Viewer{User: currentUser(ctx), SideCard: s.skinOf(r) != "tide", Pics: s.picsOn(ctx)}
	site, err := s.svc.HoursSettings(ctx)
	if err != nil {
		return v, err
	}
	s.viewerHours(&v, t.Edges.Board, site)
	authors := make([]int, 0, len(posts))
	for _, p := range posts {
		if p.DeletedAt == nil {
			authors = append(authors, p.AuthorID)
		}
	}
	if v.Badges, err = s.svc.BadgeIcons(ctx, authors, views.PostBadges); err != nil {
		return v, err
	}
	if !t.Anonymous {
		if v.Same, err = s.svc.SameTags(ctx, authors); err != nil {
			return v, err
		}
	}
	if v.Moved, err = s.markMoved(r, posts); err != nil {
		return v, err
	}
	if v.Help, err = s.svc.Help(ctx, t, v.User); err != nil {
		return v, err
	}
	// 这几层楼里有回复可见的内容时才去查他回过帖没有。没查的当作看不到。
	if slices.ContainsFunc(posts, func(p *ent.Post) bool { return markdown.HasReplyOnly(p.BodyHTML) }) {
		if v.SeesHidden, v.Waiting, err = s.svc.SeesReplyOnly(ctx, v.User, t); err != nil {
			return v, err
		}
	}
	if v.Pace, err = s.svc.PaceOf(ctx, v.User, t); err != nil {
		return v, err
	}
	if v.User == nil {
		return v, nil
	}
	v.Muted = s.svc.CheckWrite(v.User) != nil
	if v.Rules, err = s.svc.Rules(ctx); err != nil {
		return v, err
	}
	v.Now = s.svc.Now()
	if !t.Anonymous {
		if v.Blocked, err = s.blockedSet(ctx, v.User.ID); err != nil {
			return v, err
		}
	}
	if !v.Muted {
		if err := s.tipView(ctx, &v, posts); err != nil {
			return v, err
		}
	}
	if !forum.CanModerateThread(v.User, t) {
		ids := make([]int, len(posts))
		for i, p := range posts {
			ids[i] = p.ID
		}
		v.Reported, err = s.svc.ReportedBy(ctx, v.User.ID, ids)
		return v, err
	}
	var ids []int
	if t.DeletedBy != nil {
		ids = append(ids, *t.DeletedBy)
	}
	for _, p := range posts {
		if p.DeletedBy != nil {
			ids = append(ids, *p.DeletedBy)
		}
	}
	if t.DeletedAt != nil && t.DeletedBy == nil || slices.ContainsFunc(posts, func(p *ent.Post) bool { return forum.Hidden(t, p) }) {
		if v.Hidden, err = s.svc.HiddenIn(ctx, t); err != nil {
			return v, err
		}
	}
	v.Users, err = s.svc.UsersByID(ctx, ids)
	return v, err
}

// tipShowTippers 是打赏菜单里最多列出几个打赏的人。
const tipShowTippers = 8

// tipView 给能打赏的人装上打赏菜单要用的：今天还能打赏多少、这一页每层楼谁打赏过。
func (s *Server) tipView(ctx context.Context, v *views.Viewer, posts []*ent.Post) error {
	tipped, err := s.svc.TippedToday(ctx, v.User.ID)
	if err != nil {
		return err
	}
	v.TipLeft = max(s.svc.Points().TipCap-tipped, 0)
	var ids []int
	for _, p := range posts {
		if p.TipTotal > 0 && p.DeletedAt == nil {
			ids = append(ids, p.ID)
		}
	}
	v.Tippers, err = s.svc.PostTippers(ctx, ids, tipShowTippers)
	return err
}

// ---- 举报和处罚 ----

// reportPost 举报一层楼。HTMX 请求返回替换"举报"菜单的片段，普通请求回到那层楼。
func (s *Server) reportPost(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	p, t, err := s.svc.PostFor(ctx, id, currentUser(ctx))
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	failed := func(status int, key string) {
		if isHTMX(r) {
			// 返回 200，HTMX 才会把带错误提示的菜单换上去。
			s.render(w, r, http.StatusOK, views.ReportMenu(p, key, r.PostFormValue("reason"), r.PostFormValue("note")))
			return
		}
		s.errorMsg(w, r, status, key)
	}
	if !s.allowMe(s.reportLimit, r) {
		failed(http.StatusTooManyRequests, "err.rate_limited")
		return
	}
	_, err = s.svc.Report(ctx, currentUser(ctx), id, report.Reason(r.PostFormValue("reason")), r.PostFormValue("note"))
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		key := fe["reason"]
		if key == "" {
			key = fe["note"]
		}
		failed(http.StatusUnprocessableEntity, key)
		return
	case err != nil:
		s.handleErr(w, r, err)
		return
	}
	hidden, err := s.svc.IsHidden(ctx, id)
	if err != nil {
		s.log.Warn("看举报的帖子有没有藏起来失败", "err", err)
	}
	if hidden {
		s.log.Info("举报的人够多，先藏起来了", "post", id)
		s.forgetGuest() // 没登录的人也马上看不到
		if p.Floor == 1 {
			s.dropThreads(p.ThreadID)
		}
	}
	if isHTMX(r) {
		s.render(w, r, http.StatusOK, views.ReportDone())
		return
	}
	if hidden && p.Floor == 1 { // 整个主题看不到了，回到版块
		redirect(w, r, s.boardPath(ctx, t.BoardID))
		return
	}
	redirect(w, r, views.FloorURL(p.ThreadID, p.Floor))
}

// boardPath 是版块页的地址，版块没了就是首页。
func (s *Server) boardPath(ctx context.Context, id int) string {
	if b, err := s.svc.DB().Board.Get(ctx, id); err == nil {
		return "/b/" + b.Slug
	}
	return "/"
}

// reportsPerPage 是举报队列一页几层楼。
const reportsPerPage = 30

// reports 是举报队列。
func (s *Server) reports(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	groups, page, total, err := s.svc.ReportPage(ctx, currentUser(ctx), pageNo(r.URL.Query()), reportsPerPage)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := views.ReportsData{Groups: groups, Page: page, Pages: max((total+reportsPerPage-1)/reportsPerPage, 1), Total: total}
	var authors, reporters []int
	for _, g := range groups {
		if forum.CanSeePast(currentUser(ctx), g.Post.Edges.Author) {
			authors = append(authors, g.Post.AuthorID)
		}
		for _, x := range g.Reports {
			if x.ReporterID != nil {
				reporters = append(reporters, *x.ReporterID)
			}
		}
	}
	if d.Punished, err = s.svc.PunishedOf(ctx, authors); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Wrong, err = s.svc.WrongReporters(ctx, reporters); err != nil {
		s.serverError(w, r, err)
		return
	}
	set, err := s.svc.ReportHide(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Skip = set.SkipWrong && set.People > 0
	if page == 1 {
		if d.Avatars, err = s.svc.VeiledAvatars(ctx, currentUser(ctx)); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	s.render(w, r, http.StatusOK, views.ReportsPage(s.page(r, i18n.T(ctx, "mod.tab.reports")), d))
}

// dismissReports 忽略一层楼上的举报，回到队列。
func (s *Server) dismissReports(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	if _, err := s.svc.DismissReports(ctx, currentUser(ctx), id); err != nil {
		s.handleErr(w, r, err)
		return
	}
	redirect(w, r, string(views.ReportsURL(atoi(r.PostFormValue("page"), 1)))) // 回到刚才那一页
}

// bans 是封禁名单。
func (s *Server) bans(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	users, err := s.svc.Restricted(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	var ids []int
	for _, u := range users {
		if u.BanBy != nil {
			ids = append(ids, *u.BanBy)
		}
	}
	by, err := s.svc.UsersByID(ctx, ids)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := views.BansData{Users: users, By: by, Me: currentUser(ctx)}
	s.render(w, r, http.StatusOK, views.BansPage(s.page(r, i18n.T(ctx, "mod.tab.bans")), d))
}

// restrictUser 禁言或封禁（在对方的个人主页上）。
func (s *Server) restrictUser(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u, err := s.svc.UserByName(ctx, r.PathValue("name"))
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	in := forum.RestrictInput{
		Kind:     user.BanKind(r.PostFormValue("kind")),
		Duration: r.PostFormValue("duration"),
		Reason:   r.PostFormValue("reason"),
		Purge:    r.PostFormValue("purge") == "1",
	}
	_, _, err = s.svc.Restrict(ctx, currentUser(ctx), u.ID, in)
	var fe forum.FormError
	if errors.As(err, &fe) {
		// 表单上的选项和 maxlength 已经限制住了，到这里说明请求是手工拼的。
		http.Error(w, "bad restriction", http.StatusBadRequest)
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	if in.Purge {
		s.forgetShared() // 他最近发的主题一起删了
	}
	redirect(w, r, "/u/"+url.PathEscape(u.Username)+"#ban")
}

// liftUser 解除处罚。next 是解除后回到哪里（封禁名单），默认回到对方的个人主页。
func (s *Server) liftUser(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u, err := s.svc.UserByName(ctx, r.PathValue("name"))
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	if _, err := s.svc.Unrestrict(ctx, currentUser(ctx), u.ID); err != nil {
		s.handleErr(w, r, err)
		return
	}
	if next := r.PostFormValue("next"); next != "" {
		redirect(w, r, safeNext(next))
		return
	}
	redirect(w, r, "/u/"+url.PathEscape(u.Username)+"#ban")
}

// addModNote 在一个人的版务卡里记一条给别的版主看的备注。
func (s *Server) addModNote(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u, err := s.svc.UserByName(ctx, r.PathValue("name"))
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	note := r.PostFormValue("note")
	_, err = s.svc.AddModNote(ctx, currentUser(ctx), u.ID, note)
	var fe forum.FormError
	if errors.As(err, &fe) {
		d, err := s.userData(r, u)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		d.NoteErr, d.NoteValue = fe["note"], note
		s.render(w, r, http.StatusUnprocessableEntity, views.UserPage(s.page(r, u.Username), d))
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	redirect(w, r, views.UserURL(u.Username)+"#ban")
}

// dropModNote 删掉一条备注，回到那个人的主页。
func (s *Server) dropModNote(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	u, err := s.svc.DropModNote(r.Context(), currentUser(r.Context()), id)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	redirect(w, r, views.UserURL(u.Username)+"#ban")
}
