// Package web 是 HTTP 层：路由、中间件、页面处理函数、静态资源。
package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/a-h/templ"
	"golang.org/x/time/rate"

	"sunkenstar/internal/backup"
	"sunkenstar/internal/captcha"
	"sunkenstar/internal/config"
	"sunkenstar/internal/db"
	"sunkenstar/internal/dbmove"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/importer"
	"sunkenstar/internal/picscan"
	"sunkenstar/internal/theme"
	"sunkenstar/internal/update"
	"sunkenstar/internal/version"
	"sunkenstar/internal/web/views"
)

const sessionCookie = "sunkenstar_session"

// Server 持有处理请求需要的一切。
type Server struct {
	cfg     *config.Config
	base    string // 装在子路径下时的前缀，比如 /forum；装在根上时为空（见 basepath.go）
	svc     *forum.Service
	upd     *update.Updater
	bak     *backup.Manager
	log     *slog.Logger
	assets  *assets
	handler http.Handler
	sync    *syncServer // 同步转移：冻结、搬走以后的跳转

	strayFiles sync.Map // 存进来了、没记到数据库里的附件，每小时清理一次（见 cleanupFiles）

	// 限流（见 limits.go）。登录了的人做的事按人算，没登录的、和登录有关的按 IP 算。
	postLimit    *limiter // 发帖、回帖
	regs         regCounter
	reactLimit   *limiter // 表情回应
	authLimit    *limiter // 登录、注册
	reportLimit  *limiter // 举报
	uploadLimit  *limiter // 上传图片和附件
	tickets      tickets  // MCP 里给出去的传图片用的临时钥匙
	fileLimit    *limiter // 下载附件
	searchLimit  *limiter // 搜索（每次都要扫一遍楼层表）
	passkeyLimit *limiter // 要 Passkey 登录的题目
	oauthLimit   *limiter // 去第三方网站登录
	previewLimit *limiter // 发帖前的预览（每次要渲染一遍）
	similarLimit *limiter // 发帖时找相似的帖子
	mentionLimit *limiter // 写 @ 时提示名字，打一个字问一次
	readLimit    *limiter // 说看到了第几层
	draftLimit   *limiter // 存草稿、问草稿
	pushLimit    *limiter // 开、关、试发推送
	exportLimit  *limiter // 导出个人数据（按人算，打包要读很多表）
	codeLimit    *limiter // 两步验证的验证码（按人算）
	pwLimit      *limiter // 密码连着输错（按账号算）
	migrateLimit *limiter // 迁移令牌、同步密钥不对的请求（对的不限）

	onExternal func(*external)             // 测试里把外面的服务换成假的
	tryHTTP    *http.Client                // 试着打开图片用的，为空时用默认的；测试里换成认得测试证书的
	cop        *http.CrossOriginProtection // 跨站请求防护
	extNow     atomic.Pointer[external]    // 按配置建的第三方登录、短信、人机验证、图片存储，在后台改了就整个换掉（见 live_conf.go）

	mux *http.ServeMux // 所有路由，用来看一个地址能不能直接打开（见 pagePath）

	imgSem chan struct{}                     // 同时处理的图片数
	picSem chan struct{}                     // 同时从对象存储取回来转发的图片数（见 vip.go）
	hosts  *cache[struct{}, map[string]bool] // 外部图床在哪些网站上（见 imageHosts）
	covers *coverQueue                       // 后台做列表里的封面：视频封面、图片缩略图
	cards  *cardHub                          // 去抓网址的标题和图，见 linkcards.go
	wall   picHub                            // 后台做星图的小图，见 pics.go
	sweep  picSweep                          // 后台清没用上的图，见 picclean.go
	purge  purgeSweep                        // 彻底删除的图和附件，见 purge.go
	hooks  *hookHub                          // 有新帖、有举报时通知别处（见 webhooks.go）
	push   *pushHub                          // 推送到用户的设备上，见 push.go

	mailNow atomic.Pointer[mailConn]            // 现在用的发信设置，在后台改了就整个换掉（见 mailset.go）
	siteNow atomic.Pointer[config.SiteSettings] // 站名和默认外观，同 mailNow（见 siteset.go）
	lights  map[string]theme.Light              // 自带的几套配色白天的颜色（见 look.go 的 light）
	iconSVG string                              // 默认配色的站标，static/favicon.svg
	appNow  atomic.Pointer[appIconSet]          // 照站点配色画好的桌面图标
	iconNow atomic.Pointer[siteIcon]            // 上次给站标换好的颜色，每打开一页都要用
	confMu  sync.Mutex                          // 在后台改配置文件一次一个：都是读出来改几行再写回去
	lookMu  sync.Mutex                          // 改外观（颜色、logo、自定义样式）也一次一个：几样存在一起
	mailWG  sync.WaitGroup

	aiNow atomic.Pointer[aiConn] // 现在接着哪一家 AI，同 mailNow（见 aicheck.go）
	aiq   aiQueue                // 后台一条一条去问

	picNow    atomic.Pointer[picConn] // 现在接着哪一家图片审核服务，同 aiNow（见 picreview.go）
	picq      picQueue                // 后台一张一张去看
	onPicScan func(*picscan.Client)   // 测试里换成假的服务

	load  loadWatch     // 这台机器忙不忙（见 database.go）
	mover *dbmove.Mover // 开着论坛换数据库（见 dbmove.go）

	// 对谁都一样的数据，大家共用一份（见 cache.go）
	stats    *cache[struct{}, *forum.Stats]
	figures  *cache[string, *forum.Statistics]     // 后台的数据统计，按时间范围
	dbNow    *cache[struct{}, *views.DatabaseData] // 后台的"数据库"，概况也用
	hot      *cache[struct{}, []*ent.Thread]       // 潮汐风格侧栏的本周热议
	more     *cache[int, []*ent.Thread]            // 帖子底下"接着看"的候选，键是版块 ID，0 是所有版块
	titles   *cache[struct{}, *forum.TitleIndex]   // 最近的标题，发帖时找相似的用
	ranks    *cache[rankKey, *forum.Rankings]
	today    *cache[int64, *views.TodayData]   // 首页的"今日看点"，键是今天从哪一刻开始
	best     *cache[struct{}, *forum.BestPost] // "今日看点"里的最佳楼层，算起来最慢，单独存
	people   *cache[int, int]                  // 很长的帖子有多少人参与，键是主题 ID
	sitemaps *cache[struct{}, []int]           // 站点地图分几段
	helped   *cache[struct{}, []int]           // 哪些版块有求助帖（见 help.go）
	guest    *cache[guestKey, *guestPage]      // 没登录的人看的首页和版块页；nil 表示不缓存

	live    *liveHub // 实时推送的连接
	liveKey []byte   // 推送里"谁发的回帖"用的密钥（每次启动随机生成），见 liveAuthor

	cer ceremonies // 没完成的 Passkey 操作

	connectCodes  passes[connectPass] // 外接应用登录：还没用的授权码
	connectTokens passes[connectPass] // 外接应用登录：访问令牌
	waCache       sync.Map            // 对外地址 → WebAuthn 配置
	waMu          sync.Mutex
	waHosts       int

	proofs proofs // 哪些会话刚证明过是本人（见 confirm.go）

	oauthHTTP *http.Client // 和第三方网站的接口打交道

	smsLog   *smsLog  // 最近给哪些号码发过短信
	smsLimit *limiter // 发短信（按 IP）

	apiLimit     *limiter // 开放接口：对的令牌按令牌算，不对的按 IP 算
	appLimit     *limiter // 外接应用的：后面是很多用户在用，比一个人的令牌宽
	apiPostLimit *limiter // 用接口发帖、回帖（按令牌算）

	cfDown     atomic.Int64   // 到什么时候为止不放 Cloudflare 的验证框（核对不了以后），UnixNano
	pics       *captcha.Maker // 自带的图形验证码
	picLimit   *limiter       // 看图、换一张、先核对一下（按 IP）
	topupLimit *limiter       // 输充值码

	apps      *appHub  // 外接应用的卡片：现在谁能露面、谁没回应（见 cards.go）
	cardLimit *limiter // 按卡片上的按钮
}

