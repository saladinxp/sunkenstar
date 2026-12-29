package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"strings"

	"sunkenstar/internal/config"
	"sunkenstar/internal/db"
	"sunkenstar/internal/say"
	"sunkenstar/internal/update"
	"sunkenstar/internal/version"
)

// command 把命令行拆成命令和它的参数，没写命令就是 serve。
func command(args []string) (string, []string) {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		return args[0], args[1:]
	}
	return "serve", args
}

// launch 在容器里换成数据目录里升级上来的新版本：跑起来的总是镜像里那份，由它换过去（见 internal/update 的 image.go）。
// 所有命令都换，不然旧版本会去备份、恢复新版本的数据库。只有两样不换：健康检查半分钟一次，用不着；换回旧版本要由镜像里那份来做。
func launch(args []string) {
	cmd, rest := command(args)
	if cmd == "healthcheck" || cmd == "upgrade" && hasFlag(rest, "back") {
		return
	}
	l := newLauncher(args)
	for exe := l.Launch(cmd == "serve"); exe != ""; exe = l.Launch(cmd == "serve") {
		if !l.Failed(exe, update.Exec(exe)) { // Exec 成功的话不会回来
			return
		}
	}
}

func newLauncher(args []string) *update.Launcher {
	// 日志写到标准错误：backup --out - 的标准输出是备份包。
	log := slog.New(say.NewHandler(slog.NewTextHandler(os.Stderr, nil)))
	return &update.Launcher{DataDir: config.PeekDataDir(args), PublicKey: update.PublicKey, Current: version.Version, Log: log}
}

// hasFlag 表示参数里有没有打开 name 这个开关。
func hasFlag(args []string, name string) bool {
	for _, a := range args {
		if n, v, _ := strings.Cut(strings.TrimLeft(a, "-"), "="); strings.HasPrefix(a, "-") && n == name {
			return v != "false" && v != "0"
		}
	}
	return false
}

// upgradeBack 是 sunkenstar upgrade --back：在容器里换回升级以前的那一版，重启以后生效。
func upgradeBack(args []string) error {
	if _, err := config.Load(args, func(fs *flag.FlagSet) { fs.Bool("back", false, backUsage()) }); err != nil {
		return err
	}
	from, to, err := newLauncher(args).Back()
	if err != nil {
		return err
	}
	say.Printf("已经从 %s 换回 %s，重启容器以后生效：docker compose restart\n", from, to)
	return nil
}

func backUsage() string { return say.T("换回升级以前的那一版（只有容器里能用）") }

// olderData 看数据库上次是不是更旧的程序在用：是的话这次启动会迁移它，要先备份。from 是那一版的版本号，写进备份的文件名。
// 在线升级换上来的不用看，升级的时候已经备份过了。
func olderData(ctx context.Context, cfg *config.Config, log *slog.Logger) (from string, older bool, err error) {
	cur := update.Canon(version.Version)
	if cur == "" {
		return "", false, nil // 开发版
	}
	last, used, err := db.LastVersion(ctx, cfg.DBDriver, cfg.DBDSN)
	switch {
	case err != nil || !used:
		return "", false, err
	case last == "": // v0.10.0 以前的不记
		return "old", true, nil
	case update.Newer(last, cur):
		log.Warn("数据库是更新的版本用过的，现在这个程序比它旧", "last", last, "version", cur)
	}
	return last, update.Newer(cur, last), nil
}

// wantsBackup 是换了新版本以后要不要先备份：站长说了自己另有备份的不用。
func wantsBackup(cfg *config.Config, log *slog.Logger, older bool) bool {
	if older && !cfg.UpdateBackup {
		log.Info("换了新版本，设置的是升级前不备份数据库", "to", update.Canon(version.Version))
	}
	return older && cfg.UpdateBackup
}

// backupOlder 在迁移以前备份。没备份成也接着启动：迁移只加不删，论坛起不来更糟，所以只在日志里说。
func backupOlder(ctx context.Context, cfg *config.Config, log *slog.Logger, from string) {
	log.Info("换了新版本，迁移数据库以前先备份", "from", from, "to", update.Canon(version.Version))
	path, err := newUpdater(cfg, log, nil).BackupFrom(ctx, from)
	if ctx.Err() != nil {
		return // 正在关闭，下次启动再备份
	}
	if err != nil {
		log.Error("升级前没能备份数据库，接着启动", "err", err)
		return
	}
	log.Info("已经备份", "file", path)
}
