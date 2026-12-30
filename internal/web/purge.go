package web

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"sunkenstar/internal/db"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/say"
	"sunkenstar/internal/upload"
	"sunkenstar/internal/web/views"
)

// 彻底删除：确认页，和把图、附件的文件真的删掉。清掉哪些内容、图要不要留见 forum 包 purge.go、purgefiles.go。

// purgeWait 是点了删除以后最多等多久：图一般一眨眼就删完了，对象存储慢的回去以后接着删。
const purgeWait = 8 * time.Second

// purgeSweep 是后台删文件的状态，一次只跑一遍。
type purgeSweep struct {
	mu    sync.Mutex
	done  chan struct{} // 正在跑，跑完关掉；没在跑时是 nil
	again bool          // 跑着的时候又删了帖子，跑完再来一遍
	pics  keyLocks      // 一张图正在存、正在删时锁着，别把刚存进来的删了
	wal   atomic.Bool   // SQLite 的 WAL 清过了，里面没有刚彻底删掉的字。刚启动时是 false：上次也许没来得及
	stray time.Time     // 什么时候再找一遍删掉了又冒出来的，只有正在跑的那一遍用
}

// startPurge 在后台删记下来要删的图和附件，返回的通道在删完时关掉。now 是真时，没到再试的时候的也试。
func (s *Server) startPurge(ctx context.Context, now bool) <-chan struct{} {
	h := &s.purge
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.done != nil {
		h.again = h.again || now
		return h.done
	}
	done := make(chan struct{})
	h.done = done
	go func() {
		defer close(done)
		for {
			if !s.purge.wal.Swap(true) {
				ok, err := db.EmptyWAL(ctx, s.svc.DB())
				if err != nil && ctx.Err() == nil {
					s.log.Warn("彻底删除以后清 WAL 失败，过一会儿再试", "err", err)
				}
				if !ok {
					s.purge.wal.Store(false)
				}
			}
			err := s.svc.SweepPurged(ctx, now, s.removePurged)
			if err != nil && ctx.Err() == nil && !errors.Is(err, db.ErrFrozen) {
				s.log.Error("彻底删除的图没删完", "err", err)
			}
			if at := time.Now(); !now && at.After(h.stray) { // 启动以后一次，再每小时一次
				h.stray = at.Add(time.Hour)
				if err := s.svc.EachGone(ctx, s.removeStray); err != nil && ctx.Err() == nil {
					s.log.Error("彻底删除的图又冒出来了，没删掉", "err", err)
				}
			}
			h.mu.Lock()
			if !h.again || ctx.Err() != nil {
				h.done, h.again = nil, false
				h.mu.Unlock()
				return
			}
			h.again, now = false, true
			h.mu.Unlock()
		}
	}()
	return done
}

var errRestored = say.New("又传上来了")

// removePurged 删掉存着的一张图或者一个附件：本地的、对象存储里的、异地备份里的都删。
func (s *Server) removePurged(ctx context.Context, key string) (err error) {
	defer func() {
		if err != nil && ctx.Err() == nil && !errors.Is(err, errRestored) {
			s.log.Error("彻底删除的图删不掉，过一会儿再试", "key", key, "err", err)
		}
	}()
	defer s.purge.pics.lock(upload.HashOf(key))()
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if !upload.IsImage(key) {
		ok, err := upload.RemoveFile(s.cfg.UploadDir(), key, time.Minute)
		if err == nil && !ok {
			err = say.New("附件刚存进来不到一分钟")
		}
		if err != nil {
			return err
		}
		return s.bak.RemoveImage(ctx, key)
	}
	if gone, err := s.svc.PicPurged(ctx, key); err != nil {
		return err
	} else if !gone {
		return errRestored
	}
	if _, err := upload.RemoveImage(s.cfg.UploadDir(), key); err != nil {
		return err
	}
	// 现在不往对象存储里存了的，以前存过去的也要删。
	if bucket, _ := s.ext().bucket(); bucket != nil {
		if err := bucket.Delete(ctx, key); err != nil {
			return err
		}
	}
	return s.bak.RemoveImage(ctx, key)
}

// removeStray 把已经删掉、又冒出来的文件从本机再删一次，见 EachGone。
func (s *Server) removeStray(ctx context.Context, key string) error {
	defer s.purge.pics.lock(upload.HashOf(key))()
	var ok bool
	var err error
	if !upload.IsImage(key) {
		if _, err = os.Stat(filepath.Join(s.cfg.UploadDir(), filepath.FromSlash(key))); err != nil {
			return nil // 平常都没有
		}
		ok, err = upload.RemoveFile(s.cfg.UploadDir(), key, time.Minute)
	} else if gone, e := s.svc.PicPurged(ctx, key); e != nil || !gone {
		return e
	} else {
		ok, err = upload.RemoveImage(s.cfg.UploadDir(), key)
	}
	if ok {
		s.log.Info("彻底删除过的图又冒出来了，再删一次", "key", key)
	}
	return err
}

// putPic 存一张图。以前彻底删掉过的同一张又传上来了，算新的；正在删的等它删完再存。
func (s *Server) putPic(ctx context.Context, store upload.Store, key string, data []byte) (string, error) {
	hash := upload.HashOf(key)
	defer s.purge.pics.lock(hash)()
	if err := s.svc.KeepPic(ctx, hash); err != nil {
		return "", err
	}
	return store.Put(ctx, key, data)
}

// keyLocks 一个名字一把锁，没人用的不留着。
type keyLocks struct {
	mu sync.Mutex
	m  map[string]*keyLock
}

