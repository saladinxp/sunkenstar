package markdown

import (
	"slices"
	"testing"
)

func TestImageList(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"没有图", "只有字 [链接](/uploads/a.jpg)", nil},
		{"按顺序", "![](/a.jpg)\n\n字\n\n![说明](https://x.example/b.png) ![](/c.gif)", []string{"/a.jpg", "https://x.example/b.png", "/c.gif"}},
		{"在链接、引用、列表、居中里", "[![](/a.jpg)](https://x.example)\n\n> ![](/b.jpg)\n\n- ![](/c.jpg)\n\n:::center\n![](/d.jpg)\n:::", []string{"/a.jpg", "/b.jpg", "/c.jpg", "/d.jpg"}},
		{"代码里的不算", "`![](/a.jpg)`\n\n```\n![](/b.jpg)\n```", nil},
		{"一句话的剧透", "||![](/a.jpg)|| ![](/b.jpg)", []string{"/b.jpg"}},
		{"整段剧透", ":::spoiler 结局\n![](/a.jpg)\n:::\n\n![](/b.jpg)", []string{"/b.jpg"}},
		{"回复可见", ":::hide\n![](/a.jpg)\n:::", nil},
		{"剧透里套着居中", ":::::spoiler\n:::center\n![](/a.jpg)\n:::\n:::::", nil},
		{"居中里套着剧透", ":::::center\n:::spoiler\n![](/a.jpg)\n:::\n![](/b.jpg)\n:::::", []string{"/b.jpg"}},
		{"空地址", "![]()", nil},
	} {
		if got := Images(tc.src); !slices.Equal(got, tc.want) {
			t.Errorf("%s：得到 %q，要 %q", tc.name, got, tc.want)
		}
	}
}

func TestPics(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"没有图", "只有字 :happy:", nil},
		{"按顺序", "![](/a.jpg)\n\n- ![](/b.jpg)", []string{"/a.jpg", "/b.jpg"}},
		{"引用里的是别人的", "> ![](/a.jpg)\n\n![](/b.jpg)", []string{"/b.jpg"}},
		{"剧透里的不算", "||![](/a.jpg)|| ![](/b.jpg)\n\n:::spoiler\n![](/c.jpg)\n:::", []string{"/b.jpg"}},
		{"有回复可见的，外面的也不算", "![](/a.jpg)\n\n:::hide\n字\n:::", nil},
		{"代码里写着回复可见的不是", "![](/a.jpg)\n\n```\n:::hide\n字\n:::\n```", []string{"/a.jpg"}},
	} {
		if got := Pics(tc.src); !slices.Equal(got, tc.want) {
			t.Errorf("%s：得到 %q，要 %q", tc.name, got, tc.want)
		}
	}
}
