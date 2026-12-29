package dbmove

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"maps"
	"sync"
	"time"

	"sunkenstar/internal/backup"
	"sunkenstar/internal/config"
	"sunkenstar/internal/db"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/say"
	"sunkenstar/internal/version"
)

const (
	tick       = 2 * time.Second  // 多久追一次新内容
	fresh      = 10 * time.Minute // 核对过多久以内，换过去以前不用照常开着再核对一遍
	minFreeze  = 10 * time.Minute // 最多停多久发帖：比这还久多半是出事了，自动恢复
	waitFreeze = time.Hour        // 站长自己改设置时等多久
	dialWait   = 15 * time.Second
	maxRetry   = 30 * time.Second
)

var (
	// ErrBusy 表示已经在换了。
	ErrBusy = say.New("已经在换数据库了")
	// ErrUsed 表示新数据库里已经有人在用。
	ErrUsed = say.New("新数据库里已经有用户和帖子了")
	// ErrSame 表示新的就是现在用的这个。
	ErrSame = say.New("新数据库和现在用的是同一个")
	// ErrNotReady 表示还没跟上、没核对过，不能换过去。
	ErrNotReady = say.New("新数据库还没跟上，等一会儿再换")
)

// Options 是 Mover 要用的东西。
type Options struct {
	Config *config.Config
	Gate   *db.Gate
	Log    *slog.Logger
	// Save 把设置写进配置文件。
	Save func([]config.Setting) error
	// Restart 让程序原地重启；为空的（不支持的系统）要站长自己重启。
	Restart func()
	Tick    time.Duration // 多久追一次，默认两秒；测试里改快
}

// Mover 管着换数据库这件事，整个论坛只有一个。
type Mover struct {
	opt Options
	dir string
	own bool // 设置程序自己改得了
	now func() time.Time

	wake chan struct{} // 有活干了
	swap chan struct{} // 站长点了"现在换过去"
	back chan struct{} // 先不换了，或者等得太久

	mu     sync.Mutex
	st     state
	live   Live
	cancel context.CancelFunc // 停下正在做的
	idle   chan struct{}      // 正在做的停好了就关掉

	frozen bool // 现在不能发帖
	kept   bool // 两边一样了，不再自动恢复
	timer  *time.Timer
}

// Live 是不用记下来的进度。
type Live struct {
	Step   string // 复制时 read、check、index；跟进时 pull、check；换过去时 check、freeze、pull、verify、restart
	Table  string // 正在复制哪张表
	Rows   int64  // 这张表复制了几行、一共几行
	Of     int64
	Done   float64 // 复制了几成，0 到 1
	Left   time.Duration
	Behind int64 // 还差几处改动
	// Trouble 是跟不上新内容的原因，过一会儿会自己再试；好了就没有了。
	Trouble string
}

// Status 是现在换到哪一步了，给页面用。
type Status struct {
	Phase    Phase
	From, To DB
	Own      bool
	Manual   bool   // 要站长自己重启
	Err      string // 没复制成、没换过去的原因
	Ready    bool   // 核对过、跟上了，可以换过去
	Took     time.Duration
	Size     int64 // 新数据库占多少硬盘
	Started  time.Time
	Frozen   time.Time
	Finished time.Time
	Live
}

// New 接着上次的进度。要在 Boot 认过（Begin）以后建；刚换过去的那次启动再用 Confirm 记下换好了。
func New(opt Options) *Mover {
	if opt.Tick == 0 {
		opt.Tick = tick
	}
	m := &Mover{
		opt: opt, dir: opt.Config.DataDir, now: time.Now,
		wake: make(chan struct{}, 1), swap: make(chan struct{}, 1), back: make(chan struct{}, 1),
	}
	m.own = own(opt.Config)
	st, err := load(m.dir)
	if err != nil {
		opt.Log.Error("读不了换数据库的进度", "file", statePath(m.dir), "err", err)
	}
	m.st = *st
	if m.active() {
		m.live.Step = "pull"
		opt.Log.Info("接着换数据库", "to", m.st.To.Label(), "phase", m.st.Phase)
		m.wake <- struct{}{}
	}
	return m
}

// Confirm 记下换好了（见 Boot.Confirm），页面上跟着显示。
func (m *Mover) Confirm(b *Boot) error {
	if !b.Pending() {
		return nil
	}
	if err := b.Confirm(); err != nil {
		return err
	}
	st, err := load(m.dir)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.st = *st
	return nil
}