// New 创建 Server。upd 为 nil 时不提供在线升级；bak 为 nil 时不自动备份，后台仍然可以手动备份。
func New(cfg *config.Config, svc *forum.Service, log *slog.Logger, upd *update.Updater, bak *backup.Manager) (*Server, error) {
	a, err := loadAssets()
	if err != nil {
		return nil, err
	}
	views.AssetURL = a.url
	if upd == nil {
		upd = update.New(update.Options{Mode: update.ModeOff, DataDir: cfg.DataDir})
	}
	if bak == nil {
		remote, err := remoteOf(cfg)
		if err != nil {
			return nil, err
		}
		bak = backup.NewManager(backup.Options{
			Source:  backup.Source{Driver: cfg.DBDriver, DSN: cfg.DBDSN, Version: version.Version},
			Dir:     cfg.BackupDir(),
			Uploads: cfg.UploadDir(),
			Remote:  remote,
			Log:     log,
		})
	}

	lights, icon, err := a.colors()
	if err != nil {
		return nil, err
	}

	liveKey := make([]byte, 32)
	if _, err := rand.Read(liveKey); err != nil {
		return nil, err
	}
	s := &Server{
		liveKey:      liveKey,
		cfg:          cfg,
		base:         cfg.BasePath(),
		svc:          svc,
		upd:          upd,
		bak:          bak,
		log:          log,
		assets:       a,
		lights:       lights,
		iconSVG:      icon,
		postLimit:    newUserLimiter(rate.Every(3*time.Second), 6),
		reactLimit:   newUserLimiter(rate.Every(300*time.Millisecond), 20),
		authLimit:    newLimiter(rate.Every(10*time.Second), 6),
		reportLimit:  newUserLimiter(rate.Every(20*time.Second), 5),
		uploadLimit:  newUserLimiter(rate.Every(5*time.Second), 10),
		fileLimit:    newUserLimiter(rate.Every(2*time.Second), 30),
		searchLimit:  newUserLimiter(rate.Every(2*time.Second), 10),
		passkeyLimit: newLimiter(rate.Every(2*time.Second), 10),
		oauthLimit:   newLimiter(rate.Every(2*time.Second), 10),
		previewLimit: newUserLimiter(rate.Every(time.Second), 20),
		similarLimit: newUserLimiter(rate.Every(time.Second), 20),
		mentionLimit: newUserLimiter(rate.Every(300*time.Millisecond), 30),
		pushLimit:    newUserLimiter(rate.Every(2*time.Second), 20),
		readLimit:    newUserLimiter(rate.Every(time.Second), 60),
		draftLimit:   newUserLimiter(rate.Every(2*time.Second), 60),
		exportLimit:  newLimiter(rate.Every(10*time.Minute), 3),
		codeLimit:    newLimiter(rate.Every(3*time.Minute), 10),
		pwLimit:      newLimiter(rate.Every(2*time.Minute), 10),
		pics:         captcha.New(),
		picLimit:     newLimiter(rate.Every(time.Second), 40),
		topupLimit:   newUserLimiter(rate.Every(2*time.Second), 20),
		cardLimit:    newUserLimiter(rate.Every(time.Second), 10),
		apps:         newAppHub(),
		smsLimit:     newLimiter(rate.Every(3*time.Minute), 10), // 手机上网的人常常好多人共用一个 IP，不能太紧
		migrateLimit: newLimiter(rate.Every(6*time.Second), 20),
		apiLimit:     newLimiter(rate.Every(500*time.Millisecond), 60),
		appLimit:     newLimiter(10, 120),
		apiPostLimit: newLimiter(rate.Every(5*time.Second), 30),
		imgSem:       make(chan struct{}, 2),
		picSem:       make(chan struct{}, 8),
		hosts:        newCache[struct{}, map[string]bool](sharedTTL, 10, 1),
		covers:       newCoverQueue(cfg.VideoCovers),
		hooks:        newHookHub(),
		push:         newPushHub(),
		cards:        newCardHub(cfg.Lang),
		live:         newLiveHub(cfg.LiveMax),
		stats:        newCache[struct{}, *forum.Stats](sharedTTL, 10, 1),
		figures:      newCache[string, *forum.Statistics](sharedTTL, 10, len(forum.Spans)),
		dbNow:        newCache[struct{}, *views.DatabaseData](sharedTTL, 10, 1),
		hot:          newCache[struct{}, []*ent.Thread](sharedTTL, 10, 1),
		more:         newCache[int, []*ent.Thread](sharedTTL, 10, 200),
		titles:       newCache[struct{}, *forum.TitleIndex](sharedTTL, 10, 1),
		ranks:        newCache[rankKey, *forum.Rankings](sharedTTL, 10, 8),
		today:        newCache[int64, *views.TodayData](sharedTTL, 10, 2),
		people:       newCache[int, int](sharedTTL, 10, 500),
		sitemaps:     newCache[struct{}, []int](sharedTTL, 10, 1),
		helped:       newCache[struct{}, []int](sharedTTL, 10, 1),
		best:         newCache[struct{}, *forum.BestPost](sharedTTL, 10, 1),
		smsLog:       &smsLog{},
		oauthHTTP:    &http.Client{Timeout: 15 * time.Second},
	}
	if cfg.GuestCache > 0 {
		s.guest = newCache[guestKey, *guestPage](time.Duration(cfg.GuestCache)*time.Second, 2, guestPages)
	}
	x, err := s.newExternal(cfg)
	if err != nil {
		return nil, err
	}
	s.extNow.Store(x)
	s.useZone()
	s.sync = newSyncServer(cfg.DataDir, svc.Gate(), cfg.DBDriver, cfg.DBDSN, log)
	s.mover = dbmove.New(dbmove.Options{Config: cfg, Gate: svc.Gate(), Log: log, Save: s.saveDB})
	// 新回复、新通知在事务提交以后推给打开着的页面。
	svc.Events = s.onEvent
	site := cfg.Site()
	s.siteNow.Store(&site)
	svc.BuiltinTopics = s.builtinTopics
	mc, err := s.newMailConn(cfg.Mail())
	if err != nil {
		return nil, err
	}
	s.useMail(mc)
	ac, err := s.newAIConn(cfg.AI())
	if err != nil {
		return nil, err
	}
	s.useAI(ac)
	svc.PicFile = s.ownImage
	pc, err := s.newPicConn(cfg.PicReview())
	if err != nil {
		return nil, err
	}
	s.usePics(pc)
	if err := svc.LoadVeils(context.Background()); err != nil {
		return nil, err
	}
	if err := svc.LoadRules(context.Background()); err != nil {
		return nil, err
	}
	if err := svc.LoadVisits(context.Background()); err != nil {
		return nil, err
	}

	// 跨站请求防护（Go 1.25+）：检查 Sec-Fetch-Site 和 Origin，不需要在表单里放令牌。
	cop := http.NewCrossOriginProtection()
	s.cop = cop
	if o := cfg.Origin(); o != "" {
		// 反向代理没有转发原始 Host 时，Origin 和 Host 对不上，这里显式信任对外地址（不带子路径：Origin 头里没有路径）。
		if err := cop.AddTrustedOrigin(o); err != nil {
			return nil, err
		}
	}
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.errorPage(w, r, http.StatusForbidden)
	}))

	// 中间件从外到内：压缩 → 子路径（去掉、加上前缀）→ 恢复 panic → 真实 IP → 日志 → 安全响应头 → 跨站防护 → 语言 →
	// 搬家（冻结、跳转）→ 登录用户 → 访问统计 → 封掉的 IP → 关站维护 → 路由。真实 IP 要放在日志外面，日志才记得到访客的 IP。
	// 子路径放在外面：里面的一切（日志、令牌打码、路由）看到的都是根路径的写法。压缩在它外面，它要改没压过的 HTML。
	mux := s.routes()
	if err := checkBasePath(mux, s.base); err != nil {
		return nil, err
	}
	s.mux = mux
	var h http.Handler = mux
	h = s.closedGuard(h)
	h = s.ipGuard(h)
	h = s.countVisits(h)
	h = s.withUser(h)
	h = s.migrateGuard(h)
	h = s.withLang(h)
	h = cop.Handler(h)
	h = securityHeaders(h)
	h = s.logRequests(h)
	h = s.withClientInfo(h)
	h = s.recoverPanics(h)
	s.handler = withCompress(withBasePath(s.base, h))
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

