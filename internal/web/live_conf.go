package web

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"sunkenstar/internal/backup"
	"sunkenstar/internal/config"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/sms"
	"sunkenstar/internal/turnstile"
	"sunkenstar/internal/upload"
	"sunkenstar/internal/version"
	"sunkenstar/internal/video"
	"sunkenstar/internal/web/views"
)

// ---- 后台能改、马上生效的配置 ----
//
// 对外网址、第三方登录、短信、人机验证、图片存储、备份、语言和时区、在线升级的方式。存在 config.env 里（见 config/live.go），
// 密钥不进数据库：备份、搬家的包里没有。
//
// 改了就照新的配置把接外面服务的几样东西重新建一份，整个换掉。正在处理的请求照旧用它拿到的那一份，
// 所以一个函数里要用好几次的，开头拿一次 s.ext()，别中途再拿。

// external 是按配置建好的几样东西。建好以后不改，要改就换一份新的。
type external struct {
	cfg     *config.Config
	oauth   map[string]*oauthProvider // 配好了的第三方登录
	sms     *smsSender                // 发短信验证码，没配时为 nil（见 sms.go）
	captcha *turnstile.Client         // Cloudflare 的人机验证，没有 key 时为 nil（见 captcha.go）
	store   upload.Store              // 上传的图片存在哪
}

// ext 是现在用的那一份。
func (s *Server) ext() *external { return s.extNow.Load() }

// Lang 是论坛的默认语言，日志也用它。后台能改。
func (s *Server) Lang() string { return s.ext().cfg.Lang }

// baseURL 是论坛的对外网址，没设时为空。后台能改（见 siteurl.go），所以别去读 s.cfg 里那份：那是启动时的。
// 子路径改不了，装在哪个子路径下看 s.base。
func (s *Server) baseURL() string { return s.ext().cfg.BaseURL }

func (s *Server) newExternal(cfg *config.Config) (*external, error) {
	x := &external{cfg: cfg, oauth: newOAuthProviders(cfg)}
	var err error
	if x.store, err = cfg.UploadStore(); err != nil {
		return nil, err
	}
	sc, err := cfg.SMS()
	if err != nil {
		return nil, err
	}
	if sc != nil {
		x.sms = &smsSender{smsLog: s.smsLog, client: &sms.Client{Config: *sc, UserAgent: userAgent, HTTP: &http.Client{Timeout: 15 * time.Second}}}
	}
	if cfg.Turnstile() {
		x.captcha = &turnstile.Client{Secret: cfg.TurnstileSecret, UserAgent: userAgent, HTTP: &http.Client{Timeout: 15 * time.Second}}
	}
	if s.onExternal != nil {
		s.onExternal(x)
	}
	return x, nil
}

// userAgent 是和外面的服务打交道时报的名字。
var userAgent = "SunkenStar/" + version.Version

// remoteOf 是配置里异地备份的位置，没设时返回 nil。
func remoteOf(cfg *config.Config) (*backup.Remote, error) {
	cl, err := cfg.BackupRemote()
	if err != nil || cl == nil {
		return nil, err
	}
	return &backup.Remote{Client: cl, Prefix: cfg.BackupS3Prefix, Keep: cfg.BackupS3Keep, Images: cfg.BackupS3Uploads}, nil
}

