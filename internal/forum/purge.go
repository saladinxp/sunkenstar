package forum

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/aicheck"
	"sunkenstar/internal/ent/appcard"
	"sunkenstar/internal/ent/attachment"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/comment"
	"sunkenstar/internal/ent/draft"
	"sunkenstar/internal/ent/heldpost"
	"sunkenstar/internal/ent/hookjob"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/pic"
	"sunkenstar/internal/ent/poll"
	"sunkenstar/internal/ent/polloption"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/postrevision"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/upload"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/ent/wager"
	"sunkenstar/internal/ent/wageroption"
)

// 彻底删除：删掉的帖子一直留在回收站里，能恢复；里面有别人的隐私、违法的东西时，站长要能真的删干净。
// 只有管理员能用，只能删已经在回收站里的，删了找不回来。
//
// 数据库里那一行留着，把写着内容的格子清空：楼层号要连得上（分页按它算），星砂流水、经验、管理日志也指着它。
// 整个主题删掉以后谁都看不到（和没有这个编号一样），一层楼删掉以后原处只写一句"已经彻底删除"。
// 清掉的有标题、正文、回复和评论、旧版本、投票和竞猜的字、没发出去的草稿、待审核的、举报的说明，
// 还有别处抄了一份的：管理日志里的标题和原文、还没发出去的群通知。图和附件的文件见 purgefiles.go。
// 经验和星砂不动。别的楼层引用过的话是别人写的，也不动。

// purgeBlank 是清空以后写在不能空着的格子里的。
const purgeBlank = "-"

// purgeStep 是一次改多少行：变更日志一行一条，太多了放不进一句 SQL。
const purgeStep = 1000

// CanPurge 表示 u 能不能彻底删除帖子。
func CanPurge(u *ent.User) bool { return u != nil && u.Role == user.RoleAdmin }

// 先藏起来、还没人处理的（deleted_by 是空的）不能直接彻底删除：押着的星砂还没退，举报也没处理。
func purgeableThread(t *ent.Thread) bool {
	return t.DeletedAt != nil && t.DeletedBy != nil && t.PurgedAt == nil && !Merged(t)
}

func purgeablePost(p *ent.Post) bool {
	return p.Floor > 1 && p.DeletedAt != nil && p.DeletedBy != nil && p.PurgedAt == nil && !Vacant(p)
}

// ---- 确认页 ----

// PurgeItem 是要彻底删除的一样东西：一个主题，或者一层楼（Post 不为空，Thread 是它在的主题）。
type PurgeItem struct {
	Thread *ent.Thread
	Post   *ent.Post
	Pics   int
}

// PurgePlan 是删之前给管理员看的：删哪些，里面有哪些图。
type PurgePlan struct {
	Items []PurgeItem
	Wait  int // 选了、但是先藏起来还没人处理的，不能删
	Pics  []PurgePic
	Files int      // 一共几个附件
	Out   []string // 存在外部图床的图，论坛删不了
}

// PurgePic 是里面的一张图。
type PurgePic struct {
	Hash, URL string
	Uses      []PicUse // 别处哪里还在用，空的就跟着删
	More      int      // 还有几处没列
}

// PicUse 是还在用这张图的一个地方。Thread 不为空时是哪个主题的几楼，不然只说是哪一种：别人的草稿、私信不该让管理员看到是谁的。
type PicUse struct {
	Kind   string // post、draft、dm、held（待审核）、user（头像这些）、site（站点设置、版块图标、商品图……）
	Thread *ent.Thread
	Floor  int
}

// Fixed 表示还有删不得的地方在用：头像、站点图标换成"图片已删除"不像话，要先去那边换掉。
func (p PurgePic) Fixed() bool {
	return slices.ContainsFunc(p.Uses, func(u PicUse) bool { return u.Kind == "user" || u.Kind == "site" })
}

const maxPicUses = 5 // 一张图最多列几处

