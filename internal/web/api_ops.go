package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/markdown"
	"sunkenstar/internal/web/views"
)

// 接口能做的事，一行一件。加一件只要在这里加一行：REST 接口、说明书和 MCP 工具都跟着有。
//
// API 令牌故意没有的：用户资料和密码、设置、备份、升级、封禁、星砂。令牌丢了最多动到帖子和版块，拿不走账号，也停不了站。
// 用户和星砂只有外接应用能碰，要管理员一样一样勾，见 api_members.go。

var (
	pThread = apiParam{name: "thread_id", kind: kindInt, required: true, doc: bi{"主题编号，即帖子地址 /t/ 后面的数字", "Thread ID: the number after /t/ in its address"}}
	pPost   = apiParam{name: "post_id", kind: kindInt, required: true, doc: bi{"楼层编号（get_thread 返回的 posts 中的 id，不是楼层数）", "Post ID, from posts[].id in get_thread (not the floor number)"}}
	pSect   = apiParam{name: "section_id", kind: kindInt, required: true, doc: bi{"分区编号", "Section ID"}}
	pPage   = apiParam{name: "page", kind: kindInt, doc: bi{"页码，不填为第 1 页", "Page number, 1 by default"}}
	pReason = apiParam{name: "reason", kind: kindString, doc: bi{"删除理由，会记入版务日志", "Why, written to the moderation log"}}
	pBody   = apiParam{name: "body", kind: kindString, required: true, doc: bi{"正文，Markdown", "Body, in Markdown"}}
	pEmoji  = apiParam{name: "emoji", kind: kindString, required: true, enum: reactionWords(), doc: bi{"表情，可填写名字或表情符号：like 为 👍，lol 为 😂，melon 为 🍉，fire 为 🔥，wow 为 😮", "Which one, by name or as the emoji itself: like is 👍, lol 😂, melon 🍉, fire 🔥, wow 😮"}}
)

// reactionWords 是 emoji 参数认的写法：名字和表情本身。
func reactionWords() []string {
	var names, faces []string
	for _, k := range forum.ReactionKinds {
		names, faces = append(names, k.Key), append(faces, k.Emoji)
	}
	return append(names, faces...)
}

// iconAuto 是接口里"自动配图标"的写法，库里存的是空的。
const iconAuto = "auto"

// boardParams 是建版块和改版块都有的参数。
var boardParams = []apiParam{
	{name: "description", kind: kindString, doc: bi{"简介，一句话", "One-line description"}},
	{name: "color", kind: kindString, enum: forum.Palette, doc: bi{"颜色", "Color"}},
	{name: "icon", kind: kindString, enum: append([]string{iconAuto}, forum.BoardIcons...), doc: bi{"图标，auto 表示按地址和名字自动选择", "Icon; auto picks one from the slug and name"}},
	{name: "section_id", kind: kindInt, doc: bi{"所属分区，0 表示不归入分区", "Section to put it in, 0 for none"}},
	{name: "position", kind: kindInt, doc: bi{"排序，小的在前", "Sort order, lower comes first"}},
	{name: "view_access", kind: kindString, enum: enumOf(forum.ViewAccesses), doc: bi{"查看权限：all 所有人，members 已登录用户，vip 会员（须开启“会员”插件），guests 指定用户（名单在版块的修改页中添加），staff 仅版主", "Who can read: all, members (signed in), vip (premium members, needs the Premium plugin), guests (people on a list kept on the board's edit page), staff (moderators only)"}},
	{name: "thread_access", kind: kindString, enum: enumOf(forum.ThreadAccesses), doc: bi{"发主题权限：all 已登录用户，trusted 达到门槛的用户，staff 仅版主（适用于公告）", "Who can start threads: all, trusted (meets min_level / min_days), staff (good for announcements)"}},
	{name: "reply_access", kind: kindString, enum: enumOf(forum.ReplyAccesses), doc: bi{"回帖权限，取值同上", "Who can reply, same values"}},
	{name: "min_level", kind: kindInt, doc: bi{"trusted 的门槛：最低等级", "Level required by trusted"}},
	{name: "min_days", kind: kindInt, doc: bi{"trusted 的门槛：最少注册天数", "Account age in days required by trusted"}},
	{name: "anonymous", kind: kindBool, doc: bi{"匿名版块：此后在这里发布的主题均为匿名主题", "Anonymous board: new threads hide their authors"}},
	{name: "help", kind: kindBool, doc: bi{"求助版：此后在这里发布的主题均为求助帖", "Help board: new threads are help requests"}},
	{name: "reply_to_view", kind: kindBool, doc: bi{"是否可以使用“回复可见”", "Allow reply-to-view content"}},
	{name: "trade", kind: kindBool, doc: bi{"交易版块：楼主很可能另有账号且该账号也在交易版块发过言时，帖子上方自动提醒所有用户。匿名版块不能开启", "Trading board: warns readers when the author seems to have another account that also posts in trading boards. Not for anonymous boards"}},
	{name: "tags", kind: kindStrings, doc: bi{"版块的标签，按显示顺序完整填写：名字未变的保留，未填写的删除（帖子仍保留，仅不再带有该标签）。最多 20 个，每个最多 20 个字。修改标签名请在后台操作", "The board's full list of tags, in display order. Tags with the same name are kept; tags left out are removed (their threads stay, untagged). Up to 20 tags of 20 characters. Renaming is done in the admin pages"}},
	{name: "tag_required", kind: kindBool, doc: bi{"发主题必须选一个标签", "New threads must have a tag"}},
}

// pTag 是标签参数，写名字。
func pTag(doc bi) apiParam { return apiParam{name: "tag", kind: kindString, doc: doc} }

func enumOf[T ~string](xs []T) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = string(x)
	}
	return out
}

