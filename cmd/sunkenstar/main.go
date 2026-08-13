// 沉星（SunkenStar）论坛的入口程序。
//
//	sunkenstar serve        启动论坛（默认命令）
//	sunkenstar migrate      只执行数据库迁移
//	sunkenstar upgrade      检查并安装新版本（--check 只检查）
//	sunkenstar seed         写入演示数据（开发和截图用）
//	sunkenstar healthcheck  检查本机的论坛是否正常（给 Docker 健康检查用）
//	sunkenstar version      显示版本
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"sunkenstar/internal/config"
	"sunkenstar/internal/db"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/seed"
	"sunkenstar/internal/update"
	"sunkenstar/internal/version"
	"sunkenstar/internal/web"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "sunkenstar:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cmd := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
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
	case "upgrade":
		return upgradeCmd(args)
	case "migrate":
		return migrate(args)
	case "seed":
		return seedCmd(args)
	case "healthcheck":
		return healthcheck()
	case "version":
		fmt.Printf("sunkenstar %s (commit %s, built %s)\n", version.Version, version.Commit, version.Date)
		return nil
	case "help", "-h", "--help":
		fmt.Println("用法：sunkenstar [serve|migrate|upgrade|seed|healthcheck|version] [参数]\n运行 sunkenstar serve -h 查看所有参数。")
		return nil
	}
	return fmt.Errorf("未知命令 %q，运行 sunkenstar help 查看用法", cmd)
}

func newLogger() *slog.Logger {
	level := slog.LevelInfo
	if strings.EqualFold(os.Getenv("SUNKENSTAR_LOG_LEVEL"), "debug") {
		level = slog.LevelDebug
	}
	return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
}

// open 连接数据库并执行迁移。
func open(ctx context.Context, cfg *config.Config) (*forum.Service, func(), error) {
	client, err := db.Open(cfg.DBDriver, cfg.DBDSN)
	if err != nil {
		return nil, nil, err
	}
	if err := db.Migrate(ctx, client); err != nil {
		client.Close()
		return nil, nil, fmt.Errorf("数据库迁移失败：%w", err)
	}
	return forum.New(client, cfg.DBDriver), func() { client.Close() }, nil
}

// newUpdater 按配置创建在线升级器。用 SQLite 时升级前自动备份数据库。
func newUpdater(cfg *config.Config, log *slog.Logger, onRestart func(string)) *update.Updater {
	opt := update.Options{
		Mode:      cfg.Update,
		Feed:      cfg.UpdateURL,
		Token:     cfg.UpdateToken,
		PublicKey: update.PublicKey,
		Current:   version.Version,
		DataDir:   cfg.DataDir,
		OnRestart: onRestart,
		Log:       log,
	}
	if cfg.DBDriver == "sqlite" {
		opt.Backup = func(ctx context.Context, dest string) error {
			return db.BackupSQLite(ctx, cfg.DBDSN, dest)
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
				err = fmt.Errorf("启动时崩溃：%v", p)
			}
			if err != nil && boot.Pending() {
				log.Error("新版本启动失败，换回旧版本", "to", boot.To(), "err", err)
				err = boot.Rollback(err)
			}
		}()
		if boot.GaveUp() {
			return errors.New("新版本已经连续启动失败多次")
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	svc, closeDB, err := open(ctx, cfg)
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
	srv, err := web.New(cfg, svc, log, upd)
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	// 走到这里，数据库迁移成功了，端口也拿到了，新版本算启动成功。
	if boot.Pending() {
		if err := boot.Confirm(); err != nil {
			log.Warn("写在线升级记录失败", "err", err)
		}
		log.Info("在线升级完成", "from", boot.From(), "to", boot.To())
	}

	srv.StartBackground(ctx)
	go upd.Run(ctx)

	httpSrv := &http.Server{
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	errc := make(chan error, 1)
	go func() {
		log.Info("沉星已启动", "addr", ln.Addr().String(), "db", cfg.DBDriver, "version", version.Version)
		errc <- httpSrv.Serve(ln)
	}()

	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
		log.Info("正在关闭……")
		return shutdown(httpSrv, log)
	case exe := <-restart:
		// 新程序已经换好：停掉后台任务，等正在处理的请求结束，关闭数据库后由 run 原地重启。
		log.Info("新版本已就绪，正在重启……")
		stop()
		if err := shutdown(httpSrv, log); err != nil {
			log.Warn("关闭时出错", "err", err)
		}
		return &update.RestartRequest{Exe: exe}
	}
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
	var checkOnly, yes bool
	cfg, err := config.Load(args, func(fs *flag.FlagSet) {
		fs.BoolVar(&checkOnly, "check", false, "只检查有没有新版本，不安装")
		fs.BoolVar(&yes, "yes", false, "不用确认，直接安装")
	})
	if err != nil {
		return err
	}
	ctx := context.Background()
	upd := newUpdater(cfg, nil, nil)
	st := upd.Status()
	if !st.Enabled {
		return errors.New(i18n.T(ctx, st.Disabled))
	}
	fmt.Printf("当前版本 %s，正在检查更新……\n", st.Current)
	if err := upd.Check(ctx); err != nil {
		return err
	}
	st = upd.Status()
	if !st.Available {
		fmt.Println("已经是最新版本。")
		return nil
	}
	m := st.Latest
	fmt.Printf("\n发现新版本 %s（%s 发布）\n", m.Version, m.Date.Local().Format("2006-01-02"))
	if notes := strings.TrimSpace(m.Notes); notes != "" {
		fmt.Printf("\n%s\n", notes)
	}
	if m.URL != "" {
		fmt.Printf("\n详情：%s\n", m.URL)
	}
	if checkOnly {
		return nil
	}
	if !st.CanApply {
		return errors.New(blockText(ctx, st))
	}
	if !yes {
		fmt.Printf("\n安装 %s？用 SQLite 时会先备份数据库。[y/N] ", m.Version)
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			fmt.Println("已取消。")
			return nil
		}
	}
	fmt.Println("正在下载和校验……")
	if err := upd.Install(ctx); err != nil {
		return err
	}
	if rec, _ := update.LoadRecord(cfg.DataDir); rec != nil && rec.Backup != "" {
		fmt.Printf("数据库已备份到 %s\n", rec.Backup)
	}
	fmt.Printf("已安装 %s，重启论坛后生效（比如 systemctl restart sunkenstar，或者在面板里重启）。\n", m.Version)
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
	fmt.Println("数据库迁移完成")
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
	fmt.Printf("演示数据已写入。所有演示账号的密码都是 %s\n", seed.Password)
	return nil
}

// healthcheck 请求本机的 /healthz。用在不带 shell 和 curl 的镜像里。
func healthcheck() error {
	addr := os.Getenv("SUNKENSTAR_ADDR")
	if addr == "" {
		addr = ":8080"
	}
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
		return fmt.Errorf("健康检查失败：HTTP %d", resp.StatusCode)
	}
	return nil
}
