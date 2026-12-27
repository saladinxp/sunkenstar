package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// propsFor 是帖子页上"用道具"那一块：楼主自己、上架了道具时才有。
func (s *Server) propsFor(ctx context.Context, t *ent.Thread, o threadOpts) (views.PropsData, error) {
	d := views.PropsData{At: o.prop, Err: o.propErr, Pick: o.tint}
	var err error
	if d.Props, err = s.svc.PropsOn(ctx, currentUser(ctx), t); err != nil || !d.Any() {
		return views.PropsData{}, err
	}
	d.Key = shopKey()
	tint := forum.TintOf(t, s.svc.Now())
	switch {
	case o.used == forum.ShopBump && d.Bump != nil && d.BumpedToday:
		d.Done = i18n.T(ctx, "prop.bumped_free")
		if d.Bump.Price > 0 {
			d.Done = i18n.T(ctx, "prop.bumped", d.Bump.Price)
		}
	case o.used == forum.ShopTint && tint != "":
		d.Done = i18n.T(ctx, "prop.tinted", i18n.T(ctx, "tint."+tint), views.NiceDate(ctx, *t.TintUntil))
	}
	return d, nil
}

// useProp 是楼主在自己的帖子上用一样道具 POST /t/{id}/props（kind=bump 顶上去，kind=tint 上颜色，tint 是哪种颜色）。
func (s *Server) useProp(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u, kind, tint := currentUser(ctx), r.PostFormValue("kind"), r.PostFormValue("tint")
	o, err := s.svc.UseProp(ctx, u, id, kind, forum.TintNo(tint), r.PostFormValue("key"))
	if err == nil {
		s.log.Info("用户在自己的帖子上用了道具", "user", u.Username, "thread", id, "item", o.Name, "price", o.Price)
		redirect(w, r, "/t/"+strconv.Itoa(id)+"?used="+kind)
		return
	}
	var fe forum.FormError
	msg := ""
	switch {
	case errors.As(err, &fe):
		msg = i18n.T(ctx, fe["tint"])
	case errors.Is(err, forum.ErrBumped):
		msg = i18n.T(ctx, "prop.today")
	case errors.Is(err, forum.ErrBumpLimit):
		msg = i18n.T(ctx, "prop.limit", forum.BumpPerDay)
	case errors.Is(err, forum.ErrBumpPinned):
		msg = i18n.T(ctx, "prop.pinned")
	case errors.Is(err, forum.ErrTintEnough):
		msg = i18n.T(ctx, "prop.enough")
	case errors.Is(err, forum.ErrShopLevel):
		msg = i18n.T(ctx, "shop.err_level")
	case errors.Is(err, forum.ErrCoins):
		msg = i18n.T(ctx, "tip.poor")
	case errors.Is(err, forum.ErrLocked):
		s.errorMsg(w, r, http.StatusForbidden, "err.locked")
		return
	default:
		s.handleErr(w, r, err)
		return
	}
	t, err := s.svc.ThreadFor(ctx, id, u)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.renderThread(w, r, t, 1, threadOpts{prop: kind, propErr: msg, tint: tint}, http.StatusUnprocessableEntity)
}
