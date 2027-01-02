package forum

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/explog"
	"sunkenstar/internal/ent/heldpost"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/markdown"
)

// Sort 是主题列表的排序方式。
type Sort string

const (
	SortHot      Sort = "hot"      // 热门：按热度
	SortActive   Sort = "active"   // 最新回复：按最后回复时间
	SortNew      Sort = "new"      // 新帖：按发帖时间
	SortFeatured Sort = "featured" // 精华：只有精华帖，按加精的时间
	SortFollow   Sort = "follow"   // 关注：关注的人发的主题和关注的主题，按最后回复时间（要登录）
	SortHelp     Sort = "help"     // 求助、待解决：还没解决的求助帖，按最后回复时间
	SortSolved   Sort = "solved"   // 求助、已解决：解决了的求助帖，刚解决的在前。没有自己的标签页，在"求助"里面切换
)

// Sorts 是页面上标签页的顺序（游客看到的）。
var Sorts = []Sort{SortHot, SortActive, SortNew, SortFeatured}

// SortsFor 是标签页：有求助帖的地方多一个"求助"，登录的人多一个"关注"。
func SortsFor(loggedIn, help bool) []Sort {
	out := slices.Clone(Sorts)
	if help {
		out = append(out, SortHelp)
	}
	if loggedIn {
		out = append(out, SortFollow)
	}
	return out
}

// ParseSort 解析排序参数，不认识的值当作热门。
func ParseSort(s string) Sort {
	switch Sort(s) {
	case SortActive, SortNew, SortFeatured, SortFollow, SortHelp, SortSolved:
		return Sort(s)
	}
	return SortHot
}

const (
	ThreadsPerPage = 30
	PostsPerPage   = 30
)

// ListOptions 是主题列表的查询条件。
type ListOptions struct {
	BoardID  int
	Tag      int // 只要这个标签的，和 BoardID 一起用；0 是不管（见 boardtags.go）
	AuthorID int
	Sort     Sort
	Page     int
	// HideAnon 不要匿名主题：别人看一个人的个人主页时用，免得匿名发的主题挂在他名下。
	HideAnon bool
	// Viewer 是看列表的人（游客为 0）：他看不到的版块里的主题不列出来（见 access.go）。Sort 是 SortFollow 时列出他关注的人发的主题（不算匿名的）和他关注的主题。
	Viewer int
	// Locked 是给不是会员的人看会员版块 BoardID 里有哪些主题：只给列标题的页面用，页面上不能带内容和图（见 vip.go）。
	Locked bool
	// Hide 是不想看到的作者（看的人屏蔽的人）。匿名主题不按这个藏，不然藏起来的那几个就露了身份。
	Hide []int
}

// ListThreads 返回一页主题，以及是否还有下一页。置顶帖排在前面（个人主页、"关注"、"精华"和"求助"除外）。
func (s *Service) ListThreads(ctx context.Context, o ListOptions) ([]*ent.Thread, bool, error) {
	if o.Page < 1 {
		o.Page = 1
	}
	scope, err := s.listScope(ctx, o)
	if err != nil {
		return nil, false, err
	}
	q := s.db.Thread.Query().Where(append(scope, thread.DeletedAtIsNil())...).WithBoard().WithAuthor().WithLastPoster().WithView()
	if o.BoardID != 0 {
		q = q.Where(thread.BoardID(o.BoardID))
	}
	if o.Tag != 0 {
		q = q.Where(tagIs(o.Tag))
	}
	if o.HideAnon {
		q = q.Where(thread.Anonymous(false))
	}
	if len(o.Hide) > 0 {
		q = q.Where(notBy(o.Hide))
	}
	if o.Sort == SortFollow {
		q = q.Where(followedBy(o.Viewer))
	}
	if o.Sort == SortFeatured {
		q = q.Where(thread.FeaturedAtNotNil())
	}
	if o.Sort == SortHelp {
		q = q.Where(helpIs(HelpOpen))
	}
	if o.Sort == SortSolved {
		q = q.Where(helpIs(HelpSolved))
	}
	if o.AuthorID != 0 {
		q = q.Where(thread.AuthorID(o.AuthorID))
	} else if o.Sort != SortFollow && o.Sort != SortFeatured && o.Sort != SortHelp && o.Sort != SortSolved {
		q = q.Order(thread.ByPinned(entsql.OrderDesc()))
	}
	switch o.Sort {
	case SortFeatured:
		q = q.Order(thread.ByFeaturedAt(entsql.OrderDesc()))
	case SortSolved:
		q = q.Order(thread.ByHelpAt(entsql.OrderDesc()))
	case SortActive:
		q = q.Order(thread.ByLastPostAt(entsql.OrderDesc()))
	case SortFollow, SortHelp:
		q = q.Order(byLastReply) // 拿道具顶的不算：花星砂不能占住求助的前排
	case SortNew:
		q = q.Order(thread.ByCreatedAt(entsql.OrderDesc()))
	default:
		q = q.Order(thread.ByHotScore(entsql.OrderDesc()))
	}
	threads, err := q.Order(thread.ByID(entsql.OrderDesc())).
		Offset((o.Page - 1) * ThreadsPerPage).
		Limit(ThreadsPerPage + 1).
		All(ctx)
	if err != nil {
		return nil, false, err
	}
	more := len(threads) > ThreadsPerPage
	if more {
		threads = threads[:ThreadsPerPage]
	}
	return threads, more, nil
}

