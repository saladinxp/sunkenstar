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
)

// thumbQuality 是缩略图的 JPEG 质量：列表里的小图看不出 80 和 85 的差别，文件小两成。
const thumbQuality = 80

// Thumb 把一张图片缩到 maxW×maxH 以内（保持比例，不放大），重新编码成 JPEG。
// 用来存视频封面这种从别的网站拿来的图片：不管原来是什么格式、带了什么元数据，存下来的都是干净的 JPEG。
// 透明的地方铺上深色底（和播放器占位一样的颜色）；动图只取第一帧。
func Thumb(data []byte, maxW, maxH int) (*Image, error) {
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
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.RGBA{12, 14, 19, 255}), image.Point{}, draw.Src)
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
