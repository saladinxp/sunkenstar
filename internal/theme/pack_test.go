package theme

import (
	"errors"
	"strings"
	"testing"
)

const packHead = "/*\n名字: 深海\n基于: tide\n*/\n"

func TestParsePack(t *testing.T) {
	p, css, err := ParsePack("\ufeff/*\r\n * 名字：深  海\r\n * Base: TIDE\r\n * 作者: 阿猫\u202e\r\n * 版本: 1.2\r\n * 说明: 蓝的\r\n * 网址: https://example.com/a\r\n * 名字: 第二个不算\r\n */\r\n.a { color: red }\r\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "深 海" || p.Base != "tide" || p.Author != "阿猫" || p.Version != "1.2" || p.About != "蓝的" || p.URL != "https://example.com/a" {
		t.Errorf("读出来的：%+v", p)
	}
	if !strings.HasSuffix(css, ".a { color: red }") || strings.Contains(css, "\r") || len(p.ID) != 11 || p.ID[0] != 'x' {
		t.Errorf("%q %s", css, p.ID)
	}
	q, _, err := ParsePack("/* 名字: 深 海\n基于: clean */ .b{}")
	if err != nil || q.ID != p.ID || q.Hash == p.Hash {
		t.Errorf("同一个名字要是同一个编号、内容变了版本号要变：%+v %v", q, err)
	}
	for in, want := range map[string]error{
		"":                           ErrPackHead,
		".a{}":                       ErrPackHead,
		"/* 名字: x\n基于: clean":        ErrPackHead,
		"/* 基于: clean */":            ErrPackHead,
		"/* 名字: x */":                ErrPackBase,
		"/* 名字: x\n基于: 简约 */":        ErrPackBase,
		"/* 名字: x\n基于: clean */\xff": ErrPackText,
		packHead + strings.Repeat("a", MaxPackCSS): ErrPackLong,
	} {
		if _, _, err := ParsePack(in); !errors.Is(err, want) {
			t.Errorf("%.40q：%v，应为 %v", in, err, want)
		}
	}
	if p, _, err := ParsePack("/* 名字: x\n基于: clean\n网址: javascript:alert(1) */"); err != nil || p.URL != "" {
		t.Errorf("网址只收 http(s)：%+v %v", p, err)
	}
}

func TestSamplePack(t *testing.T) {
	p, _, err := ParsePack(SamplePack)
	if err != nil || p.Name != "纸页" || p.Base != "clean" {
		t.Fatalf("样板要能直接装：%+v %v", p, err)
	}
}

// 引用别的网站的一律不收，怎么写都绕不过去；data: 和本站的地址可以。
func TestPackOutside(t *testing.T) {
	for _, css := range []string{
		`a{background:url(https://evil.example/x)}`,
		`a{background:url("//evil.example/x")}`,
		`a{background:url( 'HTTP:evil.example' )}`,
		`@import "https://evil.example/x.css";`,
		`a{background:image-set("https://evil.example/x" 1x)}`,
		`a{background:u\72l(\68ttps://evil.example/x)}`,
		`a{background:url("\68\74\74\70\73\3a\2f\2f evil.example")}`,
		`a{background:url("ht\
tps:/\
/evil.example")}`,
		`a{background:url("/\a /evil.example")}`,
		"a{background:url(\"/\t/evil.example\")}",
		`a{background:url("/\9/evil.example")}`,
		"a{background:url(\"/\\\f/evil.example\")}",
		"a{background:url(\"/\\\r/evil.example\")}",
		"a{background:url(\"/\\\r\n/evil.example\")}",
		"a{background:url(\"ht\\\ftps:evil.example\")}",
		"a{background:url(\"/\\a\f/evil.example\")}",
		`a{background:url(\\\\evil.example)}`,
		`a{background:url("/\5c evil.example")}`,
		`a{content:"/*";background:url(https://evil.example/x);content:"*/"}`,
		`a{background:url(/*);background:url(//evil.example)}/**/`,
		`a{background:url(data:image/png;base64,AAAA);background:url(//evil.example)}`,
		`a{background:url("//www.w3.org/2000/svg")}`,
		`a{background:url(http://www.w3.org/2000/svg)}`,
		`/* 看 https://example.com */`,
		`a{background:url("data:image/svg+xml,<svg xmlns='http://www.w3.org/2000/svg'><image href='https://evil.example'/></svg>")}`,
	} {
		if _, _, err := ParsePack(packHead + css); !errors.Is(err, ErrPackLink) {
			t.Errorf("没拦下来：%s（%v）", css, err)
		}
	}
	for _, css := range []string{
		`a{background:url(/uploads/2026/12/aa.webp)}`,
		`a{background:url("data:image/png;base64,iVBOR//w0KG/+=")}`,
		`a{background:url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24'/%3E")}`,
		`a{background:url('data:image/svg+xml,<svg xmlns="http://www.w3.org/2000/svg"/>')}`,
		`a::before{content:"\201C"}  .grid{grid-area:1 / 2 / 3 / 4}`,
		`a[href^="http"]{color:red} .a\:b{color:red}`,
		"/* 一 */\n/* 二 *//* 三 */\t.a{}\n\n/* 四 */",
	} {
		if _, _, err := ParsePack(packHead + css); err != nil {
			t.Errorf("不该拦：%s（%v）", css, err)
		}
	}
}
