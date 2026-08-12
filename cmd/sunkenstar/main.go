// 沉星（SunkenStar）论坛的入口程序。
//
//	sunkenstar serve        启动论坛（默认命令）
//	sunkenstar migrate      只执行数据库迁移
//	sunkenstar seed         写入演示数据（开发和截图用）
//	sunkenstar healthcheck  检查本机的论坛是否正常（给 Docker 健康检查用）
//	sunkenstar version      显示版本
package main

import (
	"context"
	"errors"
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
	"sunkenstar/internal/seed"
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
		return serve(args)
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
		fmt.Println("用法：sunkenstar [serve|migrate|seed|healthcheck|version] [参数]\n运行 sunkenstar serve -h 查看所有参数。")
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

// open 读取配置、连接数据库并执行迁移。
func open(ctx context.Context, args []string) (*config.Config, *forum.Service, func(), error) {
	cfg, err := config.Load(args)
	if err != nil {
		return nil, nil, nil, err
	}
	client, err := db.Open(cfg.DBDriver, cfg.DBDSN)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := db.Migrate(ctx, client); err != nil {
		client.Close()
		return nil, nil, nil, fmt.Errorf("数据库迁移失败：%w", err)
	}
	return cfg, forum.New(client, cfg.DBDriver), func() { client.Close() }, nil
}

func serve(args []string) error {
	log := newLogger()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, svc, closeDB, err := open(ctx, args)
	if err != nil {
		return err
	}
	defer closeDB()
	if err := svc.EnsureDefaultBoards(ctx, cfg.Lang); err != nil {
		return err
	}

	srv, err := web.New(cfg, svc, log)
	if err != nil {
		return err
	}
	srv.StartBackground(ctx)

	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	errc := make(chan error, 1)
	go func() {
		log.Info("沉星已启动", "addr", cfg.Addr, "db", cfg.DBDriver, "version", version.Version)
		errc <- httpSrv.ListenAndServe()
	}()

	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		log.Info("正在关闭……")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			return err
		}
	}
	log.Info("已关闭")
	return nil
}

func migrate(args []string) error {
	_, _, closeDB, err := open(context.Background(), args)
	if err != nil {
		return err
	}
	closeDB()
	fmt.Println("数据库迁移完成")
	return nil
}

func seedCmd(args []string) error {
	ctx := context.Background()
	cfg, svc, closeDB, err := open(ctx, args)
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
