//go:build unix

package update

import (
	"os"
	"syscall"
)

// CanExec 表示程序能不能原地重启。
const CanExec = true

// Exec 用 exe 替换当前进程，参数和环境变量不变，进程号也不变，
// 所以 systemd、面板的进程守护都察觉不到，不需要它们帮忙重启。
func Exec(exe string) error {
	return syscall.Exec(exe, os.Args, os.Environ())
}

// matchOwner 让 path 的属主和 ref 一样。用 root 在命令行升级时，
// 新文件不会变成 root 的，服务以后还能自己升级。不是 root 时改不了，忽略即可。
func matchOwner(path, ref string) {
	fi, err := os.Stat(ref)
	if err != nil {
		return
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		_ = os.Lchown(path, int(st.Uid), int(st.Gid))
	}
}
