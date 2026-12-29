package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/linkcard"
	"sunkenstar/internal/say"
	"sunkenstar/internal/upload"
	"sunkenstar/internal/web/views"
)

// 星图（/pics）：各个帖子里的图放成一面墙，点开先看大图。哪些图能放见 forum/pics.go；按版块数张数、个人主页上的
// 星图、看大图时旁边那一栏见 picsof.go。
//
// 省流量靠三样：页面上只有缩小的图（480 像素宽，一张二三十 KB，只有大格子里的才用 900 像素宽的）；
// 图块一批三十来个，快翻到底才取下一批；图片只下载看得见的和下面一屏的（app.js 的星图那段）。
//
// 小图在后台做：发帖、改帖以后马上做那一层楼的；以前的帖子启动时和每小时补一轮，新的在前，每做一张歇一样长的时间。

const (
	tileWide  = 480  // 小图多宽：电脑上一格两百多像素，高清屏也够清楚
	tileBig   = 900  // 大格子里的多宽
	picsRound = 2000 // 一轮最多补几张
	picsNeed  = 12   // 至少有这么多张图才放入口，不然点进去空荡荡的
	picsFresh = 10 * time.Minute
)

// picHub 管着星图的后台任务。
type picHub struct {
	mu      sync.Mutex
	filling bool
	ready   bool      // 图够不够放入口
	seen    time.Time // 什么时候数的
	wg      sync.WaitGroup
	boards  slowly[map[int]int]              // 每个版块有几张
	people  map[int]*slowly[[]forum.UserPic] // 图特别多的人，见 userPics
}

// queuePics 在后台做楼层 id 的小图，不等它做完。
func (s *Server) queuePics(id int) {
	if s.svc.Gate().Frozen() {
		return // 冻结解除后补
	}
	base := s.background()
	s.wall.wg.Add(1)
	go func() {
		defer s.wall.wg.Done()
		ctx, cancel := context.WithTimeout(base, 5*time.Minute)
		defer cancel()
		if !s.picsOn(ctx) {
			return
		}
		select {
		case s.covers.sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		defer func() { <-s.covers.sem }()
		jobs, err := s.svc.PicTodoOf(ctx, id)
		if err != nil {
			logCoverErr(ctx, s.log.With("post", id), err)
			return
		}
		for _, j := range jobs {
			_ = s.tilePost(ctx, j, nil) // 没做成的里面记了日志，补的时候再试
		}
	}()
}

// startPics 在后台补以前的图。先记进 wg 再开始：正好要退出时，WaitCovers 才不会漏等它。
func (s *Server) startPics(ctx context.Context) {
	s.wall.wg.Go(func() { s.backfillPics(ctx) })
}

// backfillPics 先给以前的楼层找图，再补小图，新的在前。
func (s *Server) backfillPics(ctx context.Context) {
	if !s.picsOn(ctx) || s.svc.Gate().Frozen() {
		return
	}
	h := &s.wall
	h.mu.Lock()
	if h.filling {
		h.mu.Unlock()
		return
	}
	h.filling = true
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.filling, h.seen = false, time.Time{}
		h.mu.Unlock()
	}()
	for _, step := range []func(context.Context) (bool, error){s.svc.FillPics, s.svc.ScanPics} {
		for more := true; more; {
			var err error
			if more, err = step(ctx); err != nil {
				if ctx.Err() == nil && !errors.Is(err, db.ErrFrozen) {
					s.log.Error("看旧帖子里的图片失败", "err", err)
				}
				return
			}
			if !rest(ctx, 30*time.Millisecond) { // 让别的写入插得进来
				return
			}
		}
	}
	if err := s.svc.SettlePics(ctx); err != nil && ctx.Err() == nil && !errors.Is(err, db.ErrFrozen) {
		s.log.Error("理星图上一样的图失败", "err", err)
	}
	made, failed := 0, 0
	for before := 0; made < picsRound; {
		jobs, next, err := s.svc.PicTodo(ctx, before)
		if err != nil {
			logCoverErr(ctx, s.log, err)
			return
		}
		for _, j := range jobs {
			start := time.Now()
			err := s.tilePost(ctx, j, func() { made++ })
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
			if !rest(ctx, min(time.Since(start), 5*time.Second)) {
				return
			}
		}
		if before = next; next == 0 {
			break
		}
	}
	if made > 0 {
		s.log.Info("给以前的帖子做了星图的小图", "count", made)
	}
}

