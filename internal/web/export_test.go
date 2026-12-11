package web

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

// SolveCaptcha 返回一张图形验证码的答案。
func (s *Server) SolveCaptcha(token string) string { return s.pics.Solve(token) }

// ForgetCaches 清掉大家共用的那几份缓存（测试里直接改了数据库以后用）。
func (s *Server) ForgetCaches() { s.forgetShared() }
