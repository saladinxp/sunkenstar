package upload

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/image/webp"
)

// halves 是一张左红右蓝的图。
func halves(w, h int) *image.RGBA {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := color.RGBA{220, 20, 20, 255}
			if x >= w/2 {
				c = color.RGBA{20, 20, 220, 255}
			}
			m.Set(x, y, c)
		}
	}
	return m
}

func encJPEG(t *testing.T, m image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, m, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// exifSegment 是一个 APP1 EXIF 段：方向、一个 GPS 信息的指针，还有相机型号。
func exifSegment(orient int) []byte {
	var t bytes.Buffer
	t.WriteString("MM\x00\x2a\x00\x00\x00\x08")
	be := binary.BigEndian
	entry := func(tag, typ uint16, count, value uint32) {
		var e [12]byte
		be.PutUint16(e[0:], tag)
		be.PutUint16(e[2:], typ)
		be.PutUint32(e[4:], count)
		if typ == 3 {
			be.PutUint16(e[8:], uint16(value))
		} else {
			be.PutUint32(e[8:], value)
		}
		t.Write(e[:])
	}
	_ = binary.Write(&t, be, uint16(3))
	entry(0x0110, 2, 4, 0x4d4f4300) // 型号 "MOC"
	entry(0x0112, 3, 1, uint32(orient))
	entry(0x8825, 4, 1, 0) // GPS IFD 指针
	_ = binary.Write(&t, be, uint32(0))
	payload := append([]byte("Exif\x00\x00"), t.Bytes()...)
	return seg(0xE1, payload)
}

func seg(marker byte, payload []byte) []byte {
	n := len(payload) + 2
	return append([]byte{0xFF, marker, byte(n >> 8), byte(n)}, payload...)
}

// insertAfterSOI 在 JPEG 的 SOI 后面插入几段。
func insertAfterSOI(j []byte, segs ...[]byte) []byte {
	out := append([]byte{}, j[:2]...)
	for _, s := range segs {
		out = append(out, s...)
	}
	return append(out, j[2:]...)
}

func near(c color.Color, r, b uint8) bool {
	cr, _, cb, _ := c.RGBA()
	d := func(a uint32, b uint8) bool { x := int(a>>8) - int(b); return x > -60 && x < 60 }
	return d(cr, r) && d(cb, b)
}

func TestJPEGOrientationAndMetadata(t *testing.T) {
	src := insertAfterSOI(encJPEG(t, halves(40, 20)), exifSegment(6), seg(0xFE, []byte("secret comment")))
	im, err := Process(bytes.NewReader(src), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if im.Format != "jpeg" || im.Width != 20 || im.Height != 40 {
		t.Fatalf("顺时针转 90° 以后应该是 20×40，得到 %s %d×%d", im.Format, im.Width, im.Height)
	}
	for _, bad := range []string{"Exif", "secret comment", "MOC"} {
		if bytes.Contains(im.Data, []byte(bad)) {
			t.Fatalf("处理后的图片里还有 %q", bad)
		}
	}
	out, err := jpeg.Decode(bytes.NewReader(im.Data))
	if err != nil {
		t.Fatal(err)
	}
	// 原图左红右蓝，顺时针转 90° 以后上红下蓝。
	if !near(out.At(10, 5), 220, 20) || !near(out.At(10, 35), 20, 220) {
		t.Fatalf("方向不对：上面 %v，下面 %v", out.At(10, 5), out.At(10, 35))
	}
}

func TestJPEGLosslessStrip(t *testing.T) {
	icc := make([]byte, 14+128)
	copy(icc, "ICC_PROFILE\x00\x01\x01")
	copy(icc[14+16:], "RGB ")
	plain := encJPEG(t, halves(64, 32))
	src := insertAfterSOI(plain, exifSegment(1), seg(0xE1, []byte("http://ns.adobe.com/xap/1.0/\x00<x:xmpmeta>GPS</x:xmpmeta>")), seg(0xE2, icc))
	im, err := Process(bytes.NewReader(src), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(im.Data, []byte("Exif")) || bytes.Contains(im.Data, []byte("xmpmeta")) {
		t.Fatal("EXIF 和 XMP 应该被删掉")
	}
	if !bytes.Contains(im.Data, []byte("ICC_PROFILE")) {
		t.Fatal("颜色配置应该保留")
	}
	// 方向正常、尺寸不大：图像数据原样保留，不重新编码。
	if !bytes.HasSuffix(im.Data, plain[bytes.Index(plain, []byte{0xFF, 0xDA}):]) {
		t.Fatal("不需要处理的 JPEG 不应该重新编码")
	}
	if im.Width != 64 || im.Height != 32 {
		t.Fatalf("尺寸 %d×%d", im.Width, im.Height)
	}
}

func TestResizeLarge(t *testing.T) {
	big := image.NewRGBA(image.Rect(0, 0, 3000, 1000))
	im, err := Process(bytes.NewReader(encJPEG(t, big)), 10<<20)
	if err != nil {
		t.Fatal(err)
	}
	if im.Width != MaxSide || im.Height != 853 {
		t.Fatalf("大图应该缩到长边 %d，得到 %d×%d", MaxSide, im.Width, im.Height)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(im.Data))
	if err != nil || cfg.Width != im.Width {
		t.Fatalf("缩小后的 JPEG 读不出来：%v", err)
	}

	var pb bytes.Buffer
	_ = png.Encode(&pb, image.NewNRGBA(image.Rect(0, 0, 100, 3200)))
	im, err = Process(&pb, 10<<20)
	if err != nil {
		t.Fatal(err)
	}
	if im.Format != "png" || im.Width != 80 || im.Height != MaxSide {
		t.Fatalf("PNG 应该缩到 80×%d，得到 %s %d×%d", MaxSide, im.Format, im.Width, im.Height)
	}
}

func pngChunk(typ string, data []byte) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(len(data)))
	b.WriteString(typ)
	b.Write(data)
	crc := crc32.NewIEEE()
	crc.Write([]byte(typ))
	crc.Write(data)
	_ = binary.Write(&b, binary.BigEndian, crc.Sum32())
	return b.Bytes()
}

func TestPNGStrip(t *testing.T) {
	var pb bytes.Buffer
	_ = png.Encode(&pb, halves(8, 8))
	raw := pb.Bytes()
	// 在 IHDR（8 + 25 字节）后面插入文字块和 EXIF 块。
	src := append([]byte{}, raw[:33]...)
	src = append(src, pngChunk("tEXt", []byte("Comment\x00my home address"))...)
	src = append(src, pngChunk("eXIf", []byte("MM\x00\x2a"))...)
	src = append(src, raw[33:]...)
	im, err := Process(bytes.NewReader(src), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(im.Data, []byte("my home address")) || bytes.Contains(im.Data, []byte("eXIf")) {
		t.Fatal("PNG 的文字块和 EXIF 块应该被删掉")
	}
	if !bytes.Equal(im.Data, raw) {
		t.Fatal("删掉元数据以后应该和原来的 PNG 一样")
	}
	if _, err := png.Decode(bytes.NewReader(im.Data)); err != nil {
		t.Fatal(err)
	}
}

// 1×1 的无损 WebP（常用来检测浏览器支不支持 WebP）。
const tinyWebP = "UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA=="

func riffChunk(typ string, data []byte) []byte {
	var b bytes.Buffer
	b.WriteString(typ)
	_ = binary.Write(&b, binary.LittleEndian, uint32(len(data)))
	b.Write(data)
	if len(data)%2 == 1 {
		b.WriteByte(0)
	}
	return b.Bytes()
}

func TestWebPStrip(t *testing.T) {
	tiny, _ := base64.StdEncoding.DecodeString(tinyWebP)
	if _, err := webp.Decode(bytes.NewReader(tiny)); err != nil {
		t.Fatalf("测试用的 WebP 读不出来：%v", err)
	}
	vp8l := tiny[12:]
	vp8x := make([]byte, 10)
	vp8x[0] = 0x04 | 0x08 // 有 XMP、有 EXIF
	var body bytes.Buffer
	body.WriteString("WEBP")
	body.Write(riffChunk("VP8X", vp8x))
	body.Write(vp8l)
	body.Write(riffChunk("EXIF", []byte("MM\x00\x2aGPS")))
	body.Write(riffChunk("XMP ", []byte("<x:xmpmeta/>")))
	var src bytes.Buffer
	src.WriteString("RIFF")
	_ = binary.Write(&src, binary.LittleEndian, uint32(body.Len()))
	src.Write(body.Bytes())

	im, err := Process(&src, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(im.Data, []byte("EXIF")) || bytes.Contains(im.Data, []byte("xmpmeta")) {
		t.Fatal("WebP 的 EXIF 和 XMP 应该被删掉")
	}
	if got := binary.LittleEndian.Uint32(im.Data[4:]); int(got) != len(im.Data)-8 {
		t.Fatalf("RIFF 长度 %d，实际 %d", got, len(im.Data)-8)
	}
	if im.Data[20]&0x0C != 0 {
		t.Fatal("VP8X 里的 EXIF、XMP 标志应该清掉")
	}
	if _, err := webp.Decode(bytes.NewReader(im.Data)); err != nil {
		t.Fatalf("处理后的 WebP 读不出来：%v", err)
	}
	if im.Width != 1 || im.Height != 1 || im.Ext() != "webp" {
		t.Fatalf("%s %d×%d", im.Ext(), im.Width, im.Height)
	}
}

func TestGIFKept(t *testing.T) {
	var b bytes.Buffer
	pal := image.NewPaletted(image.Rect(0, 0, 4, 4), color.Palette{color.Black, color.White})
	_ = gif.EncodeAll(&b, &gif.GIF{Image: []*image.Paletted{pal, pal}, Delay: []int{10, 10}})
	src := append([]byte{}, b.Bytes()...)
	im, err := Process(&b, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(im.Data, src) || im.ContentType() != "image/gif" {
		t.Fatal("GIF 应该原样保存")
	}
}

func TestRejects(t *testing.T) {
	cases := map[string]struct {
		data []byte
		want error
	}{
		"svg":    {[]byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`), ErrFormat},
		"html":   {[]byte(`<html><script>alert(1)</script>`), ErrFormat},
		"空":      {nil, ErrFormat},
		"半个 PNG": {[]byte("\x89PNG\r\n\x1a\n\x00\x00"), ErrBroken},
		"坏 JPEG": {[]byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00}, ErrBroken},
	}
	// 只有 IHDR 的 PNG，声称自己有 30000×30000：不解码就拒绝。
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], 30000)
	binary.BigEndian.PutUint32(ihdr[4:], 30000)
	ihdr[8], ihdr[9] = 8, 6
	bomb := append([]byte("\x89PNG\r\n\x1a\n"), pngChunk("IHDR", ihdr)...)
	cases["像素炸弹"] = struct {
		data []byte
		want error
	}{bomb, ErrPixels}
	for name, c := range cases {
		if _, err := Process(bytes.NewReader(c.data), 1<<20); !errors.Is(err, c.want) {
			t.Errorf("%s：想要 %v，得到 %v", name, c.want, err)
		}
	}
	big := encJPEG(t, halves(64, 64))
	if _, err := Process(bytes.NewReader(big), int64(len(big)-1)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("超过大小限制：%v", err)
	}
}

func TestOrient(t *testing.T) {
	// 3×2 的图，左上角 (0,0) 标成白色，看它转到哪里去。
	m := image.NewRGBA(image.Rect(0, 0, 3, 2))
	m.Set(0, 0, color.White)
	want := map[int]image.Point{1: {0, 0}, 2: {2, 0}, 3: {2, 1}, 4: {0, 1}, 5: {0, 0}, 6: {1, 0}, 7: {1, 2}, 8: {0, 2}}
	for o, p := range want {
		out := orient(m, o)
		w, h := 3, 2
		if o >= 5 {
			w, h = 2, 3
		}
		if out.Bounds().Dx() != w || out.Bounds().Dy() != h {
			t.Fatalf("方向 %d：尺寸 %v", o, out.Bounds())
		}
		if r, _, _, _ := out.At(p.X, p.Y).RGBA(); r != 0xffff {
			t.Errorf("方向 %d：左上角应该转到 %v", o, p)
		}
	}
}

func TestKey(t *testing.T) {
	im := &Image{Data: []byte("x"), Format: "jpeg"}
	k := im.Key(time.Date(2026, 12, 19, 23, 0, 0, 0, time.UTC))
	if !KeyRe.MatchString(k) || !strings.HasPrefix(k, "2026/12/") || !strings.HasSuffix(k, ".jpg") {
		t.Fatalf("路径格式不对：%s", k)
	}
	if ContentType(k) != "image/jpeg" || HashOf(k) != im.Hash() {
		t.Fatal("类型或哈希不对")
	}
	for _, bad := range []string{"../etc/passwd", "2026/12/x.jpg", "2026/12/" + im.Hash() + ".svg", "/2026/12/" + im.Hash() + ".jpg"} {
		if KeyRe.MatchString(bad) {
			t.Errorf("%q 不该通过", bad)
		}
	}
}

func TestLocalStore(t *testing.T) {
	dir := t.TempDir()
	st := Local{Dir: dir}
	key := "2026/12/0123456789abcdef0123456789abcdef.png"
	if u, err := st.Put(context.Background(), key, []byte("png!")); err != nil || u != "/uploads/"+key {
		t.Fatalf("Put = %q, %v", u, err)
	}
	if _, err := st.Put(context.Background(), key, []byte("不会覆盖")); err != nil {
		t.Fatal(err)
	}
	f, err := Open(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(f)
	f.Close()
	if string(b) != "png!" {
		t.Fatalf("内容 %q", b)
	}
	if _, err := st.Put(context.Background(), "../../x.png", nil); err == nil {
		t.Fatal("不合格式的路径应该拒绝")
	}
	for _, bad := range []string{"../../x.png", "/etc/x.png", "2026/12/../../x.png", "2026/12/x.png", ""} {
		if err := WriteFile(dir, bad, []byte("x")); err == nil {
			t.Fatalf("WriteFile 应该拒绝 %q", bad)
		}
	}
	_ = os.WriteFile(filepath.Join(dir, "2026", "12", "notes.txt"), []byte("x"), 0o644)
	var keys []string
	if err := Walk(dir, func(k string, size int64) error { keys = append(keys, k); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || keys[0] != key {
		t.Fatalf("Walk 应该只列出图片：%v", keys)
	}
	if _, err := Open(dir, "2026/12/../../../etc/passwd"); err == nil {
		t.Fatal("不该打开目录外的文件")
	}
	if err := Walk(filepath.Join(dir, "没有"), func(string, int64) error { return nil }); err != nil {
		t.Fatal("目录不存在时不该出错")
	}
}

// AWS 文档里的签名示例（Signature Version 4，S3 的 GET Object 和 PUT Object）。
func TestS3Put(t *testing.T) {
	var got *http.Request
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, body = r, nil
		body, _ = io.ReadAll(r.Body)
		if r.URL.Path == "/pics/2026/12/ffffffffffffffffffffffffffffffff.png" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, "<Error><Code>AccessDenied</Code></Error>")
		}
	}))
	defer srv.Close()
	s := &S3{Endpoint: srv.URL, Region: "auto", Bucket: "pics", AccessKey: "ak", SecretKey: "sk", PublicURL: "https://img.example.com/"}
	key := "2026/12/0123456789abcdef0123456789abcdef.webp"
	if u, err := s.Put(context.Background(), key, []byte("webp!")); err != nil || u != "/uploads/"+key {
		t.Fatalf("Put = %q, %v", u, err)
	}
	if got.Method != "PUT" || got.URL.Path != "/pics/"+key || string(body) != "webp!" {
		t.Fatalf("请求不对：%s %s %q", got.Method, got.URL.Path, body)
	}
	if got.Header.Get("Content-Type") != "image/webp" || got.Header.Get("Cache-Control") != CacheControl {
		t.Fatal("缺少类型或缓存头")
	}
	if a := got.Header.Get("Authorization"); !strings.HasPrefix(a, "AWS4-HMAC-SHA256 Credential=ak/") || !strings.Contains(a, "/auto/s3/aws4_request") {
		t.Fatalf("签名头不对：%s", a)
	}
	if s.URL(key) != "https://img.example.com/"+key {
		t.Fatalf("公开地址不对：%s", s.URL(key))
	}
	_, err := s.Put(context.Background(), "2026/12/ffffffffffffffffffffffffffffffff.png", []byte("x"))
	if err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "AccessDenied") {
		t.Fatalf("对象存储拒绝时应该报错并带上原因：%v", err)
	}
	aws := &S3{Region: "us-west-2", Bucket: "b"}
	if aws.objectURL(key) != "https://b.s3.us-west-2.amazonaws.com/"+key {
		t.Fatalf("AWS 地址不对：%s", aws.objectURL(key))
	}
	vh := &S3{Endpoint: "https://oss.example.com/", VirtualHost: true, Bucket: "b"}
	if vh.objectURL(key) != "https://b.oss.example.com/"+key {
		t.Fatalf("虚拟主机风格地址不对：%s", vh.objectURL(key))
	}
}

// TestHost 模拟一个兰空图床风格的接口：令牌放在请求头里，额外字段 strategy_id，地址在 data.links.url。
func TestHost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" || r.Header.Get("Accept") != "application/json" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"status":false,"message":"Unauthenticated."}`)
			return
		}
		if r.FormValue("strategy_id") == "http" {
			_, _ = io.WriteString(w, `{"status":true,"data":{"links":{"url":"http://img.example.com/i/abc.jpg"}}}`)
			return
		}
		f, fh, err := r.FormFile("file")
		if err != nil || r.FormValue("strategy_id") != "2" {
			_, _ = io.WriteString(w, `{"status":false,"message":"bad form"}`)
			return
		}
		b, _ := io.ReadAll(f)
		if string(b) != "jpeg!" || fh.Header.Get("Content-Type") != "image/jpeg" || !strings.HasSuffix(fh.Filename, ".jpg") {
			_, _ = io.WriteString(w, `{"status":false,"message":"bad file"}`)
			return
		}
		_, _ = io.WriteString(w, `{"status":true,"data":{"links":{"url":"https://img.example.com/i/abc.jpg"}}}`)
	}))
	defer srv.Close()
	hdr, err := ParseHeader("Authorization: Bearer tok")
	if err != nil {
		t.Fatal(err)
	}
	h := &Host{URL: srv.URL, Form: map[string][]string{"strategy_id": {"2"}}, Header: hdr, Result: "data.links.url"}
	key := "2026/12/0123456789abcdef0123456789abcdef.jpg"
	u, err := h.Put(context.Background(), key, []byte("jpeg!"))
	if err != nil || u != "https://img.example.com/i/abc.jpg" {
		t.Fatalf("Put = %q, %v", u, err)
	}
	// 令牌不对：报错里带上图床的原话。
	h.Header = nil
	if _, err := h.Put(context.Background(), key, []byte("jpeg!")); err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "Unauthenticated") {
		t.Fatalf("令牌不对时应该报错：%v", err)
	}
	// 返回 200 但没有地址（很多图床失败时也返回 200）。
	h.Header, h.Form = hdr, nil
	if _, err := h.Put(context.Background(), key, []byte("jpeg!")); err == nil || !strings.Contains(err.Error(), "bad form") {
		t.Fatalf("找不到地址时应该报错：%v", err)
	}

	// http 地址被页面的内容安全策略挡住，显示不出来，不收。
	h.Form = map[string][]string{"strategy_id": {"http"}}
	if _, err := h.Put(context.Background(), key, []byte("jpeg!")); err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("http 地址应该报错：%v", err)
	}

	for in, want := range map[string]string{
		`{"image":{"url":"https://a/b.png"}}`:   "image.url",
		`{"data":[{"link":"https://a/c.png"}]}`: "data.0.link",
		`{"secure_url":"https://a/d.png"}`:      "secure_url",
	} {
		if got, err := pick([]byte(in), want); err != nil || !strings.HasPrefix(got, "https://a/") {
			t.Errorf("pick(%s, %s) = %q, %v", in, want, got, err)
		}
	}
	// 配置里的请求头不能带换行，防止多塞进别的请求头。
	for _, bad := range []string{"no colon", "X-Key: a\r\nX-Evil: 1", "Bad Name: v"} {
		if _, err := ParseHeader(bad); err == nil {
			t.Errorf("ParseHeader(%q) 应该报错", bad)
		}
	}
}