// listScope 是列表里能有哪些版块的主题。
func (s *Service) listScope(ctx context.Context, o ListOptions) ([]predicate.Thread, error) {
	if o.AuthorID != 0 && o.AuthorID == o.Viewer {
		return s.ownScope(ctx, o.Viewer)
	}
	bs, err := s.hiddenBoards(ctx, o.Viewer)
	var hidden []int
	for _, b := range bs {
		if !(o.Locked && b.ID == o.BoardID && IsVIPBoard(b)) {
			hidden = append(hidden, b.ID)
		}
	}
	return outside(hidden), err
}

// notBy 是不要这几个人发的主题，匿名的照常要：不然少了哪几个就露了身份。
func notBy(users []int) predicate.Thread {
	return thread.Not(thread.And(thread.Anonymous(false), thread.AuthorIDIn(users...)))
}

// followedBy 是 viewer 关注的人发的主题（匿名的不算，不然就露出是谁了）和他关注的主题。
// 先从关注名单出发找出这些主题，再去取：写成"作者的粉丝里有他，或者关注的人里有他"的话，数据库会把所有主题看一遍。
func followedBy(viewer int) predicate.Thread {
	return func(s *entsql.Selector) {
		s.Where(entsql.P(func(b *entsql.Builder) {
			b.Ident(s.C(thread.FieldID)).WriteString(" IN (SELECT t.id FROM follows f JOIN threads t ON t.author_id = f.followee_id WHERE t.anonymous = ").
				Arg(false).WriteString(" AND f.follower_id = ").Arg(viewer).
				WriteString(" UNION SELECT w.thread_id FROM thread_watches w WHERE w.user_id = ").Arg(viewer).WriteString(")")
		}))
	}
}

// Thread 按 ID 取主题，带上版块和作者。
func (s *Service) Thread(ctx context.Context, id int) (*ent.Thread, error) {
	t, err := s.db.Thread.Query().Where(thread.ID(id)).WithBoard().WithAuthor().WithView().Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	return t, err
}

// Pages 返回主题的总页数。
func Pages(t *ent.Thread) int { return PageOfFloor(t.ReplyCount + 1) }

// PageOfFloor 返回某一层楼在第几页。
func PageOfFloor(floor int) int { return (floor-1)/PostsPerPage + 1 }

// Posts 返回主题某一页的楼层。楼层号是连续的，所以按楼层号范围查，能直接用上 (thread_id, floor) 索引。
func (s *Service) Posts(ctx context.Context, t *ent.Thread, page int) ([]*ent.Post, error) {
	return s.db.Post.Query().
		Where(
			post.ThreadID(t.ID),
			post.FloorGT((page-1)*PostsPerPage),
			post.FloorLTE(page*PostsPerPage),
		).
		WithAuthor().
		Order(post.ByFloor()).
		All(ctx)
}

// PostAt 返回主题里第 floor 层（带作者）。没有这一层或者已经删除时返回 ErrNotFound。
func (s *Service) PostAt(ctx context.Context, threadID, floor int) (*ent.Post, error) {
	p, err := s.db.Post.Query().
		Where(post.ThreadID(threadID), post.Floor(floor), post.DeletedAtIsNil()).
		WithAuthor().
		Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	return p, err
}

