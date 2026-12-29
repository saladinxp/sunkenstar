package update

import "syscall"

// noExec 表示 dir 所在的盘挂载时不让运行程序（noexec）：有的 NAS、面板这样挂数据卷，新版本放进去也跑不了。
func noExec(dir string) bool {
	const stNoExec = 0x8
	var st syscall.Statfs_t
	return syscall.Statfs(dir, &st) == nil && st.Flags&stNoExec != 0
}
