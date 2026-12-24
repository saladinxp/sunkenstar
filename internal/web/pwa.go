package web

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"strconv"
	"strings"
	"sync"

	xdraw "golang.org/x/image/draw"

	"sunkenstar/internal/i18n"
	"sunkenstar/internal/theme"
)

// ---- 装到桌面 ----
//
// 手机、电脑的浏览器能把网站装成桌面上的一个图标，点开没有地址栏。要的是一份说明（manifest.webmanifest：叫什么名字、
// 用什么图标、从哪一页打开）和 PNG 图标；推送和没网时的提示要一个 sw.js。
//
// 说明和 sw.js 里的地址都写成相对的，装在子路径下也不用改。

// appMask 是站标的三块形状，512×512：红是五角星，绿是海，蓝是浪花。颜色跟着站点配色现上。
//
//go:embed appicon.png
var appMask []byte

// swJS 见 sw.js 开头的说明。
//
//go:embed sw.js
var swJS string

// appIcons 是能要的几种图标：文件名 → 边长和画法。
var appIcons = map[string]struct {
	side int
	kind int
}{
	"app-192.png": {192, iconRound}, "app-512.png": {512, iconRound},
	"app-full-192.png": {192, iconFull}, "app-full-512.png": {512, iconFull}, // 安卓自己裁成圆的、方的
	"app-touch.png": {180, iconFull}, // 苹果
	"app-badge.png": {96, iconStar},  // 安卓状态栏上的小图标，只看透明度
}

const (
	iconRound = iota // 圆的，四角透明，和标签上的一样
	iconFull         // 铺满的方块
	iconStar         // 只有白色的五角星
)

type appIconSet struct {
	color theme.Light
	mu    sync.Mutex
	files map[string][]byte
}

// appIconURL 是一张图标的地址，带着跟颜色变的版本号。
func (s *Server) appIconURL(ctx context.Context, file string) string {
	return "/site/" + file + "?v=" + cssVersion(s.siteIcon(ctx).svg)
}

// appIcon 是通知上显示的图标：传过网站图标的用传的。
func (s *Server) appIcon(ctx context.Context) string {
	if i := s.look(ctx).Icon; i != "" {
		return i
	}
	return s.appIconURL(ctx, "app-192.png")
}

// appIconFile 是 GET /site/app-….png。
func (s *Server) appIconFile(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	want, ok := appIcons[name]
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	light := s.light(ctx)
	set := s.appNow.Load()
	if set == nil || set.color != light {
		set = &appIconSet{color: light, files: map[string][]byte{}}
		s.appNow.Store(set)
	}
	set.mu.Lock()
	b, err := set.files[name], error(nil)
	if b == nil {
		if b, err = drawAppIcon(light, want.side, want.kind); err == nil {
			set.files[name] = b
		}
	}
	set.mu.Unlock()
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	sendText(w, "image/png", string(b), r.URL.Query().Get("v") == cssVersion(s.siteIcon(ctx).svg))
}

func hexColor(v string) (c [3]float64) {
	n, _ := strconv.ParseUint(strings.TrimPrefix(v, "#"), 16, 32)
	return [3]float64{float64(n >> 16 & 255), float64(n >> 8 & 255), float64(n & 255)}
}

