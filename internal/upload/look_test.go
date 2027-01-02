package upload

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"strings"
	"testing"
)

// 两张动图 WebP：红、绿、蓝三帧；一帧红的上面盖一帧半透明的蓝。
const (
	webpRGB   = "UklGRlQBAABXRUJQVlA4WAoAAAACAAAAJwAAHQAAQU5JTQYAAAAAAAAAAABBTk1GYgAAAAAAAAAAACcAAB0AAGQAAAJWUDggSgAAANADAJ0BKigAHgA+bTaXSKQjIiElaACADYlnAND6gH4AArRcgxcMAAD+8JtD/+QXLC65Gv/8gP+QH/ID/+QH/5a0L0/y0YcUAAAAQU5NRl4AAAAAAAAAAAAnAAAdAABkAAAAVlA4IEYAAACUAwCdASooAB4APm0ukUiCVgAA2JZwDLWoB+AH4AAsWtm4puQAAP7lhz/+1oDg1X+Z///ffCiO3X+hL9lKWkf+y6StDwAAQU5NRlgAAAAAAAAAAAAnAAAdAABkAAAAVlA4IEAAAAD0AgCdASooAB4APm0ukUiCVgAA2JZwB2AATE+hbBkiAAD++R3b//5Af/5Af/5Af/yA//4hd7Ic//IZaf8hgAAA"
	webpAlpha = "UklGRgIBAABXRUJQVlA4WAoAAAASAAAAJwAAHQAAQU5JTQYAAAAAAAAAAABBTk1GYAAAAAAAAAAAACcAAB0AAGQAAAJWUDggSAAAAHADAJ0BKigAHgA+0WatUSglpCKlaAEAGglnAMqmgAAsvyCwAAD+6zb/6E2Paiv/9CT/4mz/ibPhFf4CQXYP6BILY8ancwAAAEFOTUZuAAAAAAAAAAAAJwAAHQAAZAAAAkFMUEgKAAAAAQdQwIgIRET/A1ZQOCBEAAAAMAMAnQEqKAAeAD7RZq1RKCWkIqVoAQAaCWcAyngPT0U2AAD+8JtD/9CT//ibP/6TZ8IrjCaSdH+s8mT/WeVneNsAAAA="
)

func look(t *testing.T, data []byte) (*Look, image.Image) {
	t.Helper()
	l, err := LookAt(data)
	if err != nil {
		t.Fatal(err)
	}
	m, err := jpeg.Decode(bytes.NewReader(l.Sheet))
	if err != nil {
		t.Fatal(err)
	}
	if b := m.Bounds(); max(b.Dx(), b.Dy()) > sheetSide || min(b.Dx(), b.Dy()) < 64 {
		t.Errorf("送出去的图 %v", b)
	}
	if !strings.HasPrefix(l.Blur, "data:image/jpeg;base64,") || len(l.Blur) > 1500 {
		t.Errorf("模糊的小图 %d", len(l.Blur))
	}
	return l, m
}

// colors 看图里有没有这几种颜色的一大块。
func has(m image.Image, want color.RGBA) bool {
	n, b := 0, m.Bounds()
	d := func(a uint32, b uint8) int { return max(int(a>>8)-int(b), int(b)-int(a>>8)) }
	for y := b.Min.Y; y < b.Max.Y; y += 4 {
		for x := b.Min.X; x < b.Max.X; x += 4 {
			r, g, bl, _ := m.At(x, y).RGBA()
			if d(r, want.R) < 40 && d(g, want.G) < 40 && d(bl, want.B) < 40 {
				n++
			}
		}
	}
	return n > 20
}

func fill(r image.Rectangle, c color.Color) *image.RGBA {
	m := image.NewRGBA(r)
	draw.Draw(m, r, image.NewUniform(c), image.Point{}, draw.Src)
	return m
}

var red, green, blue = color.RGBA{255, 0, 0, 255}, color.RGBA{0, 255, 0, 255}, color.RGBA{0, 0, 255, 255}

