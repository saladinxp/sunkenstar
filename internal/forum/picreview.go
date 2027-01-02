package forum

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html"
	"regexp"
	"slices"
	"strings"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/aicheck"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/pic"
	"sunkenstar/internal/ent/piccheck"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/thread"
	entupload "sunkenstar/internal/ent/upload"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/picscan"
	"sunkenstar/internal/upload"
)

// 图片审查：新发的图片送去给图片审核服务看有没有色情（接哪一家见 web/picreview.go），站长接上了才有，默认没有。
//
// 规则：
//   - 帖子照常马上发出去，图片在后面看，几秒钟就有结果。发帖的事务里排好队（pic_checks），重启了接着看；
//   - 看主题和回帖里的图（楼中楼放不了图），别的网站上的图也看；还有用户头像。管理员、版主发的不看，私信不看也不送；
//   - 一张图一行，认的是图片内容的哈希：看过一次的不再看，不管换了谁、在哪再用一次；
//   - 有问题的图盖住：别人看到的是一团模糊的颜色，原图的地址不给。作者自己和版主点开看得到。拿不准的也盖住，
//     帖子照常在，不删也不藏，只是图要等版主看过才给别人看；
//   - 把握大的色情图，连帖子先藏起来（后台可以选不藏），和 AI 审查藏的一样（ai_checks，hidden_by 是 images）；
//     有别人回过的主题、挂着悬赏的、采纳了的答案、置顶和精华不藏，只盖图；
//   - 有图盖住的楼层都放进举报队列（理由是 image）。版主说没问题，图放回来，以后再用也不拦；说移除，帖子留着，
//     图换成"已移除"；删掉帖子，图也算移除。用了同一张图的别处一起变；
//   - 头像盖住时显示文字头像，不进举报（那里一条对应一层楼），在举报页单独列出来，只有全站版主和管理员能处理；
//   - 没看成的（对方看不了、取不到图、超过一天的上限、等太久）照常显示。
//
// 盖没盖只看 pic_checks：帖子和头像里的地址一个字也不改。盖住的那些一直放在内存里（veils），显示时换掉。

const (
	picReviewKey = "picreview"      // 设置
	picUsedKey   = "picreview.used" // 今天看了几张，同 ai.used

	MaxPicsPerDay = 100000

	// PicMaxAge 是排队最多排多久：服务断了几天，再回头看那时候的图意义不大。
	PicMaxAge = 72 * time.Hour
	// PicKeep 是没问题的、没看成的记录留多久。盖过的、版主看过的一直留着。
	PicKeep = 90 * 24 * time.Hour
	// PicStatDays 是后台的统计看最近几天。
	PicStatDays = 30

	picTries  = 3                // 一张图最多试几次
	picRetry  = 10 * time.Minute // 没取到图、对方看不了时隔多久再试
	picForget = 24 * time.Hour   // 别的网站上的图可能换掉：看过没问题，过这么久再用要重新看
	picSlack  = 100              // 找用了一张图的楼层时，往前多看这么多个编号：同时发的两层，编号大的可能先记上
	picPosts  = 500              // 一张图最多通知多少层楼
	srcMax    = 2048
)

// PicReview 是后台"图片审查"里和接哪一家无关的设置，存在数据库里；接哪家、密钥在配置文件里（见 config.PicReview）。
type PicReview struct {
	Posts    bool `json:"posts"`    // 看帖子里的图
	Avatars  bool `json:"avatars"`  // 看头像
	PerDay   int  `json:"per_day"`  // 一天最多看几张
	Sexy     bool `json:"sexy"`     // 性感低俗也算有问题
	Violence bool `json:"violence"` // 血腥暴力也算有问题
	Hide     bool `json:"hide"`     // 把握大的色情图，连帖子先藏起来
}

// PicDefaults 是没设置过时用的。
var PicDefaults = PicReview{Posts: true, Avatars: true, PerDay: 1000, Hide: true}

// PicReview 返回现在的设置。
func (s *Service) PicReview(ctx context.Context) (PicReview, error) {
	r := PicDefaults
	if err := s.loadJSON(ctx, picReviewKey, &r); err != nil {
		return PicDefaults, err
	}
	return r, nil
}

// SetPicReview 保存设置，只有管理员能改。
func (s *Service) SetPicReview(ctx context.Context, actor *ent.User, r PicReview) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	fe := FormError{}
	if r.PerDay < 1 || r.PerDay > MaxPicsPerDay {
		fe["per_day"] = "err.pic_per_day"
	}
	if !r.Posts && !r.Avatars {
		fe["posts"] = "err.pic_none"
	}
	if len(fe) > 0 {
		return fe
	}
	old, err := s.PicReview(ctx)
	if err != nil {
		return err
	}
	return s.saveJSON(ctx, actor, "picreview", SetDiff("picreview", old, r), picReviewKey, r, r == PicDefaults)
}

// flag 按设置看服务商的回答有没有问题，是哪一类。色情排在最前面，别的挑把握大的。
func (r PicReview) flag(v picscan.Verdict) (piccheck.Kind, picscan.Mark) {
	kind, m := piccheck.KindNone, picscan.Mark{}
	if v.Porn.Level > picscan.None {
		return piccheck.KindPorn, v.Porn
	}
	if r.Sexy && v.Sexy.Level > picscan.None {
		kind, m = piccheck.KindSexy, v.Sexy
	}
	if r.Violence && v.Violence.Level > m.Level {
		kind, m = piccheck.KindViolence, v.Violence
	}
	return kind, m
}

// ---- 认图 ----

var (
	picTagRe = regexp.MustCompile(`<img\s([^>]*)>`)
	picSrcRe = regexp.MustCompile(`^src="([^"]+)"`)
)

// PicsIn 按顺序返回渲染好的正文里的图片地址，不重复。表情、视频封面带着 class，不算。
func PicsIn(h string) []string {
	if !strings.Contains(h, "<img ") {
		return nil
	}
	var out []string
	for _, m := range picTagRe.FindAllStringSubmatch(h, -1) {
		if strings.Contains(" "+m[1], ` class="`) {
			continue
		}
		if x := picSrcRe.FindStringSubmatch(m[1]); x != nil {
			if src := html.UnescapeString(x[1]); !slices.Contains(out, src) {
				out = append(out, src)
			}
		}
	}
	return out
}