// PurgePlan 看要彻底删除的这些主题（replies 是真时是楼层）里有什么。
func (s *Service) PurgePlan(ctx context.Context, actor *ent.User, replies bool, ids []int) (*PurgePlan, error) {
	if !CanPurge(actor) {
		return nil, ErrForbidden
	}
	ids = pickPurge(ids)
	p := &PurgePlan{}
	var set purgeSet
	if replies {
		ps, err := s.db.Post.Query().Where(post.IDIn(ids...)).WithAuthor().
			WithThread(func(q *ent.ThreadQuery) { q.WithBoard() }).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, x := range inOrder(ids, ps, func(x *ent.Post) int { return x.ID }) {
			switch {
			case purgeablePost(x) && x.Edges.Thread.PurgedAt == nil:
				p.Items = append(p.Items, PurgeItem{Thread: x.Edges.Thread, Post: x})
				set.posts = append(set.posts, x.ID)
			case x.DeletedAt != nil && x.DeletedBy == nil:
				p.Wait++
			}
		}
	} else {
		ts, err := s.db.Thread.Query().Where(thread.IDIn(ids...)).WithAuthor().WithBoard().All(ctx)
		if err != nil {
			return nil, err
		}
		for _, x := range inOrder(ids, ts, func(x *ent.Thread) int { return x.ID }) {
			switch {
			case purgeableThread(x):
				p.Items = append(p.Items, PurgeItem{Thread: x})
				set.threads = append(set.threads, x.ID)
			case x.DeletedAt != nil && x.DeletedBy == nil:
				p.Wait++
			}
		}
	}
	if len(p.Items) == 0 {
		return p, nil
	}
	bag, err := purgePics(ctx, s.db, set)
	if err != nil {
		return nil, err
	}
	for i := range p.Items {
		one := purgeSet{threads: []int{p.Items[i].Thread.ID}}
		if p.Items[i].Post != nil {
			one = purgeSet{posts: []int{p.Items[i].Post.ID}}
		}
		n, err := purgePics(ctx, s.db, one)
		if err != nil {
			return nil, err
		}
		p.Items[i].Pics = len(n.own())
	}
	if p.Files, err = s.db.Attachment.Query().Where(attachment.HasPostWith(set.pred())).Count(ctx); err != nil {
		return nil, err
	}
	if p.Out, err = hostedPics(ctx, s.db, set); err != nil {
		return nil, err
	}
	own := bag.own()
	want := picSet{}
	for _, x := range own {
		want.add(x.hash)
	}
	refs, err := s.picRefs(ctx, want, set)
	if err != nil {
		return nil, err
	}
	for _, x := range own {
		one := PurgePic{Hash: x.hash, URL: "/uploads/" + x.keys[0]}
		if one.Uses, one.More, err = s.picUses(ctx, refs[x.hash]); err != nil {
			return nil, err
		}
		p.Pics = append(p.Pics, one)
	}
	return p, nil
}

// PicCounts 数回收站里这些主题（或者楼层）里各有几张论坛自己存的图。
func (s *Service) PicCounts(ctx context.Context, replies bool, ids []int) (map[int]int, error) {
	out := map[int]int{}
	if len(ids) == 0 {
		return out, nil
	}
	set, col := purgeSet{threads: ids}, "thread_id"
	if replies {
		set, col = purgeSet{posts: ids}, "id"
	}
	seen := map[int]picSet{}
	err := walkText(ctx, s.db, fmt.Sprintf(`SELECT %s, body FROM posts WHERE %s AND body LIKE '%%/uploads/%%'`, col, set.where(post.Table)), 1, func(id, _ int, v []byte) {
		if seen[id] == nil {
			seen[id] = picSet{}
		}
		for _, k := range ownKeys(v) {
			seen[id].add(hashOfKey(k))
		}
	})
	for id, m := range seen {
		out[id] = len(m)
	}
	return out, err
}

// pickPurge 去掉重复的，一次最多一页。
func pickPurge(ids []int) []int {
	var out []int
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out[:min(len(out), ManagePerPage)]
}

// inOrder 把查出来的按选的先后排好。
func inOrder[T any](ids []int, rows []T, id func(T) int) []T {
	slices.SortStableFunc(rows, func(a, b T) int { return slices.Index(ids, id(a)) - slices.Index(ids, id(b)) })
	return rows
}

// ---- 里面有哪些图 ----

