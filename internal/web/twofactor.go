package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"sunkenstar/internal/auth"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/say"
	"sunkenstar/internal/web/views"
)

// ---- 两步验证 ----
//
// 第一步（密码、邮件里的链接、第三方账号、找回密码）过了以后，打开了两步验证的人先不登录：
// 在内存里记一笔"这个浏览器过了第一步"（和 Passkey 的挑战放在一起，十分钟过期），用一个 Cookie 对应上，
// 转到 /login/2fa 填验证码，对了才真的登录。Passkey 登录不走这里，它本身就是两步。

const (
	tfCookie   = "sunkenstar_2fa"
	tfTTL      = 10 * time.Minute
	tfSetupTTL = 30 * time.Minute // 打开两步验证时，从显示二维码到填验证码：可能要先去装一个验证器
	tfMaxTries = 5                // 填错几次以后要从头登录
)

// strike 记一次填错，满了 max 次就作废。返回还能不能再填。
func (c *ceremonies) strike(key string, max int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	cer := c.m[key]
	if cer == nil {
		return false
	}
	if cer.tries++; cer.tries >= max {
		delete(c.m, key)
		return false
	}
	return true
}

// noStore 用在写着密钥、恢复码的页面上：不让浏览器和中间的代理留一份，后退也看不到。
func noStore(w http.ResponseWriter) { w.Header().Set("Cache-Control", "no-store") }

func (s *Server) setTFCookie(w http.ResponseWriter, r *http.Request, value string) {
	maxAge := int(tfTTL.Seconds())
	if value == "" {
		maxAge = -1
	}
	http.SetCookie(w, &http.Cookie{
		Name: tfCookie, Value: value, Path: "/login", MaxAge: maxAge,
		HttpOnly: true, Secure: client(r.Context()).https, SameSite: http.SameSiteLaxMode,
	})
}

// signIn 在第一步过了以后调用：没打开两步验证的直接登录，打开了的先去填验证码。返回接下来去哪个页面。
// note 是验证码页上先说的一句话（i18n 键），可以为空。除了 Passkey 登录、刚注册、已经登录着的人改密码，
// 登录都要走这里，不要直接用 startSession。
func (s *Server) signIn(w http.ResponseWriter, r *http.Request, u *ent.User, next, note string) (string, error) {
	tf, err := s.svc.TwoFactor(r.Context(), u.ID)
	if err != nil {
		return "", err
	}
	if tf == nil {
		return next, s.startSession(w, r, u)
	}
	key, ok := s.cer.put(&ceremony{kind: "2fa", userID: u.ID, next: next, note: note, pwHash: u.PasswordHash, exp: time.Now().Add(tfTTL)})
	if !ok {
		return "", say.New("没完成的登录太多了，先不收新的")
	}
	s.setTFCookie(w, r, key)
	return "/login/2fa", nil
}

// halfSignedIn 是这个浏览器上过了第一步、等着填验证码的人。没有、过期了，或者中间改了密码、被封禁了，都返回 nil。
func (s *Server) halfSignedIn(r *http.Request) (string, *ceremony, *ent.User, error) {
	c, err := r.Cookie(tfCookie)
	if err != nil {
		return "", nil, nil, nil
	}
	cer := s.cer.peek(c.Value)
	if cer == nil || cer.kind != "2fa" {
		return "", nil, nil, nil
	}
	u, err := s.svc.DB().User.Get(r.Context(), cer.userID)
	if ent.IsNotFound(err) {
		return "", nil, nil, nil
	}
	if err != nil {
		return "", nil, nil, err
	}
	if forum.IsDeleted(u) || s.svc.Restriction(u).Ban() || u.PasswordHash != cer.pwHash {
		return "", nil, nil, nil
	}
	return c.Value, cer, u, nil
}

// restartLogin 回登录页从头来，code 是显示哪句话（见 oauthErrs）。
func (s *Server) restartLogin(w http.ResponseWriter, r *http.Request, next, code string) {
	s.setTFCookie(w, r, "")
	http.Redirect(w, r, "/login?e="+code+"&next="+url.QueryEscape(next), http.StatusSeeOther)
}

