package views

import (
	"sunkenstar/internal/ent"
)

// boardGroup 是导航和下拉框里的一组版块：同一个分区的放在一起，Section 为 nil 是没有分区的那些。
type boardGroup struct {
	Section *ent.Section
	Boards  []*ent.Board
}

// boardGroups 把版块按分区分组。版块已经按分区排好了（见 forum.Boards），一个版块都看不到的分区不出现。
func boardGroups(bs []*ent.Board, secs []*ent.Section) []boardGroup {
	byID := map[int]*ent.Section{}
	for _, x := range secs {
		byID[x.ID] = x
	}
	var out []boardGroup
	for _, b := range bs {
		x := byID[b.SectionID]
		if n := len(out); n == 0 || out[n-1].Section != x {
			out = append(out, boardGroup{Section: x})
		}
		g := &out[len(out)-1]
		g.Boards = append(g.Boards, b)
	}
	return out
}

func (d ListData) groups() []boardGroup      { return boardGroups(d.Boards, d.Sections) }
func (d NewThreadData) groups() []boardGroup { return boardGroups(d.Boards, d.Sections) }
func (d SearchData) groups() []boardGroup    { return boardGroups(d.Boards, d.Sections) }
func (d ThreadData) groups() []boardGroup    { return boardGroups(d.Boards, d.Sections) }
func (d BoardsData) groups() []boardGroup    { return boardGroups(d.Boards, d.Sections) }

// SectionForm 是后台"分区"里没保存成的那一次：ID 是在改哪个分区，0 是在新建。
type SectionForm struct {
	ID     int
	Name   string
	Pos    string
	Errors map[string]string
}

// boardsIn 是分区里有几个版块。
func (d BoardsData) boardsIn(id int) int {
	n := 0
	for _, b := range d.Boards {
		if b.SectionID == id {
			n++
		}
	}
	return n
}

// secName、secPos 是分区那一行输入框里的值：刚才没保存成的显示填过的。
func (d BoardsData) secName(x *ent.Section) string {
	if d.Section.ID == x.ID {
		return d.Section.Name
	}
	return x.Name
}

func (d BoardsData) secPos(x *ent.Section) string {
	if d.Section.ID == x.ID {
		return d.Section.Pos
	}
	return itoa(x.Position)
}

func (d BoardsData) secErrs(id int) map[string]string {
	if d.Section.ID == id {
		return d.Section.Errors
	}
	return nil
}
