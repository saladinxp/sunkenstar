package web

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/say"
	"sunkenstar/internal/upload"
	"sunkenstar/internal/video"
)

// 列表里的封面，两种：
//
//   - 视频封面：从视频网站抓来，缩成大小两张；
//   - 图片的缩略图（纳米风格用）：从 1 楼的第一张图裁出来，见 thumbThread。
//
// 发帖、1 楼换了视频或图片（forum.EventCover）时在后台做；启动时和每小时再补没做的
// （刚才连不上、网站限流，或者是这个功能出现以前发的帖子）。做好的图和上传的图片存在一起：本地目录里的会跟着备份走。

const (
	coverSide  = 1280 // 帖子页大播放器的底图，长边最多这么大
	thumbSide  = 480  // 列表里的小图：最宽的纳米卡片在高清屏上也够用
	thumbTall  = 270  // 图片缩略图裁成 16:9，和视频封面一样
	coverBatch = 20   // 每次补抓最多几个视频帖
	thumbBatch = 1000 // 每次最多补几张图片的缩略图
	thumbFails = 5    // 补缩略图时接连这么多张做不了，这一轮就不补了
	scanBatch  = 200  // 看旧帖子的 1 楼时一次看几个主题

	thumbMaxBytes = 64 << 20 // 原图超过这么大就不做缩略图
)

// coverQueue 管着后台做封面的任务。
type coverQueue struct {
	mu      sync.Mutex
	fetch   *video.Fetcher  // nil 表示不抓视频封面
	base    context.Context // StartBackground 给的，程序退出时取消
	running map[int]bool    // 正在做的主题，值是做的途中又有新的要做
	filling bool            // 正在补
	sem     chan struct{}   // 同时最多做两个
	wg      sync.WaitGroup
}

func newCoverQueue(enabled bool) *coverQueue {
	q := &coverQueue{base: context.Background(), running: map[int]bool{}, sem: make(chan struct{}, 2)}
	if enabled {
		q.fetch = &video.Fetcher{UserAgent: userAgent}
	}
	return q
}

// claim 占住主题 id：已经有人在做它时返回 false，那边做完了会再来一遍。
func (q *coverQueue) claim(id int) (context.Context, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, busy := q.running[id]; busy {
		q.running[id] = true
		return nil, false
	}
	q.running[id] = false
	return q.base, true
}

// release 放开主题 id，返回做的途中是不是又有新的要做（刚发完就改了图）。
func (q *coverQueue) release(id int) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	again := q.running[id]
	delete(q.running, id)
	return again
}

func (q *coverQueue) fetcher() *video.Fetcher {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.fetch
}

// SetVideoFetcher 换掉抓封面用的 Fetcher（测试里换成不连外网的）；nil 表示不抓封面。
func (s *Server) SetVideoFetcher(f *video.Fetcher) {
	s.covers.mu.Lock()
	s.covers.fetch = f
	s.covers.mu.Unlock()
}

// WaitCovers 等后台正在做的封面和星图的小图，最多等到 ctx 结束。
func (s *Server) WaitCovers(ctx context.Context) {
	done := make(chan struct{})
	go func() {
		s.covers.wg.Wait()
		s.wall.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// queueCover 在后台做主题 id 的封面，不等它做完。
func (s *Server) queueCover(id int) {
	if s.svc.Gate().Frozen() {
		return // 正在切换服务器：冻结解除后补
	}
	base, ok := s.covers.claim(id)
	if !ok {
		return
	}
	s.covers.wg.Add(1)
	go func() {
		defer s.covers.wg.Done()
		defer func() {
			if s.covers.release(id) && base.Err() == nil {
				s.queueCover(id)
			}
		}()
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
		if t.ImageTodo == forum.ImageMake {
			_ = s.thumbThread(ctx, t) // 没做成的，里面记了日志，补抓时再试
		}
		if f := s.covers.fetcher(); f != nil && t.VideoURL != t.VideoCoverFor {
			s.coverThread(ctx, f, t)
		}
	}()
}

// backfillCovers 补没做的封面，一个一个来，不和发帖抢。图片的先做：都在自己手里，快。
func (s *Server) backfillCovers(ctx context.Context) {
	q := s.covers
	q.mu.Lock()
	if q.filling || s.svc.Gate().Frozen() {
		q.mu.Unlock()
		return // 上一轮还没补完，或者正在切换服务器（写入冻结）
	}
	q.filling = true
	q.mu.Unlock()
	defer func() {
		q.mu.Lock()
		q.filling = false
		q.mu.Unlock()
	}()
	s.backfillThumbs(ctx)
	if q.fetcher() == nil || ctx.Err() != nil {
		return
	}
	todo, err := s.svc.CoverTodo(ctx, coverBatch)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Error("找要抓封面的视频帖失败", "err", err)
		}
		return
	}
	for _, t := range todo {
		if f := q.fetcher(); f != nil {
			s.fillOne(ctx, t.ID, func(c context.Context) { s.coverThread(c, f, t) })
		}
		if ctx.Err() != nil {
			return
		}
	}
}