// StartBackground 启动后台任务：定时重算热度、清理过期会话、邮件令牌、旧通知和限流记录，补没做的封面。ctx 取消时退出。
// ctx 取消时还会断开所有实时推送的长连接，不然关闭服务器时要等它们超时。
func (s *Server) StartBackground(ctx context.Context) {
	go func() {
		<-ctx.Done()
		s.live.close()
	}()
	s.covers.mu.Lock()
	s.covers.base = ctx
	s.covers.mu.Unlock()
	s.aiq.mu.Lock()
	s.aiq.base = ctx
	s.aiq.mu.Unlock()
	s.kickAI()
	s.picq.mu.Lock()
	s.picq.base = ctx
	s.picq.mu.Unlock()
	s.kickPics()
	go s.backfillCovers(ctx)
	go s.mover.Run(ctx)
	s.startPics(ctx)
	go s.saveVisitsLoop(ctx)
	go s.sendNotesLoop(ctx)
	s.startHooks(ctx)
	go s.pushLoop(ctx)
	go s.minuteLoop(ctx)
	s.cardLoop(ctx)
	go s.cardsLoop(ctx)
	go s.searchIndex(ctx)
	go func() {
		// 大站数一遍全站要几秒，先数好，不让重启后第一个来的人等。出错不要紧，有人来时会再数。
		_, _ = s.cachedStats(ctx)
		_, _ = s.cachedToday(ctx)
		_, _ = s.databaseData(ctx)
		_, _ = s.statistics(ctx, forum.Span30Days)
	}()
	go func() {
		hot := time.NewTicker(10 * time.Minute)
		hourly := time.NewTicker(time.Hour)
		defer hot.Stop()
		defer hourly.Stop()
		s.recomputeHot(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-hot.C:
				s.recomputeHot(ctx)
			case <-hourly.C:
				if n, err := s.svc.CleanupSessions(ctx); err != nil {
					s.log.Error("清理会话失败", "err", err)
				} else if n > 0 {
					s.log.Info("清理过期会话", "count", n)
				}
				if _, err := s.svc.CleanupTokens(ctx); err != nil {
					s.log.Error("清理过期的邮件令牌失败", "err", err)
				}
				if s.svc.Gate().Frozen() {
					// 正在切换服务器：作废竞猜要写主题和星砂，等冻结解除（或者交给新站）
				} else if n, err := s.svc.VoidStaleWagers(ctx); err != nil {
					s.log.Error("作废没开奖的竞猜失败", "err", err)
				} else if n > 0 {
					s.log.Info("作废封盘太久没开奖的竞猜", "count", n)
				}
				if s.svc.Gate().Frozen() {
					// 正在切换服务器：退悬赏也要写主题和星砂
				} else if n, err := s.svc.ExpireBounties(ctx); err != nil {
					s.log.Error("退回到期的悬赏失败", "err", err)
				} else if n > 0 {
					s.log.Info("退回到期没采纳的悬赏", "count", n)
				}
				if s.svc.Gate().Frozen() {
					// 正在切换服务器：不删东西
				} else if n, err := s.svc.CleanupHeld(ctx); err != nil {
					s.log.Error("清理驳回的帖子失败", "err", err)
				} else if n > 0 {
					s.log.Info("清理驳回太久的帖子", "count", n)
				}
				if s.svc.Gate().Frozen() {
					// 正在切换服务器：不删东西
				} else if _, err := s.svc.CleanupChecks(ctx); err != nil {
					s.log.Error("清理 AI 审查的旧记录失败", "err", err)
				}
				if s.svc.Gate().Frozen() {
					// 正在切换服务器：不删东西
				} else if _, err := s.svc.CleanupSame(ctx); err != nil {
					s.log.Error("清理登录过的浏览器的旧记录失败", "err", err)
				}
				if s.svc.Gate().Frozen() {
					// 正在切换服务器：不删东西
				} else if n, err := s.cleanupFiles(ctx); err != nil {
					s.log.Error("清理没人用的附件失败", "err", err)
				} else if n > 0 {
					s.log.Info("清理很久没有帖子用的附件", "count", n)
				}
				if s.svc.Gate().Frozen() {
					// 正在切换服务器：切完了新站会提醒
				} else if soon, over, err := s.svc.SweepVIP(ctx); err != nil {
					s.log.Error("提醒会员到期失败", "err", err)
				} else if soon+over > 0 {
					s.log.Info("提醒了快到期和到期的会员", "soon", soon, "ended", over)
				}
				s.kickAI()
				s.kickPics()
				if s.svc.Gate().Frozen() {
					// 正在切换服务器：不删东西
				} else if n, err := s.svc.CleanupPics(ctx); err != nil {
					s.log.Error("清理图片审查的旧记录失败", "err", err)
				} else if n > 0 {
					s.log.Info("清理图片审查的旧记录", "count", n)
				}
				if n, err := s.svc.CleanupNotifications(ctx); err != nil {
					s.log.Error("清理旧通知失败", "err", err)
				} else if n > 0 {
					s.log.Info("清理读过的旧通知", "count", n)
				}
				if s.svc.Gate().Frozen() {
					// 正在切换服务器：不删东西
				} else if n, err := s.svc.CleanupSiteNotes(ctx); err != nil {
					s.log.Error("清理很久以前站长发的通知失败", "err", err)
				} else if n > 0 {
					s.log.Info("清理很久以前站长发的通知", "count", n)
				}
				if s.svc.Gate().Frozen() {
					// 正在切换服务器：不删东西
				} else if _, err := s.svc.CleanupReads(ctx); err != nil {
					s.log.Error("清理很久以前读到哪的记录失败", "err", err)
				}
				if s.svc.Gate().Frozen() {
					// 正在切换服务器：不删东西
				} else if _, err := s.svc.CleanupCards(ctx); err != nil {
					s.log.Error("清理过期的应用卡片失败", "err", err)
				}
				if s.svc.Gate().Frozen() {
					// 正在切换服务器：不删东西
				} else if n, err := s.svc.CleanupDrafts(ctx); err != nil {
					s.log.Error("清理很久没动过的草稿失败", "err", err)
				} else if n > 0 {
					s.log.Info("清理很久没动过的草稿", "count", n)
				}
				for _, l := range []*limiter{s.postLimit, s.reactLimit, s.authLimit, s.reportLimit, s.uploadLimit, s.fileLimit, s.searchLimit, s.passkeyLimit, s.oauthLimit, s.previewLimit, s.similarLimit, s.mentionLimit, s.readLimit, s.draftLimit, s.exportLimit, s.codeLimit, s.picLimit, s.pushLimit, s.topupLimit, s.cardLimit, s.pwLimit, s.migrateLimit, s.smsLimit, s.apiLimit, s.appLimit, s.apiPostLimit} {
					l.cleanup(time.Hour)
				}
				s.smsLog.cleanup(time.Now())
				s.cer.cleanup()
				s.connectCodes.cleanup()
				s.connectTokens.cleanup()
				if err := s.svc.LoadRules(ctx); err != nil {
					s.log.Error("读取封掉的 IP 失败", "err", err)
				}
				if err := s.svc.LoadVeils(ctx); err != nil {
					s.log.Error("读取盖着的图片失败", "err", err)
				}
				s.proofs.cleanup(s.svc.Now())
				go s.backfillCovers(ctx)
				s.startPics(ctx)
			}
		}
	}()
}