// changeConf 改配置里的几项：先写配置文件，再换上。写不进去就不换：不然重启以后又变回去，站长还不知道。
// 用环境变量或启动参数设的不改。
func (s *Server) changeConf(set []config.Setting) error {
	s.confMu.Lock()
	defer s.confMu.Unlock()
	old := s.ext()
	var keys []string
	var todo []config.Setting
	for _, x := range set {
		if len(old.cfg.Locked(x.Key)) == 0 {
			keys, todo = append(keys, x.Key), append(todo, x)
		}
	}
	cfg, err := old.cfg.With(todo)
	if err != nil {
		return err
	}
	next, err := s.newExternal(cfg)
	if err != nil {
		return err
	}
	remote, err := remoteOf(cfg)
	if err != nil {
		return err
	}
	if err := cfg.Save(keys...); err != nil {
		return err
	}
	s.extNow.Store(next)
	s.bak.Configure(cfg.BackupKeep, remote)
	s.svc.SetZone(cfg.Location)
	s.useZone()
	s.figures.forget() // 按哪天算变了
	if cfg.VideoCovers != old.cfg.VideoCovers {
		var f *video.Fetcher
		if cfg.VideoCovers {
			f = &video.Fetcher{UserAgent: userAgent}
		}
		s.SetVideoFetcher(f)
	}
	if cfg.Update != old.cfg.Update {
		s.upd.SetMode(cfg.Update)
	}
	s.upd.SetBackup(cfg.UpdateBackup)
	if o := cfg.Origin(); o != "" && cfg.BaseURL != old.cfg.BaseURL {
		if err := s.cop.AddTrustedOrigin(o); err != nil { // 和启动时一样，见 New
			s.log.Error("跨站防护没记下新的对外网址", "err", err)
		}
	}
	if cfg.Lang != old.cfg.Lang || cfg.BaseURL != old.cfg.BaseURL { // 没起站名的，发件人写的是默认的名字；发信要报自己的域名
		if c, err := s.newMailConn(s.mailNow.Load().set); err == nil {
			s.useMail(c)
		}
	}
	s.cfDown.Store(0)
	s.hosts.forget()
	s.forgetGuest()
	return nil
}

// useZone 让自动备份、自动升级按现在的站点时区算钟点。
func (s *Server) useZone() {
	s.bak.SetZone(s.svc.Zone())
	s.upd.SetZone(s.svc.Zone())
}

// storedURL 是图片在对象存储里的公开地址。现在不往对象存储里存了，只要那几项设置还在，以前存过去的图片就还找得到。
func (x *external) storedURL(key string) string {
	if b := x.cfg.S3PublicURL; b != "" {
		return (&upload.S3{PublicURL: b}).URL(key)
	}
	return ""
}

// usesImageHost 说明用着（或者以前用过）外部图床。
func (x *external) usesImageHost() bool { return x.cfg.ImgHostURL != "" }

// saveConf 是 changeConf 加上出错时怎么显示：show 把没存成的原因放回那一页。存好了记进管理日志（page 是后台的哪一页），返回 true。
func (s *Server) saveConf(r *http.Request, page, what string, set []config.Setting, show func(err string)) bool {
	old := s.ext().cfg
	if err := s.changeConf(set); err != nil {
		s.log.Error("保存设置失败", "what", what, "err", err)
		show(i18n.T(r.Context(), "mail.save_failed", s.configFile(), err.Error()))
		return false
	}
	s.log.Info("管理员改了设置", "what", what, "user", currentUser(r.Context()).Username)
	s.noted(r, page, confChanges(old, s.ext().cfg, set)...)
	return true
}

// lockedText 是"这几项是用环境变量设的，后台改不了"里列的那几项，没有就是空的。
func (s *Server) lockedText(keys ...string) string {
	return views.LockedList(s.ext().cfg.Locked(keys...))
}

// keepSecret 决定密钥用哪个：填了就用填的；留空时，same 说明要发给谁没变，就接着用存着的，变了就要重新填。
// 不然拿到管理员会话的人把地址换成自己的，就能收到存着的密钥。
func keepSecret(in, old string, same bool) (string, string) {
	switch {
	case in != "" && badText(in):
		return "", "err.secret_bad"
	case in != "":
		return in, ""
	case old == "":
		return "", "err.secret_empty"
	case !same:
		return "", "err.secret_again"
	}
	return old, ""
}

// sameOrigin 说明两个网址是不是同一个网站：协议、域名、端口都一样。
func sameOrigin(a, b string) bool {
	x, err := url.Parse(a)
	if err != nil || x.Host == "" {
		return false
	}
	y, err := url.Parse(b)
	return err == nil && x.Scheme == y.Scheme && strings.EqualFold(x.Host, y.Host)
}

// webURL 检查是不是一个完整的网址。https 说明只收 https 的。
func webURL(v string, https bool) bool {
	u, err := url.Parse(v)
	return err == nil && u.Host != "" && u.User == nil && (u.Scheme == "https" || !https && u.Scheme == "http") && !badText(v)
}

// tryTimeout 是在后台试一次外面的服务最多等多久。
const tryTimeout = 20 * time.Second