func TestThumb(t *testing.T) {
	// 大 JPEG 缩到框里，比例不变；带的 EXIF 也没了。
	big := insertAfterSOI(encJPEG(t, halves(1920, 1080)), exifSegment(1))
	im, err := Thumb(big, 480, 270)
	if err != nil {
		t.Fatal(err)
	}
	if im.Format != "jpeg" || im.Width != 480 || im.Height != 270 {
		t.Fatalf("得到 %s %d×%d", im.Format, im.Width, im.Height)
	}
	if bytes.Contains(im.Data, []byte("Exif")) {
		t.Fatal("缩略图里还有 EXIF")
	}
	m, err := jpeg.Decode(bytes.NewReader(im.Data))
	if err != nil {
		t.Fatal(err)
	}
	if !near(m.At(10, 100), 220, 20) || !near(m.At(470, 100), 20, 220) {
		t.Fatal("缩小以后左红右蓝没了")
	}

	// 竖的图按高度缩；小图不放大。
	if im, err := Thumb(encJPEG(t, halves(720, 1280)), 480, 270); err != nil || im.Width != 152 || im.Height != 270 {
		t.Fatalf("竖图：%v %+v", err, im)
	}
	if im, err := Thumb(encJPEG(t, halves(320, 180)), 1280, 720); err != nil || im.Width != 320 || im.Height != 180 {
		t.Fatalf("小图：%v %+v", err, im)
	}

	// 透明 PNG 铺上深色底，存成 JPEG。
	clear := image.NewNRGBA(image.Rect(0, 0, 64, 36))
	var pb bytes.Buffer
	if err := png.Encode(&pb, clear); err != nil {
		t.Fatal(err)
	}
	im, err = Thumb(pb.Bytes(), 480, 270)
	if err != nil || im.Format != "jpeg" {
		t.Fatalf("透明 PNG：%v %+v", err, im)
	}
	m, _ = jpeg.Decode(bytes.NewReader(im.Data))
	if r, g, b, _ := m.At(5, 5).RGBA(); r>>8 > 30 || g>>8 > 30 || b>>8 > 40 {
		t.Fatalf("透明的地方是 %d,%d,%d，要深色", r>>8, g>>8, b>>8)
	}

	for name, data := range map[string][]byte{
		"html": []byte("<html>"),
		"svg":  []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`),
		"坏的":   []byte("\xff\xd8\xff\xe0broken"),
	} {
		if _, err := Thumb(data, 480, 270); err == nil {
			t.Errorf("%s：应该报错", name)
		}
	}
}

// 图床让跳转到别的地方时不跟过去：自己填的密钥头（X-API-Key 这类）会被一起带给那边。
func TestHostNoRedirect(t *testing.T) {
	leaked := false
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = true
		_, _ = io.WriteString(w, `{"url":"https://img.example.com/i/abc.jpg"}`)
	}))
	defer other.Close()
	for _, code := range []int{http.StatusFound, http.StatusTemporaryRedirect} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL+"/new?token=1", code)
		}))
		h := &Host{URL: srv.URL, Header: http.Header{"X-Api-Key": {"secret"}}, Result: "url"}
		_, err := h.Put(context.Background(), "2026/12/0123456789abcdef0123456789abcdef.jpg", []byte("jpeg!"))
		srv.Close()
		if leaked {
			t.Fatalf("%d：跟着跳过去了", code)
		}
		if err == nil || !strings.Contains(err.Error(), other.URL+"/new") || strings.Contains(err.Error(), "token") {
			t.Errorf("%d：该说清楚跳到哪里：%v", code, err)
		}
	}
}

func TestCropThumb(t *testing.T) {
	// 上半红、下半蓝的竖图，留下的是靠上的一块；横图裁掉两头。
	tall := image.NewRGBA(image.Rect(0, 0, 720, 4000))
	for y := range 4000 {
		c := color.RGBA{220, 20, 20, 255}
		if y >= 2000 {
			c = color.RGBA{20, 20, 220, 255}
		}
		for x := range 720 {
			tall.Set(x, y, c)
		}
	}
	im, err := CropThumb(encJPEG(t, tall), 480, 270)
	if err != nil || im.Format != "jpeg" || im.Width != 480 || im.Height != 270 {
		t.Fatalf("长截图：%v %+v", err, im)
	}
	m, _ := jpeg.Decode(bytes.NewReader(im.Data))
	if !near(m.At(240, 10), 220, 20) || !near(m.At(240, 260), 220, 20) {
		t.Fatal("长截图应该留下靠上的一块")
	}
	im, err = CropThumb(encJPEG(t, halves(2000, 500)), 480, 270)
	if err != nil || im.Width != 480 || im.Height != 270 {
		t.Fatalf("横幅：%v %+v", err, im)
	}
	m, _ = jpeg.Decode(bytes.NewReader(im.Data))
	if !near(m.At(200, 100), 220, 20) || !near(m.At(280, 100), 20, 220) {
		t.Fatal("横幅应该留下中间的一块")
	}

	// 不够大的不放大，形状还是 16:9；太小的、坏的不做。
	if im, err := CropThumb(encJPEG(t, halves(320, 320)), 480, 270); err != nil || im.Width != 320 || im.Height != 180 {
		t.Fatalf("小图：%v %+v", err, im)
	}
	for _, sz := range [][2]int{{64, 64}, {1200, 60}} {
		if _, err := CropThumb(encJPEG(t, halves(sz[0], sz[1])), 480, 270); !errors.Is(err, ErrSmall) {
			t.Fatalf("%v：%v，要 ErrSmall", sz, err)
		}
	}
	if _, err := CropThumb([]byte("不是图片"), 480, 270); !errors.Is(err, ErrFormat) {
		t.Fatalf("不是图片：%v", err)
	}

	// 透明的地方是浅色。
	var pb bytes.Buffer
	if err := png.Encode(&pb, image.NewNRGBA(image.Rect(0, 0, 200, 200))); err != nil {
		t.Fatal(err)
	}
	if im, err = CropThumb(pb.Bytes(), 480, 270); err != nil {
		t.Fatal(err)
	}
	m, _ = jpeg.Decode(bytes.NewReader(im.Data))
	if !near(m.At(50, 50), 240, 246) {
		t.Fatalf("透明的地方应该是浅色：%v", m.At(50, 50))
	}
}

// 解码库碰到怪图片可能 panic：当成图片坏了，不能带垮整个程序。
func TestBroken(t *testing.T) {
	bad := func() (err error) {
		defer broken(&err)
		var none []byte
		_ = none[len(none)]
		return nil
	}
	if err := bad(); !errors.Is(err, ErrBroken) {
		t.Fatalf("应该算图片坏了：%v", err)
	}
	fine := func() (err error) {
		defer broken(&err)
		return ErrPixels
	}
	if err := fine(); err != ErrPixels {
		t.Fatalf("没有 panic 时照原来的返回：%v", err)
	}
}

func TestFitTile(t *testing.T) {
	for _, tc := range []struct {
		name       string
		w, h       int
		outW, outH int
		err        error
	}{
		{"大图", 1920, 1080, 480, 270, nil},
		{"竖图", 900, 1200, 480, 640, nil},
		{"不放大", 300, 300, 300, 300, nil},
		{"很长的只留上面一段", 500, 1500, 480, 816, nil},
		{"太小", 600, 200, 0, 0, ErrSmall},
		{"长截图", 500, 2100, 0, 0, ErrShape},
		{"横幅", 1600, 400, 0, 0, ErrShape},
	} {
		im, err := FitTile(encJPEG(t, halves(tc.w, tc.h)), 480, 900)
		if !errors.Is(err, tc.err) {
			t.Errorf("%s：%v", tc.name, err)
			continue
		}
		if err != nil {
			continue
		}
		if im.Format != "jpeg" || im.Width != tc.outW || im.Height != tc.outH || im.Moving || len(im.Tone) != 7 || im.Tone[0] != '#' {
			t.Errorf("%s：得到 %s %d×%d %s", tc.name, im.Format, im.Width, im.Height, im.Tone)
		}
		if big := min(tc.w, 900); (im.Big != nil) != (big > 600) || im.Big != nil && im.Big.Width != big {
			t.Errorf("%s：大一号的不对：%+v", tc.name, im.Big)
		}
	}
	if _, err := FitTile([]byte("不是图片"), 480, 900); err == nil {
		t.Error("不是图片也做出来了")
	}
}
