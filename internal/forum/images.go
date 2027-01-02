package forum

import (
	"context"
	"net/url"
	"slices"
	"strings"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/markdown"
	"sunkenstar/internal/upload"
)

// imageURLMax 是 image_url 最长多少字节，再长的地址不拿来做封面。
const imageURLMax = 2048

// threadImage 看 1 楼的图片：拿哪张做列表里的封面（没有合适的是空的），一共几张。
// 看着像论坛自己存的优先（/uploads/…，或者从浏览器里复制的、带着域名的）；没有的话用第一张 https 的外链。
// 域名是不是本站、是不是站长设的外部图床，由网页层看（见 web/covers.go）。
func threadImage(body string) (pic string, n int) {
	all := markdown.Images(body)
	link := ""
	for _, raw := range all {
		u, err := url.Parse(raw)
		if err != nil || len(raw) > imageURLMax {
			continue
		}
		web := (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
		at := strings.LastIndex(raw, upload.Path(""))
		if (web || at == 0) && at >= 0 && upload.IsImage(raw[at+len(upload.Path("")):]) {
			return raw, len(all)
		}
		if link == "" && web && u.Scheme == "https" {
			link = raw
		}
	}
	return link, len(all)
}

// thread.image_todo 的值。
const (
	ImageDone = 0 // 没有要做的
	ImageMake = 1 // 要做缩略图
	ImageScan = 2 // 还没看过 1 楼有没有视频和图片
)

// imageTodo 是记下要用 pic 以后还要做什么。
func imageTodo(pic string) int {
	if pic == "" {
		return ImageDone
	}
	return ImageMake
}

// imageTodoIs 是还要做 n 的主题。带上固定的 image_todo > 0，数据库才能用上只收没做完的那个索引，不用翻遍所有主题。
func imageTodoIs(n int) predicate.Thread {
	return thread.And(func(sel *entsql.Selector) {
		sel.Where(entsql.P(func(b *entsql.Builder) { b.Ident(sel.C(thread.FieldImageTodo)).WriteString(" > 0") }))
	}, thread.ImageTodo(n))
}

// sameUpdatedAt 让更新时间不变：后台补封面不算内容更新，不能把每个旧帖子的更新时间都改成今天。
func sameUpdatedAt(u *entsql.UpdateBuilder) {
	u.Set(thread.FieldUpdatedAt, entsql.Expr(thread.FieldUpdatedAt))
}

// updateCover 在改 1 楼以后重新看视频和图片：和原来不一样的，把旧封面清掉，提交以后去做新的。
func (s *Service) updateCover(ctx context.Context, tx *ent.Tx, t *ent.Thread, body string) error {
	v := markdown.FirstVideo(body)
	pic, n := threadImage(body)
	newVideo, newPic := v != t.VideoURL, pic != t.ImageURL || t.ImageTodo == ImageScan
	if !newVideo && !newPic && n == t.ImageCount {
		return nil
	}
	upd := tx.Thread.UpdateOneID(t.ID).SetImageCount(n)
	if newVideo {
		upd.SetVideoURL(v).
			SetVideoCover("").SetVideoThumb("").SetVideoDuration(0).SetVideoCoverFor("").
			SetVideoTitle("").SetVideoAuthor("")
	}
	if newPic {
		upd.SetImageURL(pic).SetImageThumb("").SetImageTodo(imageTodo(pic))
	}
	if err := upd.Exec(ctx); err != nil {
		return err
	}
	if (newVideo && v != "") || (newPic && pic != "") {
		s.emit(tx, Event{Kind: EventCover, ThreadID: t.ID})
	}
	return nil
}

// ScanFirstPosts 给还没看过的主题（升级以前的、从别的论坛搬来的）看一遍 1 楼，记下第一个视频、有几张图、
// 拿哪张做缩略图。新的在前，一次最多 limit 个，返回看了几个；0 表示都看过了。
func (s *Service) ScanFirstPosts(ctx context.Context, limit int) (int, error) {
	ids, err := s.db.Thread.Query().
		Where(imageTodoIs(ImageScan)).
		Order(ent.Desc(thread.FieldID)).Limit(limit).IDs(ctx)
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	// 正文里没有图片、没有网址的不用取出来。
	ops, err := s.db.Post.Query().
		Where(post.ThreadIDIn(ids...), post.Floor(1), post.Or(post.BodyContains("!["), post.BodyContains("://"))).
		Select(post.FieldThreadID, post.FieldBody).All(ctx)
	if err != nil {
		return 0, err
	}
	type found struct {
		video, pic string
		n          int
	}
	has := map[int]found{}
	for _, p := range ops {
		f := found{video: markdown.FirstVideo(p.Body)}
		f.pic, f.n = threadImage(p.Body)
		if f.video != "" || f.n > 0 {
			has[p.ThreadID] = f
		}
	}
	none := slices.DeleteFunc(slices.Clone(ids), func(id int) bool { _, ok := has[id]; return ok })
	// 只改还没看过的：这中间有人改了 1 楼，那边已经记好了，不能用旧的盖掉。
	err = s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockRows(ctx, tx, thread.Table, forNoKeyUpdate, ids...); err != nil {
			return err
		}
		if len(none) > 0 {
			if err := tx.Thread.Update().Where(thread.IDIn(none...), thread.ImageTodo(ImageScan)).SetImageTodo(ImageDone).Modify(sameUpdatedAt).Exec(ctx); err != nil {
				return err
			}
		}
		for id, f := range has {
			if f.video != "" { // 自己发的帖子早就记过了，这是给搬来的
				err := tx.Thread.Update().Where(thread.ID(id), thread.ImageTodo(ImageScan), thread.VideoURL("")).
					SetVideoURL(f.video).Modify(sameUpdatedAt).Exec(ctx)
				if err != nil {
					return err
				}
			}
			err := tx.Thread.Update().Where(thread.ID(id), thread.ImageTodo(ImageScan)).
				SetImageCount(f.n).SetImageURL(f.pic).SetImageTodo(imageTodo(f.pic)).Modify(sameUpdatedAt).Exec(ctx)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(ids), nil
}

// ThumbTodo 返回要做缩略图的主题，新的在前，编号小于 before（0 是从最新的开始），最多 limit 个。删掉的主题不管。
func (s *Service) ThumbTodo(ctx context.Context, before, limit int) ([]*ent.Thread, error) {
	q := s.db.Thread.Query().Where(imageTodoIs(ImageMake), thread.DeletedAtIsNil())
	if before > 0 {
		q.Where(thread.IDLT(before))
	}
	return q.Order(ent.Desc(thread.FieldID)).Limit(limit).All(ctx)
}

// SetImageThumb 记下主题 threadID 的缩略图。imageURL 是开始做的时候要用的那张图：途中 1 楼换了图就不记，返回 false。
// thumb 为空表示做不成（图坏了、太小、是别的网站的），以后不再试。
func (s *Service) SetImageThumb(ctx context.Context, threadID int, imageURL, thumb string) (bool, error) {
	if imageURL == "" {
		return false, nil
	}
	if s.Veiled(imageURL) != nil {
		thumb = "" // 做的时候刚好被图片审查盖住了，放回来时会重新做
	}
	n := 0
	err := s.tx(ctx, func(tx *ent.Tx) (err error) {
		n, err = tx.Thread.Update().Where(thread.ID(threadID), thread.ImageURL(imageURL)).
			SetImageThumb(thumb).SetImageTodo(ImageDone).Modify(sameUpdatedAt).Save(ctx)
		return err
	})
	return err == nil && n > 0, err
}
