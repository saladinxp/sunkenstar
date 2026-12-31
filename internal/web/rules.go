package web

import (
	"cmp"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// 后台的注册规则、发帖限制、经验和星砂、封 IP（见 forum 包 rules.go、points.go、ipban.go）。

// ---- 同一个 IP 一天注册几个 ----

// regCounter 记每个 IP 今天注册了几个账号。只在内存里，重启以后从头数。
type regCounter struct {
	mu  sync.Mutex
	day string
	n   map[string]int
}

func (c *regCounter) at(day, ip string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.day != day {
		return 0
	}
	return c.n[ip]
}

func (c *regCounter) add(day, ip string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.day != day || c.n == nil {
		c.day, c.n = day, map[string]int{}
	}
	c.n[ip]++
}

// regsFull 表示这个 IP 今天注册的账号够多了，不能再注册。
func (s *Server) regsFull(r *http.Request) bool {
	rules, err := s.svc.Rules(r.Context())
	if err != nil {
		s.log.Error("读取注册规则失败", "err", err)
		return false
	}
	return rules.RegPerIP > 0 && s.regs.at(s.svc.Today(), ipKey(client(r.Context()).ip)) >= rules.RegPerIP
}

func (s *Server) regDone(r *http.Request) {
	s.regs.add(s.svc.Today(), ipKey(client(r.Context()).ip))
}

// ---- 封掉的 IP ----

// openPath 表示关站时、封了 IP 时也能打开这个地址（见 closedOpen）。
func openPath(path string) bool {
	if path == "/oauth/signup" { // 不收新人
		return false
	}
	for _, p := range closedOpen {
		if path == p || strings.HasPrefix(path, p) && (strings.HasSuffix(p, "/") || strings.HasPrefix(path, p+"/")) {
			return true
		}
	}
	return false
}

// ipGuard 拦住封掉的 IP。登录页一直开着，管理员登录以后不受限制，所以封错了自己也进得来。
func (s *Server) ipGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		banned, read := s.svc.IPBanned(client(ctx).ip)
		if !banned || openPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if u := currentUser(ctx); u != nil && u.Role == user.RoleAdmin {
			next.ServeHTTP(w, r)
			return
		}
		if read && r.URL.Path != "/register" && r.URL.Path != "/oauth/signup" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if read {
			s.errorMsg(w, r, http.StatusForbidden, "err.ip_read")
			return
		}
		p := s.page(r, i18n.T(ctx, "ipban.title"))
		p.Bare, p.NoIndex = true, true
		p.Notice = nil
		s.render(w, r, http.StatusForbidden, views.StopPage(p, "BLOCKED", i18n.T(ctx, "ipban.title"), i18n.T(ctx, "ipban.body"), "/login?next="+url.QueryEscape("/")))
	})
}

// ---- 后台页面 ----

func (s *Server) registerAdmin(w http.ResponseWriter, r *http.Request) {
	rules, err := s.svc.Rules(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	names, preset := rules.BlockedNames()
	s.renderRegisterAdmin(w, r, http.StatusOK, views.RegisterRulesData{
		Names: strings.Join(names, "\n"), Preset: preset, MailOnly: strings.Join(rules.MailOnly, "\n"), MailDeny: strings.Join(rules.MailDeny, "\n"),
		PerIP: views.Num(rules.RegPerIP), Rename: cmp.Or(rules.Rename, forum.RenameDefault), Saved: r.URL.Query().Get("saved") == "1",
	})
}

func (s *Server) renderRegisterAdmin(w http.ResponseWriter, r *http.Request, status int, d views.RegisterRulesData) {
	s.render(w, r, status, views.RegisterRulesPage(s.page(r, i18n.T(r.Context(), "rules.register")), d))
}

func (s *Server) registerRulesSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	d := views.RegisterRulesData{Names: r.PostFormValue("names"), MailOnly: r.PostFormValue("mail_only"), MailDeny: r.PostFormValue("mail_deny"), PerIP: r.PostFormValue("reg_per_ip"), Rename: r.PostFormValue("rename")}
	err := s.svc.SetRegisterRules(ctx, currentUser(ctx), forum.RegisterRulesInput{Names: d.Names, MailOnly: d.MailOnly, MailDeny: d.MailDeny, RegPerIP: formNumber(d.PerIP), Rename: d.Rename})
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		d.Errors = fe
		s.renderRegisterAdmin(w, r, http.StatusUnprocessableEntity, d)
	case err != nil:
		s.handleErr(w, r, err)
	default:
		redirect(w, r, "/admin/register?saved=1")
	}
}

// formNumber 读表单里的数字：没填是 0，填的不是数字是 -1，交给业务层报错。
func formNumber(v string) int {
	if v = strings.TrimSpace(v); v == "" {
		return 0
	}
	return atoi(v, -1)
}

