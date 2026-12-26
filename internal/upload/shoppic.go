package upload

import (
	"bytes"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"

	xdraw "golang.org/x/image/draw"
)

// 商城的图存下来最长边多少像素。图标在卡片上最大 88px，照片最宽占满一列，都按手机一个点当三个像素用算。
const (
	shopIconSide  = 480
	shopPhotoSide = 960
)

// ShopPic 读入一张图片（最多 maxBytes 字节）做成商城里一件东西的图：按 EXIF 转正，缩小，比例不变，重新编码，动图只取第一帧。
// icon 为真表示是透明底的，适合当图标放在中间：四周的空白裁掉，存成 PNG；别的存成 JPEG，适合铺满。
func ShopPic(r io.Reader, maxBytes int64) (out *Image, icon bool, err error) {
	defer broken(&err)
	data, err := readMax(r, maxBytes)
	if err != nil {
		return nil, false, err
	}
	src, format, err := decode(data)
	if err != nil {
		return nil, false, err
	}
	o := 1
	var icc [][]byte
	if format == "jpeg" {
		if segs, _, err := parseJPEG(data); err == nil {
			o, icc = orientation(segs), rgbICC(segs)
		}
	}
	b := opaqueBounds(src)
	small := scaled(src, b, shopIconSide)
	if icon = seeThrough(small); icon {
		var buf bytes.Buffer
		if err := png.Encode(&buf, small); err != nil {
			return nil, false, err
		}
		return &Image{Data: buf.Bytes(), Format: "png", Width: small.Rect.Dx(), Height: small.Rect.Dy()}, true, nil
	}

	big := scaled(src, b, shopPhotoSide)
	dst := big
	if !big.Opaque() { // 边上零星几个半透明的点，JPEG 存不了透明
		dst = image.NewRGBA(big.Rect)
		draw.Draw(dst, dst.Rect, image.NewUniform(thumbBack), image.Point{}, draw.Src)
		draw.Draw(dst, dst.Rect, big, big.Rect.Min, draw.Over)
	}
	dst = orient(dst, o)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err != nil {
		return nil, false, err
	}
	return &Image{Data: withICC(buf.Bytes(), icc), Format: "jpeg", Width: dst.Rect.Dx(), Height: dst.Rect.Dy()}, false, nil
}

// scaled 把 src 的 b 这一块缩到最长边不超过 side，小的不放大。
func scaled(src image.Image, b image.Rectangle, side int) *image.RGBA {
	w, h := b.Dx(), b.Dy()
	if m := max(w, h); m > side {
		w, h = max(1, w*side/m), max(1, h*side/m)
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(dst, dst.Rect, src, b, xdraw.Src, nil)
	return dst
}

// seeThrough 判断一张图是不是透明底的：透明的地方占百分之一以上。圆角的图标也算，边上几个毛刺不算。
func seeThrough(m *image.RGBA) bool {
	if m.Opaque() {
		return false
	}
	n := 0
	for i := 3; i < len(m.Pix); i += 4 {
		if m.Pix[i] < 128 {
			n++
		}
	}
	return n*100 >= len(m.Pix)/4
}
