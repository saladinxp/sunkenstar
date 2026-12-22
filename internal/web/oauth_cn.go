package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/say"
)

// QQ 和微信的登录也是授权码流程，但和标准的 OAuth 2.0 差得比较多，所以不走 oauth2 包：
// 换令牌用 GET、出错时状态码也是 200、没有 PKCE、不给邮箱，微信的参数名还不一样（appid、secret）。
// 防止别人把自己的授权码塞过来，靠的是 state 和 Cookie 对得上，这一步和别的网站一样。

// oauthQuery 用 GET 请求 QQ、微信的接口，参数里有密钥或者访问令牌。
// 对方出错时也返回 JSON，由调用的人看里面的错误码。
func (s *Server) oauthQuery(ctx context.Context, endpoint string, q url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+q.Encode(), nil)
	if err != nil {
		return say.New("接口地址不对")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "SunkenStar")
	res, err := s.oauthHTTP.Do(req)
	if err != nil {
		// url.Error 里是整个地址，带着密钥和令牌，不能写进日志，只留下原因。
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return say.Errorf("%s：%w", endpoint, err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, oauthMaxBody))
	if err != nil {
		return say.Errorf("%s：%w", endpoint, err)
	}
	// QQ 的老接口会把 JSON 包成 callback( {…} );，要了 fmt=json 出错时也可能这样。
	if i, j := bytes.IndexByte(body, '{'), bytes.LastIndexByte(body, '}'); i >= 0 && j > i {
		body = body[i : j+1]
	} else if v, err := url.ParseQuery(strings.TrimSpace(string(body))); err == nil && v.Has("access_token") {
		// QQ 换令牌的老格式：access_token=…&expires_in=…，没理会 fmt=json 时是这样。
		body, _ = json.Marshal(map[string]string{"access_token": v.Get("access_token")})
	}
	if err := json.Unmarshal(body, out); err != nil {
		return say.Errorf("%s 返回 %s，不是 JSON", endpoint, res.Status)
	}
	return nil
}

// qqIdentity 用授权码换访问令牌，再读 openid（这个人在这个应用里不变的 ID）和昵称。
func (s *Server) qqIdentity(ctx context.Context, p *oauthProvider, code string) (in forum.Identity, suggest string, err error) {
	var tok struct {
		AccessToken string `json:"access_token"`
		Error       any    `json:"error"`
		Desc        string `json:"error_description"`
	}
	if err := s.oauthQuery(ctx, p.conf.Endpoint.TokenURL, url.Values{
		"grant_type": {"authorization_code"}, "client_id": {p.conf.ClientID}, "client_secret": {p.conf.ClientSecret},
		"code": {code}, "redirect_uri": {p.conf.RedirectURL}, "fmt": {"json"},
	}, &tok); err != nil {
		return in, "", err
	}
	if tok.AccessToken == "" {
		return in, "", say.Errorf("换访问令牌：%v %s", tok.Error, tok.Desc)
	}
	var me struct {
		OpenID string `json:"openid"`
		Error  any    `json:"error"`
		Desc   string `json:"error_description"`
	}
	if err := s.oauthQuery(ctx, p.openIDURL, url.Values{"access_token": {tok.AccessToken}, "fmt": {"json"}}, &me); err != nil {
		return in, "", err
	}
	if me.OpenID == "" {
		return in, "", say.Errorf("读 openid：%v %s", me.Error, me.Desc)
	}
	var qu struct {
		Ret      int    `json:"ret"`
		Msg      string `json:"msg"`
		Nickname string `json:"nickname"`
	}
	if err := s.oauthQuery(ctx, p.userURL, url.Values{
		"access_token": {tok.AccessToken}, "oauth_consumer_key": {p.conf.ClientID}, "openid": {me.OpenID},
	}, &qu); err != nil {
		return in, "", err
	}
	if qu.Ret != 0 {
		return in, "", say.Errorf("读用户信息：%d %s", qu.Ret, qu.Msg)
	}
	return forum.Identity{Provider: p.name, Subject: me.OpenID, Login: qu.Nickname}, qu.Nickname, nil
}

// wechatIdentity 用授权码换访问令牌和 openid，再读昵称。
// 只认 openid：它在这个应用里不变；unionid 只在有的情况下给，拿它当 ID 会一个人变成两个人。
func (s *Server) wechatIdentity(ctx context.Context, p *oauthProvider, code string) (in forum.Identity, suggest string, err error) {
	var tok struct {
		AccessToken string `json:"access_token"`
		OpenID      string `json:"openid"`
		ErrCode     int    `json:"errcode"`
		ErrMsg      string `json:"errmsg"`
	}
	if err := s.oauthQuery(ctx, p.conf.Endpoint.TokenURL, url.Values{
		"grant_type": {"authorization_code"}, "appid": {p.conf.ClientID}, "secret": {p.conf.ClientSecret}, "code": {code},
	}, &tok); err != nil {
		return in, "", err
	}
	if tok.AccessToken == "" || tok.OpenID == "" {
		return in, "", say.Errorf("换访问令牌：%d %s", tok.ErrCode, tok.ErrMsg)
	}
	var wu struct {
		Nickname string `json:"nickname"`
		ErrCode  int    `json:"errcode"`
		ErrMsg   string `json:"errmsg"`
	}
	if err := s.oauthQuery(ctx, p.userURL, url.Values{"access_token": {tok.AccessToken}, "openid": {tok.OpenID}}, &wu); err != nil {
		return in, "", err
	}
	if wu.ErrCode != 0 {
		return in, "", say.Errorf("读用户信息：%d %s", wu.ErrCode, wu.ErrMsg)
	}
	return forum.Identity{Provider: p.name, Subject: tok.OpenID, Login: wu.Nickname}, wu.Nickname, nil
}

// wechatAuthURL 是微信显示二维码的页面。
func wechatAuthURL(p *oauthProvider, state string) string {
	return p.conf.Endpoint.AuthURL + "?" + url.Values{
		"appid": {p.conf.ClientID}, "redirect_uri": {p.conf.RedirectURL}, "response_type": {"code"},
		"scope": {strings.Join(p.conf.Scopes, ",")}, "state": {state},
	}.Encode() + "#wechat_redirect"
}

// onPhone 看是不是手机上的浏览器（平板不算：平板上的二维码可以用手机扫）。
func onPhone(r *http.Request) bool {
	ua := r.UserAgent()
	return strings.Contains(ua, "Mobile") && !strings.Contains(ua, "iPad")
}
