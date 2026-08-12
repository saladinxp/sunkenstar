// Package version 保存编译时注入的版本信息（GoReleaser 用 -ldflags 写入）。
package version

var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)
