package web_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/ent"
)

// shopPost 交一次商城后台那张带图的表单。file 为 nil 就和没选图时浏览器发的一样，那一段是空的。
func (e *env) shopPost(c *http.Client, path string, file []byte, kv ...string) (*http.Response, string) {
	e.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	n := len(kv) / 2 * 2
	for i := 0; i < n; i += 2 { // 页面上图在中间：前一半在图前面，后一半在图后面
		if i == n/4*2 {
			fw, _ := mw.CreateFormFile("image", map[bool]string{true: "", false: "a.png"}[file == nil])
			fw.Write(file)
		}
		mw.WriteField(kv[i], kv[i+1])
	}
	mw.Close()
	req, _ := http.NewRequest("POST", e.srv.URL+"/admin/plugins/shop/items"+path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	res, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	var out bytes.Buffer
	out.ReadFrom(res.Body)
	return res, out.String()
}

// shopArtPNG 是一张 w×h 的图：左边红的，clear 时右边是透明的。
func shopArtPNG(t *testing.T, w, h int, clear bool) []byte {
	t.Helper()
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			switch {
			case x < w/2 || y == 0:
				m.Set(x, y, color.NRGBA{200, 30, 30, 255})
			case !clear:
				m.Set(x, y, color.NRGBA{30, 30, 200, 255})
			}
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestShopPic(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin, cat := regUser(t, e, "站长"), regUser(t, e, "阿猫")
	icon, photo := shopArtPNG(t, 200, 200, true), shopArtPNG(t, 300, 200, false)
	res, _ := e.do(admin, "POST", "/admin/plugins/shop/toggle", url.Values{"on": {"1"}}, nil)
	expect(t, res, 303)

	// 用户传不了
	res, _ = e.shopPost(cat, "", icon, "kind", "manual", "name", "偷偷的", "price", "1", "pic", "none")
	expect(t, res, 403)
	if n := e.svc.DB().ShopItem.Query().CountX(ctx) + e.svc.DB().Upload.Query().CountX(ctx); n != 0 {
		t.Fatal("用户交的不该留下东西", n)
	}

	// 上架的时候就带图。没有脚本时 pic 还是 none，看图自己定放哪
	res, _ = e.shopPost(admin, "", icon, "kind", "manual", "pic", "none", "name", "药水", "about", "喝下去", "price", "50", "stock", "5")
	expect(t, res, 303)
	it := e.svc.DB().ShopItem.Query().OnlyX(ctx)
	if it.Name != "药水" || it.About != "喝下去" || it.Price != 50 || !strings.HasSuffix(it.Image, ".png") || it.ImageFull {
		t.Fatalf("透明底的该放中间，图后面的也要收到：%+v", it)
	}
	first := it.Image
	res, _ = e.do(cat, "GET", first, nil, nil)
	expect(t, res, 200)
	_, html := e.do(cat, "GET", "/shop", nil, nil)
	contains(t, "商城里是新图", html, `src="`+first+`"`)
	_, html = e.do(admin, "GET", "/admin/plugins/shop", nil, nil)
	contains(t, "后台也是", html, `src="`+first+`"`, `enctype="multipart/form-data"`, `value="icon" checked`)

	path := "/" + strconv.Itoa(it.ID)
	save := func(what string, file []byte, wantFull bool, kv ...string) *ent.ShopItem {
		t.Helper()
		res, _ := e.shopPost(admin, path, file, append(kv, "name", "药水", "price", "50")...)
		expect(t, res, 303)
		it := e.svc.DB().ShopItem.GetX(ctx, it.ID)
		if it.ImageFull != wantFull {
			t.Fatalf("%s：铺满该是 %v：%+v", what, wantFull, it)
		}
		return it
	}
	// 没换图：照样留着；只换放法
	if x := save("没动图", nil, false, "pic", "icon"); x.Image != first {
		t.Fatal("没动图，图却变了", x.Image)
	}
	if x := save("铺满", nil, true, "pic", "full"); x.Image != first {
		t.Fatal("只换放法，图却变了", x.Image)
	}
	// 换成照片：没有脚本的自动铺满，页面上点过的照点的
	second := save("照片", photo, true, "pic", "icon").Image
	if second == first || !strings.HasSuffix(second, ".jpg") {
		t.Fatal("照片存成 JPEG", second)
	}
	save("照片放中间", photo, false, "pic", "icon", "picked", "1")
	save("图标铺满", icon, true, "pic", "full", "picked", "1")
	// 不带 pic 的老表单：图不动
	res, _ = e.do(admin, "POST", "/admin/plugins/shop/items"+path, url.Values{"name": {"药水"}, "price": {"60"}}, nil)
	expect(t, res, 303)
	if x := e.svc.DB().ShopItem.GetX(ctx, it.ID); x.Image != first || !x.ImageFull || x.Price != 60 {
		t.Fatalf("没说图的事就别动它：%+v", x)
	}
	// 选了图又点回自带的：不存那张图
	n := e.svc.DB().Upload.Query().CountX(ctx)
	if x := save("自带的", shopArtPNG(t, 90, 90, true), false, "pic", "none", "picked", "1"); x.Image != "" || e.svc.DB().Upload.Query().CountX(ctx) != n {
		t.Fatal("点回自带的，图不该存", x.Image)
	}

	// 图不行：别的都没存，填的字还在，图后面填的也在
	big := append(append([]byte(nil), icon...), make([]byte, 11<<20)...)
	for _, c := range []struct {
		what   string
		file   []byte
		status int
		msg    string
	}{{"不是图片", []byte("not an image"), 415, "只能上传"}, {"太大", big, 413, "MB"}} {
		res, html = e.shopPost(admin, path, c.file, "pic", "none", "name", "新名字", "about", "图后面的说明", "price", "70")
		expect(t, res, c.status)
		contains(t, c.what, html, c.msg, `value="新名字"`, "图后面的说明", `value="70"`)
		if x := e.svc.DB().ShopItem.GetX(ctx, it.ID); x.Name != "药水" || x.Price != 60-10 {
			t.Fatalf("%s：不该存进去：%+v", c.what, x)
		}
	}
	// 图行、别的填错了：说一声图要重新选
	res, html = e.shopPost(admin, path, icon, "pic", "none", "name", "", "price", "70")
	expect(t, res, 422)
	contains(t, "图要重选", html, "图片未保存")
	res, _ = e.shopPost(admin, "/9999", icon, "pic", "none", "name", "没有这件", "price", "70")
	expect(t, res, 404)

	// 订单上也看得到图；东西删了，订单还在
	save("放回去", icon, false, "pic", "none")
	me := mustUser(t, e, "阿猫")
	if err := e.svc.DB().User.UpdateOneID(me.ID).SetCoins(100).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	_, html = e.do(cat, "GET", "/shop", nil, nil)
	key := shopKeyRe.FindStringSubmatch(html)
	if key == nil {
		t.Fatal("没有换的按钮")
	}
	res, _ = e.do(cat, "POST", "/shop/"+strconv.Itoa(it.ID), url.Values{"key": {key[1]}}, nil)
	expect(t, res, 303)
	_, html = e.do(admin, "GET", "/admin/plugins/shop/orders", nil, nil)
	contains(t, "订单上有图", html, `src="`+first+`"`, "药水")
	res, _ = e.do(admin, "POST", "/admin/plugins/shop/items"+path+"/delete", nil, nil)
	expect(t, res, 303)
	res, html = e.do(admin, "GET", "/admin/plugins/shop/orders", nil, nil)
	expect(t, res, 200)
	contains(t, "删了还看得到订单", html, "药水")
	notContains(t, "图案换成自带的", html, first)
}
