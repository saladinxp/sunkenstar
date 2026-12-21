// Package theme 列出站点的风格和配色。
//
// 外观分三层，可以随意组合：
//
//	风格 skin：整套布局和装饰，样式在 static/skin-<名字>.css
//	配色 theme：一组颜色，所有风格通用，样式在 static/app.css
//	模式 mode：白天、黑夜或跟随系统，每套配色都有两个版本
//
// 另外还有列表密度 density（舒适、紧凑），现在只有潮汐风格的外观菜单里有。
package theme

import "slices"

// Skins 是所有风格，来自我们自己的主题：
//
//	muse  缪斯：博客主题的 HUD 皮肤，扫描线、蜂巢、角标、状态栏和跑马灯
//	nano  纳米：夜海横幅、一排两张的主题卡片，没有封面的帖子配一颗版块颜色的星球
//	clean 简约：左边版块导航、右边列表，安静的阅读型
//	tide  潮汐：通用的论坛布局（左边列表、右边版块），帖子按多久没人回"沉"到不同深度（默认）
var Skins = []string{"muse", "nano", "clean", "tide"}

// Names 是所有配色，配色来自博客主题和探针主题：
//
//	rose   玫瑰金：博客 HUD 的玫瑰金
//	ice    冰蓝：博客 HUD 的冰蓝（默认）
//	white  素白：博客 HUD 的素白
//	nebula 星云：探针主题的紫到青
//	teal   青碧：老博客主题的青色
var Names = []string{"rose", "ice", "white", "nebula", "teal"}

// Modes 是白天、黑夜的选择。auto 跟随系统设置。
var Modes = []string{"auto", "light", "dark"}

// Densities 是列表密度：comfortable 舒适（默认）、compact 紧凑。现在只有潮汐风格用它。
var Densities = []string{"comfortable", "compact"}

// DefaultSkin 是没设置 SUNKENSTAR_SKIN 时的风格。选潮汐是因为它最像大家用惯的论坛，第一屏露出的帖子也最多。
const DefaultSkin = "tide"

// Default 是没设置 SUNKENSTAR_THEME 时的配色。自带的晴空、鲸鱼、星舰都是照冰蓝画的。
// static/favicon.svg 画的是这套配色，要换的话一起换。
const Default = "ice"

// ValidSkin 判断风格名是否存在。
func ValidSkin(name string) bool { return slices.Contains(Skins, name) }

// Valid 判断配色名是否存在。
func Valid(name string) bool { return slices.Contains(Names, name) }

// ValidMode 判断模式是否存在。
func ValidMode(mode string) bool { return slices.Contains(Modes, mode) }

// ValidDensity 判断列表密度是否存在。
func ValidDensity(d string) bool { return slices.Contains(Densities, d) }
