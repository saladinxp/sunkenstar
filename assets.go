// Package sunkenstar 只放要编进程序的部署文件（安装命令 sunkenstar install 用）和许可证。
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

// EnvExampleEN 是同一份，说明写的是英文（sunkenstar install --lang en 用它）。两份的配置项要一样，TestEnvExamples 会对。
//
//go:embed .env.example.en
var EnvExampleEN string

// License 是沉星自己的许可证，GPL-3.0 的原文。
//
//go:embed LICENSE
var License string

// ThirdParty 是编进程序的第三方组件和它们的许可证（tools/notices 生成）。在线升级只换程序文件，
// 所以安装包里带了一份，程序里也要带一份，用 sunkenstar licenses 看。
//
//go:embed THIRD_PARTY_NOTICES.txt
var ThirdParty string
