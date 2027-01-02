package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"sunkenstar/internal/config"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/oidc"
	"sunkenstar/internal/say"
	"sunkenstar/internal/sms"
	"sunkenstar/internal/turnstile"
	"sunkenstar/internal/update"
	"sunkenstar/internal/upload"
	"sunkenstar/internal/web/views"
)

// ---- 后台：改配置的几页（怎么存、怎么换上见 live_conf.go） ----

// pairs 把同一组设置的键和值配起来。
func pairs(keys []string, vals ...string) []config.Setting {
	out := make([]config.Setting, len(keys))
	for i, k := range keys {
		out[i].Key = k
		if i < len(vals) {
			out[i].Value = vals[i]
		}
	}
	return out
}

func yes(b bool) string {
	if b {
		return "1"
	}
	return ""
}

// formText 取表单里的一项，去掉两头的空白。
func formText(r *http.Request, name string) string { return strings.TrimSpace(r.PostForm.Get(name)) }

// ---- 第三方登录 ----

func (s *Server) oauthForm(provider string) views.ConfForm {
	c := s.ext().cfg
	k := config.OAuthKeys(provider)
	return views.ConfForm{
		V: map[string]string{"id": c.Value(k[0])}, Has: map[string]bool{"secret": c.Value(k[1]) != ""},
		Locked: s.lockedText(k...), On: c.Value(k[0]) != "",
	}
}

func (s *Server) oauthSave(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("provider")
	if !slices.Contains(forum.Providers, name) {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	k := config.OAuthKeys(name)
	if s.baseURL() == "" || s.lockedText(k...) != "" {
		redirect(w, r, "/admin/signin#oauth")
		return
	}
	c := s.ext().cfg
	id, in := formText(r, "id"), formText(r, "secret")
	show := func(status int, fill func(*views.ConfForm)) {
		s.renderSignin(w, r, status, func(d *views.SigninData) {
			for i := range d.OAuth {
				if f := &d.OAuth[i].Form; d.OAuth[i].Provider == name {
					f.V["id"], f.V["secret"] = id, in
					fill(f)
				}
			}
		})
	}
	errs := map[string]string{}
	if id == "" || badText(id) {
		errs["id"] = "err.oauth_id"
	}
	secret, bad := keepSecret(in, c.Value(k[1]), id == c.Value(k[0]))
	if bad != "" {
		errs["secret"] = bad
	}
	if len(errs) > 0 {
		show(http.StatusUnprocessableEntity, func(f *views.ConfForm) { f.Errors = errs })
		return
	}
	if s.saveConf(r, "signin", say.T("第三方登录 ")+name, pairs(k, id, secret), func(msg string) {
		show(http.StatusInternalServerError, func(f *views.ConfForm) { f.SaveErr = msg })
	}) {
		redirect(w, r, "/admin/signin?done="+name)
	}
}

func (s *Server) oauthOff(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("provider")
	if !slices.Contains(forum.Providers, name) {
		s.notFound(w, r)
		return
	}
	k := config.OAuthKeys(name)
	if name == forum.OIDC {
		k = config.OIDCKeys
	}
	if s.lockedText(k...) != "" {
		redirect(w, r, "/admin/signin#oauth")
		return
	}
	if s.saveConf(r, "signin", say.T("关掉第三方登录 ")+name, pairs(k), func(msg string) {
		s.renderSignin(w, r, http.StatusInternalServerError, func(d *views.SigninData) {
			for i := range d.OAuth {
				if d.OAuth[i].Provider == name {
					d.OAuth[i].Form.SaveErr = msg
				}
			}
		})
	}) {
		redirect(w, r, "/admin/signin?done=off")
	}
}

// ---- 统一登录 ----

func (s *Server) oidcForm() views.ConfForm {
	c := s.ext().cfg
	return views.ConfForm{
		V:   map[string]string{"url": c.OIDCURL, "id": c.OIDCID, "name": c.OIDCName, "signup": yes(c.OIDCSignup)},
		Has: map[string]bool{"secret": c.OIDCSecret != ""}, Locked: s.lockedText(config.OIDCKeys...), On: c.OIDCURL != "",
	}
}

// oidcSave 保存统一登录。地址、ID、密钥变了就先去对方那里试一次，force 是没试成也要存。
func (s *Server) oidcSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	if s.baseURL() == "" || s.lockedText(config.OIDCKeys...) != "" {
		redirect(w, r, "/admin/signin#oauth")
		return
	}
	c := s.ext().cfg
	in := map[string]string{"maker": r.PostForm.Get("maker")} // 只是页面上选的哪家，不存
	errs := map[string]string{}
	for _, k := range []string{"url", "id", "secret", "name", "signup"} {
		if in[k] = formText(r, k); badText(in[k]) {
			errs[k] = "err.conf_text"
		}
	}
	addr, err := oidc.CheckURL(in["url"])
	if err != nil {
		errs["url"] = "err.oidc_url"
	}
	if in["id"] == "" {
		errs["id"] = "err.oauth_id"
	}
	if utf8.RuneCountInString(in["name"]) > config.MaxOIDCName {
		errs["name"] = "err.oidc_name"
	}
	was, _ := oidc.CheckURL(c.OIDCURL)
	secret, bad := keepSecret(in["secret"], c.OIDCSecret, addr == was && in["id"] == c.OIDCID)
	if bad != "" {
		errs["secret"] = bad
	}
	show := func(status int, fill func(*views.ConfForm)) {
		s.renderSignin(w, r, status, func(d *views.SigninData) {
			for i := range d.OAuth {
				if f := &d.OAuth[i].Form; d.OAuth[i].Provider == forum.OIDC {
					f.V = in
					fill(f)
				}
			}
		})
	}
	if len(errs) > 0 {
		show(http.StatusUnprocessableEntity, func(f *views.ConfForm) { f.Errors = errs })
		return
	}
	set := pairs(config.OIDCKeys, addr, in["id"], secret, in["name"], strconv.FormatBool(in["signup"] == "1"))
	if r.PostForm.Get("force") != "1" && (addr != was || in["id"] != c.OIDCID || secret != c.OIDCSecret) {
		if err := s.tryConf(r, set, func(ctx context.Context, x *external) error { return x.oauth[forum.OIDC].oidc.Check(ctx) }); err != nil {
			s.log.Warn("试统一登录没成功", "err", err)
			show(http.StatusUnprocessableEntity, func(f *views.ConfForm) { f.Fail = oidcText(r.Context(), err) })
			return
		}
	}
	if s.saveConf(r, "signin", say.T("第三方登录 ")+forum.OIDC, set, func(msg string) {
		show(http.StatusInternalServerError, func(f *views.ConfForm) { f.SaveErr = msg })
	}) {
		redirect(w, r, "/admin/signin?done="+forum.OIDC)
	}
}

