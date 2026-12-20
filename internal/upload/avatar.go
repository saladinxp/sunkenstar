package upload

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"io"

	xdraw "golang.org/x/image/draw"
)

// AvatarSide 是头像存下来的边长：页面上最大显示 76px，手机屏幕一个点当三个像素用，256 够清楚。
const AvatarSide = 256

// Avatar 读入一张图片（最多 maxBytes 字节）做成头像：按 EXIF 转正，取中间的正方形，缩到 AvatarSide（小图不放大）。
// 有透明的存成 PNG，别的存成 JPEG；动图只取第一帧。都是重新编码的，原图里的位置之类的信息不会带过来。
func Avatar(r io.Reader, maxBytes int64) (out *Image, err error) {
	defer broken(&err)
	data, err := readMax(r, maxBytes)
	if err != nil {
		return nil, err
	}
	src, format, err := decode(data)
	if err != nil {
		return nil, err
	}
	o := 1
	var icc [][]byte
	if format == "jpeg" {
		if segs, _, err := parseJPEG(data); err == nil {
			o, icc = orientation(segs), rgbICC(segs)
		}
	}
	b := src.Bounds()
	side := min(b.Dx(), b.Dy())
	x, y := b.Min.X+(b.Dx()-side)/2, b.Min.Y+(b.Dy()-side)/2
	n := min(side, AvatarSide)
	dst := image.NewRGBA(image.Rect(0, 0, n, n))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, image.Rect(x, y, x+side, y+side), xdraw.Src, nil)
	dst = orient(dst, o)

	var buf bytes.Buffer
	if !dst.Opaque() {
		if err := png.Encode(&buf, dst); err != nil {
			return nil, err
		}
		return &Image{Data: buf.Bytes(), Format: "png", Width: n, Height: n}, nil
	}
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return &Image{Data: withICC(buf.Bytes(), icc), Format: "jpeg", Width: n, Height: n}, nil
}
