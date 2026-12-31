package views

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"sunkenstar/internal/backup"
	"sunkenstar/internal/i18n"
)

// ---- 后台的"备份和迁移" ----

// now 说现在备份得怎么样：正在做、刚做好、还没有、太久没做，还是好好的。
func (d BackupData) now(ctx context.Context) deskNow {
	if d.Running {
		title := i18n.T(ctx, "bak.running")
		switch d.Phase {
		case "upload":
			title = i18n.T(ctx, "bak.uploading")
		case "images":
			title = d.imageProgress(ctx)
		}
		return deskNow{"busy", "blue", title, i18n.T(ctx, "bak.running_text")}
	}
	if d.justDone() {
		l := d.Last
		text := i18n.T(ctx, "bak.done", l.File, fmtNum(ctx, int(l.Rows)), backup.Size(l.Size))
		if l.Uploads > 0 {
			text = i18n.T(ctx, "bak.done_uploads", l.File, fmtNum(ctx, int(l.Rows)), fmtNum(ctx, int(l.Uploads)), backup.Size(l.Size))
		}
		return deskNow{"shield", "ok", i18n.T(ctx, "bak.now_done"), text}
	}
	if len(d.Files) == 0 {
		text := i18n.T(ctx, "bak.now_none_off")
		if d.Keep > 0 {
			text = i18n.T(ctx, "bak.now_none", backup.AutoHour)
		}
		return deskNow{"warn", "warn", i18n.T(ctx, "bak.empty"), text}
	}
	last := bakDay(ctx, d.Files[0].Time)
	if d.Keep == 0 {
		return deskNow{"warn", "warn", i18n.T(ctx, "bak.now_off"), i18n.T(ctx, "bak.now_off_text", last)}
	}
	if time.Since(d.Files[0].Time) > 48*time.Hour { // 每天一份，隔了两天就是漏了
		return deskNow{"warn", "warn", i18n.T(ctx, "bak.now_old", int(time.Since(d.Files[0].Time).Hours()/24)), i18n.T(ctx, "bak.now_old_text", last)}
	}
	text := i18n.T(ctx, "bak.now_one")
	if n := len(d.Files); n > 1 {
		text = i18n.T(ctx, "bak.now_ok", n, bakDay(ctx, d.Files[n-1].Time))
	}
	return deskNow{"shield", "ok", i18n.T(ctx, "bak.now_at", last), text}
}

// bakDay 是哪一天几点："今天 03:00""12 月 27 日 16:40"，按站点时区。
func bakDay(ctx context.Context, t time.Time) string {
	return dmDayLabel(ctx, t, inZone(ctx, t).Location()) + " " + bakClock(ctx, t)
}

func sizes(files []backup.File) (n int64) {
	for _, f := range files {
		n += f.Size
	}
	return n
}

func (d BackupData) total() int64 { return sizes(d.Files) }

type bakDate struct{ Day, Size string }

// days 是能退回到的最近几天，从早到晚，同一天有几份的算最后那份。
func (d BackupData) days(ctx context.Context) []bakDate {
	var out []bakDate
	was := ""
	for _, f := range d.Files { // 从新到旧
		day := dayText(ctx, f.Time)
		if day == was || !backup.CanRestore(f.Name) {
			continue
		}
		if was = day; len(out) == 7 {
			break
		}
		out = append([]bakDate{{dmDayLabel(ctx, f.Time, inZone(ctx, f.Time).Location()), backup.Size(f.Size)}}, out...)
	}
	return out
}

type bakLook struct{ Icon, Tone, Name string }

// bakKind 是一份备份的图标和标签：每天自动的、手动点的、升级前的。以前的包没记是谁做的，不标。
func bakKind(f backup.File) bakLook {
	switch {
	case f.Kind == "upgrade":
		return bakLook{"box", "plum", "bak.kind_upgrade"}
	case f.How == "auto":
		return bakLook{"box", "blue", "bak.kind_auto"}
	case f.How == "manual":
		return bakLook{"box", "ok", "bak.kind_manual"}
	}
	return bakLook{"box", "gray", ""}
}

// restoreFile 是命令里写哪一份：选了的那份，没选就是最新的。
func (d BackupData) restoreFile() *backup.File {
	for i, f := range d.Files {
		if f.Name == d.Restore || d.Restore == "" && backup.CanRestore(f.Name) {
			return &d.Files[i]
		}
	}
	return nil
}

// restoreCmd 是停下论坛、恢复、再启动的命令，一行一条，按这个站怎么装的写。
func (d BackupData) restoreCmd(what string) string {
	if strings.ContainsAny(what, " '\"$") {
		what = "'" + strings.ReplaceAll(what, "'", `'\''`) + "'"
	}
	lines := d.Run.Lines("restore "+filepath.ToSlash(what), " --force")
	if d.Run.Start != "" {
		lines = append(lines, d.Run.Start)
	}
	return strings.Join(lines, "\n")
}