func (s *Server) renderTwoFactorLogin(w http.ResponseWriter, r *http.Request, status int, u *ent.User, cer *ceremony, errs map[string]string) {
	p := s.authPage(r, i18n.T(r.Context(), "2fa.login_heading"))
	p.NoIndex = true
	d := views.TwoFactorLoginData{User: u, Note: cer.note, Errors: errs, UseRecovery: r.PostFormValue("recovery") != ""}
	s.render(w, r, status, views.TwoFactorLoginPage(p, d))
}

// twoFactorForm 是 GET /login/2fa：填验证码的页面。
func (s *Server) twoFactorForm(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	_, cer, u, err := s.halfSignedIn(r)
	switch me := currentUser(r.Context()); {
	case err != nil:
		s.serverError(w, r, err)
	case me != nil && u == nil:
		http.Redirect(w, r, "/", http.StatusSeeOther) // 已经登录好了，后退回来的
	case me != nil && me.ID == u.ID:
		http.Redirect(w, r, cer.next, http.StatusSeeOther) // 在别的标签页里登录了
	case u == nil:
		s.restartLogin(w, r, "/", "2fa")
	default:
		s.renderTwoFactorLogin(w, r, http.StatusOK, u, cer, nil)
	}
}

// twoFactorLogin 是 POST /login/2fa：核对验证码或者恢复码，对了就登录。
func (s *Server) twoFactorLogin(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	key, cer, u, err := s.halfSignedIn(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if u == nil {
		if currentUser(ctx) != nil {
			http.Redirect(w, r, "/", http.StatusSeeOther) // 连点了两下，前一下已经登录好了
			return
		}
		s.restartLogin(w, r, "/", "2fa")
		return
	}
	// 按人限，不按 IP：知道密码的人换着 IP 也不能一直猜。第一步已经按 IP 限过了，
	// 这里再算一次的话，正常的人登录两三回就会被拦下来。
	if !s.codeLimit.allow(strconv.Itoa(u.ID)) {
		s.renderTwoFactorLogin(w, r, http.StatusTooManyRequests, u, cer, map[string]string{"code": "err.rate_limited"})
		return
	}
	recovery, left, err := s.svc.CheckTwoFactor(ctx, u.ID, codeOf(r))
	var fe forum.FormError
	if errors.As(err, &fe) {
		if fe["form"] == "err.2fa_off" {
			err = nil // 刚好被管理员关掉了：第一步已经过了，直接登录
		} else {
			s.log.Warn("两步验证的验证码不对", "user", u.Username, "ip", client(ctx).ip)
			if !s.cer.strike(key, tfMaxTries) {
				s.restartLogin(w, r, cer.next, "2fa_tries")
				return
			}
			s.renderTwoFactorLogin(w, r, http.StatusUnprocessableEntity, u, cer, fe)
			return
		}
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.cer.take(key)
	s.setTFCookie(w, r, "")
	if err := s.startSession(w, r, u); err != nil {
		s.serverError(w, r, err)
		return
	}
	if recovery {
		// 多半是换了手机或者手机丢了：带到设置页，看得到还剩几个，也能重新扫一次。
		s.log.Info("用恢复码登录了", "user", u.Username, "left", left, "ip", client(ctx).ip)
		s.securityMail(r, u, "mail.2fa_recovery")
		http.Redirect(w, r, "/settings/security?2fa=recovery#twofactor", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, cer.next, http.StatusSeeOther)
}

// codeOf 是表单里填的验证码；填了恢复码的用恢复码。
func codeOf(r *http.Request) string {
	if v := r.PostFormValue("recovery"); v != "" {
		return v
	}
	return r.PostFormValue("code")
}

// securityMail 在后台发一封账号安全的提醒（没配邮件时什么都不做）。
func (s *Server) securityMail(r *http.Request, u *ent.User, key string) {
	if s.mailer() == nil {
		return
	}
	ctx := r.Context()
	m, err := s.securityMailOf(ctx, u.Username, u.Email, key, client(ctx).ip, s.svc.Now())
	if err != nil {
		s.log.Error("生成账号安全的提醒邮件失败", "err", err)
		return
	}
	s.sendMail(key[len("mail."):], u.Username, m)
}

// ---- 账号设置里的两步验证 ----

func (s *Server) twoFactorFail(w http.ResponseWriter, r *http.Request, status int, form string, errs map[string]string) {
	s.renderSettings(w, r, status, views.SettingsData{At: "twofactor", TwoFactorForm: form, Errors: errs})
}

func (s *Server) renderTwoFactorSetup(w http.ResponseWriter, r *http.Request, status int, key string, cer *ceremony, errs map[string]string) {
	noStore(w)
	ctx := r.Context()
	p := s.page(r, i18n.T(ctx, "2fa.setup_heading"))
	uri := forum.TwoFactorURI(p.SiteName, currentUser(ctx).Username, cer.secret)
	s.render(w, r, status, views.TwoFactorSetupPage(p, views.TwoFactorSetupData{Key: key, Secret: cer.secret, URI: uri, Errors: errs}))
}

// twoFactorSetup 是 POST /settings/2fa/setup：先输一遍密码，再给二维码。密钥先记在内存里，填对了验证码才存。
func (s *Server) twoFactorSetup(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u := currentUser(ctx)
	if !s.allowMe(s.authLimit, r) {
		s.twoFactorFail(w, r, http.StatusTooManyRequests, "", map[string]string{"form": "err.rate_limited"})
		return
	}
	tf, err := s.svc.TwoFactor(ctx, u.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if tf != nil {
		s.twoFactorFail(w, r, http.StatusConflict, "", map[string]string{"form": "err.2fa_on"})
		return
	}
	var fe forum.FormError
	if err := s.svc.CheckPassword(u, r.PostFormValue("password")); errors.As(err, &fe) {
		s.twoFactorFail(w, r, http.StatusUnprocessableEntity, "", fe)
		return
	} else if err != nil {
		s.serverError(w, r, err)
		return
	}
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	cer := &ceremony{kind: "2fa-setup", userID: u.ID, secret: secret, exp: time.Now().Add(tfSetupTTL)}
	key, ok := s.cer.put(cer)
	if !ok {
		s.twoFactorFail(w, r, http.StatusServiceUnavailable, "", map[string]string{"form": "err.rate_limited"})
		return
	}
	s.renderTwoFactorSetup(w, r, http.StatusOK, key, cer, nil)
}

// twoFactorEnable 是 POST /settings/2fa/enable：填对了手机上的数字才打开，接着显示恢复码。
func (s *Server) twoFactorEnable(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u := currentUser(ctx)
	key := r.PostFormValue("key")
	cer := s.cer.peek(key)
	if cer == nil || cer.kind != "2fa-setup" || cer.userID != u.ID {
		msg := "err.2fa_setup_expired"
		if tf, err := s.svc.TwoFactor(ctx, u.ID); err != nil {
			s.serverError(w, r, err)
			return
		} else if tf != nil {
			msg = "err.2fa_on" // 已经打开了：在恢复码那页按了刷新，或者连点了两下
		}
		s.twoFactorFail(w, r, http.StatusBadRequest, "", map[string]string{"form": msg})
		return
	}
	codes, err := s.svc.EnableTwoFactor(ctx, u, cer.secret, r.PostFormValue("code"))
	var fe forum.FormError
	if errors.As(err, &fe) {
		if fe["form"] != "" {
			s.twoFactorFail(w, r, http.StatusConflict, "", fe)
			return
		}
		s.renderTwoFactorSetup(w, r, http.StatusUnprocessableEntity, key, cer, fe)
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.cer.take(key)
	s.log.Info("打开了两步验证", "user", u.Username, "ip", client(ctx).ip)
	s.securityMail(r, u, "mail.2fa_on")
	s.renderRecovery(w, r, codes, true)
}

func (s *Server) renderRecovery(w http.ResponseWriter, r *http.Request, codes []string, fresh bool) {
	noStore(w)
	s.render(w, r, http.StatusOK, views.RecoveryCodesPage(s.page(r, i18n.T(r.Context(), "2fa.codes_heading")), codes, fresh))
}

// twoFactorCodes 是 POST /settings/2fa/recovery：换一组恢复码。
func (s *Server) twoFactorCodes(w http.ResponseWriter, r *http.Request) {
	s.withCode(w, r, "recovery", func(u *ent.User, code string) error {
		codes, err := s.svc.RenewRecovery(r.Context(), u, code)
		if err == nil {
			s.log.Info("换了一组恢复码", "user", u.Username, "ip", client(r.Context()).ip)
			s.renderRecovery(w, r, codes, false)
		}
		return err
	})
}

// twoFactorOff 是 POST /settings/2fa/off：关掉两步验证。
func (s *Server) twoFactorOff(w http.ResponseWriter, r *http.Request) {
	s.withCode(w, r, "off", func(u *ent.User, code string) error {
		err := s.svc.DisableTwoFactor(r.Context(), u, code)
		if err == nil {
			s.log.Info("关掉了两步验证", "user", u.Username, "ip", client(r.Context()).ip)
			s.securityMail(r, u, "mail.2fa_off")
			http.Redirect(w, r, "/settings/security?2fa=off#twofactor", http.StatusSeeOther)
		}
		return err
	})
}

// withCode 做要输验证码的操作：先限流，验证码不对时回到设置页、把那个表单展开。
func (s *Server) withCode(w http.ResponseWriter, r *http.Request, form string, do func(u *ent.User, code string) error) {
	if !s.parseForm(w, r) {
		return
	}
	u := currentUser(r.Context())
	if !s.codeLimit.allow(strconv.Itoa(u.ID)) {
		s.twoFactorFail(w, r, http.StatusTooManyRequests, form, map[string]string{"code": "err.rate_limited"})
		return
	}
	err := do(u, r.PostFormValue("code"))
	var fe forum.FormError
	if errors.As(err, &fe) {
		s.twoFactorFail(w, r, http.StatusUnprocessableEntity, form, fe)
	} else if err != nil {
		s.handleErr(w, r, err)
	}
}

// adminTwoFactorOff 是 POST /u/{name}/2fa-off：管理员替手机和恢复码都丢了的人关掉。
func (s *Server) adminTwoFactorOff(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	target, err := s.svc.UserByName(ctx, r.PathValue("name"))
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	u, err := s.svc.AdminDisableTwoFactor(ctx, currentUser(ctx), target.ID)
	if err != nil && !errors.Is(err, forum.ErrNoTwoFactor) { // 已经关了的（连点两下）当作关好了
		s.handleErr(w, r, err)
		return
	}
	if err == nil {
		s.securityMail(r, u, "mail.2fa_admin")
	}
	http.Redirect(w, r, "/u/"+url.PathEscape(target.Username)+"#ban", http.StatusSeeOther)
}

// ---- 登录设备 ----

// deviceDelete 是 POST /settings/devices/{id}/delete：退出一台设备。退的是这台时等于退出登录。
func (s *Server) deviceDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	if x := currentSession(ctx); x != nil && x.ID == id {
		s.logout(w, r)
		return
	}
	// 找不到的多半是刚过期、或者在别处已经退了，目的达到了，不用报错。
	if err := s.svc.DeleteDevice(ctx, currentUser(ctx).ID, id); err != nil && !errors.Is(err, forum.ErrNotFound) {
		s.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings/security?device=out#devices", http.StatusSeeOther)
}

// devicesOthers 是 POST /settings/devices/others：除了这台，全部退出。
func (s *Server) devicesOthers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	x := currentSession(ctx)
	if x == nil {
		s.errorPage(w, r, http.StatusForbidden)
		return
	}
	u := currentUser(ctx)
	n, err := s.svc.DeleteOtherDevices(ctx, u.ID, x.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.log.Info("退出了其他设备", "user", u.Username, "count", n, "ip", client(ctx).ip)
	http.Redirect(w, r, "/settings/security?device=others#devices", http.StatusSeeOther)
}
