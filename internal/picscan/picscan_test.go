package picscan

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

var jpg = []byte("\xff\xd8\xff pretend jpeg")

// fake 起一个假的服务，h 拿到请求和请求体，决定回什么。
func fake(t *testing.T, set Settings, h func(r *http.Request, body []byte) (int, string)) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		status, out := h(r, raw)
		if status == http.StatusFound {
			w.Header().Set("Location", "/elsewhere")
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, out)
	}))
	t.Cleanup(srv.Close)
	c, err := New(set, "SunkenStar/test")
	if err != nil {
		t.Fatal(err)
	}
	c.base = srv.URL
	c.ali.rehost = func(to string) string { return srv.URL + "/" + strings.TrimPrefix(to, "https://") }
	return c
}

func why(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Why
	}
	return ""
}

func TestNew(t *testing.T) {
	for _, x := range []struct {
		set Settings
		ok  bool
	}{
		{Settings{Provider: Tencent, ID: "a", Key: "b"}, true},
		{Settings{Provider: Tencent, Key: "b"}, false},
		{Settings{Provider: Aliyun, ID: "a", Key: "b"}, true},
		{Settings{Provider: Aliyun, ID: "a", Key: "b", Region: Singapore}, true},
		{Settings{Provider: Aliyun, ID: "a", Key: "b", Region: "evil.example/"}, false},
		{Settings{Provider: OpenAI, Key: "b"}, true},
		{Settings{Provider: OpenAI}, false},
		{Settings{Provider: "other", Key: "b"}, false},
	} {
		c, err := New(x.set, "")
		if (err == nil) != x.ok {
			t.Errorf("%+v：%v", x.set, err)
		}
		if err == nil && !strings.HasPrefix(c.base, "https://") {
			t.Errorf("%+v：%s", x.set, c.base)
		}
	}
}

// 各家签名文档里的例子。

func TestTC3(t *testing.T) {
	body := []byte(`{"Limit": 1, "Filters": [{"Values": ["\u672a\u547d\u540d"], "Name": "instance-name"}]}`)
	if got := sum(body); got != "35e9c5b0e3ae67532d3c9f17ead6c90222632e5b1ff7f6e89887f1398934f064" {
		t.Errorf("请求体的哈希 %s", got)
	}
	_, to := tc3Sign("cvm", "cvm.tencentcloudapi.com", "DescribeInstances", body, time.Unix(1551113065, 0))
	want := "TC3-HMAC-SHA256\n1551113065\n2019-02-25/cvm/tc3_request\n7019a55be8395899b900fb5564e4200d984910f34794a27cb3fb7d10ff6a1e84"
	if to != want {
		t.Errorf("要签的是\n%s\n应该是\n%s", to, want)
	}
}

func TestACS3(t *testing.T) {
	req, _ := http.NewRequest("POST", "https://ecs.cn-shanghai.aliyuncs.com/?ImageId=win2019_1809_x64_dtc_zh-cn_40G_alibase_20230811.vhd&RegionId=cn-shanghai", nil)
	req.Header.Set("x-acs-action", "RunInstances")
	req.Header.Set("x-acs-version", "2014-05-26")
	req.Header.Set("x-acs-date", "2023-10-26T10:22:32Z")
	req.Header.Set("x-acs-signature-nonce", "3156853299f313e23d1673dc12e1703d")
	req.Header.Set("x-acs-content-sha256", sum(nil))
	req.Header.Set("User-Agent", "不签")
	got := acs3("YourAccessKeyId", "YourAccessKeySecret", req, sum(nil))
	want := "ACS3-HMAC-SHA256 Credential=YourAccessKeyId,SignedHeaders=host;x-acs-action;x-acs-content-sha256;x-acs-date;x-acs-signature-nonce;x-acs-version,Signature=06563a9e1b43f5dfe96b81484da74bceab24a1d853912eee15083a6f0f3283c0"
	if got != want {
		t.Errorf("得到\n%s\n应该是\n%s", got, want)
	}
}

// 对照值是用阿里云官方的 OSS Go SDK v2（v1.6.2）算的。
func TestOSS4(t *testing.T) {
	req, _ := http.NewRequest("PUT", "https://oss-cip-shanghai.oss-cn-shanghai.aliyuncs.com/upload/1xxb89/a%20b.jpg", nil)
	req.Header.Set("Content-Type", "image/jpeg")
	tok := &aliToken{AccessKeyID: "STS.id", AccessKeySecret: "secret", SecurityToken: "token", Bucket: "oss-cip-shanghai"}
	oss4(req, tok, "upload/1xxb89/a b.jpg", ossRegion("oss-cn-shanghai.aliyuncs.com"), time.Unix(1702743657, 0))
	want := "OSS4-HMAC-SHA256 Credential=STS.id/20231216/cn-shanghai/oss/aliyun_v4_request,Signature=50a57cfdca857a7b8887852d8b0051379e092af7e2de413c8ebe4ce8300b6e4b"
	if got := req.Header.Get("Authorization"); got != want {
		t.Errorf("得到\n%s\n应该是\n%s", got, want)
	}
}

