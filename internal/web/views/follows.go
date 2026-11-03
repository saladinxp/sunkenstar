package views

import (
	"context"
	"errors"
	"fmt"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// 关注主题、关注用户、屏蔽用户的页面小件。

// watchURL 是关注、取消关注一个主题的地址（POST，on=1 关注，on=0 取消）。
func watchURL(threadID int) string { return fmt.Sprintf("/t/%d/watch", threadID) }

// followURL、blockURL 是关注、屏蔽一个人的地址（POST，on=1 / on=0）。
func followURL(name string) string { return userURL(name) + "/follow" }
func blockURL(name string) string  { return userURL(name) + "/block" }

func watchLabel(ctx context.Context, on bool) string {
	if on {
		return i18n.T(ctx, "watch.on")
	}
	return i18n.T(ctx, "watch.add")
}

func watchTitle(ctx context.Context, on bool) string {
	if on {
		return i18n.T(ctx, "watch.remove")
	}
	return i18n.T(ctx, "watch.add_title")
}

// canWatch 表示帖子页显示"关注"按钮：登录了、不是楼主（楼主本来就收到每条回复的通知）。
// 删掉的主题只给已经关注的人留着"取消关注"。
func (v Viewer) canWatch(t *ent.Thread) bool {
	return v.User != nil && v.User.ID != t.AuthorID && (t.DeletedAt == nil || v.Watching)
}

// hides 表示 uid 发的楼层、楼中楼要折起来：看的人屏蔽了他，而且不是匿名主题
// （匿名帖里折起来就等于告诉他这层楼是谁写的）。
func (v Viewer) hides(t *ent.Thread, uid int) bool { return !t.Anonymous && v.Blocked[uid] }

// followingTab、followersTab 表示个人主页正在看关注的人、粉丝。
func (d UserData) followingTab() bool { return d.Tab == "following" }
func (d UserData) followersTab() bool { return d.Tab == "followers" }
func (d UserData) peopleTab() bool    { return d.followingTab() || d.followersTab() }

// peopleEmpty 是关注、粉丝名单空着时的话。
func (d UserData) peopleEmpty(ctx context.Context) string {
	switch {
	case d.followingTab() && d.IsSelf:
		return i18n.T(ctx, "follow.none_self")
	case d.followingTab():
		return i18n.T(ctx, "follow.none", d.Profile.Username)
	case d.IsSelf:
		return i18n.T(ctx, "follow.no_fans_self")
	}
	return i18n.T(ctx, "follow.no_fans", d.Profile.Username)
}

// peopleHeading 是名单上面的标题。
func (d UserData) peopleHeading(ctx context.Context) string {
	if d.followingTab() {
		return i18n.T(ctx, "follow.following_of", d.Profile.Username)
	}
	return i18n.T(ctx, "follow.followers_of", d.Profile.Username)
}

// FollowData 是个人主页上的关注按钮和人数（关注、取消关注以后 HTMX 一起换掉）。
type FollowData struct {
	Profile   *ent.User
	Followed  bool   // 看的人关注了他
	Following int    // 他关注了几个人
	Followers int    // 他有几个粉丝
	Err       string // 关注没成功时的文案键（HTMX 换按钮时显示在旁边）
}

// followData 从 UserData 里取出关注按钮要的东西。
func (d UserData) followData() FollowData {
	return FollowData{Profile: d.Profile, Followed: d.Followed, Following: d.Following, Followers: d.Followers}
}

// FollowErrKey 是关注、屏蔽出错时给人看的话。
func FollowErrKey(err error) string {
	switch {
	case errors.Is(err, forum.ErrBlocked):
		return "follow.err_blocked"
	case errors.Is(err, forum.ErrBlockedBy):
		return "follow.err_unavailable"
	case errors.Is(err, forum.ErrBlockStaff):
		return "block.err_staff"
	case errors.Is(err, forum.ErrBlockLimit):
		return "block.err_limit"
	}
	return ""
}

// watchNew 是关注的主题的新回复通知后面写的"N 条新回复"：从通知挂着的那一层到最新一层有几层（删掉的也算一层）。
// 别的通知返回 0。
func watchNew(n *ent.Notification) int {
	if n.Kind != notification.KindWatch || n.Edges.Post == nil || n.Edges.Post.Edges.Thread == nil {
		return 0
	}
	return max(n.Edges.Post.Edges.Thread.ReplyCount+1-n.Edges.Post.Floor+1, 0)
}
