package forum

import (
	"context"
	"encoding/hex"
	"slices"
	"strings"
	"time"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/attachment"
	"sunkenstar/internal/ent/comment"
	"sunkenstar/internal/ent/draft"
	"sunkenstar/internal/ent/heldpost"
	"sunkenstar/internal/ent/message"
	"sunkenstar/internal/ent/pic"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/purgedfile"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/upload"
	"sunkenstar/internal/ent/user"
)

// 彻底删除的帖子里的图和附件：先和清空内容在同一个事务里记下来（purged_files），再去删文件。
// 对象存储一时连不上、删到一半重启了，后台每分钟看一眼，接着删。
//
// 一张图别处也许还在用（同一张图传两次是同一个文件），所以删以前把整个数据库找一遍，和自动清图用的是同一个办法。
// 别处用着的默认留着；管理员勾了"图也删掉"的照样删，那边显示"图片已删除"，那边由它做出来的小图也一起删。

// PurgedFile.State 的值。
const (
	purgeAsk  = 0 // 还没看别处用不用它
	purgeDrop = 1 // 要删
	purgeGone = 2 // 删掉了
)

// markFiles 在事务里记下要删的图和附件。
func (s *Service) markFiles(ctx context.Context, tx *ent.Tx, bag *picBag, files, force []string, now time.Time) error {
	for _, x := range bag.list {
		if err := markFile(ctx, tx, x.keys, !x.made && slices.Contains(force, x.hash), now); err != nil {
			return err
		}
	}
	slices.Sort(files)
	for _, key := range slices.Compact(files) {
		if err := markFile(ctx, tx, []string{key}, false, now); err != nil {
			return err
		}
	}
	return nil
}

func markFile(ctx context.Context, tx *ent.Tx, keys []string, force bool, now time.Time) error {
	hash := hashOfKey(keys[0])
	old, err := tx.PurgedFile.Query().Where(purgedfile.Hash(hash)).Only(ctx)
	switch {
	case ent.IsNotFound(err):
		return tx.PurgedFile.Create().SetHash(hash).SetKeys(strings.Join(keys, "\n")).SetForce(force).SetNextAt(now).SetCreatedAt(now).Exec(ctx)
	case err != nil || old.State == purgeGone && storedRe.MatchString(old.Keys): // 以前就删掉了。附件又传上来时不去掉这一行，要重新看
		return err
	}
	for _, k := range strings.Fields(old.Keys) {
		if !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	return tx.PurgedFile.UpdateOneID(old.ID).SetKeys(strings.Join(keys, "\n")).SetForce(force || old.Force).
		SetState(purgeAsk).SetTries(0).SetNextAt(now).Exec(ctx)
}

// PurgeLeft 是还有几个文件没删掉。
func (s *Service) PurgeLeft(ctx context.Context) (int, error) {
	return s.db.PurgedFile.Query().Where(purgedfile.StateLT(purgeGone)).Count(ctx)
}

// PicPurged 表示存在 key 的这张图是不是彻底删掉了（或者正要删）。
func (s *Service) PicPurged(ctx context.Context, key string) (bool, error) {
	if !storedRe.MatchString(key) {
		return false, nil
	}
	return s.db.PurgedFile.Query().Where(purgedfile.Hash(hashOfKey(key)), purgedfile.StateGTE(purgeDrop)).Exist(ctx)
}

// KeepPic 在存一张图以前调用：以前彻底删掉过的图又传上来了，算新的一张，还没删完的也不删了。
func (s *Service) KeepPic(ctx context.Context, hash string) error {
	if any, err := s.db.PurgedFile.Query().Where(purgedfile.Hash(hash)).Exist(ctx); err != nil || !any {
		return err
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		_, err := tx.PurgedFile.Delete().Where(purgedfile.Hash(hash)).Exec(ctx)
		return err
	})
}

// purgeWait 是删不掉的过多久再试。
func purgeWait(tries int) time.Duration {
	return min(time.Duration(tries)*time.Minute, 30*time.Minute)
}

