// 沉星（SunkenStar）论坛的入口程序。
//
//	sunkenstar serve        启动论坛（默认命令）
//	sunkenstar install      装成 systemd 服务（VPS 上用）；装过的再运行一次是手动升级
//	sunkenstar migrate      只执行数据库迁移
//	sunkenstar upgrade      检查并安装新版本（--check 只检查；容器里 --back 换回上一版）
//	sunkenstar backup       导出备份包（默认放到数据目录的 backups/，设置了对象存储就再传一份上去）
//	sunkenstar restore      从备份包、对象存储或旧站恢复数据（换服务器、换数据库都用它）
//	sunkenstar switch-db    把数据复制到另一个数据库（SQLite 和 PostgreSQL 互换）
//	sunkenstar sync         不停机换服务器：在新服务器上一直跟着旧站同步，确认以后切换（旧站只读几秒钟）
//	sunkenstar reset-password 生成某个用户设置新密码的链接（没配邮件，或者管理员自己忘了密码时用）
//	sunkenstar reset-2fa    关掉某个用户的两步验证（唯一的管理员手机和恢复码都丢了时用）
//	sunkenstar seed         写入演示数据（开发和截图用）
//	sunkenstar healthcheck  检查本机的论坛是否正常（给 Docker 健康检查用）
//	sunkenstar version      显示版本
//	sunkenstar licenses     显示许可证，包括用到的第三方组件
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"sunkenstar"
	"sunkenstar/internal/backup"
	"sunkenstar/internal/config"
	"sunkenstar/internal/db"
	"sunkenstar/internal/dbmove"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/say"
	"sunkenstar/internal/seed"
	"sunkenstar/internal/update"
	"sunkenstar/internal/version"
	"sunkenstar/internal/web"
)

func main() {
	say.Use(config.PeekLang(os.Args[1:]))
	launch(os.Args[1:])
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "sunkenstar:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cmd, args := command(args)
	switch cmd {
	case "serve":
		err := serve(args)
		// 换上了新版本（或者换回了旧版本）：数据库已经关闭，用程序文件替换当前进程。
		var rr *update.RestartRequest
		if errors.As(err, &rr) {
			if rr.Rollback {
				fmt.Fprintln(os.Stderr, "sunkenstar:", rr)
			}
			return update.Exec(rr.Exe)
		}
		return err
	case "install":
		return installCmd(args)
	case "upgrade":
		return upgradeCmd(args)
	case "backup":
		return backupCmd(args)
	case "restore":
		return restoreCmd(args)
	case "switch-db":
		return switchDBCmd(args)
	case "sync":
		return syncCmd(args)
	case "import":
		return importCmd(args)
	case "migrate":
		return migrate(args)
	case "reset-password":
		return resetPasswordCmd(args)
	case "reset-2fa":
		return resetTwoFactorCmd(args)
	case "seed":
		return seedCmd(args)
	case "healthcheck":
		return healthcheck()
	case "version":
		fmt.Printf("sunkenstar %s (commit %s, built %s)\n", version.Version, version.Commit, version.Date)
		return nil
	case "licenses":
		_, err := fmt.Printf(say.T("SunkenStar %s\nCopyright (C) 2026 SunkenStar 作者\n\n%s\n%s"), version.Version, sunkenstar.License, sunkenstar.ThirdParty)
		return err
	case "help", "-h", "--help":
		say.Println("用法：sunkenstar [serve|install|migrate|upgrade|backup|restore|switch-db|sync|import|reset-password|reset-2fa|seed|healthcheck|version|licenses] [参数]\n运行 sunkenstar serve -h 查看所有参数。")
		return nil
	}
	return say.Errorf("未知命令 %q，运行 sunkenstar help 查看用法", cmd)
}

func newLogger() *slog.Logger {
	level := slog.LevelInfo
	if strings.EqualFold(os.Getenv("SUNKENSTAR_LOG_LEVEL"), "debug") {
		level = slog.LevelDebug
	}
	return slog.New(say.NewHandler(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level})))
}

// open 连接数据库并执行迁移，各条命令用。换了新程序以后第一次打开的话，先备份。
func open(ctx context.Context, cfg *config.Config) (*forum.Service, func(), error) {
	log := newLogger()
	from, older, err := olderData(ctx, cfg, log)
	if err != nil {
		return nil, nil, err
	}
	if wantsBackup(cfg, log, older) {
		backupOlder(ctx, cfg, log, from)
	}
	return openNow(ctx, cfg)
}

// openNow 是 open，不管备份：serve 自己先备份好了，备份时网站上要有东西看。
func openNow(ctx context.Context, cfg *config.Config) (*forum.Service, func(), error) {
	client, err := db.Open(cfg.DBDriver, cfg.DBDSN)
	if err != nil {
		return nil, nil, err
	}
	if cfg.DBDriver == "postgres" {
		db.SetMaxConns(client, cfg.DBMaxConns)
	}
	if err := db.Migrate(ctx, client); err != nil {
		client.Close()
		return nil, nil, say.Errorf("数据库迁移失败：%w", err)
	}
	svc := forum.New(client, cfg.DBDriver)
	svc.Loc = cfg.Location
	if v := update.Canon(version.Version); v != "" {
		if err := svc.NoteVersion(ctx, v); err != nil {
			client.Close()
			return nil, nil, say.Errorf("记下程序版本失败：%w", err)
		}
	}
	// 升级到有经验值的版本后第一次打开：按以前发的帖补上经验（只做一次）。
	if _, err := svc.BackfillExp(ctx); err != nil {
		client.Close()
		return nil, nil, say.Errorf("补经验值失败：%w", err)
	}
	// 升级到有勋章的版本后第一次打开：按以前的帖子、签到、抽楼和骰子补发勋章（只做一次）。
	if _, err := svc.BackfillBadges(ctx); err != nil {
		client.Close()
		return nil, nil, say.Errorf("补发勋章失败：%w", err)
	}
	// 升级到有星砂的版本后第一次打开：按现在的等级补发升级奖励（只做一次）。
	if _, err := svc.BackfillCoins(ctx); err != nil {
		client.Close()
		return nil, nil, say.Errorf("补发星砂失败：%w", err)
	}
	// 内置的"小星"表情包：没有就写进去，新版本多了表情就补上。
	if err := svc.EnsureBuiltinEmoji(ctx); err != nil {
		client.Close()
		return nil, nil, say.Errorf("写入内置表情失败：%w", err)
	}
	return svc, func() { client.Close() }, nil
}