// oidcText 把没接上的原因写给站长看：哪里不对，怎么改。
func oidcText(ctx context.Context, err error) string {
	var e *oidc.Error
	if !errors.As(err, &e) {
		return err.Error()
	}
	switch e.Why {
	case oidc.WhyNone, oidc.WhyAlg:
		return i18n.T(ctx, "oidc.try_"+e.Why)
	}
	return i18n.T(ctx, "oidc.try_"+e.Why, e.Msg)
}

// ---- 短信 ----

func (s *Server) smsForm() views.ConfForm {
	c := s.ext().cfg
	f := views.ConfForm{
		V: map[string]string{
			"provider": c.SMSProvider, "key_id": c.SMSKeyID, "sign": c.SMSSign,
			"template": c.SMSTemplate, "app_id": c.SMSAppID, "params": c.SMSParams,
		},
		Has: map[string]bool{"key_secret": c.SMSKeySecret != ""}, Locked: s.lockedText(config.SMSKeys...), On: c.SMSProvider != "",
	}
	if c.SMSProvider == "" {
		f.V["provider"] = sms.Aliyun
	}
	return f
}

func (s *Server) smsSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	if s.lockedText(config.SMSKeys...) != "" {
		redirect(w, r, "/admin/signin#sms")
		return
	}
	c := s.ext().cfg
	in := map[string]string{}
	errs := map[string]string{}
	for _, k := range []string{"provider", "key_id", "key_secret", "sign", "template", "app_id", "params"} {
		if in[k] = formText(r, k); badText(in[k]) {
			errs[k] = "err.conf_text"
		}
	}
	p := in["provider"]
	need := func(name string) {
		if in[name] == "" && errs[name] == "" {
			errs[name] = "err.conf_empty"
		}
	}
	if !slices.Contains(sms.Providers, p) {
		errs["provider"] = "err.conf_pick"
	}
	need("key_id")
	need("sign")
	if p != sms.Aliyun {
		need("template")
	}
	// 收起来的几项不存，免得以后换了一家还带着。
	app, params := "", ""
	if p == sms.Tencent {
		need("app_id")
		app = in["app_id"]
	}
	if p != sms.Aliyun {
		params = in["params"]
		if _, err := sms.ParseParams(p, params); err != nil && errs["provider"] == "" {
			errs["params"] = "err.sms_params"
		}
	}
	secret, bad := keepSecret(in["key_secret"], c.SMSKeySecret, p == c.SMSProvider && in["key_id"] == c.SMSKeyID)
	if bad != "" {
		errs["key_secret"] = bad
	}
	show := func(status int, fill func(*views.ConfForm)) {
		s.renderSignin(w, r, status, func(d *views.SigninData) {
			d.SMS.Conf.V = in
			fill(&d.SMS.Conf)
		})
	}
	if len(errs) > 0 {
		show(http.StatusUnprocessableEntity, func(f *views.ConfForm) { f.Errors = errs })
		return
	}
	set := pairs(config.SMSKeys, p, in["key_id"], secret, in["sign"], in["template"], app, params)
	if s.saveConf(r, "signin", say.T("短信 ")+p, set, func(msg string) {
		show(http.StatusInternalServerError, func(f *views.ConfForm) { f.SaveErr = msg })
	}) {
		redirect(w, r, "/admin/signin?done=sms#sms")
	}
}