// SweepPurged 把记下来的图和附件删掉。now 是真时，还没到再试的时候的也试一遍（管理员刚点了删除）。
// remove 删掉存着的一个文件，本来就没有也算删了；返回错误的过一会儿再试。同时只能有一个在跑，由调用方管着。
func (s *Service) SweepPurged(ctx context.Context, now bool, remove func(ctx context.Context, key string) error) error {
	due := []predicate.PurgedFile{}
	if !now {
		due = append(due, purgedfile.NextAtLTE(s.Now()))
	}
	for {
		if s.Gate().Frozen() {
			return db.ErrFrozen
		}
		// 先看完再删：原图要删的，由它做出来的小图这时才记下来。
		ask, err := s.db.PurgedFile.Query().Where(purgedfile.State(purgeAsk)).Order(purgedfile.ByID()).Limit(500).All(ctx)
		if err != nil {
			return err
		}
		if len(ask) == 0 {
			break
		}
		if err := s.judgePurged(ctx, ask); err != nil {
			return err
		}
	}
	for after := 0; ; {
		rows, err := s.db.PurgedFile.Query().Where(purgedfile.State(purgeDrop), purgedfile.IDGT(after)).Where(due...).
			Order(purgedfile.ByID()).Limit(200).All(ctx)
		if err != nil || len(rows) == 0 {
			return err
		}
		for _, f := range rows {
			after = f.ID
			if err := s.dropPurged(ctx, f, remove); err != nil {
				return err
			}
		}
	}
}