// FloorAuthor 是"只看某人"看的那个人：第 floor 层是谁写的（1 楼是楼主）。地址里写楼层号不写用户名：
// 匿名主题里不会露出是谁，改了名、换了代号的语言也还是同一个地址。
// 没有这一层时返回 ErrNotFound。注销了的人也是（楼主除外）：他们都叫"已注销用户"，不让人靠这个把谁写了哪几层连起来；
// 匿名主题里大家本来就有代号，不受影响。
func (s *Service) FloorAuthor(ctx context.Context, t *ent.Thread, floor int) (*ent.User, error) {
	if floor == 1 && t.Edges.Author != nil {
		return t.Edges.Author, nil
	}
	p, err := s.db.Post.Query().Where(post.ThreadID(t.ID), post.Floor(floor)).WithAuthor().Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	u := p.Edges.Author
	if u == nil || (IsDeleted(u) && !t.Anonymous && u.ID != t.AuthorID) {
		return nil, ErrNotFound
	}
	return u, nil
}

// postsBy 是一个人在主题里写的楼层。删掉的只有版主看得到（withDeleted），别人看只会多出一堆空位；
// 挪走以后留下的空位谁都不用看。
func postsBy(t *ent.Thread, userID int, withDeleted bool) []predicate.Post {
	where := []predicate.Post{post.ThreadID(t.ID), post.AuthorID(userID)}
	if withDeleted {
		return append(where, post.MovedToIsNil())
	}
	return append(where, post.DeletedAtIsNil())
}

// CountPostsBy 是 userID 在主题里写了几层楼。
func (s *Service) CountPostsBy(ctx context.Context, t *ent.Thread, userID int, withDeleted bool) (int, error) {
	return s.db.Post.Query().Where(postsBy(t, userID, withDeleted)...).Count(ctx)
}

// PostsBy 是 userID 在主题里写的楼层的第 page 页，从前往后。
func (s *Service) PostsBy(ctx context.Context, t *ent.Thread, userID, page int, withDeleted bool) ([]*ent.Post, error) {
	return s.db.Post.Query().
		Where(postsBy(t, userID, withDeleted)...).
		WithAuthor().
		Order(post.ByFloor()).
		Offset((page - 1) * PostsPerPage).
		Limit(PostsPerPage).
		All(ctx)
}

// PostsByAfter 是 userID 在第 after 层之后写的楼层，最多一页。实时提示"有新发言"时就地加载用。
func (s *Service) PostsByAfter(ctx context.Context, t *ent.Thread, userID, after int, withDeleted bool) ([]*ent.Post, error) {
	return s.db.Post.Query().
		Where(append(postsBy(t, userID, withDeleted), post.FloorGT(after))...).
		WithAuthor().
		Order(post.ByFloor()).
		Limit(PostsPerPage).
		All(ctx)
}

// ThreadPeople 是主题里发过言的人数，楼主也算，已删除的楼层不算。
func (s *Service) ThreadPeople(ctx context.Context, threadID int) (int, error) {
	ids, err := s.db.Post.Query().
		Where(post.ThreadID(threadID), post.DeletedAtIsNil()).
		Unique(true).
		Select(post.FieldAuthorID).
		Ints(ctx)
	return len(ids), err
}

// OPFloors 是楼主在这个主题里发过言的楼层（1 楼也算，已删除的不算），从小到大，最多 limit 个。
// 潮汐风格帖子页侧栏的"楼层深度尺"用它标出楼主说话的位置。
func (s *Service) OPFloors(ctx context.Context, t *ent.Thread, limit int) ([]int, error) {
	return s.db.Post.Query().
		Where(post.ThreadID(t.ID), post.AuthorID(t.AuthorID), post.DeletedAtIsNil()).
		Order(ent.Asc(post.FieldFloor)).
		Limit(limit).
		Select(post.FieldFloor).
		Ints(ctx)
}

// HotDays、HotLimit 是"本周热议"的范围：最近几天发的主题，取几个。
const (
	HotDays  = 7
	HotLimit = 5
)

// HotThreads 是"本周热议"：最近 HotDays 天发的主题里回复最多的 HotLimit 个，回复一样多时最近有人回的在前。
// 没人回过的不算，一个都没有时返回空。这份对谁都一样，只算谁都能看的版块。
func (s *Service) HotThreads(ctx context.Context) ([]*ent.Thread, error) {
	hidden, err := s.hiddenFrom(ctx, 0)
	if err != nil {
		return nil, err
	}
	since := s.Now().AddDate(0, 0, -HotDays)
	return s.db.Thread.Query().
		Where(append(outside(hidden), thread.DeletedAtIsNil(), thread.CreatedAtGTE(since), thread.ReplyCountGT(0))...).
		Order(thread.ByReplyCount(entsql.OrderDesc()), thread.ByLastPostAt(entsql.OrderDesc()), thread.ByID(entsql.OrderDesc())).
		Limit(HotLimit).
		All(ctx)
}

