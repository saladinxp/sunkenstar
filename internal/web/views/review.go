package views

import (
	"context"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/heldpost"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// HeldListTarget 是主题页最后一页上放自己待审核回帖的列表，回帖被压下来时 HTMX 把占位卡追加到这里。
const HeldListTarget = "#held-posts"

// 审核队列里一张卡片处理完以后的样子。
const (
	HeldApproved = "approved"
	HeldRejected = "rejected"
	HeldGone     = "gone" // 已经没有了：别人处理了，或者作者撤回了
)

// HeldView 是作者自己看到的一条待审核（"我的待审核"、主题页最后的占位卡）。
type HeldView struct {
	Item  *ent.HeldPost // 回帖带着主题（"我的待审核"里）
	Board *ent.Board    // 新主题要发到的版块
	HTML  string        // 渲染好的正文（骰子还没掷）
	Me    *ent.User     // 作者，就是看的人
	To    *ent.User     // 楼中楼回复的是谁，没点"回复"、回复自己时为空（发出来以后也是这样显示）
}

// PendingData 是"我的待审核"页。
type PendingData struct {
	Items  []HeldView
	Hidden []*ent.AICheck // 发出来以后被 AI 先藏起来的，带着楼层、主题和版块
	Sent   bool           // 刚提交了一个新主题
}

// HeldCard 是审核队列里的一张卡片。
type HeldCard struct {
	Item   *ent.HeldPost     // 带着作者和主题（主题带着版块）
	Board  *ent.Board        // 现在算在哪个版块
	HTML   string            // 渲染好的正文（骰子还没掷）
	To     *forum.HeldTarget // 回的是谁、原话是什么，新主题和没写回复哪一楼的回帖没有
	Posts  int               // 作者发过几篇（主题和回帖，没删的）
	Now    time.Time
	Viewer *ent.User // 看的版主（"处理作者"按钮要看管不管得了）
	Error  string    // 通过、驳回不成时的原因，已经翻译好
	Reason string    // 驳回出错时保留填过的理由
	Done   string    // 处理完了：HeldApproved、HeldRejected、HeldGone
	URL    string    // 通过以后那层楼的地址
	Note   string    // 通过以后要让版主知道的一句话（作者星砂不够，悬赏少挂了）
}

// ReviewData 是审核队列页。
type ReviewData struct {
	Items    []HeldCard
	Page     int
	HasMore  bool
	Settings forum.ReviewSettings
	Done     string // 没开 JS 时处理完一条回到队列，上面说一声
}

// ReviewSettingsData 是后台的"先审后发"设置页。篇数、天数是表单里填的原样（出错时原样显示）。
type ReviewSettingsData struct {
	Mode    string
	Posts   string
	Days    string
	Flagged bool
	Saved   bool
	Errors  map[string]string
}

// modes 是上面那一排三种方式。
func (d ReviewSettingsData) modes(ctx context.Context) []figMode {
	var out []figMode
	for _, m := range forum.ReviewModes {
		out = append(out, figMode{m, i18n.T(ctx, "review.mode."+m), i18n.T(ctx, "review.mode."+m+"_desc")})
	}
	return out
}

func (d ReviewData) prevURL() string {
	if d.Page <= 1 {
		return ""
	}
	return "/admin/review?page=" + strconv.Itoa(d.Page-1)
}

func (d ReviewData) nextURL() string {
	if !d.HasMore {
		return ""
	}
	return "/admin/review?page=" + strconv.Itoa(d.Page+1)
}

func heldIsThread(h *ent.HeldPost) bool  { return h.Kind == heldpost.KindThread }
func heldIsComment(h *ent.HeldPost) bool { return h.Kind == heldpost.KindComment }
func heldRejected(h *ent.HeldPost) bool  { return h.Status == heldpost.StatusRejected }

func heldID(h *ent.HeldPost) string { return "held-" + itoa(h.ID) }

func heldApproveURL(id int) string  { return "/admin/review/" + itoa(id) + "/approve" }
func heldRejectURL(id int) string   { return "/admin/review/" + itoa(id) + "/reject" }
func heldWithdrawURL(id int) string { return "/pending/" + itoa(id) + "/withdraw" }

// heldThreadURL 是待审核的回帖所在的主题、楼中楼所在的那层楼，主题没带着时为空。
func heldThreadURL(h *ent.HeldPost) string {
	if h.ThreadID == nil {
		return ""
	}
	if heldIsComment(h) {
		return floorURL(*h.ThreadID, forum.HeldFloor(h))
	}
	return threadPageURL(*h.ThreadID, 1)
}

func heldThreadTitle(h *ent.HeldPost) string {
	if h.Edges.Thread != nil {
		return h.Edges.Thread.Title
	}
	return ""
}

// heldTargetText 是"回复 某某："后面的原话摘要：评论或者那层楼。
func heldTargetText(ctx context.Context, t *forum.HeldTarget) string {
	if t.To != nil {
		return commentExcerpt(ctx, t.To)
	}
	return replyExcerpt(ctx, t.Post)
}

func boardName(b *ent.Board) string {
	if b == nil {
		return ""
	}
	return b.Name
}

// heldJoined 是"注册 3 天"这样的话：作者注册了多久。
func heldJoined(ctx context.Context, u *ent.User, now time.Time) string {
	if u == nil {
		return ""
	}
	days := int(now.Sub(u.CreatedAt).Hours() / 24)
	if days < 1 {
		return i18n.T(ctx, "review.joined_today")
	}
	return i18n.T(ctx, "review.joined_days", days)
}

func heldPostsText(ctx context.Context, n int) string {
	if n == 0 {
		return i18n.T(ctx, "review.posts_zero")
	}
	return i18n.T(ctx, "review.posts", n)
}

// heldPollText 是附带的投票、竞猜给版主看的一行字：问题（没写时不说）和选项。
func heldPollText(ctx context.Context, h *ent.HeldPost) string {
	if p := forum.HeldPoll(h); p != nil {
		return choiceText(ctx, "review.poll", p.Question, p.Options)
	}
	if w := forum.HeldWager(h); w != nil {
		return choiceText(ctx, "review.wager", w.Question, w.Options)
	}
	return ""
}

func choiceText(ctx context.Context, key, q string, opts []string) string {
	s := strings.Join(opts, " / ")
	if q != "" {
		s = q + "：" + s
		if !i18n.Chinese(ctx) {
			s = strings.Replace(s, "：", ": ", 1)
		}
	}
	return i18n.T(ctx, key, s)
}

// heldStatusKey 是作者看到的状态：等待审核或者没通过。
func heldStatusKey(h *ent.HeldPost) string {
	if heldRejected(h) {
		return "held.status_rejected"
	}
	return "held.status_pending"
}

// heldWithdrawKey 是作者那边的按钮：还在等的叫"撤回"，驳回了的叫"删掉"。
func heldWithdrawKey(h *ent.HeldPost) string {
	if heldRejected(h) {
		return "held.delete"
	}
	return "held.withdraw"
}

func heldMeName(v HeldView) string {
	if v.Me != nil {
		return v.Me.Username
	}
	return ""
}

// modCount 是导航"版务"旁边的数字：待处理的举报加上待审核的帖子。
func (p Page) modCount() int { return p.OpenReports + p.HeldOpen }

// modCountTitle 是那个数字的说明：两种都有时分开说。
func modCountTitle(ctx context.Context, p Page) string {
	switch {
	case p.HeldOpen == 0:
		return i18n.T(ctx, "nav.reports_open", p.OpenReports)
	case p.OpenReports == 0:
		return i18n.T(ctx, "nav.held_open", p.HeldOpen)
	}
	return i18n.T(ctx, "nav.reports_open", p.OpenReports) + " · " + i18n.T(ctx, "nav.held_open", p.HeldOpen)
}

// heldBar 表示页头下面要不要提醒"有帖子没通过审核"（在"我的待审核"页上不用）。
func (p Page) heldBar() bool { return p.HeldUnseen > 0 && !p.onPending() }

func (p Page) onPending() bool { return strings.HasPrefix(p.Path, "/pending") }