// searchIndex 建好搜索用的索引。从老版本升级、帖子很多的站第一次启动要建一会儿，这段时间搜索照旧能用，只是慢。
// 升级时因为表太大没有当场建的索引也在这里建，排在前面：列表、帖子页要用。
func (s *Server) searchIndex(ctx context.Context) {
	began := time.Now()
	n, err := s.svc.EnsureIndexes(ctx, func(ix db.Index) {
		s.log.Info("正在后台建新版本要用的索引，帖子多的话要几分钟到几十分钟，不影响使用", "index", ix.Name, "table", ix.Table)
	})
	switch {
	case ctx.Err() != nil:
		return
	case err != nil:
		s.log.Error("建新版本要用的索引失败，有的页面会慢；下次启动时再试", "err", err)
	case n > 0:
		s.log.Info("新版本要用的索引建好了", "count", n, "took", time.Since(began).Round(time.Second).String())
	}
	var start time.Time
	ok, err := s.svc.EnsureSearchIndex(ctx, func() {
		start = time.Now()
		s.log.Info("正在后台建搜索用的索引，帖子多的话要几分钟到几十分钟，不影响使用")
	})
	switch {
	case ctx.Err() != nil:
	case err != nil:
		s.log.Error("建搜索用的索引失败，搜索照旧能用，只是慢；下次启动时再试", "err", err)
	case ok && !start.IsZero():
		s.log.Info("搜索用的索引建好了", "took", time.Since(start).Round(time.Second).String())
	}
}

