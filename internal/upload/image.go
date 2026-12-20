// Package upload 处理用户上传的图片，并把它们存到本地目录或 S3 兼容的对象存储（Cloudflare R2、MinIO 等）。
//
// 每张图片都会：
//   - 按文件内容判断格式，只收 JPEG、PNG、GIF、WebP（不收 SVG，里面能藏脚本）；
//   - 去掉 EXIF、XMP、文字注释等元数据（手机照片的 EXIF 里常有拍摄地点）；
//   - JPEG 按 EXIF 里的方向转正，长边超过 MaxSide 的 JPEG 和 PNG 缩小；
//   - 文件名用内容的 SHA-256，同一张图传两次只存一份。
//
// 不需要转正、也不需要缩小的 JPEG 和 PNG 不重新编码，只删掉元数据段，画质不变。
// GIF 原样保存（动图重新编码很麻烦，GIF 里一般也没有位置信息）；WebP 只删掉元数据块，动图也能保留。
package upload

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"time"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

const (
	// MaxSide 是图片长边的上限，超过的缩小到这么大。2560 够高清屏上看清截图里的字。
	MaxSide = 2560
	// MaxPixels 是能处理的最大像素数（宽 × 高），防止"文件很小、解码出来几个 G"的图片把内存吃光。
	MaxPixels = 50_000_000
	maxDim    = 20000
	quality   = 85
)

var (
	ErrTooLarge = errors.New("图片文件太大")
	ErrFormat   = errors.New("不是支持的图片格式")
	ErrPixels   = errors.New("图片尺寸太大")
	ErrBroken   = errors.New("图片读不出来，可能已经损坏")
)

// Image 是处理好、可以保存的图片。
type Image struct {
	Data          []byte
	Format        string // jpeg、png、gif、webp
	Width, Height int    // 处理后的尺寸
}

// Ext 是文件扩展名。
func (im *Image) Ext() string {
	if im.Format == "jpeg" {
		return "jpg"
	}
	return im.Format
}

// ContentType 是图片的 MIME 类型。
func (im *Image) ContentType() string { return "image/" + im.Format }

// Hash 是内容 SHA-256 的前 32 位十六进制（128 位），用作文件名。
func (im *Image) Hash() string {
	sum := sha256.Sum256(im.Data)
	return hex.EncodeToString(sum[:16])
}

// Key 是图片在存储里的路径：年/月/哈希.扩展名，比如 2026/12/3f9a…c1.jpg。
func (im *Image) Key(t time.Time) string {
	return t.UTC().Format("2006/01") + "/" + im.Hash() + "." + im.Ext()
}

// Process 读入一张图片（最多 maxBytes 字节）并处理好。
func Process(r io.Reader, maxBytes int64) (*Image, error) {
	data, err := readMax(r, maxBytes)
	if err != nil {
		return nil, err
	}
	return process(data)
}

// broken 把解码、缩小时的 panic 当成"图片坏了"：做封面和缩略图是在后台做的，那里没有别的地方接住，
// 一张怪图片会让整个程序退出，重启以后补做时又碰到它。
func broken(err *error) {
	if v := recover(); v != nil {
		*err = fmt.Errorf("%w：%v", ErrBroken, v)
	}
}

// readMax 读完 r，超过 maxBytes 字节返回 ErrTooLarge。
func readMax(r io.Reader, maxBytes int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrTooLarge
	}
	return data, nil
}

// sniff 按文件开头的几个字节判断格式，不看扩展名和浏览器说的类型。
func sniff(b []byte) string {
	switch {
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return "jpeg"
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "png"
	case bytes.HasPrefix(b, []byte("GIF87a")), bytes.HasPrefix(b, []byte("GIF89a")):
		return "gif"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "webp"
	}
	return ""
}

func process(data []byte) (out *Image, err error) {
	defer broken(&err)
	format := sniff(data)
	var decodeConfig func(io.Reader) (image.Config, error)
	switch format {
	case "jpeg":
		decodeConfig = jpeg.DecodeConfig
	case "png":
		decodeConfig = png.DecodeConfig
	case "gif":
		decodeConfig = gif.DecodeConfig
	case "webp":
		decodeConfig = webp.DecodeConfig
	default:
		return nil, ErrFormat
	}
	// 先只读尺寸，太大的不解码。
	cfg, err := decodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, ErrBroken
	}
	if cfg.Width > maxDim || cfg.Height > maxDim || cfg.Width*cfg.Height > MaxPixels {
		return nil, ErrPixels
	}
	im := &Image{Format: format, Width: cfg.Width, Height: cfg.Height}
	switch format {
	case "jpeg":
		err = im.jpeg(data)
	case "png":
		err = im.png(data)
	case "gif":
		im.Data = data
	case "webp":
		im.Data, err = stripWebP(data)
	}
	if err != nil {
		return nil, err
	}
	return im, nil
}

// ---- JPEG ----

// segment 是 JPEG 开头的一个标记段，data 包括 0xFF、标记和长度。
type segment struct {
	marker byte
	data   []byte
}

// payload 是段里长度后面的内容。
func (s segment) payload() []byte {
	if len(s.data) < 4 {
		return nil
	}
	return s.data[4:]
}

