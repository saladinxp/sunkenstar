package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// ---- 星砂充值（官方插件）：大家用的 ----

// topupBox 是钱包页上"充值"那一块，插件没开时是 nil。
func (s *Server) topupBox(r *http.Request) (*views.TopupBox, error) {
	ctx := r.Context()
	if !s.pluginOn(ctx, forum.PluginTopup) {
		return nil, nil
	}
	t, err := s.svc.TopupShop(ctx)
	if err != nil {
		return nil, err
	}
	return &views.TopupBox{Shop: t, Verify: s.svc.NeedsVerify(currentUser(ctx))}, nil
}

// walletTopup 用一个充值码 POST /wallet/topup。
func (s *Server) walletTopup(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	me, code := currentUser(ctx), r.PostFormValue("code")
	var n int
	var err error
	msg, status := "", http.StatusUnprocessableEntity
	if !s.allowMe(s.topupLimit, r) {
		msg, status = i18n.T(ctx, "err.rate_limited"), http.StatusTooManyRequests
	} else {
		n, err = s.svc.Topup(ctx, me, code)
	}
	switch {
	case msg != "":
	case errors.Is(err, forum.ErrTopupCode):
		msg = i18n.T(ctx, "topup.err_code")
	case errors.Is(err, forum.ErrTopupUsed):
		msg = i18n.T(ctx, "topup.err_used")
	case errors.Is(err, forum.ErrTopupMine):
		msg = i18n.T(ctx, "topup.err_mine")
	case errors.Is(err, forum.ErrTopupOff):
		msg = i18n.T(ctx, "topup.err_off")
	case err != nil:
		s.handleErr(w, r, err)
		return
	}
	if msg == "" {
		s.log.Info("用户用了一个充值码", "user", me.Username, "coins", n)
		redirect(w, r, "/wallet?ok=topup#topup")
		return
	}
	d, err := s.walletData(r, 1)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Topup == nil { // 刚好关掉了
		s.notFound(w, r)
		return
	}
	d.Topup.Err, d.Topup.Code = msg, code
	s.render(w, r, status, views.WalletPage(s.page(r, i18n.T(ctx, "wallet.title")), d))
}

// ---- 星砂充值：后台 ----

func (s *Server) topupAdmin(w http.ResponseWriter, r *http.Request) {
	s.renderTopupAdmin(w, r, http.StatusOK, func(d *views.TopupAdminData) {
		switch r.URL.Query().Get("done") {
		case "shop":
			d.Msg = i18n.T(r.Context(), "settings.saved")
		case "deleted":
			d.Msg = i18n.T(r.Context(), "topup.deleted")
		}
	})
}

func (s *Server) renderTopupAdmin(w http.ResponseWriter, r *http.Request, status int, fill func(*views.TopupAdminData)) {
	ctx := r.Context()
	d := views.TopupAdminData{On: s.pluginOn(ctx, forum.PluginTopup), Page: max(atoi(r.URL.Query().Get("page"), 1), 1), Now: s.svc.Now()}
	var err error
	if d.Rows, d.More, err = s.svc.TopupBatches(ctx, d.Page); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Shop, err = s.svc.TopupShop(ctx); err != nil {
		s.serverError(w, r, err)
		return
	}
	fill(&d)
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, status, views.TopupAdminPage(s.page(r, i18n.T(ctx, "plugin.topup")), d))
}

// topupNew 生成一批 POST /admin/plugins/topup/batches，去看这一批的码。
func (s *Server) topupNew(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	num := func(name string) int { return atoi(strings.TrimSpace(r.PostFormValue(name)), -1) }
	in := forum.TopupInput{Name: r.PostFormValue("name"), Amount: num("amount"), Count: num("count"), Days: num("days")}
	if strings.TrimSpace(r.PostFormValue("days")) == "" {
		in.Days = 0
	}
	u := currentUser(ctx)
	b, err := s.svc.NewTopupBatch(ctx, u, in)
	var fe forum.FormError
	if errors.As(err, &fe) {
		s.renderTopupAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.TopupAdminData) { d.Errors, d.Form = fe, r.PostForm })
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员生成了一批充值码", "user", u.Username, "batch", b.ID, "coins", b.Amount, "count", b.Count)
	redirect(w, r, "/admin/plugins/topup/"+strconv.Itoa(b.ID)+"?done=new")
}

