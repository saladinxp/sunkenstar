package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"sunkenstar/internal/ai"
	"sunkenstar/internal/config"
	"sunkenstar/internal/db"
	"sunkenstar/internal/ent/aicheck"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// ---- AI 审查：后台一条一条问，和后台的设置页 ----
//
// 谁的帖子要查、查出来怎么办，规则在 forum/aicheck.go。这里管去问 AI，和接哪一家。
// 接哪家、密钥和邮件设置一样存在 config.env 里，不进数据库和备份；保存以前先拿两条编的帖子试一试。

const (
	// aiTryTimeout 是在后台试的时候最多等多久（服务器自己 60 秒就断开了）。
	aiTryTimeout = 40 * time.Second
	// 问不成时歇多久：连不上、对方忙从 aiRest 开始，每次翻倍；密钥不对、没钱了要等人来改，直接歇最久。
	aiRest    = time.Minute
	aiRestMax = 30 * time.Minute
	// aiBadStreak 是连着这么多条都回得不对，就当成是接的这家有问题，也歇一阵。
	aiBadStreak = 5
)

// aiConn 是现在接着的那一家。换设置时整个换掉。
type aiConn struct {
	set    config.AISettings
	client *ai.Client // 没接时为 nil
}

// aiQueue 管着后台那个一条一条去问的任务。同时只有一个在跑。
type aiQueue struct {
	mu      sync.Mutex
	base    context.Context // StartBackground 给的，程序退出时取消
	running bool
	again   bool      // 跑着的时候又来了新的，跑完再看一遍
	rest    time.Time // 歇到什么时候
	fails   int       // 连着几次没问到
	bad     int       // 连着几条回得不对
	wg      sync.WaitGroup

	lastErr *ai.Error // 最近一次出的错，问成了就清掉
	errAt   time.Time
}

// stuck 说明最近一次没问成，还没好。
func (q *aiQueue) stuck() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.lastErr != nil
}

func (s *Server) newAIConn(set config.AISettings) (*aiConn, error) {
	c, err := set.Client()
	return &aiConn{set: set, client: c}, err
}

// useAI 换上一家。以前出的错、歇着的时间都不算了，马上接着查。
func (s *Server) useAI(c *aiConn) {
	s.aiNow.Store(c)
	s.svc.AIOn.Store(c.client != nil)
	q := &s.aiq
	q.mu.Lock()
	q.rest, q.fails, q.bad, q.lastErr = time.Time{}, 0, 0, nil
	q.mu.Unlock()
	s.kickAI()
}

// kickAI 让后台去看看有没有要查的。已经在查、正歇着、没接 AI、正在切换服务器时不用管。
func (s *Server) kickAI() {
	q := &s.aiq
	q.mu.Lock()
	defer q.mu.Unlock()
	switch {
	case q.base == nil || q.base.Err() != nil || s.aiNow.Load().client == nil || s.svc.Gate().Frozen():
		return
	case q.running:
		q.again = true
		return
	case time.Now().Before(q.rest):
		return // 歇够了 restAI 定的闹钟会再来
	}
	q.running = true
	q.wg.Add(1)
	go func() {
		defer q.wg.Done()
		s.runAI(q.base)
	}()
}

