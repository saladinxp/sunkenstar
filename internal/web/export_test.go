package web

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"time"

	"golang.org/x/time/rate"

	"sunkenstar/internal/dbmove"
	"sunkenstar/internal/linkcard"
	"sunkenstar/internal/picscan"
)

// Clocks 是自动备份、自动升级看的钟：按哪个时区算几点。
func (s *Server) Clocks() (bak, upd time.Time) { return s.bak.LocalNow(), s.upd.LocalNow() }

// fake 把外面的服务换成假的，以后在后台改了设置也还是假的。
func (s *Server) fake(f func(*external)) {
	before := s.onExternal
	s.onExternal = func(x *external) {
		if before != nil {
			before(x)
		}
		f(x)
	}
	f(s.ext())
}

// SetPicScan 让测试把图片审核服务的请求转到假的服务器，换设置以后也一样。
func (s *Server) SetPicScan(rt http.RoundTripper) {
	s.onPicScan = func(c *picscan.Client) { c.HTTP.Transport = rt }
}

// SetOAuthBase 让测试把第三方网站的接口换成假的服务器：base/{provider}/authorize、token、user、emails（QQ 还有 me）。
func (s *Server) SetOAuthBase(base string) {
	s.fake(func(x *external) {
		for name, p := range x.oauth {
			if p.oidc != nil {
				continue // 地址是配置里填的，测试直接填假的服务器
			}
			p.conf.Endpoint.AuthURL = base + "/" + name + "/authorize"
			p.conf.Endpoint.TokenURL = base + "/" + name + "/token"
			p.userURL = base + "/" + name + "/user"
			if p.openIDURL != "" {
				p.openIDURL = base + "/" + name + "/me"
			}
			if p.emailsURL != "" {
				p.emailsURL = base + "/" + name + "/emails"
			}
		}
	})
}

// SetTurnstileURL 把人机验证的核对接口换成假的服务器。
func (s *Server) SetTurnstileURL(u string) {
	s.fake(func(x *external) {
		if x.captcha != nil {
			x.captcha.URL = u
		}
	})
}

// SetSMSURL 把短信服务商的接口换成假的服务器。
func (s *Server) SetSMSURL(u string) {
	s.fake(func(x *external) {
		if x.sms != nil {
			x.sms.client.URL = u
		}
	})
}

// SetImageClient 换掉后台试着打开图片时用的 HTTP 客户端（认得测试的证书）。
func (s *Server) SetImageClient(c *http.Client) { s.tryHTTP = c }

// AgeSMS 让以前发的短信都再早 d，不用真的等着过一分钟、一小时。
func (s *Server) AgeSMS(d time.Duration) {
	s.smsLog.mu.Lock()
	defer s.smsLog.mu.Unlock()
	for _, ts := range s.smsLog.sent {
		for i := range ts {
			ts[i] = ts[i].Add(-d)
		}
	}
}

// SolveCaptcha 返回一张图形验证码的答案。
func (s *Server) SolveCaptcha(token string) string { return s.pics.Solve(token) }

// ForgetProofs 让刚证明过的本人都不算数，像过了很久一样。
func (s *Server) ForgetProofs() { s.proofs.cleanup(time.Now().Add(24 * time.Hour)) }

// ForgetCaches 清掉大家共用的那几份缓存（测试里直接改了数据库以后用）。
func (s *Server) ForgetCaches() {
	s.forgetShared()
	s.dbNow.forget()
}

// SlowCaches 假装存着的榜单都算了很久，像在很大的站上：过期了也先给旧的，后台重算。返回一共几份。
func (s *Server) SlowCaches() int {
	return slowCache(s.best) + slowCache(s.today) + slowCache(s.ranks) + slowCache(s.hot) + slowCache(s.more)
}

func slowCache[K comparable, V any](c *cache[K, V]) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range c.m {
		e.cost = 10 * time.Second
	}
	return len(c.m)
}

// APIOp 是开放接口能做的一件事，给测试看的。
type APIOp struct {
	Name, Method, Path string
	Scopes             []string
}