func TestLookPlain(t *testing.T) {
	l, m := look(t, encJPEG(t, fill(image.Rect(0, 0, 3000, 2000), red)))
	if l.Width != 3000 || l.Height != 2000 || m.Bounds().Dx() != sheetSide || !has(m, red) {
		t.Errorf("%d×%d %v", l.Width, l.Height, m.Bounds())
	}
	look(t, encJPEG(t, fill(image.Rect(0, 0, 9, 7), red)))    // 太小的放大
	look(t, encJPEG(t, fill(image.Rect(0, 0, 2000, 3), red))) // 一条线
	if _, err := LookAt([]byte("不是图")); err == nil {
		t.Error("不是图片")
	}
}

// 长截图最底下的也看得清。
func TestLookTall(t *testing.T) {
	m := fill(image.Rect(0, 0, 400, 9000), color.White)
	draw.Draw(m, image.Rect(0, 8800, 400, 9000), image.NewUniform(blue), image.Point{}, draw.Src)
	l, got := look(t, encJPEG(t, m))
	if b := got.Bounds(); l.Height != 9000 || float64(b.Dy())/float64(b.Dx()) > 2 || !has(got, blue) {
		t.Errorf("长图排成了 %v", got.Bounds())
	}
	wide := fill(image.Rect(0, 0, 6000, 300), color.White)
	draw.Draw(wide, image.Rect(5800, 0, 6000, 300), image.NewUniform(blue), image.Point{}, draw.Src)
	if _, got = look(t, encJPEG(t, wide)); !has(got, blue) {
		t.Errorf("宽图排成了 %v", got.Bounds())
	}
}

func gifOf(t *testing.T, frames ...*image.Paletted) []byte {
	t.Helper()
	g := &gif.GIF{}
	for _, f := range frames {
		g.Image, g.Delay = append(g.Image, f), append(g.Delay, 10)
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, g); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// 动图：第一帧没事、后面才有的也看得到；只画了一小块的帧叠在前面的上面。
func TestLookGIF(t *testing.T) {
	pal := color.Palette{color.White, red, green, blue, color.Transparent}
	one := func(r image.Rectangle, c color.Color) *image.Paletted {
		m := image.NewPaletted(r, pal)
		draw.Draw(m, r, image.NewUniform(c), image.Point{}, draw.Src)
		return m
	}
	full := image.Rect(0, 0, 200, 160)
	frames := []*image.Paletted{one(full, color.White), one(image.Rect(20, 20, 120, 120), green)}
	for range 7 {
		frames = append(frames, one(image.Rect(150, 130, 160, 140), red))
	}
	frames = append(frames, one(image.Rect(100, 0, 200, 160), blue))
	l, m := look(t, gifOf(t, frames...))
	if l.Width != 200 || l.Height != 160 || !has(m, color.RGBA{255, 255, 255, 255}) || !has(m, green) || !has(m, blue) {
		t.Errorf("动图 %d×%d %v", l.Width, l.Height, m.Bounds())
	}
	if _, m = look(t, gifOf(t, one(full, red))); !has(m, red) {
		t.Error("只有一帧的 GIF")
	}
	b := gifOf(t, frames...)
	look(t, b[:len(b)*2/3]) // 断掉的，前面几帧还在
}

func TestLookWebP(t *testing.T) {
	raw := func(s string) []byte {
		b, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	l, m := look(t, raw(webpRGB))
	if l.Width != 40 || l.Height != 30 || !has(m, red) || !has(m, green) || !has(m, blue) {
		t.Errorf("三帧 %d×%d %v", l.Width, l.Height, m.Bounds())
	}
	if _, m = look(t, raw(webpAlpha)); !has(m, red) || !has(m, color.RGBA{127, 0, 128, 255}) {
		t.Error("半透明的那帧")
	}
}

// 几万帧的图不能把内存吃光、也不能算半天。
func TestLookManyFrames(t *testing.T) {
	pal := color.Palette{color.White, red}
	b := gifOf(t, image.NewPaletted(image.Rect(0, 0, 64, 64), pal), image.NewPaletted(image.Rect(0, 0, 1, 1), pal))
	parts := gifStills(b)
	if len(parts) != 2 {
		t.Fatalf("拆出 %d 帧", len(parts))
	}
	big := append([]byte{}, b[:len(b)-1]...)
	for range 100_000 {
		big = append(big, parts[1].raw...)
	}
	if n := len(gifStills(append(big, 0x3B))); n != animFrames {
		t.Errorf("数了 %d 帧", n)
	}
	look(t, append(big, 0x3B))
}
