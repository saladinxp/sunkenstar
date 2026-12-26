package forum

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/draft"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/thread"
)

// ---- 草稿 ----
//
// 发新帖、回帖、编辑时写到一半的东西，页面脚本随手存在浏览器里，停下来几秒再往这里存一份（见 app.js"草稿"），
// 换台设备打开同一个地方能接着写。只有本人看得到。私信的不存，留在写它的那台设备上。
//
// 两台设备都写了怎么办：每存一次换一个版本号（rev，脚本随机取的）。存的时候说自己是接着哪一版写的（base），
// 这里的不是那一版，说明别处存过了，不覆盖，把这里的给它看，由写的人来选。

const (
	// DraftKeep 是草稿多久没动过就删。
	DraftKeep = 30 * 24 * time.Hour
	// MaxDrafts 是一个人最多留几份，再多就删最久没动过的。
	MaxDrafts = 50

	maxDraftBytes  = 96 << 10 // 一份草稿里的字最多多大：正文 2 万字全是汉字是 60 KB
	maxDraftFields = 40
	maxDraftBases  = 10
)

// ErrDraftStale 表示这里的草稿不是要改的那一版：在别处存过，或者已经发出去、丢掉了。
var ErrDraftStale = errors.New("forum: draft changed elsewhere")

// ErrDraftBad 表示来存的草稿样子不对，或者太大。页面脚本存的不会这样。
var ErrDraftBad = errors.New("forum: bad draft")

// 草稿写在哪。
const (
	DraftNew   = "new"   // 发新帖，每人一份
	DraftReply = "reply" // 在一个主题里回帖
	DraftEdit  = "edit"  // 编辑一层楼
)

// DraftKey 是草稿的名字：发新帖是 new，回帖、编辑后面跟着主题、楼层的 ID。
func DraftKey(kind string, id int) string {
	if kind == DraftNew {
		return DraftNew
	}
	return kind + "-" + strconv.Itoa(id)
}

// ParseDraftKey 拆开草稿的名字。不认识的（包括私信的）返回 false。
func ParseDraftKey(key string) (kind string, id int, ok bool) {
	if key == DraftNew {
		return DraftNew, 0, true
	}
	kind, num, _ := strings.Cut(key, "-")
	id, err := strconv.Atoi(num)
	if err != nil || id <= 0 || kind != DraftReply && kind != DraftEdit || DraftKey(kind, id) != key {
		return "", 0, false
	}
	return kind, id, true
}

// DraftField 是草稿里的一个输入框：同名的里面第几个（从 0 数）、名字、写了什么。勾选框（Check）没有字，只有勾没勾。
type DraftField struct {
	N     int
	Name  string
	Text  string
	Check bool
	On    bool
}

func (f DraftField) MarshalJSON() ([]byte, error) {
	if f.Check {
		return json.Marshal([]any{f.N, f.Name, f.On})
	}
	return json.Marshal([]any{f.N, f.Name, f.Text})
}

func (f *DraftField) UnmarshalJSON(b []byte) error {
	var v []json.RawMessage
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	if len(v) != 3 {
		return fmt.Errorf("draft field has %d parts", len(v))
	}
	*f = DraftField{}
	if err := json.Unmarshal(v[0], &f.N); err != nil {
		return err
	}
	if err := json.Unmarshal(v[1], &f.Name); err != nil {
		return err
	}
	if s := string(v[2]); s == "true" || s == "false" {
		f.Check, f.On = true, s == "true"
		return nil
	}
	return json.Unmarshal(v[2], &f.Text)
}

var (
	draftNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	draftRevRe  = regexp.MustCompile(`^[A-Za-z0-9]{8,32}$`)
)

// checkDraft 看草稿的样子对不对。验证码的答案不存。
func checkDraft(rev string, base []string, fields []DraftField) error {
	if !draftRevRe.MatchString(rev) || len(base) > maxDraftBases || len(fields) > maxDraftFields {
		return ErrDraftBad
	}
	size := 0
	for _, f := range fields {
		if f.N < 0 || f.N > maxDraftFields || !draftNameRe.MatchString(f.Name) || strings.HasPrefix(f.Name, "captcha") {
			return ErrDraftBad
		}
		size += len(f.Text)
	}
	if size > maxDraftBytes {
		return ErrDraftBad
	}
	return nil
}

// DraftState 是存着的一份草稿。Rev 空着是没有。
type DraftState struct {
	Rev    string
	Fields []DraftField
	At     time.Time // 最后一次存的时间
}

func draftState(d *ent.Draft) (*DraftState, error) {
	if d == nil {
		return &DraftState{}, nil
	}
	st := &DraftState{Rev: d.Rev, At: d.UpdatedAt}
	if err := json.Unmarshal([]byte(d.Content), &st.Fields); err != nil {
		return nil, err
	}
	return st, nil
}

// Draft 取 userID 名字是 key 的草稿，没有时 Rev 是空的。
func (s *Service) Draft(ctx context.Context, userID int, key string) (*DraftState, error) {
	d, err := s.db.Draft.Query().Where(draft.Key(key), draft.UserID(userID)).Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return nil, err
	}
	return draftState(d)
}