type keyLock struct {
	sync.Mutex
	n int
}

// lock 锁上 key，返回解锁的函数。
func (l *keyLocks) lock(key string) func() {
	l.mu.Lock()
	k := l.m[key]
	if k == nil {
		if l.m == nil {
			l.m = map[string]*keyLock{}
		}
		k = &keyLock{}
		l.m[key] = k
	}
	k.n++
	l.mu.Unlock()
	k.Lock()
	return func() {
		k.Unlock()
		l.mu.Lock()
		if k.n--; k.n == 0 {
			delete(l.m, key)
		}
		l.mu.Unlock()
	}
}

// ---- 删掉以后 ----

// errPurged 表示这张图彻底删掉了，以后也不会有。
var errPurged = say.New("图片已经彻底删除")

func (s *Server) picPurged(ctx context.Context, key string) bool {
	gone, err := s.svc.PicPurged(ctx, key)
	if err != nil && ctx.Err() == nil {
		s.log.Error("查图片是不是删掉了失败", "err", err)
	}
	return gone
}

// picGone 回一张写着"图片已删除"的图：别的帖子里还写着它的地址，不能让人看到一张裂开的图。
// 状态码只能是 200：回 404、410 的，火狐不肯当图显示。
func (s *Server) picGone(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "image/svg+xml; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	h.Set("X-Robots-Tag", "noindex")
	noStore(w)
	_, _ = io.WriteString(w, goneSVG(i18n.T(r.Context(), "purge.pic_gone")))
}

// goneSVG 用不深不浅的灰，浅色、深色的页面上都看得清。
func goneSVG(text string) string {
	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="360" height="200" viewBox="0 0 360 200" role="img" aria-label="%[1]s">`+
		`<rect x="1" y="1" width="358" height="198" rx="10" fill="#8a8f98" fill-opacity=".12" stroke="#8a8f98" stroke-opacity=".55" stroke-dasharray="5 5"/>`+
		`<g transform="translate(160 56)" fill="none" stroke="#8a8f98" stroke-width="2.6" stroke-linecap="round" stroke-linejoin="round"><path d="M12 6h22a4 4 0 0 1 4 4v18M4 7a4 4 0 0 0-2 3v22a4 4 0 0 0 4 4h26M2 30l9-9 9 9M2 2l36 36"/></g>`+
		`<text x="180" y="134" fill="#8a8f98" font-family="system-ui,-apple-system,'PingFang SC','Microsoft YaHei','Noto Sans CJK SC',sans-serif" font-size="16" text-anchor="middle">%[1]s</text></svg>`, html.EscapeString(text))
}

// ---- 确认页 ----

// purgeBack 是删完、不删时回哪里：从回收站来的回原来那一页，从帖子里来的回帖子。
func purgeBack(v string, replies bool) string {
	if back := safeNext(v); back != "/" {
		return back
	}
	if replies {
		return "/admin/posts?tab=replies_bin"
	}
	return "/admin/posts?tab=bin"
}

// purgeAsk 是 GET /admin/posts/purge?tab=bin&id=…：删之前先看清楚要删什么、里面的图别处还用不用。
func (s *Server) purgeAsk(w http.ResponseWriter, r *http.Request) {
	ctx, q := r.Context(), r.URL.Query()
	me, replies := currentUser(ctx), q.Get("tab") == "replies_bin"
	d := views.PurgeData{Replies: replies, Back: purgeBack(q.Get("back"), replies)}
	var ids, by []int
	for _, v := range q["id"] {
		if id := atoi(v, 0); id > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		redirect(w, r, d.Back)
		return
	}
	var err error
	if d.Plan, err = s.svc.PurgePlan(ctx, me, replies, ids); err != nil {
		s.handleErr(w, r, err)
		return
	}
	for _, it := range d.Plan.Items {
		x := it.Thread.DeletedBy
		if it.Post != nil {
			x = it.Post.DeletedBy
		}
		if x != nil {
			by = append(by, *x)
		}
	}
	if d.By, err = s.svc.UsersByID(ctx, by); err != nil {
		s.serverError(w, r, err)
		return
	}
	noStore(w)
	s.render(w, r, http.StatusOK, views.PurgePage(s.page(r, i18n.T(ctx, "purge.title")), d))
}

func (s *Server) purgePosts(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx, me := r.Context(), currentUser(r.Context())
	replies, ids := r.PostFormValue("tab") == "replies_bin", pickedIDs(r)
	back := purgeBack(r.PostFormValue("back"), replies)
	done, skipped, err := s.svc.Purge(ctx, me, replies, ids, r.PostForm["also"])
	if done > 0 {
		s.purge.wal.Store(false)
		s.log.Info("彻底删除了帖子", "by", me.Username, "replies", replies, "ids", ids, "done", done)
		if !replies {
			s.dropThreads(ids...)
		}
		s.forgetShared()
		select {
		case <-s.startPurge(s.background(), true):
		case <-time.After(purgeWait):
		case <-ctx.Done():
		}
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	left, err := s.svc.PurgeLeft(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	to, err := url.Parse(back)
	if err != nil || to.Path != "/admin/posts" {
		if replies && done > 0 && left == 0 {
			redirect(w, r, back) // 帖子里那一楼已经写着"彻底删除"了
			return
		}
		to, _ = url.Parse(purgeBack("", replies))
	}
	q := to.Query()
	q.Set("done", strconv.Itoa(done))
	q.Set("skipped", strconv.Itoa(skipped))
	q.Set("purged", "1")
	to.RawQuery = q.Encode()
	redirect(w, r, to.String())
}
