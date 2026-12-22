package upload

import (
	"bytes"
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
