package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
)

// Section 是版块的分区："综合""影音""站务"这样的小标题，把版块归成几组。只管怎么排，没有自己的页面和权限。
// 版块用 boards.section_id 记着在哪个分区（0 是没有分区，排在最前面）。没有做成外键：
// 给老库的版块表加外键，SQLite 要把整张表重建一遍，不值得；删分区时在同一个事务里把版块的 section_id 清掉。
type Section struct{ ent.Schema }

func (Section) Mixin() []ent.Mixin { return []ent.Mixin{TimeMixin{}} }

func (Section) Fields() []ent.Field {
	return []ent.Field{
		field.String("name").MaxLen(120).NotEmpty().Unique(),
		field.Int("position").Default(0),
	}
}
