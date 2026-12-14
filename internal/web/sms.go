package web

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"sunkenstar/internal/captcha"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/sms"
	"sunkenstar/internal/web/views"
)

// ---- 手机号登录 ----
//
// 登录页的"手机号"→ /login/phone 填手机号、过人机验证 → 发一条 6 位验证码的短信 → /login/phone/code 填对了：
// 绑定过的直接登录（打开了两步验证的还要第二步），没绑定过的去 /oauth/signup 起个名字注册，和第三方账号一样。
// 账号设置里的"绑定手机号"走同样的几步，地址是 /settings/phone。配置里没有短信服务商时这些地址都是 404。
//
// 短信要花钱，也能拿来骚扰别人，所以管得比邮件严：
//
//   - 人机验证总是要过，后台关不掉（见 forum.CaptchaPhone）；
//   - 同一个号码一分钟一条，一小时五条，一天十条；同一个 IP 也有限制；
//   - 全站一天有上限，后台能改（见 forum.TakeSMS）。
//
// 填手机号时不说这个号码注册过没有，验证完了才说。

const (
	smsCookie   = "sunkenstar_sms"
	smsValid    = 5 * time.Minute // 验证码多久有效，短信里写的也是这个
	smsMaxTries = 5               // 填错几次就作废
	smsMaxSends = 3               // 过一次人机验证最多发几条，再要就从头来

	smsGap     = time.Minute // 同一个号码隔多久才能再发
	smsPerHour = 5
	smsPerDay  = 10

	phoneErr = "phone_" // 手机号自己的错误代码（见 oauthErrs）都这样开头
)

// smsSender 发短信，记着最近一天给每个号码发过几条（只在内存里；全站的上限存在数据库里）。
type smsSender struct {
	client  *sms.Client
	*smsLog // 换了服务商也接着算
}

type smsLog struct {
	mu   sync.Mutex
	sent map[string][]time.Time
}

// recent 去掉一天以前的记录。要先拿锁。
func (s *smsLog) recent(phone string, now time.Time) []time.Time {
	ts := s.sent[phone]
	for len(ts) > 0 && now.Sub(ts[0]) >= 24*time.Hour {
		ts = ts[1:]
	}
	return ts
}

// wait 是这个号码还要等多久才能再发一条。
func (s *smsLog) wait(phone string, now time.Time) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ts := s.recent(phone, now); len(ts) > 0 {
		return max(0, smsGap-now.Sub(ts[len(ts)-1]))
	}
	return 0
}

// take 记下要给这个号码发一条。返回要等多久；发得太多了时 ok 是 false。
func (s *smsLog) take(phone string, now time.Time) (wait time.Duration, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ts := s.recent(phone, now)
	hour := 0
	for _, t := range ts {
		if now.Sub(t) < time.Hour {
			hour++
		}
	}
	if len(ts) > 0 {
		if wait = smsGap - now.Sub(ts[len(ts)-1]); wait > 0 {
			return wait, true
		}
	}
	if hour >= smsPerHour || len(ts) >= smsPerDay {
		return 0, false
	}
	if s.sent == nil {
		s.sent = map[string][]time.Time{}
	}
	s.sent[phone] = append(ts[:len(ts):len(ts)], now)
	return 0, true
}

// undo 退掉 take 记的那条：没发出去。
func (s *smsLog) undo(phone string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ts := s.sent[phone]
	for i, t := range ts {
		if t.Equal(at) {
			s.sent[phone] = append(ts[:i:i], ts[i+1:]...)
			return
		}
	}
}

func (s *smsLog) cleanup(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for p := range s.sent {
		if ts := s.recent(p, now); len(ts) == 0 {
			delete(s.sent, p)
		} else {
			s.sent[p] = ts
		}
	}
}

func newSMSCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n), nil
}