// backupSource 是要备份的数据库。
func backupSource(cfg *config.Config) backup.Source {
	return backup.Source{Driver: cfg.DBDriver, DSN: cfg.DBDSN, Version: version.Version}
}

// newBackups 管理数据目录里的备份：定时备份、后台的备份列表、换服务器用的迁移令牌。
// upload 为 true 且设置了对象存储时，每次备份完传一份上去；images 在传图片时每传完一张调用一次，可以为 nil。
func newBackups(cfg *config.Config, log *slog.Logger, upload bool, images func(backup.ImageSync)) *backup.Manager {
	opt := backup.Options{
		Source: backupSource(cfg), Dir: cfg.BackupDir(), Uploads: cfg.UploadDir(), Keep: cfg.BackupKeep, Log: log,
		ImageProgress: images,
	}
	if upload {
		opt.Remote = backupRemote(cfg)
	}
	return backup.NewManager(opt)
}

// backupRemote 是异地备份的位置；没设置时返回 nil。配置在启动时已经检查过。
func backupRemote(cfg *config.Config) *backup.Remote {
	cl, err := cfg.BackupRemote()
	if err != nil || cl == nil {
		return nil
	}
	return &backup.Remote{Client: cl, Prefix: cfg.BackupS3Prefix, Keep: cfg.BackupS3Keep, Images: cfg.BackupS3Uploads}
}

// newUpdater 按配置创建在线升级器。升级前自动备份数据库：
// SQLite 用 VACUUM INTO 复制一份，恢复时直接换文件；PostgreSQL 导出成备份包。
func newUpdater(cfg *config.Config, log *slog.Logger, onRestart func(string)) *update.Updater {
	opt := update.Options{
		Mode:      cfg.Update,
		NoBackup:  !cfg.UpdateBackup,
		Feed:      cfg.UpdateURL,
		Token:     cfg.UpdateToken,
		PublicKey: update.PublicKey,
		Current:   version.Version,
		DataDir:   cfg.DataDir,
		OnRestart: onRestart,
		Log:       log,
	}
	switch cfg.DBDriver {
	case "sqlite":
		opt.Backup = func(ctx context.Context, dest string) error {
			return db.BackupSQLite(ctx, cfg.DBDSN, dest)
		}
	case "postgres":
		opt.BackupExt = backup.Ext
		opt.Backup = func(ctx context.Context, dest string) error {
			return backup.WriteTo(ctx, backupSource(cfg), dest)
		}
	}
	return update.New(opt)
}