// fillOne 补一个主题；发帖时排上的那个正在做它时跳过。
func (s *Server) fillOne(ctx context.Context, id int, do func(context.Context)) {
	if _, ok := s.covers.claim(id); !ok {
		return
	}
	s.covers.wg.Add(1)
	defer s.covers.wg.Done()
	defer func() {
		if s.covers.release(id) && ctx.Err() == nil {
			s.queueCover(id)
		}
	}()
	c, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	do(c)
}

// backfillThumbs 先数还没数过图片的旧帖子，再补缩略图，新的在前。
// 每做一张就歇一样长的时间：旧帖子可能有几万张图，不能把小机器的 CPU 占满。
func (s *Server) backfillThumbs(ctx context.Context) {
	for {
		n, err := s.svc.ScanFirstPosts(ctx, scanBatch)
		if err != nil {
			if ctx.Err() == nil && !errors.Is(err, db.ErrFrozen) {
				s.log.Error("看旧帖子里的视频和图片失败", "err", err)
			}
			return
		}
		if n == 0 {
			break
		}
		select {
		case <-time.After(30 * time.Millisecond): // 帖子很多的站，让别的写入插得进来
		case <-ctx.Done():
			return
		}
	}
	before, made, failed := 0, 0, 0
	for made < thumbBatch {
		todo, err := s.svc.ThumbTodo(ctx, before, coverBatch)
		if err != nil {
			if ctx.Err() == nil {
				s.log.Error("找要做缩略图的帖子失败", "err", err)
			}
			return
		}
		if len(todo) == 0 {
			break
		}
		for _, t := range todo[:min(len(todo), thumbBatch-made)] {
			before = t.ID
			start := time.Now()
			err := errMissing // 正好有人在改这个帖子，那边会做
			s.fillOne(ctx, t.ID, func(c context.Context) { err = s.thumbThread(c, t) })
			switch {
			case ctx.Err() != nil || s.svc.Gate().Frozen():
				return
			case errors.Is(err, errMissing):
				continue
			case err != nil:
				if failed++; failed >= thumbFails {
					return // 对象存储连不上时别一张张等下去，下次再补
				}
				continue
			}
			failed = 0
			made++
			select {
			case <-time.After(min(time.Since(start), 5*time.Second)):
			case <-ctx.Done():
				return
			}
		}
	}
	if made > 0 {
		s.log.Info("给以前的帖子补了图片缩略图", "count", made)
	}
}

var (
	errLater   = say.New("现在做不了")   // 对象存储连不上这类，过一阵再试
	errMissing = say.New("本地没有这张图") // 也要再试：刚搬过来的，图片可能还在路上
)

// thumbThread 给主题 t 做图片的缩略图：只用论坛自己存的图和站长设的外部图床里的图。
// 别的网站的图不用：列表谁都会打开，那边就知道了每个人的 IP；也不去下载，免得让人指使服务器连不该连的地方。
// 做不成的（坏了、太小、是别的网站的）记下来，不再试，也算做完了。返回的错误说明为什么这次没做完，以后还要再试。
func (s *Server) thumbThread(ctx context.Context, t *ent.Thread) error {
	log := s.log.With("thread", t.ID, "image", t.ImageURL)
	thumb, err := s.makeThumb(ctx, t.ImageURL)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, errLater), errors.Is(err, errMissing):
		log.Debug("缩略图以后再做", "reason", err)
		return err
	case err != nil:
		log.Debug("这张图做不了缩略图", "reason", err)
		thumb = ""
	}
	if _, err := s.svc.SetImageThumb(ctx, t.ID, t.ImageURL, thumb); err != nil {
		logCoverErr(ctx, log, err)
		return err
	}
	return nil
}

