package views

import (
	"fmt"
	"strconv"
	"strings"
)

// 几页设置共用的海底（scene.templ）。画布的原点在水底正中偏左，y 往上是负的：水面、沙地、水草都从水底量起，
// 图有多高、上面的字有几行，都不用跟着改。画布比露出来的大得多，多的由外框裁掉。

// seaWeed 是一丛水草：根在哪里，多大。S 是负的就左右翻过来。
type seaWeed struct {
	X, Y int
	S    float64
}

// place 是这丛水草的 transform。
func (w seaWeed) place() string {
	s := w.S
	if s < 0 {
		s = -s
	}
	return fmt.Sprintf("translate(%d %d) scale(%g %g)", w.X, w.Y, w.S, s)
}

// seaWave 是一条横贯画布的波浪线，y 是高度，amp 是起伏，step 是半个波长。
func seaWave(y, amp, step int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "M-800 %dq%d %d %d 0", y, step/2, -amp, step)
	for x := step - 800; x < 1700; x += step {
		b.WriteString("t" + strconv.Itoa(step) + " 0")
	}
	return b.String()
}

// seaRay 是一道从上面照下来的光：在水面高度时左边在 x，照到水底时移到 foot，比上面宽。往上多画一截，水面以上有几行字都不会断。
func seaRay(high, x, foot int) string {
	return fmt.Sprintf("M%d %dL%d 0H%dL%d %dz", 2*x-foot, -2*high, foot, foot+110, 2*x-foot-34, -2*high)
}

// ftoa 把小数写成 SVG 的属性值。
func ftoa(v float64) string { return strconv.FormatFloat(v, 'g', 5, 64) }

// starAt 把站标上那颗星（logoStar）的中心放到 (x, y)，放大 size 倍，转 turn 度。
func starAt(x, y, size float64, turn int) string {
	return fmt.Sprintf("translate(%g %g) rotate(%d) scale(%g) translate(-15.7 -14.9)", x, y, turn, size)
}

// 贝壳（gateArt）的形状：立着的那片扇面、下面一片、上面一片，各带几道棱。都画在 260×210 的格子里。
const (
	shellFan     = "M121 142L42.9 129.5Q33.1 106.6 54.9 95.2Q54.9 70.2 79.3 68.6Q89.1 45.6 112.1 54.1Q130 37 147.9 54.1Q170.9 45.6 180.7 68.6Q205.1 70.2 205.1 95.2Q226.9 106.6 217.1 129.5L139 142z"
	shellFanRibs = "M115 132.6L56 95.9M119.9 127.3L80.1 69.7M126.4 124.4L112.4 55.4M133.6 124.4L147.6 55.4M140.1 127.3L179.9 69.7M145 132.6L204 95.9"
	shellSeam    = "M46 146q12 9 24 0q12 9 24 0q12 9 24 0q12 9 24 0q12 9 24 0q12 9 24 0q12 9 24 0"
	shellLow     = "M46 146q12 9 24 0q12 9 24 0q12 9 24 0q12 9 24 0q12 9 24 0q12 9 24 0q12 9 24 0C214 176.4 178 192 130 192C82 192 46 176.4 46 146z"
	shellLowRibs = "M70 149Q74.8 174.5 112 183M94 149Q96.9 174.5 119.2 183M118 149Q119 174.5 126.4 183M142 149Q141 174.5 133.6 183M166 149Q163.1 174.5 140.8 183M190 149Q185.2 174.5 148 183"
	shellTop     = "M46 146q12 9 24 0q12 9 24 0q12 9 24 0q12 9 24 0q12 9 24 0q12 9 24 0q12 9 24 0C214 105.1 178 84 130 84C82 84 46 105.1 46 146z"
	shellTopRibs = "M70 143Q74.8 107.6 112 93M94 143Q96.9 107.6 119.2 93M118 143Q119 107.6 126.4 93M142 143Q141 107.6 133.6 93M166 143Q163.1 107.6 140.8 93M190 143Q185.2 107.6 148 93"
)
