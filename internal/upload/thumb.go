package upload

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/webp"

	"sunkenstar/internal/say"
)

// thumbQuality 是缩略图的 JPEG 质量：列表里的小图看不出 80 和 85 的差别，文件小两成。
const thumbQuality = 80

// 透明的图片底下铺的颜色：视频封面铺播放器占位的深色；帖子里的图铺浅色，透明底的多半是深色的线稿、图标。
var (
	coverBack = color.RGBA{12, 14, 19, 255}
	thumbBack = color.RGBA{240, 242, 246, 255}
)

// Thumb 把一张图片缩到 maxW×maxH 以内（保持比例，不放大），重新编码成 JPEG。
// 用来存视频封面这种从别的网站拿来的图片：不管原来是什么格式、带了什么元数据，存下来的都是干净的 JPEG。
// 透明的地方铺上深色底（和播放器占位一样的颜色）；动图只取第一帧。
func Thumb(data []byte, maxW, maxH int) (out *Image, err error) {
	defer broken(&err)
	src, _, err := decode(data)
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	scale := math.Min(1, math.Min(float64(maxW)/float64(sw), float64(maxH)/float64(sh)))
	tw := max(1, int(math.Round(float64(sw)*scale)))
	th := max(1, int(math.Round(float64(sh)*scale)))
	dst := image.NewRGBA(image.Rect(0, 0, tw, th))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(coverBack), image.Point{}, draw.Src)
	if scale == 1 {
		draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Over)
	} else {
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: thumbQuality}); err != nil {
		return nil, err
	}
	return &Image{Data: buf.Bytes(), Format: "jpeg", Width: tw, Height: th}, nil
}

// decode 判断格式、看过尺寸再解码（太大的不解码），返回图和格式。动图只有第一帧。
func decode(data []byte) (image.Image, string, error) {
	format := sniff(data)
	var decodeConfig func(io.Reader) (image.Config, error)
	var decode func(io.Reader) (image.Image, error)
	switch format {
	case "jpeg":
		decodeConfig, decode = jpeg.DecodeConfig, jpeg.Decode
	case "png":
		decodeConfig, decode = png.DecodeConfig, png.Decode
	case "gif":
		decodeConfig, decode = gif.DecodeConfig, gif.Decode
	case "webp":
		decodeConfig, decode = webp.DecodeConfig, webp.Decode
	default:
		return nil, "", ErrFormat
	}
	cfg, err := decodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, "", ErrBroken
	}
	if cfg.Width > maxDim || cfg.Height > maxDim || cfg.Width*cfg.Height > MaxPixels {
		return nil, "", ErrPixels
	}
	src, err := decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", ErrBroken
	}
	return src, format, nil
}

// minThumbSide 是能做列表缩略图的图片短边至少多少像素：再小的多半是表情、分隔线，放大了是糊的。
const minThumbSide = 120

// ErrSmall 表示图片太小，不适合做列表里的缩略图。
var ErrSmall = say.New("图片太小")

// CropThumb 从图片里裁出 w:h 的一块，缩到 w×h 以内（不放大），重新编码成 JPEG，列表里的缩略图用。
// 横图裁中间；竖图取靠上的一块：人像的脸、长截图的开头都在上面。动图只取第一帧。
func CropThumb(data []byte, w, h int) (out *Image, err error) {
	defer broken(&err)
	src, _, err := decode(data)
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if min(sw, sh) < minThumbSide {
		return nil, ErrSmall
	}
	cw, ch := sw, sw*h/w
	if ch > sh {
		cw, ch = sh*w/h, sh
	}
	cw, ch = max(1, cw), max(1, ch)
	x, y := b.Min.X+(sw-cw)/2, b.Min.Y+(sh-ch)/4
	tw, th := min(w, cw), min(h, ch)
	dst := image.NewRGBA(image.Rect(0, 0, tw, th))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(thumbBack), image.Point{}, draw.Src)
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, image.Rect(x, y, x+cw, y+ch), draw.Over, nil)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: thumbQuality}); err != nil {
		return nil, err
	}
	return &Image{Data: buf.Bytes(), Format: "jpeg", Width: tw, Height: th}, nil
}

