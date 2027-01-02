package picscan

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// 阿里云内容安全的 ImageModeration，签名是 ACS3-HMAC-SHA256。
//
// 它不收直接传过去的图片：要么给一个它能打开的网址，要么先传到它的临时存储里。论坛的图不一定从外面打得开
// （只给登录的人看的站、本机试用的站），所以一律先传：问它要一份临时的凭证（DescribeUploadToken，不收钱），
// 把图传上去，再告诉它看哪一张。凭证能用一阵，没过期就接着用。那边的文件到期自己会清。
//
// 它分 high、medium、low、none 四档：high 算把握大，medium 算拿不准，low 当作没事。
const (
	aliVersion = "2022-03-02"
	aliForm    = "application/x-www-form-urlencoded"

	aliService     = "postImageCheckByVL"
	aliServiceIntl = "postImageCheckByVL_cb"
)

// aliUpload 是临时存储的凭证。
type aliUpload struct {
	mu     sync.Mutex
	token  *aliToken
	rehost func(endpoint string) string // 测试里换成假的服务
}

type aliToken struct {
	AccessKeyID     string `json:"AccessKeyId"`
	AccessKeySecret string `json:"AccessKeySecret"`
	SecurityToken   string `json:"SecurityToken"`
	Bucket          string `json:"BucketName"`
	Prefix          string `json:"FileNamePrefix"`
	Endpoint        string `json:"OssInternetEndPoint"`
	Expiration      int64  `json:"Expiration"`
}

func (c *Client) aliyun(ctx context.Context, jpeg []byte) (Verdict, error) {
	bucket, object, err := c.aliPut(ctx, jpeg)
	if err != nil {
		return Verdict{}, err
	}
	params, err := json.Marshal(map[string]string{"ossBucketName": bucket, "ossObjectName": object, "dataId": nonce()})
	if err != nil {
		return Verdict{}, err
	}
	service := aliService
	if c.set.Region != Shanghai {
		service = aliServiceIntl
	}
	var d struct {
		RiskLevel string `json:"RiskLevel"`
		Result    []struct {
			Label      string  `json:"Label"`
			Confidence float64 `json:"Confidence"`
			RiskLevel  string  `json:"RiskLevel"`
		} `json:"Result"`
	}
	if err := c.aliCall(ctx, "ImageModeration", url.Values{"Service": {service}, "ServiceParameters": {string(params)}}, &d); err != nil {
		return Verdict{}, err
	}
	if d.RiskLevel == "" && len(d.Result) == 0 {
		return Verdict{}, &Error{Why: WhyFormat, Status: http.StatusOK}
	}
	var v Verdict
	for _, r := range d.Result {
		risk := r.RiskLevel
		if risk == "" {
			risk = d.RiskLevel
		}
		l := None
		switch strings.ToLower(risk) {
		case "high":
			l = Sure
		case "medium":
			l = Maybe
		default:
			continue
		}
		switch {
		case strings.HasPrefix(r.Label, "pornographic"):
			v.Porn.raise(l, r.Confidence)
		case strings.HasPrefix(r.Label, "sexual"):
			v.Sexy.raise(l, r.Confidence)
		case strings.HasPrefix(r.Label, "violent"):
			v.Violence.raise(l, r.Confidence)
		}
	}
	return v, nil
}

// aliCall 调一个接口，把回答里的 Data 解到 data。
func (c *Client) aliCall(ctx context.Context, action string, form url.Values, data any) error {
	body := []byte(form.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/", bytes.NewReader(body))
	if err != nil {
		return err
	}
	h := req.Header
	if len(body) > 0 {
		h.Set("Content-Type", aliForm)
	}
	h.Set("Accept", "application/json")
	h.Set("x-acs-action", action)
	h.Set("x-acs-version", aliVersion)
	h.Set("x-acs-date", c.Now().UTC().Format("2006-01-02T15:04:05Z"))
	h.Set("x-acs-signature-nonce", nonce())
	h.Set("x-acs-content-sha256", sum(body))
	h.Set("Authorization", acs3(c.set.ID, c.set.Key, req, sum(body)))
	status, raw, err := c.do(req)
	if err != nil {
		return err
	}
	var a struct {
		Code    json.RawMessage `json:"Code"`
		Msg     string          `json:"Msg"`
		Message string          `json:"Message"` // 没进到服务里就被拦下的（签名不对这些）用这个
		Data    json.RawMessage `json:"Data"`
	}
	if err := decode(status, raw, &a); err != nil {
		return err
	}
	code := strings.Trim(string(a.Code), `"`)
	if status != http.StatusOK || code != "200" {
		return &Error{Why: aliWhy(status, code), Status: status, Msg: clean(code+" "+a.Msg+a.Message, 300)}
	}
	if err := json.Unmarshal(a.Data, data); err != nil {
		return &Error{Why: WhyFormat, Status: status, Msg: clean(string(raw), 200)}
	}
	return nil
}

// aliWhy 按代码认出是哪种问题：进到服务里的是数字，在外面被拦下的是一个词。
func aliWhy(status int, code string) string {
	switch code {
	case "400", "401", "402":
		return WhyRequest
	case "403", "500", "588":
		return WhyBusy
	case "404", "405", "406", "407":
		return WhyImage
	case "408":
		return WhyOff
	}
	low := strings.ToLower(code)
	switch {
	case hasAny(low, "throttling", "serviceunavailable", "internalerror"):
		return WhyBusy
	case hasAny(low, "overdue", "notopen", "not_open", "notactivated", "arrear"):
		return WhyOff
	case hasAny(low, "accesskey", "signature", "forbidden", "nopermission", "unauthorized", "securitytoken"),
		status == http.StatusUnauthorized, status == http.StatusForbidden:
		return WhyAuth
	case status == http.StatusTooManyRequests, status >= 500:
		return WhyBusy
	}
	return WhyRequest
}

// aliPut 把图传到阿里云的临时存储，返回放在哪。
func (c *Client) aliPut(ctx context.Context, jpeg []byte) (bucket, object string, err error) {
	u := &c.ali
	u.mu.Lock()
	t := u.token
	u.mu.Unlock()
	if t == nil || c.Now().Unix() > t.Expiration-120 {
		t = &aliToken{}
		if err := c.aliCall(ctx, "DescribeUploadToken", nil, t); err != nil {
			return "", "", err
		}
		if t.Bucket == "" || t.Endpoint == "" || t.AccessKeySecret == "" {
			return "", "", &Error{Why: WhyFormat, Status: http.StatusOK}
		}
		u.mu.Lock()
		u.token = t
		u.mu.Unlock()
	}
	host := strings.TrimPrefix(strings.TrimPrefix(t.Endpoint, "https://"), "http://")
	host = strings.TrimRight(host, "/")
	if strings.ContainsAny(host, "/?#@:") || !strings.HasSuffix(host, ".aliyuncs.com") || strings.ContainsAny(t.Bucket, "/?#@:.") {
		return "", "", &Error{Why: WhyFormat, Status: http.StatusOK, Msg: clean(t.Endpoint, 100)}
	}
	object = t.Prefix + nonce() + ".jpg"
	to := "https://" + t.Bucket + "." + host
	if u.rehost != nil {
		to = u.rehost(to)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, to+"/"+ossPath(object), bytes.NewReader(jpeg))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "image/jpeg")
	oss4(req, t, object, ossRegion(host), c.Now())
	status, raw, err := c.do(req)
	if err != nil {
		return "", "", err
	}
	if status != http.StatusOK {
		u.mu.Lock()
		u.token = nil // 凭证也许失效了，下次重新要
		u.mu.Unlock()
		return "", "", &Error{Why: WhyBusy, Status: status, Msg: clean(string(raw), 200)}
	}
	return t.Bucket, object, nil
}

