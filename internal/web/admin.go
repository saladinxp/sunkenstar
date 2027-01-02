package web

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// ---- 后台：首页，还有版块和分区、首页展示、登录方式三页 ----
// 别的后台页面在各自的文件里（mailset.go、words.go……），菜单在 views/side.go。

// admin 是后台的首页。
func (s *Server) admin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	stats, err := s.cachedStats(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	logs, _, err := s.svc.ModLogs(ctx, 1, 8)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := views.AdminData{
		Stats: *stats, Logs: logs, Checks: s.adminChecks(r), Clock: s.svc.LocalNow(),
		Welcome: r.URL.Query().Get("welcome") == "1",
	}
	if d.Gone, err = s.svc.LogsGone(ctx, logs); err != nil {
		s.serverError(w, r, err)
		return
	}
	days, ok, err := s.figures.soon(ctx, forum.Span30Days, overviewWait, s.count(forum.Span30Days))
	if err != nil {
		s.log.Warn("数后台概况的走势失败", "err", err) // 数字那一排不显示，别的照常
	}
	d.Days, d.Counting = days, !ok && err == nil
	if d.Orders, err = s.svc.ShopWaiting(ctx); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Latest, err = s.svc.LatestThreads(ctx, overviewRows); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.People, err = s.svc.Newcomers(ctx, overviewRows); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, views.AdminPage(s.page(r, i18n.T(ctx, "admin.heading")), d))
}

// overviewWait 是打开概况时最多等数字多久。一亿条帖子的站重启后第一次要数二十秒，先让人看到别的。
const overviewWait = time.Second

// overviewRows 是概况上"最新帖子"、"新来的人"各列几个。
const overviewRows = 6

// adminFind 是"找设置"。边打边找时只回列表，空着就什么都不列（菜单照常显示）。
func (s *Server) adminFind(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if isHTMX(r) {
		w.Header().Set("Vary", "HX-Request")
		if q == "" {
			w.WriteHeader(http.StatusOK)
			return
		}
		s.render(w, r, http.StatusOK, views.AdminFoundList(views.FindAdmin(ctx, q)))
		return
	}
	s.render(w, r, http.StatusOK, views.AdminFindPage(s.page(r, i18n.T(ctx, "find.heading")), q, views.FindAdmin(ctx, q)))
}