// ownImage 从地址里认出论坛自己存的图，返回它的 key。从浏览器里复制的图片地址是带域名的，也认。
func (s *Server) ownImage(src string) (key string, ok bool) {
	if b := s.baseURL(); b != "" {
		if rest, ok := strings.CutPrefix(src, b+upload.Path("")); ok {
			return rest, true
		}
	}
	return strings.CutPrefix(src, upload.Path(""))
}

// hostedImage 检查 src 是不是在站长设的外部图床上。别的网站的不行。
func (s *Server) hostedImage(ctx context.Context, src string) (*url.URL, error) {
	u, err := url.Parse(src)
	if err != nil || u.Scheme != "https" {
		return nil, say.New("地址不对")
	}
	hosts := s.imageHosts(ctx)
	if hosts == nil && s.ext().usesImageHost() {
		return nil, say.Errorf("%w：查不到图床在哪个网站", errLater)
	}
	if !hosts[u.Host] {
		return nil, say.New("是别的网站的图")
	}
	return u, nil
}

// makeThumb 做好 src 的缩略图，返回地址。返回的错误不是 errLater、errMissing 时表示以后也做不成。
func (s *Server) makeThumb(ctx context.Context, src string) (string, error) {
	key, own := s.ownImage(src)
	if !own {
		if _, err := s.hostedImage(ctx, src); err != nil {
			return "", err
		}
		return src, nil // 图床上的直接用原图：看帖子时浏览器本来就会去那里取
	}
	data, err := s.readImage(ctx, key)
	if err != nil {
		return "", err
	}
	// 解码、缩小和用户上传的图片共用一个限制，同时最多处理两张。
	select {
	case s.imgSem <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	im, err := upload.CropThumb(data, thumbSide, thumbTall)
	<-s.imgSem
	if err != nil {
		return "", err
	}
	x := s.ext()
	link, err := s.putPic(ctx, x.store, im.Key(s.svc.Now()), im.Data)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Error("保存图片缩略图失败", "storage", x.cfg.UploadStorage, "err", err)
		}
		return "", say.Errorf("%w：%v", errLater, err)
	}
	return link, nil
}

// readImage 读论坛自己存的一张原图：先看本地，没有再去对象存储。
// 本地没有时说"以后再试"：刚搬过来、刚从备份恢复的，图片可能还在路上。
func (s *Server) readImage(ctx context.Context, key string) ([]byte, error) {
	if !upload.IsImage(key) {
		return nil, say.New("地址不对")
	}
	if s.picPurged(ctx, key) {
		return nil, errPurged
	}
	if f, err := upload.Open(s.cfg.UploadDir(), key); err == nil {
		defer f.Close()
		b, err := upload.ReadLimit(f, thumbMaxBytes)
		if err != nil && !errors.Is(err, upload.ErrTooLarge) {
			return nil, say.Errorf("%w：%v", errLater, err)
		}
		return b, err
	}
	s3, ok := s.ext().store.(*upload.S3)
	if !ok {
		return nil, errMissing
	}
	c, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	b, err := s3.Get(c, key, thumbMaxBytes)
	if err != nil && !errors.Is(err, upload.ErrTooLarge) && !errors.Is(err, fs.ErrNotExist) {
		return nil, say.Errorf("%w：%v", errLater, err)
	}
	return b, err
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
		none(say.New("地址认不出来"), nil)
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
	x := s.ext()
	var urls [2]string
	for i, im := range []*upload.Image{big, small} {
		if urls[i], err = s.putPic(ctx, x.store, im.Key(now), im.Data); err != nil {
			if ctx.Err() == nil {
				log.Error("保存视频封面失败", "storage", x.cfg.UploadStorage, "err", err)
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