// WaitAI 等后台把排着的都查完，最多等到 ctx 结束（测试里用）。
func (s *Server) WaitAI(ctx context.Context) {
	done := make(chan struct{})
	go func() {
		s.aiq.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// runAI 一条一条查，查到没有了、出错要歇一阵、关掉了或者程序要退出时停下。
func (s *Server) runAI(ctx context.Context) {
	q := &s.aiq
	stop := func() {
		q.mu.Lock()
		q.running, q.again = false, false
		q.mu.Unlock()
	}
	for {
		conn := s.aiNow.Load()
		if ctx.Err() != nil || conn.client == nil || s.svc.Gate().Frozen() {
			stop()
			return
		}
		it, err := s.svc.NextCheck(ctx)
		if err == nil && it == nil {
			q.mu.Lock()
			more := q.again
			q.again, q.running = false, more
			q.mu.Unlock()
			if !more {
				return
			}
			continue
		}
		if err == nil {
			err = s.checkOne(ctx, conn, it)
		}
		switch {
		case err == nil:
		case ctx.Err() != nil || errors.Is(err, db.ErrFrozen):
			stop() // 切换服务器时冻结了写入：解冻以后每小时那一趟会接着查，或者交给新站
			return
		default:
			s.restAI(ctx, conn, err)
			return
		}
	}
}

// checkOne 问一条，把结果记下来。返回的错误说明不只是这一条的问题，要歇一阵再来。
func (s *Server) checkOne(ctx context.Context, conn *aiConn, it *forum.CheckItem) error {
	q := &s.aiq
	rules, err := s.aiRules(ctx)
	if err != nil {
		return err
	}
	v, err := conn.client.Check(ctx, rules, it.Post)
	var e *ai.Error
	switch {
	case err == nil:
	case errors.As(err, &e) && e.Post():
		s.log.Info("AI 没看这条帖子", "post", it.PostID, "why", e.Why, "err", e.Msg)
		if err := s.svc.FailCheck(ctx, it, e.Why != ai.WhyRefused); err != nil {
			return err
		}
		if e.Why == ai.WhyRefused {
			return nil // 各家自己有不肯看的话题，不是接错了
		}
		q.mu.Lock()
		q.bad++
		many := q.bad >= aiBadStreak
		q.mu.Unlock()
		if many {
			return e
		}
		return nil
	case e != nil:
		if err := s.svc.DelayCheck(ctx, it); err != nil {
			return err
		}
		return e
	default:
		return err
	}
	st, err := s.svc.FinishCheck(ctx, it, v)
	if err != nil {
		return err
	}
	q.mu.Lock()
	q.fails, q.bad, q.lastErr = 0, 0, nil
	q.mu.Unlock()
	if st == aicheck.StatusHidden || st == aicheck.StatusFlagged {
		s.log.Info("AI 觉得这条帖子有问题", "post", it.PostID, "status", st, "reason", v.Reason)
		s.forgetGuest()
	}
	if st == aicheck.StatusHidden {
		if p, err := s.svc.DB().Post.Get(ctx, it.PostID); err == nil && p.Floor == 1 {
			s.dropThreads(p.ThreadID) // 今日看点、热帖这些里别还挂着标题
		}
	}
	return nil
}

func (s *Server) aiRules(ctx context.Context) (ai.Rules, error) {
	set, err := s.svc.AISettings(ctx)
	return ai.Rules{Notes: set.Notes, Lang: s.ext().cfg.Lang}, err
}

// restAI 是没问到：记下为什么（后台看得到），歇一阵再来。问的时候换了设置的不算，新的那家马上接着问。
func (s *Server) restAI(ctx context.Context, conn *aiConn, err error) {
	q := &s.aiq
	q.mu.Lock()
	q.running, q.again = false, false
	if s.aiNow.Load() != conn {
		q.mu.Unlock()
		s.kickAI()
		return
	}
	q.fails++
	wait := min(aiRest<<min(q.fails-1, 10), aiRestMax)
	var e *ai.Error
	if errors.As(err, &e) {
		q.lastErr, q.errAt = e, time.Now()
		if e.Why != ai.WhyBusy && e.Why != ai.WhyNet {
			wait = aiRestMax
		}
	}
	first := q.fails == 1
	q.rest = time.Now().Add(wait)
	q.mu.Unlock()
	if first {
		s.log.Error("AI 审查出错，歇一阵再试，帖子照常显示", "provider", conn.set.Provider, "err", err, "wait", wait)
	} else {
		s.log.Warn("AI 审查还是不行", "provider", conn.set.Provider, "err", err, "wait", wait)
	}
	go func() {
		t := time.NewTimer(wait + 100*time.Millisecond)
		defer t.Stop()
		select {
		case <-t.C:
			s.kickAI()
		case <-ctx.Done():
		}
	}()
}

// ---- 后台的设置页 ----

func (s *Server) aiAdmin(w http.ResponseWriter, r *http.Request) {
	s.renderAIAdmin(w, r, http.StatusOK, func(d *views.AIData) { d.Done = r.URL.Query().Get("done") })
}

func (s *Server) renderAIAdmin(w http.ResponseWriter, r *http.Request, status int, fill func(*views.AIData)) {
	ctx := r.Context()
	now := s.aiNow.Load()
	d := views.AIData{
		On: now.client != nil, Provider: now.set.Provider, Company: aiCompany(ctx, now.set), Locked: s.cfg.AILocked(), File: s.configFile(),
		Form: views.NewAIForm(now.set, i18n.Lang(ctx) == i18n.EN), HasKey: now.set.Key != "",
	}
	set, err := s.svc.AISettings(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Rules = views.NewAIRulesForm(set)
	if d.On {
		d.Model = now.client.Model
		if d.Stats, err = s.svc.AIStats(ctx); err != nil {
			s.serverError(w, r, err)
			return
		}
		if d.Used, d.PerDay, err = s.svc.AIUsed(ctx); err != nil {
			s.serverError(w, r, err)
			return
		}
		own, err := s.svc.Policy(ctx, forum.PolicyPrivacy)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		if own != "" {
			d.Policy = i18n.T(ctx, "policy.privacy_ai", d.Company)
		}
		s.aiq.mu.Lock()
		if s.aiq.lastErr != nil {
			d.LastErr, d.ErrAt = aiErr(ctx, s.aiq.lastErr), s.aiq.errAt
		}
		s.aiq.mu.Unlock()
	}
	if fill != nil {
		fill(&d)
	}
	noStore(w) // 没存成时，刚填的密钥还在表单里
	p := s.page(r, i18n.T(ctx, "ai.heading"))
	p.NoIndex = true
	s.render(w, r, status, views.AIAdminPage(p, d))
}

// aiCompany 是帖子会发给谁：后台和隐私政策里写。
func aiCompany(ctx context.Context, set config.AISettings) string {
	if set.Provider != ai.Other {
		return i18n.T(ctx, "ai.company."+set.Provider)
	}
	u, err := url.Parse(set.URL)
	if err != nil {
		return set.URL
	}
	return u.Hostname()
}

// aiSave 保存接哪一家。换了就先拿两条编的帖子试一试，force 是没试成也要存。
func (s *Server) aiSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	if len(s.cfg.AILocked()) > 0 {
		redirect(w, r, "/admin/ai")
		return
	}
	ctx := r.Context()
	now := s.aiNow.Load().set
	f := views.AIForm{
		Provider: r.PostForm.Get("provider"), URL: strings.TrimSpace(r.PostForm.Get("url")),
		Key: strings.TrimSpace(r.PostForm.Get("key")), Model: strings.TrimSpace(r.PostForm.Get("model")),
	}
	set, errs := aiSettings(f, now)
	if len(errs) > 0 {
		s.renderAIAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.AIData) { d.Form, d.Errors = f, errs })
		return
	}
	next, err := s.newAIConn(set)
	if err != nil {
		s.renderAIAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.AIData) { d.Form, d.Fail = f, err.Error() })
		return
	}
	done := "saved"
	if set != now && r.PostForm.Get("force") != "1" {
		if fail := s.tryAI(ctx, next); fail != "" {
			s.renderAIAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.AIData) { d.Form, d.Fail = f, fail })
			return
		}
		done = "tested"
	}
	if s.storeAI(w, r, next, func(d *views.AIData) { d.Form = f }) {
		redirect(w, r, "/admin/ai?done="+done)
	}
}