// parseJPEG 把 JPEG 拆成"扫描数据之前的各段"和"从第一个扫描段（SOS）开始的剩余部分"。
func parseJPEG(b []byte) ([]segment, []byte, error) {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return nil, nil, ErrBroken
	}
	var segs []segment
	i := 2
	for {
		if i >= len(b) || b[i] != 0xFF {
			return nil, nil, ErrBroken
		}
		for i < len(b) && b[i] == 0xFF { // 标记前可以有填充的 0xFF
			i++
		}
		if i >= len(b) {
			return nil, nil, ErrBroken
		}
		m := b[i]
		start := i - 1
		i++
		switch {
		case m == 0x01 || (m >= 0xD0 && m <= 0xD7): // 没有长度的标记
			segs = append(segs, segment{m, b[start:i]})
			continue
		case m == 0xD8 || m == 0xD9:
			return nil, nil, ErrBroken
		}
		if i+2 > len(b) {
			return nil, nil, ErrBroken
		}
		n := int(b[i])<<8 | int(b[i+1])
		if n < 2 || i+n > len(b) {
			return nil, nil, ErrBroken
		}
		if m == 0xDA { // SOS：后面是图像数据
			return segs, b[start:], nil
		}
		segs = append(segs, segment{m, b[start : i+n]})
		i += n
	}
}

// keepJPEG 判断一个标记段要不要保留：APP0（JFIF）、APP2 里的颜色配置（ICC）、APP14（Adobe，CMYK 图要靠它）
// 和所有非 APP、非注释的段保留；EXIF 和 XMP（APP1）、Photoshop（APP13）、注释（COM）等都删掉。
func keepJPEG(s segment) bool {
	switch {
	case s.marker == 0xFE:
		return false
	case s.marker == 0xE0:
		return true
	case s.marker == 0xE2:
		return isICC(s)
	case s.marker == 0xEE:
		return bytes.HasPrefix(s.payload(), []byte("Adobe"))
	case s.marker >= 0xE1 && s.marker <= 0xEF:
		return false
	}
	return true
}

func isICC(s segment) bool {
	return s.marker == 0xE2 && bytes.HasPrefix(s.payload(), []byte("ICC_PROFILE\x00"))
}

// rgbICC 返回 RGB 颜色配置所在的段（iPhone 的 Display P3 照片靠它显示正确的颜色）。
// 重新编码以后输出的是 RGB，只能带上 RGB 的配置，CMYK、灰度的配置不要。
func rgbICC(segs []segment) [][]byte {
	var out [][]byte
	for _, s := range segs {
		if isICC(s) {
			out = append(out, s.data)
		}
	}
	if len(out) == 0 {
		return nil
	}
	// 第一段里：ICC_PROFILE\0、序号、总数，然后是配置文件头，颜色空间在头里第 16 字节。
	p := segment{0xE2, out[0]}.payload()
	if len(p) < 14+20 || string(p[14+16:14+20]) != "RGB " {
		return nil
	}
	return out
}

// withICC 把颜色配置段放回重新编码好的 JPEG 里（紧跟在文件开头的标记后面）。
func withICC(enc []byte, icc [][]byte) []byte {
	if len(icc) == 0 {
		return enc
	}
	out := make([]byte, 0, len(enc)+4096)
	out = append(out, enc[:2]...)
	for _, s := range icc {
		out = append(out, s...)
	}
	return append(out, enc[2:]...)
}

// orientation 读出 EXIF 里的方向（1 到 8），没有就是 1。
func orientation(segs []segment) int {
	for _, s := range segs {
		p := s.payload()
		if s.marker != 0xE1 || !bytes.HasPrefix(p, []byte("Exif\x00\x00")) {
			continue
		}
		t := p[6:]
		if len(t) < 8 {
			return 1
		}
		var bo binary.ByteOrder
		switch string(t[:2]) {
		case "II":
			bo = binary.LittleEndian
		case "MM":
			bo = binary.BigEndian
		default:
			return 1
		}
		if bo.Uint16(t[2:]) != 42 {
			return 1
		}
		off := int(bo.Uint32(t[4:]))
		if off < 8 || off+2 > len(t) {
			return 1
		}
		n := int(bo.Uint16(t[off:]))
		for k := range n {
			e := off + 2 + k*12
			if e+12 > len(t) {
				return 1
			}
			if bo.Uint16(t[e:]) == 0x0112 {
				if v := int(bo.Uint16(t[e+8:])); v >= 1 && v <= 8 {
					return v
				}
				return 1
			}
		}
		return 1
	}
	return 1
}

func (im *Image) jpeg(data []byte) error {
	segs, rest, err := parseJPEG(data)
	if err != nil {
		return err
	}
	o := orientation(segs)
	w, h := im.Width, im.Height
	if o >= 5 {
		w, h = h, w
	}
	if o == 1 && max(w, h) <= MaxSide {
		// 不用转也不用缩：只删元数据段，图像数据原样保留。
		out := make([]byte, 0, len(data))
		out = append(out, 0xFF, 0xD8)
		for _, s := range segs {
			if keepJPEG(s) {
				out = append(out, s.data...)
			}
		}
		im.Data = append(out, rest...)
		return nil
	}
	src, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return ErrBroken
	}
	dst := fit(src, o)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err != nil {
		return err
	}
	im.Data = withICC(buf.Bytes(), rgbICC(segs))
	im.Width, im.Height = dst.Bounds().Dx(), dst.Bounds().Dy()
	return nil
}

