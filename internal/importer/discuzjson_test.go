package importer

import (
	"encoding/json"
	"strings"
	"testing"
)

// 每一种块转成什么样。数据的写法照着 X5.0 的编辑器来。
func TestDiscuzBlocks(t *testing.T) {
	for _, c := range []struct{ name, block, want string }{
		{"标题", `{"type":"header","data":{"text":"小<b>标题</b>","level":2}}`, "## 小**标题**"},
		{"文字", `{"type":"paragraph","data":{"text":"有<b>粗</b>、<i class=\"x\">斜</i>、<a href=\"https://example.com/a?b=1&amp;c=2\">链接</a>和 [b]不是[/b]&nbsp;&lt;x&gt;<br>第二行<mark>亮</mark>"}}`,
			"有**粗**、*斜*、[链接](https://example.com/a?b=1&c=2)和 \\[b\\]不是\\[/b\\] \\<x\\>\n第二行亮"},
		{"清单", `{"type":"list","data":{"style":"ordered","meta":{},"items":[{"content":"一","meta":{},"items":[{"content":"里面","meta":[],"items":[]}]},{"content":"二","meta":{},"items":[]}]}}`, "1. 一\n\n   1. 里面\n2. 二"},
		{"老版清单", `{"type":"list","data":{"style":"unordered","items":["甲","乙"]}}`, "- 甲\n- 乙"},
		{"打勾", `{"type":"list","data":{"style":"checklist","items":[{"content":"做完了","meta":{"checked":true}},{"content":"没做","meta":{"checked":false}}]}}`, "- ☑ 做完了\n- ☐ 没做"},
		{"老版打勾", `{"type":"checklist","data":{"items":[{"text":"做完了","checked":true}]}}`, "- ☑ 做完了"},
		{"引用", `{"type":"quote","data":{"text":"名言","caption":"某人"}}`, "> 名言\n> —— 某人"},
		{"分隔线", `{"type":"delimiter","data":{"style":"star"}}`, "---"},
		{"表格", `{"type":"table","data":{"content":[["名","价"],["苹果","3"]]}}`, "| 名 | 价 |\n| --- | --- |\n| 苹果 | 3 |"},
		{"代码", `{"type":"codeflask","data":{"code":"a[0] = \"[b]\";","language":"js"}}`, "```\na[0] = \"[b]\";\n```"},
		{"代码里写着结束标签", `{"type":"codeflask","data":{"code":"x [/code] [hide]y[/hide]"}}`, "```\nx [/code] [hide]y[/hide]\n```"},
		{"嵌入", `{"type":"embed","data":{"service":"x","source":"https://example.com/v/1","embed":"https://example.com/e/1"}}`, "<https://example.com/v/1>"},
		{"图片", `{"type":"image","data":{"file":{"url":"https://example.com/a.png"},"caption":"说明"}}`, "![](https://example.com/a.png)\n说明"},
		{"分栏", `{"type":"columns","data":{"cols":[{"blocks":[{"type":"paragraph","data":{"text":"左"}}]},{"blocks":[{"type":"paragraph","data":{"text":"右"},"tunes":{"hideTune":{"hide":true}}}]}]}}`, "左\n\n:::hide\n右\n:::"},
		{"不认识的", `{"type":"plugin_x","data":{"text":"留下文字"}}`, "留下文字"},
		{"样子不对的", `{"type":"paragraph","data":{"text":"留下","level":"二"}}`, "留下"},
		{"没藏", `{"type":"paragraph","data":{"text":"字"},"tunes":{"hideTune":{"hide":false},"payTune":{"pay":false,"credits":0}}}`, "字"},
		{"写成数字的", `{"type":"paragraph","data":{"text":"字"},"tunes":{"hideTune":{"hide":1}}}`, ":::hide\n字\n:::"},
		{"一样是空的，另一样开着", `{"type":"paragraph","data":{"text":"字"},"tunes":{"hideTune":[],"payTune":{"pay":true,"credits":5}}}`, ":::hide\n字\n:::"},
		{"直接写成 true", `{"type":"paragraph","data":{"text":"字"},"tunes":{"hideTune":true}}`, ":::hide\n字\n:::"},
		{"都是空的", `{"type":"paragraph","data":{"text":"字"},"tunes":{"hideTune":[],"payTune":null}}`, "字"},
		{"整个是空的", `{"type":"paragraph","data":{"text":"字"},"tunes":[]}`, "字"},
	} {
		in, _ := json.Marshal(`{"blocks":[` + c.block + `]}`)
		src, ok := dzBlocksBBCode(`{"type":"json","editor":"jsonEditor","extend":[],"content":` + string(in) + `}`)
		if !ok {
			t.Errorf("%s：没认出来", c.name)
			continue
		}
		md := strings.NewReplacer(dzBracket, "\\[", dzCodeBracket, "[").Replace((&Converter{}).ToMarkdown(src))
		if md != c.want {
			t.Errorf("%s：\n%q\n应该是\n%q", c.name, md, c.want)
		}
	}
	for _, raw := range []string{"", "null", "[]", "{}", `{"type":"text","editor":"default","content":"{}"}`, `{"type":"json","editor":"jsonEditor","content":"{\"blocks\":[]}"}`, `{"type":"json","content":"坏的"}`} {
		if _, ok := dzBlocksBBCode(raw); ok {
			t.Errorf("%q 不是新编辑器的正文", raw)
		}
	}
}