var apiOps = []apiOp{
	{
		name: "whoami", method: http.MethodGet, path: "/me",
		doc: bi{"查看此令牌所代表的管理员、权限和到期时间。", "Who this token acts as, what it may do, and when it expires."},
		run: apiWhoami,
	},
	{
		name: "list_boards", method: http.MethodGet, path: "/boards",
		doc: bi{"列出所有分区和版块（按页面上的顺序）及每个版块的设置。建议在进行其他操作前先调用。", "List all sections and boards in display order, with each board's settings. Call this first."},
		run: apiListBoards,
	},
	{
		name: "create_section", method: http.MethodPost, path: "/sections", scopes: []string{forum.ScopeBoards},
		doc: bi{"创建分区。分区是版块的分组，在导航中显示为一个小标题。", "Create a section. Sections group boards under a heading in the navigation."},
		params: []apiParam{
			{name: "name", kind: kindString, required: true, doc: bi{"名字，最多 30 个字，不能与其他分区重复", "Name, up to 30 characters, unique"}},
			{name: "position", kind: kindInt, doc: bi{"排序，小的在前；不填排在最后", "Sort order, lower first; last by default"}},
		},
		run: func(s *Server, c *apiCall) (any, error) {
			x, err := s.svc.CreateSection(forum.By(c.ctx, c.me), c.str("name"), c.num("position", 0))
			if err != nil {
				return nil, err
			}
			return created{sectionOf(x)}, nil
		},
	},
	{
		name: "update_section", method: http.MethodPatch, path: "/sections/{section_id}", scopes: []string{forum.ScopeBoards},
		doc: bi{"修改分区的名字或顺序，只需填写要修改的项目。", "Rename or reorder a section. Send only what changes."},
		params: []apiParam{
			pSect,
			{name: "name", kind: kindString, doc: bi{"新名字", "New name"}},
			{name: "position", kind: kindInt, doc: bi{"排序，小的在前", "Sort order, lower first"}},
		},
		run: func(s *Server, c *apiCall) (any, error) {
			x, err := s.svc.Section(c.ctx, c.num("section_id", 0))
			if err != nil {
				return nil, err
			}
			name := x.Name
			if c.has("name") {
				name = c.str("name")
			}
			if x, err = s.svc.UpdateSection(forum.By(c.ctx, c.me), x.ID, name, c.num("position", x.Position)); err != nil {
				return nil, err
			}
			return sectionOf(x), nil
		},
	},
	{
		name: "delete_section", method: http.MethodDelete, path: "/sections/{section_id}", scopes: []string{forum.ScopeBoards}, destroys: true,
		doc:    bi{"删除分区。其中的版块和帖子均会保留，仅不再归入该分区。", "Delete a section. Its boards and threads stay, just ungrouped."},
		params: []apiParam{pSect},
		run: func(s *Server, c *apiCall) (any, error) {
			if err := s.svc.DeleteSection(forum.By(c.ctx, c.me), c.num("section_id", 0)); err != nil {
				return nil, err
			}
			return okJSON{OK: true}, nil
		},
	},
	{
		name: "create_board", method: http.MethodPost, path: "/boards", scopes: []string{forum.ScopeBoards}, shared: true,
		doc: bi{"创建版块。版块不能删除，slug 创建后也不能修改，请在创建前确认。", "Create a board. Boards cannot be deleted and the slug cannot be changed later, so choose carefully."},
		params: append([]apiParam{
			{name: "slug", kind: kindString, required: true, doc: bi{"地址中使用的名字，由小写字母、数字和横线组成，例如 movies", "Name used in the address: lowercase letters, digits and dashes, e.g. movies"}},
			{name: "name", kind: kindString, required: true, doc: bi{"版块名，最多 30 个字", "Board name, up to 30 characters"}},
		}, boardParams...),
		run: apiCreateBoard,
	},
	{
		name: "update_board", method: http.MethodPatch, path: "/boards/{board}", scopes: []string{forum.ScopeBoards}, shared: true,
		doc: bi{"修改版块的设置，只需填写要修改的项目，未填写的保持不变。", "Change a board's settings. Send only what changes."},
		params: append([]apiParam{
			{name: "board", kind: kindString, required: true, doc: bi{"版块：slug 或编号", "Which board: slug or ID"}},
			{name: "name", kind: kindString, doc: bi{"版块名", "Board name"}},
		}, boardParams...),
		run: apiUpdateBoard,
	},
	{
		name: "list_threads", method: http.MethodGet, path: "/threads",
		doc: bi{"列出主题，每页 30 个。", "List threads, 30 per page."},
		params: []apiParam{
			{name: "board", kind: kindString, doc: bi{"仅限该版块：slug 或编号；不填为全站", "Only this board: slug or ID; all boards by default"}},
			pTag(bi{"仅限带有该标签的主题（填写标签名），须与 board 同时使用", "Only threads with this tag (its name); needs board"}),
			{name: "sort", kind: kindString, enum: []string{"active", "new", "hot", "featured", "help", "solved"}, doc: bi{"active 最近有回复或已顶帖的在前（默认），new 最新发布的在前，hot 热门，featured 精华，help 待解决的求助，solved 已解决的求助", "active: latest reply or bump first (default); new: newest first; hot; featured; help: open help requests; solved"}},
			pPage,
		},
		run: apiListThreads,
	},
	{
		name: "search", method: http.MethodGet, path: "/search",
		doc: bi{"按关键词搜索帖子，最新的在前。", "Search posts by keyword, newest first."},
		params: []apiParam{
			{name: "q", kind: kindString, required: true, doc: bi{"关键词，多个关键词用空格分隔，须同时出现", "Keywords separated by spaces; all must match"}},
			{name: "board", kind: kindString, doc: bi{"仅搜索该版块：slug 或编号", "Only this board: slug or ID"}},
			{name: "title_only", kind: kindBool, doc: bi{"仅搜索标题", "Search titles only"}},
			pPage,
		},
		run: apiSearch,
	},
	{
		name: "list_member_posts", method: http.MethodGet, path: "/members/{member}/posts",
		doc: bi{"查看某个用户发布的主题和回帖，最新的在前，每页 20 条，total 为总数。格式与 search 相同，每条均包含所属主题；正文仅提供前 500 个字，全文请用 get_thread 查看。不含匿名发布的内容、已删除的内容和楼中楼。", "List the threads and replies a member has posted, newest first, 20 per page; total counts them all. Same shape as search: each one comes with its thread, and bodies are cut to 500 characters (use get_thread for the full text). Leaves out anonymous posts, deleted posts and comments."},
		params: []apiParam{
			{name: "member", kind: kindString, required: true, doc: bi{"用户：用户编号（其他接口中的 author_id），或完整的名字，不区分大小写。名字全为数字时，前面加 @，例如 @2026", "Which member: ID (author_id in other results) or full name, case-insensitive. If the name is all digits, put @ in front, like @2026"}},
			{name: "only", kind: kindString, enum: []string{forum.OnlyThreads, forum.OnlyReplies}, doc: bi{"threads 仅主题，replies 仅回帖；不填则两者都包含", "threads or replies only; both by default"}},
			pPage,
		},
		run: apiMemberPosts,
	},
	{
		name: "get_thread", method: http.MethodGet, path: "/threads/{thread_id}",
		doc:    bi{"查看一个主题及其楼层（正文为 Markdown 原文），每页 30 层。每层包含各种表情的数量（reactions，mine 表示你已添加）和楼中楼的数量（comments），楼中楼的内容请用 list_comments 查看。匿名主题不显示作者。楼主使用道具设置了标题颜色时包含 title_color，近期顶过帖时包含 bumped_at；last_post_at 始终为最后一次发言的时间。", "Read a thread and its posts (bodies as Markdown source), 30 per page. Each post has its reactions (mine: you reacted) and how many comments are under it; read those with list_comments. Anonymous threads have no author names. title_color is there when the author colored the title, bumped_at when they just bumped it; last_post_at is always the last real reply."},
		params: []apiParam{pThread, pPage},
		run:    apiGetThread,
	},
	{
		name: "create_thread", method: http.MethodPost, path: "/threads", scopes: []string{forum.ScopePost}, post: true, shared: true,
		doc: bi{"发布一个主题。", "Start a thread."},
		params: []apiParam{
			{name: "board", kind: kindString, required: true, doc: bi{"所属版块：slug 或编号", "Board: slug or ID"}},
			{name: "title", kind: kindString, required: true, doc: bi{"标题，2 到 120 个字", "Title, 2 to 120 characters"}},
			pBody,
			pTag(bi{"标签名，可选的标签见 list_boards 中各版块的 tags；tag_required 的版块必须选择", "Tag name, one of the board's tags in list_boards; required when tag_required is true"}),
			{name: "help", kind: kindBool, doc: bi{"发布为求助帖", "Post it as a help request"}},
			{name: "poll_question", kind: kindString, doc: bi{"附带一个投票：问题", "Attach a poll: the question"}},
			{name: "poll_options", kind: kindStrings, doc: bi{"投票的选项，字符串数组", "Poll options, an array of strings"}},
			{name: "poll_max_choices", kind: kindInt, doc: bi{"最多可选项数，不填为 1（单选）", "How many options one can pick, 1 by default"}},
			{name: "poll_days", kind: kindInt, doc: bi{"投票天数：0（不截止，默认）、1、3、7、14、30", "Open for how many days: 0 (no deadline, default), 1, 3, 7, 14 or 30"}},
		},
		run: apiCreateThread,
	},
	{
		name: "reply_thread", method: http.MethodPost, path: "/threads/{thread_id}/replies", scopes: []string{forum.ScopePost}, post: true,
		doc: bi{"在主题中回帖。", "Reply to a thread."},
		params: []apiParam{
			pThread, pBody,
			{name: "reply_to_floor", kind: kindInt, doc: bi{"回复的楼层数，对方会收到通知；不填则回复楼主", "Floor being replied to; that author is notified"}},
		},
		run: apiReply,
	},
	{
		name: "update_thread", method: http.MethodPatch, path: "/threads/{thread_id}", scopes: []string{forum.ScopeModerate}, shared: true,
		doc: bi{"置顶、锁定、加精一个主题，更换标签，或将其移到其他版块，只需填写要修改的项目。修改标题和正文请用 edit_post 修改 1 楼。", "Pin, lock, feature, tag or move a thread. Send only what changes. To change its title or body, use edit_post on floor 1."},
		params: []apiParam{
			pThread,
			{name: "pinned", kind: kindBool, doc: bi{"置顶", "Pinned"}},
			{name: "locked", kind: kindBool, doc: bi{"锁定，锁定后不能回复", "Locked: no more replies"}},
			{name: "slow", kind: kindInt, doc: bi{"慢速模式：每位用户两次回复之间的间隔分钟数，最多 1440，0 表示关闭", "Slow mode: minutes each member has to wait between replies here, up to 1440; 0 turns it off"}},
			{name: "lock_at", kind: kindString, doc: bi{"到达此时间后自动锁定，格式为 2026-12-26T15:00:00+08:00；空值表示取消已设定的时间", "Lock it automatically at this time, like 2026-12-26T15:00:00+08:00; empty cancels the timer"}},
			{name: "unlock_at", kind: kindString, doc: bi{"立即锁定，到达此时间后自动解锁", "Lock it now and unlock it automatically at this time"}},
			{name: "featured", kind: kindBool, doc: bi{"精华", "Featured"}},
			pTag(bi{"更换的标签（填写标签名），空值表示移除", "Change its tag (by name); empty removes it"}),
			{name: "board", kind: kindString, doc: bi{"目标版块：slug 或编号。目标版块有同名标签时保留，没有则移除", "Move to this board: slug or ID. The tag is kept only if that board has one with the same name"}},
		},
		run: apiUpdateThread,
	},
	{
		name: "move_posts", method: http.MethodPost, path: "/threads/{thread_id}/move", scopes: []string{forum.ScopeModerate}, shared: true,
		doc: bi{"移动若干楼层：填写 to 表示移到已有主题的末尾，不填则按 title 和 board 拆分为新主题。原处保留一行“已移至何处”的说明，其他楼层号不变，移回时恢复到原位。1 楼不能单独移动。返回目标主题。", "Move replies out of a thread: with to, they go to the end of that thread; without it, title and board make a new one. A line stays behind saying where they went, other floors keep their numbers, and moving them back puts them where they were. Floor 1 can't be moved on its own. Returns the destination thread."},
		params: []apiParam{
			pThread,
			{name: "floors", kind: kindString, required: true, doc: bi{"楼层数，例如 3, 5-8；20- 表示 20 楼到最后", "Floor numbers, like 3, 5-8; 20- is from 20 to the end"}},
			{name: "to", kind: kindInt, doc: bi{"目标主题（编号）", "Thread ID to move them to"}},
			{name: "title", kind: kindString, doc: bi{"新主题的标题", "Title of the new thread"}},
			{name: "board", kind: kindString, doc: bi{"新主题所属版块：slug 或编号，不填则为原版块", "Board for the new thread: slug or ID; the current board by default"}},
		},
		run: apiMovePosts,
	},
	{
		name: "upload_image", method: http.MethodPost, path: "/images", scopes: []string{forum.ScopePost, forum.ScopeCard}, file: true,
		doc: bi{
			"上传一张图片：JPG、PNG、GIF 或 WebP。请求不是 JSON，图片文件放在 multipart 表单的 file 中（或直接作为请求体）。会清除拍摄地点等信息，过大的图片会缩小。将返回的 markdown 写入主题、回帖的正文即可显示，楼中楼不支持图片；url 为完整地址，可用于其他位置。大小上限（MB）见 GET /me 中的 image_max_mb，0 表示本站已关闭上传。每个令牌或应用平均 5 秒一张，可连续上传 10 张，24 小时最多 200 张。",
			"Upload an image: JPG, PNG, GIF or WebP. The body is not JSON: send the file as the file field of a multipart form, or as the raw request body. Location and other metadata are removed and very large images are scaled down. Put the returned markdown in the body of a thread or reply to show it; comments can't hold images. url is the full address for use elsewhere. image_max_mb in GET /me is the size limit in MB, 0 when uploads are turned off. Each token or app gets one image every 5 seconds on average, 10 in a row and 200 in 24 hours.",
		},
		tool: bi{
			"上传图片。工具无法直接传输文件，因此返回一条 10 分钟内有效的上传命令：请在能够运行命令且存有图片文件的电脑上运行，并将 photo.jpg 替换为图片的路径，多张图片可以使用同一条命令。每上传一张会返回一段 markdown，写入主题、回帖的正文即可显示，楼中楼不支持图片。仅支持 JPG、PNG、GIF、WebP。如果无法运行命令，则不能上传，可在正文中用 ![](https://…) 引用网络图片地址。",
			"Upload images. A tool call can't carry a file, so this returns an upload command that works for 10 minutes. Run it on a machine that has the image, replacing photo.jpg with its path; the same command works for several images. Each upload returns a piece of markdown to put in the body of a thread or reply; comments can't hold images. JPG, PNG, GIF and WebP only. If you can't run commands, use ![](https://…) with an image that is already on the web.",
		},
		run: apiUploadImage,
	},
	{
		name: "delete_thread", method: http.MethodDelete, path: "/threads/{thread_id}", scopes: []string{forum.ScopePost, forum.ScopeModerate}, destroys: true, shared: true,
		doc:    bi{"删除整个主题。可用 restore_thread 恢复。删除他人的主题须有版务权限。", "Delete a whole thread. restore_thread brings it back. Other people's threads need the moderation permission."},
		params: []apiParam{pThread, pReason},
		run: func(s *Server, c *apiCall) (any, error) {
			t, err := s.svc.ThreadFor(c.ctx, c.num("thread_id", 0), c.viewer())
			if err != nil {
				return nil, err
			}
			who, err := c.owns(t.AuthorID)
			if err != nil {
				return nil, err
			}
			if _, err := s.svc.DeleteThread(c.ctx, who, t.ID, c.str("reason")); err != nil {
				return nil, err
			}
			return okJSON{OK: true}, nil
		},
	},
	{
		name: "restore_thread", method: http.MethodPost, path: "/threads/{thread_id}/restore", scopes: []string{forum.ScopeModerate}, shared: true,
		doc:    bi{"恢复被删除的主题。", "Restore a deleted thread."},
		params: []apiParam{pThread},
		run: func(s *Server, c *apiCall) (any, error) {
			if _, err := s.svc.RestoreThread(c.ctx, c.me, c.num("thread_id", 0)); err != nil {
				return nil, err
			}
			return s.apiThread(c, c.num("thread_id", 0))
		},
	},
	{
		name: "edit_post", method: http.MethodPatch, path: "/posts/{post_id}", scopes: []string{forum.ScopePost, forum.ScopeModerate}, shared: true,
		doc: bi{"修改一层楼的正文；修改 1 楼时还可修改主题标题。修改前的内容保留在编辑历史中。修改他人的内容须有版务权限。", "Edit a post's body, or also the thread title when it is floor 1. The old version stays in the edit history. Other people's posts need the moderation permission."},
		params: []apiParam{
			pPost,
			{name: "body", kind: kindString, doc: bi{"新的正文（全文），Markdown；不填则不修改", "New full body, in Markdown; unchanged if omitted"}},
			{name: "title", kind: kindString, doc: bi{"新标题，仅 1 楼可修改", "New title, only for floor 1"}},
		},
		run: apiEditPost,
	},
	{
		name: "delete_post", method: http.MethodDelete, path: "/posts/{post_id}", scopes: []string{forum.ScopePost, forum.ScopeModerate}, destroys: true, shared: true,
		doc:    bi{"删除一层楼，删除 1 楼即删除整个主题。可用 restore_post 恢复。删除他人的内容须有版务权限。", "Delete a post; deleting floor 1 deletes the whole thread. restore_post brings it back. Other people's posts need the moderation permission."},
		params: []apiParam{pPost, pReason},
		run: func(s *Server, c *apiCall) (any, error) {
			p, _, err := s.svc.PostFor(c.ctx, c.num("post_id", 0), c.viewer())
			if err != nil {
				return nil, err
			}
			who, err := c.owns(p.AuthorID)
			if err != nil {
				return nil, err
			}
			if _, _, err := s.svc.DeletePost(c.ctx, who, p.ID, c.str("reason")); err != nil {
				return nil, err
			}
			return okJSON{OK: true}, nil
		},
	},
	{
		name: "restore_post", method: http.MethodPost, path: "/posts/{post_id}/restore", scopes: []string{forum.ScopeModerate}, shared: true,
		doc:    bi{"恢复被删除的楼层。", "Restore a deleted post."},
		params: []apiParam{pPost},
		run: func(s *Server, c *apiCall) (any, error) {
			p, _, err := s.svc.RestorePost(c.ctx, c.me, c.num("post_id", 0))
			if err != nil {
				return nil, err
			}
			return s.apiPost(c, p.ID)
		},
	},
	{
		name: "list_comments", method: http.MethodGet, path: "/posts/{post_id}/comments",
		doc:    bi{"查看一层楼下方的楼中楼（该楼层下的单行短评论），先发布的在前，每页 20 条，total 为总数。匿名主题不显示作者。", "List the comments under a post (one-line replies attached to it), oldest first, 20 per page; total counts them all. Anonymous threads have no author names."},
		params: []apiParam{pPost, pPage},
		run:    apiListComments,
	},
	{
		name: "create_comment", method: http.MethodPost, path: "/posts/{post_id}/comments", scopes: []string{forum.ScopePost}, post: true,
		doc: bi{"在一层楼下方发布一条楼中楼，该楼层的作者会收到通知。发布后不能修改，只能删除。", "Comment under a post. The post's author is notified. A comment can't be edited, only deleted."},
		params: []apiParam{
			pPost,
			{name: "body", kind: kindString, required: true, doc: bi{"内容，最多 500 个字，仅一行（换行会变为空格），支持加粗、链接等行内 Markdown 和 @", "What to say: one line (line breaks become spaces), up to 500 characters. Inline Markdown and @mentions work"}},
			{name: "reply_to_comment", kind: kindInt, doc: bi{"回复该楼层下的某条楼中楼（填写其编号），对方会收到通知；不填则直接评论该楼层", "Comment ID being replied to, under the same post; its author is notified. Omit it to comment on the post itself"}},
		},
		run: apiCreateComment,
	},
	{
		name: "delete_comment", method: http.MethodDelete, path: "/comments/{comment_id}", scopes: []string{forum.ScopePost, forum.ScopeModerate}, destroys: true,
		doc:    bi{"删除一条楼中楼，删除后无法恢复。删除他人的内容须有版务权限。", "Delete a comment. It can't be restored. Other people's comments need the moderation permission."},
		params: []apiParam{{name: "comment_id", kind: kindInt, required: true, doc: bi{"楼中楼的编号，见 list_comments", "Comment ID, from list_comments"}}},
		run: func(s *Server, c *apiCall) (any, error) {
			x, err := s.svc.Comment(c.ctx, c.num("comment_id", 0))
			if err != nil {
				return nil, err
			}
			if _, _, err := s.svc.PostFor(c.ctx, x.PostID, c.viewer()); err != nil { // 看不到的和没有一样说
				return nil, err
			}
			who, err := c.owns(x.AuthorID)
			if err != nil {
				return nil, err
			}
			if _, err := s.svc.DeleteComment(c.ctx, who, x.ID); err != nil {
				return nil, err
			}
			return okJSON{OK: true}, nil
		},
	},
	{
		name: "add_reaction", method: http.MethodPost, path: "/posts/{post_id}/reactions", scopes: []string{forum.ScopePost},
		doc:    bi{"为一层楼添加一个表情，使用发帖时的名字。重复添加不会取消。返回该楼层当前的表情。", "React to a post, under the name you post as. Reacting twice with the same one changes nothing. Returns the post's reactions."},
		params: []apiParam{pPost, pEmoji},
		run:    func(s *Server, c *apiCall) (any, error) { return s.apiReact(c, true) },
	},
	{
		name: "remove_reaction", method: http.MethodDelete, path: "/posts/{post_id}/reactions/{emoji}", scopes: []string{forum.ScopePost},
		doc:    bi{"取消自己添加的一个表情，未添加过也视为成功。返回该楼层当前的表情。", "Take back your reaction; fine if there was none. Returns the post's reactions."},
		params: []apiParam{pPost, pEmoji},
		run:    func(s *Server, c *apiCall) (any, error) { return s.apiReact(c, false) },
	},
	{
		name: "list_reports", method: http.MethodGet, path: "/reports", scopes: []string{forum.ScopeModerate},
		doc: bi{"列出尚未处理的举报：所在楼层、举报次数和理由，不包含举报人。处理方法：删除该楼层（举报随之处理完毕），或用 dismiss_reports 忽略。hidden 表示论坛已暂时隐藏（由 AI 审查隐藏，或举报人数达到设定值），其他用户无法查看：删除即为确认，忽略则恢复显示。", "List open reports: which post, how many times, and why. Reporters are not named. Either delete the post, which resolves them, or call dismiss_reports. hidden means the forum has hidden the post for now (the AI spam check did, or enough people reported it): deleting confirms it, dismissing puts it back."},
		run: apiListReports,
	},
	{
		name: "dismiss_reports", method: http.MethodPost, path: "/posts/{post_id}/dismiss-reports", scopes: []string{forum.ScopeModerate},
		doc:    bi{"忽略一层楼上所有尚未处理的举报，表示已查看且内容没有问题。已暂时隐藏的内容会恢复显示。", "Dismiss all open reports on a post: reviewed, nothing wrong. A post that was hidden for now is put back."},
		params: []apiParam{pPost},
		run: func(s *Server, c *apiCall) (any, error) {
			n, err := s.svc.DismissReports(c.ctx, c.me, c.num("post_id", 0))
			if err != nil {
				return nil, err
			}
			return map[string]int{"dismissed": n}, nil
		},
	},
}