// SaveDraft 存 u 写到一半的东西。rev 是这一版的版本号，base 是它接着哪一版写的：可以有几个（发出去了、没等到回话的也算），
// 空串是"这里还没有"。这里的不是其中一版时返回 ErrDraftStale 和这里的那份，什么都不改。fields 空着是删掉。
func (s *Service) SaveDraft(ctx context.Context, u *ent.User, key, rev string, base []string, fields []DraftField) (*DraftState, error) {
	if err := checkDraft(rev, base, fields); err != nil {
		return nil, err
	}
	if u == nil {
		return nil, ErrForbidden
	}
	if s.gate.Frozen() {
		return nil, db.ErrFrozen // 正在切换服务器：存在这边可能带不过去，让页面以为存好了反而会丢
	}
	if len(fields) > 0 {
		if err := s.draftTarget(ctx, u, key); err != nil {
			return nil, err
		}
	} else if _, _, ok := ParseDraftKey(key); !ok {
		return nil, ErrNotFound
	}
	content, err := json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	var out *DraftState
	err = s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockUser(ctx, tx, u.ID); err != nil { // 两台设备同时存，一个一个来
			return err
		}
		cur, err := tx.Draft.Query().Where(draft.Key(key), draft.UserID(u.ID)).Only(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		if out, err = draftState(cur); err != nil {
			return err
		}
		if out.Rev == rev || out.Rev == "" && len(fields) == 0 {
			return nil // 同一次存的又来了一遍；要删的已经没有了
		}
		if !slices.Contains(base, out.Rev) {
			return ErrDraftStale
		}
		if len(fields) == 0 {
			out = &DraftState{}
			return tx.Draft.DeleteOneID(cur.ID).Exec(ctx)
		}
		now := s.Now()
		out = &DraftState{Rev: rev, Fields: fields, At: now}
		if cur != nil {
			return tx.Draft.UpdateOneID(cur.ID).SetRev(rev).SetContent(string(content)).SetUpdatedAt(now).Exec(ctx)
		}
		if err := tx.Draft.Create().SetUserID(u.ID).SetKey(key).SetRev(rev).SetContent(string(content)).SetUpdatedAt(now).Exec(ctx); err != nil {
			return err
		}
		old, err := tx.Draft.Query().Where(draft.UserID(u.ID)).
			Order(draft.ByUpdatedAt(entsql.OrderDesc()), draft.ByID(entsql.OrderDesc())).Offset(MaxDrafts).Limit(MaxDrafts).IDs(ctx)
		if err != nil || len(old) == 0 {
			return err
		}
		_, err = tx.Draft.Delete().Where(draft.IDIn(old...)).Exec(ctx)
		return err
	})
	if err != nil && !errors.Is(err, ErrDraftStale) {
		return nil, err
	}
	return out, err
}

// draftTarget 看 u 能不能在 key 这个地方写东西，不能时返回 ErrNotFound。
// 发言的门槛、锁没锁不看：写到一半锁了，草稿还得留着。
func (s *Service) draftTarget(ctx context.Context, u *ent.User, key string) error {
	kind, id, ok := ParseDraftKey(key)
	if !ok {
		return ErrNotFound
	}
	var err error
	switch kind {
	case DraftReply:
		_, err = s.ThreadFor(ctx, id, u)
	case DraftEdit:
		var p *ent.Post
		var t *ent.Thread
		if p, t, err = s.PostFor(ctx, id, u); err == nil && !canDraftEdit(u, t, p) {
			err = ErrNotFound
		}
	}
	if _, vip := err.(*VIPError); vip || errors.Is(err, ErrLogin) {
		return ErrNotFound
	}
	return err
}

// canDraftEdit 看 u 能不能留着编辑楼层 p 的草稿：是自己的，或者管得了。
func canDraftEdit(u *ent.User, t *ent.Thread, p *ent.Post) bool {
	return p.DeletedAt == nil && t.DeletedAt == nil && (p.AuthorID == u.ID || CanModerateThread(u, t))
}

// DropDraft 删掉 userID 名字是 key 的草稿：发出去了，或者在草稿箱里点了删掉。没有就什么都不做。
func (s *Service) DropDraft(ctx context.Context, userID int, key string) error {
	if s.gate.Frozen() {
		return db.ErrFrozen
	}
	mine := draft.And(draft.Key(key), draft.UserID(userID))
	if has, err := s.db.Draft.Query().Where(mine).Exist(ctx); err != nil || !has {
		return err
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		_, err := tx.Draft.Delete().Where(mine).Exec(ctx)
		return err
	})
}

// CleanupDrafts 删掉很久没动过的草稿。
func (s *Service) CleanupDrafts(ctx context.Context) (n int, err error) {
	err = s.tx(ctx, func(tx *ent.Tx) error {
		n, err = tx.Draft.Delete().Where(draft.UpdatedAtLT(s.Now().Add(-DraftKeep))).Exec(ctx)
		return err
	})
	return n, err
}

