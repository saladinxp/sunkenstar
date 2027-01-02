package upload

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"math"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

// 图片审查（见 forum/picreview.go）送出去的图。原图有几兆，还有动图、长截图，直接送三家都有看不了的，
// 所以一律先拼成一张不大的 JPEG：
//
//   - 平常的图缩到 sheetSide 以内；
//   - 动图从头到尾取 sheetFrames 帧排在一起：只看第一帧的话，把问题藏在后面就过去了；
//   - 特别长（特别宽）的切成几段排在一起：整张缩小了什么都看不清。

const (
	sheetSide    = 1280
	sheetQuality = 82
	sheetFrames  = 4
	sheetParts   = 12
	sheetBack    = 0xee

	// animPixels 是一帧一帧画动图最多画多少个像素，超过的只画取出来的那几帧：两三百帧的大图全画一遍要好几秒。
	animPixels = 200_000_000
	// animCanvas 是动图最大多少个像素才逐帧看，再大的只看第一帧。
	animCanvas = 16_000_000
	// animFrames 是最多数多少帧，animAll 是超过多少帧就只画取出来的那几帧。
	animFrames = 20000
	animAll    = 1500
)

// Look 是一张图送审要用的东西。
type Look struct {
	Sheet         []byte // 送出去的 JPEG
	Width, Height int    // 原图多大
	Blur          string // 盖住的时候显示的那团颜色：十几个像素宽的小图，写成 data: 地址
}

// LookAt 准备好一张图。
func LookAt(data []byte) (out *Look, err error) {
	defer broken(&err)
	var shots []image.Image
	// 只有一帧的动图 WebP 平常的办法解不开，也走这边。
	if parts := animation(data); len(parts) > 1 || len(parts) == 1 && sniff(data) == "webp" {
		shots = play(data, parts)
	}
	if len(shots) == 0 {
		src, _, err := decode(data)
		if err != nil {
			return nil, err
		}
		shots = []image.Image{src}
	}
	b := shots[0].Bounds()
	out = &Look{Width: b.Dx(), Height: b.Dy(), Blur: blur(shots[0])}
	if len(shots) == 1 {
		shots = slice(shots[0])
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, sheet(shots), &jpeg.Options{Quality: sheetQuality}); err != nil {
		return nil, err
	}
	out.Sheet = buf.Bytes()
	return out, nil
}

// slice 把特别长、特别宽的图切成几段，平常的原样返回。
func slice(src image.Image) []image.Image {
	sub, ok := src.(interface {
		SubImage(image.Rectangle) image.Image
	})
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	long, short := max(w, h), min(w, h)
	if !ok || long <= short*5/2 {
		return []image.Image{src}
	}
	n := min((long*2+short*3-1)/(short*3), sheetParts) // 一段长是宽的一倍半
	out := make([]image.Image, n)
	for i := range out {
		from, to := long*i/n, long*(i+1)/n
		if h >= w {
			out[i] = sub.SubImage(image.Rect(b.Min.X, b.Min.Y+from, b.Max.X, b.Min.Y+to))
		} else {
			out[i] = sub.SubImage(image.Rect(b.Min.X+from, b.Min.Y, b.Min.X+to, b.Max.Y))
		}
	}
	return out
}

// sheet 把几张差不多大的图排成一张，长边不超过 sheetSide。三家都要求边长不小于几十个像素，太小的图放大一些。
func sheet(parts []image.Image) *image.RGBA {
	w, h := 1, 1
	for _, p := range parts {
		w, h = max(w, p.Bounds().Dx()), max(h, p.Bounds().Dy())
	}
	// 试每种列数，挑整张最接近正方形的。
	cols, best := 1, math.Inf(1)
	for c := 1; c <= len(parts); c++ {
		rows := (len(parts) + c - 1) / c
		if r := math.Abs(math.Log(float64(c*w) / float64(rows*h))); r < best {
			cols, best = c, r
		}
	}
	rows := (len(parts) + cols - 1) / cols
	scale := math.Min(1, float64(sheetSide)/float64(max(cols*w, rows*h)))
	if short := min(cols*w, rows*h); short < 128 {
		scale = math.Min(128/float64(short), float64(sheetSide)/float64(max(cols*w, rows*h)))
	}
	cw, ch := max(1, int(float64(w)*scale)), max(1, int(float64(h)*scale))
	dst := image.NewRGBA(image.Rect(0, 0, max(cols*cw, 64), max(rows*ch, 64)))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.Gray{sheetBack}), image.Point{}, draw.Src)
	for i, p := range parts {
		pb := p.Bounds()
		at := image.Pt(i%cols*cw, i/cols*ch)
		r := image.Rect(0, 0, max(1, int(float64(pb.Dx())*scale)), max(1, int(float64(pb.Dy())*scale))).Add(at)
		xdraw.ApproxBiLinear.Scale(dst, r, p, pb, draw.Over, nil)
	}
	return dst
}

