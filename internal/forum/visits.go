package forum

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"math"
	"math/bits"
	"slices"
	"strconv"
	"sync"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/daystat"
)

// ---- 每天有多少人来看 ----
//
// 数在内存里，每分钟往数据库写一次，一天一行，只有数字。
//
// 要数"不同的人"就得认出来过的，又不想把 IP 存下来，所以用 HyperLogLog：每个人的 IP 和浏览器标识加上当天的
// 随机盐算一个哈希，只拿它去改 4096 个格子里的一个最大值，哈希本身不留。从格子里能估出有多少个不同的人
// （差一两个百分点，几百人以内基本不差），反过来推不出有谁。盐和格子过完那天就删。

const sketchBits = 12 // 4096 个格子

// sketch 是数"不同的人"用的格子。
type sketch [1 << sketchBits]uint8

func (k *sketch) add(h uint64) {
	i := h >> (64 - sketchBits)
	n := uint8(bits.LeadingZeros64(h<<sketchBits|1<<(sketchBits-1))) + 1
	k[i] = max(k[i], n)
}

// count 是估出来的人数。人少的时候按空着的格子算，更准。
func (k *sketch) count() int {
	const m = float64(len(sketch{}))
	sum, empty := 0.0, 0
	for _, n := range k {
		sum += 1 / float64(uint64(1)<<n)
		if n == 0 {
			empty++
		}
	}
	e := 0.7213 / (1 + 1.079/m) * m * m / sum
	if e <= 2.5*m && empty > 0 {
		e = m * math.Log(m/float64(empty))
	}
	return int(math.Round(e))
}

// visitDay 是正在数的一天。
type visitDay struct {
	day          string
	salt         [16]byte
	views        int
	all, members sketch
	base         DayCount // 数据库里已经有、这份草稿里没有的（那一天的草稿已经删了，又回到那一天）
	loaded       bool     // 看过数据库里有没有这一天了
	dirty        bool
}

// newSalt 填一份新的盐。测试里换成固定的。
var newSalt = func(b []byte) { _, _ = rand.Read(b) } // 不会失败

func newVisitDay(day string) *visitDay {
	d := &visitDay{day: day}
	newSalt(d.salt[:])
	return d
}

func (d *visitDay) hash(kind, who string) uint64 {
	h := sha256.New()
	h.Write(d.salt[:])
	h.Write([]byte(kind))
	h.Write([]byte(who))
	return binary.BigEndian.Uint64(h.Sum(nil))
}

func (d *visitDay) count() DayCount {
	return DayCount{
		Day: d.day, Views: d.base.Views + d.views,
		Visitors: d.base.Visitors + d.all.count(), Members: d.base.Members + d.members.count(),
	}
}

const stateSize = 16 + 2*(1<<sketchBits)

func (d *visitDay) state() []byte {
	return slices.Concat(d.salt[:], d.all[:], d.members[:])
}

// restore 接着以前的草稿数。
func (d *visitDay) restore(row *ent.DayStat) bool {
	if len(row.State) != stateSize {
		return false
	}
	b := row.State
	copy(d.salt[:], b)
	copy(d.all[:], b[16:])
	copy(d.members[:], b[16+len(d.all):])
	d.views, d.loaded = row.Views, true
	return true
}

// DayCount 是一天的访问数字。
type DayCount struct {
	Day                      string // 2006-01-02
	Views, Visitors, Members int
}

type visits struct {
	mu   sync.Mutex
	now  *visitDay
	old  []*visitDay // 过完了、还没存好的
	save sync.Mutex  // 同时只有一个在存
}

// turn 在换了一天以后把前一天的放到一边等着收尾：最后存一次，草稿删掉。
func (v *visits) turn(today string) {
	if v.now == nil || v.now.day == today {
		return
	}
	if v.now.views > 0 {
		v.now.dirty = true
		v.old = append(v.old, v.now)
	}
	v.now = nil
}

// LoadVisits 在启动时接上今天已经数到的。过完了的那几天剩下的草稿一起删掉。
func (s *Service) LoadVisits(ctx context.Context) error {
	today := s.Today()
	row, err := s.db.DayStat.Query().Where(daystat.Day(today)).Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return err
	}
	d := newVisitDay(today)
	if row != nil {
		d.restore(row)
	}
	s.visits.mu.Lock()
	s.visits.now = d
	s.visits.mu.Unlock()
	if s.gate.Frozen() {
		return nil
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		return tx.DayStat.Update().Where(daystat.DayNEQ(today), daystat.StateNotNil()).ClearState().Exec(ctx)
	})
}