// topupShopSave 存去哪买 POST /admin/plugins/topup/shop。
func (s *Server) topupShopSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	t := forum.TopupShop{URL: r.PostFormValue("url"), Note: r.PostFormValue("note")}
	err := s.svc.SetTopupShop(ctx, currentUser(ctx), t)
	var fe forum.FormError
	if errors.As(err, &fe) {
		s.renderTopupAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.TopupAdminData) { d.Errors, d.Shop = fe, t })
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员改了去哪买充值码", "user", currentUser(ctx).Username)
	redirect(w, r, "/admin/plugins/topup?done=shop#where")
}

// topupFind 查一个码 POST /admin/plugins/topup/find。用 POST：码不该留在地址栏和访问日志里。
func (s *Server) topupFind(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	code := strings.TrimSpace(r.PostFormValue("code"))
	use, b, err := s.svc.FindTopup(r.Context(), code)
	if err != nil && !errors.Is(err, forum.ErrTopupCode) {
		s.serverError(w, r, err)
		return
	}
	s.renderTopupAdmin(w, r, http.StatusOK, func(d *views.TopupAdminData) {
		d.Find = &views.TopupFound{Code: code}
		if err == nil {
			d.Find.Use, d.Find.Batch = &use, &b
		}
	})
}

// topupBatch 是一批里的码 GET /admin/plugins/topup/{id}。
func (s *Server) topupBatch(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx, q := r.Context(), r.URL.Query()
	d := views.TopupBatchData{Page: max(atoi(q.Get("page"), 1), 1), Now: s.svc.Now()}
	var err error
	if d.Row, err = s.svc.TopupBatch(ctx, id); err != nil {
		s.handleErr(w, r, err)
		return
	}
	if d.Fresh, err = s.svc.TopupFresh(ctx, id); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Used, d.More, err = s.svc.TopupUsed(ctx, id, d.Page); err != nil {
		s.serverError(w, r, err)
		return
	}
	switch q.Get("done") {
	case "new":
		d.Msg = i18n.T(ctx, "topup.made")
	case "off":
		d.Msg = i18n.T(ctx, "topup.done_off")
	case "on":
		d.Msg = i18n.T(ctx, "topup.done_on")
	case "keep":
		d.Err = i18n.T(ctx, "topup.err_keep")
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, http.StatusOK, views.TopupBatchPage(s.page(r, i18n.T(ctx, "plugin.topup")), d))
}

// topupCodes 把没用过的码下载成一个文本文件，一行一个，发卡网一般就要这样的。
func (s *Server) topupCodes(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	b, err := s.svc.TopupBatch(ctx, id)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	cs, err := s.svc.TopupFresh(ctx, id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.log.Info("管理员下载了充值码", "user", currentUser(ctx).Username, "batch", id, "count", len(cs))
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Content-Disposition", `attachment; filename="codes-`+strconv.Itoa(b.Amount)+"-"+strconv.Itoa(id)+`.txt"`)
	h.Set("Cache-Control", "no-store")
	if len(cs) > 0 {
		_, _ = w.Write([]byte(strings.Join(cs, "\r\n") + "\r\n"))
	}
}

// topupDo 是一批的两个按钮 POST /admin/plugins/topup/{id}/{do}：停用或者启用、删掉。
func (s *Server) topupDo(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	u, do, to := currentUser(ctx), r.PathValue("do"), "/admin/plugins/topup/"+strconv.Itoa(id)
	var err error
	switch do {
	case "off", "on":
		err = s.svc.SetTopupOff(ctx, u, id, do == "off")
		to += "?done=" + do
	case "delete":
		err = s.svc.DeleteTopupBatch(ctx, u, id)
		if errors.Is(err, forum.ErrTopupKeep) {
			redirect(w, r, to+"?done=keep")
			return
		}
		to = "/admin/plugins/topup?done=deleted"
	default:
		err = forum.ErrNotFound
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员动了一批充值码", "user", u.Username, "batch", id, "do", do)
	redirect(w, r, to)
}

// topupFlash 是刚充完时说的那句，数从流水里取：地址栏里写的不作数。
func (s *Server) topupFlash(r *http.Request, d *views.WalletData) {
	if d.Topup == nil || d.Page > 1 || len(d.Logs) == 0 {
		return
	}
	if l := d.Logs[0]; l.Reason == "topup" && s.svc.Now().Sub(l.CreatedAt) < 5*time.Minute {
		d.Topup.Msg = i18n.T(r.Context(), "topup.got", l.Amount, currentUser(r.Context()).Coins)
	}
}