func (s *Server) smsOff(w http.ResponseWriter, r *http.Request) {
	if s.lockedText(config.SMSKeys...) != "" {
		redirect(w, r, "/admin/signin#sms")
		return
	}
	if s.saveConf(r, "signin", say.T("关掉短信"), pairs(config.SMSKeys), func(msg string) {
		s.renderSignin(w, r, http.StatusInternalServerError, func(d *views.SigninData) { d.SMS.Conf.SaveErr = msg })
	}) {
		redirect(w, r, "/admin/signin?done=off")
	}
}

// ---- Cloudflare Turnstile ----

func (s *Server) turnstileForm() views.ConfForm {
	c := s.ext().cfg
	return views.ConfForm{
		V: map[string]string{"site_key": c.TurnstileSiteKey}, Has: map[string]bool{"secret": c.TurnstileSecret != ""},
		Locked: s.lockedText(config.TurnstileKeys...), On: c.Turnstile(),
	}
}

func (s *Server) turnstileSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	if s.lockedText(config.TurnstileKeys...) != "" {
		redirect(w, r, "/admin/captcha")
		return
	}
	c := s.ext().cfg
	key, in := formText(r, "site_key"), formText(r, "secret")
	show := func(status int, fill func(*views.ConfForm)) {
		s.showCaptchaAdmin(w, r, status, func(d *views.CaptchaAdminData) {
			d.Turnstile.V["site_key"], d.Turnstile.V["secret"] = key, in
			fill(&d.Turnstile)
		})
	}
	errs := map[string]string{}
	if key == "" || badText(key) {
		errs["site_key"] = "err.site_key"
	}
	secret, bad := keepSecret(in, c.TurnstileSecret, key == c.TurnstileSiteKey)
	if bad != "" {
		errs["secret"] = bad
	}
	if len(errs) == 0 && key == secret { // 两个框填了同一个
		errs["secret"] = "err.secret_same"
	}
	if len(errs) > 0 {
		show(http.StatusUnprocessableEntity, func(f *views.ConfForm) { f.Errors = errs })
		return
	}
	set := pairs(config.TurnstileKeys, key, secret)
	if r.PostForm.Get("force") != "1" && (key != c.TurnstileSiteKey || secret != c.TurnstileSecret) {
		if err := s.tryConf(r, set, func(ctx context.Context, x *external) error { return x.captcha.Check(ctx) }); err != nil {
			s.log.Warn("试 Turnstile 的密钥没成功", "err", err)
			msg := i18n.T(r.Context(), "captcha.try_down", err.Error())
			if errors.Is(err, turnstile.ErrSecret) {
				msg = i18n.T(r.Context(), "captcha.try_secret")
			}
			show(http.StatusUnprocessableEntity, func(f *views.ConfForm) { f.Fail = msg })
			return
		}
	}
	if s.saveConf(r, "captcha", "Turnstile", set, func(msg string) {
		show(http.StatusInternalServerError, func(f *views.ConfForm) { f.SaveErr = msg })
	}) {
		redirect(w, r, "/admin/captcha?done=turnstile")
	}
}

