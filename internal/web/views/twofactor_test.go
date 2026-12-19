package views

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"rsc.io/qr"

	"sunkenstar/internal/i18n"
)

func TestDeviceName(t *testing.T) {
	zh, en := i18n.WithLang(context.Background(), "zh-CN"), i18n.WithLang(context.Background(), "en")
	for _, c := range []struct {
		ua, zh, en string
		phone      bool
	}{
		{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36 Edg/143.0.0.0", "Edge · Windows", "Edge · Windows", false},
		{"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/19.0 Safari/605.1.15", "Safari · macOS", "Safari · macOS", false},
		{"Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0", "Firefox · Linux", "Firefox · Linux", false},
		{"Mozilla/5.0 (X11; CrOS x86_64 14541.0.0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36", "Chrome · ChromeOS", "Chrome · ChromeOS", false},
		{"Mozilla/5.0 (iPhone; CPU iPhone OS 19_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/143.0 Mobile/15E148 Safari/604.1", "Chrome · iPhone", "Chrome · iPhone", true},
		{"Mozilla/5.0 (Linux; Android 16; Pixel 10) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Mobile Safari/537.36", "Chrome · Android", "Chrome · Android", true},
		{"Mozilla/5.0 (Linux; Android 15; V2405A) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Chrome/130.0.0.0 Mobile Safari/537.36 MicroMessenger/8.0.60 NetType/WIFI", "微信 · Android", "WeChat · Android", true},
		{"Mozilla/5.0 (Linux; U; Android 14; zh-cn) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Chrome/123.0 MQQBrowser/15.0 Mobile Safari/537.36", "QQ 浏览器 · Android", "QQ Browser · Android", true},
		{"Mozilla/5.0 (Phone; OpenHarmony 5.0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/132.0.0.0 Safari/537.36 ArkWeb/6.0 Mobile", "Chrome · HarmonyOS", "Chrome · HarmonyOS", true},
		{"curl/8.5.0", "curl", "curl", false},
		{"", "未知设备", "Unknown device", false},
		{"<script>", "未知设备", "Unknown device", false},
	} {
		if got := deviceName(zh, c.ua); got != c.zh {
			t.Errorf("%q：%q，应为 %q", c.ua, got, c.zh)
		}
		if got := deviceName(en, c.ua); got != c.en {
			t.Errorf("英文 %q：%q，应为 %q", c.ua, got, c.en)
		}
		if isPhone(c.ua) != c.phone {
			t.Errorf("%q：是不是手机认错了", c.ua)
		}
	}
	// 名字里有中文的，繁体页面上写繁体
	if got := deviceName(i18n.WithLang(context.Background(), "zh-TW"), "Mozilla/5.0 (Linux; U; Android 14; zh-cn) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Chrome/123.0 MQQBrowser/15.0 Mobile Safari/537.36"); got != "QQ 瀏覽器 · Android" {
		t.Errorf("繁体：%q", got)
	}
	for zh := range browsersEN {
		if !strings.ContainsFunc(zh, func(r rune) bool { return r > 0x2e80 }) {
			t.Errorf("%q 不用翻译", zh)
		}
	}
}

// 把画出来的路径还原成黑白格，和二维码库给的逐格对一遍。
func TestQRPath(t *testing.T) {
	text := "otpauth://totp/%E6%B2%89%E6%98%9F:%E5%B0%8F%E7%8B%97%E5%AD%90?secret=ABCDEFGHIJKLMNOPQRSTUVWXYZ234567&issuer=%E6%B2%89%E6%98%9F&algorithm=SHA1&digits=6&period=30"
	path, box, err := qrPath(text)
	if err != nil {
		t.Fatal(err)
	}
	c, err := qr.Encode(text, qr.M)
	if err != nil {
		t.Fatal(err)
	}
	if want := "-4 -4 " + itoa(c.Size+8) + " " + itoa(c.Size+8); box != want {
		t.Errorf("viewBox %q，应为 %q（四周留 4 格白）", box, want)
	}
	black := map[[2]int]bool{}
	for _, seg := range strings.Split(strings.TrimSuffix(path, "z"), "z") {
		var x, y, w, back int
		if n, err := fmt.Sscanf(seg, "M%d %dh%dv1h-%d", &x, &y, &w, &back); n != 4 || err != nil || w != back {
			t.Fatalf("%q：%v", seg, err)
		}
		for i := range w {
			black[[2]int{x + i, y}] = true
		}
	}
	for y := range c.Size {
		for x := range c.Size {
			if black[[2]int{x, y}] != c.Black(x, y) {
				t.Fatalf("(%d,%d) 画错了", x, y)
			}
		}
	}
}
