package web

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/shopitem"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/upload"
	"sunkenstar/internal/web/views"
)

// ---- 会员（官方插件） ----

// vipLook 是页面上到处要用的：会员叫什么、插件开没开。读不到时当作默认的。
func (s *Server) vipLook(ctx context.Context) views.VIPLook {
	set, err := s.svc.VIPSettings(ctx)
	if err != nil {
		s.log.Warn("读会员的设置失败", "err", err)
	}
	return views.VIPLook{Name: set.Name, On: s.pluginOn(ctx, forum.PluginVIP), Zone: s.svc.Zone()}
}

// vipGate 告诉不是会员的人这里要会员才能看。打开页面时是单独一页，别的请求（点表情、下载附件）只说一句。
func (s *Server) vipGate(w http.ResponseWriter, r *http.Request, e *forum.VIPError) {
	noStore(w)
	if isAPI(r) || isHTMX(r) || r.Method != http.MethodGet && r.Method != http.MethodHead {
		s.errorMsg(w, r, http.StatusForbidden, i18n.T(r.Context(), "vip.only", views.VIPName(r.Context())))
		return
	}
	title := e.Board.Name
	if e.Thread != nil {
		title = e.Thread.Title
	}
	p := s.page(r, title)
	p.NoIndex = true
	s.render(w, r, http.StatusForbidden, views.VIPGatePage(p, views.VIPGateData{Board: e.Board, Thread: e.Thread, Now: s.svc.Now()}))
}

// vipPage 是"会员"页 GET /vip：到什么时候、有什么用、拿什么换。
func (s *Server) vipPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if !s.pluginOn(ctx, forum.PluginVIP) {
		s.notFound(w, r)
		return
	}
	d := views.VIPData{Now: s.svc.Now()}
	var err error
	if d.Set, err = s.svc.VIPSettings(ctx); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Boards, err = s.svc.VIPBoards(ctx); err != nil {
		s.serverError(w, r, err)
		return
	}
	if s.pluginOn(ctx, forum.PluginShop) {
		if d.Shop, err = s.shopData(r); err != nil {
			s.serverError(w, r, err)
			return
		}
		d.Shop.Here = "/vip"
		d.Shop.Rows = slices.DeleteFunc(d.Shop.Rows, func(x forum.ShopRow) bool { return x.Kind != shopitem.KindVip })
	}
	p := s.page(r, views.VIPName(ctx))
	p.Canonical = "/vip"
	s.render(w, r, http.StatusOK, views.VIPPage(p, d))
}

// ---- 会员：后台 ----

func (s *Server) vipAdmin(w http.ResponseWriter, r *http.Request) {
	s.renderVIPAdmin(w, r, http.StatusOK, func(d *views.VIPAdminData) {
		ctx, q := r.Context(), r.URL.Query()
		d.To = q.Get("to")
		switch name := q.Get("who"); q.Get("done") {
		case "set":
			d.SetMsg = i18n.T(ctx, "rules.saved")
		case "give":
			d.Msg = i18n.T(ctx, "vip.done_give", name)
			if u, err := s.svc.UserByName(ctx, name); err == nil && forum.IsVIP(u, d.Now) {
				d.Msg = i18n.T(ctx, "vip.done_give_until", u.Username, views.VIPUntil(ctx, *u.VipUntil, d.Now))
				if slices.ContainsFunc(d.Users, func(x *ent.User) bool { return x.ID == u.ID }) { // 在这一页上，说在他那一行
					d.Who, d.WhoMsg, d.Msg = u.ID, d.Msg, ""
				}
			}
		case "take":
			d.Msg = i18n.T(ctx, "vip.done_take", name)
		default:
			d.Msg = pluginDone(ctx, q.Get("done"))
		}
	})
}

