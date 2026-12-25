package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
)

// DayStat 是一天的访问数字，后台的"数据统计"用（见 forum 包 visits.go）。只有数字：不记是谁、从哪来。
type DayStat struct{ ent.Schema }

func (DayStat) Fields() []ent.Field {
	return []ent.Field{
		field.String("day").MaxLen(10).NotEmpty().Unique().Immutable(), // 站点时区的日期
		field.Int("views").Default(0).NonNegative(),                    // 打开了多少次页面
		field.Int("visitors").Default(0).NonNegative(),                 // 多少个不同的访客，登录没登录的都算
		field.Int("members").Default(0).NonNegative(),                  // 其中多少个是登录了的用户
		// state 是数"不同的人"用的草稿，重启以后接着数。只在当天有，过完那天就清空。
		field.Bytes("state").Optional(),
	}
}
