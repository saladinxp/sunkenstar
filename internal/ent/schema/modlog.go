package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// ModLog 是管理日志：版主和管理员对别人内容的每一次操作（置顶、锁定、移动、删除、恢复、编辑、任免版主、
// 禁言封禁、忽略举报、给别人生成重置密码的链接、关掉别人的两步验证、删别人的楼中楼、先审后发的通过和驳回、
// 替楼主处理求助帖、给机器人换头像、去掉别人的头像、发和收回站长自己定的勋章、开通和收回会员），
// 还有管理员改版块、改后台设置、给大家发通知。
// 目标只记 ID 和当时的标题或用户名，不建外键：日志要比它指向的东西活得久。
type ModLog struct{ ent.Schema }

func (ModLog) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "mod_logs"}}
}

func (ModLog) Fields() []ent.Field {
	return []ent.Field{
		field.Int("actor_id").Immutable(),
		field.Enum("action").Values(
			"thread_pin", "thread_unpin", "thread_lock", "thread_unlock", "thread_move",
			"thread_delete", "thread_restore", "thread_edit",
			"post_delete", "post_restore", "post_edit",
			"user_role", "user_mute", "user_ban", "user_unban", "user_purge",
			"report_dismiss", "user_reset_link", "user_verify", "comment_delete", "user_title", "poll_close", "user_coins", "user_2fa_off",
			"wager_close", "wager_settle", "wager_void", "board_mod_add", "board_mod_remove", "thread_feature", "thread_unfeature",
			"review_approve", "review_reject",
			"help_open", "help_accept", "help_close", "help_drop", "thread_tag",
			"user_avatar", "user_avatar_off", "user_add", "user_email", "badge_give", "badge_take",
			"post_move", "thread_merge",
			"thread_slow", "thread_slow_off", "thread_timer", "thread_timer_off", "thread_auto_lock", "thread_auto_unlock",
			"pics_off", "pics_on",
			"pic_clear", "pic_remove",
			"vip_give", "vip_take",
			"thread_tint_off",
			"user_delete",
			"setting",
			"board_add", "board_edit", "board_delete", "section_add", "section_edit", "section_delete",
			"user_name",
			"notice_send", "notice_recall",
			"thread_purge", "post_purge",
			"board_guest_add", "board_guest_remove",
			"user_same", "user_same_no", "user_same_undo",
		).Immutable(),
		field.Int("thread_id").Optional().Nillable().Immutable(),
		field.Int("floor").Optional().Nillable().Immutable(),
		field.Int("target_user_id").Optional().Nillable().Immutable(),
		// subject 是当时的主题标题、用户名或版块名，detail 是原因、改动前后的值或被改掉的原文（截断）。
		// 改设置（setting）的 subject 是后台的哪一页，detail 是改了哪几项（JSON，见 forum/setlog.go）；改版块也是这样记的。
		// 写了就不改，只有彻底删除一个帖子时，把记着它的标题和原文的清空（见 forum/purge.go）。
		field.String("subject").MaxLen(480).Default(""),
		field.String("detail").MaxLen(4000).Default(""),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (ModLog) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("actor", User.Type).Ref("mod_logs").Field("actor_id").Unique().Required().Immutable(),
	}
}

func (ModLog) Indexes() []ent.Index {
	return []ent.Index{index.Fields("created_at"), index.Fields("thread_id"), index.Fields("action"), index.Fields("actor_id"),
		index.Fields("target_user_id"), // 这个人以前的记录，见 forum/modnotes.go
	}
}
