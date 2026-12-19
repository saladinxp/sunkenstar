package forum

import (
	"strings"

	"sunkenstar/internal/ent"
)

// BoardIcons 是版块能选的图标，画法在 web/views/boardicon.go。第一个是认不出来时用的。
var BoardIcons = []string{
	"star", "megaphone", "pencil", "chat", "melon", "tree", "gamepad", "screen", "music", "monitor", "code", "help",
	"folder", "camera", "palette", "book", "cup", "paw", "leaf", "plane", "globe", "ball", "car", "home",
	"bag", "coin", "gift", "bulb", "briefcase", "cap", "tool", "flag", "shield", "fire", "heart", "moon",
}

// iconWords 是自动配图标时认的词：版块地址里的整段英文，或者名字里出现的中文。从上往下找，先对上的算。
var iconWords = []struct {
	icon  string
	slugs []string
	names []string
}{
	{"megaphone", []string{"announce", "announcement", "announcements", "news", "notice"}, []string{"公告", "通知", "新闻", "资讯"}},
	{"pencil", []string{"meta", "feedback", "suggest", "suggestions", "site"}, []string{"建议", "反馈", "站务"}},
	{"shield", []string{"office", "staff", "mods", "admin"}, []string{"版主", "管理", "内部"}},
	{"help", []string{"ask", "help", "qa", "question", "questions", "support"}, []string{"求助", "问答", "提问"}},
	{"melon", []string{"melon", "gossip"}, []string{"吃瓜", "八卦"}},
	{"tree", []string{"treehole", "hole"}, []string{"树洞"}},
	{"gamepad", []string{"game", "games", "gaming", "steam"}, []string{"游戏"}},
	{"screen", []string{"screen", "movie", "movies", "film", "films", "tv", "video", "videos", "anime"}, []string{"影视", "电影", "剧集", "视频", "动画", "动漫"}},
	{"music", []string{"music", "audio"}, []string{"音乐"}},
	{"code", []string{"code", "dev", "programming", "coding"}, []string{"编程", "开发", "代码", "程序"}},
	{"monitor", []string{"tech", "digital", "pc", "hardware", "computer"}, []string{"数码", "科技", "电脑", "硬件", "技术"}},
	{"camera", []string{"photo", "photos", "photography"}, []string{"摄影", "照片", "晒图"}},
	{"palette", []string{"art", "design", "drawing"}, []string{"绘画", "设计", "画画", "美术"}},
	{"book", []string{"book", "books", "reading", "novel", "novels"}, []string{"读书", "小说", "阅读", "文学"}},
	{"cup", []string{"food", "cooking", "drink"}, []string{"美食", "吃喝", "做饭"}},
	{"paw", []string{"pet", "pets", "cat", "cats", "dog", "dogs"}, []string{"宠物", "猫", "狗"}},
	{"plane", []string{"travel", "trip"}, []string{"旅行", "旅游"}},
	{"ball", []string{"sport", "sports", "fitness"}, []string{"运动", "体育", "健身"}},
	{"car", []string{"car", "cars", "auto"}, []string{"汽车", "机车"}},
	{"bag", []string{"trade", "market", "shop", "deals"}, []string{"交易", "二手", "好物", "购物"}},
	{"coin", []string{"money", "finance", "invest"}, []string{"理财", "投资", "股票"}},
	{"briefcase", []string{"job", "jobs", "work", "career"}, []string{"工作", "职场", "招聘"}},
	{"cap", []string{"study", "school", "learn", "exam"}, []string{"学习", "考试", "校园"}},
	{"folder", []string{"share", "resource", "resources", "download", "downloads", "files"}, []string{"资源", "分享", "下载"}},
	{"chat", []string{"chat", "talk", "lounge", "general", "offtopic", "life"}, []string{"闲聊", "灌水", "聊天", "水区", "生活"}},
}

// BoardIcon 是版块用哪个图标：站长选过的用选的，没选的按地址和名字配一个。
func BoardIcon(b *ent.Board) string {
	if b.Icon != "" {
		return b.Icon
	}
	return AutoIcon(b.Slug, b.Name)
}

// AutoIcon 按版块的地址和名字配图标，先看地址再看名字，都认不出来的用星星。
func AutoIcon(slug, name string) string {
	parts := strings.Split(slug, "-")
	for _, w := range iconWords {
		for _, s := range w.slugs {
			for _, p := range parts {
				if p == s {
					return w.icon
				}
			}
		}
	}
	for _, w := range iconWords {
		for _, n := range w.names {
			if strings.Contains(name, n) {
				return w.icon
			}
		}
	}
	return BoardIcons[0]
}