// PicKey 是图片 src 在 pic_checks 里的 key。论坛自己存的是内容的哈希；别处的图只能认地址，前面加 x：
// 别的网站上的文件名写成什么样都行，不能让人起一个和没问题的图一样的名字混过去。
func (s *Service) PicKey(src string) string {
	file, own := strings.CutPrefix(src, upload.Path(""))
	if s.PicFile != nil {
		file, own = s.PicFile(src)
	}
	if own && upload.IsImage(file) {
		return upload.HashOf(file)
	}
	h := sha256.Sum256([]byte(src))
	return "x" + hex.EncodeToString(h[:16])
}

// ownKey 说明 key 是论坛自己存的图。
func ownKey(key string) bool { return !strings.HasPrefix(key, "x") }

// picKeys 是正文里的图的 key，和各自的地址。排好了序：几个人同时发一样的几张图时，都按这个先后锁，不会互相等。
func (s *Service) picKeys(h string) (keys []string, src map[string]string) {
	srcs := PicsIn(h)
	if len(srcs) == 0 {
		return nil, nil
	}
	src = make(map[string]string, len(srcs))
	for _, x := range srcs {
		k := s.PicKey(x)
		if _, ok := src[k]; !ok {
			keys = append(keys, k)
			src[k] = x
		}
	}
	slices.Sort(keys)
	return keys, src
}

var bodyEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")

// usesPic 是正文里有图 c 的楼层。
func usesPic(c *ent.PicCheck) predicate.Post {
	want := c.Key
	if !ownKey(c.Key) {
		want = `src="` + bodyEscaper.Replace(c.Src) + `"`
	}
	return func(sel *entsql.Selector) { sel.Where(has(sel.C(post.FieldBodyHTML), want)) }
}

// ---- 盖住的那些，放在内存里 ----

// Veil 是一张盖住的图。
type Veil struct {
	Key           string
	Gone          bool // 版主移除了；不然是还等着版主看
	Kind          piccheck.Kind
	Sure          bool
	Score         int
	Blur          string // 那团模糊的颜色，data: 地址，没有时是空的
	Width, Height int
	AvatarOf      int
	At            time.Time // 什么时候看完的
}

// LoadVeils 重新读一遍哪些图盖着。启动时、有变动以后、每隔一阵调一次。
func (s *Service) LoadVeils(ctx context.Context) error {
	s.veilMu.Lock()
	defer s.veilMu.Unlock()
	rows, err := s.db.PicCheck.Query().
		Where(piccheck.StatusIn(piccheck.StatusVeiled, piccheck.StatusRemoved, piccheck.StatusDropped)).
		All(ctx)
	if err != nil {
		return err
	}
	m := make(map[string]*Veil, len(rows))
	for _, c := range rows {
		m[c.Key] = veilOf(c)
	}
	s.veils.Store(&m)
	return nil
}

func veilOf(c *ent.PicCheck) *Veil {
	v := &Veil{
		Key: c.Key, Gone: c.Status != piccheck.StatusVeiled, Kind: c.Kind, Sure: c.Sure,
		Blur: c.Blur, Width: c.Width, Height: c.Height, AvatarOf: c.AvatarOf,
	}
	if c.CheckedAt != nil {
		v.At = *c.CheckedAt
	}
	f := foundOf(c)
	switch c.Kind {
	case piccheck.KindPorn:
		v.Score = f.Porn.Score
	case piccheck.KindSexy:
		v.Score = f.Sexy.Score
	case piccheck.KindViolence:
		v.Score = f.Violence.Score
	}
	return v
}

func foundOf(c *ent.PicCheck) (v picscan.Verdict) {
	_ = json.Unmarshal([]byte(c.Found), &v)
	return v
}

// reveil 在事务提交以后重新读一遍盖着哪些图。
func (s *Service) reveil(tx *ent.Tx) {
	tx.OnCommit(func(next ent.Committer) ent.Committer {
		return ent.CommitFunc(func(ctx context.Context, tx *ent.Tx) error {
			err := next.Commit(ctx, tx)
			if err == nil {
				c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
				defer cancel()
				_ = s.LoadVeils(c) // 读不出来时照旧，过一阵还会再读
			}
			return err
		})
	})
}

func (s *Service) veilMap() map[string]*Veil {
	if m := s.veils.Load(); m != nil {
		return *m
	}
	return nil
}

// Veiled 返回图片 src 盖着的样子，没盖着时是 nil。
func (s *Service) Veiled(src string) *Veil {
	m := s.veilMap()
	if len(m) == 0 || src == "" {
		return nil
	}
	return m[s.PicKey(src)]
}

// VeiledKey 和 Veiled 一样，给的是存储里的 key。
func (s *Service) VeiledKey(key string) *Veil {
	m := s.veilMap()
	if len(m) == 0 {
		return nil
	}
	return m[upload.HashOf(key)]
}

// AnyVeiled 说明现在有没有盖着的图，没有的话显示时什么都不用看。
func (s *Service) AnyVeiled() bool { return len(s.veilMap()) > 0 }

// VeiledIn 是正文 h 里盖着的图，按先后，第一个返回值是它们各是第几张（从 1 数）。
func (s *Service) VeiledIn(h string) (at []int, srcs []string, vs []*Veil) {
	if !s.AnyVeiled() {
		return nil, nil, nil
	}
	for i, src := range PicsIn(h) {
		if v := s.Veiled(src); v != nil {
			at, srcs, vs = append(at, i+1), append(srcs, src), append(vs, v)
		}
	}
	return at, srcs, vs
}

// CanUnveil 表示 u 能不能点开楼层 p 里盖住的原图：作者自己，和管得了这个主题的版主。版主移除了的作者也看不到了。
func CanUnveil(u *ent.User, t *ent.Thread, p *ent.Post, v *Veil) bool {
	return u != nil && (CanModerateThread(u, t) || p.AuthorID == u.ID && !v.Gone)
}

