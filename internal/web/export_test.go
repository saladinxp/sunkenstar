package web

import (
	"regexp"
	"slices"
	"time"
)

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