// 星图收什么样的图：短边至少这么多像素，再小的多半是表情包；太长的多半是长截图，太宽的是横幅，缩小了都看不清。
const (
	minTileSide = 240
	maxTileTall = 4.0 // 高最多是宽的几倍
	maxTileWide = 3.0 // 宽最多是高的几倍
	tileQuality = 74  // 一页几十张，比单张的缩略图再省一点
	cutTileTall = 1.7 // 高超过宽的这么多倍时只留上面一段，免得一张手机截图占掉一整屏
)

// ErrShape 表示图片太长或者太宽，不适合放进星图。
var ErrShape = say.New("图片太长或者太宽")

// Tile 是星图里的一张小图。
type Tile struct {
	*Image
	Big    *Image // 大一号的，拼图时放在大格子里；原图没比小图大多少时没有
	Tone   string // 平均颜色，#rrggbb
	Moving bool   // 原图是动图
}

// FitTile 把图片缩成 w 像素宽和 big 像素宽两份（不放大，保持比例），重新编码成 JPEG，星图用。动图只取第一帧。
func FitTile(data []byte, w, big int) (out *Tile, err error) {
	defer broken(&err)
	src, format, err := decode(data)
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if min(sw, sh) < minTileSide {
		return nil, ErrSmall
	}
	if float64(sh) > float64(sw)*maxTileTall || float64(sw) > float64(sh)*maxTileWide {
		return nil, ErrShape
	}
	sh = min(sh, int(float64(sw)*cutTileTall))
	from := image.Rect(b.Min.X, b.Min.Y, b.Min.X+sw, b.Min.Y+sh)
	var icc [][]byte
	if format == "jpeg" { // 手机照片带着自己的颜色配置，丢了颜色会变淡
		if segs, _, err := parseJPEG(data); err == nil {
			icc = rgbICC(segs)
		}
	}
	fit := func(w int) (*Image, *image.RGBA, error) {
		tw := min(w, sw)
		th := max(1, int(math.Round(float64(sh)*float64(tw)/float64(sw))))
		dst := image.NewRGBA(image.Rect(0, 0, tw, th))
		draw.Draw(dst, dst.Bounds(), image.NewUniform(thumbBack), image.Point{}, draw.Src)
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, from, draw.Over, nil)
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: tileQuality}); err != nil {
			return nil, nil, err
		}
		return &Image{Data: withICC(buf.Bytes(), icc), Format: "jpeg", Width: tw, Height: th}, dst, nil
	}
	small, dst, err := fit(w)
	if err != nil {
		return nil, err
	}
	out = &Tile{
		Image:  small,
		Tone:   tone(dst),
		Moving: format == "gif" && frames(data) > 1 || format == "webp" && bytes.Contains(data[:min(len(data), 64)], []byte("ANIM")),
	}
	if min(sw, big) > w*5/4 {
		if out.Big, _, err = fit(big); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// tone 是整张图的平均颜色。
func tone(m *image.RGBA) string {
	var r, g, b, n int
	for y := m.Rect.Min.Y; y < m.Rect.Max.Y; y += 4 {
		for x := m.Rect.Min.X; x < m.Rect.Max.X; x += 4 {
			i := m.PixOffset(x, y)
			r, g, b, n = r+int(m.Pix[i]), g+int(m.Pix[i+1]), b+int(m.Pix[i+2]), n+1
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("#%02x%02x%02x", r/n, g/n, b/n)
}

// frames 数 GIF 有几帧，数到 2 就停。不解码，只按块往后跳。
func frames(b []byte) int {
	if len(b) < 13 {
		return 0
	}
	table := func(flags byte) int {
		if flags&0x80 == 0 {
			return 0
		}
		return 3 << (flags&7 + 1)
	}
	n := 0
	blocks := func(i int) int { // 跳过一串数据块
		for i < len(b) && b[i] != 0 {
			i += int(b[i]) + 1
		}
		return i + 1
	}
	for i := 13 + table(b[10]); i < len(b) && n < 2; {
		switch b[i] {
		case 0x21: // 扩展
			i = blocks(i + 2)
		case 0x2C: // 一帧
			if i+10 > len(b) {
				return n
			}
			n++
			i = blocks(i + 10 + table(b[i+9]) + 1)
		default:
			return n
		}
	}
	return n
}