// SetRestart 换上让程序原地重启的办法，要在 Run 以前调用。
func (m *Mover) SetRestart(f func()) { m.opt.Restart = f }

// active 表示有活要干。调用方拿着锁，或者还没开始跑。
func (m *Mover) active() bool { return m.st.Phase == Copying || m.st.Phase == Follow }

// Frozen 表示正在换过去，不能发帖。
func (m *Mover) Frozen() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.frozen
}

// Busy 表示正在换，别的要占着数据库的事（换服务器）先别开始。
func (m *Mover) Busy() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.st.Phase != None && m.st.Phase != Failed && m.st.Phase != Done
}

// Status 是现在的进度。
func (m *Mover) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.st
	return Status{
		Phase: st.Phase, From: st.From, To: st.To, Own: m.own, Manual: m.opt.Restart == nil, Err: st.Err,
		Ready: st.Phase == Follow && !st.Checked.IsZero() && m.live.Step == "",
		Took:  st.Took, Size: st.Size, Started: st.Started, Frozen: st.Frozen, Finished: st.Finished, Live: m.live,
	}
}

// update 改状态并存下来。存不下来只记日志：论坛照常用，只是重启以后要从更早的地方接着来。
func (m *Mover) update(f func(*state)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f(&m.st)
	if err := m.st.save(m.dir); err != nil {
		m.opt.Log.Error("记不下换数据库的进度", "err", err)
	}
}

func (m *Mover) show(f func(*Live)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f(&m.live)
}

func (m *Mover) phase() Phase {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.st.Phase
}

// Start 试新数据库连不连得上、是不是空的，没问题就开始复制。
func (m *Mover) Start(ctx context.Context, to DB) error {
	if m.Busy() {
		return ErrBusy
	}
	from := current(m.opt.Config)
	if from.same(to) {
		return ErrSame
	}
	try, cancel := context.WithTimeout(ctx, dialWait)
	defer cancel()
	_, used, err := db.LastVersion(try, to.Driver, to.DSN)
	if err != nil {
		return err
	}
	if used {
		return ErrUsed
	}
	busy := false
	m.update(func(st *state) {
		if busy = st.Phase != None && st.Phase != Failed && st.Phase != Done; busy {
			return // 点了两下
		}
		*st = state{Phase: Copying, From: from, To: to, Old: inFile(m.opt.Config), Started: m.now()}
		m.live = Live{Step: "read"}
	})
	if busy {
		return ErrBusy
	}
	m.opt.Log.Info("开始换数据库：复制一份", "from", from.Label(), "to", to.Label())
	m.kick()
	return nil
}

func (m *Mover) kick() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// Stop 停下不换了，把新数据库里复制过去的清掉。论坛一直用着旧的，不受影响。
// 清不掉时返回原因：新数据库里还留着那份，再换以前要站长自己删。
func (m *Mover) Stop(ctx context.Context) error {
	m.mu.Lock()
	if m.st.Phase != Copying && m.st.Phase != Follow {
		m.mu.Unlock()
		return nil
	}
	to, cancel, idle := m.st.To, m.cancel, m.idle
	m.st = state{}
	m.live = Live{}
	err := m.st.save(m.dir)
	m.mu.Unlock()
	if err != nil {
		m.opt.Log.Error("记不下换数据库的进度", "err", err)
	}
	if cancel != nil {
		cancel()
		select {
		case <-idle:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	m.opt.Log.Info("不换数据库了，清掉复制过去的", "to", to.Label())
	return backup.Clear(ctx, to.Driver, to.DSN)
}

// SwitchNow 换过去。要先跟上、核对过。
func (m *Mover) SwitchNow() error {
	if !m.Status().Ready {
		return ErrNotReady
	}
	m.show(func(l *Live) { l.Step = "check" })
	select {
	case m.swap <- struct{}{}:
	default:
	}
	return nil
}

// Back 在等站长改设置的时候先不换了：恢复发帖，接着跟新内容。
func (m *Mover) Back() {
	if m.phase() == Wait {
		select {
		case m.back <- struct{}{}:
		default:
		}
	}
}

// Dismiss 收起"换好了"或者"没换成"。
func (m *Mover) Dismiss() {
	m.update(func(st *state) {
		if st.Phase == Done || st.Phase == Failed {
			*st = state{}
		}
	})
}

// hold、release、keep 管"不能发帖"：hold 开始，d 以后自动恢复；keep 是两边一样了，不再自动恢复，已经恢复了的返回 false。
func (m *Mover) hold(d time.Duration) time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.frozen, m.kept = true, false
	m.timer = time.AfterFunc(d, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.frozen && !m.kept {
			m.opt.Log.Warn("换数据库停得太久，自动恢复发帖")
			m.thaw()
		}
	})
	return m.now().Add(d)
}