// Visit 记一次打开页面。who 是认访客用的（IP 加浏览器标识），登录了的按账号认，换了网络也算一个人。
func (s *Service) Visit(userID int, who string) {
	today := s.Today()
	v := &s.visits
	v.mu.Lock()
	defer v.mu.Unlock()
	v.turn(today)
	if v.now == nil {
		v.now = newVisitDay(today)
	}
	d := v.now
	d.views++
	d.dirty = true
	if userID > 0 {
		id := strconv.Itoa(userID)
		d.all.add(d.hash("u", id))
		d.members.add(d.hash("u", id))
		return
	}
	d.all.add(d.hash("g", who))
}

// SaveVisits 把数到的写进数据库。没有新的就什么都不做；正在切换服务器时先留着。
func (s *Service) SaveVisits(ctx context.Context) error {
	if s.gate.Frozen() {
		return nil
	}
	v := &s.visits
	v.save.Lock()
	defer v.save.Unlock()
	for {
		v.mu.Lock()
		v.turn(s.Today()) // 过了零点还没人来，昨天的也要收尾
		d, done := v.now, false
		if len(v.old) > 0 {
			d, done = v.old[0], true
		}
		if d == nil || !d.dirty {
			v.mu.Unlock()
			return nil
		}
		loaded := d.loaded
		v.mu.Unlock()

		if !loaded {
			row, err := s.db.DayStat.Query().Where(daystat.Day(d.day)).Only(ctx)
			if err != nil && !ent.IsNotFound(err) {
				return err
			}
			v.mu.Lock()
			if row != nil {
				d.base = DayCount{Views: row.Views, Visitors: row.Visitors, Members: row.Members}
			}
			d.loaded = true
			v.mu.Unlock()
		}

		v.mu.Lock()
		n, state := d.count(), d.state()
		d.dirty = false
		v.mu.Unlock()
		if err := s.saveDay(ctx, n, state, done); err != nil {
			v.mu.Lock()
			d.dirty = true
			v.mu.Unlock()
			return err
		}
		if !done {
			return nil
		}
		v.mu.Lock()
		v.old = v.old[1:]
		v.mu.Unlock()
	}
}

// saveDay 写一天的数字。done 表示那天过完了，草稿不要了。
func (s *Service) saveDay(ctx context.Context, n DayCount, state []byte, done bool) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		up := tx.DayStat.Update().Where(daystat.Day(n.Day)).SetViews(n.Views).SetVisitors(n.Visitors).SetMembers(n.Members)
		if done {
			up.ClearState()
		} else {
			up.SetState(state)
		}
		changed, err := up.Save(ctx)
		if err != nil || changed > 0 {
			return err
		}
		add := tx.DayStat.Create().SetDay(n.Day).SetViews(n.Views).SetVisitors(n.Visitors).SetMembers(n.Members)
		if !done {
			add.SetState(state)
		}
		return add.Exec(ctx)
	})
}

// VisitsToday 是今天到现在的访问数字。
func (s *Service) VisitsToday() DayCount {
	s.visits.mu.Lock()
	defer s.visits.mu.Unlock()
	if d := s.visits.now; d != nil && d.day == s.Today() {
		return d.count()
	}
	return DayCount{Day: s.Today()}
}

// visitDays 是 from 到 to（都算）每天的访问数字，没有记过的那几天不在里面。今天的用内存里的。
func (s *Service) visitDays(ctx context.Context, from, to string) (map[string]DayCount, error) {
	rows, err := s.db.DayStat.Query().Where(daystat.DayGTE(from), daystat.DayLTE(to)).
		Select(daystat.FieldID, daystat.FieldDay, daystat.FieldViews, daystat.FieldVisitors, daystat.FieldMembers).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]DayCount, len(rows)+1)
	for _, r := range rows {
		out[r.Day] = DayCount{Day: r.Day, Views: r.Views, Visitors: r.Visitors, Members: r.Members}
	}
	if n := s.VisitsToday(); n.Day >= from && n.Day <= to && n.Views > out[n.Day].Views {
		out[n.Day] = n
	}
	return out, nil
}

// visitsSince 是从哪一天开始记访问的，一天都没有时返回空的。
func (s *Service) visitsSince(ctx context.Context) (string, error) {
	first, err := s.db.DayStat.Query().Order(ent.Asc(daystat.FieldDay)).Select(daystat.FieldID, daystat.FieldDay).First(ctx)
	switch {
	case ent.IsNotFound(err):
		if n := s.VisitsToday(); n.Views > 0 {
			return n.Day, nil
		}
		return "", nil
	case err != nil:
		return "", err
	}
	return first.Day, nil
}
