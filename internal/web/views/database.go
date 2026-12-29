package views

import (
	"context"
	"math"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/backup"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/version"
)

// DatabaseData 是后台的"数据库"。
type DatabaseData struct {
	Postgres bool
	Version  string // PostgreSQL 的大版本
	Same     bool   // PostgreSQL 和论坛在同一台机器上
	Size     int64  // 占多少硬盘，字节
	Posts    int    // 帖子数，主题和回帖加起来
	Recent   int    // 最近 30 天新发的
	Age      time.Duration
	Busy     int // 最近一天有几个小时忙不过来
	Move     MoveWay
}

// MoveWay 是换数据库的命令和设置写在哪，按这个站怎么装的来。
type MoveWay struct {
	Cmds  []string // 停下论坛、搬数据；MoveTarget 的地方换成新数据库的地址
	Start string   // 再启动论坛，不知道怎么启动的是空的
	Conf  string   // 数据库的设置写在哪个文件，空的是环境变量或者启动参数里
}

// RunWay 是在这台服务器上停下论坛、跑一条 sunkenstar 命令、再启动，各怎么写，按这个站怎么装的来。
type RunWay struct {
	Stop          string // 不知道怎么停的是空的
	Before, After string // 命令前面、命令名和参数后面要加的
	Start         string // 不知道怎么启动的是空的
}

// Lines 是停下论坛和跑那条命令，一行一条：cmd 是命令名和它对着的东西，flags 是后面的参数。
func (w RunWay) Lines(cmd, flags string) []string {
	line := w.Before + " " + cmd + w.After + flags
	if w.Stop == "" {
		return []string{line}
	}
	return []string{w.Stop, line}
}

// MoveTarget 在 MoveWay.Cmds 里占着新数据库地址的位置。
const MoveTarget = "{db}"

// 分界线：前两个照压测定的（见 docs/design.md 第 8 节）。SQLite 一千万层楼试过，看帖发帖照样快，慢的是搜索，
// 一百万层以上开始觉得出来；PostgreSQL 和论坛放一台 4 核 16G 的机器，三千万层楼试过还很宽裕，按五千万算到头。
const (
	sqlitePosts = 1_000_000
	onePosts    = 50_000_000
	// 机器忙不过来时，至少这么多层楼才怪数据库：小站忙的多半是别的程序。
	busyPosts = 5_000_000
	busyHours = 3
)

// Need 是该换成什么：pg（换成 PostgreSQL）、apart（单独放一台），不用换是空的。
func (d DatabaseData) Need() string {
	switch {
	case !d.Postgres && d.Posts >= sqlitePosts:
		return "pg"
	case d.Same && (d.Posts >= onePosts || d.crowded()):
		return "apart"
	}
	return ""
}

func (d DatabaseData) crowded() bool { return d.Posts >= busyPosts && d.Busy >= busyHours }

// next 是以后换的话换成什么，已经单独放着了是空的。
func (d DatabaseData) next() string {
	switch {
	case !d.Postgres:
		return "pg"
	case d.Same:
		return "apart"
	}
	return ""
}

// name 是现在用的哪种：SQLite、PostgreSQL 17。
func (d DatabaseData) name() string {
	if !d.Postgres {
		return "SQLite"
	}
	return strings.TrimSpace("PostgreSQL " + d.Version)
}

// Short 是概况上的一行：SQLite · 186.0 MB。
func (d DatabaseData) Short(ctx context.Context) string {
	return d.name() + " · " + backup.Size(d.Size)
}

// says 是最上面那句话下面的说明。
func (d DatabaseData) says(ctx context.Context) string {
	switch need := d.Need(); {
	case need == "pg":
		return i18n.T(ctx, "dbs.why_pg")
	case need == "apart" && d.crowded():
		return i18n.T(ctx, "dbs.why_busy", d.Busy)
	case need == "apart":
		return i18n.T(ctx, "dbs.why_big")
	case d.next() == "":
		return i18n.T(ctx, "dbs.why_apart")
	}
	limit, goal := sqlitePosts, i18n.T(ctx, "dbs.goal_pg")
	if d.Postgres {
		limit, goal = onePosts, i18n.T(ctx, "dbs.goal_apart")
	}
	months := d.monthsTo(limit)
	switch {
	case months < 0 || months > 20*12:
		return i18n.T(ctx, "dbs.left_long", goal)
	case months < 2:
		return i18n.T(ctx, "dbs.left_soon", goal)
	case months < 24:
		return i18n.T(ctx, "dbs.left_months", months, goal)
	}
	return i18n.T(ctx, "dbs.left_years", int(math.Round(float64(months)/12)), goal)
}

