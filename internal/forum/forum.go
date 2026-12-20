// Package forum 是论坛的业务逻辑：用户、会话、版块、主题、楼层、表情回应、热度。
// HTTP 层只负责解析请求和渲染页面，规则都放在这里，方便测试，也方便以后加 API。
package forum

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
)

var (
	ErrNotFound  = errors.New("forum: not found")
	ErrForbidden = errors.New("forum: forbidden")
	ErrLocked    = errors.New("forum: thread locked")
)

// FormError 是表单校验错误：字段名 → 文案键（见 i18n）。
type FormError map[string]string

func (e FormError) Error() string {
	keys := make([]string, 0, len(e))
	for k, v := range e {
		keys = append(keys, k+"="+v)
	}
	sort.Strings(keys)
	return "forum: invalid form: " + strings.Join(keys, ", ")
}

// Service 是业务逻辑的入口。
type Service struct {
	db      *ent.Client
	dialect string
	// Now 返回当前时间。测试和生成演示数据时可以替换它。
	Now func() time.Time
	// VerifyEmail 表示新注册的人要先验证邮箱才能发帖。站点配好了邮件才打开（网页层启动时、后台改邮件设置时设），
	// 关掉以后还没验证的人也不再受限制：收不到信的站不能把人卡住。
	VerifyEmail atomic.Bool
	// AIOn 表示后台接了 AI，新人发的帖子要排队让它看（见 aicheck.go）。网页层启动时、后台改设置时设。
	AIOn atomic.Bool
	// Loc 是站点时区，签到和"每天的经验上限"按它换日。为空时用服务器的时区。
	Loc  *time.Location
	zone atomic.Pointer[time.Location] // 后台换过的时区，比 Loc 优先
	// Rand 返回 [0, n) 里的一个随机数（掷骰子、抽楼层用）。为空时用 crypto/rand；测试可以换成固定的。
	Rand func(n int) int
	// Events 收实时事件（新回复、有新通知），网页层用它推给打开着页面的人。在事务提交以后调用，不能阻塞。
	Events func(Event)

	evMu    sync.Mutex
	evQueue map[*ent.Tx][]Event // 还没提交的事务里排着的事件

	settings settingCache
	words    wordCache  // 编译好的敏感词表
	smsMu    sync.Mutex // 记今天发了几条短信时一次一个

	points   atomic.Pointer[Points]   // 经验和星砂给多少，没读过时是默认的
	ipRules  atomic.Pointer[[]ipRule] // 封掉的 IP
	ipMu     sync.Mutex
	pointsMu sync.Mutex // 存经验和星砂的数值、定时重读一次一个，不会用旧的盖掉刚存的
	hookMu   sync.Mutex // 群通知存在一起，改一个要整份读出来再存回去，一次一个
	rulesMu  sync.Mutex // 注册规则和发帖限制存在一起，也是整份读出来再存回去
	packMu   sync.Mutex // 风格包的名单，一样

	visits visits      // 今天有多少人来看（见 visits.go）
	views  threadViews // 主题被看过多少次（见 views.go）
	reads  threadReads // 各人把主题读到了第几层（见 reads.go）

	gate *db.Gate // 写入闸门，同步转移切换时冻结

	searchIndexed atomic.Bool   // 搜索用的索引建好了（见 search_index.go）
	searching     chan struct{} // 正在搜索的，满了就排队（见 searchTurn）
	writing       chan struct{} // SQLite 上正在写的，只有一个位子（见 tx）；PostgreSQL 能一起写，是 nil
}

// New 创建 Service。dialect 是 "sqlite" 或 "postgres"。
func New(client *ent.Client, dialect string) *Service {
	s := &Service{
		db: client, dialect: dialect, gate: db.WriteGate(client),
		searching: make(chan struct{}, 8), // PostgreSQL 一共 20 条连接
		Now:       func() time.Time { return time.Now().UTC() },
	}
	if dialect == "sqlite" {
		s.searching = make(chan struct{}, 2) // SQLite 一共 4 条
		s.writing = make(chan struct{}, 1)
	}
	return s
}

// Gate 返回写入闸门（同步转移切换时冻结写入）。不是 db.Open 打开的客户端返回 nil，nil 的方法也能调用。
func (s *Service) Gate() *db.Gate { return s.gate }

// DB 返回底层的 Ent 客户端（给管理页、命令行工具用）。
func (s *Service) DB() *ent.Client { return s.db }

// Dialect 返回数据库类型。
func (s *Service) Dialect() string { return s.dialect }

// EventKind 是实时事件的种类。
type EventKind int

const (
	EventReply  EventKind = iota + 1 // 有人回帖：ThreadID、Floor、ActorID
	EventNotify                      // 有人收到了新通知（或者通知更新成了未读）：Users
	EventCover                       // 主题有了（或者换了）视频、图片，要去做列表里的封面：ThreadID
	EventBadge                       // 有人拿到了新勋章（铃铛上的数字变了）：Users
	EventCheck                       // 有新的帖子排着队等 AI 看（见 aicheck.go）
	EventThread                      // 有新主题：ThreadID、ActorID
	EventUser                        // 有人注册：Users
	EventReport                      // 有新举报（人举报的，或者系统自动举报的）：ID 是举报的编号
	EventHeld                        // 有帖子等审核：ID 是待审核的编号
	EventDM                          // 有人收到或发出了新私信，或者在别处读了、删了对话（对话页要刷新、信封上的数字可能变了）：Users、ActorID（发私信的人）
)