// fit 按方向 o 把图转正，长边超过 MaxSide 时缩小。先缩小再转，大照片也只占一份小图的内存。
func fit(src image.Image, o int) *image.RGBA {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dw, dh := sw, sh
	if o >= 5 {
		dw, dh = sh, sw
	}
	scale := 1.0
	if m := max(dw, dh); m > MaxSide {
		scale = float64(MaxSide) / float64(m)
	}
	tw := max(1, int(math.Round(float64(sw)*scale)))
	th := max(1, int(math.Round(float64(sh)*scale)))
	small := image.NewRGBA(image.Rect(0, 0, tw, th))
	if scale == 1 {
		draw.Draw(small, small.Bounds(), src, b.Min, draw.Src)
	} else {
		xdraw.CatmullRom.Scale(small, small.Bounds(), src, b, draw.Src, nil)
	}
	return orient(small, o)
}

// orient 按 EXIF 方向转换：2 左右翻，3 转 180°，4 上下翻，5 沿主对角线翻，6 顺时针 90°，7 沿副对角线翻，8 逆时针 90°。
func orient(m *image.RGBA, o int) *image.RGBA {
	if o <= 1 || o > 8 {
		return m
	}
	w, h := m.Bounds().Dx(), m.Bounds().Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	out := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := range h {
		for x := range w {
			var dx, dy int
			switch o {
			case 2:
				dx, dy = w-1-x, y
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dx, dy = x, h-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			}
			si := m.PixOffset(x, y)
			di := out.PixOffset(dx, dy)
			copy(out.Pix[di:di+4], m.Pix[si:si+4])
		}
	}
	return out
}

// ---- PNG ----

// 要保留的 PNG 块：图像本身、透明、颜色相关的块和 APNG 动画块。文字（tEXt、zTXt、iTXt）、EXIF、时间等都删掉。
var keepPNG = map[string]bool{
	"IHDR": true, "PLTE": true, "IDAT": true, "IEND": true, "tRNS": true,
	"gAMA": true, "cHRM": true, "sRGB": true, "iCCP": true, "sBIT": true, "cICP": true, "mDCV": true, "cLLI": true,
	"pHYs": true, "bKGD": true,
	"acTL": true, "fcTL": true, "fdAT": true,
}

func (im *Image) png(data []byte) error {
	if max(im.Width, im.Height) <= MaxSide {
		out, err := stripPNG(data)
		if err != nil {
			return err
		}
		im.Data = out
		return nil
	}
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return ErrBroken
	}
	dst := fit(src, 1)
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return err
	}
	im.Data = buf.Bytes()
	im.Width, im.Height = dst.Bounds().Dx(), dst.Bounds().Dy()
	return nil
}

func stripPNG(b []byte) ([]byte, error) {
	out := make([]byte, 0, len(b))
	out = append(out, b[:8]...)
	for i := 8; i+12 <= len(b); {
		n := int(binary.BigEndian.Uint32(b[i:]))
		if n < 0 || n > len(b)-i-12 {
			return nil, ErrBroken
		}
		typ := string(b[i+4 : i+8])
		if keepPNG[typ] {
			out = append(out, b[i:i+12+n]...)
		}
		i += 12 + n
		if typ == "IEND" {
			return out, nil
		}
	}
	return nil, ErrBroken
}

// ---- WebP ----

// stripWebP 删掉 WebP 里的 EXIF 和 XMP 块，并清掉 VP8X 头里对应的标志位。其余的块（包括动画帧）原样保留。
func stripWebP(b []byte) ([]byte, error) {
	size := int(binary.LittleEndian.Uint32(b[4:8]))
	if size < 4 || size > len(b)-8 {
		return nil, ErrBroken
	}
	b = b[:8+size]
	out := make([]byte, 12, len(b))
	copy(out, b[:12])
	vp8x := -1
	for i := 12; i < len(b); {
		if i+8 > len(b) {
			return nil, ErrBroken
		}
		typ := string(b[i : i+4])
		n := int(binary.LittleEndian.Uint32(b[i+4:]))
		if n < 0 || n > len(b)-i-8 {
			return nil, ErrBroken
		}
		end := min(i+8+n+n&1, len(b)) // 块的长度是奇数时后面补一个字节
		switch typ {
		case "EXIF", "XMP ":
		default:
			if typ == "VP8X" && n >= 10 {
				vp8x = len(out)
			}
			out = append(out, b[i:end]...)
		}
		i = end
	}
	if vp8x >= 0 {
		out[vp8x+8] &^= 0x04 | 0x08 // XMP、EXIF 标志
	}
	binary.LittleEndian.PutUint32(out[4:], uint32(len(out)-8))
	return out, nil
}