// monthsTo 是照最近一个月的速度，还要几个月到 limit 层楼；开站不到一周、最近没人发帖的算不出来，是 -1。
func (d DatabaseData) monthsTo(limit int) int {
	const day = 24 * time.Hour
	if d.Recent == 0 || d.Age < 7*day {
		return -1
	}
	days := min(d.Age.Hours()/24, forum.GrowthDays)
	m := float64(limit-d.Posts) / (float64(d.Recent) / days) / 30
	return int(min(m, 1e6))
}

// dbZone 是刻度上的一段。
type dbZone struct {
	Name, Text string
	Class      string // z1、z2、z3，长短写在样式里
	Fill       bool   // 涂上颜色：现在这样能撑到的，或者该换成的
	Now        bool   // 名字也标出来
}

func (d DatabaseData) zones(ctx context.Context) []dbZone {
	t := func(k string) string { return i18n.T(ctx, "dbs.zone_"+k) }
	out := []dbZone{
		{Name: t("sqlite"), Text: t("sqlite_text"), Class: "z1"},
		{Name: t("pg"), Text: t("pg_text"), Class: "z2"},
		{Name: t("apart"), Text: t("apart_text"), Class: "z3"},
	}
	at := 0
	if d.Postgres {
		out[1].Name = "PostgreSQL" // 已经是了，不用再说"换成"
		at = 1
		if !d.Same {
			at = 2
		}
	}
	if d.Need() != "" {
		out[at+1].Fill, out[at+1].Now = true, true
		return out
	}
	for i := range at + 1 {
		out[i].Fill = true
	}
	out[at].Now = true
	return out
}

// spot 是现在在刻度上的位置。一千层楼在最左边，十亿层在最右边，每多十倍往右一样远；
// 页面不许写行内样式，位置用两个类拼出来：十位、个位。
func (d DatabaseData) spot() string {
	x := 0
	if d.Posts > 1000 {
		x = min(int(math.Round((math.Log10(float64(d.Posts))-3)/6*100)), 100)
	}
	return "dt-" + itoa(x/10) + " du-" + itoa(x%10)
}

// floors 写多少层楼：145 层、128 万层、1.2 亿层；英文 145、12.8K、1.3M。
func floors(ctx context.Context, n int) string {
	short := func(unit int) string {
		return strings.TrimSuffix(strconv.FormatFloat(math.Floor(float64(n)/float64(unit)*10)/10, 'f', 1, 64), ".0")
	}
	unit, more := int(1e3), int(1e6)
	if i18n.Chinese(ctx) {
		unit, more = 1e4, 1e8
	}
	switch {
	case n >= more:
		return i18n.T(ctx, "dbs.floors_more", short(more))
	case n >= 1e4:
		return i18n.T(ctx, "dbs.floors_unit", short(unit))
	}
	return i18n.T(ctx, "dbs.floors", n)
}

// moveTime 是搬一次大约停多久。实测每 GB 一分钟（1.2 GB 的库，两种搬法都是），多数服务器的硬盘没那么快，按两分钟算。
func (d DatabaseData) moveTime(ctx context.Context) string {
	m := int(math.Ceil(float64(d.Size) / (1 << 30) * 2))
	switch {
	case m <= 2:
		return i18n.T(ctx, "dbs.move_short")
	case m < 90:
		return i18n.T(ctx, "dbs.move_minutes", m)
	}
	return i18n.T(ctx, "dbs.move_hours", int(math.Round(float64(m)/60)))
}

// cmds 是搬数据的命令，一行一条。
func (d DatabaseData) cmds(ctx context.Context) string {
	return strings.ReplaceAll(strings.Join(d.Move.Cmds, "\n"), MoveTarget, i18n.T(ctx, "dbs.dsn"))
}

func (d DatabaseData) confText(ctx context.Context) string {
	if d.Move.Conf == "" {
		return i18n.T(ctx, "dbs.step_conf_env")
	}
	return i18n.T(ctx, "dbs.step_conf", d.Move.Conf)
}

// BigSiteDoc 是"站大了怎么办"那篇教程的地址。
func BigSiteDoc(ctx context.Context) string {
	if i18n.Chinese(ctx) {
		return version.Repo + "#站大了怎么办"
	}
	return version.Repo + "/blob/main/README.en.md#large-forums"
}