func (s *Server) renderVIPAdmin(w http.ResponseWriter, r *http.Request, status int, fill func(*views.VIPAdminData)) {
	ctx := r.Context()
	d := views.VIPAdminData{
		On: s.pluginOn(ctx, forum.PluginVIP), Shop: s.pluginOn(ctx, forum.PluginShop), Hosted: s.ext().usesImageHost(),
		Page: pageNo(r.URL.Query()), Now: s.svc.Now(), Days: "30",
	}
	var err error
	if d.Set, err = s.svc.VIPSettings(ctx); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Users, d.More, d.Total, err = s.svc.VIPUsers(ctx, d.Page); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Soon, err = s.svc.VIPEnding(ctx, 7*24*time.Hour); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Boards, err = s.svc.VIPBoards(ctx); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Items, err = s.svc.ShopItems(ctx, true); err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Items = slices.DeleteFunc(d.Items, func(x forum.ShopRow) bool { return x.Kind != shopitem.KindVip })
	fill(&d)
	s.render(w, r, status, views.VIPAdminPage(s.page(r, i18n.T(ctx, "plugin.vip")), d))
}

// vipSet 存叫什么和说明 POST /admin/plugins/vip。
func (s *Server) vipSet(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u, set := currentUser(ctx), forum.VIPSettings{Name: r.PostFormValue("name"), About: r.PostFormValue("about")}
	err := s.svc.SetVIPSettings(ctx, u, set)
	var fe forum.FormError
	if errors.As(err, &fe) {
		s.renderVIPAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.VIPAdminData) { d.Errors, d.Set = fe, set })
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员改了会员的名字和说明", "user", u.Username)
	redirect(w, r, "/admin/plugins/vip?done=set#set")
}

// vipGive 给一个人开通 POST /admin/plugins/vip/give。
func (s *Server) vipGive(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	me, name, days := currentUser(ctx), strings.TrimSpace(r.PostFormValue("to")), strings.TrimSpace(r.PostFormValue("days"))
	if days == "other" { // 没点那几样，自己填的
		days = strings.TrimSpace(r.PostFormValue("other"))
	}
	target, err := s.svc.UserByName(ctx, name)
	var until time.Time
	if err == nil {
		until, err = s.svc.GiveVIP(ctx, me, target, atoi(days, 0))
	}
	var fe forum.FormError
	if errors.Is(err, forum.ErrNotFound) || errors.Is(err, forum.ErrUserGone) {
		fe = forum.FormError{"to": "vip.err_nouser"}
	}
	if fe != nil || errors.As(err, &fe) {
		s.renderVIPAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.VIPAdminData) { d.Errors, d.To, d.Days = fe, name, days })
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员给人开通了会员", "user", me.Username, "target", target.Username, "days", days, "until", until)
	redirect(w, r, "/admin/plugins/vip?done=give&who="+url.QueryEscape(target.Username)+"#list")
}