func TestOpenAI(t *testing.T) {
	status, out := 200, ""
	c := fake(t, Settings{Provider: OpenAI, Key: "sk-1"}, func(r *http.Request, body []byte) (int, string) {
		var b struct {
			Model string
			Input []struct {
				Type     string
				ImageURL struct{ URL string } `json:"image_url"`
			}
		}
		if err := json.Unmarshal(body, &b); err != nil || b.Model != openaiModel || len(b.Input) != 1 ||
			b.Input[0].ImageURL.URL != "data:image/jpeg;base64,"+base64.StdEncoding.EncodeToString(jpg) {
			t.Errorf("请求体 %s %v", body, err)
		}
		if r.URL.Path != "/v1/moderations" || r.Header.Get("Authorization") != "Bearer sk-1" || r.UserAgent() != "SunkenStar/test" {
			t.Errorf("%s %v", r.URL.Path, r.Header)
		}
		return status, out
	})
	score := func(sexual, gore string) string {
		return `{"results":[{"flagged":true,"categories":{},"category_scores":{"sexual":` + sexual + `,"violence":0.99,"violence/graphic":` + gore + `}}]}`
	}
	for _, x := range []struct {
		status int
		out    string
		want   Verdict
		why    string
	}{
		{200, score("0.001", "0.02"), Verdict{}, ""},
		{200, score("0.97", "0.02"), Verdict{Porn: Mark{Sure, 97}}, ""},
		{200, score("0.5", "0.9"), Verdict{Porn: Mark{Maybe, 50}, Violence: Mark{Sure, 90}}, ""},
		{200, score("0.25", "0.5"), Verdict{Sexy: Mark{Maybe, 25}, Violence: Mark{Maybe, 50}}, ""},
		{200, `{"results":[]}`, Verdict{}, WhyFormat},
		{200, `<html>`, Verdict{}, WhyFormat},
		{400, `{"error":{"message":"bad","type":"invalid_request_error","code":"invalid_image_format"}}`, Verdict{}, WhyImage},
		{400, `{"error":{"message":"bad","type":"invalid_request_error","code":null}}`, Verdict{}, WhyRequest},
		{401, `{"error":{"message":"Incorrect API key","code":"invalid_api_key"}}`, Verdict{}, WhyAuth},
		{403, `{"error":{"message":"Country, region, or territory not supported","code":"unsupported_country_region_territory"}}`, Verdict{}, WhyRegion},
		{429, `{"error":{"message":"You exceeded your current quota","code":"insufficient_quota"}}`, Verdict{}, WhyOff},
		{429, `{"error":{"message":"slow down","code":"rate_limit_exceeded"}}`, Verdict{}, WhyBusy},
		{502, `bad gateway`, Verdict{}, WhyBusy},
		{302, ``, Verdict{}, WhyFormat},
	} {
		status, out = x.status, x.out
		v, err := c.Check(context.Background(), jpg)
		if v != x.want || why(err) != x.why {
			t.Errorf("%d %s：%+v %v", x.status, x.out, v, err)
		}
	}
}