// CreateThread 发新帖：在一个事务里创建主题和 1 楼，并更新版块的帖子数。
func (s *Service) CreateThread(ctx context.Context, author *ent.User, boardID int, title, body string) (*ent.Thread, error) {
	return s.CreatePollThread(ctx, author, boardID, title, body, nil)
}

// CreatePollThread 发帖，poll 不为空时附带一个投票（投票帖）。投票填得不对时和标题、正文的错误一起返回。
func (s *Service) CreatePollThread(ctx context.Context, author *ent.User, boardID int, title, body string, poll *PollInput) (*ent.Thread, error) {
	return s.CreateThreadIn(ctx, author, ThreadInput{BoardID: boardID, Title: title, Body: body, Poll: poll})
}

// ThreadInput 是发帖时填的东西。
type ThreadInput struct {
	BoardID     int
	Title, Body string
	Poll        *PollInput  // 不为空时是投票帖
	Wager       *WagerInput // 不为空时是竞猜帖（和投票二选一）
	Help        *HelpInput  // 不为空时是求助帖（见 help.go）；求助版里发的都是，不填也算
	Tag         int         // 版块标签的编号，0 是没选（见 boardtags.go）
	// TopicDay 是从首页"今日话题"点进来发帖时带着的日期；是今天的话题时主题记下这个话题，否则不管它。
	TopicDay string
	NoPics   bool // 图不放进星图（见 pics.go）
}

// CreateThreadIn 发帖。投票或竞猜填得不对时和标题、正文的错误一起返回。
// 要先审后发时（见 review.go）存进待审核，返回 *HeldError（errors.Is(err, ErrHeld)）。
func (s *Service) CreateThreadIn(ctx context.Context, author *ent.User, in ThreadInput) (*ent.Thread, error) {
	return s.createThread(ctx, author, in, nil)
}

