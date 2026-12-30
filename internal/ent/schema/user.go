package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// User 是论坛用户。
type User struct{ ent.Schema }

func (User) Mixin() []ent.Mixin { return []ent.Mixin{TimeMixin{}} }

func (User) Fields() []ent.Field {
	return []ent.Field{
		// username 保留用户输入的大小写，username_key 是小写形式，用来保证不区分大小写的唯一性。
		// 注意 MaxLen 按字节算（一个汉字 3 字节），字数限制在业务层按字符检查。
		field.String("username").MaxLen(80).NotEmpty(),
		field.String("username_key").MaxLen(80).NotEmpty().Unique(),
		field.String("email").MaxLen(254).NotEmpty().Unique(),
		// 空的表示没设密码：用第三方账号注册的人，只能用第三方账号或 Passkey 登录，可以在账号设置里设一个。
		field.String("password_hash").Sensitive(),
		field.Enum("role").Values("member", "moderator", "admin").Default("member"),
		field.String("bio").MaxLen(1200).Default(""),
		// 处罚：mute 是禁言（能看、能登录，不能发帖回帖、回应、举报），ban 是封禁（不能登录）。
		// ban_until 为空表示永久；过了 ban_until 自动失效，不需要定时任务去清。
		// ban_by 是处理的人，不建外键。
		field.Enum("ban_kind").Values("mute", "ban").Optional().Nillable(),
		field.Time("ban_until").Optional().Nillable(),
		field.Time("ban_at").Optional().Nillable(),
		field.Int("ban_by").Optional().Nillable(),
		field.String("ban_reason").MaxLen(600).Default(""),
		// 邮箱验证：false 表示要先点验证邮件里的链接才能发帖（站点开了邮件以后注册的人）；
		// true 表示验证过了；为空表示没要求过验证：注册时站点没开邮件、第一个用户，
		// 或者是有这个功能之前注册的。这样站长后来才配好邮件，老用户也不会突然被限制。
		field.Bool("email_verified").Optional().Nillable(),
		// 经验值：经验流水（exp_logs）的和，用来算等级。
		field.Int("exp").Default(0),
		// 头衔：显示在名字旁边。空表示没有（只显示等级）。到一定等级能自己改；
		// 管理员设的 title_locked 为 true，本人不能改，管理员清空以后解锁。
		field.String("title").MaxLen(60).Default(""),
		field.Bool("title_locked").Default(false),
		// 签到：最近一次签到的日期（站点时区，2006-01-02；没签过是空）、那天的连续天数、累计天数。
		// 每次打开页面都要知道"今天签了没有"，放在用户表上省一次查询。
		field.String("checkin_day").MaxLen(10).Default(""),
		field.Int("checkin_streak").Default(0),
		field.Int("checkin_total").Default(0),
		// 星砂：站内虚拟币，星砂流水（coin_logs）的和。在站里挣、在站里花，不能换回钱。
		// 扣的时候用"余额够才扣"的条件更新，不会扣成负数。
		field.Int("coins").Default(0),
		// 升级奖励发到第几级了（Lv1 没有奖励，所以从 1 开始）。只往上走：删帖掉了级再升回来不重复发。
		field.Int("coin_level").Default(1),
		// 戴着的头像框（forum 包 Frames 里的代号），空表示不戴。
		field.String("frame").MaxLen(40).Default(""),
		// 头像图片的地址：本地和对象存储是 /uploads/…，外部图床是图床给的地址。空表示没传过，显示名字的第一个字。
		field.String("avatar").MaxLen(1024).Default(""),
		// 会员（官方插件，见 forum 包 vip.go）到什么时候。空的是没开通过，或者被收回了；过了这个时间自动不算，不用定时任务去清。
		field.Time("vip_until").Optional().Nillable(),
		// 这一期提醒到哪一步了：0 还没提醒，1 快到期说过了，2 到期说过了。续上以后回到 0。
		field.Int("vip_stage").Default(0),
		// 还没看过的那一条提醒，算进铃铛：given 站长给他开通了，soon 快到期，ended 到期了，taken 被收回了。看过就清空。
		field.String("vip_note").MaxLen(10).Default(""),
		// 接不接收私信。关掉以后只有版主、管理员能开新对话；已经有的对话里，他自己说过话的那些对方还能回。
		field.Bool("dm_open").Default(true),
		// pics_hidden 表示个人主页上的星图不给别人看。
		field.Bool("pics_hidden").Default(false),
		// 要不要提醒邮件：有人回他、@ 他、给他发私信，他一直没来看时发一封。站点在后台打开了才有。
		field.Bool("notice_mail").Default(true),
		// 很久没来时要不要热帖邮件。空的是没选过：跟着 notice_mail，以前退订了提醒的人不会收到另一种信。
		field.Bool("digest_mail").Optional().Nillable(),
		// webauthn_id 是 Passkey 用的用户句柄：随机 32 字节的 base64url，第一次添加 Passkey 时生成。
		// 不用数据库 ID，免得通过 Passkey 泄露注册顺序。
		field.String("webauthn_id").MaxLen(64).Optional().Nillable().Unique(),
		// 当版主的版块（版块版主）："," + 版块 ID + "," 连起来，比如 ",3,7,"，空表示不是哪个版块的版主。
		// 全站版主（role=moderator）和管理员不用填，本来就管所有版块。见 forum 包 boardmods.go。
		field.String("mod_boards").MaxLen(1000).Default(""),
		// 在哪几个"指定的人能看"的版块的名单里，写法和 mod_boards 一样。见 forum 包 boardguests.go。
		field.String("see_boards").MaxLen(1000).Default(""),
		// 注册时用的邀请码（invites 表的 ID），没用邀请码注册的是空的。
		// 不建外键：邀请码表引用了用户表（谁生成的），两边都建外键就绕成一圈，备份恢复时排不出先后。
		field.Int("invite_id").Optional().Nillable(),
		// 机器人账号：API 令牌发帖用的（见 forum 包 apitokens.go），没有密码，不能登录，名字旁边标着"机器人"。
		field.Bool("bot").Default(false),
		// 最近一次改用户名是什么时候（自己改的、站长替他改的都算），空的是没改过。以前的名字在 old_names。
		field.Time("renamed_at").Optional().Nillable(),
		// 注销账号的时间。注销时用户这一行留着（他发的帖子、私信还要显示作者），资料清空，
		// 名字改成 deleted-<ID>，页面上显示"已注销用户"。见 forum 包 account.go。
		field.Time("deleted_at").Optional().Nillable(),
	}
}