// judgePurged 看这些图和附件别处还用不用，用不着的（和勾了要删的）改成要删，用着的留下来、不再管。
func (s *Service) judgePurged(ctx context.Context, rows []*ent.PurgedFile) error {
	since := s.Now()
	mark, err := s.lastChange(ctx)
	if err != nil {
		return err
	}
	want := picSet{}
	for _, f := range rows {
		want.add(f.Hash)
	}
	refs, err := s.picRefs(ctx, want, purgeSet{})
	if err != nil {
		return err
	}
	late := picSet{} // 找的这一会儿正好用上的
	if _, err := s.recentPics(ctx, late, mark, since); err != nil {
		return err
	}
	for _, f := range rows {
		err := s.tx(ctx, func(tx *ent.Tx) error {
			used := len(refs[f.Hash]) > 0 || late.has(f.Hash)
			if key, _, _ := strings.Cut(f.Keys, "\n"); !storedRe.MatchString(key) { // 附件
				if used, err = tx.Attachment.Query().Where(attachment.Key(key)).Exist(ctx); err != nil {
					return err
				}
			}
			if used && (!f.Force || fixedRefs(refs[f.Hash])) {
				return ignoreGone(tx.PurgedFile.DeleteOneID(f.ID).Exec(ctx))
			}
			if used {
				if err := s.dropMade(ctx, tx, f.Hash, refs[f.Hash]); err != nil {
					return err
				}
			}
			return tx.PurgedFile.Update().Where(purgedfile.ID(f.ID), purgedfile.State(purgeAsk)).SetState(purgeDrop).Exec(ctx)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// fixedRefs 表示有删不得的地方在用，见 PurgePic.Fixed。
func fixedRefs(refs []picRef) bool {
	return slices.ContainsFunc(refs, func(r picRef) bool {
		switch r.table {
		case post.Table, comment.Table, pic.Table, thread.Table, draft.Table, message.Table, heldpost.Table:
			return false
		}
		return true
	})
}

func ignoreGone(err error) error {
	if ent.IsNotFound(err) {
		return nil
	}
	return err
}

// dropMade 去掉别处由这张图做出来的小图：列表里的缩略图、星图的小图，跟着记下来要删。
func (s *Service) dropMade(ctx context.Context, tx *ent.Tx, hash string, refs []picRef) error {
	var threads, pics []int
	for _, r := range refs {
		switch r.table {
		case thread.Table:
			threads = append(threads, r.id)
		case pic.Table:
			pics = append(pics, r.id)
		}
	}
	made := &picBag{}
	add := func(links ...string) {
		for _, l := range links {
			own, _ := storedKeys([]byte(l))
			for _, k := range own {
				made.add(k, true)
			}
		}
	}
	for part := range slices.Chunk(threads, purgeStep) {
		in := []predicate.Thread{thread.IDIn(part...), thread.ImageURLContains(hash)}
		ts, err := tx.Thread.Query().Where(in...).Select(thread.FieldImageThumb).Strings(ctx)
		if err != nil {
			return err
		}
		add(ts...)
		if err := tx.Thread.Update().Where(in...).SetImageThumb("").SetImageTodo(ImageDone).Modify(sameUpdatedAt).Exec(ctx); err != nil {
			return err
		}
	}
	for part := range slices.Chunk(pics, purgeStep) {
		in := []predicate.Pic{pic.IDIn(part...), pic.SrcContains(hash)}
		ps, err := tx.Pic.Query().Where(in...).All(ctx)
		if err != nil {
			return err
		}
		for _, p := range ps {
			add(p.Thumb, p.Big)
		}
		if err := s.freePics(ctx, tx, in...); err != nil {
			return err
		}
		if err := tx.Pic.Update().Where(in...).SetState(picBad).SetThumb("").SetBig("").SetHash("").Exec(ctx); err != nil {
			return err
		}
	}
	return s.markFiles(ctx, tx, made, nil, nil, s.Now())
}

// dropPurged 删掉一张图（同一张图可能有好几个文件）或者一个附件。
func (s *Service) dropPurged(ctx context.Context, f *ent.PurgedFile, remove func(context.Context, string) error) error {
	keys := strings.Fields(f.Keys)
	image := storedRe.MatchString(f.Keys)
	if image {
		more, err := s.db.Upload.Query().Where(upload.Hash(f.Hash), upload.URLHasPrefix("/uploads/")).Unique(true).Select(upload.FieldKey).Strings(ctx)
		if err != nil {
			return err
		}
		keys = append(keys, more...)
		slices.Sort(keys)
		keys = slices.Compact(keys)
	} else if used, err := s.db.Attachment.Query().Where(attachment.Key(f.Keys)).Exist(ctx); err != nil {
		return err
	} else if used { // 等着再试的时候，又有人传了同样的
		return s.tx(ctx, func(tx *ent.Tx) error { return ignoreGone(tx.PurgedFile.DeleteOneID(f.ID).Exec(ctx)) })
	}
	for _, key := range keys {
		// 正好又传了一次同样的，这一行就没了，不能再删。
		if still, err := s.db.PurgedFile.Query().Where(purgedfile.ID(f.ID), purgedfile.State(purgeDrop)).Exist(ctx); err != nil || !still {
			return err
		}
		if err := remove(ctx, key); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return s.tx(ctx, func(tx *ent.Tx) error {
				return tx.PurgedFile.Update().Where(purgedfile.ID(f.ID)).SetTries(f.Tries + 1).SetNextAt(s.Now().Add(purgeWait(f.Tries + 1))).Exec(ctx)
			})
		}
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		n, err := tx.PurgedFile.Update().Where(purgedfile.ID(f.ID), purgedfile.State(purgeDrop)).SetState(purgeGone).SetKeys(strings.Join(keys, "\n")).Save(ctx)
		if err != nil || n == 0 || !image {
			return err
		}
		_, err = tx.Upload.Delete().Where(upload.Hash(f.Hash), upload.URLHasPrefix("/uploads/")).Exec(ctx)
		return err
	})
}

// EachGone 把已经删掉的图和附件原来存在哪一个一个交给 remove，好把又冒出来的再删一次：
// 不停机搬家时图先拷过去了，旧站这时才彻底删除；站长把旧的图片目录放了回来。
func (s *Service) EachGone(ctx context.Context, remove func(ctx context.Context, key string) error) error {
	for after := 0; ; {
		rows, err := s.db.PurgedFile.Query().Where(purgedfile.State(purgeGone), purgedfile.IDGT(after)).Order(purgedfile.ByID()).Limit(500).All(ctx)
		if err != nil || len(rows) == 0 {
			return err
		}
		for _, f := range rows {
			after = f.ID
			if !storedRe.MatchString(f.Keys) { // 附件又有人传了同样的，就留着
				if used, err := s.db.Attachment.Query().Where(attachment.Key(f.Keys)).Exist(ctx); err != nil {
					return err
				} else if used {
					continue
				}
			}
			for _, key := range strings.Fields(f.Keys) {
				if err := remove(ctx, key); err != nil {
					return err
				}
			}
		}
	}
}

// ---- 别处哪里还在用 ----

// picRef 是数据库里写着一张图的一行。
type picRef struct {
	table string
	id    int
}

// picRefs 在整个数据库里找这些图，skip 里的不算。
func (s *Service) picRefs(ctx context.Context, want picSet, skip purgeSet) (map[string][]picRef, error) {
	out, seen := map[string][]picRef{}, map[picRef]picSet{}
	if len(want) == 0 {
		return out, nil
	}
	err := s.eachPicText(ctx, func(t picText, where string) error {
		if len(skip.threads)+len(skip.posts) > 0 {
			if not := skip.where(t.table); not != "" {
				where += " AND (" + not + ") IS NOT TRUE"
			}
		}
		return walkText(ctx, s.db, t.query(where), len(t.cols), func(id, _ int, v []byte) {
			for _, m := range picFileRe.FindAllSubmatch(v, -1) {
				var h [16]byte
				if _, err := hex.Decode(h[:], m[1]); err != nil {
					continue
				}
				if _, ok := want[h]; !ok {
					continue
				}
				hash, r := string(m[1]), picRef{t.table, id}
				if seen[r] == nil {
					seen[r] = picSet{}
				}
				if _, again := seen[r][h]; !again {
					seen[r][h], out[hash] = struct{}{}, append(out[hash], r)
				}
			}
		})
	})
	return out, err
}

// picUses 把找到的行写成"哪个帖子的几楼""有人的草稿"，同一层楼只算一处。最多列 maxPicUses 处，more 是还有几处。
func (s *Service) picUses(ctx context.Context, refs []picRef) (out []PicUse, more int, err error) {
	ids, other := map[string][]int{}, map[string]bool{}
	for _, r := range refs {
		switch r.table {
		case post.Table, comment.Table, pic.Table, thread.Table:
			ids[r.table] = append(ids[r.table], r.id)
		case draft.Table:
			other["draft"] = true
		case message.Table:
			other["dm"] = true
		case heldpost.Table:
			other["held"] = true
		case user.Table:
			other["user"] = true
		default:
			other["site"] = true
		}
	}
	posts := ids[post.Table]
	add := func(got []int, err error) error {
		posts = append(posts, got...)
		return err
	}
	for part := range slices.Chunk(ids[comment.Table], purgeStep) {
		if err := add(s.db.Comment.Query().Where(comment.IDIn(part...)).Select(comment.FieldPostID).Ints(ctx)); err != nil {
			return nil, 0, err
		}
	}
	for part := range slices.Chunk(ids[pic.Table], purgeStep) {
		if err := add(s.db.Pic.Query().Where(pic.IDIn(part...)).Select(pic.FieldPostID).Ints(ctx)); err != nil {
			return nil, 0, err
		}
	}
	for part := range slices.Chunk(ids[thread.Table], purgeStep) {
		if err := add(s.db.Post.Query().Where(post.ThreadIDIn(part...), post.Floor(1)).IDs(ctx)); err != nil {
			return nil, 0, err
		}
	}
	slices.Sort(posts)
	posts = slices.Compact(posts)
	ps, err := s.db.Post.Query().Where(post.IDIn(posts[:min(len(posts), maxPicUses)]...)).WithThread().Order(post.ByID()).All(ctx)
	if err != nil {
		return nil, 0, err
	}
	for _, p := range ps {
		out = append(out, PicUse{Kind: "post", Thread: p.Edges.Thread, Floor: p.Floor})
	}
	for _, k := range []string{"draft", "dm", "held", "user", "site"} {
		if other[k] {
			out = append(out, PicUse{Kind: k})
		}
	}
	return out, max(0, len(posts)-maxPicUses), nil
}