// createThread 是发帖和审核通过共用的部分。ap 不为空时是版主在通过一条待审核的帖子。
// 版块不让作者发主题、现在是休息时间时返回 *BoardDenied（见 access.go、hours.go）。
func (s *Service) createThread(ctx context.Context, author *ent.User, in ThreadInput, ap *approval) (*ent.Thread, error) {
	boardID, title, body, poll := in.BoardID, in.Title, in.Body, in.Poll
	if err := s.CheckWrite(author); err != nil {
		return nil, err
	}
	title = strings.Join(strings.Fields(title), " ")
	body = normalizeBody(body)
	fe := FormError{}
	if n := utf8.RuneCountInString(title); n < minTitle || n > maxTitle {
		fe["title"] = "err.title_length"
	}
	checkBody(fe, "body", body)
	dice := checkDice(fe, "body", body)
	if boardID == 0 {
		fe["board"] = "err.board_missing"
	}
	if poll != nil {
		poll.check(fe)
	}
	if in.Wager != nil {
		off, err := s.WagersOff(ctx)
		if err != nil {
			return nil, err
		}
		if off && ap != nil {
			in.Wager = nil // 送审以后竞猜才停用的：帖子照样放行，竞猜不要了
		} else if off {
			fe["wager_options"] = "err.wager_off"
		} else if poll != nil {
			fe["wager_options"] = "err.wager_and_poll"
		} else {
			in.Wager.check(fe, s.Now(), s.loc())
		}
	}
	if in.Help != nil {
		coins := -1
		if ap == nil {
			coins = author.Coins
		}
		in.Help.check(fe, coins)
	}
	ws := s.screen(ctx, author)
	ws.text(fe, "title", &title)
	ws.text(fe, "body", &body)
	if poll != nil {
		ws.text(fe, "poll_question", &poll.Question)
		ws.lines(fe, "poll_options", poll.Options)
	}
	if in.Wager != nil {
		ws.text(fe, "wager_question", &in.Wager.Question)
		ws.lines(fe, "wager_options", in.Wager.Options)
	}
	if len(fe) > 0 {
		return nil, fe
	}
	site, err := s.hoursNow(ctx, ap)
	if err != nil {
		return nil, err
	}
	// 版块在不在、让不让他发主题，过不去的不用压下来让人白等；事务里会再看一遍。
	tb, err := s.threadBoard(ctx, s.db, author, boardID, site)
	if err != nil {
		return nil, err
	}
	tag := in.Tag
	if ap == nil {
		if err := s.paceErr(ctx, author, writeThread); err != nil {
			return nil, err
		}
		if tag, err = pickTag(tb, tag); err != nil {
			return nil, err
		}
		if !tb.ReplyToView && markdown.WritesReplyOnly(body) {
			return nil, FormError{"body": "err.hide_off"}
		}
		held, err := s.wouldHold(ctx, author, ws.flagged())
		if err != nil {
			return nil, err
		}
		if held && !CanModerateBoard(author, boardID) {
			extra := heldExtra{Poll: poll, Wager: in.Wager, Help: in.Help, Tag: tag, TopicDay: in.TopicDay, NoPics: in.NoPics}
			return nil, s.hold(ctx, author, heldpost.KindThread, boardID, 0, title, body, extra, ws.flagged())
		}
	}
	check := false
	if ap == nil {
		if check, err = s.wouldCheck(ctx, author); err != nil {
			return nil, err
		}
	}
	watch, err := s.watchPics(ctx, author, ap != nil)
	if err != nil {
		return nil, err
	}
	rolls := s.rollDice(dice)
	r, err := render(ctx, s.db, body, rolls)
	if err != nil {
		return nil, err
	}
	topic, _ := s.topicFor(ctx, in.TopicDay)
	pic, pics := threadImage(body)

	var t *ent.Thread
	err = s.tx(ctx, func(tx *ent.Tx) error {
		if err := ap.claim(ctx, tx); err != nil {
			return err
		}
		if err := s.lockAuthor(ctx, tx, author); err != nil {
			return err
		}
		if err := s.lockBoard(ctx, tx, boardID); err != nil {
			return err
		}
		b, err := s.threadBoard(ctx, tx.Client(), author, boardID, site)
		if err != nil {
			return err
		}
		now := s.Now()
		help := 0
		if in.Help != nil || b.Help {
			help = HelpOpen
		}
		if _, ok := TagsOf(b).Find(tag); !ok {
			tag = 0 // 等审核的时候、就这一会儿里，站长把标签删掉了
		}
		t, err = tx.Thread.Create().
			SetTitle(title).SetBoardID(b.ID).SetAuthorID(author.ID).
			SetLastPostAt(now).SetLastPosterID(author.ID).
			SetHotScore(HotScore(0, 0, now, now)).
			SetVideoURL(markdown.FirstVideo(body)).
			SetImageURL(pic).SetImageCount(pics).SetImageTodo(imageTodo(pic)).
			SetIsPoll(poll != nil).
			SetIsWager(in.Wager != nil).
			SetHelp(help).SetTag(tag).
			SetTopicDay(topic.Day).SetTopic(topic.Text).
			SetAnonymous(b.Anonymous).
			SetCreatedAt(now).SetUpdatedAt(now).
			Save(ctx)
		if err != nil {
			return err
		}
		if t.Anonymous {
			if err := tx.AnonAlias.Create().SetThreadID(t.ID).SetUserID(author.ID).SetNumber(0).Exec(ctx); err != nil {
				return err
			}
		}
		if poll != nil {
			if err := s.createPoll(ctx, tx, t.ID, poll, now); err != nil {
				return err
			}
		}
		if in.Wager != nil {
			if err := s.createWager(ctx, tx, t.ID, in.Wager, now); err != nil {
				return err
			}
		}
		if t.VideoURL != "" || t.ImageTodo == ImageMake {
			s.emit(tx, Event{Kind: EventCover, ThreadID: t.ID})
		}
		s.emit(tx, Event{Kind: EventThread, ThreadID: t.ID, ActorID: author.ID})
		p, err := tx.Post.Create().
			SetThreadID(t.ID).SetAuthorID(author.ID).SetFloor(1).
			SetBody(body).SetBodyHTML(r.html).SetPicsOff(noPics(in.NoPics)).
			SetCreatedAt(now).SetUpdatedAt(now).
			Save(ctx)
		if err != nil {
			return err
		}
		if err := s.savePics(ctx, tx, p, b.ID, body, true); err != nil {
			return err
		}
		if err := saveRolls(ctx, tx, p.ID, rolls, now); err != nil {
			return err
		}
		if err := bindFiles(ctx, tx, p, author.ID, now); err != nil {
			return err
		}
		if in.Help != nil {
			got, err := s.newBounty(ctx, tx, t, p.ID, in.Help.Bounty, ap != nil, now)
			if err != nil {
				return err
			}
			if ap != nil && got < in.Help.Bounty {
				ap.want, ap.got = in.Help.Bounty, got
			}
		}
		if ap == nil {
			if err := s.autoReport(ctx, tx, p.ID, ws.flagged()); err != nil {
				return err
			}
		}
		if check && checksIn(author, b) {
			if err := s.queueCheck(ctx, tx, p); err != nil {
				return err
			}
		}
		if err := s.postBadges(ctx, tx, t, p, rolls, now); err != nil {
			return err
		}
		if err := s.approvalDone(ctx, tx, ap, t, p, 0, now); err != nil {
			return err
		}
		to := recipients{}
		for _, id := range r.mentions {
			to.add(id, notification.KindMention)
		}
		// 粉丝收到"发了新主题"。匿名主题不发，不然一发通知大家就知道是谁了。
		if !t.Anonymous {
			if err := addFollowers(ctx, tx, author.ID, to); err != nil {
				return err
			}
		}
		if err := s.notify(ctx, tx, author.ID, p.ID, t, now, to); err != nil {
			return err
		}
		if !t.Anonymous { // 匿名主题里不给经验，见 levels.go
			if err := s.grantExp(ctx, tx, author.ID, explog.ReasonThread, s.Points().ExpThread, p.ID, 0, now); err != nil {
				return err
			}
		}
		if err := tx.Board.UpdateOneID(b.ID).AddThreadCount(1).Exec(ctx); err != nil {
			return err
		}
		return watch.queue(ctx, s, tx, author, b, p)
	})
	return t, err
}