// adminChecks 是首页上的"运行状况"：几件站长要心里有数的事，点了去那一页。读不到的那一行不显示，不耽误打开后台。
func (s *Server) adminChecks(r *http.Request) []views.AdminCheck {
	ctx := r.Context()
	t := func(key string, args ...any) string { return i18n.T(ctx, key, args...) }
	var out []views.AdminCheck
	add := func(key, label, url, state, text string) {
		out = append(out, views.AdminCheck{Key: key, Label: label, URL: url, State: state, Text: text})
	}

	switch u := s.upd.Status(); {
	case u.Available:
		add("version", t("admin.version"), "/admin/update", "warn", u.Current+" · "+t("upd.found", u.Latest.Version))
	case !u.Enabled:
		add("version", t("admin.version"), "/admin/update", "off", u.Current+" · "+t("admin.check_noupd"))
	case u.CheckErr != "":
		add("version", t("admin.version"), "/admin/update", "warn", u.Current+" · "+t("upd.check_failed"))
	case u.CheckedAt.IsZero():
		add("version", t("admin.version"), "/admin/update", "ok", u.Current)
	default:
		add("version", t("admin.version"), "/admin/update", "ok", u.Current+" · "+t("upd.latest"))
	}

	if d, ok, err := s.dbNow.soon(ctx, struct{}{}, overviewWait, s.readDatabase); err != nil {
		s.log.Warn("看数据库多大失败", "err", err)
	} else if !ok {
		add("database", t("dbs.heading"), "/admin/database", "off", t("admin.check_counting"))
	} else if text, warn := s.moveCheck(ctx); text != "" {
		state := "ok"
		if warn {
			state = "warn"
		}
		add("database", t("dbs.heading"), "/admin/database", state, text)
	} else if need := d.Need(); need != "" {
		add("database", t("dbs.heading"), "/admin/database", "warn", d.Short(ctx)+" · "+t("dbs.need_"+need))
	} else {
		add("database", t("dbs.heading"), "/admin/database", "ok", d.Short(ctx))
	}

	if text, bad := s.baseCheck(r); bad {
		add("base", t("base.heading"), "/admin/site#base", "warn", text)
	}

	b := s.bak.Status()
	switch {
	case b.Last != nil && b.Last.Err != "":
		add("backup", t("admin.backup"), "/admin/backup", "warn", t("bak.failed"))
	case len(b.Files) == 0:
		add("backup", t("admin.backup"), "/admin/backup", "warn", t("admin.check_nobak"))
	case b.Keep == 0:
		add("backup", t("admin.backup"), "/admin/backup", "warn", t("admin.check_bakoff", i18n.RelTime(ctx, b.Files[0].Time)))
	default:
		add("backup", t("admin.backup"), "/admin/backup", "ok", t("admin.check_bak", i18n.RelTime(ctx, b.Files[0].Time)))
	}
	// 每天的备份包不带图片，没设异地备份的话图片只有这一份。图片存在对象存储或图床的站没有这一行。
	switch rem := b.Remote; {
	case !b.Uploads:
	case rem == nil || !rem.Images:
		add("images", t("admin.check_images"), "/admin/backup", "warn", t("admin.check_noimg"))
	case rem.Last != nil && (rem.Last.Err != "" || rem.Last.Images != nil && rem.Last.Images.Err != ""):
		add("images", t("admin.check_images"), "/admin/backup", "warn", t("admin.check_imgbad"))
	default:
		add("images", t("admin.check_images"), "/admin/backup", "ok", t("admin.check_img"))
	}

	if m := s.mailNow.Load(); m.sender != nil {
		add("mail", t("admin.mail"), "/admin/mail", "ok", t("admin.mail_on", m.sender.Name(), m.from))
	} else {
		add("mail", t("admin.mail"), "/admin/mail", "warn", t("admin.check_nomail"))
	}

	var ways []string
	for _, name := range forum.Providers {
		if s.ext().oauth[name] != nil {
			ways = append(ways, views.ProviderLabel(ctx, name))
		}
	}
	if s.ext().sms != nil {
		ways = append(ways, t("admin.sms"))
	}
	if len(ways) > 0 {
		add("signin", t("admin.signin"), "/admin/signin", "ok", strings.Join(ways, t("settings.comma")))
	} else {
		add("signin", t("admin.signin"), "/admin/signin", "off", t("admin.check_off"))
	}

	if rs, err := s.svc.ReviewSettings(ctx); err != nil {
		s.log.Error("读先审后发的设置失败", "err", err)
	} else if rs.Mode == forum.ReviewOff && rs.Flagged {
		add("review", t("review.heading"), "/admin/review/settings", "ok", t("admin.check_flagged"))
	} else if rs.On() {
		add("review", t("review.heading"), "/admin/review/settings", "ok", t("review.mode."+rs.Mode))
	} else {
		add("review", t("review.heading"), "/admin/review/settings", "off", t("admin.check_off"))
	}

	if ai := s.aiNow.Load(); ai.client != nil && s.aiq.stuck() {
		add("ai", t("ai.heading"), "/admin/ai", "warn", t("admin.check_stuck"))
	} else if ai.client != nil {
		add("ai", t("ai.heading"), "/admin/ai", "ok", ai.client.Model)
	} else {
		add("ai", t("ai.heading"), "/admin/ai", "off", t("admin.check_off"))
	}
	if c := s.picNow.Load(); c.client != nil && s.picq.stuck() {
		add("picreview", t("picreview.heading"), "/admin/picreview", "warn", t("admin.check_stuck"))
	} else if c.client != nil {
		add("picreview", t("picreview.heading"), "/admin/picreview", "ok", t("picreview.p."+c.set.Provider))
	} else {
		add("picreview", t("picreview.heading"), "/admin/picreview", "off", t("admin.check_off"))
	}
	return out
}

