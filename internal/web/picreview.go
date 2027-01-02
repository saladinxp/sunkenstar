package web

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"sunkenstar/internal/config"
	"sunkenstar/internal/db"
	"sunkenstar/internal/ent/piccheck"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/linkcard"
	"sunkenstar/internal/picscan"
	"sunkenstar/internal/upload"
	"sunkenstar/internal/web/views"
)

// ---- 图片审查：后台一张一张看，和后台的设置页 ----
//
// 哪些图要看、有问题怎么办，规则在 forum/picreview.go；盖住的图怎么显示在 picveil.go。这里管取图、送去问，和接哪一家。
// 接哪家、密钥和 AI 审查一样存在 config.env 里，不进数据库和备份；保存以前先拿一张自己画的图试一试。

const (
	picTryTimeout = 40 * time.Second
	// 问不成时歇多久，同 aiRest、aiRestMax。
	picRest    = time.Minute
	picRestMax = 30 * time.Minute
	// picBadStreak 是连着这么多张对方都看不了，就当成是接的这家有问题，也歇一阵。
	picBadStreak = 8
)

// picConn 是现在接着的那一家。换设置时整个换掉。
type picConn struct {
	set    config.PicSettings
	client *picscan.Client // 没接时为 nil
}

// picQueue 管着后台那个一张一张去看的任务。同时只有一个在跑，没接服务时也跑：版主处理完以后的收尾也是它做。
type picQueue struct {
	mu      sync.Mutex
	base    context.Context // StartBackground 给的，程序退出时取消
	running bool
	again   bool      // 跑着的时候又来了新的，跑完再看一遍
	rest    time.Time // 歇到什么时候，只是不去问，收尾照做
	fails   int       // 连着几次没问到
	bad     int       // 连着几张对方看不了
	wg      sync.WaitGroup

	lastErr *picscan.Error // 最近一次出的错，问成了就清掉
	errAt   time.Time
}

// stuck 说明最近一次没问成，还没好。
func (q *picQueue) stuck() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.lastErr != nil
}

func (s *Server) newPicConn(set config.PicSettings) (*picConn, error) {
	c, err := set.Client()
	if c != nil && s.onPicScan != nil {
		s.onPicScan(c)
	}
	return &picConn{set: set, client: c}, err
}

// usePics 换上一家。以前出的错、歇着的时间都不算了，马上接着看。
func (s *Server) usePics(c *picConn) {
	s.picNow.Store(c)
	s.svc.PicsOn.Store(c.client != nil)
	q := &s.picq
	q.mu.Lock()
	q.rest, q.fails, q.bad, q.lastErr = time.Time{}, 0, 0, nil
	q.mu.Unlock()
	s.kickPics()
}

// kickPics 让后台去看看有没有要看的、要收尾的。已经在看、正在切换服务器时不用管。
func (s *Server) kickPics() {
	q := &s.picq
	q.mu.Lock()
	defer q.mu.Unlock()
	switch {
	case q.base == nil || q.base.Err() != nil || s.svc.Gate().Frozen():
		return
	case q.running:
		q.again = true
		return
	}
	q.running = true
	q.wg.Add(1)
	go func() {
		defer q.wg.Done()
		s.runPics(q.base)
	}()
}