func serve(args []string) (err error) {
	log := newLogger()
	cfg, err := config.Load(args)
	if err != nil {
		return err
	}
	// 这台服务器正在从旧站同步（sunkenstar sync 还没切换）：数据库只能由 sync 来写，论坛先别开。
	if _, err := os.Stat(filepath.Join(cfg.DataDir, syncFile)); err == nil {
		return say.Errorf("这台服务器正在从旧站同步数据（%s），切换完再启动论坛。\n"+
			"要接着同步运行 sunkenstar sync；要放弃这次搬家，删掉这个文件", filepath.Join(cfg.DataDir, syncFile))
	}

	// 上一次在线升级换上的如果就是这个版本：启动成功要确认，启动失败要换回旧版本。
	boot, berr := update.Begin(cfg.DataDir, version.Version)
	if berr != nil {
		log.Warn("读取在线升级记录失败", "err", berr)
	}
	if boot.Pending() {
		log.Info("在线升级后首次启动", "from", boot.From(), "to", boot.To())
		defer func() {
			if p := recover(); p != nil {
				if !boot.Pending() {
					panic(p)
				}
				err = say.Errorf("启动时崩溃：%v", p)
			}
			var rr *update.RestartRequest
			if errors.As(err, &rr) { // 是新数据库用不了，换回旧的再启动一次，不怪新版本
				return
			}
			if err != nil && boot.Pending() {
				log.Error("新版本启动失败，换回旧版本", "to", boot.To(), "err", err)
				err = boot.Rollback(err)
			}
		}()
		if boot.GaveUp() {
			return say.New("新版本已经连续启动失败多次")
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// 在后台换了数据库，这是用新数据库第一次启动：成了要确认，没成要换回旧的。
	exe, exeErr := update.Relaunch(cfg.DataDir) // 重启用的，趁程序文件还没被换掉先记下
	canRestart := update.CanExec && exeErr == nil
	moved := dbmove.Begin(cfg, log)
	if moved.Pending() {
		defer func() {
			if p := recover(); p != nil {
				if !moved.Pending() {
					panic(p)
				}
				err = say.Errorf("启动时崩溃：%v", p)
			}
			if err == nil || !moved.Pending() || ctx.Err() != nil { // 让它停下的不算没成
				return
			}
			again, cause := moved.Rollback(err)
			if err = cause; again && cause == nil {
				err = say.New("已经换回旧数据库，再启动一次就好")
				if canRestart {
					err = &update.RestartRequest{Exe: exe}
				}
			}
		}()
		if moved.GaveUp() {
			return say.New("用新数据库连续启动失败多次")
		}
	}

	httpSrv := &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	errc := make(chan error, 1)
	var ln net.Listener
	listen := func(h http.Handler) error {
		l, err := net.Listen("tcp", cfg.Addr)
		if err != nil {
			return err
		}
		ln, httpSrv.Handler = l, h
		go func() { errc <- httpSrv.Serve(l) }()
		return nil
	}

	// 换了更新的程序，又不是在线升级换上来的（拉了新镜像，或者手动换的）：迁移以前先备份。
	// 论坛大的话要几分钟，端口先开着，来的人看到"正在升级"。
	var starting *web.Starting
	if !boot.Pending() {
		from, older, err := olderData(ctx, cfg, log)
		if err != nil {
			return err
		}
		if wantsBackup(cfg, log, older) {
			if starting, err = web.NewStarting(cfg, log); err != nil {
				return err
			}
			if err := listen(starting); err != nil {
				return err
			}
			backupOlder(ctx, cfg, log, from)
			if ctx.Err() != nil {
				log.Info("正在关闭……")
				return shutdown(httpSrv, log)
			}
		}
	}

	// 还没有任何用户：先开网页安装向导。装好以后按它写的配置文件启动论坛，端口一直不断。
	need, choice, err := needSetup(ctx, cfg)
	if err != nil {
		return err
	}
	var setup *web.Setup
	if need && moved.Pending() {
		return say.New("新数据库里没有用户，不是搬过去的那一份")
	}
	if need {
		if setup, err = web.NewSetup(cfg, log, web.SetupOptions{DBChoice: choice, Container: update.InContainer()}); err != nil {
			return err
		}
		if err := listen(setup); err != nil {
			return err
		}
		printSetup(os.Stdout, cfg, setup.Code(), setup.CodeFile(), config.PeekLang(args) == "")
		waiting := "论坛还没安装，等待网页安装向导"
		unset := config.PeekLang(args) == "" // 还没人说过用哪种语言
		if unset {
			waiting = say.Both(waiting)
		}
		log.Warn(waiting, "addr", ln.Addr().String(), "url", web.SetupURL(cfg, setup.Code()))
		if unset {
			say.Follow(setup.Lang)
		}
		select {
		case <-setup.Done():
		case err := <-errc:
			return err
		case <-ctx.Done():
			log.Info("正在关闭……")
			return shutdown(httpSrv, log)
		}
		if cfg, err = config.Load(args); err != nil {
			return say.Errorf("安装好了，但读取新的配置失败：%w", err)
		}
		say.Use(cfg.Lang) // 向导里刚选好的
	}

	svc, closeDB, err := openNow(ctx, cfg)
	if err != nil {
		return err
	}
	defer closeDB()
	if err := svc.EnsureDefaultBoards(ctx, cfg.Lang); err != nil {
		return err
	}

	restart := make(chan string, 1)
	upd := newUpdater(cfg, log, func(exe string) {
		select {
		case restart <- exe:
		default:
		}
	})
	bak := newBackups(cfg, log, true, nil)
	srv, err := web.New(cfg, svc, log, upd, bak)
	if err != nil {
		return err
	}

	if canRestart {
		srv.SetRestart(func() {
			select {
			case restart <- exe:
			default:
			}
		})
	}

	say.Follow(srv.Lang) // 在后台改了语言，日志跟着变
	// 新数据库打得开、数据也在，算换好了。要在放人进来以前记下：从这以后新帖只在新数据库里，不能再自动换回去。
	if err := srv.DBMoved(moved); err != nil {
		return err
	}
	if setup != nil {
		setup.Handoff(srv)
	} else if starting != nil {
		starting.Handoff(srv)
	} else if err := listen(srv); err != nil {
		return err
	}
	// 走到这里，数据库迁移成功了，端口也拿到了，新版本算启动成功。
	if boot.Pending() {
		if err := boot.Confirm(); err != nil {
			log.Warn("写在线升级记录失败", "err", err)
		}
		log.Info("在线升级完成", "from", boot.From(), "to", boot.To())
	}
	update.CleanApps(cfg.DataDir, version.Version)

	srv.StartBackground(ctx)
	go upd.Run(ctx)
	go bak.Run(ctx)

	log.Info("沉星已启动", "addr", ln.Addr().String(), "db", cfg.DBDriver, "version", version.Version)

	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
		log.Info("正在关闭……")
		wait := stopBackups(bak, log)
		err := shutdown(httpSrv, log)
		finish(srv)
		wait()
		return err
	case exe := <-restart:
		// 换好了新程序，或者换好了数据库：停掉后台任务，等正在处理的请求结束，关闭数据库后由 run 原地重启。
		log.Info("正在重启……")
		stop()
		wait := stopBackups(bak, log)
		if err := shutdown(httpSrv, log); err != nil {
			log.Warn("关闭时出错", "err", err)
		}
		finish(srv)
		wait()
		return &update.RestartRequest{Exe: exe}
	}
}

// needSetup 判断要不要先开安装向导：数据库里还没有任何用户。
// choice 表示能不能在网页上选数据库：数据库没有用命令行参数、环境变量或配置文件指定过，
// 默认的 SQLite 文件也还不存在。这种情况下先不建数据库，等向导选好再建。
func needSetup(ctx context.Context, cfg *config.Config) (need, choice bool, err error) {
	explicit := cfg.Source("SUNKENSTAR_DB_DRIVER") != "" || cfg.Source("SUNKENSTAR_DB_DSN") != ""
	if !explicit && cfg.DBDriver == "sqlite" {
		if _, err := os.Stat(cfg.DBDSN); errors.Is(err, fs.ErrNotExist) {
			return true, true, nil
		}
	}
	svc, closeDB, err := openNow(ctx, cfg)
	if err != nil {
		return false, false, err
	}
	defer closeDB()
	first, err := svc.IsFirstUser(ctx)
	return first, false, err
}

// printSetup 在启动日志里显眼地写出安装链接和安装码。面板和 docker compose logs 里一眼就能看到。
// both 是还没人说过用哪种语言：中文说一遍，英文再说一遍。
func printSetup(w io.Writer, cfg *config.Config, code, file string, both bool) {
	line := strings.Repeat("=", 64)
	fmt.Fprintf(w, "\n%s\n", line)
	say.Fprintf(w, "  沉星还没安装。在浏览器里打开下面的地址，按提示完成安装：\n\n    %s\n\n", web.SetupURL(cfg, code))
	if cfg.BaseURL == "" {
		say.Fprintln(w, "  在别的电脑上打开时，把地址里的 127.0.0.1 换成服务器的 IP 或域名。")
	}
	say.Fprintf(w, "  安装码：%s（也写在 %s 里）\n", code, file)
	if both {
		fmt.Fprint(w, "\n  SunkenStar is not set up yet. Open the address above in a browser to set it up.\n")
		if cfg.BaseURL == "" {
			fmt.Fprint(w, "  From another computer, replace 127.0.0.1 with the server's IP address or domain.\n")
		}
		fmt.Fprintf(w, "  Setup code: %s (also in %s)\n", code, file)
	}
	fmt.Fprintf(w, "%s\n\n", line)
}

// finish 先把还没排上的群通知存好，再等后台还没发完的信（找回密码的邮件）和正在存的视频封面，最后存一次访问统计，最多 15 秒。
func finish(srv *web.Server) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	hooks, saved := context.WithTimeout(context.Background(), 5*time.Second)
	defer saved()
	srv.SaveHooks(hooks)
	srv.WaitMail(ctx)
	srv.WaitCovers(ctx)
	// 上面可能把时间用完了，另外给几秒
	save, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	srv.SaveVisits(save)
}

