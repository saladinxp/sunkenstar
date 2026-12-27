package web

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"sunkenstar/internal/config"
	"sunkenstar/internal/db"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/upload"
	"sunkenstar/internal/web/views"
)

// 没用上的图自动清：什么算没用上、等多久见 forum 包 picclean.go，这里管什么时候跑、怎么把文件删掉。

// picSweep 是后台清图的状态，一次只跑一遍。
type picSweep struct {
	mu   sync.Mutex
	done chan struct{} // 正在跑，跑完关掉；没在跑时是 nil
	fail time.Time     // 上次没跑成是什么时候：过一小时再试，不要每分钟把整个数据库翻一遍
}

// picCleanWait 是打开以后最多等多久：小站一眨眼就数完了，页面上直接看得到。
const picCleanWait = 1500 * time.Millisecond

// startPicClean 该清的时候在后台清一遍，返回的通道在清完时关掉；不用清时返回 nil。
func (s *Server) startPicClean(ctx context.Context) <-chan struct{} {
	h := &s.sweep
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.done != nil {
		return h.done
	}
	if ctx.Err() != nil || s.svc.Gate().Frozen() || time.Since(h.fail) < time.Hour {
		return nil
	}
	due, err := s.svc.PicCleanDue(ctx)
	if err != nil || !due {
		if err != nil && ctx.Err() == nil {
			s.log.Error("清理没用上的图失败", "err", err)
		}
		return nil
	}
	done := make(chan struct{})
	h.done = done
	go func() {
		ok := s.cleanPics(ctx)
		h.mu.Lock()
		if h.done, h.fail = nil, (time.Time{}); !ok {
			h.fail = time.Now()
		}
		h.mu.Unlock()
		close(done)
	}()
	return done
}

func (s *Server) cleanPics(ctx context.Context) bool {
	before, err := s.svc.PicTally(ctx)
	if err != nil {
		s.log.Error("清理没用上的图失败", "err", err)
		return false
	}
	c, err := s.svc.CleanPics(ctx, s.removePic)
	switch {
	case err == nil:
	case ctx.Err() != nil || errors.Is(err, db.ErrFrozen):
		return true // 正在关，或者正在切换服务器：不是出错，下次接着来
	default:
		s.log.Error("清理没用上的图失败", "err", err)
		return false
	}
	if n := c.Gone.N - before.Gone.N; n > 0 {
		s.log.Info("清理没用上的图", "count", n, "bytes", c.Gone.Bytes-before.Gone.Bytes)
	}
	return true
}

// removePic 删掉存着的一张图。以前存在本地、后来换成对象存储的站两边都可能有。
func (s *Server) removePic(ctx context.Context, key string) error {
	x := s.ext()
	had, err := upload.RemoveImage(s.cfg.UploadDir(), key)
	if err == nil {
		bucket, now := x.bucket()
		if bucket != nil && (now || !had) {
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			err = bucket.Delete(ctx, key)
		}
	}
	if err != nil && ctx.Err() == nil {
		s.log.Error("没用上的图删不掉", "key", key, "err", err)
	}
	return err
}

// bucket 是存图片的对象存储，没设时是 nil。现在不往里存了、那几项设置还在的，now 是假。
func (x *external) bucket() (b *upload.S3, now bool) {
	if b, ok := x.store.(*upload.S3); ok {
		return b, true
	}
	c := *x.cfg
	c.UploadStorage = config.StorageS3
	st, err := c.UploadStore()
	if err != nil {
		return nil, false
	}
	return st.(*upload.S3), false
}

func (s *Server) picCleanSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx, u := r.Context(), currentUser(r.Context())
	on := r.PostFormValue("on") == "1"
	if err := s.svc.SetPicClean(ctx, u, on); err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员改了自动清图", "user", u.Username, "on", on)
	if on {
		s.sweep.mu.Lock()
		s.sweep.fail = time.Time{}
		s.sweep.mu.Unlock()
		if done := s.startPicClean(s.background()); done != nil {
			select {
			case <-done:
			case <-time.After(picCleanWait):
			case <-ctx.Done():
			}
		}
	}
	redirect(w, r, "/admin/storage?done=clean#pc")
}

// fillClean 准备后台那张卡要的东西。
func (s *Server) fillClean(ctx context.Context, d *views.PicCleanData) (err error) {
	var set forum.PicClean
	if set, err = s.svc.PicCleanSettings(ctx); err != nil {
		return err
	}
	d.On, d.Loc, d.Now = set.On, s.svc.Zone(), s.svc.Now()
	if d.Tally, err = s.svc.PicTally(ctx); err != nil {
		return err
	}
	if d.Tally.At.Before(set.Since) { // 关过一阵又打开的，以前数的不算数
		d.Tally = forum.PicTally{Gone: d.Tally.Gone}
	}
	s.sweep.mu.Lock()
	d.Busy = s.sweep.done != nil
	s.sweep.mu.Unlock()
	return nil
}