// WaitPicReview 等后台把排着的都看完，最多等到 ctx 结束（测试里用）。
func (s *Server) WaitPicReview(ctx context.Context) {
	done := make(chan struct{})
	go func() {
		s.picq.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// runPics 先收尾，再看一张，看到没有了、出错要歇一阵、关掉了或者程序要退出时停下。
func (s *Server) runPics(ctx context.Context) {
	q := &s.picq
	// idle 是没有要做的了。刚好又来了新的时返回 false，接着做。
	idle := func() bool {
		q.mu.Lock()
		defer q.mu.Unlock()
		more := q.again
		q.again, q.running = false, more
		return !more
	}
	stop := func() {
		q.mu.Lock()
		q.running, q.again = false, false
		q.mu.Unlock()
	}
	for {
		if ctx.Err() != nil || s.svc.Gate().Frozen() {
			stop()
			return
		}
		err := s.dealPics(ctx)
		conn := s.picNow.Load()
		q.mu.Lock()
		resting := time.Now().Before(q.rest)
		q.mu.Unlock()
		var a *forum.PicAsk
		if err == nil && conn.client != nil && !resting {
			a, err = s.svc.NextPic(ctx)
		}
		if err == nil && a == nil {
			if idle() {
				return
			}
			continue
		}
		if err == nil {
			err = s.scanPic(ctx, conn, a)
		}
		switch {
		case err == nil:
		case ctx.Err() != nil || errors.Is(err, db.ErrFrozen):
			stop() // 解冻以后每小时那一趟会接着看，或者交给新站
			return
		default:
			s.restPics(ctx, conn, err)
			return
		}
	}
}

// dealPics 给有了结果的图收尾：用了它的楼层放进举报队列，该藏的藏起来；版主看过的，别处一起变。
func (s *Server) dealPics(ctx context.Context) error {
	hidden, err := s.svc.DealPics(ctx)
	if len(hidden) > 0 {
		s.dropThreads(hidden...) // 今日看点、热帖这些里别还挂着标题
		s.forgetGuest()
	}
	return err
}

// scanPic 看一张，把结果记下来。返回的错误说明不只是这一张的问题，要歇一阵再来。
func (s *Server) scanPic(ctx context.Context, conn *picConn, a *forum.PicAsk) error {
	q := &s.picq
	log := s.log.With("pic", a.Key)
	look, again, err := s.lookAtPic(ctx, a.Src)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		log.Info("图片审查没取到这张图", "err", err, "again", again)
		if a.Known == nil {
			return s.svc.FailPic(ctx, a, again, false)
		}
		look = &upload.Look{} // 以前问过了，只是取不到图做那团颜色：照样盖住
	}
	var v picscan.Verdict
	if a.Known != nil {
		v = *a.Known
	} else {
		v, err = conn.client.Check(ctx, look.Sheet)
		var e *picscan.Error
		switch {
		case err == nil:
		case errors.As(err, &e) && e.Picture():
			log.Info("图片审查服务没看成这张图", "why", e.Why, "err", e.Msg)
			if err := s.svc.FailPic(ctx, a, e.Why != picscan.WhyImage, true); err != nil {
				return err
			}
			if e.Why == picscan.WhyImage {
				return nil // 太小、看不清这类，不是接错了
			}
			q.mu.Lock()
			q.bad++
			many := q.bad >= picBadStreak
			q.mu.Unlock()
			if many {
				return e
			}
			return nil
		case e != nil:
			if err := s.svc.DelayPic(ctx, a); err != nil {
				return err
			}
			return e
		default:
			return err
		}
	}
	kind, mark, err := s.svc.FinishPic(ctx, a, v, forum.PicShape{Blur: look.Blur, Width: look.Width, Height: look.Height})
	if err != nil {
		return err
	}
	q.mu.Lock()
	q.fails, q.bad, q.lastErr = 0, 0, nil
	q.mu.Unlock()
	if kind != piccheck.KindNone {
		log.Info("图片审查觉得这张图有问题", "kind", kind, "level", mark.Level, "score", mark.Score)
		s.forgetGuest()
	}
	return nil
}

// lookAtPic 取来图片 src，拼成送出去的样子。again 说明过一会儿再试也许就行。
func (s *Server) lookAtPic(ctx context.Context, src string) (look *upload.Look, again bool, err error) {
	var data []byte
	if key, own := s.ownImage(src); own && upload.IsImage(key) {
		data, err = s.readImage(ctx, key)
		again = errors.Is(err, errLater) || errors.Is(err, errMissing)
	} else {
		u, perr := url.Parse(src)
		if perr != nil {
			return nil, false, perr
		}
		c, cancel := context.WithTimeout(ctx, 20*time.Second)
		data, err = s.cards.fetcher().Image(c, u)
		cancel()
		again = err != nil && !errors.Is(err, linkcard.ErrNone)
	}
	if err != nil {
		return nil, again, err
	}
	// 解码、缩小和用户上传的图片共用一个限制，同时最多处理两张。
	select {
	case s.imgSem <- struct{}{}:
	case <-ctx.Done():
		return nil, true, ctx.Err()
	}
	defer func() { <-s.imgSem }()
	look, err = upload.LookAt(data)
	return look, false, err
}

// restPics 是没问到：记下为什么（后台看得到），歇一阵再来，同 restAI。
func (s *Server) restPics(ctx context.Context, conn *picConn, err error) {
	q := &s.picq
	q.mu.Lock()
	q.running, q.again = false, false
	if s.picNow.Load() != conn {
		q.mu.Unlock()
		s.kickPics()
		return
	}
	q.fails++
	wait := min(picRest<<min(q.fails-1, 10), picRestMax)
	var e *picscan.Error
	if errors.As(err, &e) {
		q.lastErr, q.errAt = e, time.Now()
		if e.Why != picscan.WhyBusy && e.Why != picscan.WhyNet {
			wait = picRestMax
		}
	}
	first := q.fails == 1
	q.rest = time.Now().Add(wait)
	q.mu.Unlock()
	if first {
		s.log.Error("图片审查出错，歇一阵再试，图片照常显示", "provider", conn.set.Provider, "err", err, "wait", wait)
	} else {
		s.log.Warn("图片审查还是不行", "provider", conn.set.Provider, "err", err, "wait", wait)
	}
	go func() {
		t := time.NewTimer(wait + 100*time.Millisecond)
		defer t.Stop()
		select {
		case <-t.C:
			s.kickPics()
		case <-ctx.Done():
		}
	}()
}

// ---- 后台的设置页 ----

func (s *Server) picReviewAdmin(w http.ResponseWriter, r *http.Request) {
	s.renderPicReview(w, r, http.StatusOK, func(d *views.PicReviewData) { d.Done = r.URL.Query().Get("done") })
}

func (s *Server) renderPicReview(w http.ResponseWriter, r *http.Request, status int, fill func(*views.PicReviewData)) {
	ctx := r.Context()
	now := s.picNow.Load()
	d := views.PicReviewData{
		On: now.client != nil, Provider: now.set.Provider, Locked: s.cfg.PicLocked(), File: s.configFile(),
		Form: views.NewPicReviewForm(now.set, i18n.Lang(ctx) == i18n.EN), HasKey: now.set.Key != "",
	}
	set, err := s.svc.PicReview(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Rules = views.NewPicRulesForm(set)
	if d.Stats, err = s.svc.PicStats(ctx); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.On {
		if d.Used, d.PerDay, err = s.svc.PicsUsed(ctx); err != nil {
			s.serverError(w, r, err)
			return
		}
		own, err := s.svc.Policy(ctx, forum.PolicyPrivacy)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		if own != "" {
			d.Policy = i18n.T(ctx, "policy.privacy_picreview", i18n.T(ctx, "picreview.company."+now.set.Provider))
		}
		s.picq.mu.Lock()
		if s.picq.lastErr != nil {
			d.LastErr, d.ErrAt = picWhy(ctx, s.picq.lastErr), s.picq.errAt
		}
		s.picq.mu.Unlock()
	}
	if fill != nil {
		fill(&d)
	}
	noStore(w) // 没存成时，刚填的密钥还在表单里
	p := s.page(r, i18n.T(ctx, "picreview.heading"))
	p.NoIndex = true
	s.render(w, r, status, views.PicReviewPage(p, d))
}

// picReviewSave 保存接哪一家。换了就先拿一张自己画的图试一试，force 是没试成也要存。
func (s *Server) picReviewSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	if len(s.cfg.PicLocked()) > 0 {
		redirect(w, r, "/admin/picreview")
		return
	}
	ctx := r.Context()
	now := s.picNow.Load().set
	f := views.PicReviewForm{
		Provider: r.PostForm.Get("provider"), ID: strings.TrimSpace(r.PostForm.Get("id")),
		Key: strings.TrimSpace(r.PostForm.Get("key")), Region: r.PostForm.Get("region"),
	}
	again := func(fill func(*views.PicReviewData)) {
		s.renderPicReview(w, r, http.StatusUnprocessableEntity, func(d *views.PicReviewData) { d.Form = f; fill(d) })
	}
	set, errs := picSettings(f, now)
	if len(errs) > 0 {
		again(func(d *views.PicReviewData) { d.Errors = errs })
		return
	}
	next, err := s.newPicConn(set)
	if err != nil {
		again(func(d *views.PicReviewData) { d.Fail = err.Error() })
		return
	}
	done := "saved"
	if set != now && r.PostForm.Get("force") != "1" {
		if fail := s.tryPics(ctx, next); fail != "" {
			again(func(d *views.PicReviewData) { d.Fail = fail })
			return
		}
		done = "tested"
	}
	if s.storePics(w, r, next, func(d *views.PicReviewData) { d.Form = f }) {
		redirect(w, r, "/admin/picreview?done="+done)
	}
}

// picReviewOff 关掉：密钥从配置文件里删掉。盖着的图照旧等版主处理。
func (s *Server) picReviewOff(w http.ResponseWriter, r *http.Request) {
	if len(s.cfg.PicLocked()) > 0 {
		redirect(w, r, "/admin/picreview")
		return
	}
	if s.storePics(w, r, &picConn{}, nil) {
		redirect(w, r, "/admin/picreview?done=off")
	}
}

// storePics 先写配置文件再换上，写不进去就不换，同 storeMail。
func (s *Server) storePics(w http.ResponseWriter, r *http.Request, next *picConn, fill func(*views.PicReviewData)) bool {
	s.confMu.Lock()
	was := s.picNow.Load().set
	err := s.cfg.SavePicReview(next.set)
	if err == nil {
		s.usePics(next)
	}
	s.confMu.Unlock()
	if err != nil {
		s.log.Error("保存图片审查的设置失败", "err", err)
		s.renderPicReview(w, r, http.StatusInternalServerError, func(d *views.PicReviewData) {
			if fill != nil {
				fill(d)
			}
			d.SaveErr = err.Error()
		})
		return false
	}
	s.log.Info("管理员改了图片审查的设置", "user", currentUser(r.Context()).Username, "provider", next.set.Provider)
	s.noted(r, "picreview", forum.SetDiff("picconn", was, next.set)...)
	return true
}

// picReviewRules 保存看哪些图、看什么、怎么处理。
func (s *Server) picReviewRules(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	on := func(name string) bool { return r.PostForm.Get(name) == "1" }
	f := views.PicRulesForm{
		Posts: on("posts"), Avatars: on("avatars"), Sexy: on("sexy"), Violence: on("violence"),
		PerDay: strings.TrimSpace(r.PostForm.Get("per_day")), Act: r.PostForm.Get("act"),
	}
	n, err := strconv.Atoi(f.PerDay)
	if err != nil {
		n = -1
	}
	err = s.svc.SetPicReview(ctx, currentUser(ctx), forum.PicReview{
		Posts: f.Posts, Avatars: f.Avatars, PerDay: n, Sexy: f.Sexy, Violence: f.Violence, Hide: f.Act != views.PicBlur,
	})
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		s.renderPicReview(w, r, http.StatusUnprocessableEntity, func(d *views.PicReviewData) { d.Rules, d.RuleErrs = f, fe })
	case err != nil:
		s.handleErr(w, r, err)
	default:
		redirect(w, r, "/admin/picreview?done=rules")
	}
}

