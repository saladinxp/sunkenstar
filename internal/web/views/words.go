package views

import (
	"context"
	"strings"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// WordSampleMax 是"试一试"最多试多少字。
const WordSampleMax = 5000

// WordsData 是后台的"敏感词"页。
type WordsData struct {
	Block, Flag, Replace string            // 三个输入框里的字：存着的，或者刚才填了没存上的
	Saved                bool              // 刚保存过
	Errors               map[string]string // block、flag、replace → 文案键
	Sample               string            // "试一试"框里的字
	Result               *forum.WordResult // 试过了才有（没有脚本时整页刷新）
}

// wordList 是一张词表在页面上要用的东西。
type wordList struct {
	Name  string // block、flag、replace
	Text  string
	Count int
}

// wordsLists 按页面上的顺序列出三张词表；个数按保存时的拆法算（空行、重复的不算）。
func (d WordsData) wordsLists() []wordList {
	return []wordList{
		{"block", d.Block, len(forum.WordLines(d.Block))},
		{"flag", d.Flag, len(forum.WordLines(d.Flag))},
		{"replace", d.Replace, len(forum.WordSubLines(d.Replace))},
	}
}

// first 是画在图上的那个词：词表里的第一个，替换表还有换成什么。词表空着时都是空的。
func (l wordList) first() (from, to string) {
	if l.Name == "replace" {
		if subs := forum.WordSubLines(l.Text); len(subs) > 0 {
			return subs[0].From, subs[0].Shown()
		}
		return "", ""
	}
	if words := forum.WordLines(l.Text); len(words) > 0 {
		return words[0], ""
	}
	return "", ""
}

// wordsCount 是词表标题旁边的"12 个"。
func wordsCount(ctx context.Context, n int) string {
	switch n {
	case 0:
		return i18n.T(ctx, "words.count_zero")
	case 1:
		return i18n.T(ctx, "words.count_one")
	}
	return i18n.T(ctx, "words.count", n)
}

// wordsVerdict 是"试一试"的结论：block、flag、replace、clean。
func wordsVerdict(r forum.WordResult) string {
	switch {
	case len(r.Block) > 0:
		return "block"
	case len(r.Flag) > 0:
		return "flag"
	case len(r.Replace) > 0:
		return "replace"
	}
	return "clean"
}

// wordsVerdictNote 是结论下面的一行小字。
func wordsVerdictNote(ctx context.Context, r forum.WordResult) string {
	switch wordsVerdict(r) {
	case "block":
		return i18n.T(ctx, "words.v_block_note", i18n.T(ctx, "err.words_blocked", strings.Join(r.Block, ", ")))
	case "flag":
		return i18n.T(ctx, "words.v_flag_note", strings.Join(r.Flag, ", "))
	case "clean":
		return i18n.T(ctx, "words.v_clean_note")
	}
	return ""
}

// wordHits 是"试一试"命中的一组词。
type wordHits struct {
	Name  string // block、flag、replace
	Words []string
}

// wordsHits 是"试一试"命中的词，按禁止、标记、替换分组，没命中的组不列。
func wordsHits(r forum.WordResult) []wordHits {
	var out []wordHits
	for _, g := range []wordHits{{"block", r.Block}, {"flag", r.Flag}, {"replace", r.Replace}} {
		if len(g.Words) > 0 {
			out = append(out, g)
		}
	}
	return out
}

// autoReportWords 把自动举报的说明（命中的标记词，用", "隔开）拆成一个一个的词。
func autoReportWords(note string) []string { return strings.Split(note, ", ") }
