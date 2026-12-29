package views

import (
	"context"
	"math"
	"strings"
	"time"

	"sunkenstar/internal/backup"
	"sunkenstar/internal/dbmove"
	"sunkenstar/internal/i18n"
)

// DBMove 是后台"数据库"里的换数据库：填新数据库的表单，或者换到哪一步了。
type DBMove struct {
	dbmove.Status
	Now       DatabaseData
	OldSize   int64 // 旧数据库占多少硬盘，看不到的是 0
	Container bool

	PG        SetupPG
	Errors    map[string]string
	Fail, Raw string // 没开始的原因（i18n 键）和数据库的原话
	Stuck     bool   // 停下了，可是新数据库里那份没清掉

	// 设置不能由程序改的站（写在环境变量里），要站长照着改：写在哪、改成什么、怎么重启。
	Conf, DSN, Restart string
}

// Going 表示正在换或者刚换好：这一页只显示换到哪了，不显示表单。
func (m DBMove) Going() bool { return m.Phase != dbmove.None && m.Phase != dbmove.Failed }

// poll 是多久来问一次进度，不用问的是空的。
func (m DBMove) poll() string {
	switch {
	case m.Phase == dbmove.Done:
		return ""
	case m.Ready, m.Phase == dbmove.Wait:
		return "every 10s"
	}
	return "every 2s"
}

// at 是三步里的第几步。
func (m DBMove) at() int {
	switch {
	case m.Phase == dbmove.Copying:
		return 0
	case m.Phase == dbmove.Follow && !m.Ready:
		return 1
	}
	return 2
}

// dbmStep 是三步里的一步。
type dbmStep struct{ Class, Title, Text string }

func (m DBMove) steps(ctx context.Context) []dbmStep {
	at := -1
	if m.Going() {
		at = m.at()
	}
	var out []dbmStep
	for i, k := range []string{"copy", "follow", "switch"} {
		s := dbmStep{Title: i18n.T(ctx, "dbm.way_"+k), Text: i18n.T(ctx, "dbm.way_"+k+"_text")}
		if k == "switch" && !m.Own {
			s.Text = i18n.T(ctx, "dbm.way_switch_self")
		}
		switch {
		case i < at:
			s.Class, s.Text = "ok", i18n.T(ctx, "dbm.way_"+k+"_done")
		case i == at || at < 0 && i == 0:
			s.Class = "on"
		}
		out = append(out, s)
	}
	return out
}

// lead 是最上面那句话：图标、颜色、标题和说明。
func (m DBMove) lead(ctx context.Context) (icon, tone, title, text string) {
	t := func(k string, a ...any) string { return i18n.T(ctx, "dbm."+k, a...) }
	switch {
	case m.Phase == dbmove.Copying:
		return "busy", "blue", t("copying"), t("copying_text")
	case m.Trouble != "":
		return "warn", "warn", t("trouble"), t("trouble_text", m.Trouble)
	case m.Ready:
		return "ok", "ok", t("ready"), t("ready_text")
	case m.Phase == dbmove.Follow && m.Step == "check":
		return "busy", "blue", t("checking"), t("checking_text")
	case m.Phase == dbmove.Follow && m.Behind > 0:
		return "busy", "blue", t("following"), t("behind", fmtExact(int(m.Behind)))
	case m.Phase == dbmove.Follow:
		return "busy", "blue", t("following"), t("following_text")
	case m.Phase == dbmove.Wait:
		return "warn", "warn", t("wait"), t("wait_text")
	case m.Phase == dbmove.Restart && m.Manual:
		return "warn", "warn", t("manual"), t("manual_text")
	case m.Phase == dbmove.Done:
		return "ok", "ok", t("done"), t("done_text", dbmWhen(ctx, m.Finished, time.Now()), roughly(ctx, m.Finished.Sub(m.Frozen)))
	}
	k := "switching_" + m.Step
	if m.Step != "verify" && m.Step != "restart" {
		k = "switching_pull"
	}
	return "busy", "blue", t("switching"), t(k)
}

