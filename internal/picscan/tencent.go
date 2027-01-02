package picscan

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// 腾讯云图片内容安全的 ImageModeration，签名是 TC3-HMAC-SHA256。
// 它自己分三档：Block 建议拦、Review 建议人看一下、Pass 没事，正好是把握大、拿不准、没看出来。
const (
	tcAction  = "ImageModeration"
	tcVersion = "2020-12-29"
	tcRegion  = "ap-guangzhou"
	tcType    = "application/json; charset=utf-8"
)

func (c *Client) tencent(ctx context.Context, jpeg []byte) (Verdict, error) {
	body, err := json.Marshal(map[string]any{"FileContent": base64.StdEncoding.EncodeToString(jpeg)})
	if err != nil {
		return Verdict{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/", bytes.NewReader(body))
	if err != nil {
		return Verdict{}, err
	}
	now := c.Now()
	req.Header.Set("Content-Type", tcType)
	req.Header.Set("X-TC-Action", tcAction)
	req.Header.Set("X-TC-Version", tcVersion)
	req.Header.Set("X-TC-Region", tcRegion)
	req.Header.Set("X-TC-Timestamp", strconv.FormatInt(now.Unix(), 10))
	req.Header.Set("Authorization", tc3(c.set.ID, c.set.Key, "ims", req.URL.Host, tcAction, body, now))
	status, raw, err := c.do(req)
	if err != nil {
		return Verdict{}, err
	}
	type hit struct {
		Suggestion string  `json:"Suggestion"`
		Label      string  `json:"Label"`
		Score      float64 `json:"Score"`
	}
	var a struct {
		Response struct {
			hit
			LabelResults []hit `json:"LabelResults"`
			Error        *struct {
				Code    string `json:"Code"`
				Message string `json:"Message"`
			} `json:"Error"`
		} `json:"Response"`
	}
	if err := decode(status, raw, &a); err != nil {
		return Verdict{}, err
	}
	if e := a.Response.Error; e != nil {
		return Verdict{}, &Error{Why: tcWhy(e.Code), Status: status, Msg: clean(e.Code+" "+e.Message, 300)}
	}
	if a.Response.Suggestion == "" {
		why := WhyFormat
		if status >= 500 {
			why = WhyBusy
		}
		return Verdict{}, &Error{Why: why, Status: status, Msg: clean(string(raw), 200)}
	}
	var v Verdict
	for _, h := range append(a.Response.LabelResults, a.Response.hit) {
		l := None
		switch h.Suggestion {
		case "Block":
			l = Sure
		case "Review":
			l = Maybe
		default:
			continue
		}
		switch h.Label {
		case "Porn":
			v.Porn.raise(l, h.Score)
		case "Sexy":
			v.Sexy.raise(l, h.Score)
		case "Terror":
			v.Violence.raise(l, h.Score)
		}
	}
	return v, nil
}

// tcWhy 按错误码认出是哪种问题。
func tcWhy(code string) string {
	switch {
	case strings.HasPrefix(code, "AuthFailure"):
		return WhyAuth
	case strings.HasPrefix(code, "UnauthorizedOperation.Unauthorized"), strings.HasPrefix(code, "ResourcesSoldOut"),
		strings.HasPrefix(code, "FailedOperation.ServiceIsolate"), strings.HasPrefix(code, "LimitExceeded"):
		return WhyOff
	case strings.HasPrefix(code, "UnauthorizedOperation"):
		return WhyAuth
	case strings.HasPrefix(code, "RequestLimitExceeded"), strings.HasPrefix(code, "InternalError"),
		strings.Contains(code, "ModelCallFailed"), strings.HasPrefix(code, "ServiceUnavailable"):
		return WhyBusy
	case strings.Contains(code, "Image"), strings.Contains(code, "File"):
		return WhyImage
	}
	return WhyRequest
}

// tc3 算 TC3-HMAC-SHA256 的 Authorization 头。签进去的头是 content-type、host 和 x-tc-action。
func tc3(id, key, service, host, action string, body []byte, now time.Time) string {
	head, to := tc3Sign(service, host, action, body, now)
	date := now.UTC().Format("2006-01-02")
	k := mac(mac(mac([]byte("TC3"+key), date), service), "tc3_request")
	return "TC3-HMAC-SHA256 Credential=" + id + "/" + date + "/" + service + "/tc3_request, SignedHeaders=" + head +
		", Signature=" + hex.EncodeToString(mac(k, to))
}

func tc3Sign(service, host, action string, body []byte, now time.Time) (head, to string) {
	head = "content-type;host;x-tc-action"
	canonical := "POST\n/\n\ncontent-type:" + tcType + "\nhost:" + host + "\nx-tc-action:" + strings.ToLower(action) + "\n\n" + head + "\n" + sum(body)
	return head, "TC3-HMAC-SHA256\n" + strconv.FormatInt(now.Unix(), 10) + "\n" + now.UTC().Format("2006-01-02") + "/" + service + "/tc3_request\n" + sum([]byte(canonical))
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func mac(key []byte, s string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(s))
	return h.Sum(nil)
}
