package views

import "testing"

func TestAbsHTML(t *testing.T) {
	const o = "https://f.example.com"
	for _, c := range []struct{ in, want string }{
		{`<a href="/t/1">x</a>`, `<a href="https://f.example.com/t/1">x</a>`},
		{`<a href="/">首页</a>`, `<a href="https://f.example.com/">首页</a>`},
		{`<img src="/uploads/a.png" alt="">`, `<img src="https://f.example.com/uploads/a.png" alt="">`},
		{`<a href="//evil.example/x">`, `<a href="//evil.example/x">`}, // 协议相对地址不动
		{`<a href="https://a.example/">`, `<a href="https://a.example/">`},
		{`<a href="#f2">`, `<a href="#f2">`},
		{`<video controls src="/uploads/v.mp4" poster="/p.jpg">`, `<video controls src="https://f.example.com/uploads/v.mp4" poster="https://f.example.com/p.jpg">`},
	} {
		if got := AbsHTML(c.in, o); got != c.want {
			t.Errorf("AbsHTML(%q) = %q，应为 %q", c.in, got, c.want)
		}
	}
}

func TestFirstImage(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`<p><img class="emoji" src="/static/emoji/a.png" alt=":a:"> <img src="/uploads/b.png" alt=""></p>`, "/uploads/b.png"},
		{`<p><img src="https://img.example/c.jpg?a=1&amp;b=2" alt="c"></p>`, "https://img.example/c.jpg?a=1&b=2"},
		{`<figure class="video"><a class="video-cover" href="x"><img class="video-poster" src="/p.jpg" alt=""></a></figure>`, ""},
		{`<p><span class="spoiler" tabindex="0"><img src="/uploads/secret.png" alt=""></span></p>`, ""},
		{`<details class="spoiler-box"><summary></summary><p><img src="/uploads/secret.png" alt=""></p></details><p><img src="/uploads/ok.png" alt=""></p>`, "/uploads/ok.png"},
		{`<p>暂无图片</p>`, ""},
	} {
		if got := FirstImage(t.Context(), c.in); got != c.want {
			t.Errorf("FirstImage(%q) = %q，应为 %q", c.in, got, c.want)
		}
	}
}

func TestExcerpt(t *testing.T) {
	if got := Excerpt("<p>一二三四五</p><p>六七</p>", 5); got != "一二三四五…" {
		t.Errorf("截断：%q", got)
	}
	if got := Excerpt("<p>a &amp; b</p>", 10); got != "a & b" {
		t.Errorf("不截断：%q", got)
	}
}

func TestPageAbs(t *testing.T) {
	p := Page{Origin: "https://f.example.com"}
	for in, want := range map[string]string{
		"/t/1":                  "https://f.example.com/t/1",
		"https://cdn.example/a": "https://cdn.example/a",
		"//cdn.example/a":       "",
		"javascript:alert(1)":   "",
		"uploads/relative.png":  "",
		"":                      "",
	} {
		if got := p.Abs(in); got != want {
			t.Errorf("Abs(%q) = %q，应为 %q", in, got, want)
		}
	}
}