// Reply 回帖。主题锁定后只有版主能回，版块不让他回帖、现在是休息时间时返回 *BoardDenied（见 access.go、hours.go）。楼层号的分配：先锁住主题（见 locks.go），把 reply_count 加一，再用新值算楼层号，
// 不会出现重复楼层。
// 要先审后发时（见 review.go）存进待审核，返回 *HeldError（errors.Is(err, ErrHeld)）。
func (s *Service) Reply(ctx context.Context, author *ent.User, threadID int, body string, replyTo int) (*ent.Post, error) {
	return s.reply(ctx, author, threadID, body, ReplyInput{ReplyTo: replyTo}, nil)
}

// ReplyInput 是回帖时正文以外的东西。
type ReplyInput struct {
	ReplyTo int  // 回复哪层楼，0 是没有
	Solve   bool // 同时标为已解决，见 ReplySolve
	NoPics  bool // 图不放进星图（见 pics.go）
}

// ReplyIn 和 Reply 一样回帖，多几样可以选的。
func (s *Service) ReplyIn(ctx context.Context, author *ent.User, threadID int, body string, in ReplyInput) (*ent.Post, error) {
	return s.reply(ctx, author, threadID, body, in, nil)
}

// ReplySolve 和 Reply 一样回帖，同时把求助标为已解决，采纳的就是这层回复：版主来补上、楼主自己解决了的时候用。
// 不能这样标的时候（已经有人先标了、挂着悬赏而且有别人回过、不是楼主也不是版主）照常回帖，不标。
func (s *Service) ReplySolve(ctx context.Context, author *ent.User, threadID int, body string, replyTo int) (*ent.Post, error) {
	return s.reply(ctx, author, threadID, body, ReplyInput{ReplyTo: replyTo, Solve: true}, nil)
}

