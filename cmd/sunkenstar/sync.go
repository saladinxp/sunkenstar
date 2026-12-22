package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"sunkenstar/internal/backup"
	"sunkenstar/internal/config"
	"sunkenstar/internal/db"
	"sunkenstar/internal/say"
	"sunkenstar/internal/version"
	"sunkenstar/internal/web"
)

// syncFile 是新服务器上同步进度的记录（旧站地址、同步密钥、追到了哪条变更）。
// 有这个文件时 serve 不启动：同步期间新站的数据库只能由 sync 来写。
const syncFile = "sync-from.json"

type syncProgress struct {
	Site    string             `json:"site"`
	Key     string             `json:"key"`
	Version string             `json:"version"` // 旧站的版本
	Started time.Time          `json:"started"`
	Cursor  *backup.SyncCursor `json:"cursor"`
}

func loadSyncProgress(dir string) (*syncProgress, error) {
	b, err := os.ReadFile(filepath.Join(dir, syncFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p syncProgress
	if err := json.Unmarshal(b, &p); err != nil || p.Site == "" || p.Key == "" || p.Cursor == nil {
		return nil, say.Errorf("%s 格式不对：删掉它，再从头同步", filepath.Join(dir, syncFile))
	}
	return &p, nil
}

// save 写进度：先写临时文件再改名，里面有同步密钥，权限 0600。
func (p *syncProgress) save(dir string) error {
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, syncFile)
	if err := os.WriteFile(path+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// syncCmd 不停机换服务器：在新服务器上运行。先复制一份旧站，然后一直跟着旧站的新内容，
// 按回车（或者加 --switch 等追上了自动）切换：旧站只读几秒钟，同步完最后的变化、逐表核对一致才切过去。
// 在旧站上运行 sunkenstar sync --reset 解除冻结和跳转。
func syncCmd(args []string) error {
	var site, token, newURL string
	var force, yes, auto, restart, reset bool
	var freeze time.Duration
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		site, args = args[0], args[1:]
	}
	cfg, err := config.Load(args, func(fs *flag.FlagSet) {
		fs.StringVar(&token, "token", os.Getenv("SUNKENSTAR_MIGRATE_TOKEN"), say.T("旧站后台生成的迁移令牌 (SUNKENSTAR_MIGRATE_TOKEN)"))
		fs.StringVar(&newURL, "new-url", "", say.T("新站的地址和旧站不一样时填上：切换以后旧站把所有访问跳转过来"))
		fs.BoolVar(&auto, "switch", false, say.T("追上旧站以后自动切换，不用按回车"))
		fs.DurationVar(&freeze, "freeze", 10*time.Minute, say.T("切换时旧站最多只读多久：超过还没切完，旧站自动恢复写入"))
		fs.BoolVar(&force, "force", false, say.T("新服务器的数据库里已经有用户时也覆盖"))
		fs.BoolVar(&yes, "yes", false, say.T("和 --force 一起用：不用确认"))
		fs.BoolVar(&restart, "restart", false, say.T("不接着上次的进度，从头同步（要新的迁移令牌）"))
		fs.BoolVar(&reset, "reset", false, say.T("在旧站上运行：解除切换造成的只读和跳转，同步密钥作废（之后重启论坛）"))
	})
	if err != nil {
		return err
	}
	if site == "" && len(cfg.Args) > 0 {
		site = cfg.Args[0]
	}
	if reset {
		return syncReset(cfg)
	}
	if newURL != "" {
		u, err := url.Parse(newURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return say.Errorf("--new-url 要写成 https://forum.example.com 这样：%q", newURL)
		}
		newURL = strings.TrimRight(newURL, "/")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ua := "sunkenstar/" + version.Version

	prog, err := loadSyncProgress(cfg.DataDir)
	if err != nil {
		return err
	}
	if prog != nil && site != "" && !sameSite(prog.Site, site) && !restart {
		return say.Errorf("上次是从 %s 同步的，还没切换。要换一个旧站，加上 --restart", prog.Site)
	}
	if prog != nil && !restart {
		say.Printf("接着上次的进度从 %s 同步（%s 开始的，追到了第 %d 条变更）。\n", prog.Site, prog.Started.Local().Format("01-02 15:04"), prog.Cursor.After)
	} else {
		if prog, err = syncStart(ctx, cfg, site, token, ua, force, yes); err != nil {
			if errors.Is(err, errCancelled) {
				fmt.Println(err)
				return nil
			}
			return err
		}
	}

	client, err := backup.NewSyncClient(prog.Site, prog.Key, ua)
	if err != nil {
		return err
	}
	wdb, err := db.OpenSQL(cfg.DBDriver, cfg.DBDSN)
	if err != nil {
		return err
	}
	defer wdb.Close()
	ap, err := backup.NewApplier(ctx, wdb, cfg.DBDriver)
	if err != nil {
		return err
	}
	job := &backup.SyncJob{Client: client, Applier: ap, Cursor: prog.Cursor, Uploads: cfg.UploadDir(), Limit: 2000}
	return syncLoop(ctx, cfg, prog, job, newURL, freeze, auto)
}

func sameSite(a, b string) bool {
	return strings.TrimRight(strings.TrimSpace(a), "/") == strings.TrimRight(strings.TrimSpace(b), "/")
}

// syncStart 用迁移令牌开始同步：换回同步密钥，核对两边版本，拉一份完整的快照恢复到本地，记下起点。
func syncStart(ctx context.Context, cfg *config.Config, site, token, ua string, force, yes bool) (*syncProgress, error) {
	if site == "" || token == "" {
		return nil, say.New("用法：sunkenstar sync https://旧站地址 --token 迁移令牌 [--new-url https://新地址] [--switch]\n" +
			"      迁移令牌在旧站的「管理 → 备份 → 迁移到新服务器」里生成。")
	}
	client, err := backup.NewSyncClient(site, "", ua)
	if err != nil {
		return nil, say.Errorf("%w：%q", err, site)
	}

	// 先建好本地的表，看看是不是空的：不是空的要确认，免得令牌白白作废。
	client0, err := db.Open(cfg.DBDriver, cfg.DBDSN)
	if err != nil {
		return nil, err
	}
	err = db.Migrate(ctx, client0)
	used := false
	if err == nil {
		used, err = client0.User.Query().Exist(ctx)
	}
	client0.Close()
	if err != nil {
		return nil, err
	}
	if used {
		if !force {
			return nil, say.New("这台服务器的数据库里已经有用户和帖子了，没有动它。确定要用旧站的数据覆盖，加上 --force")
		}
		if !yes {
			say.Printf("%s 里现有的数据会被清空，换成旧站的内容。继续？[y/N] ", dbLabel(cfg.DBDriver, cfg.DBDSN))
			line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
				return nil, errCancelled
			}
		}
	}

	say.Printf("正在连接 %s……\n", client.Host())
	info, err := client.Begin(ctx, token)
	if err != nil {
		return nil, err
	}
	say.Printf("旧站：沉星 %s（%s），迁移令牌已经换成同步密钥。\n", info.Version, info.Driver)
	wdb, err := db.OpenSQL(cfg.DBDriver, cfg.DBDSN)
	if err != nil {
		return nil, err
	}
	defer wdb.Close()
	ap, err := backup.NewApplier(ctx, wdb, cfg.DBDriver)
	if err != nil {
		return nil, err
	}
	if d := backup.SameSchema(info.Tables, ap.Schema()); d != "" {
		return nil, say.Errorf("两边的版本不一样（旧站 %s，这里 %s：%s）。先把两边升级到同一个版本再同步", info.Version, version.Version, d)
	}

	say.Println("1/2 复制一份旧站（旧站照常运行）……")
	r, err := client.Export(ctx)
	if err != nil {
		return nil, err
	}
	m, err := restoreInto(ctx, cfg.DBDriver, cfg.DBDSN, r, true, true, cfg.UploadDir())
	r.Close()
	if err != nil {
		return nil, err
	}
	say.Printf("    %d 张表，%d 行，图片 %d 张，逐表核对一致。\n", len(m.Tables), m.TotalRows(), m.Uploads)
	cur, err := backup.InitCursor(ctx, wdb, cfg.DBDriver, time.Now())
	if err != nil {
		return nil, err
	}
	prog := &syncProgress{Site: client.Site(), Key: client.Key, Version: info.Version, Started: time.Now(), Cursor: cur}
	if err := prog.save(cfg.DataDir); err != nil {
		return nil, err
	}
	return prog, nil
}

// syncLoop 每两秒拉一次变更，显示落后多少；按回车（或者 --switch 追上以后）切换。
func syncLoop(ctx context.Context, cfg *config.Config, prog *syncProgress, job *backup.SyncJob, newURL string, freeze time.Duration, auto bool) error {
	tty := isTerminal(os.Stdout) && isTerminal(os.Stdin)
	trigger := make(chan struct{}, 1)
	say.Println("2/2 跟着旧站的新内容……")
	switch {
	case auto:
		say.Println("    追上以后自动切换。Ctrl+C 先停下，下次运行 sunkenstar sync 接着同步。")
	case isTerminal(os.Stdin):
		say.Println("    按回车切换到新站。Ctrl+C 先停下，下次运行 sunkenstar sync 接着同步。")
		go func() {
			rd := bufio.NewReader(os.Stdin)
			for {
				if _, err := rd.ReadString('\n'); err != nil {
					return
				}
				select {
				case trigger <- struct{}{}:
				default:
				}
			}
		}()
	default:
		say.Println("    没有终端可以按回车：一直同步，要切换的话加上 --switch 再运行一次。Ctrl+C 停下。")
	}

	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	lastUploads := time.Time{}
	lastLine, lastPrint := "", time.Time{}
	total := 0
	fails := 0
	for {
		st, err := job.Pull(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return syncPaused(cfg, prog, tty)
			}
			fails++
			if fails >= 30 {
				return say.Errorf("连续 %d 次同步失败：%w（进度已经记下，处理好以后再运行 sunkenstar sync 接着同步）", fails, err)
			}
			say.Printf("\n同步出错（%v），稍后重试……\n", err)
		} else {
			fails = 0
			total += st.Upserts + st.Deletes
			if err := prog.save(cfg.DataDir); err != nil {
				return err
			}
			line := say.F("    追到第 %d 条变更，旧站最新 %d 条，落后 %d 条 · 一共写入 %d 行", job.Cursor.After, st.Latest, st.Behind, total)
			if len(st.Failed) > 0 {
				line += say.F(" · %d 行下次再试", len(st.Failed))
			}
			switch {
			case tty:
				fmt.Print("\r\033[K" + line)
			case line != lastLine && time.Since(lastPrint) > 10*time.Second, time.Since(lastPrint) > 5*time.Minute:
				fmt.Println(line)
				lastPrint = time.Now()
			}
			lastLine = line
			if time.Since(lastUploads) > time.Minute {
				if n, size, err := job.Client.FetchUploads(ctx, job.Uploads); err != nil {
					say.Printf("\n补图片出错（%v），稍后重试\n", err)
				} else if n > 0 && !tty {
					say.Printf("    补了 %d 张图片（%s）\n", n, backup.Size(size))
				}
				lastUploads = time.Now()
			}
			if auto && st.Behind == 0 && len(st.Failed) == 0 {
				return syncCutover(ctx, cfg, prog, job, newURL, freeze, tty)
			}
		}
		select {
		case <-ctx.Done():
			return syncPaused(cfg, prog, tty)
		case <-trigger:
			return syncCutover(ctx, cfg, prog, job, newURL, freeze, tty)
		case <-tick.C:
		}
	}
}

func syncPaused(cfg *config.Config, prog *syncProgress, tty bool) error {
	if tty {
		fmt.Println()
	}
	if err := prog.save(cfg.DataDir); err != nil {
		return err
	}
	say.Printf("先停下了，进度记在 %s。下次运行 sunkenstar sync 接着同步。\n", filepath.Join(cfg.DataDir, syncFile))
	say.Println("要放弃这次搬家：删掉这个文件，再到旧站后台点「停止同步」。")
	return nil
}

func syncCutover(ctx context.Context, cfg *config.Config, prog *syncProgress, job *backup.SyncJob, newURL string, freeze time.Duration, tty bool) error {
	if tty {
		fmt.Println()
	}
	say.Println("\n切换到新站：先在旧站照常运行时核对一遍……")
	t0 := time.Now()
	vs, err := job.Verify(ctx)
	if err != nil {
		return say.Errorf("核对失败（旧站没有受影响，再运行 sunkenstar sync 接着同步）：%w", err)
	}
	if vs.Segments > 0 {
		say.Printf("    %d 张表有 %d 段对不上，已经整段重拉（%s）\n", len(vs.Tables), vs.Segments, say.List(vs.Tables))
	} else {
		say.Println("    全部对上了")
	}
	say.Printf("    核对一遍用时：%s。切换时旧站大约只读这么久。\n", roughly(time.Since(t0)))

	names := map[string]string{
		"freeze":  say.T("冻结旧站的写入"),
		"pull":    say.T("同步最后的变化"),
		"verify":  say.T("逐表核对"),
		"uploads": say.T("补齐图片"),
		"finish":  say.T("旧站切换到新站"),
	}
	var frozenAt time.Time
	err = job.Cutover(ctx, newURL, freeze, func(s backup.CutoverStep) {
		if !s.Done {
			if s.Name == "freeze" {
				frozenAt = time.Now()
			}
			say.Printf("  %d/%d %s……", s.N, s.Of, names[s.Name])
			return
		}
		switch s.Name {
		case "freeze":
			say.Printf("旧站只读了（%s 前没切完会自动恢复）\n", s.Until.Local().Format("15:04"))
		case "pull":
			if s.Count == 0 {
				say.Println("没有新的变化")
			} else {
				say.Printf("写入 %d 行\n", s.Count)
			}
		case "verify":
			if s.Count == 0 {
				say.Println("全部一致")
			} else {
				say.Printf("重拉了 %d 段，现在全部一致\n", s.Count)
			}
		case "uploads":
			if s.Count == 0 {
				say.Println("已经齐了")
			} else {
				say.Printf("补了 %d 张（%s）\n", s.Count, backup.Size(s.Bytes))
			}
		case "finish":
			say.Println("完成")
		}
	})
	if err != nil {
		fmt.Println()
		_ = prog.save(cfg.DataDir)
		return say.Errorf("切换没有完成，旧站已经恢复写入：%w\n进度已经记下，再运行 sunkenstar sync 接着同步", err)
	}
	_ = os.Remove(filepath.Join(cfg.DataDir, syncFile))
	say.Printf("\n切换完成，旧站只读的时间：%s。\n", roughly(time.Since(frozenAt)))
	if newURL != "" {
		say.Printf("旧站现在把所有访问跳转到 %s。\n", newURL)
	} else {
		say.Println("旧站现在只读，页面上提示论坛已经搬家。")
	}
	say.Println("接下来：马上启动新站（sunkenstar serve，或者 systemctl start sunkenstar / docker compose up -d），")
	say.Println("然后把域名解析到这台服务器。旧站先别关，等解析生效、大家都到了新站再关。")
	return nil
}

// roughly 把一段时间说成大概多久：不到 1 秒、3.2 秒、2 分 05 秒。
func roughly(d time.Duration) string {
	switch {
	case d < time.Second:
		return say.T("不到 1 秒")
	case d < time.Minute:
		return say.F("%.1f 秒", d.Seconds())
	default:
		d = d.Round(time.Second)
		return say.F("%d 分 %02d 秒", int(d.Minutes()), int(d.Seconds())%60)
	}
}

// syncReset 在旧站上解除切换造成的只读和跳转，同步密钥作废。
func syncReset(cfg *config.Config) error {
	moved, to, existed, err := web.ResetSyncState(cfg.DataDir)
	if err != nil {
		return err
	}
	switch {
	case !existed:
		say.Println("这里没有同步转移的记录，不用重置。")
		return nil
	case moved && to != "":
		say.Printf("已经解除：之前所有访问都跳转到 %s。\n", to)
		say.Println("注意：浏览器会记住永久跳转，打开过的人可能还会被带到新地址，清掉缓存就好。")
	case moved:
		say.Println("已经解除：之前论坛已经搬走、只读。")
	default:
		say.Println("已经解除：同步密钥作废，冻结（如果有）取消。")
	}
	say.Println("重启论坛以后生效。")
	return nil
}

// isTerminal 判断是不是终端。/dev/null 也是字符设备，不能只看文件类型。
func isTerminal(f *os.File) bool { return term.IsTerminal(int(f.Fd())) }