// stopBackups 让正在做的备份停下来，和关网页服务同时进行；返回的函数等它收拾好（删掉没写完的文件），最多 15 秒。
// 要在关数据库之前等。
func stopBackups(bak *backup.Manager, log *slog.Logger) (wait func()) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := bak.Shutdown(ctx); err != nil {
			log.Warn("正在做的备份没有及时停下来", "err", err)
		}
	}()
	return func() { <-done }
}

func shutdown(s *http.Server, log *slog.Logger) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := s.Shutdown(ctx)
	log.Info("已关闭")
	return err
}

// upgradeCmd 在命令行里检查并安装新版本，给习惯 SSH 的人用。装好以后要自己重启服务。
func upgradeCmd(args []string) error {
	if hasFlag(args, "back") {
		return upgradeBack(args)
	}
	var checkOnly, yes bool
	cfg, err := config.Load(args, func(fs *flag.FlagSet) {
		fs.BoolVar(&checkOnly, "check", false, say.T("只检查有没有新版本，不安装"))
		fs.BoolVar(&yes, "yes", false, say.T("不用确认，直接安装"))
		fs.Bool("back", false, backUsage())
	})
	if err != nil {
		return err
	}
	ctx := i18n.WithLang(context.Background(), say.Lang())
	upd := newUpdater(cfg, nil, nil)
	st := upd.Status()
	if !st.Enabled {
		return errors.New(i18n.T(ctx, st.Disabled))
	}
	say.Printf("当前版本 %s，正在检查更新……\n", st.Current)
	if err := upd.Check(ctx); err != nil {
		return err
	}
	st = upd.Status()
	if !st.Available {
		say.Println("已经是最新版本。")
		return nil
	}
	m := st.Latest
	say.Printf("\n发现新版本 %s（%s 发布）\n", m.Version, m.Date.Local().Format("2006-01-02"))
	if notes := strings.TrimSpace(m.Notes); notes != "" {
		fmt.Printf("\n%s\n", notes)
	}
	if m.URL != "" {
		say.Printf("\n详情：%s\n", m.URL)
	}
	if checkOnly {
		return nil
	}
	if !st.CanApply {
		return errors.New(blockText(ctx, st))
	}
	if !yes {
		if st.NoBackup {
			say.Printf("\n安装 %s？设置的是升级前不备份数据库。[y/N] ", m.Version)
		} else {
			say.Printf("\n安装 %s？会先备份数据库。[y/N] ", m.Version)
		}
		if !confirmed(ctx, os.Stdin) {
			say.Println("已取消。")
			return nil
		}
	}
	if st.NoBackup {
		say.Println("正在下载和校验……")
	} else {
		say.Println("正在下载、校验和备份数据库，论坛大的话要等一阵……")
	}
	if err := upd.Install(ctx); err != nil {
		return err
	}
	if rec, _ := update.LoadRecord(cfg.DataDir); rec != nil && rec.Backup != "" {
		say.Printf("数据库已备份到 %s\n", rec.Backup)
	}
	if st.Image != "" {
		say.Printf("已安装 %s，重启容器后生效：docker compose restart\n", m.Version)
		return nil
	}
	say.Printf("已安装 %s，重启论坛后生效（比如 systemctl restart sunkenstar，或者在面板里重启）。\n", m.Version)
	return nil
}

// blockText 是"不能在线安装"的原因。
func blockText(ctx context.Context, st update.Status) string {
	if st.BlockArg != "" {
		return i18n.T(ctx, st.Block, st.BlockArg)
	}
	return i18n.T(ctx, st.Block)
}

func migrate(args []string) error {
	cfg, err := config.Load(args)
	if err != nil {
		return err
	}
	_, closeDB, err := open(context.Background(), cfg)
	if err != nil {
		return err
	}
	closeDB()
	say.Println("数据库迁移完成")
	return nil
}

