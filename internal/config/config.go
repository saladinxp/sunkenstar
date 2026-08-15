// Package config 读取配置。优先级：命令行参数 > 环境变量 > 默认值。
// 以后会加配置文件和网页安装向导，这里的字段名保持稳定。
package config

import (
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"sunkenstar/internal/theme"
	"sunkenstar/internal/update"
)

type Config struct {
	Addr     string // 监听地址，例如 :8080 或 127.0.0.1:8080
	DBDriver string // sqlite 或 postgres
	DBDSN    string // 留空时：sqlite 用 DataDir/sunkenstar.db
	DataDir  string // 所有本地数据（SQLite 数据库、以后的上传文件）都放这里

	SiteName string
	SiteDesc string
	BaseURL  string // 对外访问地址，例如 https://forum.example.com；用于生成链接和跨站请求防护
	Lang     string // 默认界面语言：zh-CN 或 en
	Skin     string // 默认风格，访客可以自己换
	Theme    string // 默认配色，访客可以自己换

	TrustedProxies []netip.Prefix // 只信任这些地址发来的 X-Forwarded-For / X-Forwarded-Proto

	Update      string // 在线升级：manual（默认）、auto、notify、off
	UpdateURL   string // 更新源（latest.json 的地址），留空用编译时写入的地址
	UpdateToken string // 更新源是私有仓库时的访问令牌，只从环境变量读，免得出现在进程列表里

	BackupKeep int // 每天自动备份、保留最近几份；0 表示不自动备份

	Args []string // 参数后面剩下的位置参数（比如 restore 后面的备份文件）
}

// BackupDir 是备份目录：在线升级前的备份、自动和手动备份都放在这里。
func (c *Config) BackupDir() string { return filepath.Join(c.DataDir, "backups") }

