package upload

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"math"

	xdraw "golang.org/x/image/draw"
)

// LogoMaxW、LogoMaxH 是 logo 存下来的最大尺寸：页头上高 34px，手机屏幕一个点当三个像素用，留一倍余量。
const (
	LogoMaxW = 960
	LogoMaxH = 200
)

// Logo 读入一张图片（最多 maxBytes 字节）做成 logo：按比例缩到 LogoMaxW×LogoMaxH 以内（小图不放大），
// 四周全透明的边裁掉（很多 logo 图留着一圈空白，放到页头会显得很小），存成 PNG。动图只取第一帧。
func Logo(r io.Reader, maxBytes int64) (out *Image, err error) {
	defer broken(&err)
	data, err := readMax(r, maxBytes)
	if err != nil {
		return nil, err
	}
	src, format, err := decode(data)
	if err != nil {
		return nil, err
	}
	if format == "jpeg" {
		if segs, _, err := parseJPEG(data); err == nil {
			if o := orientation(segs); o > 1 {
				src = fit(src, o)
			}
		}
	}
	b := opaqueBounds(src)
	scale := math.Min(1, math.Min(float64(LogoMaxW)/float64(b.Dx()), float64(LogoMaxH)/float64(b.Dy())))
	w := max(1, int(math.Round(float64(b.Dx())*scale)))
	h := max(1, int(math.Round(float64(b.Dy())*scale)))
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, b, xdraw.Src, nil)
	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&buf, dst); err != nil {
		return nil, err
	}
	return &Image{Data: buf.Bytes(), Format: "png", Width: w, Height: h}, nil
}

// opaqueBounds 是图里看得见的那一块。整张都透明时返回整张。
func opaqueBounds(src image.Image) image.Rectangle {
	b := src.Bounds()
	if o, ok := src.(interface{ Opaque() bool }); ok && o.Opaque() {
		return b
	}
	out := image.Rectangle{Min: b.Max, Max: b.Min}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if _, _, _, a := src.At(x, y).RGBA(); a > 0x0800 {
				out.Min.X, out.Min.Y = min(out.Min.X, x), min(out.Min.Y, y)
				out.Max.X, out.Max.Y = max(out.Max.X, x+1), max(out.Max.Y, y+1)
			}
		}
	}
	if out.Dx() <= 0 || out.Dy() <= 0 {
		return b
	}
	return out
}