func (m *Mover) release() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.thaw()
}

// thaw 恢复发帖。调用方拿着锁。
func (m *Mover) thaw() {
	if m.timer != nil {
		m.timer.Stop()
	}
	if m.frozen {
		m.frozen, m.kept = false, false
		m.opt.Gate.Thaw()
	}
}

func (m *Mover) keep() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.frozen {
		return false
	}
	m.kept = true
	m.timer.Stop()
	return true
}

// Run 在后台干活，一直到论坛关掉。
func (m *Mover) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.wake:
		}
		jctx, cancel := context.WithCancel(ctx)
		idle := make(chan struct{})
		m.mu.Lock()
		ok := m.active() // 点了开始马上又点了停下的，没有活了
		j := &job{Mover: m, id: m.st.Started, to: m.st.To}
		if ok {
			m.cancel, m.idle = cancel, idle
		}
		m.mu.Unlock()
		if ok {
			j.work(jctx)
		}
		cancel()
		m.mu.Lock()
		if m.idle == idle {
			m.cancel, m.idle = nil, nil
		}
		m.mu.Unlock()
		close(idle)
	}
}

// job 是从复制到换过去的一趟。站长停下以后，它再说什么都不算数：id 对不上了。
type job struct {
	*Mover
	id time.Time
	to DB
}

func (j *job) update(f func(*state)) {
	j.Mover.update(func(st *state) {
		if st.Started.Equal(j.id) {
			f(st)
		}
	})
}

func (j *job) show(f func(*Live)) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.st.Started.Equal(j.id) {
		f(&j.live)
	}
}

// snap 是现在记着的状态。
func (j *job) snap() state {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.st
}

