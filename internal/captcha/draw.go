package captcha

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"math/rand/v2"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

// 图的大小（像素）。页面上按一半显示，高分屏上也清楚。
const (
	Width  = 320
	Height = 112
)

var parseFont = sync.OnceValues(func() (*sfnt.Font, error) { return sfnt.Parse(gobold.TTF) })

// 16 级透明度的黑色。底是透明的，深色模式下用 CSS 反过来就是白字。
var palette = func() color.Palette {
	p := make(color.Palette, 16)
	for i := range p {
		p[i] = color.NRGBA{A: uint8(i * 17)}
	}
	return p
}()

type pt struct{ x, y float64 }

// draw 画出 text：每个数字随机转一点、大小不同、挤在一起，整张图再像水波一样扭一下，
// 加两条曲线穿过去，再擦掉一条细的。人看得出来，照着字形一个个比对的程序就不容易切开了。
func draw(text string, seed [32]byte) ([]byte, error) {
	f, err := parseFont()
	if err != nil {
		return nil, err
	}
	rnd := rand.New(rand.NewChaCha8(seed))
	between := func(a, b float64) float64 { return a + rnd.Float64()*(b-a) }

	// 波浪：x 跟着 y 晃，y 跟着 x 晃。
	ax, lx, px := between(3, 6), between(38, 60), between(0, 2*math.Pi)
	ay, ly, py := between(5, 9), between(70, 120), between(0, 2*math.Pi)
	warp := func(p pt) pt {
		return pt{p.x + ax*math.Sin(p.y/lx*math.Pi+px), p.y + ay*math.Sin(p.x/ly*math.Pi+py)}
	}

	// 每一笔单独填再叠到一起：放在同一个 Rasterizer 里，方向相反的轮廓叠着的地方会互相抵消成白洞。
	full := image.NewAlpha(image.Rect(0, 0, Width, Height))
	z := vector.NewRasterizer(Width, Height)
	paint := func(dst *image.Alpha) {
		z.Draw(dst, dst.Bounds(), image.Opaque, image.Point{})
		z.Reset(Width, Height)
	}
	var buf sfnt.Buffer
	step := between(51, 56)
	x := (Width-step*float64(len(text)-1))/2 + between(-10, 10)
	for _, r := range text {
		size := between(74, 88)
		g, err := f.GlyphIndex(&buf, r)
		if err != nil {
			return nil, err
		}
		segs, err := f.LoadGlyph(&buf, g, fixed.Int26_6(size*64), nil)
		if err != nil {
			return nil, err
		}
		b, _, err := f.GlyphBounds(&buf, g, fixed.Int26_6(size*64), font.HintingNone)
		if err != nil {
			return nil, err
		}
		// 绕着字的中心转、斜一点，再放到位置上。
		cx, cy := float64(b.Min.X+b.Max.X)/128, float64(b.Min.Y+b.Max.Y)/128
		sin, cos := math.Sincos(between(-0.38, 0.38))
		shear := between(-0.2, 0.2)
		ox, oy := x+between(-3, 3), Height/2+between(-7, 7)
		at := func(p fixed.Point26_6) pt {
			dx, dy := float64(p.X)/64-cx, float64(p.Y)/64-cy
			dx += shear * dy
			return pt{ox + dx*cos - dy*sin, oy + dx*sin + dy*cos}
		}
		outline(z, segs, at, warp)
		paint(full)
		x += step
	}
	for range 2 {
		stroke(z, warp, pt{between(-10, 30), between(20, Height-20)}, pt{between(60, 260), between(-30, Height+30)},
			pt{between(Width-30, Width+10), between(20, Height-20)}, between(1.6, 2.4))
		paint(full)
	}
	holes := image.NewAlpha(full.Rect)
	stroke(z, warp, pt{between(0, 60), between(20, Height-20)}, pt{between(80, 240), between(0, Height)},
		pt{between(Width-60, Width), between(20, Height-20)}, between(1, 1.5))
	paint(holes)
	out := image.NewPaletted(full.Rect, palette)
	for i, a := range full.Pix {
		out.Pix[i] = uint8((int(a)*(255-int(holes.Pix[i]))/255 + 8) / 17)
	}
	var w bytes.Buffer
	if err := png.Encode(&w, out); err != nil {
		return nil, err
	}
	return w.Bytes(), nil
}

// outline 把一个字的轮廓拆成很短的线段，每个点扭过以后画进去。
func outline(z *vector.Rasterizer, segs sfnt.Segments, at func(fixed.Point26_6) pt, warp func(pt) pt) {
	const n = 6
	var cur, start pt
	line := func(to pt) {
		from := cur
		for i := 1; i <= n; i++ {
			k := float64(i) / n
			p := warp(pt{from.x + (to.x-from.x)*k, from.y + (to.y-from.y)*k})
			z.LineTo(float32(p.x), float32(p.y))
		}
		cur = to
	}
	open := false
	closePath := func() {
		if open {
			line(start)
			z.ClosePath()
		}
	}
	for _, s := range segs {
		switch s.Op {
		case sfnt.SegmentOpMoveTo:
			closePath()
			start, open = at(s.Args[0]), true
			cur = start
			p := warp(start)
			z.MoveTo(float32(p.x), float32(p.y))
		case sfnt.SegmentOpLineTo:
			line(at(s.Args[0]))
		case sfnt.SegmentOpQuadTo:
			a, c, b := cur, at(s.Args[0]), at(s.Args[1])
			for i := 1; i <= n; i++ {
				p := warp(quad(a, c, b, float64(i)/n))
				z.LineTo(float32(p.x), float32(p.y))
			}
			cur = b
		case sfnt.SegmentOpCubeTo: // TrueType 字体里没有
			line(at(s.Args[2]))
		}
	}
	closePath()
}

func quad(a, c, b pt, t float64) pt {
	u := 1 - t
	return pt{u*u*a.x + 2*u*t*c.x + t*t*b.x, u*u*a.y + 2*u*t*c.y + t*t*b.y}
}

// stroke 画一条从 a 经过 c 弯到 b 的曲线，half 是半条线的粗细。
func stroke(z *vector.Rasterizer, warp func(pt) pt, a, c, b pt, half float64) {
	const n = 40
	mid := make([]pt, n+1)
	for i := range mid {
		mid[i] = warp(quad(a, c, b, float64(i)/n))
	}
	side := make([]pt, 0, 2*n+2)
	edge := func(i int, dir float64) {
		p, q := mid[max(i-1, 0)], mid[min(i+1, n)]
		dx, dy := q.x-p.x, q.y-p.y
		l := math.Hypot(dx, dy)
		if l == 0 {
			l = 1
		}
		side = append(side, pt{mid[i].x - dy/l*half*dir, mid[i].y + dx/l*half*dir})
	}
	for i := 0; i <= n; i++ {
		edge(i, 1)
	}
	for i := n; i >= 0; i-- {
		edge(i, -1)
	}
	z.MoveTo(float32(side[0].x), float32(side[0].y))
	for _, p := range side[1:] {
		z.LineTo(float32(p.x), float32(p.y))
	}
	z.ClosePath()
}
