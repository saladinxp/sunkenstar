package web

import "time"

// SetOAuthBase 让测试把第三方网站的接口换成假的服务器：base/{provider}/authorize、token、user、emails（QQ 还有 me）。
func (s *Server) SetOAuthBase(base string) {
	for name, p := range s.oauth {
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
}

// SetTurnstileURL 把人机验证的核对接口换成假的服务器。
func (s *Server) SetTurnstileURL(u string) {
	if s.captcha != nil {
		s.captcha.URL = u
	}
}

// SetSMSURL 把短信服务商的接口换成假的服务器。
func (s *Server) SetSMSURL(u string) { s.sms.client.URL = u }

// AgeSMS 让以前发的短信都再早 d，不用真的等着过一分钟、一小时。
func (s *Server) AgeSMS(d time.Duration) {
	s.sms.mu.Lock()
	defer s.sms.mu.Unlock()
	for _, ts := range s.sms.sent {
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
func (s *Server) ForgetCaches() { s.forgetShared() }