// purgeSet 是要清空的范围：几个主题，或者几层楼。
type purgeSet struct{ threads, posts []int }

func (p purgeSet) pred() predicate.Post {
	if len(p.threads) > 0 {
		return post.ThreadIDIn(p.threads...)
	}
	return post.IDIn(p.posts...)
}

func joinIDs(ids []int) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = strconv.Itoa(id)
	}
	return strings.Join(s, ", ")
}

// where 是这个范围在表 table 里的条件，和它没关系的表返回空的。
func (p purgeSet) where(table string) string {
	all := len(p.threads) > 0
	in := joinIDs(p.posts)
	if all {
		in = "SELECT id FROM posts WHERE thread_id IN (" + joinIDs(p.threads) + ")"
	}
	switch table {
	case post.Table:
		if all {
			return "thread_id IN (" + joinIDs(p.threads) + ")"
		}
		return "id IN (" + in + ")"
	case comment.Table, postrevision.Table, pic.Table, report.Table, notification.Table, aicheck.Table:
		return "post_id IN (" + in + ")"
	case draft.Table:
		if all {
			in = "SELECT '" + DraftEdit + "-' || CAST(id AS TEXT) FROM posts WHERE thread_id IN (" + joinIDs(p.threads) + ")"
		} else {
			in = "SELECT '" + DraftEdit + "-' || CAST(id AS TEXT) FROM posts WHERE id IN (" + in + ")"
		}
		return "key IN (" + in + ")"
	case thread.Table:
		if all {
			return "id IN (" + joinIDs(p.threads) + ")"
		}
	case heldpost.Table, appcard.Table:
		if all {
			return "thread_id IN (" + joinIDs(p.threads) + ")"
		}
	}
	return ""
}

// purgePic 是范围里的一张图：同一张图换个月份再传是另一个文件，哈希一样，算一张。
type purgePic struct {
	hash string
	keys []string // 年/月/哈希.扩展名
	made bool     // 论坛自己做的：缩略图、封面、星图的小图
}

type picBag struct {
	list []*purgePic
	at   map[string]*purgePic
}

func (b *picBag) add(key string, made bool) {
	h := hashOfKey(key)
	x := b.at[h]
	if x == nil {
		x = &purgePic{hash: h, made: true}
		if b.at == nil {
			b.at = map[string]*purgePic{}
		}
		b.at[h], b.list = x, append(b.list, x)
	}
	if x.made = x.made && made; !slices.Contains(x.keys, key) {
		x.keys = append(x.keys, key)
	}
}

// own 是大家传上来的那些，不算论坛自己做的小图。
func (b *picBag) own() (out []*purgePic) {
	for _, x := range b.list {
		if !x.made {
			out = append(out, x)
		}
	}
	return out
}

// storedRe 找论坛存的图的路径。
var storedRe = regexp.MustCompile(`[0-9]{4}/[0-9]{2}/[0-9a-f]{32}\.(?:jpg|png|gif|webp)`)

func hashOfKey(key string) string { return key[len("2026/12/"):][:32] }

// storedKeys 找文字里论坛存的图，own 是写成 /uploads/… 的，maybe 是前面带着网站的：
// 也许是从浏览器里复制的本站地址、对象存储的公开地址，也许是别的沉星论坛的图，要有上传记录才算。
func storedKeys(text []byte) (own, maybe []string) {
	for _, m := range storedRe.FindAllIndex(text, -1) {
		key := string(text[m[0]:m[1]])
		before, ok := strings.CutSuffix(string(text[max(0, m[0]-10):m[0]]), "/uploads/")
		if ok && (before == "" || !strings.ContainsAny(before, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.:-_]")) {
			own = append(own, key)
		} else {
			maybe = append(maybe, key)
		}
	}
	return own, maybe
}

func ownKeys(text []byte) []string {
	own, maybe := storedKeys(text)
	return append(own, maybe...)
}

