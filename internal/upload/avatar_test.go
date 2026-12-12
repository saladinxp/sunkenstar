package upload

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

func TestAvatar(t *testing.T) {
	// 横的大照片：先按 EXIF 顺时针转 90°，取中间的正方形，缩到 256；左红右蓝变成上红下蓝，EXIF 没了。
	src := insertAfterSOI(encJPEG(t, halves(1200, 800)), exifSegment(6))
	im, err := Avatar(bytes.NewReader(src), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if im.Format != "jpeg" || im.Width != AvatarSide || im.Height != AvatarSide || bytes.Contains(im.Data, []byte("Exif")) {
		t.Fatalf("得到 %s %d×%d", im.Format, im.Width, im.Height)
	}
	m, err := jpeg.Decode(bytes.NewReader(im.Data))
	if err != nil {
		t.Fatal(err)
	}
	if m.Bounds().Dx() != AvatarSide || !near(m.At(128, 20), 220, 20) || !near(m.At(128, 236), 20, 220) {
		t.Fatalf("方向不对：上面 %v，下面 %v", m.At(128, 20), m.At(128, 236))
	}

	// 取的是中间：两边的绿条都裁掉了。
	wide := image.NewRGBA(image.Rect(0, 0, 300, 100))
	for y := range 100 {
		for x := range 300 {
			c := color.RGBA{0, 200, 0, 255}
			if x >= 100 && x < 200 {
				c = color.RGBA{220, 0, 20, 255}
			}
			wide.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, wide)
	if im, err = Avatar(bytes.NewReader(buf.Bytes()), 1<<20); err != nil || im.Format != "jpeg" || im.Width != 100 {
		t.Fatalf("小图不放大：%v %+v", err, im)
	}
	m, _ = jpeg.Decode(bytes.NewReader(im.Data))
	for _, x := range []int{4, 50, 95} {
		if !near(m.At(x, 50), 220, 20) {
			t.Fatalf("第 %d 列是 %v，应该是中间的红色", x, m.At(x, 50))
		}
	}

	// 有透明的存成 PNG，透明还在。
	hole := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	for y := range 20 {
		for x := range 40 {
			hole.Set(x, y, color.NRGBA{10, 20, 220, 255})
		}
	}
	buf.Reset()
	_ = png.Encode(&buf, hole)
	if im, err = Avatar(bytes.NewReader(buf.Bytes()), 1<<20); err != nil || im.Format != "png" {
		t.Fatalf("透明的：%v %+v", err, im)
	}
	m, _ = png.Decode(bytes.NewReader(im.Data))
	if _, _, _, a := m.At(20, 35).RGBA(); a != 0 {
		t.Fatal("透明的地方不透明了")
	}

	// 一条线那么细的图也不出错；太大的、不是图片的不收。
	buf.Reset()
	_ = png.Encode(&buf, image.NewGray(image.Rect(0, 0, 500, 1)))
	if im, err = Avatar(bytes.NewReader(buf.Bytes()), 1<<20); err != nil || im.Width != 1 || im.Height != 1 {
		t.Fatalf("细长的：%v %+v", err, im)
	}
	if _, err = Avatar(bytes.NewReader(src), 100); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("太大的：%v", err)
	}
	if _, err = Avatar(bytes.NewReader([]byte("<svg/>")), 1<<20); !errors.Is(err, ErrFormat) {
		t.Fatalf("SVG：%v", err)
	}
}