func (j *job) work(ctx context.Context) {
	if j.phase() == Copying {
		if err := j.copy(ctx); err != nil {
			if ctx.Err() != nil {
				return // 停下了，或者论坛在关：下次启动从头复制
			}
			j.opt.Log.Error("换数据库：没复制成，现在的数据库没有动", "err", err)
			j.update(func(st *state) { st.Phase, st.Err = Failed, err.Error() })
			return
		}
	}
	for wait := j.opt.Tick; ; wait = min(wait*2, maxRetry) {
		err := j.follow(ctx, func() { wait = j.opt.Tick })
		if err == nil || ctx.Err() != nil {
			return
		}
		// 新数据库连不上、旧的正忙：过一会儿再来，论坛照常用。
		j.opt.Log.Warn("换数据库：跟不上新内容，过一会儿再试", "err", err)
		j.show(func(l *Live) { l.Step, l.Trouble = "pull", err.Error() })
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// source 打开旧数据库，只用来读，不挡论坛写入。
func (m *Mover) source() (*backup.SyncSource, error) {
	c := m.opt.Config
	sdb, err := db.OpenReader(c.DBDriver, c.DBDSN)
	if err != nil {
		return nil, err
	}
	return backup.NewSyncSource(sdb, c.DBDriver), nil
}

// copy 复制第一份：和备份、恢复是同一套，写完从新数据库读回来逐表核对过才算数，中途出错新数据库还是空的。
func (j *job) copy(ctx context.Context) error {
	src, err := j.source()
	if err != nil {
		return err
	}
	defer src.DB.Close()
	j.show(func(l *Live) { *l = Live{Step: "read"} })
	count, err := src.Counts(ctx)
	if err != nil {
		return err
	}
	c := j.opt.Config
	from := backup.Source{Driver: c.DBDriver, DSN: c.DBDSN, Version: version.Version, TempDir: c.DataDir}
	rc := stream(func(w io.Writer) error {
		_, err := backup.Dump(ctx, from, w)
		return err
	})
	defer rc.Close()
	p := newProgress(count, j.now)
	_, err = backup.Restore(ctx, j.to.Driver, j.to.DSN, rc, backup.RestoreOptions{
		// 开始以前看过是空的。上次复制完、还没记下来就断电的，里面是我们自己写的那份，盖掉重来。
		Force:     true,
		Step:      func(table string, rows int64) { j.show(func(l *Live) { p.at(l, table, rows) }) },
		Progress:  func(table string, _ int64) { j.show(func(l *Live) { p.end(l, table) }) },
		Verifying: func() { j.show(func(l *Live) { *l = Live{Step: "check", Done: 1} }) },
	})
	if err != nil {
		return err
	}
	sdb, err := db.OpenSQL(j.to.Driver, j.to.DSN)
	if err != nil {
		return err
	}
	defer sdb.Close()
	cur, err := backup.InitCursor(ctx, sdb, j.to.Driver, j.now())
	if err != nil {
		return err
	}
	if err := j.index(ctx); err != nil {
		return err
	}
	j.update(func(st *state) { st.Phase, st.Cursor, st.Err = Follow, cur, "" })
	j.show(func(l *Live) { *l = Live{Step: "pull"} })
	j.opt.Log.Info("换数据库：复制好了，接着跟新内容", "to", j.to.Label())
	return ctx.Err()
}

// index 在新数据库里先把搜索用的索引建好：换过去再建的话，建好以前搜索是慢的，大站要慢上几十分钟。
// 复制以后再建比边写边建快。这时候没人用新数据库，建多久都不要紧，新帖等它建好再跟。
func (j *job) index(ctx context.Context) error {
	client, err := db.Open(j.to.Driver, j.to.DSN)
	if err != nil {
		return err
	}
	defer client.Close()
	_, err = forum.New(client, j.to.Driver).EnsureSearchIndex(ctx, func() {
		j.show(func(l *Live) { l.Step = "index" })
		j.opt.Log.Info("换数据库：建搜索用的索引")
	})
	return err
}

// openTarget 打开新数据库准备写。中途升级过论坛的话，旧数据库的表变了，新的先跟着变。
func (j *job) openTarget(ctx context.Context) (*sql.DB, *backup.Applier, error) {
	client, err := db.Open(j.to.Driver, j.to.DSN)
	if err != nil {
		return nil, nil, err
	}
	err = db.Migrate(ctx, client)
	client.Close()
	if err != nil {
		return nil, nil, err
	}
	sdb, err := db.OpenSQL(j.to.Driver, j.to.DSN)
	if err != nil {
		return nil, nil, err
	}
	ap, err := backup.NewApplier(ctx, sdb, j.to.Driver)
	if err != nil {
		sdb.Close()
		return nil, nil, err
	}
	return sdb, ap, nil
}

// follow 跟着旧数据库里的新内容，跟上了就两边核对一遍，然后等站长点"现在换过去"。
// 换过去了返回 nil；出错时返回，过一会儿再来。追成一次就调用 ok。
func (j *job) follow(ctx context.Context, ok func()) error {
	j.show(func(l *Live) { l.Step = "pull" })
	drain(j.swap) // 以前点的不算，免得隔了很久突然换过去
	src, err := j.source()
	if err != nil {
		return err
	}
	defer src.DB.Close()
	sdb, ap, err := j.openTarget(ctx)
	if err != nil {
		return err
	}
	defer sdb.Close()
	want, err := src.Schema(ctx)
	if err != nil {
		return err
	}
	if d := backup.SameSchema(want, ap.Schema()); d != "" {
		return say.Errorf("两个数据库的表不一样：%s", d)
	}
	cur := clone(j.snap().Cursor)
	sj := &backup.SyncJob{Client: &origin{j.Mover, src}, Applier: ap, Cursor: cur, Limit: 2000, Now: j.now}
	checked := false // 这次启动以后核对过没有：停着的时候两边各自变过什么说不准，核对过才放心
	t := time.NewTicker(j.opt.Tick)
	defer t.Stop()
	for {
		ps, err := sj.Pull(ctx)
		if err != nil {
			return err
		}
		ok()
		j.show(func(l *Live) { l.Behind, l.Trouble = ps.Behind, "" })
		if ps.Upserts+ps.Deletes+len(ps.Failed) > 0 { // 没有新内容时不用每两秒写一次文件
			j.update(func(st *state) { st.Cursor = clone(cur) })
		}
		if !checked && ps.Behind == 0 && len(ps.Failed) == 0 {
			if err := j.check(ctx, sj); err != nil {
				return err
			}
			checked = true
			j.show(func(l *Live) { l.Step = "" })
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		case <-j.swap:
			done, err := j.change(ctx, sj)
			if done || ctx.Err() != nil {
				return err
			}
			if err != nil {
				j.opt.Log.Error("换数据库：没换过去，接着用现在的", "err", err)
				j.update(func(st *state) { st.Phase, st.Err, st.Frozen = Follow, err.Error(), time.Time{} })
			}
			j.show(func(l *Live) { *l = Live{} })
		}
	}
}

// clone 抄一份进度：追新内容时一直在改它，存下来的那份不能跟着变。
func clone(c *backup.SyncCursor) *backup.SyncCursor {
	return &backup.SyncCursor{After: c.After, Gaps: maps.Clone(c.Gaps), Retry: maps.Clone(c.Retry)}
}

func drain(c chan struct{}) {
	select {
	case <-c:
	default:
	}
}

// check 趁论坛照常用着把两边逐段核对一遍，对不上的重拉。顺便知道换过去时要停多久。
func (j *job) check(ctx context.Context, sj *backup.SyncJob) error {
	j.show(func(l *Live) { l.Step = "check" })
	t0 := j.now()
	vs, err := sj.Verify(ctx)
	if err != nil {
		return err
	}
	took := j.now().Sub(t0)
	j.opt.Log.Info("换数据库：两边核对过一遍", "took", took.Round(time.Millisecond), "repaired", vs.Segments)
	size, err := db.SizeOf(ctx, sj.Applier.DB, sj.Applier.Dialect)
	if err != nil {
		return err
	}
	j.update(func(st *state) { st.Checked, st.Took, st.Size, st.Cursor = j.now(), took, size, clone(sj.Cursor) })
	return nil
}

// change 换过去：停下发帖，搬完最后几条，逐表核对到完全一致，改设置，重启。
// done 表示论坛要用新数据库重新启动了（或者正在关）；没换成的返回原因，这时已经恢复发帖。
func (j *job) change(ctx context.Context, sj *backup.SyncJob) (done bool, err error) {
	if j.now().Sub(j.snap().Checked) > fresh {
		if err := j.check(ctx, sj); err != nil {
			return false, err
		}
	}
	j.update(func(st *state) { st.Phase, st.Err, st.Frozen = Switch, "", j.now() })
	j.opt.Log.Info("换数据库：停下发帖，搬最后几条")
	err = sj.Cutover(ctx, "", max(minFreeze, 4*j.snap().Took), func(s backup.CutoverStep) {
		if !s.Done && (s.Name == "freeze" || s.Name == "pull" || s.Name == "verify") {
			j.show(func(l *Live) { l.Step = s.Name })
		}
	})
	if err != nil {
		return false, err
	}
	j.show(func(l *Live) { l.Step = "restart" })
	if !j.own {
		return j.wait(ctx)
	}
	// 先记下再改设置：改到一半断电，重启时两边对得上。
	j.update(func(st *state) { st.Phase, st.Tries = Restart, 0 })
	if err := j.opt.Save(j.to.settings()); err != nil {
		j.release()
		return false, say.Errorf("改不了配置文件：%w", err)
	}
	j.opt.Log.Info("换数据库：两边一样了，设置已经改好，重启", "to", j.to.Label())
	if j.opt.Restart != nil {
		j.opt.Restart()
	}
	return true, nil
}

// wait 等站长自己改设置、重启。等太久或者站长不想换了，恢复发帖接着跟。
func (j *job) wait(ctx context.Context) (done bool, err error) {
	drain(j.back)
	j.update(func(st *state) { st.Phase, st.Tries = Wait, 0 })
	j.opt.Log.Info("换数据库：两边一样了，等站长改好设置重启", "to", j.to.Label())
	t := time.NewTimer(waitFreeze)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return true, nil
	case <-j.back:
		j.release()
		j.update(func(st *state) { st.Phase, st.Frozen = Follow, time.Time{} })
		return false, nil
	case <-t.C:
		j.release()
		return false, say.New("等了一个小时还没改好设置，先恢复发帖了")
	}
}