// rest 歇一会儿，程序要退出时返回 false。
func rest(ctx context.Context, d time.Duration) bool {
	select {
	case <-time.After(d):
		return true
	case <-ctx.Done():
		return false
	}
}

// tilePost 做一层楼的小图，放够 PicsShown 张就不做了。每做好一张叫一次 done。返回的错误说明这次没做完，以后还要再试。
func (s *Server) tilePost(ctx context.Context, j forum.PicJob, done func()) error {
	have := j.Have()
	var last error
	for _, p := range j.Pics {
		if p.State != 0 {
			continue
		}
		var tile *forum.PicTile
		if have < forum.PicsShown {
			var err error
			tile, err = s.makeTile(ctx, p.Src)
			switch {
			case ctx.Err() != nil:
				return ctx.Err()
			case errors.Is(err, errLater), errors.Is(err, errMissing):
				last = err
				continue
			case err != nil:
				s.log.Debug("这张图不放进星图", "post", p.PostID, "image", p.Src, "reason", err)
			}
		}
		good, err := s.svc.SavePic(ctx, p.ID, tile)
		if err != nil {
			logCoverErr(ctx, s.log.With("post", p.PostID), err)
			return err
		}
		if good {
			if have++; done != nil {
				done()
			}
		}
	}
	return last
}

// makeTile 做好 src 的小图。只用论坛自己存的图和站长设的外部图床里的图，别的网站的不要，理由和 makeThumb 一样。
// 返回的错误不是 errLater、errMissing 时表示以后也做不成。
func (s *Server) makeTile(ctx context.Context, src string) (*forum.PicTile, error) {
	var data []byte
	if key, own := s.ownImage(src); own {
		var err error
		if data, err = s.readImage(ctx, key); err != nil {
			return nil, err
		}
	} else {
		u, err := s.hostedImage(ctx, src)
		if err != nil {
			return nil, err
		}
		// 看帖子时用原图，这里一页几十张，得缩小了再放
		if data, err = s.cards.fetcher().Image(ctx, u); err != nil {
			if errors.Is(err, linkcard.ErrNone) {
				return nil, err
			}
			return nil, say.Errorf("%w：%v", errLater, err)
		}
	}
	select {
	case s.imgSem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	t, err := upload.FitTile(data, tileWide, tileBig)
	<-s.imgSem
	if err != nil {
		return nil, err
	}
	out := &forum.PicTile{Hash: t.Hash(), Width: t.Width, Height: t.Height, Tone: t.Tone, Moving: t.Moving}
	if out.Thumb, err = s.putTile(ctx, t.Image); err == nil && t.Big != nil {
		out.Big, err = s.putTile(ctx, t.Big)
	}
	return out, err
}

func (s *Server) putTile(ctx context.Context, im *upload.Image) (string, error) {
	x := s.ext()
	link, err := s.putPic(ctx, x.store, im.Key(s.svc.Now()), im.Data)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Error("保存星图的小图失败", "storage", x.cfg.UploadStorage, "err", err)
		}
		return "", say.Errorf("%w：%v", errLater, err)
	}
	return link, nil
}

func (s *Server) picsOn(ctx context.Context) bool {
	set, err := s.svc.PicSettings(ctx)
	return err == nil && set.On
}

// picsReady 说明要不要放星图的入口：开着，而且图够多。每个页面都要问，隔一阵才真的去数一次。
func (s *Server) picsReady(ctx context.Context) bool {
	if !s.picsOn(ctx) {
		return false
	}
	h := &s.wall
	h.mu.Lock()
	defer h.mu.Unlock()
	ttl := picsFresh
	if !h.ready {
		ttl = time.Minute // 还没够：够了以后入口早点出来
		if h.filling {
			ttl = 10 * time.Second // 正在补以前的，很快就够了
		}
	}
	if !h.seen.IsZero() && time.Since(h.seen) < ttl {
		return h.ready
	}
	items, _, err := s.svc.Pics(ctx, forum.PicAt{}, nil)
	if err != nil {
		s.log.Warn("数星图有几张图失败", "err", err)
		return h.ready
	}
	h.ready, h.seen = len(items) >= picsNeed, time.Now()
	return h.ready
}