// resetPasswordCmd 生成某个用户设置新密码的链接。没配邮件的站、管理员自己忘了密码时用：
// 能在服务器上运行命令的人本来就能动数据库，所以不限次数，也不需要登录。
func resetPasswordCmd(args []string) error {
	ctx := context.Background()
	cfg, err := config.Load(args)
	if err != nil {
		return err
	}
	if len(cfg.Args) != 1 {
		return say.New("用法：sunkenstar reset-password [参数] <用户名或邮箱>")
	}
	svc, closeDB, err := open(ctx, cfg)
	if err != nil {
		return err
	}
	defer closeDB()
	u, token, err := svc.ResetToken(ctx, cfg.Args[0])
	if errors.Is(err, forum.ErrNotFound) {
		return say.Errorf("没有找到用户 %q", cfg.Args[0])
	}
	if err != nil {
		return err
	}
	link := "/reset/" + url.PathEscape(token)
	if cfg.BaseURL != "" {
		link = cfg.BaseURL + link
	}
	say.Printf("给 %s 设置新密码的链接（%s 之前有效，只能用一次）：\n\n  %s\n\n",
		u.Username, time.Now().Add(forum.ResetTTL).Format("15:04"), link)
	if cfg.BaseURL == "" {
		say.Println("没有设置 SUNKENSTAR_BASE_URL：在前面加上论坛的地址再打开，比如 https://forum.example.com/reset/…")
	}
	say.Println("设置新密码以后，这个账号在所有设备上的登录都会退出。链接只发给本人，别贴在公开的地方。")
	return nil
}

// resetTwoFactorCmd 关掉某个用户的两步验证。平时由管理员在对方的个人主页上关，
// 管理员自己进不去、又没有别的管理员时才要到服务器上来。
func resetTwoFactorCmd(args []string) error {
	ctx := context.Background()
	cfg, err := config.Load(args)
	if err != nil {
		return err
	}
	if len(cfg.Args) != 1 {
		return say.New("用法：sunkenstar reset-2fa [参数] <用户名或邮箱>")
	}
	svc, closeDB, err := open(ctx, cfg)
	if err != nil {
		return err
	}
	defer closeDB()
	u, err := svc.ResetTwoFactor(ctx, cfg.Args[0])
	switch {
	case errors.Is(err, forum.ErrNotFound):
		return say.Errorf("没有找到用户 %q", cfg.Args[0])
	case errors.Is(err, forum.ErrNoTwoFactor):
		say.Printf("%s 没有打开两步验证，不用关。\n", u.Username)
		return nil
	case err != nil:
		return err
	}
	say.Printf("关掉了 %s 的两步验证，现在只要密码就能登录。登录以后可以在账号设置里重新打开。\n", u.Username)
	return nil
}

func seedCmd(args []string) error {
	ctx := context.Background()
	cfg, err := config.Load(args)
	if err != nil {
		return err
	}
	svc, closeDB, err := open(ctx, cfg)
	if err != nil {
		return err
	}
	defer closeDB()
	if err := svc.EnsureDefaultBoards(ctx, cfg.Lang); err != nil {
		return err
	}
	if err := seed.Run(ctx, svc, cfg.Lang); err != nil {
		return err
	}
	say.Printf("演示数据已写入。所有演示账号的密码都是 %s\n", seed.Password)
	return nil
}

// healthcheck 请求本机的 /healthz。用在不带 shell 和 curl 的镜像里。
func healthcheck() error {
	addr := os.Getenv("SUNKENSTAR_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	if err := checkHealth(addr); !errors.Is(err, errStarting) {
		return err
	}
	return nil // 在备份、迁移数据库，别当成坏了重启
}

// checkHealth 看监听在 addr 上的论坛是不是正常。
func checkHealth(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return say.Errorf("健康检查失败：HTTP %d", resp.StatusCode)
	}
	if b, _ := io.ReadAll(io.LimitReader(resp.Body, 64)); string(b) == web.StartingBody {
		return errStarting
	}
	return nil
}

// errStarting 表示程序在跑，不过还在备份和迁移数据库，论坛没开。
var errStarting = say.New("论坛正在升级数据库，还没好")

