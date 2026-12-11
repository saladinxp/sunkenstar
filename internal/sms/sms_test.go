package sms

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// 下面两个的样本是两家的官方 Go SDK（dypnsapi-20170525 v3.0.0、tencentcloud/sms v1.3.232）用假密钥发出来的请求，
// 我们自己算的签名要和它们一模一样。
func TestSignLikeAliyunSDK(t *testing.T) {
	const query = "CountryCode=86&PhoneNumber=13800000000&SignName=%E6%81%92%E5%88%9B%E8%81%94%E4%BC%97%20%2A~%2B%E6%B5%8B%E8%AF%95&TemplateCode=100001&TemplateParam=%7B%22code%22%3A%22012345%22%2C%22min%22%3A%225%22%7D"
	got := acs3("fake-key-id", "fake-key-secret", "POST", query, "", [][2]string{
		{"host", "127.0.0.1:34679"},
		{"x-acs-action", "SendSmsVerifyCode"},
		{"x-acs-content-sha256", "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
		{"x-acs-credentials-provider", "static_ak"},
		{"x-acs-date", "2026-12-22T11:04:43Z"},
		{"x-acs-signature-nonce", "e6a515841792ad965d51afd557b8053e"},
		{"x-acs-version", "2017-05-25"},
	})
	const want = "ACS3-HMAC-SHA256 Credential=fake-key-id,SignedHeaders=host;x-acs-action;x-acs-content-sha256;x-acs-credentials-provider;x-acs-date;x-acs-signature-nonce;x-acs-version,Signature=539b8cd6666333be6d0e5400968e01f47963cd3193d48a211a5a08de26ce9397"
	if got != want {
		t.Errorf("签名不对：\n%s\n要是\n%s", got, want)
	}
	// 查询串的写法也要一样：空格、*、~、+、汉字。
	if q := aliyunQuery(url.Values{
		"PhoneNumber": {"13800000000"}, "CountryCode": {"86"}, "SignName": {"恒创联众 *~+测试"}, "TemplateCode": {"100001"}, "TemplateParam": {`{"code":"012345","min":"5"}`},
	}); q != query {
		t.Errorf("查询串：%s", q)
	}
}

func TestSignLikeTencentSDK(t *testing.T) {
	const body = `{"PhoneNumberSet":["+8613800000000"],"SmsSdkAppId":"1400000000","TemplateId":"1234567","SignName":"恒创联众 *~+测试","TemplateParamSet":["012345","5"]}`
	got := tc3("fake-key-id", "fake-key-secret", "127.0.0.1:34679", body, time.Unix(1797937483, 0))
	const want = "TC3-HMAC-SHA256 Credential=fake-key-id/2026-12-22/sms/tc3_request, SignedHeaders=content-type;host, Signature=da1d14672611b8f25ab2fb237b6cbbf7c038f3f27e46f0a5a0e3352bc3007761"
	if got != want {
		t.Errorf("签名不对：\n%s\n要是\n%s", got, want)
	}
}

// 三种服务商各发一条，看请求里该有的都在，签名和请求对得上。
func TestSend(t *testing.T) {
	var last *http.Request
	var body, reply string
	status := 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		last, body = r, string(b)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	defer srv.Close()
	const tcOK = `{"Response":{"SendStatusSet":[{"SerialNo":"1","PhoneNumber":"+8613800000000","Fee":1,"Code":"Ok","Message":"send success"}],"RequestId":"r"}}`
	client := func(provider string) *Client {
		params, err := ParseParams(provider, "")
		if err != nil {
			t.Fatal(err)
		}
		return &Client{Config: Config{Provider: provider, KeyID: "kid", KeySecret: "ksecret", Sign: "沉星", Template: "T1", AppID: "app1", Params: params}, URL: srv.URL, UserAgent: "SunkenStar/test"}
	}
	send := func(c *Client) error { return c.Send(context.Background(), "13800000000", "012345", 5*time.Minute) }

	for _, tc := range []struct{ provider, action, phone, param string }{
		{Aliyun, "SendSmsVerifyCode", "PhoneNumber", `{"code":"012345","min":"5"}`},
		{AliyunSMS, "SendSms", "PhoneNumbers", `{"code":"012345"}`},
	} {
		c := client(tc.provider)
		reply = `{"Code":"OK","Message":"OK","Success":true}`
		if err := send(c); err != nil {
			t.Fatalf("%s：%v", tc.provider, err)
		}
		q, h := last.URL.Query(), last.Header
		if last.Method != "POST" || h.Get("x-acs-action") != tc.action || h.Get("x-acs-version") != "2017-05-25" || h.Get("User-Agent") != "SunkenStar/test" ||
			q.Get(tc.phone) != "13800000000" || q.Get("SignName") != "沉星" || q.Get("TemplateCode") != "T1" || q.Get("TemplateParam") != tc.param {
			t.Errorf("%s 的请求：%v %v", tc.provider, q, h)
		}
		if _, err := time.Parse(time.RFC3339, h.Get("x-acs-date")); err != nil || len(h.Get("x-acs-signature-nonce")) < 16 {
			t.Errorf("时间和随机数：%v", h)
		}
		heads := [][2]string{{"host", last.Host}}
		for _, k := range []string{"x-acs-action", "x-acs-content-sha256", "x-acs-date", "x-acs-signature-nonce", "x-acs-version"} {
			heads = append(heads, [2]string{k, h.Get(k)})
		}
		if want := acs3("kid", "ksecret", "POST", last.URL.RawQuery, body, heads); h.Get("Authorization") != want {
			t.Errorf("%s 的签名和请求对不上", tc.provider)
		}
	}

	c := client(Tencent)
	reply = tcOK
	if err := send(c); err != nil {
		t.Fatal(err)
	}
	var got struct {
		PhoneNumberSet, TemplateParamSet  []string
		SmsSdkAppId, SignName, TemplateId string //nolint:revive // 名字要和接口一样
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got.PhoneNumberSet, ",") != "+8613800000000" || strings.Join(got.TemplateParamSet, ",") != "012345,5" || got.SmsSdkAppId != "app1" || got.SignName != "沉星" || got.TemplateId != "T1" {
		t.Errorf("腾讯云的正文：%s", body)
	}
	if h := last.Header; h.Get("X-TC-Action") != "SendSms" || h.Get("X-TC-Version") != "2021-01-11" || h.Get("X-TC-Region") == "" || h.Get("X-TC-Timestamp") == "" || h.Get("Content-Type") != "application/json" {
		t.Errorf("腾讯云的请求头：%v", h)
	}

	// 对方说没发：拿得到错误码，看得出是不是嫌发得太多。
	for _, tc := range []struct {
		provider, reply, code string
		status                int
		limited               bool
	}{
		{Aliyun, `{"RequestId":"r","Message":"Specified access key is not found.","Recommend":"x","HostId":"h","Code":"InvalidAccessKeyId.NotFound"}`, "InvalidAccessKeyId.NotFound", 404, false},
		{Aliyun, `{"Code":"BUSINESS_LIMIT_CONTROL","Message":"触发天级流控","Success":false}`, "BUSINESS_LIMIT_CONTROL", 200, true},
		{Aliyun, `{"Code":"biz.FREQUENCY","Message":"check frequency failed","Success":false}`, "biz.FREQUENCY", 200, true},
		{AliyunSMS, `{"Code":"isv.BUSINESS_LIMIT_CONTROL","Message":"触发小时级流控Permits:5"}`, "isv.BUSINESS_LIMIT_CONTROL", 200, true},
		{Tencent, `{"Response":{"Error":{"Code":"AuthFailure.SignatureFailure","Message":"签名错误"},"RequestId":"r"}}`, "AuthFailure.SignatureFailure", 200, false},
		{Tencent, `{"Response":{"SendStatusSet":[{"Code":"LimitExceeded.PhoneNumberDailyLimit","Message":"m"}],"RequestId":"r"}}`, "LimitExceeded.PhoneNumberDailyLimit", 200, true},
		{Tencent, `{"Response":{"SendStatusSet":[{"Code":"LimitExceeded.AppDailyLimit","Message":"m"}],"RequestId":"r"}}`, "LimitExceeded.AppDailyLimit", 200, false},
	} {
		reply, status = tc.reply, tc.status
		var e *Error
		if err := send(client(tc.provider)); !errors.As(err, &e) || e.Code != tc.code || e.Limited() != tc.limited {
			t.Errorf("%s：%v", tc.reply, err)
		}
	}

	// 看不懂的回答、连不上：不是 *Error（短信可能已经发了），错误里不能有手机号、验证码和密钥。
	status, reply = 502, "<html>Bad Gateway</html>"
	for _, p := range Providers {
		var e *Error
		if err := send(client(p)); err == nil || errors.As(err, &e) || !strings.Contains(err.Error(), "502") {
			t.Errorf("%s 看不懂的回答：%v", p, err)
		}
	}
	srv.Close()
	for _, p := range Providers {
		var e *Error
		err := send(client(p))
		if err == nil || errors.As(err, &e) {
			t.Fatalf("%s 连不上：%v", p, err)
		}
		for _, leak := range []string{"13800000000", "012345", "ksecret"} {
			if strings.Contains(err.Error(), leak) {
				t.Errorf("错误里有 %s：%v", leak, err)
			}
		}
	}
}

func TestParsePhone(t *testing.T) {
	for in, want := range map[string]string{
		"13800000000": "13800000000", " 138 0000 0000 ": "13800000000", "+86 138-0000-0000": "13800000000", "008613800000000": "13800000000",
		"8613800000000": "13800000000", "１３８００００００００": "13800000000", "＋86 19900001111": "19900001111", "\u202a13800000000\u202c": "13800000000",
		"(+86) 138 0000 0000": "13800000000",
	} {
		if got, ok := ParsePhone(in); !ok || got != want {
			t.Errorf("%q → %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "12800000000", "1380000000", "138000000000", "+85298765432", "+81 90 1234 5678", "abc", "1380000000a", "13800000000;1", "+86+8613800000000"} {
		if got, ok := ParsePhone(in); ok {
			t.Errorf("%q 不该认：%q", in, got)
		}
	}
	if Mask("13812345678") != "138****5678" || Format("13812345678") != "138 1234 5678" || Mask("1") != "****" {
		t.Error("打码和分段不对")
	}
}

func TestParseParams(t *testing.T) {
	for _, tc := range []struct{ provider, in, want string }{
		{Aliyun, "", "code,min"}, {AliyunSMS, "", "code"}, {Tencent, " ", "code,min"}, {Tencent, "code", "code"}, {AliyunSMS, " min , code ", "min,code"},
	} {
		got, err := ParseParams(tc.provider, tc.in)
		if err != nil || strings.Join(got, ",") != tc.want {
			t.Errorf("%s %q → %v %v", tc.provider, tc.in, got, err)
		}
	}
	for _, in := range []string{"min", "code,code", "code,", "验证码"} {
		if _, err := ParseParams(Tencent, in); err == nil {
			t.Errorf("%q 应该报错", in)
		}
	}
}