// purgePics 找出范围里用到的图，按楼层先后。c 可以是事务里的。
func purgePics(ctx context.Context, c *ent.Client, set purgeSet) (*picBag, error) {
	bag := &picBag{}
	var maybe []string
	for _, x := range []struct {
		table string
		cols  []string
		made  bool
	}{
		{post.Table, []string{"body"}, false},
		{comment.Table, []string{"body"}, false},
		{postrevision.Table, []string{"body"}, false},
		{heldpost.Table, []string{"body", "extra"}, false},
		{draft.Table, []string{"content"}, false},
		{pic.Table, []string{"src"}, false},
		{thread.Table, []string{"image_url"}, false},
		{thread.Table, []string{"video_cover", "video_thumb", "image_thumb"}, true},
		{pic.Table, []string{"thumb", "big"}, true},
	} {
		where := set.where(x.table)
		if where == "" {
			continue
		}
		q := fmt.Sprintf(`SELECT id, %s FROM "%s" WHERE %s ORDER BY id`, strings.Join(x.cols, ", "), x.table, where)
		if err := walkText(ctx, c, q, len(x.cols), func(_, _ int, v []byte) {
			own, more := storedKeys(v)
			for _, k := range own {
				bag.add(k, x.made)
			}
			maybe = append(maybe, more...)
		}); err != nil {
			return nil, err
		}
	}
	for part := range slices.Chunk(maybe, 500) {
		hs := make([]string, len(part))
		for i, k := range part {
			hs[i] = hashOfKey(k)
		}
		have, err := c.Upload.Query().Where(upload.HashIn(hs...), upload.URLHasPrefix("/uploads/")).Unique(true).Select(upload.FieldHash).Strings(ctx)
		if err != nil {
			return nil, err
		}
		for _, k := range part {
			if slices.Contains(have, hashOfKey(k)) {
				bag.add(k, false)
			}
		}
	}
	return bag, nil
}

var webURLRe = regexp.MustCompile(`https://[^\s"'<>()\\]+`)

// hostedPics 是范围里存在外部图床的图：有上传记录，地址不在本站。
func hostedPics(ctx context.Context, c *ent.Client, set purgeSet) ([]string, error) {
	out := upload.URLHasPrefix("https://")
	if any, err := c.Upload.Query().Where(out).Exist(ctx); err != nil || !any {
		return nil, err
	}
	var urls, found []string
	q := fmt.Sprintf(`SELECT id, body FROM posts WHERE %s AND body LIKE '%%](https://%%' ORDER BY id`, set.where(post.Table))
	if err := walkText(ctx, c, q, 1, func(_, _ int, v []byte) {
		for _, u := range webURLRe.FindAllString(string(v), -1) {
			if !slices.Contains(urls, u) {
				urls = append(urls, u)
			}
		}
	}); err != nil {
		return nil, err
	}
	for part := range slices.Chunk(urls, 500) {
		got, err := c.Upload.Query().Where(out, upload.URLIn(part...)).Unique(true).Select(upload.FieldURL).Strings(ctx)
		if err != nil {
			return nil, err
		}
		found = append(found, got...)
	}
	return found, nil
}

// ---- 动手删 ----

// Purge 彻底删除这些主题（replies 是真时是楼层），返回删了几个、跳过了几个。
// force 是别处还在用、也要一起删的图的哈希。图和附件只是记下来，调用方接着调 SweepPurged 去删文件。
func (s *Service) Purge(ctx context.Context, actor *ent.User, replies bool, ids []int, force []string) (done, skipped int, err error) {
	if !CanPurge(actor) {
		return 0, 0, ErrForbidden
	}
	return each(ids, func(id int) error {
		return s.tx(ctx, func(tx *ent.Tx) error {
			if err := s.lockAdmins(ctx, tx); err != nil {
				return err
			}
			if still, err := tx.User.Query().Where(user.ID(actor.ID), user.RoleEQ(user.RoleAdmin), user.DeletedAtIsNil()).Exist(ctx); err != nil {
				return err
			} else if !still {
				return ErrForbidden
			}
			if replies {
				return s.purgePost(ctx, tx, actor, id, force)
			}
			return s.purgeThread(ctx, tx, actor, id, force)
		})
	})
}