func TestTencent(t *testing.T) {
	out := ""
	c := fake(t, Settings{Provider: Tencent, ID: "AKID", Key: "k"}, func(r *http.Request, body []byte) (int, string) {
		var b map[string]string
		if err := json.Unmarshal(body, &b); err != nil || len(b) != 1 || b["FileContent"] != base64.StdEncoding.EncodeToString(jpg) {
			t.Errorf("请求体 %s %v", body, err)
		}
		h := r.Header
		if h.Get("X-TC-Action") != "ImageModeration" || h.Get("X-TC-Version") != "2020-12-29" || h.Get("X-TC-Region") == "" ||
			!strings.HasPrefix(h.Get("Authorization"), "TC3-HMAC-SHA256 Credential=AKID/2023-12-16/ims/tc3_request, SignedHeaders=content-type;host;x-tc-action, Signature=") {
			t.Errorf("头 %v", h)
		}
		return 200, out
	})
	c.Now = func() time.Time { return time.Unix(1702743657, 0) }
	fail := func(code string) string {
		return `{"Response":{"Error":{"Code":"` + code + `","Message":"m"},"RequestId":"1"}}`
	}
	for _, x := range []struct {
		out  string
		want Verdict
		why  string
	}{
		{`{"Response":{"Suggestion":"Pass","Label":"Normal","Score":0,"LabelResults":[{"Scene":"Porn","Suggestion":"Pass","Label":"Porn","Score":12}]}}`, Verdict{}, ""},
		{`{"Response":{"Suggestion":"Block","Label":"Porn","Score":98,"LabelResults":[{"Suggestion":"Block","Label":"Porn","Score":98},{"Suggestion":"Review","Label":"Sexy","Score":70}]}}`,
			Verdict{Porn: Mark{Sure, 98}, Sexy: Mark{Maybe, 70}}, ""},
		{`{"Response":{"Suggestion":"Review","Label":"Porn","Score":72}}`, Verdict{Porn: Mark{Maybe, 72}}, ""},
		{`{"Response":{"Suggestion":"Block","Label":"Terror","Score":91}}`, Verdict{Violence: Mark{Sure, 91}}, ""},
		{`{"Response":{"Suggestion":"Block","Label":"Ad","Score":99}}`, Verdict{}, ""},
		{`{"Response":{}}`, Verdict{}, WhyFormat},
		{fail("AuthFailure.SignatureFailure"), Verdict{}, WhyAuth},
		{fail("AuthFailure.SecretIdNotFound"), Verdict{}, WhyAuth},
		{fail("UnauthorizedOperation"), Verdict{}, WhyAuth},
		{fail("UnauthorizedOperation.Unauthorized"), Verdict{}, WhyOff},
		{fail("RequestLimitExceeded"), Verdict{}, WhyBusy},
		{fail("ResourceUnavailable.ModelCallFailed"), Verdict{}, WhyBusy},
		{fail("InternalError"), Verdict{}, WhyBusy},
		{fail("ResourceUnavailable.InvalidImageContent"), Verdict{}, WhyImage},
		{fail("InvalidParameterValue.ImageSizeTooSmall"), Verdict{}, WhyImage},
		{fail("InvalidParameter"), Verdict{}, WhyRequest},
	} {
		out = x.out
		v, err := c.Check(context.Background(), jpg)
		if v != x.want || why(err) != x.why {
			t.Errorf("%s：%+v %v", x.out, v, err)
		}
	}
}

