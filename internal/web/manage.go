package web

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// 后台的用户管理和帖子管理。筛选都在地址里，批量处理完回到同样的筛选。

// ---- 用户管理 ----

func userFilter(q url.Values) forum.UserFilter {
	f := forum.UserFilter{Query: strings.TrimSpace(q.Get("q")), Kind: q.Get("kind"), Sort: q.Get("sort"), Page: pageNo(q)}
	if !slices.Contains(forum.UserKinds, f.Kind) {
		f.Kind = "all"
	}
	if !slices.Contains(forum.UserSorts, f.Sort) {
		f.Sort = "new"
	}
	return f
}

// pageNo 是地址里 ?page= 的第几页。clampPage 把它收在 1 到 100000 之间：再大的话，乘上一页几个就溢出成负的了，PostgreSQL 会报错。
func pageNo(q url.Values) int { return clampPage(atoi(q.Get("page"), 1)) }

func clampPage(n int) int { return min(max(n, 1), 100000) }

func (s *Server) usersAdmin(w http.ResponseWriter, r *http.Request) {
	s.renderUsersAdmin(w, r, http.StatusOK, views.UsersAdminData{Result: managedOf(r.URL.Query())})
}

func (s *Server) renderUsersAdmin(w http.ResponseWriter, r *http.Request, status int, d views.UsersAdminData) {
	ctx := r.Context()
	d.Me, d.Filter = currentUser(ctx), userFilter(r.URL.Query())
	var err error
	if d.Rows, d.Total, err = s.svc.FindUsers(ctx, d.Me, d.Filter); err != nil {
		s.handleErr(w, r, err)
		return
	}
	if d.Counts, err = s.svc.UserCounts(ctx, d.Me); err != nil {
		s.handleErr(w, r, err)
		return
	}
	if last := (d.Total + forum.ManagePerPage - 1) / forum.ManagePerPage; r.Method == http.MethodGet && len(d.Rows) == 0 && last > 0 {
		toPage(w, r, last)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, status, views.UsersAdminPage(s.page(r, i18n.T(ctx, "members.heading")), d))
}

func (s *Server) usersManage(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	ids := pickedIDs(r)
	if len(ids) == 0 {
		s.renderUsersAdmin(w, r, http.StatusUnprocessableEntity, views.UsersAdminData{Result: views.Managed{Err: "err.manage_none"}})
		return
	}
	action := r.PostFormValue("action")
	if action == "delete" { // 找不回来，先看一眼名单
		s.renderRemoveUsers(w, r, ids)
		return
	}
	done, skipped, err := s.svc.ManageUsers(ctx, currentUser(ctx), ids, action, r.PostFormValue("reason"))
	if action == "ban_purge" {
		s.forgetShared() // 他们最近发的主题一起删了
	}
	if key := formKey(err); key != "" {
		s.renderUsersAdmin(w, r, http.StatusUnprocessableEntity, views.UsersAdminData{Result: views.Managed{Err: key}})
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	if action == "verify" {
		s.greet(r, ids...)
	}
	s.managedBack(w, r, "/admin/users", done, skipped)
}

// renderRemoveUsers 是删账号前的名单：删谁，跳过谁、为什么。
func (s *Server) renderRemoveUsers(w http.ResponseWriter, r *http.Request, ids []int) {
	ctx := r.Context()
	rows, err := s.svc.RemoveList(ctx, currentUser(ctx), ids)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, http.StatusOK, views.RemoveUsersPage(s.page(r, i18n.T(ctx, "remove.title")), views.RemoveUsersData{Rows: rows, Filter: userFilter(r.URL.Query())}))
}