// CanOpenVeiled 表示 u 能不能直接打开盖住的图片文件：版主，和传它的人自己。
func (s *Service) CanOpenVeiled(ctx context.Context, u *ent.User, v *Veil) (bool, error) {
	if u == nil || IsModerator(u) {
		return u != nil, nil
	}
	if v.Gone {
		return false, nil
	}
	return s.uploadedBy(ctx, u.ID, v.Key)
}

// ---- 发帖、改帖、换头像时：排队 ----

// picWatch 是发帖、改帖以前先读好的：要不要看图。在事务外面读，免得占着一条连接又去要一条。
type picWatch struct {
	fresh bool // 新的图要排队
	set   PicReview
}

// watchPics 说明 author 现在发的图要不要看。seen 是版主先看过才发出去的。
func (s *Service) watchPics(ctx context.Context, author *ent.User, seen bool) (*picWatch, error) {
	on := s.PicsOn.Load() && !seen
	if author == nil || CanModerate(author) || !on && !s.AnyVeiled() {
		return nil, nil
	}
	set, err := s.PicReview(ctx)
	return &picWatch{fresh: on && set.Posts, set: set}, err
}

// queue 把楼层 p 里的图排进队里，和发帖在同一个事务里。已经盖着的图又有人用，那层楼也要放进举报队列。
func (w *picWatch) queue(ctx context.Context, s *Service, tx *ent.Tx, author *ent.User, b *ent.Board, p *ent.Post) error {
	if w == nil || b == nil || CanModerateBoard(author, b.ID) || b.ViewAccess == board.ViewAccessStaff {
		return nil
	}
	keys, src := s.picKeys(p.BodyHTML)
	return s.queuePicKeys(ctx, tx, w, keys, src, p.ID, 0)
}

// queuePicKeys 把这几张图排进队里。postID 是用它的楼层，avatarOf 是拿它当头像的人，只有一个不是 0。
func (s *Service) queuePicKeys(ctx context.Context, tx *ent.Tx, w *picWatch, keys []string, src map[string]string, postID, avatarOf int) error {
	if len(keys) == 0 {
		return nil
	}
	rows, err := tx.PicCheck.Query().Where(piccheck.KeyIn(keys...)).All(ctx)
	if err != nil {
		return err
	}
	old := make(map[string]*ent.PicCheck, len(rows))
	for _, c := range rows {
		old[c.Key] = c
	}
	now, kick := s.Now(), false
	for _, k := range keys {
		c := old[k]
		if c == nil {
			if !w.fresh {
				continue
			}
			err := tx.PicCheck.Create().
				SetKey(k).SetSrc(shortSrc(src[k])).SetPostID(postID).SetAvatarOf(avatarOf).
				SetQueuedAt(now).SetDueAt(now).SetCreatedAt(now).
				OnConflictColumns(piccheck.FieldKey).DoNothing().Exec(ctx)
			if err == nil {
				kick = true
				continue
			}
			if ignoreConflict(err) != nil {
				return err
			}
			if c, err = tx.PicCheck.Query().Where(piccheck.Key(k)).Only(ctx); err != nil { // 别人同时发了同一张，他先排上了
				return err
			}
		}
		// 看完的那一刻正好有人再用：按读到的样子去改，没改到就重新读一遍再来。
		for range 5 {
			n, again, err := s.requeuePic(ctx, tx, w, c, src[k], postID, avatarOf, now)
			if err != nil {
				return err
			}
			kick = kick || again
			if n > 0 {
				break
			}
			if c, err = tx.PicCheck.Get(ctx, c.ID); err != nil {
				return err
			}
		}
	}
	if kick {
		s.emit(tx, Event{Kind: EventPicCheck})
	}
	return nil
}

// requeuePic 是以前有过记录的图又有人用。返回改到了几行（0 是刚好被别人改了），要不要叫后台来看。
func (s *Service) requeuePic(ctx context.Context, tx *ent.Tx, w *picWatch, c *ent.PicCheck, src string, postID, avatarOf int, now time.Time) (int, bool, error) {
	// 改的时候这一行要还是读到的样子：tries 在排队时是试了几次，有了结果以后当作改过几遍的记号（见 settle）。
	upd := tx.PicCheck.Update().Where(piccheck.ID(c.ID), piccheck.StatusEQ(c.Status), piccheck.Tries(c.Tries)).SetTries(c.Tries)
	if avatarOf > 0 {
		upd.SetAvatarOf(avatarOf)
	}
	first := postID > 0 && (c.PostID == 0 || postID < c.PostID)
	again := false
	switch c.Status {
	case piccheck.StatusPending:
		if first {
			upd.SetPostID(postID)
		} // 不用改也要占住这一行：等这层楼提交了，看完的那边才找得到它
	case piccheck.StatusVeiled:
		if postID > 0 {
			if c.Told || first {
				upd.SetPostID(postID)
			}
			upd.SetTold(false).SetTries(c.Tries + 1)
			again = true
		}
	case piccheck.StatusOk, piccheck.StatusFailed, piccheck.StatusSkipped:
		if !w.fresh {
			return 1, false, nil
		}
		kind, _ := w.set.flag(foundOf(c))
		stale := !ownKey(c.Key) && (c.CheckedAt == nil || now.Sub(*c.CheckedAt) > picForget)
		switch {
		case c.Status == piccheck.StatusOk && kind != piccheck.KindNone: // 改了要查什么，用过的图照上次的回答重新判断，不用再问
		case c.Status == piccheck.StatusOk && !stale:
			if avatarOf == 0 {
				return 1, false, nil
			}
			n, err := upd.Save(ctx)
			return n, false, err
		default:
			upd.SetFound("")
		}
		upd.SetStatus(piccheck.StatusPending).SetTries(0).SetQueuedAt(now).SetDueAt(now).SetSrc(shortSrc(src)).SetPostID(postID)
		again = true
	default: // 版主看过的，照他说的
		if avatarOf == 0 {
			return 1, false, nil
		}
	}
	n, err := upd.Save(ctx)
	return n, again && n > 0, err
}

func shortSrc(src string) string {
	if len(src) > srcMax {
		return ""
	}
	return src
}

