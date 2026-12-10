// Package sunkenstar 只放要编进程序的部署文件，安装命令（sunkenstar install）用。
package sunkenstar

import _ "embed"

// ServiceUnit 是 systemd 服务的配置。
//
//go:embed deploy/sunkenstar.service
var ServiceUnit string

// EnvExample 是带说明的配置示例，第一次安装时照它生成配置文件。
//
//go:embed .env.example
var EnvExample string
