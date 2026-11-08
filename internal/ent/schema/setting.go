package schema

import (
	"regexp"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
)

// Setting 是在后台网页上改的站点设置，改了马上生效，不用重启。
// 一个设置一行，value 里放 JSON（结构见 forum 包里各个设置的类型）。
// 启动参数和 config.env 里的配置不放这里：那些改了要重启，管理员也可能没有后台权限以外的办法去改。
type Setting struct{ ent.Schema }

func (Setting) Fields() []ent.Field {
	return []ent.Field{
		field.String("key").MaxLen(64).Match(regexp.MustCompile(`^[a-z][a-z0-9_.]*$`)).Unique().Immutable(),
		// 不限长度：隐私政策、用户协议这种整页的 Markdown 也放这里。各个设置自己检查长度。
		field.Text("value").Default(""),
		field.Time("updated_at").Default(now).UpdateDefault(now),
	}
}