// acs3 算 ACS3-HMAC-SHA256 的 Authorization 头：签 host、content-type 和 x-acs- 开头的头。
func acs3(id, key string, req *http.Request, payload string) string {
	lines := map[string]string{"host": req.URL.Host}
	for k, v := range req.Header {
		k = strings.ToLower(k)
		if k == "content-type" || strings.HasPrefix(k, "x-acs-") {
			lines[k] = strings.TrimSpace(v[0])
		}
	}
	signed, heads := headLines(lines)
	canonical := req.Method + "\n" + req.URL.EscapedPath() + "\n" + req.URL.RawQuery + "\n" + heads + "\n" + signed + "\n" + payload
	to := "ACS3-HMAC-SHA256\n" + sum([]byte(canonical))
	return "ACS3-HMAC-SHA256 Credential=" + id + ",SignedHeaders=" + signed + ",Signature=" + hex.EncodeToString(mac([]byte(key), to))
}

// oss4 给传到 OSS 的请求签名（OSS4-HMAC-SHA256），图片内容不算进签名里（https 已经保证了没人改过）。
func oss4(req *http.Request, t *aliToken, object, region string, now time.Time) {
	now = now.UTC()
	date := now.Format("20060102")
	h := req.Header
	h.Set("x-oss-date", now.Format("20060102T150405Z"))
	h.Set("x-oss-content-sha256", "UNSIGNED-PAYLOAD")
	if t.SecurityToken != "" {
		h.Set("x-oss-security-token", t.SecurityToken)
	}
	lines := map[string]string{}
	for k, v := range h {
		k = strings.ToLower(k)
		if k == "content-type" || strings.HasPrefix(k, "x-oss-") {
			lines[k] = strings.TrimSpace(v[0])
		}
	}
	_, heads := headLines(lines)
	scope := date + "/" + region + "/oss/aliyun_v4_request"
	canonical := req.Method + "\n/" + ossPath(t.Bucket+"/"+object) + "\n\n" + heads + "\n\nUNSIGNED-PAYLOAD"
	to := "OSS4-HMAC-SHA256\n" + h.Get("x-oss-date") + "\n" + scope + "\n" + sum([]byte(canonical))
	k := mac(mac(mac(mac([]byte("aliyun_v4"+t.AccessKeySecret), date), region), "oss"), "aliyun_v4_request")
	h.Set("Authorization", "OSS4-HMAC-SHA256 Credential="+t.AccessKeyID+"/"+scope+",Signature="+hex.EncodeToString(mac(k, to)))
}

// headLines 把要签的头按名字排好，一行一个。
func headLines(lines map[string]string) (names, heads string) {
	keys := make([]string, 0, len(lines))
	for k := range lines {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + ":" + lines[k] + "\n")
	}
	return strings.Join(keys, ";"), b.String()
}

// ossRegion 从 oss-cn-shanghai.aliyuncs.com 里取出 cn-shanghai。
func ossRegion(host string) string {
	r, _, _ := strings.Cut(strings.TrimPrefix(host, "oss-"), ".")
	return strings.TrimSuffix(r, "-internal")
}

// ossPath 给对象的名字转义，斜杠留着。
func ossPath(s string) string {
	parts := strings.Split(s, "/")
	for i, p := range parts {
		parts[i] = strings.ReplaceAll(url.QueryEscape(p), "+", "%20")
	}
	return strings.Join(parts, "/")
}

func nonce() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