// queueAvatar 把 u 刚换的头像排进队里。
func (s *Service) queueAvatar(ctx context.Context, tx *ent.Tx, w *picWatch, u *ent.User, image string) error {
	if w == nil || image == "" || u.Bot || CanModerate(u) {
		return nil
	}
	k := s.PicKey(image)
	return s.queuePicKeys(ctx, tx, &picWatch{fresh: w.fresh && w.set.Avatars, set: w.set}, []string{k}, map[string]string{k: image}, 0, u.ID)
}

// ---- 后台：一张一张看 ----

// PicAsk 是要看的一张图。
type PicAsk struct {
	ID    int
	Key   string
	Src   string
	Known *picscan.Verdict // 以前问过，这次只是重新判断，不用再问
}

// NextPic 取出排在最前面的一张，没有了返回 nil。不用看了的（没人用了、放太久、今天看够了）顺手记掉。
func (s *Service) NextPic(ctx context.Context) (*PicAsk, error) {
	for {
		now := s.Now()
		c, err := s.db.PicCheck.Query().
			Where(piccheck.StatusEQ(piccheck.StatusPending), piccheck.DueAtLTE(now)).
			Order(piccheck.ByDueAt(), piccheck.ByID()).
			First(ctx)
		if ent.IsNotFound(err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		a := &PicAsk{ID: c.ID, Key: c.Key}
		if c.Found != "" {
			v := foundOf(c)
			a.Known = &v
		}
		if now.Sub(c.QueuedAt) <= PicMaxAge {
			if a.Src, err = s.picInUse(ctx, c); err != nil {
				return nil, err
			}
			used, per := 0, 1
			if a.Known == nil {
				if used, per, err = s.PicsUsed(ctx); err != nil {
					return nil, err
				}
			}
			if a.Src != "" && used < per {
				return a, nil
			}
		}
		if err := s.setPic(ctx, c.ID, func(u *ent.PicCheckUpdate) { u.SetStatus(piccheck.StatusSkipped).SetCheckedAt(now) }); err != nil {
			return nil, err
		}
	}
}

// picInUse 返回图 c 的地址，已经没有帖子、没有人用它时是空的。
func (s *Service) picInUse(ctx context.Context, c *ent.PicCheck) (string, error) {
	if c.AvatarOf > 0 {
		u, err := s.db.User.Query().Where(user.ID(c.AvatarOf), user.DeletedAtIsNil()).Only(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return "", err
		}
		if err == nil && u.Avatar != "" && s.PicKey(u.Avatar) == c.Key {
			return u.Avatar, nil
		}
	}
	if c.PostID == 0 {
		return "", nil
	}
	live := []predicate.Post{post.DeletedByIsNil(), post.HasThreadWith(thread.DeletedByIsNil())} // 先藏起来的也要看：版主可能放回来
	first, err := s.db.Post.Query().Where(post.ID(c.PostID)).Where(live...).Select(post.FieldBodyHTML).Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return "", err
	}
	if err == nil {
		if _, src := s.picKeys(first.BodyHTML); src[c.Key] != "" {
			return src[c.Key], nil
		}
	}
	if c.Src == "" {
		return "", nil
	}
	ok, err := s.db.Post.Query().Where(postsFrom(c.PostID-picSlack), usesPic(c)).Where(live...).Exist(ctx)
	if err != nil || !ok {
		return "", err
	}
	return c.Src, nil
}

func postsFrom(id int) predicate.Post {
	return func(sel *entsql.Selector) { sel.Where(entsql.GTE(sel.C(post.FieldID), id)) }
}

// PicsUsed 是今天看了几张、一天最多看几张。
func (s *Service) PicsUsed(ctx context.Context) (used, per int, err error) {
	set, err := s.PicReview(ctx)
	if err != nil {
		return 0, 0, err
	}
	raw, err := s.setting(ctx, picUsedKey)
	return aiUsed(raw, s.day(s.Now())), set.PerDay, err
}

// setPic 改还排着队的一张，已经有结果的不动。
func (s *Service) setPic(ctx context.Context, id int, change func(*ent.PicCheckUpdate)) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		u := tx.PicCheck.Update().Where(piccheck.ID(id), piccheck.StatusEQ(piccheck.StatusPending))
		change(u)
		return u.Exec(ctx)
	})
}

// FailPic 是这一张没看成：取不到图，或者对方看不了。again 是过一会儿再试（最多试 picTries 次），不然就算没看成，照常显示。
// asked 表示问过对方了：多半照样收钱，也算在今天的张数里。
func (s *Service) FailPic(ctx context.Context, a *PicAsk, again, asked bool) error {
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if asked {
			if err := s.countUse(ctx, tx, picUsedKey); err != nil {
				return err
			}
		}
		now := s.Now()
		same := []predicate.PicCheck{piccheck.ID(a.ID), piccheck.StatusEQ(piccheck.StatusPending)}
		if again {
			n, err := tx.PicCheck.Update().Where(same...).Where(piccheck.TriesLT(picTries - 1)).
				AddTries(1).SetDueAt(now.Add(picRetry)).Save(ctx)
			if err != nil || n > 0 {
				return err
			}
		}
		return tx.PicCheck.Update().Where(same...).SetStatus(piccheck.StatusFailed).SetCheckedAt(now).Exec(ctx)
	})
	if asked {
		s.forgetSetting(picUsedKey)
	}
	return err
}

// DelayPic 是没问到（连不上、对方忙、密钥不对），和这张图没关系：挪到最后，不算次数。
func (s *Service) DelayPic(ctx context.Context, a *PicAsk) error {
	return s.setPic(ctx, a.ID, func(u *ent.PicCheckUpdate) { u.SetDueAt(s.Now()) })
}

// PicShape 是盖住时要用的：那团模糊的颜色，和原图多大。
type PicShape struct {
	Blur          string
	Width, Height int
}