// usersRemove 删掉没发过东西的账号：列表里的垃圾桶、名单页、他主页上的版务卡都交到这里。
func (s *Server) usersRemove(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	ids := pickedIDs(r)
	if len(ids) == 0 {
		s.renderUsersAdmin(w, r, http.StatusUnprocessableEntity, views.UsersAdminData{Result: views.Managed{Err: "err.manage_none"}})
		return
	}
	got, err := s.svc.RemoveUsers(ctx, currentUser(ctx), ids)
	for _, key := range got.Files {
		s.strayFiles.Store(key, true) // 他传了没发出去的附件，下次清理时删
	}
	if len(got.Names) > 0 {
		s.log.Info("删掉了没发过东西的账号", "by", currentUser(ctx).Username, "names", got.Names)
		s.forgetShared() // 一共几个人变了
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.managedBack(w, r, "/admin/users", len(got.Names), got.Skipped, "removed")
}

// userAdd 添加一个用户，再给他生成一个设密码的链接，只在这一页显示一次。
func (s *Server) userAdd(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	me := currentUser(ctx)
	name, email := r.PostFormValue("username"), r.PostFormValue("email")
	u, err := s.svc.AddUser(ctx, me, name, email)
	var fe forum.FormError
	if errors.As(err, &fe) {
		s.renderUsersAdmin(w, r, http.StatusUnprocessableEntity, views.UsersAdminData{Name: name, Email: email, Errors: fe})
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.greet(r, u.ID)
	_, token, err := s.svc.AdminResetToken(ctx, me, u.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	site, _ := s.siteURL(r)
	s.renderUsersAdmin(w, r, http.StatusOK, views.UsersAdminData{Added: u.Username, Link: site + "/reset/" + url.PathEscape(token)})
}

// adminEmail 是个人主页版务卡里的"改邮箱"。
func (s *Server) adminEmail(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u, err := s.svc.UserByName(ctx, r.PathValue("name"))
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	err = s.svc.AdminSetEmail(ctx, currentUser(ctx), u.ID, r.PostFormValue("email"))
	if key := formKey(err); key != "" {
		s.errorMsg(w, r, http.StatusUnprocessableEntity, key)
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.greet(r, u.ID) // 改了就算验证过
	redirect(w, r, "/u/"+url.PathEscape(u.Username)+"#ban")
}

// ---- 帖子管理 ----

const dayForm = "2006-01-02"

// postFilter 读地址里的筛选。日期按站点时间算，"到"那一天也包括在内。
func (s *Server) postFilter(q url.Values) (f forum.PostFilter, from, to string) {
	tab := q.Get("tab")
	f = forum.PostFilter{
		Replies: strings.HasPrefix(tab, "replies"),
		Deleted: strings.HasSuffix(tab, "bin"),
		Query:   strings.TrimSpace(q.Get("q")),
		Author:  strings.TrimSpace(q.Get("author")),
		Board:   max(atoi(q.Get("board"), 0), 0),
		Page:    pageNo(q),
	}
	loc := s.svc.LocalNow().Location()
	if t, err := time.ParseInLocation(dayForm, q.Get("from"), loc); err == nil {
		f.From, from = t, t.Format(dayForm)
	}
	if t, err := time.ParseInLocation(dayForm, q.Get("to"), loc); err == nil {
		f.To, to = t.AddDate(0, 0, 1), t.Format(dayForm)
	}
	return f, from, to
}

func (s *Server) postsAdmin(w http.ResponseWriter, r *http.Request) {
	s.renderPostsAdmin(w, r, http.StatusOK, managedOf(r.URL.Query()))
}

func (s *Server) renderPostsAdmin(w http.ResponseWriter, r *http.Request, status int, res views.Managed) {
	ctx := r.Context()
	me := currentUser(ctx)
	d := views.PostsAdminData{Result: res}
	d.Filter, d.From, d.To = s.postFilter(r.URL.Query())
	var err error
	var by []int
	if d.Filter.Replies {
		d.Posts, d.More, err = s.svc.FindReplies(ctx, me, d.Filter)
		for _, p := range d.Posts {
			if p.DeletedBy != nil {
				by = append(by, *p.DeletedBy)
			}
		}
	} else {
		d.Threads, d.More, err = s.svc.FindThreads(ctx, me, d.Filter)
		for _, t := range d.Threads {
			if t.DeletedBy != nil {
				by = append(by, *t.DeletedBy)
			}
		}
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	if r.Method == http.MethodGet && d.Filter.Page > 1 && len(d.Threads)+len(d.Posts) == 0 {
		toPage(w, r, 1)
		return
	}
	if d.By, err = s.svc.UsersByID(ctx, by); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Filter.Deleted {
		d.CanPurge = forum.CanPurge(me)
		var ids []int
		for _, t := range d.Threads {
			ids = append(ids, t.ID)
		}
		for _, p := range d.Posts {
			ids = append(ids, p.ID)
		}
		if d.Pics, err = s.svc.PicCounts(ctx, d.Filter.Replies, ids); err == nil {
			d.Left, err = s.svc.PurgeLeft(ctx)
		}
		if err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	if d.Boards, err = s.svc.BoardsFor(ctx, me); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Sections, err = s.svc.SectionsOf(ctx, d.Boards); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, status, views.PostsAdminPage(s.page(r, i18n.T(ctx, "mod.tab.posts")), d))
}

func (s *Server) postsManage(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	me := currentUser(ctx)
	ids := pickedIDs(r)
	if len(ids) == 0 {
		s.renderPostsAdmin(w, r, http.StatusUnprocessableEntity, views.Managed{Err: "err.manage_none"})
		return
	}
	f, _, _ := s.postFilter(r.URL.Query())
	action, reason := r.PostFormValue("action"), r.PostFormValue("reason")
	var done, skipped int
	var err error
	if f.Replies {
		done, skipped, err = s.svc.ManageReplies(ctx, me, ids, action, reason)
	} else {
		done, skipped, err = s.svc.ManageThreads(ctx, me, ids, action, reason, atoi(r.PostFormValue("to"), 0))
		// 可能移进了不是谁都能看的版块、清掉了一批广告：公共的榜单跟着变。中途出错的，前面几个也已经改了
		if action == "delete" {
			s.dropThreads(ids...)
			s.stats.expire()
			s.helped.forget()
		} else {
			s.forgetShared()
		}
	}
	if key := formKey(err); key != "" {
		s.renderPostsAdmin(w, r, http.StatusUnprocessableEntity, views.Managed{Err: key})
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.managedBack(w, r, "/admin/posts", done, skipped)
}

// ---- 两边都用的 ----

func pickedIDs(r *http.Request) []int {
	var ids []int
	for _, v := range r.PostForm["id"] {
		if id := atoi(v, 0); id > 0 {
			ids = append(ids, id)
		}
	}
	return ids
}

// formKey 是表单错误里的那一句，不是表单错误时是空的。
func formKey(err error) string {
	var fe forum.FormError
	if errors.As(err, &fe) {
		for _, k := range fe {
			return k
		}
	}
	return ""
}

// managedBack 回到处理之前的那个筛选，顶上说做成了几个。
func (s *Server) managedBack(w http.ResponseWriter, r *http.Request, path string, done, skipped int, flags ...string) {
	q := r.URL.Query()
	for _, f := range flags {
		q.Set(f, "1")
	}
	q.Set("done", strconv.Itoa(done))
	q.Set("skipped", strconv.Itoa(skipped))
	redirect(w, r, path+"?"+q.Encode())
}

// toPage 换到同样筛选的另一页：最后一页的都处理完了，那一页就空了。
func toPage(w http.ResponseWriter, r *http.Request, page int) {
	q := r.URL.Query()
	q.Set("page", strconv.Itoa(page))
	redirect(w, r, r.URL.Path+"?"+q.Encode())
}

func managedOf(q url.Values) views.Managed {
	return views.Managed{Did: q.Has("done"), Removed: q.Has("removed"), Purged: q.Has("purged"), Done: max(atoi(q.Get("done"), 0), 0), Skipped: max(atoi(q.Get("skipped"), 0), 0)}
}
