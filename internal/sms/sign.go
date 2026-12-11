package sms

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// 两家的接口地址。
const (
	aliyunURL    = "https://dypnsapi.aliyuncs.com" // 号码认证服务（短信认证在它里面）
	aliyunSMSURL = "https://dysmsapi.aliyuncs.com" // 短信服务
	tencentURL   = "https://sms.tencentcloudapi.com"

	tencentRegion = "ap-guangzhou" // 国内短信的接口随便哪个地域都行，必须填一个
)

func (c *Client) clock() time.Time {
	if c.now != nil {
		return c.now().UTC()
	}
	return time.Now().UTC()
}

func (c *Client) base(def string) string {
	if c.URL != "" {
		return c.URL
	}
	return def
}

func hexSHA256(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func hmacSHA256(key []byte, s string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(s))
	return h.Sum(nil)
}

// aliyun 拼阿里云的请求。参数都在地址里，正文是空的，用 V3 签名（ACS3-HMAC-SHA256），和它的 Go SDK 一样。
func (c *Client) aliyun(ctx context.Context, phone string, vals []string) (*http.Request, error) {
	params := map[string]string{}
	for i, p := range c.Params {
		params[p] = vals[i]
	}
	param, err := jsonText(params)
	if err != nil {
		return nil, err
	}
	q := url.Values{"SignName": {c.Sign}, "TemplateCode": {c.Template}, "TemplateParam": {param}}
	action, base := "SendSmsVerifyCode", aliyunURL
	if c.Provider == AliyunSMS {
		action, base = "SendSms", aliyunSMSURL
		q.Set("PhoneNumbers", phone)
	} else {
		q.Set("PhoneNumber", phone)
		q.Set("CountryCode", "86")
	}
	query := aliyunQuery(q)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base(base)+"/?"+query, nil)
	if err != nil {
		return nil, err
	}
	nonce := rand.Text()
	if c.nonce != nil {
		nonce = c.nonce()
	}
	// 参加签名的请求头，按名字排好。
	heads := [][2]string{
		{"host", req.URL.Host},
		{"x-acs-action", action},
		{"x-acs-content-sha256", hexSHA256("")},
		{"x-acs-date", c.clock().Format("2006-01-02T15:04:05Z")},
		{"x-acs-signature-nonce", nonce},
		{"x-acs-version", "2017-05-25"},
	}
	for _, h := range heads[1:] {
		req.Header.Set(h[0], h[1])
	}
	req.Header.Set("Authorization", acs3(c.KeyID, c.KeySecret, req.Method, query, "", heads))
	req.Header.Set("Accept", "application/json")
	return req, nil
}

// acs3 算阿里云 V3 签名的 Authorization。heads 是参加签名的请求头，名字小写、按名字排好。
func acs3(id, secret, method, query, body string, heads [][2]string) string {
	var lines strings.Builder
	names := make([]string, len(heads))
	for i, h := range heads {
		names[i] = h[0]
		lines.WriteString(h[0] + ":" + strings.TrimSpace(h[1]) + "\n")
	}
	list := strings.Join(names, ";")
	canonical := strings.Join([]string{method, "/", query, lines.String(), list, hexSHA256(body)}, "\n")
	sig := hex.EncodeToString(hmacSHA256([]byte(secret), "ACS3-HMAC-SHA256\n"+hexSHA256(canonical)))
	return "ACS3-HMAC-SHA256 Credential=" + id + ",SignedHeaders=" + list + ",Signature=" + sig
}

// aliyunQuery 按名字排好、按 RFC 3986 编码：空格是 %20，* 也要编码，~ 不编码。
func aliyunQuery(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	esc := func(s string) string {
		return strings.NewReplacer("+", "%20", "*", "%2A").Replace(url.QueryEscape(s))
	}
	for i, k := range keys {
		keys[i] = esc(k) + "=" + esc(q.Get(k))
	}
	return strings.Join(keys, "&")
}

// tencent 拼腾讯云的请求：正文是 JSON，用 TC3-HMAC-SHA256 签名。
func (c *Client) tencent(ctx context.Context, phone string, vals []string) (*http.Request, error) {
	body, err := jsonText(map[string]any{
		"PhoneNumberSet": []string{"+86" + phone}, "SmsSdkAppId": c.AppID, "SignName": c.Sign, "TemplateId": c.Template, "TemplateParamSet": vals,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base(tencentURL)+"/", strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	now := c.clock()
	req.Header.Set("Authorization", tc3(c.KeyID, c.KeySecret, req.URL.Host, body, now))
	req.Header.Set("Content-Type", tencentType)
	req.Header.Set("X-TC-Action", "SendSms")
	req.Header.Set("X-TC-Version", "2021-01-11")
	req.Header.Set("X-TC-Region", tencentRegion)
	req.Header.Set("X-TC-Timestamp", strconv.FormatInt(now.Unix(), 10))
	return req, nil
}

const tencentType = "application/json"

// tc3 算腾讯云 V3 签名的 Authorization。
func tc3(id, secret, host, body string, now time.Time) string {
	const list = "content-type;host"
	day := now.UTC().Format("2006-01-02")
	scope := day + "/sms/tc3_request"
	canonical := strings.Join([]string{http.MethodPost, "/", "", "content-type:" + tencentType + "\nhost:" + host + "\n", list, hexSHA256(body)}, "\n")
	key := hmacSHA256([]byte("TC3"+secret), day)
	key = hmacSHA256(key, "sms")
	key = hmacSHA256(key, "tc3_request")
	sig := hex.EncodeToString(hmacSHA256(key, strings.Join([]string{"TC3-HMAC-SHA256", strconv.FormatInt(now.Unix(), 10), scope, hexSHA256(canonical)}, "\n")))
	return "TC3-HMAC-SHA256 Credential=" + id + "/" + scope + ", SignedHeaders=" + list + ", Signature=" + sig
}