func (s *Server) turnstileOff(w http.ResponseWriter, r *http.Request) {
	if s.lockedText(config.TurnstileKeys...) != "" {
		redirect(w, r, "/admin/captcha")
		return
	}
	if s.saveConf(r, "captcha", say.T("去掉 Turnstile"), pairs(config.TurnstileKeys), func(msg string) {
		s.showCaptchaAdmin(w, r, http.StatusInternalServerError, func(d *views.CaptchaAdminData) { d.Turnstile.SaveErr = msg })
	}) {
		redirect(w, r, "/admin/captcha?done=off")
	}
}

// ---- 图片和附件 ----

func (s *Server) storageAdmin(w http.ResponseWriter, r *http.Request) {
	s.renderStorage(w, r, http.StatusOK, func(d *views.StorageData) { d.Done = r.URL.Query().Get("done") })
}

func (s *Server) renderStorage(w http.ResponseWriter, r *http.Request, status int, fill func(*views.StorageData)) {
	c := s.ext().cfg
	d := views.StorageData{
		Form: views.ConfForm{
			V: map[string]string{
				"max": strconv.Itoa(c.UploadMaxMB), "file": strconv.Itoa(c.FileMaxMB), "covers": yes(c.VideoCovers), "kind": c.UploadStorage,
				"endpoint": c.S3Endpoint, "region": c.S3Region, "bucket": c.S3Bucket, "key": c.S3AccessKey,
				"public": c.S3PublicURL, "vhost": yes(c.S3VirtualHost),
				"ih_url": c.ImgHostURL, "ih_field": c.ImgHostField, "ih_form": c.ImgHostForm, "ih_result": c.ImgHostResult,
			},
			Has:    map[string]bool{"secret": c.S3SecretKey != "", "ih_header": c.ImgHostHeader != ""},
			Locked: s.lockedText(config.StorageKeys...),
		},
		MaxLocked: s.lockedText(config.KeyUploadMax), FileLocked: s.lockedText(config.KeyFileMax), CoversLocked: s.lockedText(config.KeyVideoCovers),
	}
	fill(&d)
	var err error
	if d.CardsOn, err = s.svc.LinkCardsOn(r.Context()); err != nil {
		s.serverError(w, r, err)
		return
	}
	if err = s.fillClean(r.Context(), &d.Clean); err != nil {
		s.serverError(w, r, err)
		return
	}
	if err = s.fillPics(r.Context(), &d); err != nil {
		s.serverError(w, r, err)
		return
	}
	noStore(w)
	s.render(w, r, status, views.StorageAdminPage(s.page(r, i18n.T(r.Context(), "store.heading")), d))
}

// num 检查表单里的一个数字。锁住的那几项不在表单里，用原来的。
func num(errs map[string]string, name, v string, hi int, key string) {
	if n, err := strconv.Atoi(v); err != nil || n < 0 || n > hi {
		errs[name] = key
	}
}