// boardsData 是"版块和分区"、"新建版块"两页的数据。
func (s *Server) boardsData(r *http.Request) (d views.BoardsData, err error) {
	ctx := r.Context()
	if d.Boards, err = s.svc.Boards(ctx); err != nil {
		return d, err
	}
	if d.Sections, err = s.svc.Sections(ctx); err != nil {
		return d, err
	}
	if d.BoardMods, err = s.svc.AllBoardMods(ctx); err != nil {
		return d, err
	}
	d.Gone = boardGone(r.URL.Query(), d.Boards)
	d.Empty, err = s.svc.EmptyBoards(ctx, d.Boards)
	return d, err
}

func (s *Server) boardsAdmin(w http.ResponseWriter, r *http.Request) {
	s.renderBoards(w, r, http.StatusOK, views.SectionForm{})
}

// renderBoards 显示"版块和分区"；sec 是没保存成的分区。
func (s *Server) renderBoards(w http.ResponseWriter, r *http.Request, status int, sec views.SectionForm) {
	d, err := s.boardsData(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Section = sec
	s.render(w, r, status, views.BoardsPage(s.page(r, i18n.T(r.Context(), "admin.boards_page")), d))
}

func (s *Server) boardNew(w http.ResponseWriter, r *http.Request) {
	s.renderBoardNew(w, r, http.StatusOK, views.BoardForm{Color: "ink", Week: forum.WeekText(forum.DefaultWeek())}, nil)
}

func (s *Server) renderBoardNew(w http.ResponseWriter, r *http.Request, status int, f views.BoardForm, errs map[string]string) {
	d, err := s.boardsData(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Form, d.Errors, d.Palette = f, errs, forum.Palette
	if d.Form.Position == 0 {
		d.Form.Position = (len(d.Boards) + 1) * 10
	}
	s.render(w, r, status, views.BoardNewPage(s.page(r, i18n.T(r.Context(), "admin.new_board")), d))
}

func (s *Server) frontAdmin(w http.ResponseWriter, r *http.Request) {
	s.renderFront(w, r, http.StatusOK, nil)
}

// renderFront 显示"首页展示"。fill 改动默认的数据（没通过校验的表单），可以为 nil。
func (s *Server) renderFront(w http.ResponseWriter, r *http.Request, status int, fill func(*views.FrontData)) {
	ctx := r.Context()
	art, err := s.svc.HeroArt(ctx)
	if err != nil {
		s.log.Error("读首屏插画设置失败", "err", err)
	}
	d := views.FrontData{
		Hero:   views.HeroForm{Form: art, Saved: art, Upload: s.uploadEnabled(), MaxMB: s.ext().cfg.UploadMaxMB},
		Topics: s.topicsForm(ctx),
	}
	if fill != nil {
		fill(&d)
	}
	s.render(w, r, status, views.FrontPage(s.page(r, i18n.T(ctx, "admin.front")), d))
}

func (s *Server) signinAdmin(w http.ResponseWriter, r *http.Request) {
	s.renderSignin(w, r, http.StatusOK, nil)
}

// renderSignin 显示"登录方式"。fill 改动默认的数据，可以为 nil。
func (s *Server) renderSignin(w http.ResponseWriter, r *http.Request, status int, fill func(*views.SigninData)) {
	d := views.SigninData{SMS: s.smsData(r), OAuth: s.oauthStatus()}
	var err error
	if d.Stats, d.All, d.Only, err = s.svc.SigninStats(r.Context(), s.ext().cfg.OIDCURL); err != nil {
		s.log.Error("数登录方式有几个人用失败", "err", err)
	}
	if status == http.StatusOK {
		if d.Done = r.URL.Query().Get("done"); d.Done != "off" && d.Done != "sms" && !slices.Contains(forum.Providers, d.Done) {
			d.Done = ""
		}
	}
	if fill != nil {
		fill(&d)
	}
	noStore(w) // 没存成时，刚填的密钥还在表单里
	s.render(w, r, status, views.SigninPage(s.page(r, i18n.T(r.Context(), "admin.signin")), d))
}