// sendSMS 给 phone 发一条验证码。key 是给用户看的错误，空的就是发了；err 是真正的原因，写进日志，也给后台"发一条试试"看。
func (s *Server) sendSMS(r *http.Request, phone, code string) (key string, status int, err error) {
	now := time.Now()
	sender := s.ext().sms
	if sender == nil { // 刚好在后台关掉了
		return "err.sms_failed", http.StatusServiceUnavailable, nil
	}
	wait, ok := sender.take(phone, now)
	if !ok {
		return "err.sms_many", http.StatusTooManyRequests, nil
	}
	if wait > 0 {
		return i18n.With("err.sms_wait", strconv.Itoa(seconds(wait))), http.StatusTooManyRequests, nil
	}
	// 人把页面关了也要发完、记好：短信可能已经在路上了。
	ctx := context.WithoutCancel(r.Context())
	day, err := s.svc.TakeSMS(ctx)
	if err != nil {
		sender.undo(phone, now)
		if errors.Is(err, forum.ErrSMSLimit) {
			s.log.Warn("今天的短信发完了，这条没发", "phone", sms.Mask(phone), "ip", client(ctx).ip)
			return "err.sms_full", http.StatusServiceUnavailable, nil
		}
		s.log.Error("记短信条数失败", "err", err)
		return "err.sms_failed", http.StatusInternalServerError, err
	}
	err = sender.client.Send(ctx, phone, code, smsValid)
	if err == nil {
		s.log.Info("发了短信验证码", "phone", sms.Mask(phone), "ip", client(ctx).ip)
		return "", 0, nil
	}
	s.log.Error("短信没发出去", "phone", sms.Mask(phone), "ip", client(ctx).ip, "err", err)
	key = "err.sms_failed"
	var e *sms.Error
	if errors.As(err, &e) {
		// 对方说了没发，不收钱，不算一条。连不上、超时的说不准，照样算。
		sender.undo(phone, now)
		if rerr := s.svc.ReturnSMS(ctx, day); rerr != nil {
			s.log.Error("退短信条数失败", "err", rerr)
		}
		if e.Limited() {
			return "err.sms_many", http.StatusTooManyRequests, err
		}
	}
	return key, http.StatusServiceUnavailable, err
}

// seconds 是还要等几秒，不到一秒算一秒。
func seconds(d time.Duration) int { return int((d + time.Second - 1) / time.Second) }

func (s *Server) setSMSCookie(w http.ResponseWriter, r *http.Request, value string) {
	maxAge := int(smsValid.Seconds())
	if value == "" {
		maxAge = -1
	}
	http.SetCookie(w, &http.Cookie{
		Name: smsCookie, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: client(r.Context()).https, SameSite: http.SameSiteLaxMode,
	})
}

// smsCeremony 是这个浏览器上发了短信、等着填验证码的那一笔。没有、过期了，或者中间换了账号，返回 nil。
func (s *Server) smsCeremony(r *http.Request, link bool) (string, *ceremony) {
	c, err := r.Cookie(smsCookie)
	if err != nil {
		return "", nil
	}
	cer := s.cer.peek(c.Value)
	if cer == nil || cer.kind != "sms" || link != (cer.userID != 0) {
		return "", nil
	}
	if link && cer.userID != currentUser(r.Context()).ID {
		return "", nil
	}
	return c.Value, cer
}

// phoneErrs 是回到填手机号那一页时带的错误代码。
var phoneErrs = map[string]string{
	"expired": "err.sms_expired",
	"tries":   "err.sms_tries",
	"again":   "err.sms_again",
}

// phoneRestart 回到填手机号那一页，从头来。
func (s *Server) phoneRestart(w http.ResponseWriter, r *http.Request, link bool, next, code string) {
	s.setSMSCookie(w, r, "")
	q := url.Values{"e": {code}}
	if !link && next != "/" {
		q.Set("next", next)
	}
	http.Redirect(w, r, views.PhonePath(link)+"?"+q.Encode(), http.StatusSeeOther)
}

// phoneReady 是这几页开头都要看的：配了短信没有；登录那几页，已经登录了的直接过去。返回 false 时响应已经写好了。
func (s *Server) phoneReady(w http.ResponseWriter, r *http.Request, link bool) bool {
	noStore(w)
	if s.ext().sms == nil {
		s.notFound(w, r)
		return false
	}
	if r.Method == http.MethodPost && !s.parseForm(w, r) {
		return false
	}
	if !link && currentUser(r.Context()) != nil {
		http.Redirect(w, r, safeNext(r.FormValue("next")), http.StatusSeeOther)
		return false
	}
	return true
}

func (s *Server) phonePage(r *http.Request, link bool, title string) views.Page {
	if link {
		return s.page(r, i18n.T(r.Context(), title))
	}
	return s.authPage(r, i18n.T(r.Context(), title))
}