// picsPage 是 GET /pics。?b=版块 只看那个版块的；by=mix 是随手翻；before、at、to 是翻到哪了；part=1 只要图块
// （往下翻时脚本来取）；t=主题 只给脚本用：看大图时接着翻一个帖子的。
func (s *Server) picsPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if !s.picsOn(ctx) {
		s.notFound(w, r)
		return
	}
	q := r.URL.Query()
	at := forum.PicAt{Mix: q.Get("by") == "mix", Before: atoi(q.Get("before"), 0), At: max(atoi(q.Get("at"), 0), 0), To: max(atoi(q.Get("to"), 0), 0)}
	part := q.Get("part") == "1"
	if at.Thread = max(atoi(q.Get("t"), 0), 0); at.Thread > 0 && !part {
		http.Redirect(w, r, views.ThreadURL(at.Thread), http.StatusSeeOther)
		return
	}
	var hide []int
	var bs []views.PicBoard
	var on *ent.Board
	var err error
	if at.Thread == 0 {
		var ok bool
		if bs, on, ok, err = s.picsBoards(ctx, q.Get("b")); err != nil {
			s.serverError(w, r, err)
			return
		} else if !ok {
			s.notFound(w, r)
			return
		}
		if on != nil {
			at.Board = on.ID
		}
	}
	me := currentUser(ctx)
	if me != nil {
		if hide, err = s.svc.BlockedIDs(ctx, me.ID); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	items, next, err := s.svc.Pics(ctx, at, hide)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := views.NewPics(at, items, next, s.svc.Zone())
	d.User, d.Part, d.Board, d.Boards = me, part, on, bs
	if d.Part {
		s.render(w, r, http.StatusOK, views.PicsPart(d))
		return
	}
	title, link := i18n.T(ctx, "pics.title"), "/pics"
	if on != nil {
		title, link = on.Name+" · "+title, "/pics?b="+on.Slug
	}
	p := s.page(r, title)
	p.Canonical, p.Sky = link, true
	s.render(w, r, http.StatusOK, views.PicsPage(p, d))
}

// picsOff 是 POST /p/{id}/pics：这层楼的图不放进星图，或者放回去。
func (s *Server) picsOff(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	p, t, err := s.svc.SetPicsOff(ctx, currentUser(ctx), id, r.PostFormValue("off") == "1")
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	if isHTMX(r) {
		if r.PostFormValue("from") == "pics" { // 在星图上拿掉的：那一块整个拿走
			w.WriteHeader(http.StatusOK)
			return
		}
		s.render(w, r, http.StatusOK, views.PicsSwitch(p, views.Viewer{User: currentUser(ctx), Pics: true}, t))
		return
	}
	redirect(w, r, views.FloorURL(t.ID, p.Floor))
}

// picBoards 是后台里能选参不参加的版块：谁都能看的、不匿名的。
func (s *Server) picBoards(ctx context.Context) ([]*ent.Board, error) {
	bs, err := s.svc.Boards(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(bs, func(b *ent.Board) bool { return b.Anonymous || b.ViewAccess != "all" }), nil
}

// picsSave 是后台"图片和附件"页的星图那张卡。
func (s *Server) picsSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	bs, err := s.picBoards(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	set := forum.PicSettings{On: r.PostFormValue("on") == "1"}
	for _, b := range bs {
		if !slices.Contains(r.PostForm["board"], strconv.Itoa(b.ID)) {
			set.Skip = append(set.Skip, b.ID)
		}
	}
	if err := s.svc.SetPics(ctx, currentUser(ctx), set); err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员改了星图", "user", currentUser(ctx).Username, "on", set.On, "skip", len(set.Skip))
	s.wall.mu.Lock()
	s.wall.seen = time.Time{}
	s.wall.mu.Unlock()
	if set.On {
		s.startPics(s.background())
	}
	redirect(w, r, "/admin/storage?done=pics#pics")
}

// fillPics 准备后台那张卡要的东西。
func (s *Server) fillPics(ctx context.Context, d *views.StorageData) (err error) {
	if d.Pics, err = s.svc.PicSettings(ctx); err != nil {
		return err
	}
	if d.PicBoards, err = s.picBoards(ctx); err != nil {
		return err
	}
	s.wall.mu.Lock()
	d.PicsBusy = s.wall.filling
	s.wall.mu.Unlock()
	if d.Pics.On && !s.picsReady(ctx) {
		d.PicsFew = picsNeed
	}
	d.PicsGood, err = s.svc.PicCount(ctx)
	return err
}
