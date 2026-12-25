package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"sunkenstar/internal/backup"
	"sunkenstar/internal/config"
	"sunkenstar/internal/db"
	"sunkenstar/internal/importer"
	"sunkenstar/internal/say"
	"sunkenstar/internal/version"
)

const importUsage = `用法：sunkenstar import discuz|phpbb|flarum --from "mysql://用户:密码@127.0.0.1:3306/库名" [参数]

  --prefix       表名前缀（不写时自己找：Discuz 一般是 pre_，phpBB 是 phpbb_，Flarum 没有）
  --db-charset   连接旧库用的字符集。导出来的中文是"ç»¼åˆ"这样的乱码时（表是 latin1、存的是 UTF-8）用 latin1
  --old-url      旧站地址，比如 https://bbs.example.com：帖子里指向旧站的链接改成新地址，附件链回旧站
  --uc           Discuz：UCenter 在另一个库时，它的地址（默认和论坛同一个库）
  --uc-prefix    Discuz：UCenter 的表名前缀（默认是前缀加 ucenter_）
  --all-boards   不公开的版块（隐藏的、有密码的、只许部分用户看的）也导入，导进来只有版主看得到
  --out 文件     只生成备份包，不写数据库（以后用 sunkenstar restore 文件 导入）
  --force        论坛里已经有用户和帖子时也导入：现有数据会被清空
  --yes          和 --force 一起用：不用确认

导入只读旧库，不会改它。新论坛要是全新的（刚装好、还没人注册）。`

// importCmd 从别的论坛的数据库导入用户、版块、帖子。
func importCmd(args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return say.New(importUsage)
	}
	kind := strings.ToLower(args[0])
	args = args[1:]
	var from, prefix, charset, oldURL, uc, ucPrefix, out string
	var allBoards, force, yes bool
	cfg, err := config.Load(args, func(fs *flag.FlagSet) {
		fs.StringVar(&from, "from", "", say.T("旧论坛的 MySQL 数据库：mysql://用户:密码@主机:3306/库名"))
		fs.StringVar(&prefix, "prefix", "", say.T("表名前缀（不写时自己找）"))
		fs.StringVar(&charset, "db-charset", "", say.T("连接旧库用的字符集，中文是乱码时用 latin1"))
		fs.StringVar(&oldURL, "old-url", "", say.T("旧站地址，比如 https://bbs.example.com"))
		fs.StringVar(&uc, "uc", "", say.T("Discuz：UCenter 在另一个库时，它的地址"))
		fs.StringVar(&ucPrefix, "uc-prefix", "", say.T("Discuz：UCenter 的表名前缀"))
		fs.BoolVar(&allBoards, "all-boards", false, say.T("不公开的版块也导入"))
		fs.StringVar(&out, "out", "", say.T("只生成备份包写到这个文件，不写数据库"))
		fs.BoolVar(&force, "force", false, say.T("论坛里已经有用户和帖子时也导入：现有数据会被清空"))
		fs.BoolVar(&yes, "yes", false, say.T("和 --force 一起用：不用确认"))
	})
	if err != nil {
		return err
	}
	if kind != "discuz" && kind != "phpbb" && kind != "flarum" {
		return say.Errorf("不认识 %q，能导入的是 discuz、phpbb、flarum\n\n%s", kind, say.T(importUsage))
	}
	if from == "" {
		return say.New(importUsage)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	old, err := importer.OpenMySQL(from, charset)
	if err != nil {
		return err
	}
	defer old.Close()
	var src importer.Source
	switch kind {
	case "discuz":
		var ucDB *sql.DB
		if uc != "" {
			if ucDB, err = importer.OpenMySQL(uc, charset); err != nil {
				return say.Errorf("UCenter：%w", err)
			}
			defer ucDB.Close()
		}
		src, err = importer.NewDiscuz(ctx, old, prefix, ucDB, ucPrefix)
	case "phpbb":
		src, err = importer.NewPhpBB(ctx, old, prefix)
	case "flarum":
		src, err = importer.NewFlarum(ctx, old, prefix)
	}
	if err != nil {
		return err
	}

	opt := importer.Options{Version: version.Version, BaseURL: oldURL, AllBoards: allBoards, Progress: importProgress}
	switch cfg.Lang {
	case "zh-TW":
		opt.GuestName, opt.FallbackBoard, opt.Untitled, opt.EmptyBody, opt.Attachment = "訪客", "舊帖", "無標題", "（沒有內容）", "附件"
	case "en":
		opt.GuestName, opt.FallbackBoard, opt.Untitled, opt.EmptyBody, opt.Attachment = "Guest", "Archive", "Untitled", "(empty)", "Attachment"
	}
	say.Printf("从 %s 导入（只读，不会改旧库）\n", kind)

	if out != "" {
		f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		rep, err := importer.Write(ctx, src, opt, f)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(out)
			return err
		}
		say.Printf("\n备份包已写到 %s：用户 %d，版块 %d，主题 %d，楼层 %d，表态 %d。\n", out, rep.Users, rep.Boards, rep.Threads, rep.Posts, rep.Reactions)
		printImportReport(rep)
		say.Printf("\n用 sunkenstar restore %s 写进数据库。\n", out)
		return nil
	}

	// 先连一下沉星的数据库：连不上的话不用把旧库读一遍才发现。
	if sdb, err := db.OpenSQL(cfg.DBDriver, cfg.DBDSN); err != nil {
		return err
	} else {
		sdb.Close()
	}
	if force && !yes {
		say.Printf("导入到：%s\n论坛里现有的数据会被清空，换成导入的内容。继续？[y/N] ", dbLabel(cfg.DBDriver, cfg.DBDSN))
		if !confirmed(ctx, os.Stdin) {
			fmt.Println(errCancelled)
			return nil
		}
	}
	// 一边生成备份包一边恢复：和恢复备份走同一条路（一个事务、逐表核对）。
	pr, pw := io.Pipe()
	type result struct {
		rep *importer.Report
		err error
	}
	done := make(chan result, 1)
	go func() {
		rep, err := importer.Write(ctx, src, opt, pw)
		pw.CloseWithError(err)
		done <- result{rep, err}
	}()
	_, rerr := backup.Restore(ctx, cfg.DBDriver, cfg.DBDSN, pr, backup.RestoreOptions{
		Force:     force,
		Verifying: func() { say.Println("正在逐表核对……") },
	})
	pr.CloseWithError(rerr)
	res := <-done
	switch {
	case res.err != nil:
		return say.Errorf("导入失败，数据库没有改动：%w", res.err)
	case errors.Is(rerr, backup.ErrNotEmpty):
		return say.New("论坛里已经有用户和帖子了，没有动它。确定要清空现有数据再导入的话，加上 --force")
	case rerr != nil:
		return say.Errorf("导入失败，数据库没有改动：%w", rerr)
	}
	rep := res.rep
	say.Printf("\n导入完成：用户 %d，版块 %d，主题 %d，楼层 %d，表态 %d，逐表核对一致。\n", rep.Users, rep.Boards, rep.Threads, rep.Posts, rep.Reactions)
	printImportReport(rep)
	say.Println("\n论坛正在运行的话，重启一次。访问旧论坛地址（帖子、版块、用户页）的人会自动跳到新地址：把旧域名也指到这台服务器就行。")
	return nil
}