func (s *Server) renderPhone(w http.ResponseWriter, r *http.Request, status int, d views.PhoneData) {
	if d.Link {
		ids, err := s.svc.Identities(r.Context(), currentUser(r.Context()).ID)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		for _, id := range ids {
			if id.Provider == forum.Phone {
				d.Current = id.Login
			}
		}
	}
	p := s.phonePage(r, d.Link, d.Title())
	s.withCaptcha(w, r, &p, forum.CaptchaPhone)
	s.render(w, r, status, views.PhonePage(p, d))
}

// phoneForm 是 GET /login/phone 和 /settings/phone：填手机号。
func (s *Server) phoneForm(link bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.phoneReady(w, r, link) {
			return
		}
		d := views.PhoneData{Link: link, Next: safeNext(r.URL.Query().Get("next"))}
		if key := phoneErrs[r.URL.Query().Get("e")]; key != "" {
			d.Errors = map[string]string{"form": key}
		}
		s.renderPhone(w, r, http.StatusOK, d)
	}
}

// phoneSend 是 POST /login/phone 和 /settings/phone：发一条短信，去填验证码。
func (s *Server) phoneSend(link bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.phoneReady(w, r, link) {
			return
		}
		if !r.PostForm.Has("phone") { // 管理员刚在确认页上输完密码
			http.Redirect(w, r, views.PhonePath(link), http.StatusSeeOther)
			return
		}
		d := views.PhoneData{Link: link, Next: safeNext(r.PostFormValue("next")), Phone: strings.TrimSpace(r.PostFormValue("phone"))}
		fail := func(status int, field, key string) {
			d.Errors = map[string]string{field: key}
			s.renderPhone(w, r, status, d)
		}
		if !s.allow(s.authLimit, r) {
			fail(http.StatusTooManyRequests, "form", "err.rate_limited")
			return
		}
		phone, ok := sms.ParsePhone(d.Phone)
		if !ok {
			fail(http.StatusUnprocessableEntity, "phone", "err.phone_bad")
			return
		}
		if msg, status := s.checkCaptcha(r, forum.CaptchaPhone); msg != "" {
			fail(status, "captcha", msg)
			return
		}
		if !s.allow(s.smsLimit, r) {
			fail(http.StatusTooManyRequests, "form", "err.rate_limited")
			return
		}
		code, err := newSMSCode()
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		cer := &ceremony{kind: "sms", provider: forum.Phone, phone: phone, secret: code, sends: 1, next: d.Next, exp: time.Now().Add(smsValid)}
		if link {
			cer.userID = currentUser(r.Context()).ID
		}
		key, ok := s.cer.put(cer)
		if !ok {
			fail(http.StatusServiceUnavailable, "form", "err.rate_limited")
			return
		}
		if msg, status, _ := s.sendSMS(r, phone, code); msg != "" {
			s.cer.take(key)
			fail(status, "form", msg)
			return
		}
		s.setSMSCookie(w, r, key)
		http.Redirect(w, r, views.PhonePath(link)+"/code", http.StatusSeeOther)
	}
}

func (s *Server) renderPhoneCode(w http.ResponseWriter, r *http.Request, status int, cer *ceremony, sent bool, errs map[string]string) {
	d := views.PhoneCodeData{
		Link: cer.userID != 0, Phone: sms.Format(cer.phone), Next: cer.next, Sent: sent, Errors: errs,
		Wait: seconds(s.smsLog.wait(cer.phone, time.Now())),
	}
	p := s.phonePage(r, d.Link, "phone.code_heading")
	p.NoIndex = true
	s.render(w, r, status, views.PhoneCodePage(p, d))
}

// phoneCodeForm 是 GET …/code：填验证码。
func (s *Server) phoneCodeForm(link bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.phoneReady(w, r, link) {
			return
		}
		_, cer := s.smsCeremony(r, link)
		if cer == nil {
			s.phoneRestart(w, r, link, "/", "expired")
			return
		}
		s.renderPhoneCode(w, r, http.StatusOK, cer, r.URL.Query().Get("sent") == "1", nil)
	}
}