// reply 是回帖和审核通过共用的部分。ap 不为空时是版主在通过一条待审核的回帖。
func (s *Service) reply(ctx context.Context, author *ent.User, threadID int, body string, in ReplyInput, ap *approval) (*ent.Post, error) {
	replyTo, solve := in.ReplyTo, in.Solve
	if err := s.CheckWrite(author); err != nil {
		return nil, err
	}
	body = normalizeBody(body)
	fe := FormError{}
	checkBody(fe, "body", body)
	dice := checkDice(fe, "body", body)
	ws := s.screen(ctx, author)
	ws.text(fe, "body", &body)
	if len(fe) > 0 {
		return nil, fe
	}
	site, err := s.hoursNow(ctx, ap)
	if err != nil {
		return nil, err
	}
	if ap == nil {
		if err := s.paceErr(ctx, author, writeReply); err != nil {
			return nil, err
		}
		held, err := s.wouldHold(ctx, author, ws.flagged())
		if err != nil {
			return nil, err
		}
		if held {
			// 先看主题在不在、锁没锁、版块让不让他回，过不去的不用压下来让人白等。
			t, err := s.ThreadFor(ctx, threadID, author)
			if err != nil {
				return nil, err
			}
			if t.DeletedAt != nil {
				return nil, ErrNotFound
			}
			if err := s.replyAllowed(author, t, site); err != nil {
				return nil, err
			}
			if err := checkReplyOnly(t, author.ID, body, ""); err != nil {
				return nil, err
			}
			if err := s.slowErr(ctx, s.db, author, t); err != nil {
				return nil, err
			}
			if !CanModerateThread(author, t) {
				return nil, s.hold(ctx, author, heldpost.KindReply, t.BoardID, t.ID, "", body, heldExtra{ReplyTo: replyTo, Solve: solve, NoPics: in.NoPics}, ws.flagged())
			}
		}
	}
	check := false
	if ap == nil {
		if check, err = s.wouldCheck(ctx, author); err != nil {
			return nil, err
		}
	}
	watch, err := s.watchPics(ctx, author, ap != nil)
	if err != nil {
		return nil, err
	}
	rolls := s.rollDice(dice)
	r, err := render(ctx, s.db, body, rolls)
	if err != nil {
		return nil, err
	}

	var p *ent.Post
	err = s.txTurn(ctx, thread.Table, threadID, func(tx *ent.Tx) error {
		if err := ap.claim(ctx, tx); err != nil {
			return err
		}
		t, err := s.threadTx(ctx, tx, threadID, author)
		if err != nil {
			return err
		}
		if t.DeletedAt != nil {
			return ErrNotFound
		}
		if err := s.replyAllowed(author, t, site); err != nil {
			return err
		}
		if ap == nil {
			if err := checkReplyOnly(t, author.ID, body, ""); err != nil {
				return err
			}
			if err := s.slowErr(ctx, tx.Client(), author, t); err != nil {
				return err
			}
		}
		solved := false
		if solve {
			if solved, err = canSolve(ctx, tx, author, t); err != nil {
				return err
			}
			if solved && t.Bounty > 0 {
				// 后面要给回帖的人加经验、给楼主退悬赏，两个人一起按先后锁住（见 locks.go）。
				if err := s.lockUser(ctx, tx, author.ID, t.AuthorID); err != nil {
					return err
				}
			}
		}
		if err := s.lockAuthor(ctx, tx, author); err != nil {
			return err
		}
		now := s.Now()
		b := t.Edges.Board
		t, err = tx.Thread.UpdateOneID(threadID).
			AddReplyCount(1).
			SetLastPostAt(now).ClearRepliedAt().
			SetLastPosterID(author.ID).
			SetHotScore(hotOf(t, t.ReplyCount+1, t.ReactionCount, now)).
			Save(ctx)
		if err != nil {
			return err
		}
		floor := t.ReplyCount + 1
		// 主题锁住了，这里分代号不会和别人撞上。
		if _, err := ensureAlias(ctx, tx, t, author.ID); err != nil {
			return err
		}
		c := tx.Post.Create().
			SetThreadID(threadID).SetAuthorID(author.ID).SetFloor(floor).
			SetBody(body).SetBodyHTML(r.html).SetPicsOff(noPics(in.NoPics)).
			SetCreatedAt(now).SetUpdatedAt(now)
		to := recipients{}
		to.add(t.AuthorID, notification.KindThreadReply)
		if replyTo > 0 && replyTo < floor {
			c.SetReplyToFloor(replyTo)
			target, err := tx.Post.Query().
				Where(post.ThreadID(threadID), post.Floor(replyTo), post.DeletedAtIsNil()).
				Select(post.FieldAuthorID).
				Only(ctx)
			if err != nil && !ent.IsNotFound(err) {
				return err
			}
			if target != nil {
				to.add(target.AuthorID, notification.KindReply)
			}
		}
		for _, id := range r.mentions {
			to.add(id, notification.KindMention)
		}
		if err := addWatchers(ctx, tx, threadID, to); err != nil {
			return err
		}
		if p, err = c.Save(ctx); err != nil {
			return err
		}
		if err := s.savePics(ctx, tx, p, t.BoardID, body, true); err != nil {
			return err
		}
		if err := saveRolls(ctx, tx, p.ID, rolls, now); err != nil {
			return err
		}
		if err := bindFiles(ctx, tx, p, author.ID, now); err != nil {
			return err
		}
		if ap == nil {
			if err := s.autoReport(ctx, tx, p.ID, ws.flagged()); err != nil {
				return err
			}
		}
		if check && checksIn(author, b) {
			if err := s.queueCheck(ctx, tx, p); err != nil {
				return err
			}
		}
		if err := s.postBadges(ctx, tx, t, p, rolls, now); err != nil {
			return err
		}
		if err := s.approvalDone(ctx, tx, ap, t, p, 0, now); err != nil {
			return err
		}
		if !t.Anonymous {
			if err := s.grantExp(ctx, tx, author.ID, explog.ReasonReply, s.Points().ExpReply, p.ID, 0, now); err != nil {
				return err
			}
		}
		s.emit(tx, Event{Kind: EventReply, ThreadID: threadID, Floor: floor, ActorID: author.ID})
		if err := s.notify(ctx, tx, author.ID, p.ID, t, now, to); err != nil {
			return err
		}
		if solved {
			// 放在回帖的通知后面：楼主收到的那条换成"已解决"。
			if _, err = s.accept(ctx, tx, author, t, p, now); err != nil {
				return err
			}
		}
		return watch.queue(ctx, s, tx, author, b, p)
	})
	if err != nil {
		return nil, err
	}
	p.Edges.Author = author
	s.readOwn(ctx, author, &ent.Thread{ID: threadID, ReplyCount: p.Floor - 1}, p.Floor)
	return p, nil
}