// backupCmd 导出备份包。默认放到数据目录的 backups/，和自动备份一起按 SUNKENSTAR_BACKUP_KEEP 清理。
// 默认带上本地存的图片，--no-uploads 只备份数据库。
func backupCmd(args []string) error {
	var out string
	var noUploads bool
	cfg, err := config.Load(args, func(fs *flag.FlagSet) {
		fs.StringVar(&out, "out", "", say.T("写到这个文件，- 表示写到标准输出；默认放到数据目录的 backups/"))
		fs.BoolVar(&noUploads, "no-uploads", false, say.T("备份包里不带图片，只备份数据库（设置了对象存储的话，新增的图片照样会单独传过去）"))
	})
	if err != nil {
		return err
	}
	src := backupSource(cfg)
	if !noUploads {
		src.Uploads = cfg.UploadDir()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch out {
	case "":
		var now ticker
		m := newBackups(cfg, nil, true, func(im backup.ImageSync) {
			if now.due() {
				say.Printf("  正在上传图片：%d / %d 张（%s）\n", im.Uploaded, im.New, backup.Size(im.Bytes))
			}
		})
		if r := backupRemote(cfg); r != nil {
			say.Printf("备份完会传到对象存储：%s/%s\n", r.Client.Name(), r.Prefix)
		}
		res, err := m.Backup(ctx, !noUploads)
		if err != nil {
			return err
		}
		say.Printf("备份完成：%s（%d 行、%d 张图片，%s）\n", filepath.Join(cfg.BackupDir(), res.File), res.Rows, res.Uploads, backup.Size(res.Size))
		if cfg.BackupKeep > 0 {
			say.Printf("备份目录里的备份包只保留最近 %d 份（SUNKENSTAR_BACKUP_KEEP）。\n", cfg.BackupKeep)
		}
		if st := m.Status().Remote; st != nil && st.Last != nil {
			l := st.Last
			if l.Err == "" {
				say.Printf("已上传到对象存储：传了 %d 份（%s），删了 %d 份旧的，远端现在有 %d 份。\n", l.Uploaded, backup.Size(l.Bytes), l.Deleted, len(st.Files))
			}
			imgErr := reportImages(l.Images)
			if l.Err != "" {
				if imgErr != nil {
					fmt.Fprintln(os.Stderr, imgErr)
				}
				return say.Errorf("本地备份已完成，上传到对象存储失败：%s", syncFailure(l))
			}
			return imgErr
		}
	case "-":
		// 标准输出只放备份包本身，提示都写到标准错误。
		m, err := backup.Dump(ctx, src, os.Stdout)
		if err != nil {
			return err
		}
		say.Fprintf(os.Stderr, "备份完成：%d 张表，%d 行，%d 张图片\n", len(m.Tables), m.TotalRows(), m.Uploads)
	default:
		if !strings.HasSuffix(out, backup.Ext) {
			say.Fprintf(os.Stderr, "提示：备份包一般用 %s 结尾。\n", backup.Ext)
		}
		m, err := backup.WriteFile(ctx, src, out)
		if err != nil {
			return err
		}
		say.Printf("备份完成：%s（%d 张表，%d 行，%d 张图片）\n", out, len(m.Tables), m.TotalRows(), m.Uploads)
	}
	return nil
}

// ticker 隔几秒才说一次"到了"，用来在终端里报进度。几个协程可以同时用。
type ticker struct {
	mu   sync.Mutex
	last time.Time
}

func (t *ticker) due() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	if t.last.IsZero() {
		t.last = now // 很快就做完的不用报
	}
	if now.Sub(t.last) < 3*time.Second {
		return false
	}
	t.last = now
	return true
}

// reportImages 说一下图片传得怎么样；没传完时返回错误。
func reportImages(im *backup.ImageSync) error {
	if im == nil {
		return nil
	}
	if im.Bad > 0 {
		say.Fprintf(os.Stderr, "有 %d 张图片在本地已经损坏，没有传，比如 %s。对象存储里有好的那份时，运行 sunkenstar restore remote:images 会换回来。\n", im.Bad, im.BadFile)
	}
	switch {
	case im.Timeout:
		return say.Errorf("图片这次没传完：传了 %d 张（%s），还有 %d 张，下次接着传", im.Uploaded, backup.Size(im.Bytes), im.Pending())
	case im.Err != "" && !im.Planned:
		return say.Errorf("图片没有传到对象存储：%s", im.Err)
	case im.Err != "":
		return say.Errorf("图片没传完：传了 %d 张（%s），还有 %d 张，再运行一次会接着传。原因：%s", im.Uploaded, backup.Size(im.Bytes), im.Pending(), im.Reason())
	case im.Uploaded > 0:
		say.Printf("图片：新传了 %d 张（%s），本地的 %d 张对象存储里都有了。\n", im.Uploaded, backup.Size(im.Bytes), im.Total-im.Bad)
	case im.Total > im.Bad:
		say.Printf("图片：本地的 %d 张对象存储里都有，没有要传的。\n", im.Total-im.Bad)
	}
	return nil
}

// fetchImages 从对象存储取回本地没有的图片，写进数据目录的 uploads/。
func fetchImages(ctx context.Context, cfg *config.Config, r *backup.Remote) error {
	say.Println("正在从对象存储取回图片……")
	var now ticker
	st, err := r.FetchImages(ctx, cfg.UploadDir(), func(st backup.ImageFetch) {
		if now.due() {
			say.Printf("  %d / %d 张（%s）\n", st.Fetched, st.New, backup.Size(st.Bytes))
		}
	})
	if st.Bad > 0 {
		say.Fprintf(os.Stderr, "对象存储里有 %d 张图片已经损坏，没有取回，比如 %s。\n", st.Bad, st.BadFile)
	}
	switch {
	case err != nil:
		return say.Errorf("图片没取完：取回了 %d 张（%s），再运行 sunkenstar restore remote:images 会接着取。原因：%w", st.Fetched, backup.Size(st.Bytes), err)
	case st.Remote == 0:
		say.Println("图片：对象存储里没有图片。")
	case st.New == 0:
		say.Printf("图片：对象存储里的 %d 张本地都有，不用取。\n", st.Remote)
	default:
		say.Printf("图片：取回了 %d 张（%s），写到 %s，对象存储里一共 %d 张。\n", st.Fetched, backup.Size(st.Bytes), cfg.UploadDir(), st.Remote)
	}
	return nil
}

