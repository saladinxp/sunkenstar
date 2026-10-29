package web

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/upload"
	"sunkenstar/internal/version"
	"sunkenstar/internal/video"
)

// 视频封面：有人发了视频帖、1 楼换了视频（forum.EventVideo）时在后台去抓；启动时和每小时再补抓没抓到的
// （刚才连不上、网站限流，或者是这个功能出现以前发的视频帖）。
// 抓到的图缩成两张和上传的图片存在一起：本地目录里的会跟着备份走。

const (
	coverSide  = 1280 // 帖子页大播放器的底图，长边最多这么大
	thumbSide  = 480  // 列表里的小图：最宽的纳米卡片在高清屏上也够用
	coverBatch = 20   // 每次补抓最多几个主题
)

// coverQueue 管着后台抓封面的任务。
type coverQueue struct {
	mu      sync.Mutex
	fetch   *video.Fetcher  // nil 表示不抓封面
	base    context.Context // StartBackground 给的，程序退出时取消
	running map[int]bool    // 正在抓的主题
	filling bool            // 正在补抓
	sem     chan struct{}   // 同时最多抓两个
	wg      sync.WaitGroup
}

func newCoverQueue(enabled bool) *coverQueue {
	q := &coverQueue{base: context.Background(), running: map[int]bool{}, sem: make(chan struct{}, 2)}
	if enabled {
		q.fetch = &video.Fetcher{UserAgent: "SunkenStar/" + version.Version}
	}
	return q
}

// claim 占住主题 id：已经有人在抓它时返回 false。
func (q *coverQueue) claim(id int) (*video.Fetcher, context.Context, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.fetch == nil || q.running[id] {
		return nil, nil, false
	}
	q.running[id] = true
	return q.fetch, q.base, true
}

func (q *coverQueue) release(id int) {
	q.mu.Lock()
	delete(q.running, id)
	q.mu.Unlock()
}

// SetVideoFetcher 换掉抓封面用的 Fetcher（测试里换成不连外网的）；nil 表示不抓封面。
func (s *Server) SetVideoFetcher(f *video.Fetcher) {
	s.covers.mu.Lock()
	s.covers.fetch = f
	s.covers.mu.Unlock()
}

// WaitCovers 等后台正在抓的封面，最多等到 ctx 结束。
func (s *Server) WaitCovers(ctx context.Context) {
	done := make(chan struct{})
	go func() {
		s.covers.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// queueCover 在后台抓主题 id 的封面，不等它抓完。
func (s *Server) queueCover(id int) {
	if s.svc.Gate().Frozen() {
		return // 正在切换服务器：冻结解除后补抓
	}
	f, base, ok := s.covers.claim(id)
	if !ok {
		return
	}
	s.covers.wg.Add(1)
	go func() {
		defer s.covers.wg.Done()
		defer s.covers.release(id)
		ctx, cancel := context.WithTimeout(base, 2*time.Minute)
		defer cancel()
		select {
		case s.covers.sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		defer func() { <-s.covers.sem }()
		t, err := s.svc.DB().Thread.Get(ctx, id)
		if err != nil {
			if !ent.IsNotFound(err) && ctx.Err() == nil {
				s.log.Error("读主题失败", "thread", id, "err", err)
			}
			return
		}
		s.coverThread(ctx, f, t)
	}()
}

// backfillCovers 补抓还没抓过封面的视频帖，一个一个来，不和发帖抢。
func (s *Server) backfillCovers(ctx context.Context) {
	q := s.covers
	q.mu.Lock()
	if q.fetch == nil || q.filling || s.svc.Gate().Frozen() {
		q.mu.Unlock()
		return // 不抓封面，上一轮补抓还没完，或者正在切换服务器（写入冻结）
	}
	q.filling = true
	q.mu.Unlock()
	defer func() {
		q.mu.Lock()
		q.filling = false
		q.mu.Unlock()
	}()
	todo, err := s.svc.CoverTodo(ctx, coverBatch)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Error("找要抓封面的视频帖失败", "err", err)
		}
		return
	}
	for _, t := range todo {
		f, _, ok := s.covers.claim(t.ID)
		if !ok {
			continue // 发帖时排上的那个正在抓
		}
		s.covers.wg.Add(1)
		func() {
			defer s.covers.wg.Done()
			defer s.covers.release(t.ID)
			c, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			s.coverThread(c, f, t)
		}()
		if ctx.Err() != nil {
			return
		}
	}
}

// logCoverErr 记下"记录封面失败"。论坛正在切换服务器（写入冻结）时不算出错：
// 冻结解除后补抓会再来，切换完成的话新站自己会抓。
func logCoverErr(ctx context.Context, log *slog.Logger, err error) {
	switch {
	case ctx.Err() != nil:
	case errors.Is(err, db.ErrFrozen):
		log.Info("论坛正在切换服务器，封面以后再记")
	default:
		log.Error("记录封面失败", "err", err)
	}
}

// coverThread 抓主题 t 的封面，存好以后记到主题上。
// 拿不到封面（网站不支持、视频不在了、图片坏的）也记下来，以后不再抓；连不上、限流的下次再试。
func (s *Server) coverThread(ctx context.Context, f *video.Fetcher, t *ent.Thread) {
	log := s.log.With("thread", t.ID, "video", t.VideoURL)
	// none 记下"拿不到封面"；网站回答了的标题、作者和时长（c 不为空时）照样记下，信息栏里用。
	none := func(reason error, c *video.Cover) {
		log.Debug("视频帖没有封面", "reason", reason)
		var vc forum.VideoCover
		if c != nil {
			vc = forum.VideoCover{Duration: c.Duration, Title: c.Title, Author: c.Author}
		}
		if _, err := s.svc.SetVideoCover(ctx, t.ID, t.VideoURL, vc); err != nil {
			logCoverErr(ctx, log, err)
		}
	}
	v, ok := video.Parse(t.VideoURL)
	if !ok {
		none(errors.New("地址认不出来"), nil)
		return
	}
	c, err := f.Fetch(ctx, v)
	if errors.Is(err, video.ErrNoCover) {
		none(err, c)
		return
	}
	if err != nil {
		if ctx.Err() == nil {
			log.Warn("抓视频封面失败，过一阵再试", "err", err)
		}
		return
	}

	// 解码、缩小和用户上传的图片共用一个限制，同时最多处理两张。
	select {
	case s.imgSem <- struct{}{}:
	case <-ctx.Done():
		return
	}
	big, err := upload.Thumb(c.Image, coverSide, coverSide)
	var small *upload.Image
	if err == nil {
		small, err = upload.Thumb(c.Image, thumbSide, thumbSide)
	}
	<-s.imgSem
	if err != nil {
		none(err, c) // 网站给的不是图片，或者坏了
		return
	}

	now := s.svc.Now()
	var urls [2]string
	for i, im := range []*upload.Image{big, small} {
		if urls[i], err = s.store.Put(ctx, im.Key(now), im.Data); err != nil {
			if ctx.Err() == nil {
				log.Error("保存视频封面失败", "storage", s.cfg.UploadStorage, "err", err)
			}
			return
		}
	}
	saved, err := s.svc.SetVideoCover(ctx, t.ID, t.VideoURL, forum.VideoCover{Cover: urls[0], Thumb: urls[1], Duration: c.Duration, Title: c.Title, Author: c.Author})
	if err != nil {
		logCoverErr(ctx, log, err)
		return
	}
	if saved {
		log.Info("抓到了视频封面", "duration", c.Duration)
	}
}
