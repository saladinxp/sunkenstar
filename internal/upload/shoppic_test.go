package upload

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"testing"
)

func encPNG(t *testing.T, m image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestShopPic(t *testing.T) {
	const max = 20 << 20
	red := image.NewUniform(color.RGBA{220, 20, 20, 255})
	pic := func(data []byte) (*Image, image.Image, bool) {
		t.Helper()
		out, icon, err := ShopPic(bytes.NewReader(data), max)
		if err != nil {
			t.Fatal(err)
		}
		m, format, err := image.Decode(bytes.NewReader(out.Data))
		if err != nil || format != out.Format || m.Bounds().Dx() != out.Width || m.Bounds().Dy() != out.Height {
			t.Fatalf("存下来的和说的不一样：%s %d×%d，%v", out.Format, out.Width, out.Height, err)
		}
		return out, m, icon
	}

	// 透明底的：四周的空白裁掉，缩到 480 以内，还是透明的
	m := image.NewRGBA(image.Rect(0, 0, 1600, 2000))
	draw.Draw(m, image.Rect(400, 200, 1000, 1400), red, image.Point{}, draw.Src)
	draw.Draw(m, image.Rect(1000, 200, 1200, 400), red, image.Point{}, draw.Src) // 不是方的，裁了也还有透明的地方
	out, got, icon := pic(encPNG(t, m))
	if !icon || out.Format != "png" || out.Width != 320 || out.Height != 480 {
		t.Fatalf("透明底的该是图标、320×480 的 PNG：%v %s %d×%d", icon, out.Format, out.Width, out.Height)
	}
	if _, _, _, a := got.At(out.Width-5, out.Height-5).RGBA(); a != 0 {
		t.Error("透明的地方没了")
	}
	// 小的不放大
	m = image.NewRGBA(image.Rect(0, 0, 64, 64))
	draw.Draw(m, image.Rect(0, 0, 40, 64), red, image.Point{}, draw.Src)
	draw.Draw(m, image.Rect(40, 0, 64, 20), red, image.Point{}, draw.Src)
	if out, _, icon = pic(encPNG(t, m)); !icon || out.Width != 64 || out.Height != 64 {
		t.Errorf("小图标不该放大：%v %d×%d", icon, out.Width, out.Height)
	}
	// 四周有空白、里面是实心的一块：裁完没有透明的地方了，当照片铺满
	m = image.NewRGBA(image.Rect(0, 0, 300, 300))
	draw.Draw(m, image.Rect(50, 100, 250, 200), red, image.Point{}, draw.Src)
	if out, _, icon = pic(encPNG(t, m)); icon || out.Format != "jpeg" || out.Width != 200 || out.Height != 100 {
		t.Errorf("实心的一块该是 200×100 的 JPEG：%v %s %d×%d", icon, out.Format, out.Width, out.Height)
	}
	// 边上几个毛刺不算透明底，存成 JPEG 时垫上底色，不会变黑
	m = image.NewRGBA(image.Rect(0, 0, 300, 200))
	draw.Draw(m, m.Rect, image.NewUniform(color.White), image.Point{}, draw.Src)
	for x := range 20 {
		m.Set(100+x, 100, color.RGBA{})
	}
	out, got, icon = pic(encPNG(t, m))
	if r, _, _, _ := got.At(110, 100).RGBA(); icon || out.Format != "jpeg" || r>>8 < 200 {
		t.Errorf("毛刺：图标 %v，%s，那一点 %d", icon, out.Format, r>>8)
	}
	// 整张都是透明的也不出错
	if _, _, icon = pic(encPNG(t, image.NewRGBA(image.Rect(0, 0, 50, 50)))); !icon {
		t.Error("全透明的算图标")
	}

	// 照片：缩到 960，按 EXIF 转正，拍照的地点不留
	photo := insertAfterSOI(encJPEG(t, halves(2400, 1200)), exifSegment(6))
	out, got, icon = pic(photo)
	if icon || out.Format != "jpeg" || out.Width != 480 || out.Height != 960 {
		t.Fatalf("照片该转正成 480×960：%v %s %d×%d", icon, out.Format, out.Width, out.Height)
	}
	if !near(got.At(240, 100), 220, 20) || !near(got.At(240, 860), 20, 220) {
		t.Error("没转正：", got.At(240, 100), got.At(240, 860))
	}
	if bytes.Contains(out.Data, []byte("Exif")) {
		t.Error("EXIF 还在")
	}

	// 不行的
	if _, _, err := ShopPic(bytes.NewReader([]byte("not an image")), max); !errors.Is(err, ErrFormat) {
		t.Error("不是图片：", err)
	}
	if _, _, err := ShopPic(bytes.NewReader(photo), 1000); !errors.Is(err, ErrTooLarge) {
		t.Error("太大：", err)
	}
	if _, _, err := ShopPic(bytes.NewReader(photo[:len(photo)/3]), max); err == nil {
		t.Error("只有一半的图该报错")
	}
}