func (s *Server) storageSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	c := s.ext().cfg
	in := map[string]string{}
	errs := map[string]string{}
	for _, k := range []string{"max", "file", "covers", "kind", "endpoint", "region", "bucket", "key", "secret", "public", "vhost", "ih_url", "ih_field", "ih_form", "ih_header", "ih_result"} {
		if in[k] = formText(r, k); badText(in[k]) {
			errs[k] = "err.conf_text"
		}
	}
	var set []config.Setting
	if s.lockedText(config.KeyUploadMax) == "" {
		num(errs, "max", in["max"], 100, "err.upload_max")
		set = append(set, config.Setting{Key: config.KeyUploadMax, Value: in["max"]})
	} else {
		in["max"] = strconv.Itoa(c.UploadMaxMB)
	}
	if s.lockedText(config.KeyFileMax) == "" {
		num(errs, "file", in["file"], 100, "err.upload_max")
		set = append(set, config.Setting{Key: config.KeyFileMax, Value: in["file"]})
	} else {
		in["file"] = strconv.Itoa(c.FileMaxMB)
	}
	if s.lockedText(config.KeyVideoCovers) == "" {
		set = append(set, config.Setting{Key: config.KeyVideoCovers, Value: strconv.FormatBool(in["covers"] == "1")})
	} else {
		in["covers"] = yes(c.VideoCovers)
	}
	var store []config.Setting // 存在哪
	need := func(name string) {
		if in[name] == "" && errs[name] == "" {
			errs[name] = "err.conf_empty"
		}
	}
	if s.lockedText(config.StorageKeys...) == "" {
		store = []config.Setting{{Key: config.StorageKeys[0], Value: in["kind"]}}
		// 没选中的那几项不动：换回本机以后，以前存过去的图片还要从那边拿。
		switch in["kind"] {
		case config.StorageLocal:
		case config.StorageS3:
			need("bucket")
			need("key")
			s3Endpoint(errs, in["endpoint"], in["region"], errs["endpoint"])
			if errs["public"] == "" && !webURL(in["public"], true) {
				errs["public"] = "err.s3_public"
			}
			secret, bad := keepSecret(in["secret"], c.S3SecretKey, in["endpoint"] == c.S3Endpoint && in["key"] == c.S3AccessKey)
			if bad != "" {
				errs["secret"] = bad
			}
			store = append(store, pairs(config.S3Keys, in["endpoint"], in["region"], in["bucket"], in["key"], secret, in["public"], strconv.FormatBool(in["vhost"] == "1"))...)
		case config.StorageImgHost:
			if errs["ih_url"] == "" && !webURL(in["ih_url"], false) {
				errs["ih_url"] = "err.web_url"
			}
			need("ih_result")
			if _, err := url.ParseQuery(in["ih_form"]); err != nil {
				errs["ih_form"] = "err.imghost_form"
			}
			// 有的图床不用令牌。空着时，还是原来那家就接着用存着的；换了一家就当不用，存着的不会发给别人。
			header := in["ih_header"]
			if header == "" && sameOrigin(in["ih_url"], c.ImgHostURL) {
				header = c.ImgHostHeader
			} else if _, err := upload.ParseHeader(header); err != nil {
				errs["ih_header"] = "err.imghost_header"
			}
			store = append(store, pairs(config.ImgHostKeys, in["ih_url"], in["ih_field"], in["ih_form"], header, in["ih_result"])...)
		default:
			http.Error(w, "bad request", http.StatusBadRequest) // 页面上选不出来
			return
		}
	} else {
		in["kind"] = c.UploadStorage
	}
	show := func(status int, fill func(*views.ConfForm)) {
		s.renderStorage(w, r, status, func(d *views.StorageData) {
			if d.Form.Locked != "" {
				in = map[string]string{"max": in["max"], "file": in["file"], "covers": in["covers"]}
			}
			d.Form.V = in
			fill(&d.Form)
		})
	}
	set = append(set, store...)
	if len(errs) == 0 {
		// 改成对象存储以后，备份的桶可能就成了公开的那个。
		if _, err := c.With(set); errors.Is(err, config.ErrSameBucket) {
			errs["bucket"] = "err.store_same_bucket"
		}
	}
	if len(errs) > 0 {
		show(http.StatusUnprocessableEntity, func(f *views.ConfForm) { f.Errors = errs })
		return
	}
	done := "saved"
	if in["kind"] != config.StorageLocal && changed(c, store) && r.PostForm.Get("force") != "1" {
		err := s.tryConf(r, set, func(ctx context.Context, x *external) error { return tryStore(ctx, x.store, s.tryHTTP) })
		if err != nil {
			s.log.Warn("试着存一张图片没成功", "storage", in["kind"], "err", err)
			show(http.StatusUnprocessableEntity, func(f *views.ConfForm) { f.Fail = tryText(r.Context(), err) })
			return
		}
		done = "tested"
	}
	if s.saveConf(r, "storage", say.T("图片存储 ")+in["kind"], set, func(msg string) {
		show(http.StatusInternalServerError, func(f *views.ConfForm) { f.SaveErr = msg })
	}) {
		redirect(w, r, "/admin/storage?done="+done)
	}
}

// s3Endpoint 检查接口地址和区域：不填接口地址的是 AWS，要写明区域。had 是地址已经有的错。
func s3Endpoint(errs map[string]string, endpoint, region, had string) {
	switch {
	case had != "":
	case endpoint == "" && (region == "" || region == "auto"):
		errs["region"] = "err.s3_region"
	case endpoint != "" && !webURL(endpoint, false):
		errs["endpoint"] = "err.web_url"
	}
}

// changed 说明这几项和现在的不一样。
func changed(c *config.Config, set []config.Setting) bool {
	n, err := c.With(set)
	return err != nil || slices.ContainsFunc(set, func(x config.Setting) bool { return n.Value(x.Key) != c.Value(x.Key) })
}