// APIOps 是所有的接口。顺便检查表里写得对不对：地址里的参数都登记了，说明都有中英文。
func APIOps(bad func(string)) []APIOp {
	var out []APIOp
	for _, op := range apiOps {
		out = append(out, APIOp{op.name, op.method, op.path, op.scopes})
		if op.doc[0] == "" || op.doc[1] == "" {
			bad(op.name + " 没有说明")
		}
		if (op.tool[0] == "") != (op.tool[1] == "") {
			bad(op.name + " 给 MCP 的说明少了一种语言")
		}
		if !op.reads() && len(op.scopes) == 0 {
			bad(op.name + " 会改东西，却不要权限")
		}
		for _, m := range apiPathRe.FindAllStringSubmatch(op.path, -1) {
			if !slices.ContainsFunc(op.params, func(p apiParam) bool { return p.name == m[1] && p.required }) {
				bad(op.name + " 地址里的 " + m[1] + " 没有登记成必填的参数")
			}
		}
		for _, p := range op.params {
			if p.doc[0] == "" || p.doc[1] == "" {
				bad(op.name + " 的 " + p.name + " 没有说明")
			}
			if len(p.enum) > 0 && p.kind != kindString {
				bad(op.name + " 的 " + p.name + "：只有字符串能限定几个值")
			}
		}
	}
	return out
}

var apiPathRe = regexp.MustCompile(`\{(\w+)\}`)

// BackfillCovers 补一轮没做的封面（平时启动时和每小时一次）。
func (s *Server) BackfillCovers(ctx context.Context) { s.backfillCovers(ctx) }

// CleanupFiles 马上清理一次没人用的附件，和每小时做的一样。
func (s *Server) CleanupFiles(ctx context.Context) (int, error) { return s.cleanupFiles(ctx) }

// SetPush 换掉往外发的客户端和等多久（测试里不用真等、不连外网）。
func (s *Server) SetPush(rt http.RoundTripper, wait, online time.Duration) {
	s.push.client = newPushClient(rt)
	s.push.wait, s.push.online, s.push.every = wait, online, 10*time.Millisecond
}

// SetHookNet 换掉群通知往外发用的连接。
func (s *Server) SetHookNet(rt http.RoundTripper) { s.hooks.client.Transport = rt }

// SetHookSoon 换掉等着再试时来了新的、隔多久就马上试。
func (s *Server) SetHookSoon(d time.Duration) { s.hooks.soon = d }

// SetCardNet 换掉抓网址用的网络（测试里换成假的）。
func (s *Server) SetCardNet(rt http.RoundTripper) {
	s.cards.mu.Lock()
	s.cards.fetch = linkcard.New(userAgent, "zh-CN", rt)
	s.cards.mu.Unlock()
}

// WaitPics 等星图的小图做完，再忘掉记着的数目：数得慢时页面先用上次的，机器忙的时候测试会看到旧的。
func (s *Server) WaitPics() {
	s.wall.wg.Wait()
	s.wall.boards.mu.Lock()
	s.wall.boards.at = time.Time{}
	s.wall.boards.mu.Unlock()
	s.wall.mu.Lock()
	s.wall.people = nil
	s.wall.mu.Unlock()
}

// BackfillPics 补一轮星图的小图（平时启动时和每小时一次）。
func (s *Server) BackfillPics(ctx context.Context) { s.backfillPics(ctx) }

// CleanPics 马上清一遍没用上的图（平时每天夜里一次）。
func (s *Server) CleanPics(ctx context.Context) bool { return s.cleanPics(ctx) }

// PurgeStray 把彻底删除过、又冒出来的文件再删一次（平时启动以后和每小时一次）。
func (s *Server) PurgeStray(ctx context.Context) error { return s.svc.EachGone(ctx, s.removeStray) }

// StartPurge 接着删彻底删除了的图。
func (s *Server) StartPurge(ctx context.Context, now bool) <-chan struct{} {
	return s.startPurge(ctx, now)
}

// Mover 是后台换数据库的那一套。
func (s *Server) Mover() *dbmove.Mover { return s.mover }

// LastMentions 让每个人写 @ 时只能再问 n 次，一小时才回来一次：照平常的限流一直问，机器慢的时候边问边恢复，问不完。
func (s *Server) LastMentions(n int) { s.mentionLimit = newUserLimiter(rate.Every(time.Hour), n) }

// LastAPI 和 LastMentions 一样，限的是每个 API 令牌。
func (s *Server) LastAPI(n int) { s.apiLimit = newLimiter(rate.Every(time.Hour), n) }

// FreeSearch 不限搜索的次数。
func (s *Server) FreeSearch() { s.searchLimit = newUserLimiter(rate.Inf, 1) }
