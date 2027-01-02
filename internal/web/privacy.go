package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/markdown"
	"sunkenstar/internal/say"
	"sunkenstar/internal/upload"
	"sunkenstar/internal/web/views"
)

// exportMaxTime 是打包加下载自己的数据最多多久。不是不限：下载时临时文件一直占着硬盘。
const exportMaxTime = 2 * time.Hour

// exportData 打包下载自己的数据（设置页"我的数据"一节的按钮）。
// 先写到数据目录里的临时文件，整个包写完了再发出去：中途出错能给一个正常的错误页，
// 不会让人下载到一个打不开的半截 ZIP。
func (s *Server) exportData(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := currentUser(ctx)
	if !s.exportLimit.allow("u" + strconv.Itoa(u.ID)) {
		s.renderSettings(w, r, http.StatusTooManyRequests, views.SettingsData{At: "data", Errors: map[string]string{"form": "export.rate"}})
		return
	}
	// 传过很多图的人，打包加下载会超过服务器给普通请求的 60 秒，到点就断，下到的是半截 ZIP。
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(exportMaxTime))
	f, err := os.CreateTemp(s.cfg.DataDir, ".export-*.zip")
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	defer os.Remove(f.Name())
	defer f.Close()
	open := func(key string) (io.ReadCloser, error) {
		f, err := upload.Open(s.cfg.UploadDir(), key)
		if err != nil {
			return nil, err
		}
		return f, nil
	}
	if err := s.svc.ExportData(ctx, u, f, open); err != nil {
		s.serverError(w, r, say.Errorf("导出个人数据：%w", err))
		return
	}
	now := time.Now()
	name := fmt.Sprintf("sunkenstar-data-%d-%s.zip", u.ID, now.Format("20060102"))
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	s.log.Info("导出个人数据", "user", u.ID)
	http.ServeContent(w, r, name, now, f)
}

// deleteAccount 注销自己的账号（设置页最下面）。成功后清掉登录 Cookie，去告别页。
func (s *Server) deleteAccount(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u := currentUser(ctx)
	if !s.allowMe(s.authLimit, r) {
		s.renderSettings(w, r, http.StatusTooManyRequests, views.SettingsData{At: "delete", Errors: map[string]string{"form": "err.rate_limited"}})
		return
	}
	err := s.svc.DeleteAccount(ctx, u, r.PostFormValue("confirm"), r.PostFormValue("password"))
	var fe forum.FormError
	if errors.As(err, &fe) {
		s.renderSettings(w, r, http.StatusUnprocessableEntity, views.SettingsData{At: "delete", Errors: fe})
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.forgetNames()
	// 日志里只记 ID：名字和邮箱正是他要我们忘掉的东西。
	s.log.Info("注销账号", "user", u.ID, "ip", client(ctx).ip)
	s.setKnownCookie(w, r, "", -1)
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: client(ctx).https, SameSite: http.SameSiteLaxMode,
	})
	redirect(w, r, "/goodbye")
}

// goodbye 是注销以后的告别页。登录着的人来这里没有意义，回首页。
func (s *Server) goodbye(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if currentUser(ctx) != nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	p := s.page(r, i18n.T(ctx, "delete.done_heading"))
	p.NoIndex = true
	s.render(w, r, http.StatusOK, views.GoodbyePage(p))
}

// policyPage 是隐私政策或用户协议页：站长写过就显示他写的，没写过显示自带的默认文本（填上站名）。
func (s *Server) policyPage(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		src, err := s.svc.Policy(ctx, name)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		d := views.PolicyData{Name: name, Default: src == ""}
		if d.Default {
			src = s.policyDefault(r, name)
		}
		if d.HTML, err = markdown.Render(src); err != nil {
			s.serverError(w, r, err)
			return
		}
		p := s.page(r, i18n.T(ctx, "policy."+name))
		p.Canonical = "/" + name
		s.render(w, r, http.StatusOK, views.PolicyPage(p, d))
	}
}