// vipTake 收回一个人的会员 POST /admin/plugins/vip/take。
func (s *Server) vipTake(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	me := currentUser(ctx)
	target, err := s.svc.UserByName(ctx, strings.TrimSpace(r.PostFormValue("to")))
	if err == nil {
		err = s.svc.TakeVIP(ctx, me, target)
	}
	if err != nil && !errors.Is(err, forum.ErrVIPNone) { // 刚好到期了、连点了两下：本来就已经不是了
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员收回了会员", "user", me.Username, "target", target.Username)
	redirect(w, r, "/admin/plugins/vip?done=take&who="+url.QueryEscape(target.Username))
}

// ---- 会员版块里的图 ----

// storedKeyRe 从图片地址里取出它在存储里的 key。
var storedKeyRe = regexp.MustCompile(`/uploads/([0-9]{4}/[0-9]{2}/[0-9a-f]{32}\.(?:jpg|png|gif|webp))$`)

// postPic 是楼层里的一张图 GET /p/{id}/img/{token}：看得到这层楼才给（见 views/vip.go）。
func (s *Server) postPic(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	me := currentUser(r.Context())
	p, t, err := s.svc.PostFor(r.Context(), id, me)
	if err == nil && (p.DeletedAt != nil || t.DeletedAt != nil) && !forum.CanModerateThread(me, t) {
		err = forum.ErrNotFound
	}
	if err != nil {
		s.picErr(w, r, err)
		return
	}
	src := views.FindPic(p.BodyHTML, r.PathValue("token"))
	if v := s.svc.Veiled(src); v != nil && !forum.CanUnveil(me, t, p, v) {
		s.picVeiled(w, r, v)
		return
	}
	s.sendPic(w, r, src)
}

// threadPic 是主题的封面、缩略图 GET /t/{id}/img/{token}。
func (s *Server) threadPic(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	t, err := s.svc.ThreadFor(r.Context(), id, currentUser(r.Context()))
	if err != nil {
		s.picErr(w, r, err)
		return
	}
	s.sendPic(w, r, views.FindThreadPic(t, r.PathValue("token")))
}

// picErr 是图片不给看：img 里显示不了网页，只回状态码。
func (s *Server) picErr(w http.ResponseWriter, r *http.Request, err error) {
	noStore(w)
	var gate *forum.VIPError
	switch {
	case errors.As(err, &gate), errors.Is(err, forum.ErrLogin):
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
	case errors.Is(err, forum.ErrNotFound):
		http.NotFound(w, r)
	default:
		if r.Context().Err() == nil {
			s.log.Error("取会员版块里的图失败", "err", err)
		}
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
	}
}

// sendPic 把 src 这张图发给浏览器。原来的地址一个字也不露：存在对象存储里的由服务器取回来转发，不跳过去。
// 浏览器可以存着，但每次用之前都要回来问一声（no-cache）：会员到期以后就看不到了。CDN 不许存（private）。
func (s *Server) sendPic(w http.ResponseWriter, r *http.Request, src string) {
	if src == "" {
		noStore(w)
		http.NotFound(w, r)
		return
	}
	m := storedKeyRe.FindStringSubmatch(src)
	if m == nil {
		noStore(w)
		http.NotFound(w, r)
		return
	}
	key, h := m[1], w.Header()
	h.Set("Content-Type", upload.ContentType(key))
	h.Set("Cache-Control", "private, no-cache")
	h.Set("ETag", `"`+r.PathValue("token")+`"`)
	if f, err := upload.Open(s.cfg.UploadDir(), key); err == nil {
		defer f.Close()
		if st, err := f.Stat(); err == nil && st.Mode().IsRegular() {
			http.ServeContent(w, r, "", time.Time{}, f)
			return
		}
	}
	select { // 整张读进内存，同时最多几张
	case s.picSem <- struct{}{}:
		defer func() { <-s.picSem }()
	case <-r.Context().Done():
		return
	}
	data, err := s.readImage(r.Context(), key)
	if errors.Is(err, errPurged) {
		h.Del("ETag")
		s.picGone(w, r)
		return
	}
	if err != nil && r.Context().Err() == nil {
		// 以前存在对象存储、现在不用它了：只剩公开地址，从那里取。
		if from := s.ext().storedURL(key); from != "" {
			data, err = fetchPic(r.Context(), from)
		}
	}
	if err == nil {
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
		return
	}
	h.Del("ETag")
	h.Del("Content-Type")
	noStore(w)
	// 正文里写的是别的网站的地址（长得像论坛存的图，本地没有）：那本来就不是这里的图。
	if u, uerr := url.Parse(src); uerr == nil && u.Host != "" && !s.ownHost(r, u.Host) {
		http.Redirect(w, r, src, http.StatusFound)
		return
	}
	if r.Context().Err() == nil {
		s.log.Warn("会员版块里的图取不到", "key", key, "err", err)
	}
	http.NotFound(w, r)
}

// picClient 从对象存储的公开地址取图。地址是站长自己填的。
var picClient = &http.Client{Timeout: time.Minute}

func fetchPic(ctx context.Context, from string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, from, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	res, err := picClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New(res.Status)
	}
	return upload.ReadLimit(res.Body, thumbMaxBytes)
}

// ownHost 表示 host 是论坛自己。
func (s *Server) ownHost(r *http.Request, host string) bool {
	if strings.EqualFold(host, r.Host) {
		return true
	}
	u, err := url.Parse(s.baseURL())
	return err == nil && strings.EqualFold(host, u.Host)
}

// lockedList 是给不是会员的人看的会员版块列表：只留标题，去掉封面和缩略图。
func lockedList(ts []*ent.Thread) {
	for _, t := range ts {
		t.VideoCover, t.VideoThumb, t.ImageThumb, t.ImageURL, t.ImageCount = "", "", "", "", 0
	}
}