func (s *Server) recomputeHot(ctx context.Context) {
	if n, err := s.svc.RecomputeHot(ctx); err != nil && ctx.Err() == nil {
		s.log.Error("重算热度失败", "err", err)
	} else if n > 0 {
		s.log.Debug("重算热度", "threads", n)
	}
}

// ---- 渲染 ----

// render 先渲染到缓冲区再写出，模板出错时不会输出半个页面。
func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, c templ.Component) {
	var buf bytes.Buffer
	// 匿名主题里的人在渲染时按需查代号（见 views/anon.go），这里把看的人和查代号的办法放进去。
	ctx := views.WithAnon(r.Context(), currentUser(r.Context()), s.svc.ThreadAliases)
	ctx = views.WithCards(ctx, s.linkCards(r))
	if err := c.Render(ctx, &buf); err != nil {
		s.serverError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

// siteName 是站名：填过就用填的，没填就按访客语言用默认名。
func (s *Server) siteName(r *http.Request) string {
	if n := s.site().Name; n != "" {
		return n
	}
	return i18n.T(r.Context(), "site.name")
}

// pagePath 是这一页的地址，换语言、换外观、登录以后回到这里。
// 提交表单出错时页面停在只收提交的地址上，直接打开是 404，这时往上找最近一个能打开的。
func (s *Server) pagePath(r *http.Request) string {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || s.mux == nil {
		return r.URL.RequestURI()
	}
	for p := r.URL.Path; len(p) > 1; p = path.Dir(p) {
		u := &url.URL{Path: p}
		if _, pat := s.mux.Handler(&http.Request{Method: http.MethodGet, URL: u, Host: r.Host}); strings.HasPrefix(pat, http.MethodGet+" ") {
			if p == r.URL.Path {
				return r.URL.RequestURI()
			}
			return u.EscapedPath()
		}
	}
	return "/"
}

// countMod 把待处理的举报、待审核的帖子各有几条填进 p。
func (s *Server) countMod(r *http.Request, p *views.Page) {
	var err error
	if p.OpenReports, err = s.svc.OpenReportCount(r.Context(), p.User); err != nil {
		s.log.Warn("统计待处理举报失败", "err", err)
	}
	if p.HeldOpen, err = s.svc.HeldCount(r.Context(), p.User); err != nil {
		s.log.Warn("统计待审核的帖子失败", "err", err)
	}
}

// page 组装每个页面都要的公共数据。
func (s *Server) page(r *http.Request, title string) views.Page {
	p := views.Page{
		Title:    title,
		SiteName: s.siteName(r),
		SiteDesc: s.site().Desc,
		Path:     s.pagePath(r),
		Version:  version.Version,
		User:     currentUser(r.Context()),
		Theme:    s.themeOf(r),
		Mode:     modeOf(r),
		Density:  densityOf(r),
	}
	p.Skin, p.Pack = s.styleOf(r)
	p.Packs = s.packs(r).Items
	site, _ := s.siteURL(r)
	p.Origin = strings.TrimRight(site, "/")
	p.Base = s.base
	p.LiveOff = s.cfg.LiveMax == 0
	p.Feeds = []views.FeedLink{views.SiteFeed(r.Context(), p.SiteName)}
	p.UpdateReady = p.IsAdmin() && s.upd.Available()
	p.Moving = movingOf(r.Context())
	s.dressUp(r, &p)
	p.Ban = s.svc.Restriction(p.User)
	if p.User != nil && !p.IsAdmin() {
		_, p.IPRead = s.svc.IPBanned(client(r.Context()).ip)
	}
	p.Unverified = s.svc.NeedsVerify(p.User)
	if p.CanMod() {
		s.countMod(r, &p)
	}
	if p.User != nil {
		var err error
		if p.HeldPending, p.HeldUnseen, err = s.svc.HeldCounts(r.Context(), p.User); err != nil {
			s.log.Warn("统计自己待审核的帖子失败", "err", err)
		}
		waiting, hidden, removed, err := s.svc.HiddenCounts(r.Context(), p.User)
		if err != nil {
			s.log.Warn("统计自己被藏起来的帖子失败", "err", err)
		}
		p.HeldPending, p.HeldUnseen, p.HiddenNew = p.HeldPending+waiting, p.HeldUnseen+removed, hidden
	}
	p.Unread = s.unread(r)
	p.DMUnread = s.dmUnread(r)
	p.CanCheckin = s.svc.CanCheckin(p.User)
	p.Points = s.svc.Points()
	p.Pics, p.PicsNav = s.picsOn(r.Context()), s.picsReady(r.Context())
	p.Shop, p.Topup = s.pluginOn(r.Context(), forum.PluginShop), s.pluginOn(r.Context(), forum.PluginTopup)
	p.VIP = s.pluginOn(r.Context(), forum.PluginVIP)
	if p.User == nil {
		mode, _ := s.svc.RegisterMode(r.Context())
		p.RegisterClosed = mode == forum.RegisterClosed
	}
	if p.User != nil && s.uploadEnabled() {
		p.UploadMax = s.uploadMax()
	}
	if p.User != nil {
		p.FileMax = s.fileMax()
	}
	return p
}

// unread 是铃铛上的数字：当前用户的未读通知数加上没看过的新勋章，没登录时是 0。
func (s *Server) unread(r *http.Request) int {
	u := currentUser(r.Context())
	if u == nil {
		return 0
	}
	n, err := s.svc.BellCount(r.Context(), u.ID)
	if err != nil {
		s.log.Warn("统计未读通知失败", "err", err)
	}
	return n
}

// dmUnread 是信封上的数字：当前用户有几个未读的私信对话，没登录时是 0。
func (s *Server) dmUnread(r *http.Request) int {
	u := currentUser(r.Context())
	if u == nil {
		return 0
	}
	n, err := s.svc.DMUnread(r.Context(), u.ID)
	if err != nil {
		s.log.Warn("统计未读私信失败", "err", err)
	}
	return n
}

// themeOf 是访客选的配色，没选过就用站点默认配色。站长自己选了颜色的话，默认就是那一套。
func (s *Server) themeOf(r *http.Request) string {
	own := s.look(r.Context()).Color != ""
	if c, err := r.Cookie("theme"); err == nil && (theme.Valid(c.Value) || c.Value == theme.Custom && own) {
		return c.Value
	}
	if own {
		return theme.Custom
	}
	return s.site().Theme
}

// modeOf 是访客选的白天、黑夜模式，没选过就跟随系统。
func modeOf(r *http.Request) string {
	if c, err := r.Cookie("mode"); err == nil && theme.ValidMode(c.Value) {
		return c.Value
	}
	return "auto"
}

// densityOf 是访客选的列表密度，没选过就是舒适。
func densityOf(r *http.Request) string {
	if c, err := r.Cookie("density"); err == nil && theme.ValidDensity(c.Value) {
		return c.Value
	}
	return "comfortable"
}

// authPage 是登录、注册、找回密码页的 Page：多带上社区数字，显示在表单左边。数不出来时不显示，不影响登录。
func (s *Server) authPage(r *http.Request, title string) views.Page {
	p := s.page(r, title)
	p.Community, _ = s.cachedStats(r.Context())
	return p
}

// sharedTTL 是大家共用的那几份数据多久重算一次（算得慢的会自动隔得更久，见 cache.go）。
const sharedTTL = time.Minute

// cachedStats 是列表页上的社区数字，不用每次打开首页都数一遍全表。
func (s *Server) cachedStats(ctx context.Context) (*forum.Stats, error) {
	return s.stats.get(ctx, struct{}{}, func(ctx context.Context) (*forum.Stats, error) {
		st, err := s.svc.Stats(ctx)
		return &st, err
	})
}

// cachedHot 是潮汐风格侧栏的"本周热议"。
func (s *Server) cachedHot(ctx context.Context) ([]*ent.Thread, error) {
	return s.hot.get(ctx, struct{}{}, s.svc.HotThreads)
}

// threadPeople 是主题里有多少人参与。几百层以内的现数，很长的（大家都在里面聊的水楼）要把每层楼看一遍，一分钟数一次。
func (s *Server) threadPeople(ctx context.Context, t *ent.Thread) (int, error) {
	if t.ReplyCount < 500 {
		return s.svc.ThreadPeople(ctx, t.ID)
	}
	return s.people.get(ctx, t.ID, func(ctx context.Context) (int, error) { return s.svc.ThreadPeople(ctx, t.ID) })
}

func (s *Server) errorPage(w http.ResponseWriter, r *http.Request, status int) {
	code := strconv.Itoa(status)
	if status != http.StatusNotFound && status != http.StatusForbidden && status != http.StatusTooManyRequests {
		code = "500"
	}
	s.errorPageWith(w, r, status, "error."+code+".title", "error."+code+".body")
}

// errorMsg 显示错误页，正文换成更具体的说明（比如"已经有人回复了，不能删除整个主题"）。
func (s *Server) errorMsg(w http.ResponseWriter, r *http.Request, status int, bodyKey string) {
	s.errorPageWith(w, r, status, "error.403.title", bodyKey)
}

func (s *Server) errorPageWith(w http.ResponseWriter, r *http.Request, status int, titleKey, bodyKey string) {
	if isAPI(r) {
		// 走到这里的是还没进接口的：论坛正在搬家、程序崩了。调用的是程序，给 JSON。
		code := map[int]string{http.StatusServiceUnavailable: "moving", http.StatusForbidden: "forbidden"}[status]
		if code == "" {
			code = "server"
		}
		s.apiFail(w, r, &apiError{status: status, code: code, key: bodyKey})
		return
	}
	if isHTMX(r) {
		w.WriteHeader(status)
		return
	}
	p := s.page(r, http.StatusText(status))
	var buf bytes.Buffer
	if err := views.ErrorPage(p, status, titleKey, bodyKey).Render(r.Context(), &buf); err != nil {
		http.Error(w, http.StatusText(status), status)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	// 从别的论坛导入的：旧地址（搜索引擎收录的、别处贴出去的）跳到新地址。
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		if kind, slugs := s.svc.ImportedFrom(r.Context()); kind != "" {
			if to := importer.Resolve(r.Context(), s.svc.DB(), kind, slugs, r.URL); to != "" {
				http.Redirect(w, r, to, http.StatusMovedPermanently)
				return
			}
		}
	}
	s.errorPage(w, r, http.StatusNotFound)
}

func (s *Server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) {
		return // 用户关掉了页面
	}
	if errors.Is(err, db.ErrFrozen) {
		// 正在切换到新服务器：看页面时顺手写一下数据库（比如每天的沉星）也会碰上，给个能看懂的说法。
		mode, _ := s.sync.mode()
		if mode == moveNone {
			mode = moveFrozen
		}
		s.movingPage(w, r, mode)
		return
	}
	s.log.Error("请求出错", "method", r.Method, "path", logPath(r), "err", err)
	s.errorPage(w, r, http.StatusInternalServerError)
}

// handleErr 把业务错误映射成合适的错误页。
func (s *Server) handleErr(w http.ResponseWriter, r *http.Request, err error) {
	var denied *forum.BoardDenied
	var gate *forum.VIPError
	switch {
	case errors.As(err, &gate): // 要在 ErrNotFound 前面：它也算 ErrNotFound
		s.vipGate(w, r, gate)
	case errors.Is(err, forum.ErrUserGone):
		// 注销了的账号：个人主页和它下面的页面都说"已注销"（410），不当成从来没有过这个人。
		s.errorPageWith(w, r, http.StatusGone, "user.gone_title", "user.gone_body")
	case errors.Is(err, forum.ErrLogin):
		s.needLogin(w, r)
	case errors.Is(err, forum.ErrNotFound), ent.IsNotFound(err):
		s.notFound(w, r)
	case errors.As(err, &denied):
		s.errorMsg(w, r, http.StatusForbidden, views.DeniedText(r.Context(), denied))
	case errors.Is(err, forum.ErrForbidden):
		s.errorPage(w, r, http.StatusForbidden)
	case errors.Is(err, forum.ErrMuted):
		s.errorMsg(w, r, http.StatusForbidden, "err.muted")
	case errors.Is(err, forum.ErrUnverified):
		s.errorMsg(w, r, http.StatusForbidden, "err.unverified")
	default:
		s.serverError(w, r, err)
	}
}

// needLogin 让游客先登录再回来看（登录可见的版块），登录页上说一声为什么。
func (s *Server) needLogin(w http.ResponseWriter, r *http.Request) {
	redirect(w, r, "/login?why=board&next="+url.QueryEscape(r.URL.RequestURI()))
}

// ---- 小工具 ----

func isHTMX(r *http.Request) bool { return r.Header.Get("HX-Request") == "true" }

// redirect 对普通请求返回 303，对 HTMX 请求用 HX-Redirect 让浏览器整页跳转。
func redirect(w http.ResponseWriter, r *http.Request, to string) {
	if isHTMX(r) {
		w.Header().Set("HX-Redirect", to)
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// safeNext 只允许站内相对路径，防止登录后被跳转到别的网站。
func safeNext(next string) string {
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, "/\\") {
		return "/"
	}
	if u, err := url.Parse(next); err != nil || u.Host != "" || u.Scheme != "" {
		return "/"
	}
	return next
}

func atoi(s string, def int) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

func pathID(r *http.Request) (int, bool) {
	id, err := strconv.Atoi(r.PathValue("id"))
	return id, err == nil && id > 0
}