// FinishPic 记下一张图看完的结果。有问题的马上盖住，返回是哪一类；放进举报队列、藏帖子由接下来的 DealPics 做。
func (s *Service) FinishPic(ctx context.Context, a *PicAsk, v picscan.Verdict, look PicShape) (piccheck.Kind, picscan.Mark, error) {
	set, err := s.PicReview(ctx)
	if err != nil {
		return piccheck.KindNone, picscan.Mark{}, err
	}
	kind, mark := set.flag(v)
	found, err := json.Marshal(v)
	if err != nil {
		return piccheck.KindNone, picscan.Mark{}, err
	}
	err = s.tx(ctx, func(tx *ent.Tx) error {
		if a.Known == nil {
			if err := s.countUse(ctx, tx, picUsedKey); err != nil {
				return err
			}
		}
		u := tx.PicCheck.Update().Where(piccheck.ID(a.ID), piccheck.StatusEQ(piccheck.StatusPending)).
			SetFound(string(found)).SetWidth(look.Width).SetHeight(look.Height).SetCheckedAt(s.Now())
		if kind == piccheck.KindNone {
			return u.SetStatus(piccheck.StatusOk).SetKind(kind).SetSure(false).SetBlur("").Exec(ctx)
		}
		if len(look.Blur) > 4000 {
			look.Blur = ""
		}
		n, err := u.SetStatus(piccheck.StatusVeiled).SetKind(kind).SetSure(mark.Level == picscan.Sure).SetBlur(look.Blur).
			SetTold(false).SetTries(0).ClearHandledBy().ClearHandledAt().Save(ctx)
		if err != nil {
			return err
		}
		if n == 0 {
			kind = piccheck.KindNone
			return nil
		}
		s.reveil(tx)
		return nil
	})
	s.forgetSetting(picUsedKey)
	if err != nil {
		return piccheck.KindNone, picscan.Mark{}, err
	}
	return kind, mark, nil
}

// DealPics 把有了结果的图收尾：刚盖住的，用了它的楼层放进举报队列，该藏的先藏起来；版主刚看过的，用了它的别处一起变。
// 返回藏掉了哪几个主题。做到一半断了，下次接着做（told 还是假的）。没有接服务时也要做。
func (s *Service) DealPics(ctx context.Context) (hidden []int, err error) {
	for {
		c, err := s.db.PicCheck.Query().
			Where(piccheck.StatusNotIn(piccheck.StatusPending), piccheck.Told(false)).
			Order(piccheck.ByID()).First(ctx)
		if ent.IsNotFound(err) {
			return hidden, nil
		}
		if err != nil {
			return hidden, err
		}
		if c.Status == piccheck.StatusVeiled {
			gone, err := s.tellPic(ctx, c)
			hidden = append(hidden, gone...)
			if err != nil {
				return hidden, err
			}
		} else if err := s.afterJudge(ctx, c); err != nil {
			return hidden, err
		}
		// 这中间又有变动的（tries 变了）再来一遍。
		err = s.tx(ctx, func(tx *ent.Tx) error {
			return tx.PicCheck.Update().Where(piccheck.ID(c.ID), piccheck.StatusEQ(c.Status), piccheck.Tries(c.Tries)).SetTold(true).Exec(ctx)
		})
		if err != nil {
			return hidden, err
		}
	}
}

// tellPic 把用了图 c 的楼层都放进举报队列。
func (s *Service) tellPic(ctx context.Context, c *ent.PicCheck) (hidden []int, err error) {
	if err := s.picsOut(ctx, c); err != nil || c.PostID == 0 {
		return nil, err
	}
	in := []predicate.Post{postsFrom(c.PostID - picSlack), usesPic(c)}
	if picWant(c) == "" {
		in = []predicate.Post{post.ID(c.PostID)}
	}
	ids, err := s.db.Post.Query().Where(in...).Where(post.DeletedByIsNil()).Order(post.ByID()).Limit(picPosts).IDs(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		gone, err := s.tellPost(ctx, id)
		if err != nil {
			return hidden, err
		}
		if gone > 0 {
			hidden = append(hidden, gone)
		}
	}
	return hidden, nil
}

// tellPost 把一层有图盖住的楼放进举报队列，把握大的色情图按设置先藏起来。整个主题都藏掉时返回主题的编号。
func (s *Service) tellPost(ctx context.Context, postID int) (gone int, err error) {
	set, err := s.PicReview(ctx)
	if err != nil {
		return 0, err
	}
	err = s.tx(ctx, func(tx *ent.Tx) error {
		gone = 0
		p, t, err := s.postForPics(ctx, tx, postID)
		if err != nil || p == nil {
			return err
		}
		if p.DeletedBy != nil || t.DeletedBy != nil {
			return nil // 已经有人删掉了
		}
		tucked := p.DeletedAt != nil || t.DeletedAt != nil // 已经因为别的先藏起来了，不用再藏，还是要让版主知道
		rows, err := s.picRowsOf(ctx, tx, p, piccheck.StatusVeiled)
		if err != nil || len(rows) == 0 {
			return err
		}
		author, err := tx.User.Get(ctx, p.AuthorID)
		if err != nil || CanModerateBoard(author, t.BoardID) {
			return err
		}
		worst := slices.MinFunc(rows, func(a, b *ent.PicCheck) int { return cmp.Compare(picRank(a), picRank(b)) })
		if err := s.reportPics(ctx, tx, p.ID, worst.Kind); err != nil {
			return err
		}
		if tucked || !set.Hide || picRank(worst) > 0 || p.Floor == 1 && (t.Pinned || t.FeaturedAt != nil) {
			return nil
		}
		if ok, err := canTuck(ctx, tx, t, p); err != nil || !ok {
			return err
		}
		if err := s.markHidden(ctx, tx, p, aicheck.HiddenByImages); err != nil {
			return err
		}
		if p.Floor == 1 {
			gone = t.ID
		}
		return s.tuck(ctx, tx, t, p)
	})
	return gone, err
}

// reportPics 记一条系统自动的举报：这层楼有图盖着。已经有一条没处理的就不再记。
func (s *Service) reportPics(ctx context.Context, tx *ent.Tx, postID int, kind piccheck.Kind) error {
	open, err := tx.Report.Query().Where(openPicReport(postID)...).Exist(ctx)
	if err != nil || open {
		return err
	}
	r, err := tx.Report.Create().SetPostID(postID).SetReason(report.ReasonImage).SetNote(string(kind)).SetCreatedAt(s.Now()).Save(ctx)
	if err != nil {
		return err
	}
	s.emit(tx, Event{Kind: EventReport, ID: r.ID})
	return nil
}

