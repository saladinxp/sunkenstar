package forum

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/apitoken"
	"sunkenstar/internal/ent/attachment"
	"sunkenstar/internal/ent/block"
	"sunkenstar/internal/ent/bookmark"
	"sunkenstar/internal/ent/checkin"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/comment"
	"sunkenstar/internal/ent/conversation"
	"sunkenstar/internal/ent/draft"
	"sunkenstar/internal/ent/explog"
	"sunkenstar/internal/ent/follow"
	"sunkenstar/internal/ent/footprint"
	"sunkenstar/internal/ent/heldpost"
	"sunkenstar/internal/ent/identity"
	"sunkenstar/internal/ent/message"
	"sunkenstar/internal/ent/passkey"
	"sunkenstar/internal/ent/pollvote"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/reaction"
	"sunkenstar/internal/ent/session"
	"sunkenstar/internal/ent/shoporder"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/threadread"
	"sunkenstar/internal/ent/threadwatch"
	"sunkenstar/internal/ent/upload"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/ent/userbadge"
	"sunkenstar/internal/ent/wagerbet"
	"sunkenstar/internal/say"
)

// 导出个人数据：账号设置里点一下，下载一个 ZIP，里面是这个人在本站留下的所有东西（JSON），
// 加上他上传的附件和还存在本地的图片。只有他本人能导出自己的。

// ExportFiles 是导出的 ZIP 里的 JSON 文件，测试用它核对一个不少。
var ExportFiles = []string{
	"account.json", "threads.json", "posts.json", "comments.json", "held.json", "messages.json",
	"reactions.json", "votes.json", "bets.json", "bookmarks.json", "watches.json", "reads.json", "drafts.json", "following.json", "blocking.json",
	"checkins.json", "exp.json", "coins.json", "orders.json", "badges.json",
	"logins.json", "sessions.json", "footprints.json", "uploads.json", "files.json",
}

// OpenUpload 按上传记录的 key 打开本地存的图片和附件。图片不在本地（存在对象存储、图床）时返回 fs.ErrNotExist，
// 导出的 ZIP 里就只记它的地址。
type OpenUpload func(key string) (io.ReadCloser, error)

type exportAccount struct {
	ID            int        `json:"id"`
	Username      string     `json:"username"`
	OldNames      []string   `json:"old_names,omitempty"` // 改名以前用过的
	Email         string     `json:"email"`
	EmailVerified *bool      `json:"email_verified"`
	Role          string     `json:"role"`
	Bio           string     `json:"bio"`
	Title         string     `json:"title"`
	Exp           int        `json:"exp"`
	Level         int        `json:"level"`
	Coins         int        `json:"coins"`
	Frame         string     `json:"frame"`
	Avatar        string     `json:"avatar"` // 图片地址，没传过是空的
	CheckinTotal  int        `json:"checkin_total"`
	CheckinStreak int        `json:"checkin_streak"`
	DMOpen        bool       `json:"dm_open"`
	PicsHidden    bool       `json:"pics_hidden"` // 个人主页上的星图不给别人看
	NoticeMail    bool       `json:"notice_mail"`
	DigestMail    bool       `json:"digest_mail"`
	HasPassword   bool       `json:"has_password"`
	VIPUntil      *time.Time `json:"vip_until,omitempty"` // 会员到什么时候，没开通过是空的
	Restriction   string     `json:"restriction,omitempty"`
	RestrictUntil *time.Time `json:"restriction_until,omitempty"`
	RestrictWhy   string     `json:"restriction_reason,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	ExportedAt    time.Time  `json:"exported_at"`
}

type exportThread struct {
	ID        int        `json:"id"`
	Board     string     `json:"board"`
	Title     string     `json:"title"`
	Anonymous bool       `json:"anonymous,omitempty"`
	Replies   int        `json:"replies"`
	Video     string     `json:"video_url,omitempty"`
	Help      string     `json:"help,omitempty"`   // 求助帖：open 等着解决、solved 解决了、closed 结束了
	Bounty    int        `json:"bounty,omitempty"` // 挂着的或者已经发出去的悬赏
	CreatedAt time.Time  `json:"created_at"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
}

