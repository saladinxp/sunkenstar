package web

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

// ---- 限流 ----

// limiter 是令牌桶，一个 key（人、账号或者 IP）一个。只在单个进程内有效；以后多实例部署时换成 Redis 或 PostgreSQL。
type limiter struct {
	mu    sync.Mutex
	r     rate.Limit
	burst int
	m     map[string]*limEntry
	ip    *limiter // 按人算的，另外给同一个 IP 上所有人加起来的上限；没有时为 nil
}

type limEntry struct {
	l    *rate.Limiter
	seen time.Time
}

func newLimiter(r rate.Limit, burst int) *limiter {
	return &limiter{r: r, burst: burst, m: map[string]*limEntry{}}
}

// sharedIP 是同一个 IP 上所有登录的人加起来，能做到一个人的几倍。学校、公司里很多人共用一个 IP，
// 不能互相拖累；又不能让人注册一堆小号就不受限制。
const sharedIP = 10

// newUserLimiter 是登录的人用的（见 allowMe）。
func newUserLimiter(r rate.Limit, burst int) *limiter {
	l := newLimiter(r, burst)
	l.ip = newLimiter(r*sharedIP, burst*sharedIP)
	return l
}

func (l *limiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.m[key]
	if !ok {
		e = &limEntry{l: rate.NewLimiter(l.r, l.burst)}
		l.m[key] = e
	}
	e.seen = time.Now()
	return e.l.Allow()
}

// forget 忘掉一个 key 用掉的次数：密码输对了，前面输错的不算了。
func (l *limiter) forget(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.m, key)
}

// cleanup 删除很久没出现的 key，防止表无限变大。
func (l *limiter) cleanup(idle time.Duration) {
	if l.ip != nil {
		l.ip.cleanup(idle)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	cut := time.Now().Add(-idle)
	for k, e := range l.m {
		if e.seen.Before(cut) {
			delete(l.m, k)
		}
	}
}

// ipKey 是限流时的 IP。IPv6 一台机器就能拿到一整段（/64）地址，每次换一个就绕过去了，所以按段算。
func ipKey(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil || !a.Is6() {
		return ip
	}
	p, err := a.WithZone("").Prefix(64)
	if err != nil {
		return ip
	}
	return p.String()
}

// allow 按 IP 限流：登录、注册这些还不知道是谁的操作。
func (s *Server) allow(l *limiter, r *http.Request) bool {
	return l.allow(ipKey(client(r.Context()).ip))
}

// allowMe 按人限流，没登录的按 IP。发帖、上传、表态这些用它：和别人共用 IP 不受影响，换 IP 也绕不过去。
func (s *Server) allowMe(l *limiter, r *http.Request) bool {
	u := currentUser(r.Context())
	if u == nil {
		return s.allow(l, r)
	}
	return l.allow(userKey(u)) && (l.ip == nil || s.allow(l.ip, r))
}

func userKey(u *ent.User) string { return "u" + strconv.Itoa(u.ID) }

// ---- 密码连着输错 ----
//
// 登录按 IP 限流挡不住换着 IP 试同一个账号的，所以再按账号记一份：连着错 10 次以后，每 2 分钟才能再试一次。
// 不锁账号，不然谁都能故意输错，把站长锁在外面：在这个账号上登录过的浏览器带着一个记号（knownCookie），
// 单独算次数，别人怎么试都不影响它；邮件登录、Passkey 和找回密码也不受影响。
// 账号不存在时一样算，免得能看出哪个账号是真的。

const (
	knownCookie = "sunkenstar_known"
	knownTTL    = 365 * 24 * time.Hour
)

// knownMAC 用密码的哈希当密钥（它从来不离开服务器），所以不用另外存一把，改了密码以前的记号就都作废。
func knownMAC(u *ent.User, nonce string) string {
	m := hmac.New(sha256.New, []byte(u.PasswordHash))
	m.Write([]byte("known-browser|" + strconv.Itoa(u.ID) + "|" + nonce))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// rememberBrowser 在登录成功以后给浏览器留个记号。没有密码的账号用不着。
func (s *Server) rememberBrowser(w http.ResponseWriter, r *http.Request, u *ent.User) {
	if u.PasswordHash == "" {
		return
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return
	}
	nonce := base64.RawURLEncoding.EncodeToString(b)
	s.setKnownCookie(w, r, strconv.Itoa(u.ID)+"."+nonce+"."+knownMAC(u, nonce), int(knownTTL.Seconds()))
}

func (s *Server) setKnownCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: knownCookie, Value: value, Path: "/login", MaxAge: maxAge,
		HttpOnly: true, Secure: client(r.Context()).https, SameSite: http.SameSiteLaxMode,
	})
}

// loginKey 是这次登录算在谁头上：在这个账号上登录过的浏览器算它自己的，别的算账号的。
func (s *Server) loginKey(r *http.Request, login string) string {
	login = forum.LoginName(login)
	if c, err := r.Cookie(knownCookie); err == nil {
		if p := strings.Split(c.Value, "."); len(p) == 3 {
			if id, err := strconv.Atoi(p[0]); err == nil {
				u, err := s.svc.DB().User.Get(r.Context(), id)
				if err == nil && u.PasswordHash != "" && (login == u.UsernameKey || login == u.Email) &&
					hmac.Equal([]byte(p[2]), []byte(knownMAC(u, p[1]))) {
					return "b" + p[1]
				}
			}
		}
	}
	h := sha256.Sum256([]byte(login)) // 填什么都行的框，不把原文留在内存里
	return "a" + base64.RawURLEncoding.EncodeToString(h[:])
}