// blur 把图缩成十几个像素，写成 data: 地址。看得出大概的颜色，看不出是什么。
func blur(src image.Image) string {
	const side = 14
	b := src.Bounds()
	scale := side / float64(max(b.Dx(), b.Dy()))
	w, h := max(2, int(float64(b.Dx())*scale)), max(2, int(float64(b.Dy())*scale))
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.Gray{sheetBack}), image.Point{}, draw.Src)
	xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)
	var buf bytes.Buffer
	if jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 60}) != nil {
		return ""
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

// ---- 动图 ----

// still 是动图里的一帧，raw 是它在文件里的那一段。要画的时候才拼成一张单独能解的图，不然几万帧的图光是拼就占满内存。
type still struct {
	raw        []byte
	x, y, w, h int
}

// animation 把动图拆成一帧一帧的，不解码。不是动图、拆不开的返回空。
func animation(b []byte) []still {
	switch sniff(b) {
	case "gif":
		return gifStills(b)
	case "webp":
		return webpStills(b)
	}
	return nil
}

func gifStills(b []byte) (out []still) {
	if len(b) < 13 {
		return nil
	}
	table := func(flags byte) int {
		if flags&0x80 == 0 {
			return 0
		}
		return 3 << (flags&7 + 1)
	}
	blocks := func(i int) int { // 跳过一串数据块
		for i < len(b) && b[i] != 0 {
			i += int(b[i]) + 1
		}
		return i + 1
	}
	head := 13 + table(b[10])
	if head > len(b) {
		return nil
	}
	from := head // 这一帧前面的扩展（透明色写在里面）从哪开始
	for i := head; i < len(b) && len(out) < animFrames; {
		switch b[i] {
		case 0x21:
			if i+2 > len(b) {
				return out
			}
			if b[i+1] == 0xF9 {
				from = i
			}
			i = blocks(i + 2)
		case 0x2C:
			if i+10 > len(b) {
				return out
			}
			end := blocks(i + 10 + table(b[i+9]) + 1)
			if end > len(b) {
				return out
			}
			le := binary.LittleEndian
			out = append(out, still{b[from:end], int(le.Uint16(b[i+1:])), int(le.Uint16(b[i+3:])), int(le.Uint16(b[i+5:])), int(le.Uint16(b[i+7:]))})
			i, from = end, end
		default:
			return out
		}
	}
	return out
}

// gifOne 把一帧拼成单独的 GIF：文件头（和公用的颜色表）、这一帧、结尾。
func gifOne(b []byte, s still) []byte {
	head := 13
	if b[10]&0x80 != 0 {
		head += 3 << (b[10]&7 + 1)
	}
	one := make([]byte, 0, head+len(s.raw)+1)
	return append(append(append(one, b[:head]...), s.raw...), 0x3B)
}

func webpStills(b []byte) (out []still) {
	u24 := func(p []byte) int { return int(p[0]) | int(p[1])<<8 | int(p[2])<<16 }
	for i := 12; i+8 <= len(b) && len(out) < animFrames; {
		n := int(binary.LittleEndian.Uint32(b[i+4:]))
		if n < 0 || n > len(b)-i-8 {
			return out
		}
		if string(b[i:i+4]) == "ANMF" && n > 16 {
			p := b[i+8 : i+8+n]
			out = append(out, still{p, u24(p) * 2, u24(p[3:]) * 2, u24(p[6:]) + 1, u24(p[9:]) + 1})
		}
		i += 8 + n + n&1
	}
	return out
}

// webpOne 把一帧拼成单独的 WebP。
func webpOne(s still) []byte {
	inner := s.raw[16:]
	riff := []byte("RIFF\x00\x00\x00\x00WEBP")
	if bytes.HasPrefix(inner, []byte("ALPH")) { // 透明度单独存的，前面要有个头
		x := make([]byte, 18)
		copy(x, "VP8X\x0a\x00\x00\x00\x10")
		copy(x[12:], s.raw[6:12])
		riff = append(riff, x...)
	}
	riff = append(riff, inner...)
	binary.LittleEndian.PutUint32(riff[4:], uint32(len(riff)-8))
	return riff
}

// play 把动图从头画到尾，取出均匀隔开的几帧。画不出来时返回空，由外面按一张普通的图来看。
func play(data []byte, parts []still) (shots []image.Image) {
	format := sniff(data)
	w, h := 0, 0
	if format == "gif" {
		w, h = int(binary.LittleEndian.Uint16(data[6:])), int(binary.LittleEndian.Uint16(data[8:]))
	}
	total := 0
	for _, p := range parts {
		w, h = max(w, p.x+p.w), max(h, p.y+p.h)
	}
	for _, p := range parts {
		total += p.w * p.h
	}
	if w <= 0 || h <= 0 || w > maxDim || h > maxDim || w*h > animCanvas {
		return nil
	}
	pick := map[int]bool{}
	for i := range sheetFrames {
		pick[i*(len(parts)-1)/(sheetFrames-1)] = true
	}
	canvas := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(canvas, canvas.Bounds(), image.NewUniform(color.Gray{sheetBack}), image.Point{}, draw.Src)
	small := math.Min(1, sheetSide/2/float64(max(w, h)))
	for i, p := range parts {
		if (total > animPixels || len(parts) > animAll) && !pick[i] {
			continue
		}
		var im image.Image
		var err error
		if format == "gif" {
			im, err = gif.Decode(bytes.NewReader(gifOne(data, p)))
		} else {
			im, err = webp.Decode(bytes.NewReader(webpOne(p)))
		}
		if err != nil {
			continue
		}
		at := im.Bounds()
		if format == "webp" {
			at = at.Add(image.Pt(p.x, p.y))
		}
		draw.Draw(canvas, at, im, im.Bounds().Min, draw.Over)
		if pick[i] {
			shot := image.NewRGBA(image.Rect(0, 0, max(1, int(float64(w)*small)), max(1, int(float64(h)*small))))
			xdraw.ApproxBiLinear.Scale(shot, shot.Bounds(), canvas, canvas.Bounds(), draw.Src, nil)
			shots = append(shots, shot)
		}
	}
	return shots
}