// policyDefault 是自带的默认文本（填上站名）。用着 Cloudflare 的人机验证、能用手机号登录时，隐私政策在最后一节（"变更"）前面
// 各加一节，说明那几个页面会连 Cloudflare、手机号会交给短信服务商：访客的信息交给了第三方，要写明。推送、链接卡片、提醒邮件、热帖邮件、AI 审核开着时也一样；开着星图、“是不是同一个人”时也说一声。
func (s *Server) policyDefault(r *http.Request, name string) string {
	ctx := r.Context()
	src := i18n.T(ctx, "policy."+name+"_default", s.siteName(r))
	if name != forum.PolicyPrivacy {
		return src
	}
	var more []string
	if s.turnstileUsed(ctx) {
		more = append(more, i18n.T(ctx, "policy.privacy_turnstile"))
	}
	if sender := s.ext().sms; sender != nil {
		more = append(more, i18n.T(ctx, "policy.privacy_sms", i18n.T(ctx, "sms.company."+sender.client.Provider)))
	}
	if on, err := s.svc.PushOn(ctx); err == nil && on {
		more = append(more, i18n.T(ctx, "policy.privacy_push"))
	}
	if on, err := s.svc.LinkCardsOn(ctx); err == nil && on {
		more = append(more, i18n.T(ctx, "policy.privacy_cards"))
	}
	if s.picsOn(ctx) {
		more = append(more, i18n.T(ctx, "policy.privacy_pics"))
	}
	if set, err := s.svc.SameSet(ctx); err == nil && set.On {
		same := i18n.T(ctx, "policy.privacy_same", forum.SameDays)
		if set.Users {
			same += i18n.T(ctx, "policy.privacy_same_users")
		}
		more = append(more, same)
	}
	if s.mailer() != nil {
		if set, err := s.svc.MailNotes(ctx); err == nil && set.On {
			more = append(more, i18n.T(ctx, "policy.privacy_notes"))
		}
		if days, err := s.svc.DigestDays(ctx); err == nil && days > 0 {
			more = append(more, i18n.T(ctx, "policy.privacy_digest", days, forum.DigestMax))
		}
	}
	if c := s.aiNow.Load(); c.client != nil {
		more = append(more, i18n.T(ctx, "policy.privacy_ai", aiCompany(ctx, c.set)))
	}
	if c := s.picNow.Load(); c.client != nil {
		more = append(more, i18n.T(ctx, "policy.privacy_picreview", i18n.T(ctx, "picreview.company."+c.set.Provider)))
	}
	if len(more) == 0 {
		return src
	}
	extra := strings.Join(more, "\n\n")
	if i := strings.LastIndex(src, "\n\n## "); i >= 0 {
		return src[:i] + "\n\n" + extra + src[i:]
	}
	return src + "\n\n" + extra
}

// policiesAdmin 是后台的"隐私和条款"页。
func (s *Server) policiesAdmin(w http.ResponseWriter, r *http.Request) {
	d := views.PoliciesData{}
	if v := r.URL.Query().Get("saved"); slices.Contains(forum.Policies, v) {
		d.Saved = v
	}
	s.renderPolicies(w, r, http.StatusOK, d, nil)
}

// renderPolicies 显示后台的条款页；keep 是刚才填了但没存上的那一页（名字 → 填的内容）。
func (s *Server) renderPolicies(w http.ResponseWriter, r *http.Request, status int, d views.PoliciesData, keep map[string]string) {
	ctx := r.Context()
	for _, name := range forum.Policies {
		body, ok := keep[name]
		if !ok {
			var err error
			if body, err = s.svc.Policy(ctx, name); err != nil {
				s.serverError(w, r, err)
				return
			}
		}
		d.Rows = append(d.Rows, views.PolicyRow{Name: name, Body: body, Default: s.policyDefault(r, name)})
	}
	p := s.page(r, i18n.T(ctx, "policy.admin_heading"))
	p.NoIndex = true
	s.render(w, r, status, views.PoliciesAdminPage(p, d))
}

// policySave 保存一页条款。
func (s *Server) policySave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	name := r.PathValue("name")
	body := r.PostFormValue("body")
	err := s.svc.SetPolicy(ctx, currentUser(ctx), name, body)
	var fe forum.FormError
	if errors.As(err, &fe) {
		s.renderPolicies(w, r, http.StatusUnprocessableEntity, views.PoliciesData{At: name, Errors: fe}, map[string]string{name: body})
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	redirect(w, r, "/admin/policies?saved="+name+"#"+name)
}