// percent 是复制了百分之几。核对的时候一条条读回来，看不出还要多久，算满了。
func (m DBMove) percent() int { return int(math.Floor(m.Done * 100)) }

// what 是进度条上面左边的字：正在复制帖子时写帖子数，别的表站长不认识，只写百分之几。
func (m DBMove) what(ctx context.Context) string {
	switch {
	case m.Step == "check":
		return i18n.T(ctx, "dbm.prog_check")
	case m.Step == "index":
		return i18n.T(ctx, "dbm.prog_index")
	case m.Table == "posts":
		return i18n.T(ctx, "dbm.prog_posts", floors(ctx, int(m.Rows)), floors(ctx, int(m.Of)))
	case m.Done == 0:
		return i18n.T(ctx, "dbm.prog_start")
	}
	return i18n.T(ctx, "dbm.prog", m.percent())
}

// left 是进度条上面右边的字，还说不准的是空的。
func (m DBMove) left(ctx context.Context) string {
	if m.Left == 0 || m.Step != "read" {
		return ""
	}
	return i18n.T(ctx, "dbm.left", roughly(ctx, m.Left))
}

// pause 是换过去时大约停多久：核对一遍的时间，加上重启的几秒。
func (m DBMove) pause(ctx context.Context) string { return roughly(ctx, m.Took+5*time.Second) }

// size 是两边对照里的一行小字：1.1 GB · 128 万条帖子。
func (m DBMove) size(ctx context.Context, size int64) string {
	return i18n.T(ctx, "dbm.size", backup.Size(size), floors(ctx, m.Now.Posts))
}

func dbName(d dbmove.DB) string {
	if d.Driver == "sqlite" {
		return "SQLite"
	}
	return "PostgreSQL"
}

// place 是数据库在哪台：PostgreSQL · 10.0.0.2。
func (m DBMove) place() string { return dbName(m.To) + " · " + m.To.Host() }

// lines 是要改成的两行，照那个文件的写法。
func (m DBMove) lines() string {
	eq, dsn := "=", m.DSN
	if m.compose() {
		eq, dsn = ": ", strings.ReplaceAll(dsn, "$", "$$") // Compose 把 $ 当变量
	}
	return "SUNKENSTAR_DB_DRIVER" + eq + m.To.Driver + "\nSUNKENSTAR_DB_DSN" + eq + dsn
}

func (m DBMove) compose() bool { return strings.HasSuffix(m.Conf, ".yml") }

// confText 是设置要去哪里改。key 是 ask（点以前先说清楚）或者 conf（等着改）。
func (m DBMove) confText(ctx context.Context, key string) string {
	if m.Conf == "" {
		return i18n.T(ctx, "dbm."+key+"_env")
	}
	return i18n.T(ctx, "dbm."+key, m.Conf)
}

// roughly 是大概多久：20 秒、4 分钟、3 个小时。往多里说，免得等的人觉得骗他。
func roughly(ctx context.Context, d time.Duration) string {
	s := int(math.Ceil(d.Seconds()/5)) * 5
	switch {
	case s < 90:
		return i18n.T(ctx, "dbm.secs", max(s, 5))
	case s < 90*60:
		return i18n.T(ctx, "dbm.mins", (s+59)/60)
	}
	return i18n.T(ctx, "dbm.hours", (s+3599)/3600)
}

// dbmWhen 是什么时候换好的："今天 04:12"，不是今天的写哪一天。
func dbmWhen(ctx context.Context, at, now time.Time) string {
	if z := vipLook(ctx).Zone; z != nil {
		at, now = at.In(z), now.In(z)
	}
	if at.Format(time.DateOnly) == now.Format(time.DateOnly) {
		return i18n.T(ctx, "hours.today", at.Format("15:04"))
	}
	return NiceDate(ctx, at) + " " + at.Format("15:04")
}
