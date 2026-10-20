package markdown

import (
	"bytes"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	"sunkenstar/internal/video"
)

// 视频链接：正文最外层的段落里，一个视频网站的地址单独占一行时，这一行换成播放器。
// 只认直接贴的地址：写成 [文字](地址) 的还是链接，想只放个链接时可以这么写（和 Discourse 一样）。
// 夹在句子中间的地址、引用和列表里的地址也还是链接，引用别人的视频帖时不会再嵌一个播放器。
//
// 播放器先只是一张"封面"：一个指向原视频的链接，带着播放器地址。读者点了才由 app.js 换成 iframe，
// 打开帖子的时候不连视频网站，也就不会被它们记下来；没开 JS 时点了在新标签页里打开原视频。
// 直链（.mp4 这类）用浏览器自带的 <video>，preload="none"，同样点了才开始下载。

// KindVideo 是视频块的节点类型。
var KindVideo = ast.NewNodeKind("Video")

// VideoBlock 是单独一行的视频链接换成的块。
type VideoBlock struct {
	ast.BaseBlock
	Video video.Video
}

func (n *VideoBlock) Kind() ast.NodeKind { return KindVideo }

func (n *VideoBlock) Dump(src []byte, level int) {
	ast.DumpHelper(n, src, level, map[string]string{"URL": n.Video.URL}, nil)
}

// videoLines 把单独一行的视频链接从段落里拆出来，换成 VideoBlock。
type videoLines struct{}

func (videoLines) Transform(doc *ast.Document, reader text.Reader, _ parser.Context) {
	src := reader.Source()
	for _, p := range topParagraphs(doc) {
		splitLines(doc, p, src, func(nodes []ast.Node) ast.Node {
			if v, ok := lineVideo(nodes, src); ok {
				return &VideoBlock{Video: v}
			}
			return nil
		})
	}
}

// topParagraphs 是正文最外层的段落（引用、列表里的不算）。
func topParagraphs(doc *ast.Document) []*ast.Paragraph {
	var paras []*ast.Paragraph
	for c := doc.FirstChild(); c != nil; c = c.NextSibling() {
		if p, ok := c.(*ast.Paragraph); ok {
			paras = append(paras, p)
		}
	}
	return paras
}

// line 是段落里的一行：几个行内节点，最后一个是带换行标记的文字（最后一行没有）。
type line struct {
	nodes []ast.Node
	block ast.Node
}

// splitLines 把段落按行过一遍，conv 把某一行换成一个块（不换时返回 nil）。
// 有行被换掉时，这些块前后的文字各成一段，按原来的顺序放回去。视频和骰子都这么拆。
func splitLines(doc *ast.Document, p *ast.Paragraph, src []byte, conv func(nodes []ast.Node) ast.Node) {
	var lines []line
	var cur line
	found := false
	for c := p.FirstChild(); c != nil; c = c.NextSibling() {
		cur.nodes = append(cur.nodes, c)
		if t, ok := c.(*ast.Text); ok && (t.SoftLineBreak() || t.HardLineBreak()) {
			lines = append(lines, cur)
			cur = line{}
		}
	}
	if len(cur.nodes) > 0 {
		lines = append(lines, cur)
	}
	for i := range lines {
		if b := conv(lines[i].nodes); b != nil {
			lines[i].block = b
			found = true
		}
	}
	if !found {
		return
	}

	var blocks []ast.Node
	var para *ast.Paragraph
	flush := func() {
		if para == nil {
			return
		}
		// 段落最后一行后面的换行去掉，不然末尾会多一个 <br>
		if t, ok := para.LastChild().(*ast.Text); ok {
			t.SetSoftLineBreak(false)
			t.SetHardLineBreak(false)
		}
		if !blank(para, src) {
			blocks = append(blocks, para)
		}
		para = nil
	}
	for _, l := range lines {
		if l.block != nil {
			flush()
			blocks = append(blocks, l.block)
			continue
		}
		if para == nil {
			para = ast.NewParagraph()
		}
		for _, n := range l.nodes {
			p.RemoveChild(p, n)
			para.AppendChild(para, n)
		}
	}
	flush()
	for _, b := range blocks {
		doc.InsertBefore(doc, p, b)
	}
	doc.RemoveChild(doc, p)
}