func (s *Service) purgeThread(ctx context.Context, tx *ent.Tx, actor *ent.User, id int, force []string) error {
	set, now := purgeSet{threads: []int{id}}, s.Now()
	held, err := tx.HeldPost.Query().Where(heldpost.ThreadID(id)).IDs(ctx)
	if err != nil {
		return err
	}
	if err := s.lockRows(ctx, tx, heldpost.Table, forUpdate, held...); err != nil { // 排在主题前面（见 locks.go）
		return err
	}
	if err := s.lockRows(ctx, tx, thread.Table, forNoKeyUpdate, id); err != nil {
		return err
	}
	t, err := tx.Thread.Get(ctx, id)
	if ent.IsNotFound(err) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if !purgeableThread(t) {
		return ErrNotFound
	}
	bag, err := purgePics(ctx, tx.Client(), set)
	if err != nil {
		return err
	}
	if _, err := tx.HeldPost.Delete().Where(heldpost.ThreadID(id)).Exec(ctx); err != nil {
		return err
	}
	ids, err := tx.Post.Query().Where(post.ThreadID(id), post.MovedToIsNil()).Order(post.ByFloor()).IDs(ctx)
	if err != nil {
		return err
	}
	files, err := s.wipePosts(ctx, tx, actor, ids, now)
	if err != nil {
		return err
	}
	if err := s.wipeExtras(ctx, tx, t, ids); err != nil {
		return err
	}
	// 1 楼标题和它带出来的：视频、列表里的小图。
	if err := tx.Thread.UpdateOneID(id).SetPurgedAt(now).SetDeletedBy(actor.ID).
		SetTitle(purgeBlank).SetTopic("").SetTopicDay("").
		SetVideoURL("").SetVideoCover("").SetVideoThumb("").SetVideoCoverFor("").SetVideoTitle("").SetVideoAuthor("").SetVideoDuration(0).
		SetImageURL("").SetImageThumb("").SetImageCount(0).SetImageTodo(ImageDone).
		Exec(ctx); err != nil {
		return err
	}
	if err := s.wipeLogs(ctx, tx, id, 0, ids); err != nil {
		return err
	}
	if err := s.markFiles(ctx, tx, bag, files, force, now); err != nil {
		return err
	}
	return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionThreadPurge, thread: t, targetUser: t.AuthorID, bare: true})
}

func (s *Service) purgePost(ctx context.Context, tx *ent.Tx, actor *ent.User, id int, force []string) error {
	p, err := tx.Post.Get(ctx, id)
	if ent.IsNotFound(err) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := s.lockRows(ctx, tx, thread.Table, forNoKeyUpdate, p.ThreadID); err != nil {
		return err
	}
	t, err := tx.Thread.Get(ctx, p.ThreadID)
	if err != nil {
		return err
	}
	was := p.ThreadID
	if p, err = tx.Post.Get(ctx, id); err != nil { // 等锁的时候也许恢复了、挪走了
		return err
	}
	if p.ThreadID != was || !purgeablePost(p) || t.PurgedAt != nil || Merged(t) {
		return ErrNotFound
	}
	now := s.Now()
	bag, err := purgePics(ctx, tx.Client(), purgeSet{posts: []int{id}})
	if err != nil {
		return err
	}
	files, err := s.wipePosts(ctx, tx, actor, []int{id}, now)
	if err != nil {
		return err
	}
	if err := s.wipeJobs(ctx, tx, t.ID, p.Floor); err != nil {
		return err
	}
	if err := s.wipeLogs(ctx, tx, t.ID, p.Floor, []int{id}); err != nil {
		return err
	}
	if err := s.markFiles(ctx, tx, bag, files, force, now); err != nil {
		return err
	}
	return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionPostPurge, thread: t, floor: p.Floor, targetUser: p.AuthorID})
}