func TestAliyun(t *testing.T) {
	now := time.Unix(1702743657, 0)
	var tokens, puts int
	status, out, putStatus := 200, "", 200
	put := ""
	c := fake(t, Settings{Provider: Aliyun, ID: "LTAI", Key: "k"}, func(r *http.Request, body []byte) (int, string) {
		if r.Method == "PUT" {
			puts++
			if !bytes.Equal(body, jpg) || r.Header.Get("x-oss-security-token") != "tok" || !strings.HasPrefix(r.URL.Path, "/b1.oss-cn-shanghai.aliyuncs.com/upload/x/") {
				t.Errorf("传图 %s %v", r.URL.Path, r.Header)
			}
			put = strings.TrimPrefix(r.URL.Path, "/b1.oss-cn-shanghai.aliyuncs.com/")
			return putStatus, ""
		}
		h := r.Header
		if r.Method != "POST" || h.Get("x-acs-version") != "2022-03-02" || h.Get("x-acs-content-sha256") != sum(body) || !strings.HasPrefix(h.Get("Authorization"), "ACS3-HMAC-SHA256 Credential=LTAI,") {
			t.Errorf("%s %v", r.Method, h)
		}
		if h.Get("x-acs-action") == "DescribeUploadToken" {
			tokens++
			return 200, `{"Code":200,"Msg":"success","Data":{"AccessKeyId":"STS.1","AccessKeySecret":"s","SecurityToken":"tok","BucketName":"b1","FileNamePrefix":"upload/x/","Expiration":1702747257,"OssInternetEndPoint":"https://oss-cn-shanghai.aliyuncs.com"}}`
		}
		f, _ := url.ParseQuery(string(body))
		var p map[string]string
		if err := json.Unmarshal([]byte(f.Get("ServiceParameters")), &p); err != nil || f.Get("Service") != "postImageCheckByVL" || p["ossBucketName"] != "b1" || p["ossObjectName"] != put || put == "" {
			t.Errorf("参数 %v %v", f, err)
		}
		return status, out
	})
	c.Now = func() time.Time { return now }
	for _, x := range []struct {
		status int
		out    string
		want   Verdict
		why    string
	}{
		{200, `{"Code":200,"Data":{"RiskLevel":"none","Result":[{"Label":"nonLabel","Description":"未检测出风险","RiskLevel":"none"}]}}`, Verdict{}, ""},
		{200, `{"Code":200,"Data":{"RiskLevel":"high","Result":[{"Label":"pornographic_adultContent","Confidence":96.4,"RiskLevel":"high"},{"Label":"sexual_cleavage","Confidence":70,"RiskLevel":"medium"}]}}`,
			Verdict{Porn: Mark{Sure, 96}, Sexy: Mark{Maybe, 70}}, ""},
		{200, `{"Code":200,"Data":{"RiskLevel":"medium","Result":[{"Label":"pornographic_suggestive","Confidence":61}]}}`, Verdict{Porn: Mark{Maybe, 61}}, ""},
		{200, `{"Code":200,"Data":{"RiskLevel":"low","Result":[{"Label":"pornographic_cartoon","Confidence":41}]}}`, Verdict{}, ""},
		{200, `{"Code":200,"Data":{"RiskLevel":"high","Result":[{"Label":"violent_blood","Confidence":93},{"Label":"political_flag","Confidence":99}]}}`, Verdict{Violence: Mark{Sure, 93}}, ""},
		{200, `{"Code":200,"Data":{}}`, Verdict{}, WhyFormat},
		{200, `{"Code":408,"Msg":"no permission"}`, Verdict{}, WhyOff},
		{200, `{"Code":403,"Msg":"qps"}`, Verdict{}, WhyBusy},
		{200, `{"Code":407,"Msg":"format"}`, Verdict{}, WhyImage},
		{200, `{"Code":400,"Msg":"param"}`, Verdict{}, WhyRequest},
		{404, `{"Code":"InvalidAccessKeyId.NotFound","Message":"Specified access key is not found."}`, Verdict{}, WhyAuth},
		{400, `{"Code":"SignatureDoesNotMatch","Message":"m"}`, Verdict{}, WhyAuth},
		{403, `{"Code":"Forbidden.RAM","Message":"m"}`, Verdict{}, WhyAuth},
		{400, `{"Code":"Throttling.User","Message":"m"}`, Verdict{}, WhyBusy},
		{503, `<html>`, Verdict{}, WhyBusy},
	} {
		status, out = x.status, x.out
		v, err := c.Check(context.Background(), jpg)
		if v != x.want || why(err) != x.why {
			t.Errorf("%s：%+v %v", x.out, v, err)
		}
	}
	if tokens != 1 || puts != 15 {
		t.Errorf("凭证没过期该接着用：要了 %d 次，传了 %d 张", tokens, puts)
	}
	now = now.Add(time.Hour)
	out, status = `{"Code":200,"Data":{"RiskLevel":"none"}}`, 200
	if _, err := c.Check(context.Background(), jpg); err != nil || tokens != 2 {
		t.Errorf("凭证过期了该重新要：%d %v", tokens, err)
	}
	putStatus = 403
	if _, err := c.Check(context.Background(), jpg); why(err) != WhyBusy || c.ali.token != nil {
		t.Errorf("传不上去：%v", err)
	}
}

func TestNetwork(t *testing.T) {
	c, _ := New(Settings{Provider: OpenAI, Key: "k"}, "")
	srv := httptest.NewServer(http.NotFoundHandler())
	c.base = srv.URL
	srv.Close()
	_, err := c.Check(context.Background(), jpg)
	if why(err) != WhyNet || strings.Contains(err.Error(), "v1/moderations") {
		t.Errorf("连不上：%v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Check(ctx, jpg); !errors.Is(err, context.Canceled) {
		t.Errorf("取消：%v", err)
	}
}

// TestLive 拿真的服务看一张图，平时跳过：
//
//	PICSCAN_LIVE=tencent PICSCAN_ID=… PICSCAN_KEY=… PICSCAN_FILE=一张.jpg go test ./internal/picscan -run Live -v
func TestLive(t *testing.T) {
	p := os.Getenv("PICSCAN_LIVE")
	if p == "" {
		t.Skip("没有设 PICSCAN_LIVE")
	}
	data, err := os.ReadFile(os.Getenv("PICSCAN_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(Settings{Provider: p, ID: os.Getenv("PICSCAN_ID"), Key: os.Getenv("PICSCAN_KEY"), Region: os.Getenv("PICSCAN_REGION")}, "SunkenStar/test")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	v, err := c.Check(context.Background(), data)
	t.Logf("%+v %v（%s）", v, err, time.Since(start).Round(time.Millisecond))
	if err != nil {
		t.Fail()
	}
}