// moveDrafts 把在主题 from 里写到一半的回帖改到 to 名下（from 是从 to 拆出来的，放回去了）。在 to 里也写了一半的不动：两份都留在草稿箱里。
func moveDrafts(ctx context.Context, tx *ent.Tx, from, to int) error {
	ds, err := tx.Draft.Query().Where(draft.Key(DraftKey(DraftReply, from))).Order(draft.ByID()).All(ctx)
	if err != nil {
		return err
	}
	key := DraftKey(DraftReply, to)
	for _, d := range ds {
		if has, err := tx.Draft.Query().Where(draft.Key(key), draft.UserID(d.UserID)).Exist(ctx); err != nil {
			return err
		} else if has {
			continue
		}
		if err := tx.Draft.UpdateOneID(d.ID).SetKey(key).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

// ---- 草稿箱 ----

// DraftItem 是草稿箱里的一份。
type DraftItem struct {
	Key, Kind string
	Title     string // 写的标题：发新帖、编辑 1 楼时有
	Body      string // 写的正文；没写正文的是别的文字框里的（比如投票的选项）
	At        time.Time
	Board     *ent.Board  // 发在哪个版块。看不到的、以前的版本没记下来的是 nil
	Thread    *ent.Thread // 回帖、编辑的那个主题。已经不在了、看不到了是 nil，标题也不能露出来
	Post      *ent.Post   // 编辑的那层楼
}

// Lost 说明原来写它的地方已经没有了：主题删了、放回原来的主题去了，或者看不到那个版块了。
func (d DraftItem) Lost() bool { return d.Kind != DraftNew && d.Thread == nil }

// DraftCount 是 userID 有几份草稿。
func (s *Service) DraftCount(ctx context.Context, userID int) (int, error) {
	return s.db.Draft.Query().Where(draft.UserID(userID)).Count(ctx)
}

// Drafts 列出 u 的草稿，刚写过的在前。
func (s *Service) Drafts(ctx context.Context, u *ent.User) ([]DraftItem, error) {
	if u == nil {
		return nil, ErrForbidden
	}
	ds, err := s.db.Draft.Query().Where(draft.UserID(u.ID)).
		Order(draft.ByUpdatedAt(entsql.OrderDesc()), draft.ByID(entsql.OrderDesc())).Limit(MaxDrafts).All(ctx)
	if err != nil {
		return nil, err
	}
	var tids, pids []int
	for _, d := range ds {
		switch kind, id, _ := ParseDraftKey(d.Key); kind {
		case DraftReply:
			tids = append(tids, id)
		case DraftEdit:
			pids = append(pids, id)
		}
	}
	posts, threads := map[int]*ent.Post{}, map[int]*ent.Thread{}
	if len(pids) > 0 {
		ps, err := s.db.Post.Query().Where(post.IDIn(pids...)).WithThread(func(q *ent.ThreadQuery) { q.WithBoard() }).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, p := range ps {
			posts[p.ID] = p
		}
	}
	if len(tids) > 0 {
		ts, err := s.db.Thread.Query().Where(thread.IDIn(tids...), thread.DeletedAtIsNil(), thread.MovedToIsNil()).WithBoard().All(ctx)
		if err != nil {
			return nil, err
		}
		for _, t := range ts {
			threads[t.ID] = t
		}
	}
	boards, err := s.ViewableBoards(ctx, u)
	if err != nil {
		return nil, err
	}
	out := make([]DraftItem, 0, len(ds))
	for _, d := range ds {
		st, err := draftState(d)
		if err != nil {
			return nil, err
		}
		it := DraftItem{Key: d.Key, At: d.UpdatedAt}
		var id int
		it.Kind, id, _ = ParseDraftKey(d.Key)
		switch it.Kind {
		case DraftReply:
			if t := threads[id]; t != nil && s.threadErr(u, t) == nil {
				it.Thread = t
			}
		case DraftEdit:
			if p := posts[id]; p != nil && p.Edges.Thread != nil && canDraftEdit(u, p.Edges.Thread, p) && s.threadErr(u, p.Edges.Thread) == nil {
				it.Thread, it.Post = p.Edges.Thread, p
			}
		}
		if it.Thread != nil {
			it.Board = it.Thread.Edges.Board
		}
		var rest []string
		for _, f := range st.Fields {
			switch text := strings.TrimSpace(f.Text); {
			case text == "":
			case f.Name == "title":
				it.Title = text
			case f.Name == "body":
				it.Body = text
			case f.Name == "board" && it.Kind == DraftNew:
				if i := slices.IndexFunc(boards, func(b *ent.Board) bool { return strconv.Itoa(b.ID) == text }); i >= 0 {
					it.Board = boards[i]
				}
			case strings.HasSuffix(f.Name, "_question"), strings.HasSuffix(f.Name, "_options"):
				rest = append(rest, text)
			}
		}
		if it.Body == "" {
			it.Body = strings.Join(rest, "\n")
		}
		out = append(out, it)
	}
	return out, nil
}