func (User) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("sessions", Session.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("push_subs", PushSub.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("threads", Thread.Type),
		edge.To("last_posted_threads", Thread.Type),
		edge.To("posts", Post.Type),
		edge.To("comments", Comment.Type),
		edge.To("comment_replies", Comment.Type),
		edge.To("reactions", Reaction.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("poll_votes", PollVote.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("draws", Draw.Type),
		edge.To("draw_wins", DrawWinner.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("mod_logs", ModLog.Type),
		edge.To("reports", Report.Type),
		edge.To("notifications", Notification.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("notifications_sent", Notification.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("uploads", Upload.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("attachments", Attachment.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("tokens", UserToken.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("checkins", Checkin.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("exp_logs", ExpLog.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("passkeys", Passkey.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("two_factor", TwoFactor.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("identities", Identity.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("old_names", OldName.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("site_notes", SiteNoteTo.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("api_tokens", APIToken.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("poster_tokens", APIToken.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("badges", UserBadge.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("bookmarks", Bookmark.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("coin_logs", CoinLog.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("tips_sent", Tip.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("tips_received", Tip.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("frames", UserFrame.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("wager_bets", WagerBet.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("anon_aliases", AnonAlias.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("conversations_a", Conversation.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("conversations_b", Conversation.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("messages", Message.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("watches", ThreadWatch.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("reads", ThreadRead.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("drafts", Draft.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("following", Follow.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("followers", Follow.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("blocking", Block.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("blocked_by", Block.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("invites", Invite.Type),
		edge.To("held_posts", HeldPost.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("mail_note", MailNote.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("digest", Digest.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("apps", App.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("poster_apps", App.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("app_grants", AppGrant.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("app_coins", AppCoin.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("app_vips", AppVIP.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("app_notes", AppNote.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("app_cards", AppCard.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("app_hides", AppHide.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("shop_orders", ShopOrder.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("staff_notes", ModNote.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("footprints", Footprint.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("same_a", SamePair.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("same_b", SamePair.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("same_checks", SameCheck.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (User) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("invite_id"),  // 后台的邀请码列表：每个邀请码谁用过
		index.Fields("mod_boards"), // 版块页列出这个版块的版主：不用把所有用户看一遍
		index.Fields("see_boards"), // 版块页列出名单里的人
		index.Fields("created_at"), // 数据统计：一段时间里注册的人
		index.Fields("vip_until"),  // 后台的会员名单，和每小时看一次谁快到期了
	}
}