// tryConf 照新的设置建一份，拿它试一下，不换上。
func (s *Server) tryConf(r *http.Request, set []config.Setting, try func(context.Context, *external) error) error {
	cfg, err := s.ext().cfg.With(set)
	if err != nil {
		return err
	}
	x, err := s.newExternal(cfg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(r.Context(), tryTimeout)
	defer cancel()
	return try(ctx, x)
}

// tryErr 是试的时候哪一步没过。
type tryErr struct {
	key string // i18n 键
	arg string
	err error
}

func (e *tryErr) Error() string { return e.key + " " + e.arg + ": " + e.err.Error() }
func (e *tryErr) Unwrap() error { return e.err }

// tryText 把没过的原因写给站长看：哪一步，再加对方的原话。
func tryText(ctx context.Context, err error) string {
	msg := err.Error()
	var e *tryErr
	if errors.As(err, &e) {
		if msg = i18n.T(ctx, e.key); e.arg != "" {
			msg = i18n.T(ctx, e.key, e.arg)
		}
		msg += " " + e.err.Error()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		msg += " " + i18n.T(ctx, "conf.try_timeout")
	}
	return msg
}

// tryStore 真的传一张小图片，再像访客那样打开看看，最后删掉（图床没有统一的删除接口，会留下这一张）。
func tryStore(ctx context.Context, store upload.Store, hc *http.Client) error {
	data, key, err := checkImage(time.Now())
	if err != nil {
		return err
	}
	link, err := store.Put(ctx, key, data)
	if err != nil {
		return &tryErr{key: "store.try_put", err: err}
	}
	s3, ok := store.(*upload.S3)
	if ok {
		link = s3.URL(key)
		defer func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			_ = s3.Delete(ctx, key) // 有的密钥只给写、不给删，图片照样能用
		}()
	}
	return tryImage(ctx, hc, link)
}

