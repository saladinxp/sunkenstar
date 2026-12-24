package views

import (
	"context"
	"strconv"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// MoveData 是拆帖、并帖那一页（见 forum/moveposts.go）。
type MoveData struct {
	Thread   *ent.Thread
	Posts    []*ent.Post // 能挑的楼层：没删的，1 楼不算
	Page     int
	Pages    int
	Boards   []*ent.Board
	Sections []*ent.Section
	Viewer   Viewer

	Floors  string       // 填的楼层
	Picked  map[int]bool // 勾上的
	Old     bool         // 挪到已有的帖子
	Title   string
	BoardID int
	To      string // 帖子的地址或者编号

	// 要挪到、并到已有的帖子时先认一下是不是它，点了才动。
	Target *ent.Thread
	Merge  bool // 是把整个帖子并过去
	Count  int  // 挪几层

	Errors map[string]string
}

func (d MoveData) groups() []boardGroup { return boardGroups(d.Boards, d.Sections) }

func moveURL(threadID int) string { return "/t/" + strconv.Itoa(threadID) + "/move" }

// moveFloorURL 是楼层上"挪走"的地址，那一层已经勾好了。
func moveFloorURL(threadID, floor int) string {
	return moveURL(threadID) + "?floors=" + strconv.Itoa(floor)
}

func movePageURL(threadID, page int) string { return moveURL(threadID) + "?page=" + strconv.Itoa(page) }

func movePrev(d MoveData) string {
	if d.Page > 1 {
		return movePageURL(d.Thread.ID, d.Page-1)
	}
	return ""
}

func moveNext(d MoveData) string {
	if d.Page < d.Pages {
		return movePageURL(d.Thread.ID, d.Page+1)
	}
	return ""
}

// PostURL 是一层楼不变的地址：以后挪到别的帖子去了也找得到。
func PostURL(postID int) string { return "/p/" + strconv.Itoa(postID) }

// MovedMarks 是帖子页上挪走、挪来的楼层要写的东西。
type MovedMarks struct {
	To   map[int]MovedRun       // 空位（楼层 ID）→ 从这一行起连着的几层挪到了哪里
	Skip map[int]bool           // 已经写在上一行里的空位
	From map[int]forum.MovedRef // 楼层 ID → 从哪里挪来的，连着的几层只写在第一层上
}

// MovedRun 是连着的一段挪走的楼层。
type MovedRun struct {
	forum.MovedRef
	PostID     int // 第一层挪过去以后的楼层 ID
	First, End int // 原来的楼层号
}

// MarkMoved 把这一页的楼层里挪走的连成一段一段、挪来的标在第一层上。to、from 见 forum.MovedTo、MovedFrom。
func MarkMoved(posts []*ent.Post, to, from map[int]forum.MovedRef) MovedMarks {
	m := MovedMarks{To: map[int]MovedRun{}, Skip: map[int]bool{}, From: map[int]forum.MovedRef{}}
	head, came := 0, 0 // 上一行是空位时，那一段第一行的楼层 ID；上一层是从哪个主题挪来的
	for _, p := range posts {
		if forum.Vacant(p) {
			came = 0
			ref := to[*p.MovedTo]
			if run, ok := m.To[head]; ok && run.ThreadID == ref.ThreadID && run.End == p.Floor-1 {
				run.End = p.Floor
				m.To[head], m.Skip[p.ID] = run, true
				continue
			}
			head = p.ID
			m.To[head] = MovedRun{MovedRef: ref, PostID: *p.MovedTo, First: p.Floor, End: p.Floor}
			continue
		}
		head = 0
		if p.MovedFrom == nil {
			came = 0
			continue
		}
		if ref, ok := from[*p.MovedFrom]; ok && *p.MovedFrom != came {
			m.From[p.ID] = ref
		}
		came = *p.MovedFrom
	}
	return m
}

func movedWhat(ctx context.Context, r MovedRun) string {
	if r.First == r.End {
		return i18n.T(ctx, "moved.one", r.First)
	}
	return i18n.T(ctx, "moved.many", r.First, r.End)
}

// canMove 表示楼层上放"挪走"。
func (v Viewer) canMove(t *ent.Thread, p *ent.Post) bool {
	return p.Floor > 1 && p.DeletedAt == nil && v.canSplit(t)
}

// canSplit 表示"版务"里放"拆帖、并帖"。匿名主题不能拆也不能并。
func (v Viewer) canSplit(t *ent.Thread) bool {
	return t.DeletedAt == nil && !t.Anonymous && v.modIn(t)
}

// toErr、toValue：两个表单都有"哪个帖子"这一栏，填错的只写在提交的那个上面。
func (d MoveData) toErr(ctx context.Context, merge bool) string {
	if d.Merge != merge {
		return ""
	}
	return errText(ctx, d.Errors, "to")
}

func (d MoveData) toValue(merge bool) string {
	if d.Merge != merge {
		return ""
	}
	return d.To
}

func threadPath(id int) string { return "/t/" + strconv.Itoa(id) }

func authorNameIn(ctx context.Context, t *ent.Thread) string {
	return who(ctx, t, t.Edges.Author).Name
}

// moveExcerpt 是挑楼层时看的一小段，只有图片、代码的写成标记。
func moveExcerpt(ctx context.Context, p *ent.Post) string {
	return forum.NotifyExcerpt(forum.ShowRolls(p.Body, p.BodyHTML), 80, quoteLabels(ctx))
}
