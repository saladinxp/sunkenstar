package web

import (
	"context"
	"net/http"
	"strings"
	"time"

	"sunkenstar/internal/config"
	"sunkenstar/internal/forum"
)

// 后台改的东西记进管理日志。存在 settings 表里的在 forum 里存的时候就一起记了（见 forum/setlog.go），
// 这里记的是另外几样：写进配置文件的，和外接应用、接口令牌、邀请码、备份这些。

// noted 记一笔管理员在后台做的事，page 是哪一页。事情已经做成了，记不上只写程序日志，不当成没做成。
func (s *Server) noted(r *http.Request, page string, ch ...forum.SetChange) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
	defer cancel()
	if err := s.svc.LogSetting(ctx, currentUser(ctx), page, ch...); err != nil {
		s.log.Error("管理日志没记上", "page", page, "err", err)
	}
}

// did 是做了一件事：key 是做了什么，name 是对着谁。删掉、作废的用 undid，名字会划掉。
func did(key, name string) forum.SetChange {
	return forum.SetChange{Kind: forum.SetDid, Key: key, New: name}
}
func undid(key, name string) forum.SetChange {
	return forum.SetChange{Kind: forum.SetDid, Key: key, Old: name}
}

// confKey 是配置文件里的一项在日志里的代号，和它是哪一家的（第三方登录每一家都有 ID 和密钥）。
func confKey(key string) (code, of string) {
	key = strings.ToLower(strings.TrimPrefix(key, "SUNKENSTAR_"))
	if v, ok := strings.CutPrefix(key, "oauth_"); ok {
		p, field, _ := strings.Cut(v, "_")
		return "conf.oauth_" + field, p
	}
	return "conf." + key, ""
}

// confSecret 是只记"换了一个"的几项：密钥、令牌，和里面可能带着令牌的。
func confSecret(key string) bool {
	return strings.HasSuffix(key, "_SECRET") || strings.Contains(key, "SECRET_") || strings.HasSuffix(key, "KEY_ID") ||
		key == "SUNKENSTAR_IMGHOST_HEADER" || key == "SUNKENSTAR_IMGHOST_FORM"
}

// confWord 是值为选项的几项，i18n 的键是它加上值。
var confWord = map[string]string{
	"SUNKENSTAR_UPLOAD_STORAGE": "store.k.",
	"SUNKENSTAR_SMS_PROVIDER":   "sms.",
	config.KeyUpdate:            "setlog.update_",
}

// confChanges 是 set 里的几项从 old 到 now 变了哪些。
func confChanges(old, now *config.Config, set []config.Setting) []forum.SetChange {
	var out []forum.SetChange
	for _, x := range set {
		a, b := old.Value(x.Key), now.Value(x.Key)
		if a == b {
			continue
		}
		c := forum.SetChange{Old: a, New: b}
		c.Key, c.Of = confKey(x.Key)
		isBool := func(v string) bool { return v == "true" || v == "false" || v == "" }
		switch word := confWord[x.Key]; {
		case confSecret(x.Key):
			c.Kind, c.Old, c.New = forum.SetSecret, yes(a != ""), yes(b != "")
		case word != "":
			c.Kind = forum.SetWord
			if a != "" {
				c.Old = word + a
			}
			if b != "" {
				c.New = word + b
			}
		case isBool(a) && isBool(b) && a+b != "":
			c.Kind, c.Old, c.New = forum.SetBool, yes(a == "true"), yes(b == "true")
		}
		out = append(out, c)
	}
	return out
}
