package forum

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/thread"
)

// 版块标签：站长给版块定好一组（"电影""剧集""动漫"），发帖时选一个，版块页上点一下只看那一类。
//
//   - 标签是版块自己的，存在 boards.tags 里（JSON）。列表本来就带着版块，显示标签不用再查一次；
//   - 主题记的是编号（threads.tag，0 是没有），改名、换顺序不用动帖子；
//   - 删掉的编号不会再用。帖子上记着的不去清（大版块要改几万行），找不到的就当没有标签；
//   - 主题移到别的版块时，那边有同名的标签就换成它，没有就不带标签。

const (
	MaxBoardTags = 20 // 一个版块最多几个标签
	MaxTagName   = 20 // 标签名最多几个字
)

// BoardTag 是一个标签。
type BoardTag struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// BoardTags 是一个版块的标签。
type BoardTags struct {
	Next int        `json:"next"`           // 下一个新标签的编号
	Must bool       `json:"must,omitempty"` // 发帖必须选一个
	List []BoardTag `json:"list"`           // 按显示的顺序
}

// TagsOf 是版块 b 的标签，没有时是零值。
func TagsOf(b *ent.Board) BoardTags {
	var ts BoardTags
	if b != nil && b.Tags != "" {
		if err := json.Unmarshal([]byte(b.Tags), &ts); err != nil {
			return BoardTags{}
		}
	}
	return ts
}

// Find 按编号找标签。
func (ts BoardTags) Find(id int) (BoardTag, bool) {
	i := slices.IndexFunc(ts.List, func(t BoardTag) bool { return t.ID == id })
	if id <= 0 || i < 0 {
		return BoardTag{}, false
	}
	return ts.List[i], true
}

// Named 按名字找标签，不分大小写。
func (ts BoardTags) Named(name string) (BoardTag, bool) {
	name = strings.Join(strings.Fields(name), " ")
	i := slices.IndexFunc(ts.List, func(t BoardTag) bool { return strings.EqualFold(t.Name, name) })
	if i < 0 {
		return BoardTag{}, false
	}
	return ts.List[i], true
}

// TagOf 是主题的标签。没有标签、标签已经删掉了、没带着版块读出来的，都是 false。
func TagOf(t *ent.Thread) (BoardTag, bool) {
	if t.Tag <= 0 {
		return BoardTag{}, false
	}
	return TagsOf(t.Edges.Board).Find(t.Tag)
}

// TagsInput 是改标签时填的：按显示的顺序，没有写在里面的旧标签就是删掉。
type TagsInput struct {
	Must bool
	List []BoardTag // ID 是 0 的是新加的；名字和旧标签一样的当作那一个
}

// apply 检查填的标签，配上编号。cur 是现在的标签。
func (in TagsInput) apply(cur BoardTags) (BoardTags, FormError) {
	out := BoardTags{Next: max(cur.Next, 1)}
	for _, t := range cur.List {
		out.Next = max(out.Next, t.ID+1)
	}
	var list []BoardTag
	kept := map[int]bool{} // 留着的旧标签
	for _, t := range in.List {
		t.Name = strings.Join(strings.Fields(t.Name), " ")
		if t.Name == "" {
			continue
		}
		if _, ok := cur.Find(t.ID); !ok || kept[t.ID] {
			t.ID = 0
		}
		kept[t.ID] = true
		list = append(list, t)
	}
	kept[0] = false
	for _, t := range list {
		if utf8.RuneCountInString(t.Name) > MaxTagName || strings.ContainsFunc(t.Name, unicode.IsControl) {
			return cur, FormError{"tags": "err.tag_name"}
		}
		if _, ok := out.Named(t.Name); ok {
			return cur, FormError{"tags": "err.tag_twice"}
		}
		if t.ID == 0 {
			// 新加的。刚好和一个没写进来的旧标签同名时还是它，帖子上的标签不丢。
			if old, ok := cur.Named(t.Name); ok && !kept[old.ID] {
				t.ID, kept[old.ID] = old.ID, true
			} else {
				t.ID = out.Next
				out.Next++
			}
		}
		out.List = append(out.List, t)
	}
	if len(out.List) > MaxBoardTags {
		return cur, FormError{"tags": "err.tag_many"}
	}
	out.Must = in.Must && len(out.List) > 0
	return out, nil
}

// Encode 是存进 boards.tags 的样子。从来没有过标签的版块存空的。
func (ts BoardTags) Encode() string {
	if len(ts.List) == 0 && ts.Next <= 1 {
		return ""
	}
	if ts.List == nil {
		ts.List = []BoardTag{}
	}
	b, err := json.Marshal(ts)
	if err != nil {
		return ""
	}
	return string(b)
}

// SetBoardTags 改版块的标签（管理员）。
func (s *Service) SetBoardTags(ctx context.Context, boardID int, in TagsInput) (*ent.Board, error) {
	var b *ent.Board
	err := s.tx(ctx, func(tx *ent.Tx) error {
		tags, err := s.newTags(ctx, tx, boardID, in)
		if err != nil {
			return err
		}
		old, err := tx.Board.Get(ctx, boardID)
		if err != nil {
			return err
		}
		if b, err = tx.Board.UpdateOneID(boardID).SetTags(tags).SetUpdatedAt(s.Now()).Save(ctx); err != nil {
			return err
		}
		return s.logBoard(ctx, tx, old, b)
	})
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	return b, err
}