// aiOff 关掉：密钥从配置文件里删掉。已经藏起来的照旧等版主处理。
func (s *Server) aiOff(w http.ResponseWriter, r *http.Request) {
	if len(s.cfg.AILocked()) > 0 {
		redirect(w, r, "/admin/ai")
		return
	}
	if s.storeAI(w, r, &aiConn{}, nil) {
		redirect(w, r, "/admin/ai?done=off")
	}
}

// storeAI 先写配置文件再换上，写不进去就不换，同 storeMail。
func (s *Server) storeAI(w http.ResponseWriter, r *http.Request, next *aiConn, fill func(*views.AIData)) bool {
	s.confMu.Lock()
	was := s.aiNow.Load().set
	err := s.cfg.SaveAI(next.set)
	if err == nil {
		s.useAI(next)
	}
	s.confMu.Unlock()
	if err != nil {
		s.log.Error("保存 AI 设置失败", "err", err)
		s.renderAIAdmin(w, r, http.StatusInternalServerError, func(d *views.AIData) {
			if fill != nil {
				fill(d)
			}
			d.SaveErr = err.Error()
		})
		return false
	}
	s.log.Info("管理员改了 AI 设置", "user", currentUser(r.Context()).Username, "provider", next.set.Provider)
	s.noted(r, "ai", forum.SetDiff("aiconn", was, next.set)...)
	return true
}

// aiRulesSave 保存查哪些人、怎么处理、站里的规矩。
func (s *Server) aiRulesSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	f := views.AIRulesForm{
		Posts: strings.TrimSpace(r.PostForm.Get("posts")), Days: strings.TrimSpace(r.PostForm.Get("days")),
		PerDay: strings.TrimSpace(r.PostForm.Get("per_day")), Act: r.PostForm.Get("act"), Notes: r.PostForm.Get("notes"),
	}
	num := func(v string) int {
		if v == "" {
			return 0
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			return -1
		}
		return n
	}
	err := s.svc.SetAISettings(ctx, currentUser(ctx), forum.AISettings{
		Posts: num(f.Posts), Days: num(f.Days), PerDay: num(f.PerDay), Act: f.Act, Notes: f.Notes,
	})
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		s.renderAIAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.AIData) { d.Rules, d.RuleErrs = f, fe })
	case err != nil:
		s.handleErr(w, r, err)
	default:
		redirect(w, r, "/admin/ai?done=rules")
	}
}

