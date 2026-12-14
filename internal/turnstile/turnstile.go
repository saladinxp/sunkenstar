// Package turnstile 向 Cloudflare Turnstile 核对人机验证的令牌。
//
// 浏览器里的小组件做完验证，往表单里加一个隐藏的输入框（Field），里面是一次性的令牌；
// 服务器收到表单以后把令牌和 secret 一起发给 Cloudflare 的核对接口，接口说通过才算。
// 令牌只能核对一次，几分钟后过期，所以表单出错重新显示时要重新做一次验证（整页刷新时小组件会重新出来）。
package turnstile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	// Origin 是小组件的脚本和 iframe 所在的地址，带验证框的页面要在 CSP 的 script-src 和 frame-src 里放行它。
	Origin = "https://challenges.cloudflare.com"
	// ScriptURL 是浏览器里加载的小组件脚本。用显式渲染：脚本加载完调用 app.js 里的 ssTurnstile，由它把验证框放进页面。
	ScriptURL = Origin + "/turnstile/v0/api.js?render=explicit&onload=ssTurnstile"
	// Field 是小组件往表单里加的隐藏输入框的名字。
	Field = "cf-turnstile-response"
	// MaxToken 是令牌最长多少字节，更长的不会是真的令牌，不送去核对。
	MaxToken = 2048
	// timeout 是等核对接口回话的最长时间。
	timeout = 10 * time.Second
)

// VerifyURL 是核对令牌的接口。
const VerifyURL = Origin + "/turnstile/v0/siteverify"

var (
	// ErrMissing 表示表单里没有令牌：没做验证，或者小组件没加载出来（没开脚本、连不上 Cloudflare）。
	ErrMissing = errors.New("turnstile: missing token")
	// ErrFailed 表示 Cloudflare 说没通过：令牌是假的、过期了、用过了，或者是别的表单的。
	ErrFailed = errors.New("turnstile: verification failed")
	// ErrUnavailable 表示没法核对：连不上 Cloudflare、对方出错，或者 secret 不对（站长的配置问题）。
	// 这时不放行，提示稍后再试，错误详情写进日志。
	ErrUnavailable = errors.New("turnstile: verification unavailable")
)

// Client 核对令牌。零值不能用：要有 Secret。
type Client struct {
	Secret    string
	UserAgent string       // 请求头里的 User-Agent，比如 SunkenStar/1.2.3
	HTTP      *http.Client // 为空时用 http.DefaultClient
	URL       string       // 核对接口，为空时用 VerifyURL；测试里换成本地的假接口
}

// result 是核对接口返回的 JSON（只取用得到的字段）。
type result struct {
	Success    bool     `json:"success"`
	ErrorCodes []string `json:"error-codes"`
	Action     string   `json:"action"`
	Hostname   string   `json:"hostname"`
}

// 这几种错误码是站长的配置问题或者对方的问题，不是访客没通过。
var configCodes = []string{"missing-input-secret", "invalid-input-secret", "internal-error"}

// ErrSecret 表示 Cloudflare 不认这个 secret。
var ErrSecret = errors.New("turnstile: invalid secret")

// Check 看 secret 对不对：拿一个假令牌去核对，对方嫌令牌假，说明 secret 是认的。
func (c *Client) Check(ctx context.Context) error {
	err := c.Verify(ctx, "sunkenstar-check", "")
	switch {
	case err == nil, errors.Is(err, ErrFailed): // 官方的测试用 secret 什么令牌都放行
		return nil
	case strings.Contains(err.Error(), "-input-secret"):
		return ErrSecret
	}
	return err
}

// Verify 核对一个令牌。action 是页面上给小组件设的动作名（register、login……），
// 对方返回的动作名对不上时也算没通过，免得别的表单的令牌拿来用。
// 返回 nil 表示通过；ErrMissing、ErrFailed、ErrUnavailable（用 errors.Is 判断，ErrUnavailable 包着具体原因）。
func (c *Client) Verify(ctx context.Context, token, action string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return ErrMissing
	}
	if len(token) > MaxToken {
		return ErrFailed
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	endpoint := c.URL
	if endpoint == "" {
		endpoint = VerifyURL
	}
	form := url.Values{"secret": {c.Secret}, "response": {token}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: HTTP %d", ErrUnavailable, resp.StatusCode)
	}
	var r result
	if err := json.Unmarshal(body, &r); err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if !r.Success {
		for _, code := range r.ErrorCodes {
			if slices.Contains(configCodes, code) {
				return fmt.Errorf("%w: %s", ErrUnavailable, strings.Join(r.ErrorCodes, ", "))
			}
		}
		return fmt.Errorf("%w: %s", ErrFailed, strings.Join(r.ErrorCodes, ", "))
	}
	if action != "" && r.Action != "" && r.Action != action {
		return fmt.Errorf("%w: action %q, want %q", ErrFailed, r.Action, action)
	}
	return nil
}
