package web

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"sunkenstar/internal/auth"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// ---- 要紧的操作先确认是本人 ----
//
// 会话有 30 天，管理员的电脑没锁屏、会话被偷了，拿到的人就能下载整个数据库、把自己升成管理员。
// 所以下载和删除备份、生成迁移令牌、改别人的身份、替人重置密码、关两步验证，要 15 分钟内证明过是本人：
// 刚登录的算，不然先输一遍密码（打开了两步验证的还要验证码）。
//
// 确认页就是对原来那个请求的回答：原来填的东西带在隐藏字段里，输对密码接着就把那件事做了，不用回去再点一次。
//
// 管理员绑定第三方账号也要：不然偷了会话的人先绑一个自己的 GitHub，再用它登录一次，就算"刚登录"了。
// 加 Passkey、改密码、打开两步验证本来就要输密码；没有密码的管理员没东西可输，也要刚登录过（见 confirmNoPassword）。

// proofs 记着哪些会话刚证明过是本人：会话令牌的哈希 → 什么时候。只在内存里，重启以后再输一遍。
type proofs struct {
	mu sync.Mutex
	m  map[string]time.Time
}

func (p *proofs) add(hash string, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.m == nil {
		p.m = map[string]time.Time{}
	}
	p.m[hash] = now
}

func (p *proofs) fresh(hash string, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	at, ok := p.m[hash]
	return ok && now.Sub(at) < views.ConfirmTTL
}

func (p *proofs) cleanup(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, at := range p.m {
		if now.Sub(at) >= views.ConfirmTTL {
			delete(p.m, k)
		}
	}
}

// proven 说明这个会话刚证明过是本人。
func (s *Server) proven(r *http.Request) bool {
	x := currentSession(r.Context())
	return x != nil && s.proofs.fresh(x.TokenHash, s.svc.Now())
}

// confirm 包住要紧的操作：管理员没在 15 分钟内证明过是本人时，先回确认页。what 是这件事叫什么（i18n 键）。
// 不是管理员的直接过，权限由里面的处理函数和 requireAdmin 管。
func (s *Server) confirm(what string, next http.HandlerFunc) http.HandlerFunc {
	return s.confirmBig(what, maxFormBytes, next)
}

// confirmBig 和 confirm 一样，但表单可以比平常大：填的东西要先带到确认页上，输对了密码再接着存。
func (s *Server) confirmBig(what string, limit int64, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := currentUser(r.Context())
		if u == nil || u.Role != user.RoleAdmin || s.proven(r) {
			next(w, r)
			return
		}
		if !s.parseFormLimit(w, r, limit) {
			return
		}
		if t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); t == "multipart/form-data" {
			// 带着文件的带不到确认页上，输完密码再选一次。传来的要读完，不然连接会被掐断，浏览器看不到确认页。
			_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, limit))
		}
		if r.Method != http.MethodPost || !r.PostForm.Has(views.ConfirmPassword) {
			s.renderConfirm(w, r, u, what, http.StatusForbidden, nil)
			return
		}
		status, err := s.checkConfirm(r, u)
		var fe forum.FormError
		switch {
		case errors.As(err, &fe):
			s.renderConfirm(w, r, u, what, status, fe)
		case err != nil:
			s.serverError(w, r, err)
		default:
			s.proofs.add(currentSession(r.Context()).TokenHash, s.svc.Now())
			next(w, r)
		}
	}
}

// confirmNoPassword 用在要输密码的设置上：没有密码的管理员不用输，所以要刚登录过。
func (s *Server) confirmNoPassword(what string, next http.HandlerFunc) http.HandlerFunc {
	ask := s.confirm(what, next)
	return func(w http.ResponseWriter, r *http.Request) {
		if u := currentUser(r.Context()); u == nil || u.PasswordHash != "" {
			next(w, r)
			return
		}
		ask(w, r)
	}
}