func (s *Server) paceAdmin(w http.ResponseWriter, r *http.Request) {
	rules, err := s.svc.Rules(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := views.NumbersData{Saved: r.URL.Query().Get("saved") == "1", Values: map[string]string{
		"wait": views.Num(rules.Wait), "gap": views.Num(rules.Gap), "threads": views.Num(rules.Threads), "replies": views.Num(rules.Replies), "edit": views.Num(rules.Edit),
	}}
	s.render(w, r, http.StatusOK, views.PacePage(s.page(r, i18n.T(r.Context(), "rules.pace")), d))
}

func (s *Server) paceSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	n := func(name string) int { return formNumber(r.PostFormValue(name)) }
	err := s.svc.SetPostRules(ctx, currentUser(ctx), forum.PostRulesInput{Wait: n("wait"), Gap: n("gap"), Threads: n("threads"), Replies: n("replies"), Edit: n("edit")})
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		d := views.NumbersData{Errors: fe, Values: formValues(r, views.PaceFields)}
		s.render(w, r, http.StatusUnprocessableEntity, views.PacePage(s.page(r, i18n.T(ctx, "rules.pace")), d))
	case err != nil:
		s.handleErr(w, r, err)
	default:
		redirect(w, r, "/admin/pace?saved=1")
	}
}

func (s *Server) reportHideAdmin(w http.ResponseWriter, r *http.Request) {
	h, err := s.svc.ReportHide(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := views.NumbersData{Saved: r.URL.Query().Get("saved") == "1", Values: map[string]string{
		"people": views.Num(h.People), "days": views.Num(h.Days), "skip": views.OnOff(h.SkipWrong),
	}}
	s.render(w, r, http.StatusOK, views.ReportHidePage(s.page(r, i18n.T(r.Context(), "rephide.heading")), d))
}

func (s *Server) reportHideSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	v := formValues(r, []string{"people", "days", "skip"})
	h := forum.ReportHide{People: formNumber(v["people"]), Days: formNumber(v["days"]), SkipWrong: v["skip"] == "1"}
	if v["people"] == "more" { // 选了"更多"，人数填在另一个框里；空着不能当成 0，那是不隐藏
		v["people"] = strings.TrimSpace(r.PostFormValue("people_n"))
		h.People = atoi(v["people"], -1)
	}
	err := s.svc.SetReportHide(ctx, currentUser(ctx), h)
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		d := views.NumbersData{Errors: fe, Values: v}
		s.render(w, r, http.StatusUnprocessableEntity, views.ReportHidePage(s.page(r, i18n.T(ctx, "rephide.heading")), d))
	case err != nil:
		s.handleErr(w, r, err)
	default:
		s.log.Info("改了多人举报的设置", "people", h.People, "days", h.Days, "skip_wrong", h.SkipWrong)
		redirect(w, r, "/admin/report-hide?saved=1")
	}
}

func formValues(r *http.Request, names []string) map[string]string {
	m := map[string]string{}
	for _, name := range names {
		m[name] = r.PostFormValue(name)
	}
	return m
}

func (s *Server) pointsAdmin(w http.ResponseWriter, r *http.Request) {
	p := s.svc.Points()
	d := views.NumbersData{Saved: r.URL.Query().Get("saved") == "1", Values: map[string]string{}}
	for _, name := range forum.PointFields {
		d.Values[name] = views.Num(*p.Field(name))
	}
	s.render(w, r, http.StatusOK, views.PointsPage(s.page(r, i18n.T(r.Context(), "points.heading")), d))
}

func (s *Server) pointsSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	p := forum.DefaultPoints
	if r.PostFormValue("do") != "reset" {
		for _, name := range forum.PointFields {
			*p.Field(name) = formNumber(r.PostFormValue(name))
		}
	}
	err := s.svc.SetPoints(ctx, currentUser(ctx), p)
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		d := views.NumbersData{Errors: fe, Values: formValues(r, forum.PointFields)}
		s.render(w, r, http.StatusUnprocessableEntity, views.PointsPage(s.page(r, i18n.T(ctx, "points.heading")), d))
	case err != nil:
		s.handleErr(w, r, err)
	default:
		redirect(w, r, "/admin/points?saved=1")
	}
}

func (s *Server) ipAdmin(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	d := views.IPBanData{Net: q.Get("net"), Duration: "7d", Done: q.Get("done")}
	s.renderIPAdmin(w, r, http.StatusOK, d)
}

func (s *Server) renderIPAdmin(w http.ResponseWriter, r *http.Request, status int, d views.IPBanData) {
	ctx := r.Context()
	bans, err := s.svc.IPBans(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Bans, d.Mine, d.Now = bans, client(ctx).ip, s.svc.LocalNow()
	s.render(w, r, status, views.IPBanPage(s.page(r, i18n.T(ctx, "ipban.heading")), d))
}

func (s *Server) ipBan(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	d := views.IPBanData{Net: r.PostFormValue("net"), Read: r.PostFormValue("kind") == "read", Duration: r.PostFormValue("duration"), Note: r.PostFormValue("note")}
	err := s.svc.AddIPBan(ctx, currentUser(ctx), forum.IPBanInput{Net: d.Net, Read: d.Read, Duration: d.Duration, Note: d.Note, Mine: client(ctx).ip})
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		d.Errors = fe
		s.renderIPAdmin(w, r, http.StatusUnprocessableEntity, d)
	case err != nil:
		s.handleErr(w, r, err)
	default:
		s.log.Info("管理员封了 IP", "user", currentUser(ctx).Username, "net", d.Net, "read", d.Read, "duration", d.Duration)
		redirect(w, r, "/admin/ip?done=ban")
	}
}

func (s *Server) ipUnban(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	if err := s.svc.RemoveIPBan(ctx, currentUser(ctx), r.PostFormValue("net")); err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员解开了 IP", "user", currentUser(ctx).Username, "net", r.PostFormValue("net"))
	redirect(w, r, "/admin/ip?done=unban")
}