// lineVideo 看一行是不是只有一个直接贴的视频地址（前后可以有空白）。
func lineVideo(nodes []ast.Node, src []byte) (video.Video, bool) {
	var dest string
	links := 0
	for _, n := range nodes {
		switch n := n.(type) {
		case *ast.Text:
			if len(bytes.TrimSpace(n.Value(src))) > 0 {
				return video.Video{}, false
			}
		case *ast.AutoLink:
			if n.AutoLinkType != ast.AutoLinkURL {
				return video.Video{}, false
			}
			dest = string(n.URL(src))
			links++
		default:
			return video.Video{}, false
		}
	}
	if links != 1 {
		return video.Video{}, false
	}
	return video.Parse(dest)
}

// blank 是段落里只剩空白的情况（视频行前面只有一个空行之类）。
func blank(p *ast.Paragraph, src []byte) bool {
	for c := p.FirstChild(); c != nil; c = c.NextSibling() {
		t, ok := c.(*ast.Text)
		if !ok || len(bytes.TrimSpace(t.Value(src))) > 0 {
			return false
		}
	}
	return true
}

// videoRenderer 输出视频块。
type videoRenderer struct{}

func (videoRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(KindVideo, func(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			_, _ = w.WriteString(VideoHTML(n.(*VideoBlock).Video))
			_ = w.WriteByte('\n')
		}
		return ast.WalkSkipChildren, nil
	})
}

// VideoHTML 是一个视频的"封面"。帖子页标题下面的大播放器也用它，所以导出。
// 里面没有要翻译的字：存进数据库的正文换了界面语言也照样能用，"点一下播放"这类提示由 CSS 画。
func VideoHTML(v video.Video) string { return VideoPosterHTML(v, "") }

// VideoPosterHTML 和 VideoHTML 一样，再在封面上铺一张图（poster，本站存的视频封面）。
// 帖子页标题下面的大播放器用它。
func VideoPosterHTML(v video.Video, poster string) string {
	var b strings.Builder
	cls := "video"
	if v.Tall {
		cls += " video-tall"
	}
	if v.Site == video.File {
		b.WriteString(`<figure class="video video-file"><video controls preload="none" src="`)
		b.Write(util.EscapeHTML([]byte(v.URL)))
		b.WriteString(`"></video></figure>`)
		return b.String()
	}
	b.WriteString(`<figure class="` + cls + `" data-site="` + string(v.Site) + `">`)
	b.WriteString(`<a class="video-cover" href="`)
	b.Write(util.EscapeHTML([]byte(v.URL)))
	b.WriteString(`" data-embed="`)
	b.Write(util.EscapeHTML([]byte(v.Embed(true))))
	b.WriteString(`" target="_blank" rel="` + linkRel + `">`)
	if poster != "" {
		b.WriteString(`<img class="video-poster" src="`)
		b.Write(util.EscapeHTML([]byte(poster)))
		b.WriteString(`" alt="" decoding="async">`)
	}
	b.WriteString(`<span class="video-play" aria-hidden="true"></span>`)
	b.WriteString(`<span class="video-host">`)
	b.Write(util.EscapeHTML([]byte(v.Host())))
	b.WriteString(`</span></a></figure>`)
	return b.String()
}

// FirstVideo 是正文里第一个变成播放器的视频（规范化以后的地址）；没有时返回空。
// 发帖、改 1 楼时用它判断是不是视频帖。
func FirstVideo(src string) string {
	doc := md.Parser().Parse(text.NewReader([]byte(src)))
	for c := doc.FirstChild(); c != nil; c = c.NextSibling() {
		if v, ok := c.(*VideoBlock); ok {
			return v.Video.URL
		}
	}
	return ""
}

// StripFirstVideo 去掉渲染好的正文里的第一个视频（帖子页把它放大放在标题下面了）。
// 只认 VideoHTML 写出来的样子；正文里只剩空白时返回空。
func StripFirstVideo(html string) string {
	i := strings.Index(html, `<figure class="video`)
	if i < 0 {
		return html
	}
	j := strings.Index(html[i:], "</figure>")
	if j < 0 {
		return html
	}
	out := html[:i] + strings.TrimPrefix(html[i+j+len("</figure>"):], "\n")
	if strings.TrimSpace(out) == "" {
		return ""
	}
	return out
}