func importProgress(step string, n int) {
	switch step {
	case "users":
		say.Printf("  用户       %d 个\n", n)
	case "scan":
		say.Printf("  楼层       %d 层，正在转换……\n", n)
	case "posts":
		if n%20480 == 0 {
			say.Printf("  已转换     %d 层\n", n)
		}
	}
}

func printImportReport(rep *importer.Report) {
	if len(rep.PrivateBoards) > 0 {
		say.Printf("没导入的不公开版块：%s（要导入的话加上 --all-boards，导进来只有版主看得到）\n", say.List(rep.PrivateBoards))
	}
	if rep.SkippedThreads > 0 {
		say.Printf("跳过了 %d 个主题（在不公开的版块里，或者一层楼都没有）。\n", rep.SkippedThreads)
	}
	if rep.Fallback != "" {
		say.Printf("没有版块的主题放进了「%s」版块。\n", rep.Fallback)
	}
	if rep.Hidden > 0 {
		say.Printf("%d 层楼里有藏起来的内容（[hide]），照旧藏着，回过帖的人才看得到。这些版块打开了「回复可见」：%s。旧论坛里按积分、天数看的也一样。\n", rep.Hidden, say.List(rep.HideBoards))
	}
	if rep.Guest != "" {
		say.Printf("游客、匿名和已删除用户的帖子算在「%s」名下。\n", rep.Guest)
	}
	if len(rep.Renamed) > 0 {
		list := rep.Renamed
		more := ""
		if len(list) > 10 {
			list, more = list[:10], say.F(" 等 %d 个", len(rep.Renamed))
		}
		say.Printf("用户名重复（不分大小写），改了名：%s%s\n", say.List(list), more)
	}
	if rep.OldLogin > 0 {
		say.Printf("%d 个用户原来的登录名和显示的名字不一样，以后用显示的名字或者邮箱登录。\n", rep.OldLogin)
	}
	if rep.PlaceholderEmail > 0 {
		say.Printf("%d 个用户没有邮箱或者邮箱重复，换成了占位邮箱（…@imported.invalid），他们登录后可以在设置里改。\n", rep.PlaceholderEmail)
	}
	if rep.NoPassword > 0 {
		say.Printf("%d 个用户的密码带不过来，要用「忘记密码」重新设一个（先在后台配好发信）。\n", rep.NoPassword)
	}
	say.Println("其他用户用原来的密码就能登录，第一次登录后会换成更安全的哈希。")
}