// Event 是推给网页层的实时事件。
type Event struct {
	Kind     EventKind
	ThreadID int
	Floor    int
	ActorID  int
	ID       int
	Users    []int
}

// emit 在事务提交成功以后发出事件：没提交的数据不能先让别人看到，回滚了也不该发。
// 同一个事务里的事件先排队，每个事务只挂一个提交钩子，提交以后按发出的顺序一条条送出
// （ent 的多个提交钩子是倒着执行的，各挂各的顺序会反）。
func (s *Service) emit(tx *ent.Tx, e Event) {
	if s.Events == nil {
		return
	}
	s.evMu.Lock()
	if s.evQueue == nil {
		s.evQueue = map[*ent.Tx][]Event{}
	}
	q, queued := s.evQueue[tx]
	s.evQueue[tx] = append(q, e)
	s.evMu.Unlock()
	if queued {
		return
	}
	take := func() []Event {
		s.evMu.Lock()
		defer s.evMu.Unlock()
		q := s.evQueue[tx]
		delete(s.evQueue, tx)
		return q
	}
	tx.OnCommit(func(next ent.Committer) ent.Committer {
		return ent.CommitFunc(func(ctx context.Context, tx *ent.Tx) error {
			err := next.Commit(ctx, tx)
			for _, e := range take() {
				if err == nil {
					s.Events(e)
				}
			}
			return err
		})
	})
	tx.OnRollback(func(next ent.Rollbacker) ent.Rollbacker {
		return ent.RollbackFunc(func(ctx context.Context, tx *ent.Tx) error {
			take()
			return next.Rollback(ctx, tx)
		})
	})
}

// writeWait 是 SQLite 上最多排多久的队去写。正常几十毫秒一个，等到这么久一定是哪里卡住了，报错比一直等着好。
var writeWait = 30 * time.Second

// tx 在事务里执行 fn。所有写操作都应该走这里，这样变更日志和数据变更才能一起提交或回滚。
// fn 里不能再开一个事务（TestNoNestedTx 看着），要用传进来的 tx。
//
// SQLite 同时只能有一个人写。大家先在这里排队，轮到了再拿数据库连接：一共就 4 条连接，
// 不排队的话会被等着写的人占满，很多人同时发帖时看帖的也要跟着等。
func (s *Service) tx(ctx context.Context, fn func(tx *ent.Tx) error) (err error) {
	if s.writing != nil {
		late := time.NewTimer(writeWait)
		defer late.Stop()
		select {
		case s.writing <- struct{}{}:
			defer func() { <-s.writing }()
		case <-ctx.Done():
			return ctx.Err()
		case <-late.C:
			return errors.New("等了太久，前面写数据库的一直没写完")
		}
	}
	tx, err := s.db.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if v := recover(); v != nil {
			_ = tx.Rollback()
			panic(v)
		}
	}()
	if err := fn(tx); err != nil {
		if rerr := tx.Rollback(); rerr != nil {
			return fmt.Errorf("%w (rollback: %v)", err, rerr)
		}
		return err
	}
	return tx.Commit()
}

// HotGravity 是热度公式里的重力系数，越大旧帖沉得越快。
const HotGravity = 1.2

// HotScore 计算热度：(回复数 + 0.5 × 表情回应数 + 1) / (发帖后的小时数 + 2) ^ 1.2。
// 参考 Hacker News 的公式。社区论坛人少、节奏慢，重力系数用 1.2，热闹的帖子能在前面多待一会儿。
func HotScore(replies, reactions int, created, now time.Time) float64 {
	points := float64(replies) + 0.5*float64(reactions) + 1
	hours := now.Sub(created).Hours()
	if hours < 0 {
		hours = 0
	}
	return points / math.Pow(hours+2, HotGravity)
}

// normalizeBody 统一换行、去掉首尾空白。第一段开头的全角空格留着：那是缩进，后面几段都有，只有第一段没有就不齐了。
func normalizeBody(s string) string {
	s = strings.TrimRightFunc(strings.ReplaceAll(s, "\r\n", "\n"), unicode.IsSpace)
	for {
		line, rest, more := strings.Cut(s, "\n")
		if !more || strings.TrimSpace(line) != "" {
			break
		}
		s = rest
	}
	return strings.TrimLeftFunc(s, func(r rune) bool { return unicode.IsSpace(r) && r != '　' })
}

const (
	maxBodyRunes = 20000
	minTitle     = 2
	maxTitle     = 120
)

func checkBody(fe FormError, field, body string) {
	switch n := utf8.RuneCountInString(body); {
	case n == 0:
		fe[field] = "err.body_empty"
	case n > maxBodyRunes:
		fe[field] = "err.body_long"
	}
}

// truncate 按字节截断字符串，不会切断 UTF-8 字符。
func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max]
}