// phoneAgain 是 POST …/again：没收到，再发一条。验证码和上一条一样，先到后到都能用。
func (s *Server) phoneAgain(link bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.phoneReady(w, r, link) {
			return
		}
		next := safeNext(r.PostFormValue("next"))
		key, cer := s.smsCeremony(r, link)
		if cer == nil {
			s.phoneRestart(w, r, link, next, "expired")
			return
		}
		if cer.sends >= smsMaxSends {
			s.cer.take(key)
			s.phoneRestart(w, r, link, next, "again")
			return
		}
		if !s.allow(s.smsLimit, r) {
			s.renderPhoneCode(w, r, http.StatusTooManyRequests, cer, false, map[string]string{"form": "err.rate_limited"})
			return
		}
		if msg, status, _ := s.sendSMS(r, cer.phone, cer.secret); msg != "" {
			s.renderPhoneCode(w, r, status, cer, false, map[string]string{"form": msg})
			return
		}
		if !s.cer.renew(key, time.Now().Add(smsValid)) {
			s.phoneRestart(w, r, link, next, "expired") // 发短信这几秒里刚好过期了，或者在别的标签页里用掉了
			return
		}
		s.setSMSCookie(w, r, key)
		http.Redirect(w, r, views.PhonePath(link)+"/code?sent=1", http.StatusSeeOther)
	}
}

// phoneCode 是 POST …/code：核对验证码，对了就登录、注册或者绑定。
func (s *Server) phoneCode(link bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.phoneReady(w, r, link) {
			return
		}
		next := safeNext(r.PostFormValue("next"))
		key, cer := s.smsCeremony(r, link)
		if cer == nil {
			s.phoneRestart(w, r, link, next, "expired")
			return
		}
		code := captcha.Clean(r.PostFormValue("code"))
		if len(code) != len(cer.secret) { // 少填了一位，不算猜错
			s.renderPhoneCode(w, r, http.StatusUnprocessableEntity, cer, false, map[string]string{"code": "err.sms_code"})
			return
		}
		got, again := s.cer.guess(key, code, smsMaxTries)
		if got == nil {
			s.log.Warn("短信验证码不对", "phone", sms.Mask(cer.phone), "ip", client(r.Context()).ip)
			if !again {
				s.phoneRestart(w, r, link, next, "tries")
				return
			}
			s.renderPhoneCode(w, r, http.StatusUnprocessableEntity, cer, false, map[string]string{"code": "err.sms_code"})
			return
		}
		s.setSMSCookie(w, r, "")
		s.finishIdentity(w, r, got, forum.Identity{Provider: forum.Phone, Subject: "+86" + got.phone, Login: sms.Mask(got.phone)}, "")
	}
}

// ---- 后台 ----

func (s *Server) smsData(r *http.Request) views.SMSData {
	sender := s.ext().sms
	if sender == nil {
		return views.SMSData{Conf: s.smsForm()}
	}
	c := sender.client
	d := views.SMSData{On: true, Conf: s.smsForm(), Provider: c.Provider, Sign: c.Sign, Template: c.Template, Saved: r.Method == http.MethodGet && r.URL.Query().Get("sms") == "saved"}
	var err error
	if d.Used, d.Limit, err = s.svc.SMSQuota(r.Context()); err != nil {
		s.log.Error("读短信条数失败", "err", err)
	}
	return d
}

// smsLimitSave 改一天最多发几条。
func (s *Server) smsLimitSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	in := strings.TrimSpace(r.PostFormValue("limit"))
	n, _ := strconv.Atoi(in) // 不是数字就是 0，下面会说要填多少
	err := s.svc.SetSMSLimit(r.Context(), currentUser(r.Context()), n)
	var fe forum.FormError
	if errors.As(err, &fe) {
		s.renderSignin(w, r, http.StatusUnprocessableEntity, func(d *views.SigninData) { d.SMS.Errors, d.SMS.LimitInput = fe, in })
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("改了一天最多发几条短信", "limit", n)
	redirect(w, r, "/admin/signin?sms=saved#sms")
}

// smsTest 往填的手机号发一条真的短信，当场看结果。没发出去时显示对方的原话，好照着改配置。
func (s *Server) smsTest(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	in := strings.TrimSpace(r.PostFormValue("phone"))
	msg := ""
	if s.ext().sms == nil {
		msg = i18n.T(ctx, "admin.sms_off")
	} else if phone, ok := sms.ParsePhone(in); !ok {
		msg = i18n.T(ctx, "err.phone_bad")
	} else if code, err := newSMSCode(); err != nil {
		msg = err.Error()
	} else if key, _, err := s.sendSMS(r, phone, code); err != nil {
		msg = err.Error()
	} else if key != "" {
		msg = i18n.T(ctx, key)
	}
	if !isHTMX(r) {
		s.renderSignin(w, r, http.StatusOK, func(d *views.SigninData) { d.SMS.Tested, d.SMS.TestErr, d.SMS.TestPhone = true, msg, in })
		return
	}
	s.render(w, r, http.StatusOK, views.SMSTestResult(msg))
}
