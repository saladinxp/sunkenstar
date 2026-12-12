// Package version 保存编译时注入的版本信息（GoReleaser 用 -ldflags 写入）。
package version

// Repo 是源码的地址，页脚链到这里。AGPL 要求改过代码再开站的人把改过的源码给访客，那时换成自己的仓库。
const Repo = "https://github.com/saladinxp/sunkenstar"

var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)