// tryImage 打开图片的公开地址，看是不是一张图片。
func tryImage(ctx context.Context, hc *http.Client, link string) error {
	fail := func(err error) error { return &tryErr{"store.try_get", link, err} }
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return fail(err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "image/*")
	if hc == nil {
		hc = &http.Client{Timeout: tryTimeout}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fail(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fail(fmt.Errorf("HTTP %d", resp.StatusCode))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fail(err)
	}
	if ct := http.DetectContentType(body); !strings.HasPrefix(ct, "image/") {
		return fail(fmt.Errorf("Content-Type: %s", ct))
	}
	return nil
}

// checkImage 画一张 32×32 的小图。颜色是随机的，文件名（按内容算的）不会和真的图片撞上。
func checkImage(now time.Time) (data []byte, key string, err error) {
	c := make([]byte, 32*4*3)
	if _, err := rand.Read(c); err != nil {
		return nil, "", err
	}
	m := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := range 32 {
		for x := range 32 {
			i := (y/4*8 + x/4) % 128 * 3
			m.SetRGBA(x, y, color.RGBA{c[i], c[i+1], c[i+2], 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, m); err != nil {
		return nil, "", err
	}
	im := &upload.Image{Data: buf.Bytes(), Format: "png"}
	return im.Data, im.Key(now), nil
}

// ---- 备份 ----

func (s *Server) backupConf(r *http.Request) views.BackupConfData {
	c := s.ext().cfg
	return views.BackupConfData{
		Form: views.ConfForm{
			V: map[string]string{
				"keep": strconv.Itoa(c.BackupKeep), "remote": yes(c.BackupS3Bucket != ""),
				"endpoint": c.BackupS3Endpoint, "region": c.BackupS3Region, "bucket": c.BackupS3Bucket, "key": c.BackupS3AccessKey,
				"prefix": c.Value("SUNKENSTAR_BACKUP_S3_PREFIX"), "vhost": yes(c.BackupS3VirtualHost),
				"remote_keep": strconv.Itoa(c.BackupS3Keep), "images": yes(c.BackupS3Uploads),
			},
			Has: map[string]bool{"secret": c.BackupS3SecretKey != ""}, Locked: s.lockedText(config.BackupS3Keys...),
		},
		Done: r.URL.Query().Get("done"), Shared: c.S3AccessKey != "",
		KeepLocked: s.lockedText(config.KeyBackupKeep), RemoteKeepLocked: s.lockedText(config.KeyBackupS3Keep),
		ImagesLocked: s.lockedText(config.KeyBackupUploads),
	}
}

func (s *Server) backupSettings(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	c := s.ext().cfg
	in := map[string]string{}
	errs := map[string]string{}
	for _, k := range []string{"keep", "remote", "endpoint", "region", "bucket", "prefix", "key", "secret", "remote_keep", "images", "vhost"} {
		if in[k] = formText(r, k); badText(in[k]) {
			errs[k] = "err.conf_text"
		}
	}
	const most = 1000
	var set []config.Setting
	if s.lockedText(config.KeyBackupKeep) == "" {
		num(errs, "keep", in["keep"], most, "err.bak_keep")
		set = append(set, config.Setting{Key: config.KeyBackupKeep, Value: in["keep"]})
	} else {
		in["keep"] = strconv.Itoa(c.BackupKeep)
	}
	var remote []config.Setting
	if s.lockedText(config.BackupS3Keys...) == "" {
		remote = []config.Setting{{Key: config.BackupS3Keys[0]}} // 没打勾：去掉桶名就不传了，别的留着，以后再打开不用重填
		if in["remote"] == "1" {
			var more []config.Setting
			remote, more = s.backupRemoteSet(c, in, errs, most)
			set = append(set, more...)
		}
	} else {
		in["remote"] = yes(c.BackupS3Bucket != "")
	}
	show := func(status int, fill func(*views.ConfForm)) {
		d := s.backupData(r)
		if d.Conf.Form.Locked == "" {
			d.Conf.Form.V = in
		} else {
			d.Conf.Form.V["keep"] = in["keep"]
		}
		d.Conf.Done = ""
		fill(&d.Conf.Form)
		noStore(w)
		s.render(w, r, status, views.BackupPage(s.page(r, i18n.T(r.Context(), "admin.backup_page")), d))
	}
	set = append(set, remote...)
	if len(errs) == 0 {
		if _, err := c.With(set); errors.Is(err, config.ErrSameBucket) {
			errs["bucket"] = "err.bak_same_bucket"
		}
	}
	if len(errs) > 0 {
		show(http.StatusUnprocessableEntity, func(f *views.ConfForm) { f.Errors = errs })
		return
	}
	done := "saved"
	if in["remote"] == "1" && changed(c, remote) && r.PostForm.Get("force") != "1" {
		if err := s.tryBackup(r, c, set); err != nil {
			s.log.Warn("试着往备份的桶里传文件没成功", "err", err)
			show(http.StatusUnprocessableEntity, func(f *views.ConfForm) { f.Fail = tryText(r.Context(), err) })
			return
		}
		done = "tested"
	}
	if s.saveConf(r, "backup", say.T("备份"), set, func(msg string) {
		show(http.StatusInternalServerError, func(f *views.ConfForm) { f.SaveErr = msg })
	}) {
		redirect(w, r, "/admin/backup?done="+done+"#bak-set")
	}
}

// backupRemoteSet 检查异地备份的那几项。接口、区域、密钥空着时用图片那边的。
// 返回的 more 是单独能用环境变量锁住的几项。
func (s *Server) backupRemoteSet(c *config.Config, in, errs map[string]string, most int) (remote, more []config.Setting) {
	if in["bucket"] == "" {
		errs["bucket"] = "err.conf_empty"
	}
	endpoint, region := in["endpoint"], in["region"]
	if endpoint == "" {
		endpoint = c.S3Endpoint
	}
	if region == "" {
		region = c.S3Region
	}
	s3Endpoint(errs, endpoint, region, errs["endpoint"])
	if p := in["prefix"]; strings.Contains(p, "..") || strings.ContainsAny(p, "\\?#") {
		errs["prefix"] = "err.bak_prefix"
	}
	secret := ""
	switch {
	case in["key"] != "":
		var bad string
		if secret, bad = keepSecret(in["secret"], c.BackupS3SecretKey, in["endpoint"] == c.BackupS3Endpoint && in["key"] == c.BackupS3AccessKey); bad != "" {
			errs["secret"] = bad
		}
	case in["secret"] != "", c.S3AccessKey == "" || c.S3SecretKey == "":
		errs["key"] = "err.conf_empty"
	}
	vhost := strconv.FormatBool(in["vhost"] == "1")
	if in["vhost"] == yes(c.S3VirtualHost) {
		vhost = "" // 和图片那边一样就不写，跟着它走
	}
	if s.lockedText(config.KeyBackupS3Keep) == "" {
		num(errs, "remote_keep", in["remote_keep"], most, "err.bak_keep")
		more = append(more, config.Setting{Key: config.KeyBackupS3Keep, Value: in["remote_keep"]})
	} else {
		in["remote_keep"] = strconv.Itoa(c.BackupS3Keep)
	}
	if s.lockedText(config.KeyBackupUploads) == "" {
		more = append(more, config.Setting{Key: config.KeyBackupUploads, Value: strconv.FormatBool(in["images"] == "1")})
	} else {
		in["images"] = yes(c.BackupS3Uploads)
	}
	return pairs(config.BackupS3Keys, in["bucket"], in["endpoint"], in["region"], in["key"], secret, vhost, in["prefix"]), more
}

func (s *Server) tryBackup(r *http.Request, c *config.Config, set []config.Setting) error {
	n, err := c.With(set)
	if err != nil {
		return err
	}
	to, err := remoteOf(n)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(r.Context(), tryTimeout)
	defer cancel()
	return to.Try(ctx)
}

// ---- 语言和时区 ----

func (s *Server) localeData() views.LocaleData {
	c := s.ext().cfg
	return views.LocaleData{
		Form:       views.ConfForm{V: map[string]string{"lang": c.Lang, "timezone": c.Timezone}},
		LangLocked: s.lockedText(config.KeyLang), ZoneLocked: s.lockedText(config.KeyTimezone),
		Now: s.svc.LocalNow(),
	}
}

func (s *Server) localeSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	in := map[string]string{"lang": formText(r, "lang"), "timezone": formText(r, "timezone")}
	var set []config.Setting
	c := s.ext().cfg
	for _, x := range [][2]string{{"lang", config.KeyLang}, {"timezone", config.KeyTimezone}} { // 先后固定：管理日志照这个顺序写
		name, key := x[0], x[1]
		if s.lockedText(key) != "" {
			in[name] = c.Value(key)
			continue
		}
		set = append(set, config.Setting{Key: key, Value: in[name]})
	}
	if _, err := c.With(set); err != nil { // 页面上选不出来
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if s.saveConf(r, "site", say.T("语言和时区"), set, func(msg string) {
		s.renderSiteAdmin(w, r, http.StatusInternalServerError, func(d *views.SiteData) { d.Locale.Form.V, d.Locale.Form.SaveErr = in, msg })
	}) {
		redirect(w, r, "/admin/site?done=1")
	}
}

// ---- 在线升级的方式 ----

func (s *Server) updateMode(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	was := s.ext().cfg.Update
	mode, noBackup := was, !s.ext().cfg.UpdateBackup
	var set []config.Setting
	var what []string
	if s.lockedText(config.KeyUpdate) == "" {
		if mode = r.PostForm.Get("mode"); !update.ValidMode(mode) {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		set = append(set, config.Setting{Key: config.KeyUpdate, Value: mode})
		what = append(what, say.T("在线升级 ")+mode)
	}
	// 没勾的框浏览器不会交上来。has_backup 说明页面上有这个框，免得把没提到当成不要备份。
	if r.PostForm.Get("has_backup") != "" && s.lockedText(config.KeyUpdateBackup) == "" {
		off := r.PostForm.Get("backup") == ""
		set = append(set, config.Setting{Key: config.KeyUpdateBackup, Value: strconv.FormatBool(!off)})
		if off != noBackup {
			what = append(what, map[bool]string{true: say.T("升级前不备份"), false: say.T("升级前先备份")}[off])
		}
		noBackup = off
	}
	if len(set) == 0 { // 都是用环境变量设的
		redirect(w, r, "/admin/update#upd-mode")
		return
	}
	if s.saveConf(r, "update", say.List(what), set, func(msg string) {
		d := s.updateData()
		d.Mode, d.NoBackup, d.ModeErr = mode, noBackup, msg
		s.render(w, r, http.StatusInternalServerError, views.UpdatePage(s.page(r, i18n.T(r.Context(), "admin.update_page")), d))
	}) {
		if was == update.ModeOff && mode != was { // 刚打开，马上看看有没有新的
			ctx, cancel := context.WithTimeout(r.Context(), tryTimeout)
			defer cancel()
			if err := s.upd.Check(ctx); err != nil && !errors.Is(err, update.ErrDisabled) {
				s.log.Warn("检查更新失败", "err", err)
			}
		}
		redirect(w, r, "/admin/update?saved=1#upd-mode")
	}
}