// picRank 是哪张最要紧：把握大的色情是 0，拿不准的色情是 1，别的是 2。
func picRank(c *ent.PicCheck) int {
	switch {
	case c.Kind == piccheck.KindPorn && c.Sure:
		return 0
	case c.Kind == piccheck.KindPorn:
		return 1
	}
	return 2
}

func openPicReport(postID int) []predicate.Report {
	return []predicate.Report{report.PostID(postID), report.ReasonEQ(report.ReasonImage), report.StatusEQ(report.StatusOpen)}
}

// postForPics 锁住一层楼和它的主题，不管看不看得到那个版块。已经没有了的返回 nil。
func (s *Service) postForPics(ctx context.Context, tx *ent.Tx, postID int) (*ent.Post, *ent.Thread, error) {
	p, t, err := s.postAndThread(ctx, tx, postID, s.picSystem())
	if errors.Is(err, ErrNotFound) {
		return nil, nil, nil
	}
	return p, t, err
}

// picSystem 是后台自己去动帖子时用的身份，哪个版块都看得到。它不会被记成是谁做的。
func (s *Service) picSystem() *ent.User { return &ent.User{Role: user.RoleAdmin} }

// picRowsOf 是楼层 p 里状态是 st 的图。
func (s *Service) picRowsOf(ctx context.Context, tx *ent.Tx, p *ent.Post, st ...piccheck.Status) ([]*ent.PicCheck, error) {
	keys, _ := s.picKeys(p.BodyHTML)
	if len(keys) == 0 {
		return nil, nil
	}
	return tx.PicCheck.Query().Where(piccheck.KeyIn(keys...), piccheck.StatusIn(st...)).Order(piccheck.ByKey()).All(ctx)
}

// ---- 列表里的小图、星图：另外存着的缩小的图也要收起来 ----

func (s *Service) picsOut(ctx context.Context, c *ent.PicCheck) error {
	want := picWant(c)
	if want == "" {
		return nil
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		err := tx.Thread.Update().Where(thread.ImageURLContains(want), thread.Or(thread.ImageThumbNEQ(""), thread.ImageTodo(ImageMake))).
			SetImageThumb("").SetImageTodo(ImageDone).Modify(sameUpdatedAt).Exec(ctx)
		if err != nil {
			return err
		}
		in := pic.SrcContains(want)
		if err := s.freePics(ctx, tx, in); err != nil {
			return err
		}
		return tx.Pic.Update().Where(in).SetState(picBad).SetThumb("").SetBig("").SetHash("").Exec(ctx)
	})
}

// picsIn 是版主说没问题以后，把小图重新做出来。
func (s *Service) picsIn(ctx context.Context, c *ent.PicCheck) error {
	want := picWant(c)
	if want == "" {
		return nil
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		ts, err := tx.Thread.Query().Where(thread.ImageURLContains(want), thread.ImageThumb(""), thread.DeletedAtIsNil()).Limit(picPosts).IDs(ctx)
		if err != nil {
			return err
		}
		if len(ts) > 0 {
			if err := tx.Thread.Update().Where(thread.IDIn(ts...)).SetImageTodo(ImageMake).Modify(sameUpdatedAt).Exec(ctx); err != nil {
				return err
			}
			for _, id := range ts {
				s.emit(tx, Event{Kind: EventCover, ThreadID: id})
			}
		}
		ps, err := tx.Pic.Query().Where(pic.SrcContains(want), pic.State(picBad)).Limit(picPosts).Select(pic.FieldPostID).Ints(ctx)
		if err != nil || len(ps) == 0 {
			return err
		}
		if err := tx.Pic.Update().Where(pic.SrcContains(want), pic.State(picBad)).SetState(picTodo).Exec(ctx); err != nil {
			return err
		}
		slices.Sort(ps)
		for _, id := range slices.Compact(ps) {
			s.emit(tx, Event{Kind: EventPics, ID: id})
		}
		return nil
	})
}

func picWant(c *ent.PicCheck) string {
	if ownKey(c.Key) {
		return c.Key
	}
	return c.Src
}

// ---- 版主处理 ----

// JudgePics 是版主看过楼层 postID 里盖住的图：ok 是没问题，放回来；不然移除，帖子留着。key 是哪一张，空的是这层楼里等着看的全部。
// 处理完了，因为图片先藏起来的帖子也放回来：图没事，或者图已经拿掉了。指明了 key 时，以前移除的能放回来，放回来过的也能移除。
func (s *Service) JudgePics(ctx context.Context, actor *ent.User, postID int, ok bool, key string) error {
	if !IsModerator(actor) {
		return ErrForbidden
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		p, t, err := s.postAndThread(ctx, tx, postID, actor)
		if err != nil {
			return err
		}
		if !CanModerateThread(actor, t) {
			return ErrForbidden
		}
		from := []piccheck.Status{piccheck.StatusVeiled}
		if key != "" && ok {
			from = append(from, piccheck.StatusRemoved, piccheck.StatusDropped)
		} else if key != "" {
			from = append(from, piccheck.StatusCleared)
		}
		rows, err := s.picRowsOf(ctx, tx, p, from...)
		if err != nil {
			return err
		}
		if key != "" {
			rows = slices.DeleteFunc(rows, func(c *ent.PicCheck) bool { return c.Key != key })
		}
		if len(rows) == 0 {
			return nil // 别人刚处理过
		}
		to, action := piccheck.StatusRemoved, modlog.ActionPicRemove
		if ok {
			to, action = piccheck.StatusCleared, modlog.ActionPicClear
		}
		err = s.writeLog(ctx, tx, actor, modLog{action: action, thread: t, floor: p.Floor, targetUser: p.AuthorID, detail: picKinds(rows)})
		if err != nil {
			return err
		}
		if err := s.picsDone(ctx, tx, actor, t, p, rows, ok, true); err != nil { // 先放帖子（要锁人）再改图，先后见 locks.go
			return err
		}
		return s.setPics(ctx, tx, actor, rows, to)
	})
}