// wipePosts 清空这些楼层和下面挂着的东西，返回里面的附件存在哪。
func (s *Service) wipePosts(ctx context.Context, tx *ent.Tx, actor *ent.User, ids []int, now time.Time) (files []string, err error) {
	for part := range slices.Chunk(ids, purgeStep/2) {
		keys, err := tx.Attachment.Query().Where(attachment.PostIDIn(part...)).Select(attachment.FieldKey).Strings(ctx)
		if err != nil {
			return nil, err
		}
		files = append(files, keys...)
		if _, err := tx.Attachment.Delete().Where(attachment.PostIDIn(part...)).Exec(ctx); err != nil {
			return nil, err
		}
		if _, err := tx.Pic.Delete().Where(pic.PostIDIn(part...)).Exec(ctx); err != nil {
			return nil, err
		}
		if _, err := tx.Notification.Delete().Where(notification.PostIDIn(part...)).Exec(ctx); err != nil {
			return nil, err
		}
		edits := make([]string, len(part))
		for i, id := range part {
			edits[i] = DraftKey(DraftEdit, id)
		}
		if _, err := tx.Draft.Delete().Where(draft.KeyIn(edits...)).Exec(ctx); err != nil {
			return nil, err
		}
		revs, err := tx.PostRevision.Query().Where(postrevision.PostIDIn(part...)).IDs(ctx)
		if err != nil {
			return nil, err
		}
		for in := range slices.Chunk(revs, purgeStep) {
			if _, err := tx.PostRevision.Delete().Where(postrevision.IDIn(in...)).Exec(ctx); err != nil {
				return nil, err
			}
		}
		// 评论那一行也留着：经验的流水指着它。
		cs, err := tx.Comment.Query().Where(comment.PostIDIn(part...)).IDs(ctx)
		if err != nil {
			return nil, err
		}
		for in := range slices.Chunk(cs, purgeStep) {
			if err := tx.Comment.Update().Where(comment.IDIn(in...), comment.DeletedAtIsNil()).SetDeletedAt(now).SetDeletedBy(actor.ID).Exec(ctx); err != nil {
				return nil, err
			}
			if err := tx.Comment.Update().Where(comment.IDIn(in...)).SetBody(purgeBlank).SetBodyHTML("").Exec(ctx); err != nil {
				return nil, err
			}
		}
		if err := tx.AICheck.Update().Where(aicheck.PostIDIn(part...), aicheck.ReasonNEQ("")).SetReason("").Exec(ctx); err != nil {
			return nil, err
		}
		if err := tx.Report.Update().Where(report.PostIDIn(part...), report.NoteNEQ("")).SetNote("").Exec(ctx); err != nil {
			return nil, err
		}
		// 主题里原来没单独删的楼层也算删掉：别处都是看 deleted_at 决定露不露出来。
		if err := tx.Post.Update().Where(post.IDIn(part...), post.DeletedAtIsNil()).SetDeletedAt(now).Exec(ctx); err != nil {
			return nil, err
		}
		if err := tx.Post.Update().Where(post.IDIn(part...)).
			SetBody(purgeBlank).SetBodyHTML("").SetPurgedAt(now).SetDeletedBy(actor.ID).Exec(ctx); err != nil {
			return nil, err
		}
	}
	return files, nil
}

// wipeExtras 清掉主题带着的别的东西：投票、竞猜的字，应用的卡片，没发出去的回帖和群通知。
func (s *Service) wipeExtras(ctx context.Context, tx *ent.Tx, t *ent.Thread, posts []int) error {
	if err := tx.Poll.Update().Where(poll.ThreadID(t.ID)).SetQuestion("").Exec(ctx); err != nil {
		return err
	}
	if err := tx.PollOption.Update().Where(polloption.HasPollWith(poll.ThreadID(t.ID))).SetText(purgeBlank).Exec(ctx); err != nil {
		return err
	}
	if err := tx.Wager.Update().Where(wager.ThreadID(t.ID)).SetQuestion("").Exec(ctx); err != nil {
		return err
	}
	if err := tx.WagerOption.Update().Where(wageroption.HasWagerWith(wager.ThreadID(t.ID))).SetText(purgeBlank).Exec(ctx); err != nil {
		return err
	}
	if t.IsWager && len(posts) > 0 { // 星砂流水里写着押的是哪个选项，数目不动
		if err := tx.CoinLog.Update().Where(coinlog.PostID(posts[0]), coinlog.NoteNEQ(""),
			coinlog.ReasonIn(coinlog.ReasonBet, coinlog.ReasonBetWin, coinlog.ReasonBetRefund)).SetNote("").Exec(ctx); err != nil {
			return err
		}
	}
	if _, err := tx.AppCard.Delete().Where(appcard.ThreadID(t.ID)).Exec(ctx); err != nil {
		return err
	}
	// 收藏还在各人那里（打开是没有了），备注是他自己写的。
	if _, err := tx.Draft.Delete().Where(draft.Key(DraftKey(DraftReply, t.ID))).Exec(ctx); err != nil {
		return err
	}
	return s.wipeJobs(ctx, tx, t.ID, 0)
}