type exportPost struct {
	ID        int        `json:"id"`
	ThreadID  int        `json:"thread_id"`
	Thread    string     `json:"thread_title"`
	Floor     int        `json:"floor"`
	Body      string     `json:"body"`
	CreatedAt time.Time  `json:"created_at"`
	EditedAt  *time.Time `json:"edited_at,omitempty"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
}

type exportComment struct {
	ID        int        `json:"id"`
	PostID    int        `json:"post_id"`
	ThreadID  int        `json:"thread_id"`
	Body      string     `json:"body"`
	CreatedAt time.Time  `json:"created_at"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
}

// exportHeld 是还在等审核、或者被驳回了的帖子。
type exportHeld struct {
	Kind      string     `json:"kind"` // thread 或 reply
	Board     string     `json:"board,omitempty"`
	ThreadID  int        `json:"thread_id,omitempty"`
	Title     string     `json:"title,omitempty"`
	Body      string     `json:"body"`
	Status    string     `json:"status"` // pending 或 rejected
	Reason    string     `json:"reason,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	HandledAt *time.Time `json:"handled_at,omitempty"`
}

type exportConversation struct {
	With     string          `json:"with"`
	Messages []exportMessage `json:"messages"`
}

type exportMessage struct {
	From      string    `json:"from"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

type exportRef struct {
	ThreadID  int       `json:"thread_id,omitempty"`
	PostID    int       `json:"post_id,omitempty"`
	Floor     int       `json:"floor,omitempty"`
	User      string    `json:"user,omitempty"`
	Value     string    `json:"value,omitempty"`
	Amount    int       `json:"amount,omitempty"`
	CreatedAt time.Time `json:"created_at"`

	RemindAt   *time.Time `json:"remind_at,omitempty"` // 收藏的提醒定在什么时候，和写的备注
	RemindNote string     `json:"remind_note,omitempty"`
}

// exportOrder 是在商城换的一件。
type exportOrder struct {
	Name      string    `json:"name"`
	Price     int       `json:"price"`
	Days      int       `json:"days,omitempty"`      // 换的是会员时开通了几天，给标题上颜色时亮几天
	ThreadID  int       `json:"thread_id,omitempty"` // 道具用在哪个主题上
	Status    string    `json:"status"`
	Code      string    `json:"code,omitempty"`
	Input     string    `json:"input,omitempty"`
	Reply     string    `json:"reply,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type exportLedger struct {
	Amount    int       `json:"amount"`
	Balance   *int      `json:"balance,omitempty"`
	Reason    string    `json:"reason"`
	PostID    *int      `json:"post_id,omitempty"`
	Note      string    `json:"note,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type exportLogin struct {
	Kind      string     `json:"kind"` // passkey、phone、two_factor、api_token，或者第三方网站的名字
	Name      string     `json:"name"`
	IP        string     `json:"ip,omitempty"` // API 令牌上次在哪里用的
	CreatedAt time.Time  `json:"created_at"`
	LastUsed  *time.Time `json:"last_used_at,omitempty"`
}

type exportSession struct {
	IP        string    `json:"ip"`
	UserAgent string    `json:"user_agent"`
	CreatedAt time.Time `json:"created_at"`
	LastSeen  time.Time `json:"last_seen_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// exportFootprint 是哪天、在哪个浏览器和网络上登录过（见 same.go）。编号都打乱过，只能比一不一样。
type exportFootprint struct {
	Day       string    `json:"day"`
	Browser   string    `json:"browser"`
	Network   string    `json:"network,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	LastAt    time.Time `json:"last_at"`
}

type exportUpload struct {
	URL       string    `json:"url"`
	File      string    `json:"file,omitempty"` // ZIP 里的文件名，图片不在本地时为空
	Size      int       `json:"size"`
	Width     int       `json:"width"`
	Height    int       `json:"height"`
	CreatedAt time.Time `json:"created_at"`
}

type exportFile struct {
	Name      string    `json:"name"`
	URL       string    `json:"url"`
	File      string    `json:"file,omitempty"` // ZIP 里的文件名
	Size      int       `json:"size"`
	PostID    *int      `json:"post_id,omitempty"` // 写着它的那一层楼
	CreatedAt time.Time `json:"created_at"`
}

// exportDraft 是写到一半、没发出去的东西：new 是发新帖，reply 是在哪个主题里回帖，edit 是编辑哪层楼。
type exportDraft struct {
	Kind      string         `json:"kind"`
	ThreadID  *int           `json:"thread_id,omitempty"`
	PostID    *int           `json:"post_id,omitempty"`
	Fields    map[string]any `json:"fields"` // 输入框的名字 → 写了什么
	UpdatedAt time.Time      `json:"updated_at"`
}

// ExportData 把 u 的数据写成 ZIP。uploads 为 nil 时不带图片和附件。
// 数据是一张表一张表读的，不在一个事务里：导出的这一会儿又发了帖，可能这个文件里有、那个文件里没有，不要紧。
func (s *Service) ExportData(ctx context.Context, u *ent.User, w io.Writer, uploads OpenUpload) error {
	if u == nil {
		return ErrForbidden
	}
	db := s.db
	z := zip.NewWriter(w)
	now := s.Now()
	put := func(name string, v any) error {
		f, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: now})
		if err != nil {
			return err
		}
		enc := json.NewEncoder(f)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		return enc.Encode(v)
	}
	names := map[int]string{}
	nameOf := func(id int) string {
		if n, ok := names[id]; ok {
			return n
		}
		n := "?"
		if v, err := db.User.Query().Where(user.ID(id)).Select(user.FieldUsername).Only(ctx); err == nil {
			n = v.Username
		}
		names[id] = n
		return n
	}

	// 账号
	acc := exportAccount{
		ID: u.ID, Username: u.Username, Email: u.Email, EmailVerified: u.EmailVerified, Role: string(u.Role),
		Bio: u.Bio, Title: u.Title, Exp: u.Exp, Level: LevelOf(u.Exp).N, Coins: u.Coins, Frame: u.Frame, Avatar: u.Avatar,
		CheckinTotal: u.CheckinTotal, CheckinStreak: u.CheckinStreak, DMOpen: u.DmOpen, PicsHidden: u.PicsHidden, NoticeMail: u.NoticeMail, DigestMail: WantsDigest(u), HasPassword: u.PasswordHash != "", VIPUntil: u.VipUntil,
		CreatedAt: u.CreatedAt, ExportedAt: now,
	}
	var err error
	if acc.OldNames, err = s.OldNames(ctx, u.ID); err != nil {
		return err
	}
	if u.BanKind != nil {
		acc.Restriction, acc.RestrictUntil, acc.RestrictWhy = string(*u.BanKind), u.BanUntil, u.BanReason
	}
	if err := put("account.json", acc); err != nil {
		return err
	}

	// 主题
	ths, err := db.Thread.Query().Where(thread.AuthorID(u.ID), thread.PurgedAtIsNil()).WithBoard().Order(ent.Asc(thread.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	threads := make([]exportThread, 0, len(ths))
	for _, t := range ths {
		et := exportThread{ID: t.ID, Title: t.Title, Anonymous: t.Anonymous, Replies: t.ReplyCount, Video: t.VideoURL, Help: helpName(t.Help), Bounty: t.Bounty, CreatedAt: t.CreatedAt, DeletedAt: t.DeletedAt}
		if t.Edges.Board != nil {
			et.Board = t.Edges.Board.Name
		}
		threads = append(threads, et)
	}
	if err := put("threads.json", threads); err != nil {
		return err
	}

	// 楼层（1 楼就是主题的正文）
	ps, err := db.Post.Query().Where(post.AuthorID(u.ID), post.MovedToIsNil(), post.PurgedAtIsNil()).WithThread(func(q *ent.ThreadQuery) { q.Select(thread.FieldTitle) }).
		Order(ent.Asc(post.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	posts := make([]exportPost, 0, len(ps))
	for _, p := range ps {
		ep := exportPost{ID: p.ID, ThreadID: p.ThreadID, Floor: p.Floor, Body: p.Body, CreatedAt: p.CreatedAt, EditedAt: p.EditedAt, DeletedAt: p.DeletedAt}
		if p.Edges.Thread != nil {
			ep.Thread = p.Edges.Thread.Title
		}
		posts = append(posts, ep)
	}
	if err := put("posts.json", posts); err != nil {
		return err
	}

	// 楼中楼
	cs, err := db.Comment.Query().Where(comment.AuthorID(u.ID), comment.HasPostWith(post.PurgedAtIsNil())).WithPost(func(q *ent.PostQuery) { q.Select(post.FieldThreadID) }).
		Order(ent.Asc(comment.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	comments := make([]exportComment, 0, len(cs))
	for _, c := range cs {
		ec := exportComment{ID: c.ID, PostID: c.PostID, Body: c.Body, CreatedAt: c.CreatedAt, DeletedAt: c.DeletedAt}
		if c.Edges.Post != nil {
			ec.ThreadID = c.Edges.Post.ThreadID
		}
		comments = append(comments, ec)
	}
	if err := put("comments.json", comments); err != nil {
		return err
	}

	// 先审后发：还在等的和被驳回的
	hs, err := db.HeldPost.Query().Where(heldpost.AuthorID(u.ID)).Order(ent.Asc(heldpost.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	boards := map[int]string{}
	held := make([]exportHeld, 0, len(hs))
	for _, h := range hs {
		eh := exportHeld{Kind: string(h.Kind), Title: h.Title, Body: h.Body, Status: string(h.Status), Reason: h.Reason, CreatedAt: h.CreatedAt, HandledAt: h.HandledAt}
		if h.ThreadID != nil {
			eh.ThreadID = *h.ThreadID
		} else {
			if _, ok := boards[h.BoardID]; !ok {
				if b, err := db.Board.Get(ctx, h.BoardID); err == nil {
					boards[h.BoardID] = b.Name
				}
			}
			eh.Board = boards[h.BoardID]
		}
		held = append(held, eh)
	}
	if err := put("held.json", held); err != nil {
		return err
	}

	// 私信：他参与的每个对话，两边说的话都在（这是他看得到的对话）。他自己清空过的不算，
	// 全清空了的对话整个不导出，和他在站上看到的一样。
	convs, err := db.Conversation.Query().Where(conversation.Or(conversation.UserA(u.ID), conversation.UserB(u.ID))).
		Order(ent.Asc(conversation.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	dms := make([]exportConversation, 0, len(convs))
	for _, c := range convs {
		other := c.UserA
		if other == u.ID {
			other = c.UserB
		}
		ms, err := db.Message.Query().Where(message.ConversationID(c.ID), message.IDGT(ConvCleared(c, u.ID))).
			Order(ent.Asc(message.FieldID)).All(ctx)
		if err != nil {
			return err
		}
		if len(ms) == 0 {
			continue
		}
		ec := exportConversation{With: nameOf(other), Messages: make([]exportMessage, 0, len(ms))}
		for _, m := range ms {
			ec.Messages = append(ec.Messages, exportMessage{From: nameOf(m.SenderID), Body: m.Body, CreatedAt: m.CreatedAt})
		}
		dms = append(dms, ec)
	}
	if err := put("messages.json", dms); err != nil {
		return err
	}

	// 表态、投票、竞猜
	rs, err := db.Reaction.Query().Where(reaction.UserID(u.ID)).Order(ent.Asc(reaction.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	refs := make([]exportRef, 0, len(rs))
	for _, r := range rs {
		refs = append(refs, exportRef{PostID: r.PostID, Value: r.Emoji, CreatedAt: r.CreatedAt})
	}
	if err := put("reactions.json", refs); err != nil {
		return err
	}
	vs, err := db.PollVote.Query().Where(pollvote.UserID(u.ID)).WithOption(func(q *ent.PollOptionQuery) { q.WithPoll() }).
		Order(ent.Asc(pollvote.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	refs = make([]exportRef, 0, len(vs))
	for _, v := range vs {
		r := exportRef{CreatedAt: v.CreatedAt}
		if o := v.Edges.Option; o != nil {
			r.Value = o.Text
			if o.Edges.Poll != nil {
				r.ThreadID = o.Edges.Poll.ThreadID
			}
		}
		refs = append(refs, r)
	}
	if err := put("votes.json", refs); err != nil {
		return err
	}
	bs, err := db.WagerBet.Query().Where(wagerbet.UserID(u.ID)).WithOption(func(q *ent.WagerOptionQuery) { q.WithWager() }).
		Order(ent.Asc(wagerbet.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	refs = make([]exportRef, 0, len(bs))
	for _, b := range bs {
		r := exportRef{Amount: b.Amount, CreatedAt: b.CreatedAt}
		if o := b.Edges.Option; o != nil {
			r.Value = o.Text
			if o.Edges.Wager != nil {
				r.ThreadID = o.Edges.Wager.ThreadID
			}
		}
		refs = append(refs, r)
	}
	if err := put("bets.json", refs); err != nil {
		return err
	}

	// 收藏、关注的帖子、关注的人、屏蔽的人
	bms, err := db.Bookmark.Query().Where(bookmark.UserID(u.ID)).Order(ent.Asc(bookmark.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	refs = make([]exportRef, 0, len(bms))
	for _, b := range bms {
		refs = append(refs, exportRef{ThreadID: b.ThreadID, CreatedAt: b.CreatedAt, RemindAt: b.RemindAt, RemindNote: b.RemindNote})
	}
	if err := put("bookmarks.json", refs); err != nil {
		return err
	}
	ws, err := db.ThreadWatch.Query().Where(threadwatch.UserID(u.ID)).Order(ent.Asc(threadwatch.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	refs = make([]exportRef, 0, len(ws))
	for _, x := range ws {
		refs = append(refs, exportRef{ThreadID: x.ThreadID, CreatedAt: x.CreatedAt})
	}
	if err := put("watches.json", refs); err != nil {
		return err
	}
	rds, err := db.ThreadRead.Query().Where(threadread.UserID(u.ID)).Order(ent.Asc(threadread.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	refs = make([]exportRef, 0, len(rds))
	for _, x := range rds {
		refs = append(refs, exportRef{ThreadID: x.ThreadID, Floor: x.Floor, CreatedAt: x.ReadAt})
	}
	if err := put("reads.json", refs); err != nil {
		return err
	}
	// 没发出去的草稿
	dfs, err := db.Draft.Query().Where(draft.UserID(u.ID)).Order(ent.Asc(draft.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	drafts := make([]exportDraft, 0, len(dfs))
	for _, d := range dfs {
		x := exportDraft{UpdatedAt: d.UpdatedAt, Fields: map[string]any{}}
		var id int
		switch x.Kind, id, _ = ParseDraftKey(d.Key); x.Kind {
		case DraftReply:
			x.ThreadID = &id
		case DraftEdit:
			x.PostID = &id
		}
		st, err := draftState(d)
		if err != nil {
			return err
		}
		for _, f := range st.Fields {
			if f.Check {
				x.Fields[f.Name] = f.On
			} else {
				x.Fields[f.Name] = f.Text
			}
		}
		drafts = append(drafts, x)
	}
	if err := put("drafts.json", drafts); err != nil {
		return err
	}
	fs_, err := db.Follow.Query().Where(follow.FollowerID(u.ID)).Order(ent.Asc(follow.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	refs = make([]exportRef, 0, len(fs_))
	for _, f := range fs_ {
		refs = append(refs, exportRef{User: nameOf(f.FolloweeID), CreatedAt: f.CreatedAt})
	}
	if err := put("following.json", refs); err != nil {
		return err
	}
	bls, err := db.Block.Query().Where(block.UserID(u.ID)).Order(ent.Asc(block.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	refs = make([]exportRef, 0, len(bls))
	for _, b := range bls {
		refs = append(refs, exportRef{User: nameOf(b.BlockedID), CreatedAt: b.CreatedAt})
	}
	if err := put("blocking.json", refs); err != nil {
		return err
	}

	// 签到、经验、星砂、勋章
	cks, err := db.Checkin.Query().Where(checkin.UserID(u.ID)).Order(ent.Asc(checkin.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	refs = make([]exportRef, 0, len(cks))
	for _, c := range cks {
		refs = append(refs, exportRef{Value: c.Day, Amount: c.Exp, CreatedAt: c.CreatedAt})
	}
	if err := put("checkins.json", refs); err != nil {
		return err
	}
	els, err := db.ExpLog.Query().Where(explog.UserID(u.ID)).Order(ent.Asc(explog.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	ledger := make([]exportLedger, 0, len(els))
	for _, l := range els {
		ledger = append(ledger, exportLedger{Amount: l.Amount, Reason: string(l.Reason), PostID: l.PostID, CreatedAt: l.CreatedAt})
	}
	if err := put("exp.json", ledger); err != nil {
		return err
	}
	cls, err := db.CoinLog.Query().Where(coinlog.UserID(u.ID)).Order(ent.Asc(coinlog.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	ledger = make([]exportLedger, 0, len(cls))
	for _, l := range cls {
		bal := l.Balance
		ledger = append(ledger, exportLedger{Amount: l.Amount, Balance: &bal, Reason: string(l.Reason), PostID: l.PostID, Note: l.Note, CreatedAt: l.CreatedAt})
	}
	if err := put("coins.json", ledger); err != nil {
		return err
	}
	sos, err := db.ShopOrder.Query().Where(shoporder.UserID(u.ID)).Order(ent.Asc(shoporder.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	orders := make([]exportOrder, 0, len(sos))
	for _, o := range sos {
		orders = append(orders, exportOrder{Name: o.Name, Price: o.Price, Days: o.Days, ThreadID: o.ThreadID, Status: string(o.Status), Code: o.Code, Input: o.Input, Reply: o.Reply, CreatedAt: o.CreatedAt})
	}
	if err := put("orders.json", orders); err != nil {
		return err
	}
	bgs, err := db.UserBadge.Query().Where(userbadge.UserID(u.ID)).Order(ent.Asc(userbadge.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	find, err := s.badgeFinder(ctx, bgs)
	if err != nil {
		return err
	}
	refs = make([]exportRef, 0, len(bgs))
	for _, b := range bgs {
		r := exportRef{Value: b.Badge, CreatedAt: b.CreatedAt}
		if d, ok := find(b.Badge); ok && d.Site > 0 {
			r.Value = d.Name // 本站的勋章写名字，代号看不懂
		}
		if b.PostID != nil {
			r.PostID = *b.PostID
		}
		refs = append(refs, r)
	}
	if err := put("badges.json", refs); err != nil {
		return err
	}

	// 登录方式和会话（不导出令牌、Passkey 公钥这些凭据本身）
	logins := []exportLogin{}
	ids, err := db.Identity.Query().Where(identity.UserID(u.ID)).Order(ent.Asc(identity.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	for _, i := range ids {
		name := i.Login
		if i.Provider == Phone {
			name = i.Subject // 页面上打着码，自己的数据要给完整的号码
		}
		logins = append(logins, exportLogin{Kind: i.Provider, Name: name, CreatedAt: i.CreatedAt, LastUsed: i.LastUsedAt})
	}
	pks, err := db.Passkey.Query().Where(passkey.UserID(u.ID)).Order(ent.Asc(passkey.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	for _, p := range pks {
		logins = append(logins, exportLogin{Kind: "passkey", Name: p.Name, CreatedAt: p.CreatedAt, LastUsed: p.LastUsedAt})
	}
	if tf, err := s.TwoFactor(ctx, u.ID); err != nil {
		return err
	} else if tf != nil {
		logins = append(logins, exportLogin{Kind: "two_factor", CreatedAt: tf.Since})
	}
	toks, err := db.APIToken.Query().Where(apitoken.UserID(u.ID)).Order(ent.Asc(apitoken.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	for _, x := range toks {
		logins = append(logins, exportLogin{Kind: "api_token", Name: x.Name, IP: x.LastIP, CreatedAt: x.CreatedAt, LastUsed: x.LastUsedAt})
	}
	gs, err := s.Grants(ctx, u.ID)
	if err != nil {
		return err
	}
	for _, g := range gs {
		logins = append(logins, exportLogin{Kind: "app", Name: g.Edges.App.Name, CreatedAt: g.CreatedAt, LastUsed: &g.UsedAt})
	}
	if err := put("logins.json", logins); err != nil {
		return err
	}
	ss, err := db.Session.Query().Where(session.UserID(u.ID), session.ExpiresAtGT(now)).Order(ent.Asc(session.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	sessions := make([]exportSession, 0, len(ss))
	for _, x := range ss {
		sessions = append(sessions, exportSession{IP: x.IP, UserAgent: x.UserAgent, CreatedAt: x.CreatedAt, LastSeen: LastSeen(x), ExpiresAt: x.ExpiresAt})
	}
	if err := put("sessions.json", sessions); err != nil {
		return err
	}
	fs, err := db.Footprint.Query().Where(footprint.UserID(u.ID)).Order(ent.Asc(footprint.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	feet := make([]exportFootprint, 0, len(fs))
	for _, x := range fs {
		feet = append(feet, exportFootprint{Day: x.Day, Browser: x.Browser, Network: x.IP, CreatedAt: x.CreatedAt, LastAt: x.LastAt})
	}
	if err := put("footprints.json", feet); err != nil {
		return err
	}

	// 上传的图片：本地有的放进 uploads/ 目录。同一个文件传过两次的只放一份，附件也是。
	inZip := map[string]string{}
	pack := func(key string, at time.Time) (string, error) {
		if uploads == nil {
			return "", nil
		}
		if name, ok := inZip[key]; ok {
			return name, nil
		}
		name, err := exportImage(z, uploads, key, at)
		if err == nil {
			inZip[key] = name
		}
		return name, err
	}
	ups, err := db.Upload.Query().Where(upload.UserID(u.ID)).Order(ent.Asc(upload.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	list := make([]exportUpload, 0, len(ups))
	for _, x := range ups {
		eu := exportUpload{URL: x.URL, Size: x.Size, Width: x.Width, Height: x.Height, CreatedAt: x.CreatedAt}
		if eu.File, err = pack(x.Key, x.CreatedAt); err != nil {
			return err
		}
		list = append(list, eu)
	}
	if err := put("uploads.json", list); err != nil {
		return err
	}

	// 帖子里的附件，也在 uploads/ 目录。
	atts, err := db.Attachment.Query().Where(attachment.UserID(u.ID)).Order(ent.Asc(attachment.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	files := make([]exportFile, 0, len(atts))
	for _, x := range atts {
		ef := exportFile{Name: x.Name, URL: FileURL(x), Size: x.Size, PostID: x.PostID, CreatedAt: x.CreatedAt}
		if ef.File, err = pack(x.Key, x.CreatedAt); err != nil {
			return err
		}
		files = append(files, ef)
	}
	if err := put("files.json", files); err != nil {
		return err
	}
	return z.Close()
}

// exportImage 把一张本地图片或者一个附件原样（已经压缩过，不再压）放进 ZIP，返回 ZIP 里的文件名；不在本地时返回空串。
func exportImage(z *zip.Writer, open OpenUpload, key string, at time.Time) (string, error) {
	f, err := open(key)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", say.Errorf("读文件 %s：%w", key, err)
	}
	defer f.Close()
	name := "uploads/" + key
	w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, Modified: at})
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(w, f); err != nil {
		return "", err
	}
	return name, nil
}