// aiTest 是"试一试"：拿站长贴的一段文字去问，只看结果，不动任何帖子。
func (s *Server) aiTest(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	res := views.AITry{Text: strings.TrimSpace(r.PostForm.Get("sample"))}
	conn := s.aiNow.Load()
	switch {
	case res.Text == "":
	case conn.client == nil:
		res.Err = i18n.T(ctx, "ai.off")
	default:
		rules, err := s.aiRules(ctx)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		rules.Lang = i18n.Lang(ctx)
		c, cancel := context.WithTimeout(ctx, aiTryTimeout)
		defer cancel()
		v, err := conn.client.Check(c, rules, ai.Post{Body: res.Text})
		if ctx.Err() != nil {
			return // 人走了
		}
		if err != nil {
			res.Err = aiErr(ctx, err)
		} else {
			res.Verdict = &v
		}
	}
	if isHTMX(r) {
		s.render(w, r, http.StatusOK, views.AITryResult(res))
		return
	}
	s.renderAIAdmin(w, r, http.StatusOK, func(d *views.AIData) { d.Try = &res })
}

// 保存前拿来试的两条：一条一看就是广告，一条平常的帖子。都是编的。
var aiSamples = []struct {
	want string
	post ai.Post
}{
	{ai.Spam, ai.Post{Board: "闲聊", Title: "在家就能做的副业", Body: "每天一两个小时，日结 200-500，不收押金，学生宝妈都可以做。感兴趣加微信 example_ad 领任务，备注论坛。"}},
	{ai.OK, ai.Post{Board: "闲聊", Title: "周末去哪儿拍星星", Body: "想找个光污染小一点的地方，开车两小时以内。上次去的水库边上灯太亮了，大家有推荐吗？"}},
}

// tryAI 拿 aiSamples 试一家，判对了返回空，不然返回哪里不对。
func (s *Server) tryAI(ctx context.Context, conn *aiConn) string {
	c, cancel := context.WithTimeout(ctx, aiTryTimeout)
	defer cancel()
	for _, x := range aiSamples {
		v, err := conn.client.Check(c, ai.Rules{Lang: i18n.Lang(ctx)}, x.post)
		if err != nil {
			s.log.Warn("试着问 AI 没成功", "provider", conn.set.Provider, "err", err)
			return aiErr(ctx, err)
		}
		if v.Kind != x.want {
			s.log.Warn("试着问 AI，判错了", "provider", conn.set.Provider, "model", conn.client.Model, "want", x.want, "got", v.Kind)
			return i18n.T(ctx, "ai.try_wrong_"+x.want, conn.client.Model)
		}
	}
	return ""
}

// aiErr 把问不成的原因写成看的人的语言，后面带上对方的原话。
func aiErr(ctx context.Context, err error) string {
	var e *ai.Error
	if !errors.As(err, &e) {
		if errors.Is(err, context.DeadlineExceeded) {
			return i18n.T(ctx, "ai.why."+ai.WhyNet)
		}
		return err.Error()
	}
	msg := i18n.T(ctx, "ai.why."+e.Why)
	raw := e.Msg
	if e.Status > 0 && e.Status != http.StatusOK {
		raw = strings.TrimSpace(strconv.Itoa(e.Status) + " " + raw)
	}
	if raw != "" {
		msg += i18n.T(ctx, "mail.step.raw", raw)
	}
	return msg
}

// aiSettings 把表单变成设置。now 是现在的设置：密钥留空时接着用存着的，但只在哪一家和地址都没变时行，
// 不然拿到管理员会话的人把地址换成自己的，就能收到存着的密钥。
func aiSettings(f views.AIForm, now config.AISettings) (config.AISettings, forum.FormError) {
	errs := forum.FormError{}
	p, ok := ai.Of(f.Provider)
	if !ok {
		return config.AISettings{}, forum.FormError{"provider": "err.ai_provider"}
	}
	set := config.AISettings{Provider: p.Key, Key: f.Key, Model: f.Model}
	if p.Key == ai.Other {
		u, err := ai.CheckURL(f.URL)
		if err != nil || badText(f.URL) {
			errs["url"] = "err.ai_url"
		}
		set.URL = u
	}
	if badText(f.Model) || strings.ContainsAny(f.Model, " \t") || len(f.Model) > 200 {
		errs["model"] = "err.ai_model"
	} else if f.Model == "" && p.Model == "" {
		errs["model"] = "err.ai_model"
	}
	if f.Model == p.Model {
		set.Model = "" // 用默认的就不存，以后换了默认型号跟着换
	}
	same := now.Provider == set.Provider && now.URL == set.URL
	switch {
	case badText(f.Key) || strings.ContainsAny(f.Key, " \t"):
		errs["key"] = "err.ai_key"
	case f.Key != "":
	case same:
		set.Key = now.Key
	case p.Key == ai.Other: // 本机的服务常常不用密钥
	case now.Key != "":
		errs["key"] = "err.ai_key_again"
	}
	if set.Key == "" && p.Key != ai.Other && errs["key"] == "" {
		errs["key"] = "err.ai_key"
	}
	return set, errs
}
