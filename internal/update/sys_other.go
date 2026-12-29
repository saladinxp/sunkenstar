//go:build !unix

package update

import "sunkenstar/internal/say"

// CanExec 表示程序能不能原地重启。
const CanExec = false

// Exec 在不是类 Unix 的系统上不支持：发布的程序只有 Linux 版。
func Exec(string) error {
	return say.New("这个系统不支持原地重启，请手动重启论坛")
}

func matchOwner(string, string) {}
