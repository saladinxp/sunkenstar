package views

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"rsc.io/qr"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/i18n"
)

// TwoFactorLoginData 是登录第二步（填验证码）的页面。
type TwoFactorLoginData struct {
	User        *ent.User // 过了第一步的人
	Note        string    // 先说的一句话（i18n 键）
	Errors      map[string]string
	UseRecovery bool // 刚才填的是恢复码：出错时让那一栏展开着
}

// TwoFactorSetupData 是打开两步验证时扫二维码的页面。
type TwoFactorSetupData struct {
	Key    string // 对应服务器内存里那个还没存的密钥
	Secret string
	URI    string // otpauth:// 地址，二维码里就是它
	Errors map[string]string
}

// groupSecret 把密钥四个字一组隔开，手动输入时好对。
func groupSecret(v string) string {
	var sb strings.Builder
	for i, r := range v {
		if i > 0 && i%4 == 0 {
			sb.WriteByte(' ')
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

// qrQuiet 是二维码四周留白的格数，少于 4 格有的手机扫不出来。
const qrQuiet = 4

// qrPath 把 text 画成二维码：SVG 的 path（一行里连着的黑格画成一条）和 viewBox。
// 直接写在页面里，不用另外的图片请求，也不经过任何别人的服务。
func qrPath(text string) (path, viewBox string, err error) {
	c, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", "", err
	}
	var sb strings.Builder
	for y := range c.Size {
		for x := 0; x < c.Size; x++ {
			if !c.Black(x, y) {
				continue
			}
			w := 1
			for x+w < c.Size && c.Black(x+w, y) {
				w++
			}
			sb.WriteString("M" + strconv.Itoa(x) + " " + strconv.Itoa(y) + "h" + strconv.Itoa(w) + "v1h-" + strconv.Itoa(w) + "z")
			x += w
		}
	}
	n := strconv.Itoa(c.Size + 2*qrQuiet)
	return sb.String(), "-" + strconv.Itoa(qrQuiet) + " -" + strconv.Itoa(qrQuiet) + " " + n + " " + n, nil
}

// recoveryText 是复制、下载恢复码时的文字。
func recoveryText(ctx context.Context, p Page, codes []string) string {
	return i18n.T(ctx, "2fa.file_head", p.SiteName, p.User.Username) + "\n\n" + strings.Join(codes, "\n") + "\n"
}

// deviceName 从浏览器标识里认出浏览器和系统，比如"Chrome · Windows"。认不出来的显示"未知设备"。
func deviceName(ctx context.Context, ua string) string {
	b, o := matchUA(ua, browsers), matchUA(ua, systems)
	if en := browsersEN[b]; en != "" && !i18n.Chinese(ctx) {
		b = en
	}
	b = i18n.Text(ctx, b)
	switch {
	case b != "" && o != "":
		return b + " · " + o
	case b+o != "":
		return b + o
	}
	return i18n.T(ctx, "device.unknown")
}

// uaName 是浏览器标识里的一段字和它的名字。
type uaName struct{ token, name string }

// 先后有讲究：很多浏览器的标识里都带着 Chrome 和 Safari，自己的名字要先认。
var browsers = []uaName{
	{"MicroMessenger/", "微信"}, {"QQ/", "QQ"},
	{"EdgA/", "Edge"}, {"EdgiOS/", "Edge"}, {"Edg/", "Edge"},
	{"OPR/", "Opera"}, {"OPT/", "Opera"}, {"Vivaldi/", "Vivaldi"}, {"YaBrowser/", "Yandex"},
	{"SamsungBrowser/", "Samsung Internet"}, {"MiuiBrowser/", "小米浏览器"}, {"HuaweiBrowser/", "华为浏览器"},
	{"VivoBrowser/", "vivo 浏览器"}, {"HeyTapBrowser/", "OPPO 浏览器"},
	{"MQQBrowser/", "QQ 浏览器"}, {"QQBrowser/", "QQ 浏览器"}, {"Quark/", "夸克"}, {"UCBrowser/", "UC 浏览器"},
	{"DuckDuckGo/", "DuckDuckGo"}, {"FxiOS/", "Firefox"}, {"Firefox/", "Firefox"},
	{"CriOS/", "Chrome"}, {"Chromium/", "Chromium"}, {"Chrome/", "Chrome"}, {"Safari/", "Safari"},
	{"curl/", "curl"},
}

var systems = []uaName{
	{"iPhone", "iPhone"}, {"iPad", "iPad"},
	{"OpenHarmony", "HarmonyOS"}, {"HarmonyOS", "HarmonyOS"}, {"Android", "Android"},
	{"Windows", "Windows"}, {"CrOS", "ChromeOS"}, {"Macintosh", "macOS"}, {"Linux", "Linux"},
}

func matchUA(ua string, names []uaName) string {
	for _, n := range names {
		if strings.Contains(ua, n.token) {
			return n.name
		}
	}
	return ""
}

// browsersEN 是中文名字的浏览器在英文界面上叫什么。
var browsersEN = map[string]string{
	"微信": "WeChat", "小米浏览器": "Mi Browser", "华为浏览器": "Huawei Browser", "vivo 浏览器": "vivo Browser",
	"OPPO 浏览器": "OPPO Browser", "QQ 浏览器": "QQ Browser", "夸克": "Quark", "UC 浏览器": "UC Browser",
}

// isPhone 表示是手机或平板（登录设备前面的小图用手机还是电脑）。
func isPhone(ua string) bool {
	switch matchUA(ua, systems) {
	case "iPhone", "iPad", "Android", "HarmonyOS":
		return true
	}
	return false
}

// codeErr 是登录第二步里验证码（recovery 为 false）或者恢复码那一栏的错误。
func codeErr(ctx context.Context, d TwoFactorLoginData, recovery bool) string {
	if d.UseRecovery != recovery {
		return ""
	}
	return errText(ctx, d.Errors, "code")
}

// codeErr 是设置页里 form 那个小表单的验证码错误。
func (d SettingsData) codeErr(ctx context.Context, form string) string {
	if d.TwoFactorForm != form {
		return ""
	}
	return d.secErr(ctx, "twofactor", "code")
}

// ports 把登录着的设备分成两份：画成舷窗的（最多三台，正在用的这台在最前面）和剩下的。
func (d SettingsData) ports() (top, more []*ent.Session) {
	all := make([]*ent.Session, 0, len(d.Devices))
	for _, x := range d.Devices {
		if x.ID == d.Device {
			all = append([]*ent.Session{x}, all...)
		} else {
			all = append(all, x)
		}
	}
	n := min(len(all), 3)
	return all[:n], all[n:]
}

// mineSpikes 是水雷（bubbles.templ）四周的十根刺。
func mineSpikes(x, y, r float64) string {
	var b strings.Builder
	for i := range 10 {
		s, c := math.Sincos(float64(i)/5*math.Pi + .3)
		fmt.Fprintf(&b, "M%.1f %.1fL%.1f %.1f", x+c*r*.86, y+s*r*.86, x+c*r*1.34, y+s*r*1.34)
	}
	return b.String()
}
