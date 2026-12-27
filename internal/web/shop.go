package web

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"sunkenstar/internal/auth"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/upload"
	"sunkenstar/internal/web/views"
)

// ---- 官方插件 ----

// pluginOn 表示官方插件 key 开着。读不到设置时当作没开。
func (s *Server) pluginOn(ctx context.Context, key string) bool {
	on, err := s.svc.PluginOn(ctx, key)
	if err != nil {
		s.log.Warn("读插件的开关失败", "plugin", key, "err", err)
	}
	return on
}

func (s *Server) pluginsAdmin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	d := views.PluginsData{At: r.URL.Query().Get("at")}
	switch r.URL.Query().Get("done") {
	case "on":
		d.Msg = i18n.T(ctx, "plugin.done_on")
	case "off":
		d.Msg = i18n.T(ctx, "plugin.done_off")
	}
	for _, k := range forum.Plugins {
		row := views.PluginRow{Key: k, On: s.pluginOn(ctx, k)}
		if k == forum.PluginShop {
			row.URL = "/admin/plugins/shop"
			n, err := s.svc.ShopWaiting(ctx)
			if err != nil {
				s.serverError(w, r, err)
				return
			}
			if n > 0 {
				row.Todo = i18n.T(ctx, "shop.waiting", n)
			}
		}
		if k == forum.PluginTopup {
			row.URL = "/admin/plugins/topup"
		}
		if k == forum.PluginVIP {
			row.URL = "/admin/plugins/vip"
		}
		d.Rows = append(d.Rows, row)
	}
	s.render(w, r, http.StatusOK, views.PluginsPage(s.page(r, i18n.T(ctx, "plugin.heading")), d))
}

// pluginToggle 打开或者关掉一个官方插件 POST /admin/plugins/{key}/toggle（on=1 是打开）。
func (s *Server) pluginToggle(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	u, key, on := currentUser(r.Context()), r.PathValue("key"), r.PostFormValue("on") == "1"
	if err := s.svc.SetPlugin(r.Context(), u, key, on); err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员打开或者关掉了官方插件", "user", u.Username, "plugin", key, "on", on)
	done := "off"
	if on {
		done = "on"
	}
	if r.PostFormValue("back") != "" { // 在它自己那一页上点的，回那一页
		redirect(w, r, "/admin/plugins/"+key+"?done=plugin-"+done)
		return
	}
	redirect(w, r, "/admin/plugins?done="+done+"&at="+key+"#plugin-"+key)
}

// pluginDone 是在插件自己那一页上点了开关以后说的话，done 是地址里的那个词，别的词返回空的。
func pluginDone(ctx context.Context, done string) string {
	switch done {
	case "plugin-on":
		return i18n.T(ctx, "plugin.done_on")
	case "plugin-off":
		return i18n.T(ctx, "plugin.done_off")
	}
	return ""
}

// ---- 星砂商城：大家看的 ----

func (s *Server) shop(w http.ResponseWriter, r *http.Request) {
	s.renderShop(w, r, http.StatusOK, func(*views.ShopData) {})
}