// wipeJobs 去掉还没发出去的群通知里说到主题 id 的，floor 大于 0 时只去掉说到那一层的。
func (s *Service) wipeJobs(ctx context.Context, tx *ent.Tx, id, floor int) error {
	at := "/t/" + strconv.Itoa(id)
	js, err := tx.HookJob.Query().Where(hookjob.PayloadContains(at)).All(ctx)
	if err != nil || len(js) == 0 {
		return err
	}
	re := at + `(?:[^0-9]|$)`
	if floor > 0 {
		re = at + `(?:\?[^"#]*)?#f` + strconv.Itoa(floor) + `(?:[^0-9]|$)`
	}
	says := regexp.MustCompile(re)
	var drop []int
	for _, j := range js {
		if says.MatchString(j.Payload) {
			drop = append(drop, j.ID)
		}
	}
	_, err = tx.HookJob.Delete().Where(hookjob.IDIn(drop...)).Exec(ctx)
	return err
}

// logWithText 是说明里抄着原文的那几种管理日志。
var logWithText = []modlog.Action{
	modlog.ActionThreadEdit, modlog.ActionPostEdit, modlog.ActionCommentDelete, modlog.ActionReviewReject, modlog.ActionWagerSettle,
}

// wipeLogs 把管理日志里抄着的标题和原文清掉，谁在什么时候做了什么留着。
// floor 是 0 时是整个主题；posts 是清空了的楼层，有的是从别的主题挪过来的，那边的日志里也抄着。
func (s *Service) wipeLogs(ctx context.Context, tx *ent.Tx, id, floor int, posts []int) error {
	at := []predicate.ModLog{modlog.ThreadID(id)}
	if floor > 0 {
		at = append(at, modlog.Floor(floor))
	} else {
		if err := tx.ModLog.Update().Where(modlog.ThreadID(id), modlog.SubjectNEQ("")).SetSubject("").Exec(ctx); err != nil {
			return err
		}
		if err := s.wipeMoves(ctx, tx, id); err != nil {
			return err
		}
	}
	where := []predicate.ModLog{modlog.And(at...)}
	for part := range slices.Chunk(posts, purgeStep/2) {
		from, err := tx.Post.Query().Where(post.MovedToIn(part...)).Select(post.FieldThreadID, post.FieldFloor).All(ctx)
		if err != nil {
			return err
		}
		for _, p := range from {
			where = append(where, modlog.And(modlog.ThreadID(p.ThreadID), modlog.Floor(p.Floor)))
		}
	}
	for part := range slices.Chunk(where, 100) {
		if err := tx.ModLog.Update().Where(modlog.ActionIn(logWithText...), modlog.DetailNEQ(""), modlog.Or(part...)).SetDetail("").Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

// wipeMoves 去掉别的主题的日志里写着的这个主题的标题：挪楼层、并帖时记着"5 楼 → 标题 (/t/31)"。
func (s *Service) wipeMoves(ctx context.Context, tx *ent.Tx, id int) error {
	link := "(/t/" + strconv.Itoa(id) + ")"
	ls, err := tx.ModLog.Query().Where(modlog.ActionIn(modlog.ActionPostMove, modlog.ActionThreadMerge), modlog.DetailContains(link)).All(ctx)
	if err != nil {
		return err
	}
	for _, l := range ls {
		text := "→ " + link
		if floors, _, ok := strings.Cut(l.Detail, " → "); ok && l.Action == modlog.ActionPostMove {
			text = floors + " " + text
		}
		if err := tx.ModLog.UpdateOneID(l.ID).SetDetail(text).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}