// checkConfirm 核对确认页上填的密码和验证码。
func (s *Server) checkConfirm(r *http.Request, u *ent.User) (int, error) {
	ctx := r.Context()
	if u.PasswordHash == "" {
		return http.StatusForbidden, forum.FormError{} // 没有密码的只能重新登录
	}
	tf, err := s.svc.TwoFactor(ctx, u.ID)
	if err != nil {
		return 0, err
	}
	key := userKey(u)
	if !s.pwLimit.allow(key) {
		return http.StatusTooManyRequests, forum.FormError{"password": "err.password_slow"}
	}
	if err := s.svc.CheckPassword(u, r.PostFormValue(views.ConfirmPassword)); err != nil {
		s.log.Warn("确认身份时密码不对", "user", u.Username, "ip", client(ctx).ip)
		return http.StatusUnprocessableEntity, err
	}
	s.pwLimit.forget(key)
	if tf == nil {
		return 0, nil
	}
	// 密码对了才看验证码：一个验证码只能用一次，密码输错时不要白白用掉。
	if !s.codeLimit.allow(strconv.Itoa(u.ID)) {
		return http.StatusTooManyRequests, forum.FormError{"code": "err.rate_limited"}
	}
	_, _, err = s.svc.CheckTwoFactor(ctx, u.ID, r.PostFormValue(views.ConfirmCode))
	if formErrKey(err) == "err.2fa_off" {
		return 0, nil // 刚好在别处关掉了
	}
	return http.StatusUnprocessableEntity, err
}

func (s *Server) renderConfirm(w http.ResponseWriter, r *http.Request, u *ent.User, what string, status int, errs forum.FormError) {
	noStore(w)
	if strings.Contains(r.Header.Get("Accept"), "application/json") { // 添加 Passkey 的脚本
		s.passkeyErr(w, r, status, "err.confirm_login")
		return
	}
	ctx := r.Context()
	tf, err := s.svc.TwoFactor(ctx, u.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := views.ConfirmData{User: u, What: i18n.T(ctx, what), Action: r.URL.RequestURI(), Back: "/settings", Code: tf != nil, Errors: errs}
	switch path := r.URL.EscapedPath(); {
	case strings.HasPrefix(path, "/admin/backup"): // /admin/backups/… 也回到备份那一页
		d.Back = "/admin/backup"
	case strings.HasPrefix(path, "/admin/site/packs"):
		d.Back = "/admin/site/packs"
	case strings.HasPrefix(path, "/admin/"): // /admin/api、/admin/mail/off 这些回到那一页
		page, _, _ := strings.Cut(path[len("/admin/"):], "/")
		d.Back = "/admin/" + page
	case strings.HasPrefix(path, "/settings/2fa"):
		d.Back = "/settings/security"
	case strings.HasPrefix(path, "/settings/"), strings.HasPrefix(path, "/oauth/"): // Passkey、密码、手机号、第三方账号
		d.Back = "/settings/login"
	case strings.HasPrefix(path, "/u/"):
		d.Back = path[:strings.LastIndexByte(path, '/')]
	}
	for k, vs := range r.PostForm {
		if k == views.ConfirmPassword || k == views.ConfirmCode {
			continue
		}
		for _, v := range vs {
			d.Fields = append(d.Fields, [2]string{k, v})
		}
	}
	sort.SliceStable(d.Fields, func(i, j int) bool { return d.Fields[i][0] < d.Fields[j][0] })
	if isHTMX(r) {
		// 就地换掉整个正文；htmx 只在成功时换，所以是 200。
		w.Header().Set("HX-Retarget", "main")
		w.Header().Set("HX-Reswap", "innerHTML show:window:top")
		s.render(w, r, http.StatusOK, views.Confirm(d))
		return
	}
	p := s.page(r, i18n.T(ctx, "confirm.heading"))
	p.NoIndex = true
	p.NoStyle = true // 自定义样式写坏了，还能输密码把它改回来；也不让样式在输密码的页面上做手脚
	s.render(w, r, status, views.ConfirmPage(p, d))
}

// backupReady 是在确认页上输对了密码以后，下载备份的那一步：表单提交完直接下载的话，页面会停在确认页上，
// 所以回后台，放一个下载的链接。
func (s *Server) backupReady(w http.ResponseWriter, r *http.Request) {
	if _, err := s.bak.Path(r.PathValue("name")); err != nil {
		s.notFound(w, r)
		return
	}
	http.Redirect(w, r, views.BackupReadyURL(r.PathValue("name")), http.StatusSeeOther)
}

// oauthReady 是绑定第三方账号前确认完：表单提交后不能跳到别的网站（CSP 的 form-action），回设置页再点一次。
func (s *Server) oauthReady(w http.ResponseWriter, r *http.Request) {
	if s.ext().oauth[r.PathValue("provider")] == nil {
		s.notFound(w, r)
		return
	}
	http.Redirect(w, r, "/settings/login?confirmed=1#oauth", http.StatusSeeOther)
}

// proveSession 记下一个刚建好的会话：刚登录的人不用再确认。
func (s *Server) proveSession(token string) {
	s.proofs.add(auth.HashToken(token), s.svc.Now())
}