// hotBatch 是重算热度时一个事务改多少个主题：一次改几万个的话，这段时间里别人发帖、回帖都要等。
const hotBatch = 500

// RecomputeHot 重算最近 14 天有动静的主题的热度（热度会随时间衰减），返回改了多少个主题。
// 变化不到 1% 的不写：排的先后看不出差别，大站上能少写八九成；攒到 1% 的那次再写。
// 热度是派生数据，这里用原始 SQL 更新，不经过 Ent 钩子，不写变更日志；迁移到新站后由新站自己重算。
// 同步转移切换时（写入冻结）跳过。
func (s *Service) RecomputeHot(ctx context.Context) (int, error) {
	now := s.Now()
	threads, err := s.db.Thread.Query().
		Where(thread.LastPostAtGT(now.Add(-14*24*time.Hour)), thread.DeletedAtIsNil()).
		Order(thread.ByID()). // 按 ID 的先后改（锁），见 locks.go
		Select(thread.FieldReplyCount, thread.FieldReactionCount, thread.FieldCreatedAt, thread.FieldHotScore, thread.FieldBumpedAt, thread.FieldBumpPoints).
		All(ctx)
	if err != nil {
		return 0, err
	}
	var ids []int
	var values []string
	for _, t := range threads {
		hot := hotOf(t, t.ReplyCount, t.ReactionCount, now)
		if math.Abs(hot-t.HotScore) <= t.HotScore/100 {
			continue
		}
		ids = append(ids, t.ID)
		values = append(values, fmt.Sprintf("(%d, %v, %v)", t.ID, t.HotScore, hot))
	}
	done := 0
	for from := 0; from < len(ids); from += hotBatch {
		to := min(from+hotBatch, len(ids))
		n := 0
		err := s.tx(ctx, func(tx *ent.Tx) error {
			// 原始 SQL 不经过写入闸门的钩子，要自己占一个名额：冻结以后不能再写，冻结时正在写的要等它写完。
			if err := s.gate.Hold(tx); err != nil {
				return err
			}
			if err := s.lockRows(ctx, tx, thread.Table, forNoKeyUpdate, ids[from:to]...); err != nil {
				return err
			}
			// 读出来以后又有人回帖、点表情的，热度已经按新的数算过了，不要用旧的盖掉。
			res, err := tx.ExecContext(ctx, "UPDATE threads SET hot_score = v.column3 FROM (VALUES "+strings.Join(values[from:to], ", ")+
				") AS v WHERE threads.id = v.column1 AND threads.hot_score = v.column2")
			if err != nil {
				return err
			}
			k, err := res.RowsAffected()
			n = int(k)
			return err
		})
		if errors.Is(err, db.ErrFrozen) {
			return done, nil // 正在切换服务器：数据库别再变了，热度由新站自己重算
		}
		if err != nil {
			return done, err
		}
		done += n
	}
	return done, nil
}