func drawAppIcon(l theme.Light, side, kind int) ([]byte, error) {
	src, err := png.Decode(bytes.NewReader(appMask))
	if err != nil {
		return nil, err
	}
	n := src.Bounds().Dx()
	mask := image.NewRGBA(src.Bounds())
	xdraw.Copy(mask, image.Point{}, src, src.Bounds(), xdraw.Src, nil)
	accent, sea, ink := hexColor(l.Accent), hexColor(l.Sea), hexColor(l.OnAccent)
	out := image.NewNRGBA(mask.Bounds())
	mid := float64(n) / 2
	rad := mid * 15.5 / 16 // 和 favicon.svg 里的圆一样大
	for y := range n {
		for x := range n {
			m := mask.RGBAAt(x, y)
			star, wet, wave := float64(m.R)/255, float64(m.G)/255, float64(m.B)/255*.75
			if kind == iconStar {
				out.SetNRGBA(x, y, color.NRGBA{255, 255, 255, m.R})
				continue
			}
			alpha := 1.0
			if kind == iconRound {
				dx, dy := float64(x)+.5-mid, float64(y)+.5-mid
				if d2 := dx*dx + dy*dy; d2 > (rad-1)*(rad-1) {
					alpha = min(max((rad*rad-d2)/(2*rad)+.5, 0), 1)
				}
			}
			var c [3]uint8
			for i := range 3 {
				v := accent[i] + (ink[i]-accent[i])*star
				v += (sea[i] - v) * wet
				v += (ink[i] - v) * wave
				c[i] = uint8(v + .5)
			}
			out.SetNRGBA(x, y, color.NRGBA{c[0], c[1], c[2], uint8(alpha*255 + .5)})
		}
	}
	res := image.Image(out)
	if side != n || kind == iconStar {
		from := out.Bounds()
		if kind == iconStar {
			from = image.Rect(88, 78, 412, 402) // 只要星星那一块，放大到满
		}
		small := image.NewNRGBA(image.Rect(0, 0, side, side))
		xdraw.CatmullRom.Scale(small, small.Bounds(), out, from, xdraw.Src, nil)
		res = small
	}
	var b bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	err = enc.Encode(&b, res)
	return b.Bytes(), err
}

// manifest 是 GET /manifest.webmanifest。
func (s *Server) manifest(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	type icon struct {
		Src     string `json:"src"`
		Sizes   string `json:"sizes"`
		Type    string `json:"type,omitempty"`
		Purpose string `json:"purpose,omitempty"`
	}
	rel := func(u string) string { return strings.TrimPrefix(u, "/") } // 相对这份说明的地址
	icons := []icon{}
	if i := s.look(ctx).Icon; i != "" {
		icons = append(icons, icon{Src: rel(i), Sizes: "any"})
	} else {
		for _, x := range []struct{ file, purpose string }{{"app-192.png", "any"}, {"app-512.png", "any"}, {"app-full-192.png", "maskable"}, {"app-full-512.png", "maskable"}} {
			n := strconv.Itoa(appIcons[x.file].side)
			icons = append(icons, icon{Src: rel(s.appIconURL(ctx, x.file)), Sizes: n + "x" + n, Type: "image/png", Purpose: x.purpose})
		}
	}
	name := s.siteName(r)
	light := s.light(ctx)
	b, err := json.Marshal(map[string]any{
		"id": "./", "name": name, "short_name": clip(name, 12), "description": s.site().Desc, "lang": i18n.Lang(ctx),
		"start_url": "./", "scope": "./", "display": "standalone",
		"theme_color": light.Card, "background_color": light.Bg, "icons": icons,
		"shortcuts": []map[string]any{
			{"name": i18n.T(ctx, "nav.new"), "url": "new"},
			{"name": i18n.T(ctx, "notif.heading"), "url": "notifications"},
		},
	})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	sendText(w, "application/manifest+json", string(b), false)
}

// swFile 是 GET /sw.js?lang=。浏览器隔一阵自己来取新的，那时不一定带着语言，所以写在地址里。
func (s *Server) swFile(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if l := r.URL.Query().Get("lang"); i18n.Valid(l) {
		ctx = i18n.WithLang(ctx, l)
		r = r.WithContext(ctx)
	}
	light := s.light(ctx)
	b, err := json.Marshal(map[string]string{
		"name": s.siteName(r), "lang": i18n.Lang(ctx), "badge": s.appIconURL(ctx, "app-badge.png"),
		"title": i18n.T(ctx, "pwa.offline"), "text": i18n.T(ctx, "pwa.offline_text"), "again": i18n.T(ctx, "pwa.again"),
		"bg": light.Bg, "ink": light.Ink, "ink2": light.Ink2, "accent": light.Accent, "on": light.OnAccent,
	})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	sendText(w, "text/javascript; charset=utf-8", strings.Replace(swJS, "/*T*/{}", string(b), 1), false)
}
