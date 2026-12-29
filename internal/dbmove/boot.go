package dbmove

import (
	"log/slog"
	"time"

	"sunkenstar/internal/config"
	"sunkenstar/internal/say"
)

// maxTries 是用新数据库启动几次还没成就换回来（启动到一半就崩掉的，来不及自己换回来）。
const maxTries = 3

// Boot 是这次启动和换数据库的关系。刚换过去的第一次启动，成了要调用 Confirm，没成要调用 Rollback。
type Boot struct {
	cfg *config.Config
	log *slog.Logger
	st  *state // 只有"换过去以后的第一次启动"才不是 nil
}

// Begin 在启动时、打开数据库以前调用：看看设置是不是刚换成新数据库，也收拾上次没做完的。
func Begin(cfg *config.Config, log *slog.Logger) *Boot {
	b := &Boot{cfg: cfg, log: log}
	st, err := load(cfg.DataDir)
	if err != nil {
		log.Error("读不了换数据库的进度", "file", statePath(cfg.DataDir), "err", err)
		return b
	}
	if st.Phase == None {
		return b
	}
	now := current(cfg)
	save := func() {
		if err := st.save(cfg.DataDir); err != nil {
			log.Error("记不下换数据库的进度", "err", err)
		}
	}
	switch {
	case st.Phase == Done:
		if !now.same(st.To) { // 又换成别的了
			st.Phase = None
			save()
		}
	case now.same(st.To) && (st.Phase == Restart || st.Phase == Wait):
		st.Tries++
		save()
		b.st = st
		log.Info("换数据库以后第一次启动", "to", st.To.Label())
	case now.same(st.From):
		if st.Phase == Switch || st.Phase == Restart || st.Phase == Wait {
			// 换到一半停了，或者设置还没改：旧数据库没有少东西，接着跟新内容，要换再点一次。
			st.Phase, st.Frozen, st.Tries = Follow, time.Time{}, 0
			save()
		}
	default:
		// 换到一半，设置改成了别的数据库；或者没等搬完就改成了新的。这时候接着搬只会添乱。
		log.Warn("数据库的设置和换到一半的对不上，不接着换了", "now", now.Label(), "to", st.To.Label())
		st.Phase = None
		save()
	}
	return b
}

// Pending 表示这是换过去以后的第一次启动，还没确认。
func (b *Boot) Pending() bool { return b != nil && b.st != nil }

// GaveUp 表示用新数据库启动了好几次都没成。
func (b *Boot) GaveUp() bool { return b.Pending() && b.st.Tries > maxTries }

// Confirm 记下换好了。要在开始接待访客以前调用：从这以后新帖只在新数据库里，不能再自动换回去。
func (b *Boot) Confirm() error {
	if !b.Pending() {
		return nil
	}
	st := *b.st
	st.Phase, st.Finished, st.Cursor, st.Err = Done, time.Now(), nil, ""
	st.Old, st.From, st.To = DB{}, st.From.bare(), st.To.bare() // 以后只用来显示，不留账号和密码
	if err := st.save(b.cfg.DataDir); err != nil {
		return err // 没记下来就不能算换好：下次启动会以为还没成，把新帖丢在新数据库里换回去
	}
	b.st = nil
	b.log.Info("数据库换好了", "to", st.To.Label(), "readonly", st.Finished.Sub(st.Frozen).Round(time.Second))
	return nil
}

// Rollback 用新数据库没启动起来：把设置改回旧的，again 为 true 时重启一次就好了。
// 设置写在环境变量里的改不了，只把原因说清楚。
func (b *Boot) Rollback(cause error) (again bool, err error) {
	if !b.Pending() {
		return false, cause
	}
	st := b.st
	b.st = nil
	if st.Phase == Wait {
		return false, say.Errorf("%w（刚换成新数据库 %s 就启动不了。旧数据库没有动，想先恢复就把设置改回去再重启）", cause, st.To.Label())
	}
	if err := config.SaveFile(b.cfg.File, st.Old.settings()); err != nil {
		return false, say.Errorf("%w（刚换成新数据库就启动不了，也没能改回旧的：%v。请把 %s 里的 SUNKENSTAR_DB_DRIVER 和 SUNKENSTAR_DB_DSN 改回去）", cause, err, b.cfg.File)
	}
	b.log.Error("新数据库用不了，换回旧的", "to", st.From.Label(), "err", cause)
	st.Phase, st.Err, st.Tries, st.Frozen = Follow, say.F("新数据库启动不了，已经换回来了：%v", cause), 0, time.Time{}
	return true, st.save(b.cfg.DataDir)
}