func (s *Server) renderShop(w http.ResponseWriter, r *http.Request, status int, fill func(*views.ShopData)) {
	ctx := r.Context()
	if !s.pluginOn(ctx, forum.PluginShop) {
		s.notFound(w, r)
		return
	}
	d, err := s.shopData(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	fill(&d)
	p := s.page(r, i18n.T(ctx, "nav.shop"))
	p.Canonical = "/shop"
	s.render(w, r, status, views.ShopPage(p, d))
}

// shopData 是商城里现在能看到的东西，和看的人换得了哪些。
func (s *Server) shopData(r *http.Request) (views.ShopData, error) {
	ctx, d := r.Context(), views.ShopData{Have: map[int]bool{}}
	var err error
	if d.Rows, err = s.svc.ShopItems(ctx, false); err != nil {
		return d, err
	}
	if u := currentUser(ctx); u != nil {
		if d.Owned, err = s.svc.ShopOwned(ctx, u.ID); err != nil {
			return d, err
		}
		mine, err := s.svc.UserBadges(ctx, u.ID)
		if err != nil {
			return d, err
		}
		for _, row := range d.Rows {
			for _, b := range mine {
				if row.Emblem.Site > 0 && b.Site == row.Emblem.Site {
					d.Have[row.ID] = true
				}
			}
		}
		d.Key = shopKey()
		if s.svc.NeedsVerify(u) {
			d.Reason = i18n.T(ctx, "shop.verify")
		}
	}
	return d, nil
}

// shopKey 是一次"确定"的记号，连点两下只算一次。
func shopKey() string {
	k, _ := auth.NewToken()
	return k[:min(len(k), 24)]
}

// shopBuy 换一件 POST /shop/{id}。换好了去"我换过的"，兑换码在那里。
func (s *Server) shopBuy(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u, input := currentUser(ctx), r.PostFormValue("input")
	o, err := s.svc.BuyShopItem(ctx, u, id, input, r.PostFormValue("key"))
	if err == nil {
		s.log.Info("用户在商城换了东西", "user", u.Username, "order", o.ID, "item", o.Name, "price", o.Price)
		redirect(w, r, "/shop/orders?ok="+strconv.Itoa(o.ID)+"#o"+strconv.Itoa(o.ID))
		return
	}
	var fe forum.FormError
	msg := ""
	switch {
	case errors.As(err, &fe):
		msg = i18n.T(ctx, fe["input"])
	case errors.Is(err, forum.ErrShopGone):
		msg = i18n.T(ctx, "shop.err_gone")
	case errors.Is(err, forum.ErrShopLimit):
		msg = i18n.T(ctx, "shop.err_enough")
	case errors.Is(err, forum.ErrShopHave):
		msg = i18n.T(ctx, "shop.err_have")
	case errors.Is(err, forum.ErrShopLevel):
		msg = i18n.T(ctx, "shop.err_level")
	case errors.Is(err, forum.ErrVIPEnough):
		msg = i18n.T(ctx, "vip.err_enough")
	case errors.Is(err, forum.ErrCoins):
		msg = i18n.T(ctx, "tip.poor")
	default:
		s.handleErr(w, r, err)
		return
	}
	s.renderShop(w, r, http.StatusUnprocessableEntity, func(d *views.ShopData) { d.At, d.Err, d.Input = id, msg, input })
}

func (s *Server) shopOrders(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if !s.pluginOn(ctx, forum.PluginShop) {
		s.notFound(w, r)
		return
	}
	q, u := r.URL.Query(), currentUser(ctx)
	d := views.ShopOrdersData{Page: max(atoi(q.Get("page"), 1), 1), At: atoi(q.Get("ok"), 0)}
	var err error
	if d.Rows, d.More, err = s.svc.ShopOrdersOf(ctx, u.ID, d.Page); err != nil {
		s.serverError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store") // 有兑换码
	s.render(w, r, http.StatusOK, views.ShopOrdersPage(s.page(r, i18n.T(ctx, "shop.mine")), d))
}

// ---- 星砂商城：后台 ----

func (s *Server) shopAdmin(w http.ResponseWriter, r *http.Request) {
	s.renderShopAdmin(w, r, http.StatusOK, func(d *views.ShopAdminData) {
		q := r.URL.Query()
		d.At = atoi(q.Get("item"), 0)
		switch n := atoi(q.Get("n"), 0); q.Get("done") {
		case "save":
			d.Msg = i18n.T(r.Context(), "rules.saved")
			if n > 0 {
				d.Msg = i18n.T(r.Context(), "shop.codes_added", n)
			}
		case "clear":
			d.Msg = i18n.T(r.Context(), "shop.cleared", n)
		case "deleted":
			d.Msg = i18n.T(r.Context(), "shop.deleted")
		default:
			d.Msg = pluginDone(r.Context(), q.Get("done"))
		}
	})
}

func (s *Server) renderShopAdmin(w http.ResponseWriter, r *http.Request, status int, fill func(*views.ShopAdminData)) {
	ctx := r.Context()
	d := views.ShopAdminData{On: s.pluginOn(ctx, forum.PluginShop), Upload: s.uploadEnabled(), MaxMB: s.ext().cfg.UploadMaxMB}
	var err error
	if d.Rows, err = s.svc.ShopItems(ctx, true); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Badges, err = s.svc.SiteBadges(ctx); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Waiting, err = s.svc.ShopWaiting(ctx); err != nil {
		s.serverError(w, r, err)
		return
	}
	fill(&d)
	s.render(w, r, status, views.ShopAdminPage(s.page(r, i18n.T(ctx, "plugin.shop")), d))
}

// shopInput 是表单里填的。数字框空着是不限；填得不像数字的当成 -9，交给 forum 包去说不对。
func shopInput(r *http.Request) forum.ShopInput {
	num := func(name string, blank int) int {
		v := strings.TrimSpace(r.PostFormValue(name))
		if v == "" {
			return blank
		}
		return max(atoi(v, -9), -9)
	}
	in := forum.ShopInput{
		Kind: r.PostFormValue("kind"), Name: r.PostFormValue("name"), About: r.PostFormValue("about"), Ask: r.PostFormValue("ask"),
		Badge: num("badge", 0), Days: num("days", 0), Price: num("price", 0), Stock: num("stock", -1), PerUser: num("per_user", 0), MinLevel: num("min_level", 0),
		Codes: r.PostFormValue("codes"),
	}
	if in.Stock == -1 && strings.TrimSpace(r.PostFormValue("stock")) != "" {
		in.Stock = -9 // 自己填了个 -1，也不对
	}
	return in
}

// shopPic 是跟着表单传上来的那张图。
type shopPic struct {
	url    string
	icon   bool // 透明底的，该放中间
	status int  // 没收下时回什么
	err    string
	cut    bool // 图太大，连接断了，后面填的没收到
}

// shopParts 一段一段读带图的表单，图处理好存起来，别的字段放进 r.PostForm。图不行的时候也把别的读完，填的字不丢。
func (s *Server) shopParts(w http.ResponseWriter, r *http.Request) (pic shopPic, ok bool) {
	ctx := r.Context()
	limit := int64(maxFormBytes + 64<<10)
	if s.uploadEnabled() {
		limit = s.uploadMax() + 32<<20 // 图超过了也接着读一段，好收到后面填的
		slowBody(w, uploadTime)
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	mr, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return pic, false
	}
	no := func(status int, msg string) { pic.status, pic.err = status, msg }
	r.PostForm = url.Values{}
	r.Form = r.PostForm
	for left := maxFormBytes; ; {
		p, err := mr.NextPart()
		var big *http.MaxBytesError
		switch {
		case err == io.EOF:
			return pic, true
		case errors.As(err, &big):
			no(http.StatusRequestEntityTooLarge, i18n.T(ctx, "upload.too_large", s.ext().cfg.UploadMaxMB))
			pic.cut = true
			return pic, true
		case err != nil:
			http.Error(w, "bad request", http.StatusBadRequest)
			return pic, false
		}
		if p.FormName() != "image" {
			b, err := io.ReadAll(io.LimitReader(p, int64(left)+1))
			if left -= len(b); err != nil || left < 0 {
				http.Error(w, "bad request", http.StatusBadRequest)
				return pic, false
			}
			r.PostForm.Add(p.FormName(), string(b))
			continue
		}
		// 没选图；前面已经有一张了；选了图又点回自带的图案。
		if p.FileName() == "" || pic.url != "" || pic.status != 0 || r.PostForm.Get("picked") == "1" && r.PostForm.Get("pic") == views.ShopPicNone {
			continue
		}
		if !s.uploadEnabled() {
			no(http.StatusNotFound, i18n.T(ctx, "upload.disabled"))
			continue
		}
		saved, uerr := s.saveImageAs(ctx, currentUser(ctx), p, func(f io.Reader, max int64) (*upload.Image, error) {
			im, icon, err := upload.ShopPic(f, max)
			pic.icon = icon
			return im, err
		})
		switch {
		case uerr == nil:
			pic.url = saved.URL
		case uerr.status == 0:
			return pic, false
		default:
			no(uerr.status, i18n.T(ctx, uerr.key, uerr.args...))
		}
	}
}

func (s *Server) shopSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := 0
	old := &ent.ShopItem{}
	if r.PathValue("id") != "" {
		var ok bool
		if id, ok = pathID(r); !ok {
			s.notFound(w, r)
			return
		}
		var err error
		if old, err = s.svc.DB().ShopItem.Get(ctx, id); ent.IsNotFound(err) {
			s.notFound(w, r)
			return
		} else if err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	var pic shopPic
	if t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); t == "multipart/form-data" {
		var ok bool
		if pic, ok = s.shopParts(w, r); !ok {
			return
		}
	} else if !s.parseForm(w, r) {
		return
	}

	u, in := currentUser(ctx), shopInput(r)
	in.Image, in.ImageFull = old.Image, old.ImageFull
	picked := r.PostFormValue("picked") == "1" // 在页面上看着样子点过的；没有脚本的浏览器点不了
	switch how := r.PostFormValue("pic"); {
	case pic.url != "" && !(picked && how == views.ShopPicNone):
		in.Image, in.ImageFull = pic.url, !pic.icon
		if picked {
			in.ImageFull = how == views.ShopPicFull
		}
	case how == views.ShopPicNone:
		in.Image = ""
	case how != "":
		in.ImageFull = how == views.ShopPicFull
	}
	fail := func(status int, fe forum.FormError, msg string) {
		s.renderShopAdmin(w, r, status, func(d *views.ShopAdminData) {
			if id > 0 {
				in.Kind = string(old.Kind)
			}
			if pic.url != "" { // 刚传的没存进去，要重新选
				in.Image, in.ImageFull = old.Image, old.ImageFull
			}
			d.At, d.In, d.Errors, d.PicErr, d.Cut = id, in, fe, msg, pic.cut
		})
	}
	if pic.status != 0 {
		fail(pic.status, nil, pic.err)
		return
	}
	it, n, err := s.svc.SaveShopItem(ctx, u, id, in)
	var fe forum.FormError
	if errors.As(err, &fe) {
		msg := ""
		if pic.url != "" {
			msg = i18n.T(ctx, "shop.pic_again")
		}
		fail(http.StatusUnprocessableEntity, fe, msg)
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员上架或者改了商城的东西", "user", u.Username, "item", it.Name, "price", it.Price, "codes", n)
	s.noted(r, "shop", did(shopLogKey(id), it.Name))
	x := strconv.Itoa(it.ID)
	redirect(w, r, "/admin/plugins/shop?done=save&item="+x+"&n="+strconv.Itoa(n)+"#item-"+x)
}

// shopLogKey 是存商品时记进管理日志的代号：新上架，还是改了一样。
func shopLogKey(id int) string {
	if id == 0 {
		return "shop.add"
	}
	return "shop.edit"
}

// shopItemDo 是卡片上的几个按钮 POST /admin/plugins/shop/items/{id}/{do}：上架下架、清掉没发出去的码、删掉。
func (s *Server) shopItemDo(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	u, do, x := currentUser(ctx), r.PathValue("do"), strconv.Itoa(id)
	to, n := "/admin/plugins/shop?done=save&item="+x+"#item-"+x, 0
	var it *ent.ShopItem
	var err error
	if it, err = s.svc.DB().ShopItem.Get(ctx, id); err != nil {
		s.notFound(w, r)
		return
	}
	var c forum.SetChange
	switch do {
	case "toggle":
		c = forum.OnOff("shop.on", !it.Off, it.Off)
		c.Of = it.Name
		_, err = s.svc.SetShopItemOff(ctx, u, id, !it.Off)
	case "clear":
		c = undid("shop.clear", it.Name)
		n, err = s.svc.ClearShopCodes(ctx, u, id)
		to = "/admin/plugins/shop?done=clear&item=" + x + "&n=" + strconv.Itoa(n) + "#item-" + x
	case "delete":
		c = undid("shop.delete", it.Name)
		_, err = s.svc.DeleteShopItem(ctx, u, id)
		to = "/admin/plugins/shop?done=deleted"
	default:
		err = forum.ErrNotFound
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员动了商城的东西", "user", u.Username, "item", id, "do", do, "codes", n)
	s.noted(r, "shop", c)
	redirect(w, r, to)
}

func (s *Server) shopOrdersAdmin(w http.ResponseWriter, r *http.Request) {
	s.renderShopOrders(w, r, http.StatusOK, func(d *views.ShopOrdersData) {
		switch r.URL.Query().Get("done") {
		case "done":
			d.Msg = i18n.T(r.Context(), "shop.done_done")
		case "refund":
			d.Msg = i18n.T(r.Context(), "shop.done_refund")
		}
	})
}

func (s *Server) renderShopOrders(w http.ResponseWriter, r *http.Request, status int, fill func(*views.ShopOrdersData)) {
	w.Header().Set("Cache-Control", "no-store") // 有兑换码和别人填的地址
	ctx, q := r.Context(), r.URL.Query()
	d := views.ShopOrdersData{Page: max(atoi(q.Get("page"), 1), 1), All: q.Get("all") == "1", On: s.pluginOn(ctx, forum.PluginShop)}
	var err error
	if d.Rows, d.More, err = s.svc.ShopOrders(ctx, !d.All, d.Page); err != nil {
		s.serverError(w, r, err)
		return
	}
	n, err := s.svc.ShopWaiting(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Items, err = s.svc.ShopItems(ctx, true); err != nil {
		s.serverError(w, r, err)
		return
	}
	fill(&d)
	s.render(w, r, status, views.ShopOrdersAdminPage(s.page(r, i18n.T(ctx, "plugin.shop")), d, n))
}

// shopOrderDo 处理一单 POST /admin/plugins/shop/orders/{id}（do=done 处理好了，do=refund 退掉）。
func (s *Server) shopOrderDo(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u, do, reply := currentUser(ctx), r.PostFormValue("do"), r.PostFormValue("reply")
	var o *ent.ShopOrder
	var err error
	switch do {
	case "done":
		o, err = s.svc.FinishShopOrder(ctx, u, id, reply)
	case "refund":
		o, err = s.svc.RefundShopOrder(ctx, u, id, reply)
	default:
		err = forum.ErrNotFound
	}
	var fe forum.FormError
	msg := ""
	switch {
	case errors.As(err, &fe):
		msg = i18n.T(ctx, fe["reply"])
	case errors.Is(err, forum.ErrShopDone):
		msg = i18n.T(ctx, "shop.err_done")
	case err != nil:
		s.handleErr(w, r, err)
		return
	}
	if msg != "" {
		s.renderShopOrders(w, r, http.StatusUnprocessableEntity, func(d *views.ShopOrdersData) { d.At, d.Err, d.Text = id, msg, reply })
		return
	}
	s.log.Info("管理员处理了商城的一单", "user", u.Username, "order", id, "item", o.Name, "do", do)
	redirect(w, r, "/admin/plugins/shop/orders?done="+do)
}
