package importer

import "strings"

// 写成 Markdown 以前先把标签树整理一遍。BBCode 的标签怎么套、怎么挨着都行，Markdown 的记号不行：
// 两段挨着的粗体写出来是 **甲****乙**，中间四个星号会原样显示；粗体里面包着列表、引用，记号和块的开头混在一起，两边都不认。

// marks 是写成一对记号的标签，值是记号。
var marks = map[string]string{"b": "**", "strong": "**", "i": "*", "em": "*", "s": "~~", "strike": "~~", "del": "~~"}

// blockTags 是写出来占整块的标签，记号里面放不下。
var blockTags = map[string]bool{
	"quote": true, "list": true, "*": true, "code": true, "php": true, "table": true, "tr": true, "td": true, "th": true, "hr": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true, "hide": true,
	"media": true, "flash": true, "video": true, "audio": true, "youtube": true, "swf": true,
}

// bare 是写出来什么都不留、只剩里面内容的标签：颜色、字号、字体这些。
func bare(tag string) bool {
	return tag != "" && marks[tag] == "" && !blockTags[tag] && !lineTags[tag] && !rawTags[tag] && !voidTags[tag] && tag != "url" && tag != "email"
}

// simplify 整理 n 里面的标签：只剩内容的拆掉；同一种记号套了两层的、链接里面又有链接的、隐藏里面又有隐藏的，去掉里面那层；挨着的同一种记号并成一段。
// on 是外面已经有的记号，"url" 表示在链接里，"hide" 表示在隐藏的内容里。顺便记下里面有没有占整块的。
func simplify(n *node, on map[string]bool) {
	kids := n.kids
	n.kids = nil
	var add func(to *node, k *node)
	add = func(to *node, k *node) {
		to.blocky = to.blocky || k.blocky
		if l := len(to.kids); l > 0 {
			last := to.kids[l-1]
			switch {
			case k.tag == "" && last.tag == "":
				to.kids[l-1] = &node{text: last.text + k.text}
				return
			case marks[k.tag] != "" && marks[k.tag] == marks[last.tag]:
				for _, kk := range k.kids {
					add(last, kk)
				}
				return
			}
		}
		to.kids = append(to.kids, k)
	}
	for _, k := range kids {
		key := marks[k.tag]
		switch k.tag {
		case "url", "email":
			key = "url"
		case "hide":
			key = "hide"
		}
		drop := bare(k.tag) || key != "" && on[key]
		if key != "" && !on[key] {
			on[key] = true
			simplify(k, on)
			delete(on, key)
		} else {
			simplify(k, on)
		}
		if drop {
			for _, kk := range k.kids {
				add(n, kk)
			}
			continue
		}
		if marks[k.tag] != "" && len(k.kids) == 0 {
			continue
		}
		k.blocky = k.blocky || blockTags[k.tag] || lineTags[k.tag]
		add(n, k)
	}
}

// spread 把包着整块内容的记号挪到块的里面去：[b]甲[list][*]乙[/list][/b] 变成 [b]甲[/b][list][*][b]乙[/b][/list]。
func spread(n *node) {
	var out []*node
	for _, k := range n.kids {
		if !k.blocky {
			if marks[k.tag] != "" {
				out = append(out, byLine(k)...)
			} else {
				out = append(out, k)
			}
			continue
		}
		spread(k)
		if marks[k.tag] != "" {
			out = append(out, push(k.tag, k.kids)...)
		} else {
			out = append(out, k)
		}
	}
	n.kids = out
}

// push 给 kids 里的文字包上 tag；占整块的不包，包它里面的。代码、视频这些不用包。
func push(tag string, kids []*node) []*node {
	var out, run []*node
	flush := func() {
		if len(run) > 0 {
			out = append(out, byLine(&node{tag: tag, kids: run})...)
			run = nil
		}
	}
	for _, k := range kids {
		if !k.blocky {
			run = append(run, k)
			continue
		}
		flush()
		switch {
		case k.tag == "table" || k.tag == "tr" || k.tag == "list":
			for _, kk := range k.kids { // 格子、列表项之间的空白不用管
				if kk.blocky {
					kk.kids = push(tag, kk.kids)
				}
			}
		case rawTags[k.tag] || k.tag == "hr" || oneLineHead[k.tag] && marks[tag] == "**": // 标题本来就是粗的
		default:
			k.kids = push(tag, k.kids)
		}
		out = append(out, k)
	}
	flush()
	return out
}

// byLine 把有换行的记号一行一行分开包，和编辑器写出来的一样：[文字]{b} 这种写法不能跨行。
func byLine(n *node) []*node {
	var out []*node
	for i, kids := range splitLines(n.kids) {
		if i > 0 {
			out = append(out, &node{text: "\n"})
		}
		if len(kids) > 0 {
			out = append(out, &node{tag: n.tag, kids: kids})
		}
	}
	return out
}

func splitLines(kids []*node) [][]*node {
	lines := [][]*node{nil}
	put := func(k *node) { lines[len(lines)-1] = append(lines[len(lines)-1], k) }
	for _, k := range kids {
		switch {
		case k.tag == "":
			for i, t := range strings.Split(k.text, "\n") {
				if i > 0 {
					lines = append(lines, nil)
				}
				if t != "" {
					put(&node{text: t})
				}
			}
		case marks[k.tag] != "":
			for i, in := range splitLines(k.kids) {
				if i > 0 {
					lines = append(lines, nil)
				}
				if len(in) > 0 {
					put(&node{tag: k.tag, kids: in})
				}
			}
		default:
			put(k)
		}
	}
	return lines
}

var oneLineHead = map[string]bool{"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true}