// restoreCmd 把备份包恢复到当前配置的数据库。来源可以是备份文件、-（标准输入）、对象存储里的备份（remote:…），
// 或者旧站的地址加迁移令牌（换服务器时在旧站后台生成）。remote:images 只取回图片，不动数据库。
func restoreCmd(args []string) error {
	var src, token string
	var force, yes bool
	if len(args) > 0 && (args[0] == "-" || !strings.HasPrefix(args[0], "-")) {
		src, args = args[0], args[1:]
	}
	cfg, err := config.Load(args, func(fs *flag.FlagSet) {
		fs.StringVar(&token, "token", os.Getenv("SUNKENSTAR_MIGRATE_TOKEN"), say.T("从旧站拉取时用的迁移令牌 (SUNKENSTAR_MIGRATE_TOKEN)"))
		fs.BoolVar(&force, "force", false, say.T("目标数据库里已经有用户时也恢复：现有数据会被清空"))
		fs.BoolVar(&yes, "yes", false, say.T("和 --force 一起用：不用确认"))
	})
	if err != nil {
		return err
	}
	if src == "" && len(cfg.Args) > 0 {
		src = cfg.Args[0]
	}
	if src == "" {
		return say.New("用法：sunkenstar restore 备份文件 [--force]\n      sunkenstar restore remote:latest [--force]（对象存储里最新的备份，连同图片）\n      sunkenstar restore remote:images（只取回对象存储里的图片，不动数据库）\n      sunkenstar restore https://旧站地址 --token 迁移令牌")
	}
	if src == "-" && force && !yes {
		return say.New("从标准输入读备份时没法再问你确认，要覆盖现有数据请同时加上 --yes")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	remote := backupRemote(cfg)
	if src == "remote:images" {
		if remote == nil {
			return errNoRemote
		}
		return fetchImages(ctx, cfg, remote)
	}
	r, err := openBackup(ctx, cfg, src, token)
	if err != nil {
		return err
	}
	defer r.Close()
	m, err := restoreInto(ctx, cfg.DBDriver, cfg.DBDSN, r, force, yes, cfg.UploadDir())
	if errors.Is(err, errCancelled) {
		fmt.Println(err)
		return nil
	}
	if err != nil {
		return err
	}
	say.Printf("恢复完成：%d 张表，%d 行，逐表核对一致。\n", len(m.Tables), m.TotalRows())
	if m.Uploads > 0 {
		say.Printf("图片：%d 张（%s），已写到 %s。\n", m.Uploads, backup.Size(m.UploadBytes), cfg.UploadDir())
	}
	if strings.HasPrefix(src, "remote:") {
		if err := fetchImages(ctx, cfg, remote); err != nil {
			return say.Errorf("数据库已经恢复好了，%w", err)
		}
	} else if m.Uploads == 0 && cfg.UploadStorage == config.StorageLocal {
		if remote != nil && remote.Images {
			say.Println("这份备份包里没有图片。这台服务器上原来的图片不受影响；换了服务器的话，运行 sunkenstar restore remote:images 从对象存储取回来。")
		} else {
			say.Printf("这份备份包里没有图片。这台服务器上原来的图片不受影响；换了服务器的话，把原来数据目录里的 uploads 文件夹拷到 %s。\n", cfg.UploadDir())
		}
	}
	if isURL(src) {
		say.Println("旧站的迁移令牌已经作废。确认新站一切正常以后，再把域名解析到这台服务器。")
	}
	say.Println("论坛正在运行的话，重启一次。")
	return nil
}

// switchDBCmd 把当前数据库的数据复制到另一个数据库：先在 backups/ 里做一份备份，再恢复到新数据库。
// 旧数据库原样保留，改好配置、重启以后就换过去了。
func switchDBCmd(args []string) error {
	var to string
	var force, yes bool
	cfg, err := config.Load(args, func(fs *flag.FlagSet) {
		fs.StringVar(&to, "to", "", say.T("新数据库：postgres://… 连接串，或者 SQLite 文件路径"))
		fs.BoolVar(&force, "force", false, say.T("新数据库里已经有用户时也写入：那些数据会被清空"))
		fs.BoolVar(&yes, "yes", false, say.T("和 --force 一起用：不用确认"))
	})
	if err != nil {
		return err
	}
	if to == "" {
		return say.New(`用法：sunkenstar switch-db --to "postgres://用户:密码@127.0.0.1:5432/sunkenstar?sslmode=disable"` + "\n      sunkenstar switch-db --to /var/lib/sunkenstar/sunkenstar.db")
	}
	toDriver, toDSN := "sqlite", to
	if isPostgresDSN(to) {
		toDriver = "postgres"
	} else if toDSN, err = filepath.Abs(to); err != nil {
		return err
	}
	cur := cfg.DBDSN
	if cfg.DBDriver == "sqlite" {
		if abs, err := filepath.Abs(db.SQLitePath(cur)); err == nil {
			cur = abs
		}
	}
	if toDriver == cfg.DBDriver && toDSN == cur {
		return say.New("新数据库和现在用的是同一个")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// 先看新数据库连不连得上、是不是空的：大站备份要一阵，这时论坛停着，别备完了才说地址写错了。
	try, cancel := context.WithTimeout(ctx, 15*time.Second)
	_, used, err := db.LastVersion(try, toDriver, toDSN)
	cancel()
	if err != nil {
		return say.Errorf("新数据库用不了，什么都没动：%w", err)
	}
	if used && !force {
		return errTargetUsed
	}

	// 图片不动：换数据库还是同一个数据目录，不用带图片。
	say.Printf("1/2 正在备份现在的数据库（%s）……\n", dbLabel(cfg.DBDriver, cfg.DBDSN))
	res, err := newBackups(cfg, nil, false, nil).Backup(ctx, false)
	if err != nil {
		return err
	}
	path := filepath.Join(cfg.BackupDir(), res.File)
	say.Printf("    已备份到 %s\n", path)
	say.Printf("2/2 正在写入新数据库（%s）……\n", dbLabel(toDriver, toDSN))
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	m, err := restoreInto(ctx, toDriver, toDSN, f, force, yes, "")
	if errors.Is(err, errCancelled) {
		fmt.Println(err)
		return nil
	}
	if err != nil {
		return err
	}
	say.Printf("\n完成：%d 张表，%d 行，逐表核对一致。旧数据库原样保留。\n\n", len(m.Tables), m.TotalRows())
	say.Println("现在把配置改成下面这样，然后重启论坛：")
	fmt.Printf("  SUNKENSTAR_DB_DRIVER=%s\n  SUNKENSTAR_DB_DSN=%s\n\n", toDriver, toDSN)
	say.Println("这次复制以后旧数据库里新增的内容不会出现在新数据库里，所以最好先停掉论坛再换。")
	return nil
}

// errTargetUsed 表示要写进去的数据库里已经有人在用了，没加 --force。
var errTargetUsed = say.New("目标数据库里已经有用户和帖子了，没有动它。确定要用备份覆盖的话，加上 --force")

// errCancelled 表示用户在确认时选了"否"。
var errCancelled = say.New("已取消，数据库没有改动")

// confirmed 等用户在终端里回答，只有 y、yes 算同意。等的时候按 Ctrl+C 算不同意：
// ctx 接管了中断信号，不看它的话按了没有反应，要再按一下回车才退出。
func confirmed(ctx context.Context, in io.Reader) bool {
	answer := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(in).ReadString('\n')
		answer <- strings.ToLower(strings.TrimSpace(line))
	}()
	select {
	case a := <-answer:
		return ctx.Err() == nil && (a == "y" || a == "yes")
	case <-ctx.Done():
		fmt.Println()
		return false
	}
}

// restoreInto 恢复并在终端显示进度。force 时先显示备份信息、请用户确认（yes 跳过确认）。
// uploads 是写图片的目录，为空时不恢复备份包里的图片。
func restoreInto(ctx context.Context, driver, dsn string, r io.Reader, force, yes bool, uploads string) (*backup.Manifest, error) {
	m, err := backup.Restore(ctx, driver, dsn, r, backup.RestoreOptions{
		Force:   force,
		Uploads: uploads,
		Check: func(m *backup.Manifest) error {
			say.Printf("备份来自 %s（%s），创建于 %s，%d 张表\n", m.Version, m.Driver, m.Created.Local().Format("2006-01-02 15:04:05"), len(m.Tables))
			say.Printf("恢复到：%s\n", dbLabel(driver, dsn))
			if force && !yes {
				say.Print("目标数据库里现有的数据会被清空，换成备份里的内容。继续？[y/N] ")
				if !confirmed(ctx, os.Stdin) {
					return errCancelled
				}
			}
			return nil
		},
		Progress: func(table string, rows int64) {
			say.Printf("  %-14s %d 行\n", table, rows)
		},
		Verifying: func() { say.Println("正在逐表核对……") },
	})
	if errors.Is(err, backup.ErrNotEmpty) {
		return nil, errTargetUsed
	}
	if errors.Is(err, errCancelled) {
		return nil, err
	}
	if err != nil {
		return nil, say.Errorf("恢复失败，数据库没有改动：%w", err)
	}
	return m, nil
}

// syncFailure 把上传失败的原因写成一句话。
func syncFailure(l *backup.SyncResult) string {
	switch l.Step {
	case "list":
		return say.F("读不到远端的备份列表：%s", l.Err)
	case "upload":
		return say.F("上传 %s 失败（还有 %d 份没传）：%s", l.File, l.Pending, l.Err)
	case "delete":
		return say.F("删除远端的旧备份 %s 失败：%s", l.File, l.Err)
	}
	return l.Err
}

var errNoRemote = say.New("还没有设置对象存储：用 SUNKENSTAR_BACKUP_S3_BUCKET 等设置指明备份放在哪个桶")

// openBackup 打开备份来源：文件、-（标准输入）、旧站地址，或者 remote:文件名（对象存储里的备份，remote:latest 是最新的一份）。
func openBackup(ctx context.Context, cfg *config.Config, src, token string) (io.ReadCloser, error) {
	switch {
	case src == "-":
		return io.NopCloser(os.Stdin), nil
	case isURL(src):
		return fetchMigration(ctx, src, token)
	case strings.HasPrefix(src, "remote:"):
		r := backupRemote(cfg)
		if r == nil {
			return nil, errNoRemote
		}
		rc, f, err := r.Open(ctx, strings.TrimPrefix(src, "remote:"))
		if err != nil {
			return nil, say.Errorf("从对象存储 %s/%s 下载失败：%w", r.Client.Name(), r.Prefix, err)
		}
		size := ""
		if f.Size >= 0 {
			size = say.F("（%s）", backup.Size(f.Size))
		}
		say.Printf("正在从对象存储下载 %s%s……\n", f.Name, size)
		return rc, nil
	}
	return os.Open(src)
}

func isURL(s string) bool { return strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://") }

// fetchMigration 用迁移令牌从旧站拉取备份包。只走 HTTPS（本机地址除外），令牌不会发到别的主机。
func fetchMigration(ctx context.Context, site, token string) (io.ReadCloser, error) {
	if token == "" {
		return nil, say.New("从旧站拉取需要迁移令牌：在旧站的「管理 → 备份」里生成，用 --token 传进来")
	}
	u, err := backup.MigrateURL(site)
	if err != nil {
		return nil, say.Errorf("%w：%q", err, site)
	}
	say.Printf("正在从 %s 拉取数据……\n", u.Host)
	return backup.Fetch(ctx, site, token, "sunkenstar/"+version.Version)
}

func isPostgresDSN(s string) bool {
	return strings.HasPrefix(s, "postgres://") || strings.HasPrefix(s, "postgresql://") ||
		(strings.Contains(s, "dbname=") && strings.Contains(s, "="))
}

// dbLabel 是给人看的数据库描述，PostgreSQL 连接串里的密码换成 xxxxx。
func dbLabel(driver, dsn string) string {
	if driver == "sqlite" {
		if abs, err := filepath.Abs(db.SQLitePath(dsn)); err == nil {
			return "SQLite " + abs
		}
		return "SQLite " + dsn
	}
	if u, err := url.Parse(dsn); err == nil && u.Scheme != "" {
		return "PostgreSQL " + u.Redacted()
	}
	var parts []string
	for _, p := range strings.Fields(dsn) {
		if k, _, ok := strings.Cut(p, "="); ok && strings.EqualFold(k, "password") {
			p = k + "=xxxxx"
		}
		parts = append(parts, p)
	}
	return "PostgreSQL " + strings.Join(parts, " ")
}
