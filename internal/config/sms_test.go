package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"sunkenstar/internal/sms"
)

func TestSMS(t *testing.T) {
	if c, err := load(t, nil); err != nil {
		t.Fatal(err)
	} else if got, err := c.SMS(); got != nil || err != nil {
		t.Fatalf("默认没有短信登录：%+v %v", got, err)
	}
	get := func(t *testing.T, env map[string]string) *sms.Config {
		t.Helper()
		c, err := load(t, env)
		if err != nil {
			t.Fatal(err)
		}
		got, err := c.SMS()
		if err != nil || got == nil {
			t.Fatalf("%+v %v", got, err)
		}
		return got
	}

	t.Run("阿里云短信认证", func(t *testing.T) {
		got := get(t, map[string]string{
			"SUNKENSTAR_SMS_PROVIDER": "aliyun", "SUNKENSTAR_SMS_KEY_ID": " id ", "SUNKENSTAR_SMS_KEY_SECRET": " secret\n", "SUNKENSTAR_SMS_SIGN": "【速通互联验证码】",
		})
		if got.KeyID != "id" || got.KeySecret != "secret" || got.Sign != "速通互联验证码" || got.Template != "100001" || !slices.Equal(got.Params, []string{"code", "min"}) {
			t.Errorf("%+v", got)
		}
	})
	t.Run("阿里云短信服务", func(t *testing.T) {
		got := get(t, map[string]string{
			"SUNKENSTAR_SMS_PROVIDER": "aliyun-sms", "SUNKENSTAR_SMS_KEY_ID": "id", "SUNKENSTAR_SMS_KEY_SECRET": "secret", "SUNKENSTAR_SMS_SIGN": "沉星", "SUNKENSTAR_SMS_TEMPLATE": "SMS_1",
		})
		if got.Template != "SMS_1" || !slices.Equal(got.Params, []string{"code"}) {
			t.Errorf("%+v", got)
		}
	})
	t.Run("腾讯云", func(t *testing.T) {
		got := get(t, map[string]string{
			"SUNKENSTAR_SMS_PROVIDER": "tencent", "SUNKENSTAR_SMS_KEY_ID": "id", "SUNKENSTAR_SMS_KEY_SECRET": "secret", "SUNKENSTAR_SMS_SIGN": "沉星",
			"SUNKENSTAR_SMS_TEMPLATE": "1234", "SUNKENSTAR_SMS_APP_ID": "1400000000", "SUNKENSTAR_SMS_PARAMS": "code",
		})
		if got.AppID != "1400000000" || !slices.Equal(got.Params, []string{"code"}) {
			t.Errorf("%+v", got)
		}
	})

	// 填错了启动时就说，缺的一次列全；提示里不带密钥。
	for name, c := range map[string]struct {
		env  map[string]string
		want []string
	}{
		"没写哪家":   {map[string]string{"SUNKENSTAR_SMS_KEY_SECRET": "s3cret"}, []string{"SUNKENSTAR_SMS_PROVIDER", "aliyun-sms"}},
		"不认识的":   {map[string]string{"SUNKENSTAR_SMS_PROVIDER": "twilio"}, []string{"twilio", "tencent"}},
		"阿里云缺的":  {map[string]string{"SUNKENSTAR_SMS_PROVIDER": "aliyun", "SUNKENSTAR_SMS_KEY_SECRET": "s3cret"}, []string{"SUNKENSTAR_SMS_KEY_ID", "SUNKENSTAR_SMS_SIGN"}},
		"普通短信缺的": {map[string]string{"SUNKENSTAR_SMS_PROVIDER": "aliyun-sms", "SUNKENSTAR_SMS_KEY_ID": "a", "SUNKENSTAR_SMS_KEY_SECRET": "s3cret", "SUNKENSTAR_SMS_SIGN": "【】"}, []string{"SUNKENSTAR_SMS_SIGN", "SUNKENSTAR_SMS_TEMPLATE"}},
		"腾讯云缺的":  {map[string]string{"SUNKENSTAR_SMS_PROVIDER": "tencent", "SUNKENSTAR_SMS_KEY_ID": "a", "SUNKENSTAR_SMS_KEY_SECRET": "s3cret", "SUNKENSTAR_SMS_SIGN": "沉星", "SUNKENSTAR_SMS_TEMPLATE": "1"}, []string{"SUNKENSTAR_SMS_APP_ID"}},
		"变量不对":   {map[string]string{"SUNKENSTAR_SMS_PROVIDER": "aliyun", "SUNKENSTAR_SMS_KEY_ID": "a", "SUNKENSTAR_SMS_KEY_SECRET": "s3cret", "SUNKENSTAR_SMS_SIGN": "沉星", "SUNKENSTAR_SMS_PARAMS": "min"}, []string{"SUNKENSTAR_SMS_PARAMS"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := load(t, c.env)
			if err == nil {
				t.Fatal("没有报错")
			}
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("%v 里没有 %s", err, w)
				}
			}
			if strings.Contains(err.Error(), "s3cret") {
				t.Errorf("报错里有密钥：%v", err)
			}
		})
	}
	if _, err := load(t, nil, "--sms-key-secret", "x"); err == nil {
		t.Error("命令行里不能写密钥")
	}

	t.Run("配置文件", func(t *testing.T) {
		dir := t.TempDir()
		body := "SUNKENSTAR_SMS_PROVIDER=aliyun\nSUNKENSTAR_SMS_KEY_ID=file-id\nSUNKENSTAR_SMS_KEY_SECRET=file-secret\nSUNKENSTAR_SMS_SIGN=沉星\n"
		if err := os.WriteFile(filepath.Join(dir, FileName), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := Load([]string{"--data-dir", dir})
		if err != nil {
			t.Fatal(err)
		}
		got, err := c.SMS()
		if err != nil || got.KeyID != "file-id" || got.KeySecret != "file-secret" || got.Sign != "沉星" || c.Source("SUNKENSTAR_SMS_KEY_SECRET") != FromFile {
			t.Errorf("从配置文件读：%v", err)
		}
	})
}