// newTags 锁住版块，把填的标签配上编号。返回要存进 boards.tags 的内容。
func (s *Service) newTags(ctx context.Context, tx *ent.Tx, boardID int, in TagsInput) (string, error) {
	if err := s.lockBoard(ctx, tx, boardID); err != nil {
		return "", err
	}
	b, err := tx.Board.Get(ctx, boardID)
	if err != nil {
		return "", err
	}
	ts, fe := in.apply(TagsOf(b))
	if fe != nil {
		return "", fe
	}
	return ts.Encode(), nil
}

// TagCounts 是版块里每个标签有多少主题（没删的）：编号 → 数量。
func (s *Service) TagCounts(ctx context.Context, boardID int) (map[int]int, error) {
	var rows []struct {
		Tag   int `json:"tag"`
		Count int `json:"count"`
	}
	err := s.db.Thread.Query().
		Where(thread.BoardID(boardID), tagged(), thread.DeletedAtIsNil()).
		GroupBy(thread.FieldTag).Aggregate(ent.Count()).
		Scan(ctx, &rows)
	out := make(map[int]int, len(rows))
	for _, r := range rows {
		out[r.Tag] = r.Count
	}
	return out, err
}

// tagged 是有标签的主题。条件照着部分索引写（见 ent/schema 的 Thread），数字直接写进去，不用参数，不然数据库用不上那个索引。
func tagged() predicate.Thread {
	return func(s *entsql.Selector) {
		s.Where(entsql.P(func(b *entsql.Builder) { b.Ident(s.C(thread.FieldTag)).WriteString(" > 0") }))
	}
}

// tagIs 是标签为 id 的主题，要和版块一起用：编号只在一个版块里不重复。
func tagIs(id int) predicate.Thread { return thread.And(tagged(), thread.Tag(id)) }

// pickTag 检查发帖、改帖时选的标签。版块要求选一个而没选时返回表单错误。
func pickTag(b *ent.Board, id int) (int, error) {
	ts := TagsOf(b)
	if id == 0 {
		if ts.Must {
			return 0, FormError{"tag": "err.tag_must"}
		}
		return 0, nil
	}
	if _, ok := ts.Find(id); !ok {
		return 0, FormError{"tag": "err.tag_gone"}
	}
	return id, nil
}

// movedTag 是主题从 from 移到 to 以后的标签：那边有同名的就用它，没有就不带标签。
func movedTag(t *ent.Thread, from, to *ent.Board) int {
	if old, ok := TagsOf(from).Find(t.Tag); ok {
		if tag, ok := TagsOf(to).Named(old.Name); ok {
			return tag.ID
		}
	}
	return 0
}

// SetThreadTag 给主题换标签（管这个版块的版主），0 是去掉。
func (s *Service) SetThreadTag(ctx context.Context, actor *ent.User, threadID, tag int) (*ent.Thread, error) {
	if !IsModerator(actor) {
		return nil, ErrForbidden
	}
	var t *ent.Thread
	err := s.tx(ctx, func(tx *ent.Tx) error {
		var err error
		if t, err = s.threadTx(ctx, tx, threadID, actor); err != nil {
			return err
		}
		if !CanModerateThread(actor, t) {
			return ErrForbidden
		}
		return s.setTag(ctx, tx, actor, t, tag)
	})
	return t, err
}

// setTag 在事务里换主题 t 的标签（t 已经锁住，带着版块）。改的是别人的主题时写进管理日志。换标签不算编辑，不留旧版本。
func (s *Service) setTag(ctx context.Context, tx *ent.Tx, actor *ent.User, t *ent.Thread, tag int) error {
	old, had := TagOf(t)
	if tag == 0 && !had || had && tag == old.ID {
		return nil
	}
	tag, err := pickTag(t.Edges.Board, tag)
	if err != nil {
		return err
	}
	if err := tx.Thread.UpdateOneID(t.ID).SetTag(tag).SetUpdatedAt(t.UpdatedAt).Exec(ctx); err != nil {
		return err
	}
	t.Tag = tag
	if actor.ID == t.AuthorID {
		return nil
	}
	now, _ := TagOf(t)
	return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionThreadTag, thread: t, targetUser: t.AuthorID, detail: titleText(old.Name) + " → " + titleText(now.Name)})
}

// TagValue 是发帖页标签下拉框里一项的值：版块编号和标签编号。没有页面脚本时几个版块的标签都列着，靠它看出选的是哪个版块的。
func TagValue(boardID, tag int) string { return strconv.Itoa(boardID) + "-" + strconv.Itoa(tag) }

// ParseTagValue 读 TagValue。没选是 0；选的是别的版块的标签时返回 -1（没有这个编号，发帖时会报错）。
func ParseTagValue(boardID int, v string) int {
	b, t, ok := strings.Cut(v, "-")
	if !ok {
		return 0
	}
	id, err := strconv.Atoi(t)
	if err != nil || id <= 0 || b != strconv.Itoa(boardID) {
		return -1
	}
	return id
}