// Load 解析参数和环境变量。args 不含程序名。
// extra 用来给子命令加自己的参数（比如 upgrade --check）。
func Load(args []string, extra ...func(*flag.FlagSet)) (*Config, error) {
	fs := flag.NewFlagSet("sunkenstar serve", flag.ContinueOnError)
	c := &Config{}
	fs.StringVar(&c.Addr, "addr", env("SUNKENSTAR_ADDR", ":8080"), "监听地址 (SUNKENSTAR_ADDR)")
	fs.StringVar(&c.DBDriver, "db-driver", env("SUNKENSTAR_DB_DRIVER", "sqlite"), "数据库：sqlite 或 postgres (SUNKENSTAR_DB_DRIVER)")
	fs.StringVar(&c.DBDSN, "db-dsn", env("SUNKENSTAR_DB_DSN", ""), "数据库连接串 (SUNKENSTAR_DB_DSN)")
	fs.StringVar(&c.DataDir, "data-dir", env("SUNKENSTAR_DATA_DIR", "./data"), "数据目录 (SUNKENSTAR_DATA_DIR)")
	fs.StringVar(&c.SiteName, "site-name", env("SUNKENSTAR_SITE_NAME", ""), "站点名称，留空时按访客语言显示默认名 (SUNKENSTAR_SITE_NAME)")
	fs.StringVar(&c.SiteDesc, "site-desc", env("SUNKENSTAR_SITE_DESC", ""), "站点简介 (SUNKENSTAR_SITE_DESC)")
	fs.StringVar(&c.BaseURL, "base-url", env("SUNKENSTAR_BASE_URL", ""), "对外访问地址 (SUNKENSTAR_BASE_URL)")
	fs.StringVar(&c.Lang, "lang", env("SUNKENSTAR_LANG", "zh-CN"), "默认语言：zh-CN 或 en (SUNKENSTAR_LANG)")
	fs.StringVar(&c.Skin, "skin", env("SUNKENSTAR_SKIN", theme.DefaultSkin), "默认风格："+strings.Join(theme.Skins, "、")+" (SUNKENSTAR_SKIN)")
	fs.StringVar(&c.Theme, "theme", env("SUNKENSTAR_THEME", theme.Default), "默认配色："+strings.Join(theme.Names, "、")+" (SUNKENSTAR_THEME)")
	proxies := fs.String("trusted-proxies", env("SUNKENSTAR_TRUSTED_PROXIES", "127.0.0.1/8,::1/128"), "信任的反向代理地址段，逗号分隔 (SUNKENSTAR_TRUSTED_PROXIES)")
	fs.StringVar(&c.Update, "update", env("SUNKENSTAR_UPDATE", update.ModeManual), "在线升级："+strings.Join(update.Modes, "、")+" (SUNKENSTAR_UPDATE)")
	fs.StringVar(&c.UpdateURL, "update-url", env("SUNKENSTAR_UPDATE_URL", update.DefaultFeed), "更新源地址 (SUNKENSTAR_UPDATE_URL)")
	c.UpdateToken = os.Getenv("SUNKENSTAR_UPDATE_TOKEN")
	keep := fs.String("backup-keep", env("SUNKENSTAR_BACKUP_KEEP", "7"), "每天凌晨 3 点自动备份，保留最近几份；0 表示不自动备份 (SUNKENSTAR_BACKUP_KEEP)")
	for _, f := range extra {
		f(fs)
	}
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	c.Args = fs.Args()

	var err error
	if c.TrustedProxies, err = parsePrefixes(*proxies); err != nil {
		return nil, err
	}
	c.DBDriver = strings.ToLower(strings.TrimSpace(c.DBDriver))
	switch c.DBDriver {
	case "sqlite":
		if c.DBDSN == "" {
			c.DBDSN = filepath.Join(c.DataDir, "sunkenstar.db")
		}
	case "postgres", "postgresql", "pgx":
		c.DBDriver = "postgres"
		if c.DBDSN == "" {
			return nil, errors.New("使用 postgres 时必须设置 SUNKENSTAR_DB_DSN，例如 postgres://sunkenstar:密码@127.0.0.1:5432/sunkenstar?sslmode=disable")
		}
	default:
		return nil, fmt.Errorf("不支持的数据库 %q（可选 sqlite 或 postgres）", c.DBDriver)
	}
	if !theme.ValidSkin(c.Skin) {
		return nil, fmt.Errorf("没有叫 %q 的风格（可选 %s）", c.Skin, strings.Join(theme.Skins, "、"))
	}
	if !theme.Valid(c.Theme) {
		return nil, fmt.Errorf("没有叫 %q 的配色（可选 %s）", c.Theme, strings.Join(theme.Names, "、"))
	}
	if c.BackupKeep, err = strconv.Atoi(strings.TrimSpace(*keep)); err != nil || c.BackupKeep < 0 {
		return nil, fmt.Errorf("SUNKENSTAR_BACKUP_KEEP 要填 0 或正整数：%q", *keep)
	}
	c.Update = strings.ToLower(strings.TrimSpace(c.Update))
	if !update.ValidMode(c.Update) {
		return nil, fmt.Errorf("SUNKENSTAR_UPDATE 不支持 %q（可选 %s）", c.Update, strings.Join(update.Modes, "、"))
	}
	if c.UpdateURL != "" {
		u, err := url.Parse(c.UpdateURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return nil, fmt.Errorf("SUNKENSTAR_UPDATE_URL 格式不对：%q", c.UpdateURL)
		}
	}
	if c.Lang != "zh-CN" && c.Lang != "en" {
		return nil, fmt.Errorf("不支持的语言 %q（可选 zh-CN 或 en）", c.Lang)
	}
	if c.BaseURL != "" {
		u, err := url.Parse(c.BaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("SUNKENSTAR_BASE_URL 格式不对：%q", c.BaseURL)
		}
		c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	}
	return c, nil
}

// HTTPS 表示站点是否对外使用 HTTPS（根据 BaseURL 判断）。
func (c *Config) HTTPS() bool { return strings.HasPrefix(c.BaseURL, "https://") }

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func parsePrefixes(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if !strings.Contains(part, "/") {
			addr, err := netip.ParseAddr(part)
			if err != nil {
				return nil, fmt.Errorf("代理地址 %q 格式不对", part)
			}
			part = netip.PrefixFrom(addr, addr.BitLen()).String()
		}
		p, err := netip.ParsePrefix(part)
		if err != nil {
			return nil, fmt.Errorf("代理地址段 %q 格式不对", part)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}