// owns 检查能不能动 author 写的东西，返回以谁的身份去做：这个令牌发的，有发帖或者版务权限就行，算作者自己做的；
// 别人的要有版务权限，算令牌的主人做的。
func (c *apiCall) owns(author int) (*ent.User, error) {
	if author == c.as.ID {
		return c.as, nil
	}
	return c.me, c.need(forum.ScopeModerate)
}

// ---- 返回的东西 ----

type okJSON struct {
	OK bool `json:"ok"`
}

// created 包着刚建好的东西，状态码是 201（见 apiDo）。
type created struct{ v any }

type meJSON struct {
	User      string     `json:"user"`
	Role      string     `json:"role"`
	Token     string     `json:"token_name"`
	PostsAs   string     `json:"posts_as"`
	PostsAsID int        `json:"posts_as_id"` // 和别处的 author_id 比，看是不是自己发的
	Scopes    []string   `json:"scopes"`
	ExpiresAt *time.Time `json:"expires_at"`
	ImageMax  int        `json:"image_max_mb"` // 一张图片最大多少 MB，0 是不能传
	Site      string     `json:"site"`
	URL       string     `json:"url"`
	App       *appJSON   `json:"app,omitempty"` // 来的是外接应用时才有
}

type sectionJSON struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Position int    `json:"position"`
}