// setPics 把这几张图记成 actor 看过了。用了它们的别处由后台去变（见 DealPics）。
func (s *Service) setPics(ctx context.Context, tx *ent.Tx, actor *ent.User, rows []*ent.PicCheck, to piccheck.Status) error {
	if len(rows) == 0 {
		return nil
	}
	for _, c := range rows { // 一行一行按 key 的先后改，几个人同时处理时不会互相等
		err := tx.PicCheck.UpdateOneID(c.ID).SetStatus(to).SetTold(false).AddTries(1).
			SetHandledBy(actor.ID).SetHandledAt(s.Now()).Exec(ctx)
		if err != nil {
			return err
		}
	}
	s.reveil(tx)
	s.emit(tx, Event{Kind: EventPicCheck})
	return nil
}

// picKinds 是这几张图各是哪一类，记进管理日志。
func picKinds(rows []*ent.PicCheck) string {
	var out []string
	for _, c := range rows {
		if k := string(c.Kind); !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return strings.Join(out, " ")
}

// picsDone 在楼层 p 的图都看完以后收尾：那条举报算处理了，因为图片先藏起来的放回来。除了 seen 还有没看的时什么也不做。
// back 为假时不放回来，留给版主决定（图是在别处移除的）。
func (s *Service) picsDone(ctx context.Context, tx *ent.Tx, actor *ent.User, t *ent.Thread, p *ent.Post, seen []*ent.PicCheck, ok, back bool) error {
	left, err := s.picRowsOf(ctx, tx, p, piccheck.StatusVeiled)
	if err != nil {
		return err
	}
	for _, c := range left {
		if !slices.ContainsFunc(seen, func(x *ent.PicCheck) bool { return x.ID == c.ID }) {
			return nil
		}
	}
	if Hidden(t, p) {
		by, err := tx.AICheck.Query().Where(aicheck.PostID(p.ID), aicheck.StatusEQ(aicheck.StatusHidden), aicheck.HiddenByEQ(aicheck.HiddenByImages)).Exist(ctx)
		if err != nil {
			return err
		}
		if by {
			if !back {
				return nil
			}
			if p.Floor == 1 {
				_, err = s.restoreThread(ctx, tx, actor, t)
			} else {
				_, err = s.restorePost(ctx, tx, actor, t, p)
			}
			if err != nil {
				return err
			}
		}
	}
	st := report.StatusResolved
	if ok {
		st = report.StatusDismissed
	}
	return tx.Report.Update().Where(openPicReport(p.ID)...).
		SetStatus(st).SetHandledBy(actor.ID).SetHandledAt(s.Now()).Exec(ctx)
}

// uploadedBy 说明 userID 传过哈希是 hash 的图片没有。
func (s *Service) uploadedBy(ctx context.Context, userID int, hash string) (bool, error) {
	return s.db.Upload.Query().Where(entupload.UserID(userID), entupload.Hash(hash)).Exist(ctx)
}

// afterJudge 是版主看过一张图以后，用了它的别处一起变：没问题的，因为它先藏起来的帖子放回来；移除了的，
// 只盖着图的那些不用再看，藏着的帖子还留给版主决定。
func (s *Service) afterJudge(ctx context.Context, c *ent.PicCheck) error {
	ok := c.Status == piccheck.StatusCleared
	turn := s.picsOut
	if ok {
		turn = s.picsIn
	}
	if err := turn(ctx, c); err != nil || c.HandledBy == nil || picWant(c) == "" {
		return err
	}
	actor, err := s.db.User.Get(ctx, *c.HandledBy)
	if err != nil {
		return err
	}
	ids, err := s.db.Post.Query().
		Where(usesPic(c), post.HasReportsWith(report.ReasonEQ(report.ReasonImage), report.StatusEQ(report.StatusOpen))).
		Order(post.ByID()).Limit(picPosts).IDs(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		err := s.tx(ctx, func(tx *ent.Tx) error {
			p, t, err := s.postForPics(ctx, tx, id)
			if err != nil || p == nil {
				return err
			}
			return s.picsDone(ctx, tx, actor, t, p, nil, ok, ok)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// picsBack 是版主说楼层 p 没问题（忽略举报、恢复显示）时：里面盖着的图也没问题，帖子删掉时跟着移除的也放回来。
// clear 为假是恢复作者自己删的帖子：图还没人看过，重新放进举报队列。
func (s *Service) picsBack(ctx context.Context, tx *ent.Tx, actor *ent.User, p *ent.Post, clear bool) error {
	rows, err := s.picRowsOf(ctx, tx, p, piccheck.StatusVeiled, piccheck.StatusDropped)
	if err != nil || len(rows) == 0 {
		return err
	}
	if !clear {
		if rows = slices.DeleteFunc(rows, func(c *ent.PicCheck) bool { return c.Status != piccheck.StatusVeiled }); len(rows) == 0 {
			return nil
		}
		return s.reportPics(ctx, tx, p.ID, rows[0].Kind)
	}
	if err := s.setPics(ctx, tx, actor, rows, piccheck.StatusCleared); err != nil {
		return err
	}
	return tx.Report.Update().Where(openPicReport(p.ID)...).
		SetStatus(report.StatusDismissed).SetHandledBy(actor.ID).SetHandledAt(s.Now()).Exec(ctx)
}

// picsDropped 是版主删掉这些楼层时：里面等着看的图也有结论了，别处再用也不给看。作者删自己的帖子不算，图还盖着。
// 要在那些举报标成已处理以前做：照没处理的举报找是哪几层楼。
func (s *Service) picsDropped(ctx context.Context, tx *ent.Tx, actor *ent.User, where predicate.Post) error {
	if !IsModerator(actor) || !s.AnyVeiled() {
		return nil
	}
	ps, err := tx.Post.Query().
		Where(where, post.AuthorIDNEQ(actor.ID), post.HasReportsWith(report.ReasonEQ(report.ReasonImage), report.StatusEQ(report.StatusOpen))).
		Select(post.FieldBodyHTML).All(ctx)
	if err != nil {
		return err
	}
	var rows []*ent.PicCheck
	for _, p := range ps {
		got, err := s.picRowsOf(ctx, tx, p, piccheck.StatusVeiled)
		if err != nil {
			return err
		}
		rows = append(rows, got...)
	}
	slices.SortFunc(rows, func(a, b *ent.PicCheck) int { return cmp.Compare(a.Key, b.Key) })
	rows = slices.CompactFunc(rows, func(a, b *ent.PicCheck) bool { return a.ID == b.ID })
	return s.setPics(ctx, tx, actor, rows, piccheck.StatusDropped)
}

// picsGone 是作者改了自己的帖子以后：盖着的图都拿掉了，那条举报就不用看了。
func (s *Service) picsGone(ctx context.Context, tx *ent.Tx, actor *ent.User, p *ent.Post) error {
	open, err := tx.Report.Query().Where(openPicReport(p.ID)...).Exist(ctx)
	if err != nil || !open {
		return err
	}
	left, err := s.picRowsOf(ctx, tx, p, piccheck.StatusVeiled)
	if err != nil || len(left) > 0 {
		return err
	}
	return tx.Report.Update().Where(openPicReport(p.ID)...).
		SetStatus(report.StatusResolved).SetHandledBy(actor.ID).SetHandledAt(s.Now()).Exec(ctx)
}

// ---- 头像 ----

// PicAvatar 是一个盖住的头像。
type PicAvatar struct {
	User *ent.User
	Veil *Veil
}

// VeiledAvatars 是还等着版主看的头像，最新的在前。只给全站版主和管理员。
func (s *Service) VeiledAvatars(ctx context.Context, viewer *ent.User) ([]PicAvatar, error) {
	if !CanModerate(viewer) {
		return nil, nil
	}
	var in []predicate.User
	keys := map[string]*Veil{}
	for _, v := range s.veilMap() {
		if v.AvatarOf > 0 && !v.Gone {
			keys[v.Key] = v
			in = append(in, user.AvatarContains(v.Key))
		}
	}
	if len(in) == 0 {
		return nil, nil
	}
	// 照现在用着的头像找：换掉了的不用再看，几个人用了同一张的都列出来。
	us, err := s.db.User.Query().Where(user.DeletedAtIsNil(), user.Or(in...)).Order(user.ByID()).Limit(picPosts).All(ctx)
	if err != nil {
		return nil, err
	}
	var out []PicAvatar
	for _, u := range us {
		if v := keys[s.PicKey(u.Avatar)]; v != nil {
			out = append(out, PicAvatar{u, v})
		}
	}
	slices.SortStableFunc(out, func(a, b PicAvatar) int { return b.Veil.At.Compare(a.Veil.At) })
	return out, nil
}

// JudgeAvatar 是版主看过 userID 盖住的头像：ok 是没问题，放回来；不然一直显示文字头像，直到他换一张。
func (s *Service) JudgeAvatar(ctx context.Context, actor *ent.User, userID int, ok bool) error {
	if !CanModerate(actor) {
		return ErrForbidden
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		u, err := tx.User.Get(ctx, userID)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil || u.Avatar == "" {
			return err
		}
		from := []piccheck.Status{piccheck.StatusVeiled}
		if ok {
			from = append(from, piccheck.StatusRemoved, piccheck.StatusDropped)
		}
		rows, err := tx.PicCheck.Query().Where(piccheck.Key(s.PicKey(u.Avatar)), piccheck.StatusIn(from...)).All(ctx)
		if err != nil || len(rows) == 0 {
			return err
		}
		to, action := piccheck.StatusRemoved, modlog.ActionPicRemove
		if ok {
			to, action = piccheck.StatusCleared, modlog.ActionPicClear
		}
		if err := s.setPics(ctx, tx, actor, rows, to); err != nil {
			return err
		}
		return s.writeLog(ctx, tx, actor, modLog{action: action, targetUser: u.ID, subject: u.Username, detail: picKinds(rows)})
	})
}

// ---- 后台 ----

// PicStats 是最近 PicStatDays 天的统计。
type PicStats struct {
	Checked int // 看了几张
	Caught  int // 其中有问题的
	Removed int // 版主移除的，包括连帖子删掉的
	Cleared int // 版主说没问题的
	Open    int // 还等着版主看的：几层楼，加几个头像
	Missed  int // 没看成、没轮到的
	Waiting int // 排着队的
}

// PicStats 数一数最近 PicStatDays 天看得怎么样。
func (s *Service) PicStats(ctx context.Context) (PicStats, error) {
	var rows []struct {
		Status piccheck.Status `json:"status"`
		N      int             `json:"n"`
	}
	var a PicStats
	err := s.db.PicCheck.Query().
		Where(piccheck.QueuedAtGT(s.Now().AddDate(0, 0, -PicStatDays))).
		GroupBy(piccheck.FieldStatus).Aggregate(ent.As(ent.Count(), "n")).Scan(ctx, &rows)
	if err != nil {
		return a, err
	}
	for _, r := range rows {
		switch r.Status {
		case piccheck.StatusPending:
			a.Waiting += r.N
		case piccheck.StatusOk:
			a.Checked += r.N
		case piccheck.StatusVeiled:
			a.Checked, a.Caught = a.Checked+r.N, a.Caught+r.N
		case piccheck.StatusRemoved, piccheck.StatusDropped:
			a.Checked, a.Removed = a.Checked+r.N, a.Removed+r.N
		case piccheck.StatusCleared:
			a.Checked, a.Cleared = a.Checked+r.N, a.Cleared+r.N
		case piccheck.StatusFailed, piccheck.StatusSkipped:
			a.Missed += r.N
		}
	}
	a.Caught += a.Removed + a.Cleared
	if a.Open, err = s.db.Report.Query().Where(report.ReasonEQ(report.ReasonImage), report.StatusEQ(report.StatusOpen)).Count(ctx); err != nil {
		return a, err
	}
	av, err := s.VeiledAvatars(ctx, s.picSystem())
	a.Open += len(av)
	return a, err
}

// CleanupPics 删掉太久以前没问题的、没看成的记录（关掉以后还排着队的也算）。盖着的、版主看过的一直留着，不然再用一次又要重新来。
func (s *Service) CleanupPics(ctx context.Context) (n int, err error) {
	err = s.tx(ctx, func(tx *ent.Tx) error {
		n, err = tx.PicCheck.Delete().Where(piccheck.QueuedAtLT(s.Now().Add(-PicKeep)),
			piccheck.StatusIn(piccheck.StatusPending, piccheck.StatusOk, piccheck.StatusFailed, piccheck.StatusSkipped)).Exec(ctx)
		return err
	})
	return n, err
}