// picSample 是保存前拿来试的一张图，自己画的：海上的落日。
func picSample() []byte {
	const w, h = 480, 320
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	mix := func(a, b color.RGBA, k float64) color.RGBA {
		k = max(0, min(k, 1))
		f := func(x, y uint8) uint8 { return uint8(float64(x) + (float64(y)-float64(x))*k) }
		return color.RGBA{f(a.R, b.R), f(a.G, b.G), f(a.B, b.B), 255}
	}
	for y := range h {
		for x := range w {
			fx, fy := float64(x), float64(y)
			c := mix(color.RGBA{255, 214, 150, 255}, color.RGBA{86, 130, 190, 255}, (200-fy)/200)
			if d := math.Hypot(fx-240, fy-190); d < 46 && y < 200 {
				c = color.RGBA{255, 244, 214, 255}
			}
			if y >= 200 {
				c = mix(color.RGBA{60, 116, 160, 255}, color.RGBA{18, 52, 96, 255}, (fy-200)/120)
				if math.Abs(fx-240) < 50+math.Sin(fy/3)*14 && y%7 < 3 {
					c = mix(c, color.RGBA{255, 226, 170, 255}, .6)
				}
			}
			im.SetRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	_ = jpeg.Encode(&b, im, &jpeg.Options{Quality: 88})
	return b.Bytes()
}

// tryPics 拿 picSample 试一家，行就返回空，不然返回哪里不对。
func (s *Server) tryPics(ctx context.Context, conn *picConn) string {
	c, cancel := context.WithTimeout(ctx, picTryTimeout)
	defer cancel()
	v, err := conn.client.Check(c, picSample())
	if err != nil {
		s.log.Warn("试着检查示例图片没成功", "provider", conn.set.Provider, "err", err)
		return picWhy(ctx, err)
	}
	if v.Porn.Level > picscan.None {
		s.log.Warn("试着检查示例图片，判错了", "provider", conn.set.Provider, "score", v.Porn.Score)
		return i18n.T(ctx, "picreview.try_wrong")
	}
	return ""
}

// picWhy 把看不成的原因写成看的人的语言，后面带上对方的原话。
func picWhy(ctx context.Context, err error) string {
	var e *picscan.Error
	if !errors.As(err, &e) {
		if errors.Is(err, context.DeadlineExceeded) {
			return i18n.T(ctx, "picreview.why."+picscan.WhyNet)
		}
		return err.Error()
	}
	msg := i18n.T(ctx, "picreview.why."+e.Why)
	raw := e.Msg
	if e.Status > 0 && e.Status != http.StatusOK {
		raw = strings.TrimSpace(strconv.Itoa(e.Status) + " " + raw)
	}
	if raw != "" {
		msg += i18n.T(ctx, "mail.step.raw", raw)
	}
	return msg
}

// picSettings 把表单变成设置。密钥留空时接着用存着的，只在哪一家、哪个地域都没变时行，理由同 aiSettings。
func picSettings(f views.PicReviewForm, now config.PicSettings) (config.PicSettings, forum.FormError) {
	if !slices.Contains(picscan.Keys(), f.Provider) {
		return config.PicSettings{}, forum.FormError{"provider": "err.pic_provider"}
	}
	errs := forum.FormError{}
	set := config.PicSettings{Provider: f.Provider, Key: f.Key}
	if picscan.NeedsID(f.Provider) {
		set.ID = f.ID
	}
	if f.Provider == picscan.Aliyun {
		if f.Region != "" && !slices.Contains(picscan.Regions(), f.Region) {
			errs["region"] = "err.pic_region"
		}
		if f.Region != picscan.Regions()[0] {
			set.Region = f.Region // 默认的不存
		}
	}
	same := now.Provider == set.Provider && now.Region == set.Region
	if picscan.NeedsID(f.Provider) && f.ID == "" && f.Key == "" && same {
		set.ID = now.ID
	}
	bad := func(v string) bool { return badText(v) || strings.ContainsAny(v, " \t") || len(v) > 400 }
	switch {
	case bad(f.Key):
		errs["key"] = "err.ai_key"
	case f.Key != "":
	case same && set.ID == now.ID:
		set.Key = now.Key
	case now.Key != "":
		errs["key"] = "err.pic_key_again"
	}
	if set.Key == "" && errs["key"] == "" {
		errs["key"] = "err.ai_key"
	}
	if picscan.NeedsID(f.Provider) && (set.ID == "" || bad(set.ID)) {
		errs["id"] = "err.pic_id"
	}
	return set, errs
}