type boardJSON struct {
	ID          int      `json:"id"`
	Slug        string   `json:"slug"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	URL         string   `json:"url"`
	Color       string   `json:"color"`
	Icon        string   `json:"icon"`
	SectionID   int      `json:"section_id"`
	Position    int      `json:"position"`
	View        string   `json:"view_access"`
	Thread      string   `json:"thread_access"`
	Reply       string   `json:"reply_access"`
	MinLevel    int      `json:"min_level"`
	MinDays     int      `json:"min_days"`
	Anonymous   bool     `json:"anonymous"`
	Help        bool     `json:"help"`
	ReplyToView bool     `json:"reply_to_view"`
	Trade       bool     `json:"trade"`
	Tags        []string `json:"tags"`
	TagRequired bool     `json:"tag_required"`
	Threads     int      `json:"threads"`
}

type boardsJSON struct {
	Sections []sectionJSON `json:"sections"`
	Boards   []boardJSON   `json:"boards"`
}

type threadJSON struct {
	ID         int        `json:"id"`
	Title      string     `json:"title"`
	URL        string     `json:"url"`
	Board      string     `json:"board"`
	Tag        string     `json:"tag,omitempty"`
	Author     string     `json:"author,omitempty"`    // 匿名主题不写
	AuthorID   int        `json:"author_id,omitempty"` // 匿名主题、注销了的人不写
	Anonymous  bool       `json:"anonymous,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	LastPostAt time.Time  `json:"last_post_at"`
	Replies    int        `json:"replies"`
	Views      int        `json:"views"` // 看过多少次，升级以前的帖子数不全时是 0
	Reactions  int        `json:"reactions"`
	Pinned     bool       `json:"pinned"`
	Locked     bool       `json:"locked"`
	Slow       int        `json:"slow,omitempty"`      // 慢速模式：每个人隔几分钟才能再回，没开时不写
	LockAt     string     `json:"lock_at,omitempty"`   // 什么时候自动锁上
	UnlockAt   string     `json:"unlock_at,omitempty"` // 什么时候自动解开
	Featured   bool       `json:"featured"`
	Help       string     `json:"help,omitempty"` // open、solved、closed，不是求助帖时不写
	Poll       bool       `json:"poll,omitempty"`
	BumpedAt   *time.Time `json:"bumped_at,omitempty"`   // 楼主上次拿道具顶上去的时间，列表里还标着"顶"时才写
	TitleColor string     `json:"title_color,omitempty"` // 标题的颜色（forum.Tints 里的一种），没有、到期了不写
	Deleted    bool       `json:"deleted,omitempty"`
}

