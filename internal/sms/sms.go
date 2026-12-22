// Package sms 发短信验证码：阿里云的"短信认证"和"短信服务"、腾讯云的短信。
//
// 只发给中国大陆的手机号。往别的国家和地区发又贵又容易被人拿来刷（专门有人用付费号码收短信分成）。
// 验证码由论坛自己生成、自己核对，对方只管把短信送到。请求签名照两家的公开文档自己写，不引它们的 SDK。
package sms

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/say"
)

// 支持的短信服务商。
const (
	// Aliyun 是阿里云号码认证服务里的"短信认证"：用它送的签名和模板，个人实名的账号就能开，不用企业资质。
	Aliyun = "aliyun"
	// AliyunSMS 是阿里云的"短信服务"：签名和模板要自己申请，要有企业资质。
	AliyunSMS = "aliyun-sms"
	// Tencent 是腾讯云的短信：签名和模板要自己申请。
	Tencent = "tencent"
)

// Providers 是支持的服务商。
var Providers = []string{Aliyun, AliyunSMS, Tencent}

// 模板里的变量，按 Config.Params 里的顺序填。阿里云按名字对，模板里要写成 ${code} 和 ${min}；
// 腾讯云按顺序对，第一个填进 {1}，第二个填进 {2}。
const (
	ParamCode = "code" // 验证码
	ParamMin  = "min"  // 几分钟内有效
)

// GiftTemplate 是阿里云短信认证送的"登录/注册"模板：
// 您的验证码为${code}。尊敬的客户，以上验证码${min}分钟内有效，请注意保密，切勿告知他人。
const GiftTemplate = "100001"

// timeout 是等对方回话的最长时间。
const timeout = 10 * time.Second

// Config 是短信服务商的账号和用哪个签名、模板。
type Config struct {
	Provider  string
	KeyID     string // 阿里云的 AccessKey ID、腾讯云的 SecretId
	KeySecret string // 阿里云的 AccessKey Secret、腾讯云的 SecretKey
	Sign      string // 短信签名的内容，不带【】
	Template  string // 模板的编号
	AppID     string // 腾讯云的 SdkAppId
	Params    []string
}

// ParseParams 认 "code,min" 这样的写法；为空时按服务商给默认的。
func ParseParams(provider, s string) ([]string, error) {
	if strings.TrimSpace(s) == "" {
		if provider == AliyunSMS {
			return []string{ParamCode}, nil // 自己申请的验证码模板多半只有一个变量，多给了会被退回来
		}
		return []string{ParamCode, ParamMin}, nil
	}
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if (p != ParamCode && p != ParamMin) || slices.Contains(out, p) {
			return nil, say.Errorf("只能写 code 和 min，用逗号隔开，各写一次：%q", s)
		}
		out = append(out, p)
	}
	if !slices.Contains(out, ParamCode) {
		return nil, say.Errorf("要有 code（验证码）：%q", s)
	}
	return out, nil
}

// Client 发短信。
type Client struct {
	Config
	UserAgent string
	HTTP      *http.Client // 为空时用 http.DefaultClient
	URL       string       // 接口地址，为空时用服务商自己的；测试里换成本地的假接口

	now   func() time.Time
	nonce func() string
}

// Error 是对方明确说没发：密钥不对、没开通、余额不足、发得太多……
// 不是这种错误（连不上、超时、看不懂回答）时，短信有可能已经发出去了。
type Error struct {
	Code    string // 对方的错误码
	Message string
}

func (e *Error) Error() string {
	if e.Message == "" || e.Message == e.Code {
		return e.Code
	}
	return e.Code + ": " + e.Message
}

// Limited 说明是不是对方嫌这个号码（或者这个账号）发得太多。
func (e *Error) Limited() bool {
	c := strings.ToUpper(e.Code)
	return strings.Contains(c, "LIMIT_CONTROL") || strings.Contains(c, "FREQUENCY") || strings.HasPrefix(c, "LIMITEXCEEDED.PHONENUMBER")
}

// Send 往 phone（11 位的大陆手机号，见 ParsePhone）发一条验证码。对方说收下了才返回 nil。
func (c *Client) Send(ctx context.Context, phone, code string, valid time.Duration) error {
	vals := make([]string, len(c.Params))
	for i, p := range c.Params {
		vals[i] = code
		if p == ParamMin {
			vals[i] = strconv.Itoa(int(valid / time.Minute))
		}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var req *http.Request
	var err error
	switch c.Provider {
	case Aliyun, AliyunSMS:
		req, err = c.aliyun(ctx, phone, vals)
	case Tencent:
		req, err = c.tencent(ctx, phone, vals)
	default:
		return say.Errorf("不认识的短信服务商 %q", c.Provider)
	}
	if err != nil {
		return err
	}
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	res, err := hc.Do(req)
	if err != nil {
		// url.Error 里有整个地址，阿里云的地址里带着手机号和验证码，不能进日志。
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return say.Errorf("连不上 %s：%w", req.URL.Host, err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return say.Errorf("读 %s 的回答：%w", req.URL.Host, err)
	}
	if c.Provider == Tencent {
		err = tencentResult(body)
	} else {
		err = aliyunResult(body)
	}
	if errors.Is(err, errUnknown) {
		return say.Errorf("%s 返回 %s，看不懂它的回答", req.URL.Host, res.Status)
	}
	return err
}

// errUnknown 表示回答的格式不认识。
var errUnknown = errors.New("sms: unknown response")

// aliyunResult 看阿里云的回答：Code 是 OK 才算发了。没开通、签名不对这些时状态码不是 200，格式一样。
func aliyunResult(body []byte) error {
	var r struct{ Code, Message string }
	if json.Unmarshal(body, &r) != nil || r.Code == "" {
		return errUnknown
	}
	if r.Code != "OK" {
		return &Error{Code: r.Code, Message: r.Message}
	}
	return nil
}

// tencentResult 看腾讯云的回答：整个请求不对时有 Error；请求对了还要看这个号码的状态，Ok 才算发了。
func tencentResult(body []byte) error {
	var r struct {
		Response struct {
			Error         *struct{ Code, Message string }
			SendStatusSet []struct{ Code, Message string }
		}
	}
	if json.Unmarshal(body, &r) != nil {
		return errUnknown
	}
	if e := r.Response.Error; e != nil {
		return &Error{Code: e.Code, Message: e.Message}
	}
	if len(r.Response.SendStatusSet) == 0 {
		return errUnknown
	}
	if st := r.Response.SendStatusSet[0]; st.Code != "Ok" {
		return &Error{Code: st.Code, Message: st.Message}
	}
	return nil
}

// jsonText 把 v 写成一行 JSON，不把 <、>、& 转义。
func jsonText(v any) (string, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}
