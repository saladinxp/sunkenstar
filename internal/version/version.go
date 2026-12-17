// Package version 保存编译时注入的版本信息（GoReleaser 用 -ldflags 写入）。
package version

// Repo 是源码的地址，页脚链到这里。改了代码再发给别人的，换成自己的仓库。
const Repo = "https://github.com/saladinxp/sunkenstar"

var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)