type postJSON struct {
	ID        int        `json:"id"`
	Floor     int        `json:"floor"`
	Title     string     `json:"title,omitempty"` // 主题标题，只有 1 楼写
	URL       string     `json:"url"`
	Author    string     `json:"author,omitempty"`    // 匿名主题不写
	AuthorID  int        `json:"author_id,omitempty"` // 匿名主题、注销了的人不写
	ByOP      bool       `json:"by_op,omitempty"`     // 楼主写的
	ReplyTo   int        `json:"reply_to_floor,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	EditedAt  *time.Time `json:"edited_at,omitempty"`
	Deleted   bool       `json:"deleted,omitempty"`
	Purged    bool       `json:"purged,omitempty"`        // 彻底删除了，内容没了，恢复不了
	MovedTo   int        `json:"moved_to_post,omitempty"` // 这里是空位：楼层移到别的主题去了，这是它现在的编号
	Body      string     `json:"body"`

	Reactions []reactionJSON `json:"reactions"` // 点过的才列出来，没人点是空的
	Comments  int            `json:"comments"`  // 下面有几条楼中楼
}

// reactionJSON 是一层楼上一种表情有几个。谁点的不说，网页上也看不到。
type reactionJSON struct {
	Emoji string `json:"emoji"`
	Name  string `json:"name"`
	Count int    `json:"count"`
	Mine  bool   `json:"mine"`
}

type reactionsJSON struct {
	Reactions []reactionJSON `json:"reactions"`
}

type commentJSON struct {
	ID        int       `json:"id"`
	Post      int       `json:"post_id"`
	URL       string    `json:"url"`
	Author    string    `json:"author,omitempty"`          // 匿名主题不写
	AuthorID  int       `json:"author_id,omitempty"`       // 匿名主题、注销了的人不写
	ByOP      bool      `json:"by_op,omitempty"`           // 楼主写的
	ReplyTo   string    `json:"reply_to_author,omitempty"` // 回复的是谁；匿名主题不写
	CreatedAt time.Time `json:"created_at"`
	Body      string    `json:"body"`
}

type commentsJSON struct {
	Comments []commentJSON `json:"comments"`
	Total    int           `json:"total"`
	Page     int           `json:"page"`
	Pages    int           `json:"pages"`
}

type threadsJSON struct {
	Threads []threadJSON `json:"threads"`
	Page    int          `json:"page"`
	More    bool         `json:"has_more"`
}

type threadPageJSON struct {
	Thread threadJSON `json:"thread"`
	Posts  []postJSON `json:"posts"`
	Page   int        `json:"page"`
	Pages  int        `json:"pages"`
}

// newThreadJSON 是刚发出去的主题。
type newThreadJSON struct {
	Thread threadJSON `json:"thread"`
	Post   int        `json:"post_id"` // 1 楼的编号，改标题和正文用
}

type searchHit struct {
	Thread threadJSON `json:"thread"`
	Post   postJSON   `json:"post"`
}

type searchJSON struct {
	Results []searchHit `json:"results"`
	Page    int         `json:"page"`
	More    bool        `json:"has_more"`
}

type memberPostsJSON struct {
	Member  int         `json:"member_id"`
	Results []searchHit `json:"results"`
	Total   int         `json:"total"`
	Page    int         `json:"page"`
	Pages   int         `json:"pages"`
}

type reportJSON struct {
	Thread  threadJSON     `json:"thread"`
	Post    postJSON       `json:"post"`
	Reasons map[string]int `json:"reasons"`           // 理由 → 几次
	Notes   []string       `json:"notes,omitempty"`   // 举报的人补充的话
	Hidden  bool           `json:"hidden,omitempty"`  // 先藏起来了，等版主决定
	AINote  string         `json:"ai_note,omitempty"` // AI 说的理由
}

type reportsJSON struct {
	Reports []reportJSON `json:"reports"`
}

// heldJSON 说明帖子压下来等审核了，还没发出去，状态码是 202。
type heldJSON struct {
	Held    bool   `json:"held"`
	Message string `json:"message"`
}

func sectionOf(x *ent.Section) sectionJSON {
	return sectionJSON{ID: x.ID, Name: x.Name, Position: x.Position}
}

func (s *Server) boardOf(c *apiCall, b *ent.Board) boardJSON {
	ts := forum.TagsOf(b)
	tags := make([]string, len(ts.List))
	for i, t := range ts.List {
		tags[i] = t.Name
	}
	return boardJSON{
		Tags: tags, TagRequired: ts.Must,
		ID: b.ID, Slug: b.Slug, Name: b.Name, Description: b.Description, URL: s.absURL(c.r, "/b/"+b.Slug), Color: b.Color, Icon: cmp.Or(b.Icon, iconAuto),
		SectionID: b.SectionID, Position: b.Position,
		View: string(b.ViewAccess), Thread: string(b.ThreadAccess), Reply: string(b.ReplyAccess), MinLevel: b.MinLevel, MinDays: b.MinDays,
		Anonymous: b.Anonymous, Help: b.Help, ReplyToView: b.ReplyToView, Trade: b.Trade, Threads: b.ThreadCount,
	}
}

// absURL 是站内地址的完整写法。
func (s *Server) absURL(r *http.Request, path string) string {
	site, _ := s.siteURL(r)
	return strings.TrimRight(site, "/") + path
}

// authorOf 是作者的名字和编号。匿名主题里不说是谁：接口拿到的东西会去到别处，不能把真名带出去。
// 注销了的人不给编号：都叫"已注销用户"，给了编号就能把他写了哪几层连起来。
func authorOf(c *apiCall, t *ent.Thread, u *ent.User) (string, int) {
	switch {
	case t.Anonymous || u == nil:
		return "", 0
	case forum.IsDeleted(u):
		return i18n.T(c.ctx, "user.gone"), 0
	}
	return u.Username, u.ID
}

func (s *Server) threadOf(c *apiCall, t *ent.Thread) threadJSON {
	out := threadJSON{
		ID: t.ID, Title: t.Title, URL: s.absURL(c.r, "/t/"+strconv.Itoa(t.ID)), Anonymous: t.Anonymous,
		CreatedAt: t.CreatedAt, LastPostAt: forum.LastReplyAt(t), Replies: t.ReplyCount, Views: forum.ViewsOf(t), Reactions: t.ReactionCount,
		Pinned: t.Pinned, Locked: t.Locked, Featured: t.FeaturedAt != nil, Poll: t.IsPoll, Deleted: t.DeletedAt != nil,
		Help: map[int]string{forum.HelpOpen: "open", forum.HelpSolved: "solved", forum.HelpClosed: "closed"}[t.Help],
	}
	out.Author, out.AuthorID = authorOf(c, t, t.Edges.Author)
	if out.TitleColor = forum.TintOf(t, s.svc.Now()); forum.Bumped(t, s.svc.Now()) {
		out.BumpedAt = t.BumpedAt
	}
	out.Slow = int(forum.SlowGap(t, s.svc.Now()) / time.Minute)
	if t.TurnAt != nil {
		if at := t.TurnAt.UTC().Format(time.RFC3339); t.Locked {
			out.UnlockAt = at
		} else {
			out.LockAt = at
		}
	}
	if t.Edges.Board != nil {
		out.Board = t.Edges.Board.Slug
	}
	if tag, ok := forum.TagOf(t); ok {
		out.Tag = tag.Name
	}
	return out
}

func (s *Server) postOf(c *apiCall, t *ent.Thread, p *ent.Post) postJSON {
	out := postJSON{
		ID: p.ID, Floor: p.Floor, URL: s.absURL(c.r, views.FloorURL(t.ID, p.Floor)), ByOP: p.AuthorID == t.AuthorID,
		CreatedAt: p.CreatedAt, EditedAt: p.EditedAt, Deleted: p.DeletedAt != nil, Body: p.Body, Reactions: []reactionJSON{},
	}
	out.Author, out.AuthorID = authorOf(c, t, p.Edges.Author)
	if p.Floor == 1 {
		out.Title = t.Title
	}
	switch {
	case p.PurgedAt != nil:
		out.Body, out.Purged = "", true
	case !c.guest():
	case p.DeletedAt != nil: // 和网页上一样，只说这层删了
		out.Body = ""
	case markdown.HasReplyOnly(p.BodyHTML) && forum.ReplyOnlyOn(t) && p.AuthorID != c.viewerID() && t.AuthorID != c.viewerID():
		out.Body = markdown.MaskReplyOnly(p.Body)
	}
	if out.Body != "" && s.svc.AnyVeiled() {
		_, srcs, vs := s.svc.VeiledIn(p.BodyHTML)
		for i, src := range srcs {
			if !forum.CanUnveil(c.viewer(), t, p, vs[i]) {
				out.Body = hidePic(out.Body, src, i18n.T(c.ctx, views.VeilText(vs[i])))
			}
		}
	}
	if p.ReplyToFloor != nil {
		out.ReplyTo = *p.ReplyToFloor
	}
	if p.MovedTo != nil {
		out.MovedTo = *p.MovedTo
	}
	return out
}

// tally 给 n 层楼写上每种表情有几个、下面有几条楼中楼，一次查完；at 给出第 i 层。
// 删掉的不写：楼层没了，下面的楼中楼也跟着看不到了。
func (s *Server) tally(c *apiCall, n int, at func(i int) *postJSON) error {
	var ids []int
	for i := range n {
		if p := at(i); !p.Deleted {
			ids = append(ids, p.ID)
		}
	}
	rx, err := s.svc.ReactionSummary(c.ctx, ids, c.as.ID)
	if err != nil {
		return err
	}
	cs, err := s.svc.CommentCounts(c.ctx, ids)
	if err != nil {
		return err
	}
	for i := range n {
		p := at(i)
		p.Reactions, p.Comments = reactionsOf(rx[p.ID]), cs[p.ID]
	}
	return nil
}

func reactionsOf(rs []forum.ReactionCount) []reactionJSON {
	out := make([]reactionJSON, len(rs))
	for i, r := range rs {
		out[i] = reactionJSON{Emoji: r.Emoji, Name: r.Key, Count: r.Count, Mine: r.Mine}
	}
	return out
}

// commentOf 是一条楼中楼，x 要带着作者和回复的人。
func (s *Server) commentOf(c *apiCall, t *ent.Thread, p *ent.Post, x *ent.Comment) commentJSON {
	out := commentJSON{
		ID: x.ID, Post: p.ID, URL: s.absURL(c.r, views.CommentURL(t.ID, p.Floor, x.ID)),
		ByOP: x.AuthorID == t.AuthorID, CreatedAt: x.CreatedAt, Body: x.Body,
	}
	out.Author, out.AuthorID = authorOf(c, t, x.Edges.Author)
	out.ReplyTo, _ = authorOf(c, t, x.Edges.ReplyToUser)
	return out
}

// fillThreads 把这些楼层带着的主题换成齐全的（版块、作者、看过多少次都有），一次查完。
func (s *Server) fillThreads(c *apiCall, ps []*ent.Post) error {
	if len(ps) == 0 {
		return nil
	}
	ids := make([]int, len(ps))
	for i, p := range ps {
		ids[i] = p.ThreadID
	}
	ts, err := s.svc.DB().Thread.Query().Where(thread.IDIn(ids...)).WithBoard().WithAuthor().WithView().All(c.ctx)
	if err != nil {
		return err
	}
	at := make(map[int]*ent.Thread, len(ts))
	for _, t := range ts {
		at[t.ID] = t
	}
	for _, p := range ps {
		p.Edges.Thread = at[p.ThreadID]
	}
	return nil
}

// hitsOf 是一串来自不同主题的楼层，每层带着它的主题，正文太长的截短。
func (s *Server) hitsOf(c *apiCall, ps []*ent.Post) ([]searchHit, error) {
	if err := s.fillThreads(c, ps); err != nil {
		return nil, err
	}
	out := make([]searchHit, len(ps))
	for i, p := range ps {
		t := p.Edges.Thread
		out[i] = searchHit{Thread: s.threadOf(c, t), Post: s.postOf(c, t, p)}
		out[i].Post.Body = clip(out[i].Post.Body, 500)
	}
	return out, s.tally(c, len(out), func(i int) *postJSON { return &out[i].Post })
}

// apiThread 重新读一遍主题再返回，改完以后用。
func (s *Server) apiThread(c *apiCall, id int) (any, error) {
	t, err := s.svc.ThreadFor(c.ctx, id, c.viewer())
	if err != nil {
		return nil, err
	}
	return s.threadOf(c, t), nil
}

// apiPost 重新读一遍楼层再返回。
func (s *Server) apiPost(c *apiCall, id int) (any, error) {
	p, t, err := s.svc.PostFor(c.ctx, id, c.viewer())
	if err != nil {
		return nil, err
	}
	if p.Edges.Author == nil {
		if p.Edges.Author, err = p.QueryAuthor().Only(c.ctx); err != nil {
			return nil, err
		}
	}
	out := s.postOf(c, t, p)
	if err := s.tally(c, 1, func(int) *postJSON { return &out }); err != nil {
		return nil, err
	}
	return out, nil
}

// apiLivePost 是 post_id 参数说的那层楼和它的主题，删掉的当作没有：楼中楼和表情跟着楼层，楼层删了就都看不到了。
func (s *Server) apiLivePost(c *apiCall) (*ent.Post, *ent.Thread, error) {
	p, t, err := s.svc.PostFor(c.ctx, c.num("post_id", 0), c.viewer())
	if err == nil && (p.DeletedAt != nil || t.DeletedAt != nil) {
		err = forum.ErrNotFound
	}
	return p, t, err
}

// boardArg 找到 name 参数说的版块：slug 或者编号。没填时返回 nil。
func (s *Server) boardArg(c *apiCall, name string) (*ent.Board, error) {
	v := strings.TrimSpace(c.str(name))
	if v == "" {
		return nil, nil
	}
	b, err := s.svc.BoardBySlug(c.ctx, strings.ToLower(v))
	if errors.Is(err, forum.ErrNotFound) {
		if id, aerr := strconv.Atoi(v); aerr == nil {
			b, err = s.svc.Board(c.ctx, id)
		}
	}
	if errors.Is(err, forum.ErrNotFound) {
		// 站长删掉的版块，机器人里还写着老的 slug：算挪去的那个。
		if b, err = s.svc.GoneBoard(c.ctx, strings.ToLower(v), c.me); err == nil && b == nil {
			return nil, forum.FormError{name: "api.err.board"}
		}
	}
	return b, err
}

// boardSeen 和 boardArg 一样，看帖、发帖的接口用：看不到的版块和没有这个版块一样说。
func (s *Server) boardSeen(c *apiCall, name string) (*ent.Board, error) {
	b, err := s.boardArg(c, name)
	if err == nil && b != nil && c.guest() && !s.svc.CanView(c.viewer(), b) {
		return nil, forum.FormError{name: "api.err.board"}
	}
	return b, err
}

// memberArg 找到 member 参数说的人：编号，或者名字。名字可以全是数字，所以只有数字的当编号，前面加了 @ 的一定是名字。
// 机器人账号也算（程序要查自己发过什么），注销了的当作没有。
func (s *Server) memberArg(c *apiCall) (*ent.User, error) {
	v := strings.TrimSpace(c.str("member"))
	if v == "" || strings.Trim(v, "0123456789") != "" {
		return s.svc.UserByName(c.ctx, strings.TrimPrefix(v, "@"))
	}
	id, err := strconv.Atoi(v)
	if err != nil {
		return nil, forum.ErrNotFound
	}
	u, err := s.svc.DB().User.Get(c.ctx, id)
	if ent.IsNotFound(err) || err == nil && forum.IsDeleted(u) {
		return nil, forum.ErrNotFound
	}
	return u, err
}

// tagArg 找到 tag 参数说的标签，返回编号；没填时是 0。b 是在哪个版块里找。
func tagArg(c *apiCall, b *ent.Board) (int, error) {
	if strings.TrimSpace(c.str("tag")) == "" {
		return 0, nil
	}
	if b == nil {
		return 0, forum.FormError{"tag": "api.err.tag_board"}
	}
	t, ok := forum.TagsOf(b).Named(c.str("tag"))
	if !ok {
		return 0, forum.FormError{"tag": "api.err.tag"}
	}
	return t.ID, nil
}

// boardTagsInput 是给了 tags、tag_required 参数时要改成的标签，都没给时是空的（不改）。b 是现在的版块，新建时是空的。
func boardTagsInput(c *apiCall, b *ent.Board) *forum.TagsInput {
	if !c.has("tags") && !c.has("tag_required") {
		return nil
	}
	cur := forum.TagsOf(b)
	in := &forum.TagsInput{Must: c.on("tag_required", cur.Must), List: cur.List}
	if c.has("tags") {
		in.List = nil
		for _, name := range c.list("tags") {
			in.List = append(in.List, forum.BoardTag{Name: name})
		}
	}
	return in
}

// ---- 每件事 ----

func apiWhoami(s *Server, c *apiCall) (any, error) {
	scopes := forum.TokenScopes(c.tok)
	if scopes == nil {
		scopes = []string{}
	}
	return meJSON{
		User: c.me.Username, Role: string(c.me.Role), Token: c.tok.Name, PostsAs: c.as.Username, PostsAsID: c.as.ID, Scopes: scopes, ExpiresAt: c.tok.ExpiresAt,
		ImageMax: max(s.ext().cfg.UploadMaxMB, 0), Site: s.siteName(c.r), URL: s.absURL(c.r, "/"), App: appOf(c.app),
	}, nil
}

func apiListBoards(s *Server, c *apiCall) (any, error) {
	secs, err := s.svc.Sections(c.ctx)
	if err != nil {
		return nil, err
	}
	bs, err := s.svc.Boards(c.ctx)
	if err != nil {
		return nil, err
	}
	if c.guest() { // 看不到的版块不列，只剩这种版块的分区也不列
		all := bs
		bs = slices.DeleteFunc(slices.Clone(bs), func(b *ent.Board) bool { return !s.svc.CanView(c.viewer(), b) })
		in := func(bs []*ent.Board, id int) bool {
			return slices.ContainsFunc(bs, func(b *ent.Board) bool { return b.SectionID == id })
		}
		secs = slices.DeleteFunc(secs, func(x *ent.Section) bool { return in(all, x.ID) && !in(bs, x.ID) })
	}
	out := boardsJSON{Sections: []sectionJSON{}, Boards: []boardJSON{}}
	for _, x := range secs {
		out.Sections = append(out.Sections, sectionOf(x))
	}
	for _, b := range bs {
		out.Boards = append(out.Boards, s.boardOf(c, b))
	}
	return out, nil
}

// boardForm 把给了的参数盖到 f 上，没给的不动。
func boardForm(c *apiCall, f views.BoardForm) views.BoardForm {
	text := func(name string, v *string) {
		if c.has(name) {
			*v = c.str(name)
		}
	}
	text("name", &f.Name)
	text("description", &f.Description)
	text("color", &f.Color)
	text("icon", &f.Icon)
	text("view_access", &f.View)
	text("thread_access", &f.Thread)
	text("reply_access", &f.Reply)
	f.Section = c.num("section_id", f.Section)
	f.Position = c.num("position", f.Position)
	f.MinLevel = c.num("min_level", f.MinLevel)
	f.MinDays = c.num("min_days", f.MinDays)
	f.Anonymous = c.on("anonymous", f.Anonymous)
	f.Help = c.on("help", f.Help)
	f.ReplyToView = c.on("reply_to_view", f.ReplyToView)
	f.Trade = c.on("trade", f.Trade)
	return f
}

func apiCreateBoard(s *Server, c *apiCall) (any, error) {
	bs, err := s.svc.Boards(c.ctx)
	if err != nil {
		return nil, err
	}
	last := 0
	for _, b := range bs {
		last = max(last, b.Position)
	}
	f := boardForm(c, views.BoardForm{Color: "ink", Position: last + 10})
	f.Slug = c.str("slug")
	in := boardInput(f)
	in.Tags = boardTagsInput(c, nil)
	b, err := s.svc.CreateBoardIn(forum.By(c.ctx, c.me), in)
	if err != nil {
		return nil, err
	}
	return created{s.boardOf(c, b)}, nil
}

func apiUpdateBoard(s *Server, c *apiCall) (any, error) {
	b, err := s.boardArg(c, "board")
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, forum.ErrNotFound
	}
	in := boardInput(boardForm(c, boardFormOf(b)))
	in.Tags = boardTagsInput(c, b)
	if b, err = s.svc.UpdateBoard(forum.By(c.ctx, c.me), b.ID, in); err != nil {
		return nil, err
	}
	return s.boardOf(c, b), nil
}

func apiListThreads(s *Server, c *apiCall) (any, error) {
	b, err := s.boardSeen(c, "board")
	if err != nil {
		return nil, err
	}
	o := forum.ListOptions{Sort: forum.SortActive, Page: clampPage(c.num("page", 1)), Viewer: c.viewerID()}
	if b != nil {
		o.BoardID = b.ID
	}
	if o.Tag, err = tagArg(c, b); err != nil {
		return nil, err
	}
	if c.has("sort") {
		o.Sort = forum.ParseSort(c.str("sort"))
	}
	ts, more, err := s.svc.ListThreads(c.ctx, o)
	if err != nil {
		return nil, err
	}
	out := threadsJSON{Threads: []threadJSON{}, Page: o.Page, More: more}
	for _, t := range ts {
		out.Threads = append(out.Threads, s.threadOf(c, t))
	}
	return out, nil
}

func apiSearch(s *Server, c *apiCall) (any, error) {
	b, err := s.boardSeen(c, "board")
	if err != nil {
		return nil, err
	}
	if !s.allowMe(s.searchLimit, c.r) {
		return nil, rateError()
	}
	o := forum.SearchOptions{Query: c.str("q"), TitleOnly: c.on("title_only", false), Page: clampPage(c.num("page", 1)), Viewer: c.viewerID()}
	if b != nil {
		o.BoardID = b.ID
	}
	if len(forum.SearchTerms(o.Query)) == 0 {
		return nil, forum.FormError{"q": "api.err.required"}
	}
	ctx, cancel := context.WithTimeout(c.ctx, searchTimeout)
	defer cancel()
	ps, _, more, err := s.svc.Search(ctx, o)
	if err != nil {
		if ctx.Err() != nil && c.ctx.Err() == nil {
			return nil, &apiError{status: http.StatusServiceUnavailable, code: "slow", key: "search.slow"}
		}
		return nil, err
	}
	hits, err := s.hitsOf(c, ps)
	if err != nil {
		return nil, err
	}
	return searchJSON{Results: hits, Page: o.Page, More: more}, nil
}

func apiMemberPosts(s *Server, c *apiCall) (any, error) {
	u, err := s.memberArg(c)
	if err != nil {
		return nil, err
	}
	o := forum.UserPostsOptions{UserID: u.ID, Viewer: c.viewerID(), Page: clampPage(c.num("page", 1)), Only: c.str("only")}
	ps, total, err := s.svc.UserPosts(c.ctx, o)
	if err != nil {
		return nil, err
	}
	hits, err := s.hitsOf(c, ps)
	if err != nil {
		return nil, err
	}
	return memberPostsJSON{Member: u.ID, Results: hits, Total: total, Page: o.Page, Pages: max(1, (total+forum.UserPostsPerPage-1)/forum.UserPostsPerPage)}, nil
}

// clip 把太长的文字截到 n 个字。
func clip(v string, n int) string {
	if r := []rune(v); len(r) > n {
		return string(r[:n]) + "…"
	}
	return v
}

func apiGetThread(s *Server, c *apiCall) (any, error) {
	t, err := s.svc.ThreadFor(c.ctx, c.num("thread_id", 0), c.viewer())
	if err != nil {
		return nil, err
	}
	out := threadPageJSON{Thread: s.threadOf(c, t), Posts: []postJSON{}, Page: clampPage(c.num("page", 1)), Pages: forum.Pages(t)}
	ps, err := s.svc.Posts(c.ctx, t, out.Page)
	if err != nil {
		return nil, err
	}
	for _, p := range ps {
		out.Posts = append(out.Posts, s.postOf(c, t, p))
	}
	if err := s.tally(c, len(out.Posts), func(i int) *postJSON { return &out.Posts[i] }); err != nil {
		return nil, err
	}
	return out, nil
}

// held 把"压下来等审核"换成说明；不是这种情况返回 false。
func held(c *apiCall, err error) (any, bool) {
	if !errors.Is(err, forum.ErrHeld) {
		return nil, false
	}
	return heldJSON{Held: true, Message: i18n.T(c.ctx, "api.held")}, true
}

func apiCreateThread(s *Server, c *apiCall) (any, error) {
	b, err := s.boardSeen(c, "board")
	if err != nil {
		return nil, err
	}
	in := forum.ThreadInput{Title: c.str("title"), Body: c.str("body")}
	if b != nil {
		in.BoardID = b.ID
	}
	if in.Tag, err = tagArg(c, b); err != nil {
		return nil, err
	}
	if c.on("help", false) {
		in.Help = &forum.HelpInput{}
	}
	if c.has("poll_options") || c.has("poll_question") {
		in.Poll = &forum.PollInput{Question: c.str("poll_question"), Options: forum.PollLines(strings.Join(c.list("poll_options"), "\n")), MaxChoices: c.num("poll_max_choices", 1), Days: c.num("poll_days", 0)}
	}
	t, err := s.svc.CreateThreadIn(c.ctx, c.as, in)
	if out, ok := held(c, err); ok {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	p, err := s.svc.PostAt(c.ctx, t.ID, 1)
	if err != nil {
		return nil, err
	}
	if t, err = s.svc.ThreadFor(c.ctx, t.ID, c.viewer()); err != nil {
		return nil, err
	}
	return created{newThreadJSON{Thread: s.threadOf(c, t), Post: p.ID}}, nil
}

func apiReply(s *Server, c *apiCall) (any, error) {
	p, err := s.svc.Reply(c.ctx, c.as, c.num("thread_id", 0), c.str("body"), c.num("reply_to_floor", 0))
	if out, ok := held(c, err); ok {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	out, err := s.apiPost(c, p.ID)
	if err != nil {
		return nil, err
	}
	return created{out}, nil
}

func apiListComments(s *Server, c *apiCall) (any, error) {
	p, t, err := s.apiLivePost(c)
	if err != nil {
		return nil, err
	}
	page := clampPage(c.num("page", 1))
	cs, total, got, err := s.svc.Comments(c.ctx, p.ID, page)
	if err != nil {
		return nil, err
	}
	if got != page {
		cs = nil // 翻过头了。网页上回到最后一页，这里给空的：一页页往后翻的程序靠它知道翻完了
	}
	out := commentsJSON{Comments: make([]commentJSON, len(cs)), Total: total, Page: page, Pages: forum.CommentPages(total)}
	for i, x := range cs {
		out.Comments[i] = s.commentOf(c, t, p, x)
	}
	return out, nil
}

func apiCreateComment(s *Server, c *apiCall) (any, error) {
	p, t, err := s.apiLivePost(c)
	if err != nil {
		return nil, err
	}
	to := c.num("reply_to_comment", 0)
	if c.has("reply_to_comment") {
		// 网页上回复的那条刚被删掉时，照样发出去，只是不写回复谁；接口要说清楚编号不对。
		if x, err := s.svc.Comment(c.ctx, to); errors.Is(err, forum.ErrNotFound) || err == nil && x.PostID != p.ID {
			return nil, forum.FormError{"reply_to_comment": "api.err.comment"}
		} else if err != nil {
			return nil, err
		}
	}
	x, err := s.svc.AddComment(c.ctx, c.as, p.ID, c.str("body"), to)
	if out, ok := held(c, err); ok {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	return created{s.commentOf(c, t, p, x)}, nil
}

// apiReact 点上或者取消一个表情，返回这层楼现在的表情。
func (s *Server) apiReact(c *apiCall, on bool) (any, error) {
	emoji := c.str("emoji")
	for _, k := range forum.ReactionKinds {
		if k.Key == emoji {
			emoji = k.Emoji
		}
	}
	p, err := s.svc.SetReaction(c.ctx, c.as, c.num("post_id", 0), emoji, on)
	if err != nil {
		return nil, err
	}
	rx, err := s.svc.ReactionSummary(c.ctx, []int{p.ID}, c.as.ID)
	if err != nil {
		return nil, err
	}
	return reactionsJSON{Reactions: reactionsOf(rx[p.ID])}, nil
}

func apiUpdateThread(s *Server, c *apiCall) (any, error) {
	id := c.num("thread_id", 0)
	t, err := s.svc.ThreadFor(c.ctx, id, c.viewer())
	if err != nil {
		return nil, err
	}
	b, err := s.boardArg(c, "board")
	if err != nil {
		return nil, err
	}
	at := t.Edges.Board // 改完以后在哪个版块
	if b != nil {
		at = b
	}
	tag, err := tagArg(c, at)
	if err != nil {
		return nil, err
	}
	// 移动最容易不成，先做它，免得做了一半。
	if b != nil {
		if _, err := s.svc.MoveThread(c.ctx, c.me, id, b.ID); err != nil {
			return nil, err
		}
	}
	if c.has("tag") {
		if _, err := s.svc.SetThreadTag(c.ctx, c.me, id, tag); err != nil {
			return nil, err
		}
	}
	if c.has("featured") {
		if t.DeletedAt != nil && c.on("featured", false) {
			return nil, &apiError{status: http.StatusConflict, code: "deleted", key: "api.err.deleted"}
		}
		if _, err := s.svc.SetFeatured(c.ctx, c.me, id, c.on("featured", false)); err != nil {
			return nil, err
		}
	}
	if c.has("pinned") {
		if _, err := s.svc.SetPinned(c.ctx, c.me, id, c.on("pinned", false)); err != nil {
			return nil, err
		}
	}
	if c.has("locked") {
		if _, err := s.svc.SetLocked(c.ctx, c.me, id, c.on("locked", false)); err != nil {
			return nil, err
		}
	}
	if c.has("slow") {
		if _, err := s.svc.SetSlow(c.ctx, c.me, id, c.num("slow", 0), time.Time{}); err != nil {
			return nil, err
		}
	}
	for _, name := range []string{"lock_at", "unlock_at"} {
		if !c.has(name) {
			continue
		}
		if err := s.apiLockTimer(c, id, name); err != nil {
			return nil, err
		}
	}
	return s.apiThread(c, id)
}

// apiLockTimer 定什么时候自动锁上（lock_at）或者解开（unlock_at），空的是取消。
func (s *Server) apiLockTimer(c *apiCall, id int, name string) error {
	v := strings.TrimSpace(c.str(name))
	if v == "" {
		_, err := s.svc.ClearTurn(c.ctx, c.me, id)
		return err
	}
	at, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return forum.FormError{name: "err.lock_time"}
	}
	if name == "lock_at" {
		_, err = s.svc.LockAt(c.ctx, c.me, id, at)
	} else {
		_, err = s.svc.LockUntil(c.ctx, c.me, id, at)
	}
	var fe forum.FormError
	if errors.As(err, &fe) && fe["at"] != "" {
		return forum.FormError{name: fe["at"]}
	}
	return err
}

func apiMovePosts(s *Server, c *apiCall) (any, error) {
	t, err := s.svc.ThreadFor(c.ctx, c.num("thread_id", 0), c.viewer())
	if err != nil {
		return nil, err
	}
	b, err := s.boardArg(c, "board")
	if err != nil {
		return nil, err
	}
	in := forum.MoveInput{To: c.num("to", 0), Title: c.str("title"), BoardID: t.BoardID}
	if b != nil {
		in.BoardID = b.ID
	}
	var ok bool
	if in.Floors, ok = forum.ParseFloors(c.str("floors"), t.ReplyCount+1); !ok {
		return nil, forum.FormError{"floors": "err.move_floors"}
	}
	to, _, err := s.svc.MovePosts(c.ctx, c.me, t.ID, in)
	if err != nil {
		return nil, err
	}
	return s.apiThread(c, to.ID)
}

func apiEditPost(s *Server, c *apiCall) (any, error) {
	p, t, err := s.svc.PostFor(c.ctx, c.num("post_id", 0), c.viewer())
	if err != nil {
		return nil, err
	}
	who, err := c.owns(p.AuthorID)
	if err != nil {
		return nil, err
	}
	if p.Floor != 1 && c.has("title") {
		return nil, forum.FormError{"title": "api.err.title_floor"}
	}
	title, body := t.Title, p.Body
	if c.has("title") {
		title = c.str("title")
	}
	if c.has("body") {
		body = c.str("body")
	}
	if _, err := s.svc.EditPost(c.ctx, who, p.ID, title, body); err != nil {
		return nil, err
	}
	return s.apiPost(c, p.ID)
}

func apiListReports(s *Server, c *apiCall) (any, error) {
	gs, err := s.svc.OpenReports(c.ctx, c.me, 50)
	if err != nil {
		return nil, err
	}
	ps := make([]*ent.Post, len(gs))
	for i, g := range gs {
		ps[i] = g.Post
	}
	if err := s.fillThreads(c, ps); err != nil {
		return nil, err
	}
	out := reportsJSON{Reports: []reportJSON{}}
	for _, g := range gs {
		t := g.Post.Edges.Thread
		x := reportJSON{Thread: s.threadOf(c, t), Post: s.postOf(c, t, g.Post), Reasons: map[string]int{}, Hidden: g.Hidden()}
		for _, rc := range g.Reasons() {
			x.Reasons[i18n.T(c.ctx, "report.reason."+string(rc.Reason))] = rc.Count
		}
		for _, r := range g.Reports {
			if r.Reason == report.ReasonAi {
				x.AINote = r.Note
			} else if n := strings.TrimSpace(reportNote(c.ctx, r)); n != "" && r.Reason != report.ReasonWords && !slices.Contains(x.Notes, n) {
				x.Notes = append(x.Notes, n)
			}
		}
		out.Reports = append(out.Reports, x)
	}
	if err := s.tally(c, len(out.Reports), func(i int) *postJSON { return &out.Reports[i].Post }); err != nil {
		return nil, err
	}
	return out, nil
}
