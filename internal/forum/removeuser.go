package forum

import (
	"context"
	stdsql "database/sql"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/anonalias"
	"sunkenstar/internal/ent/app"
	"sunkenstar/internal/ent/appcoin"
	"sunkenstar/internal/ent/appvip"
	"sunkenstar/internal/ent/attachment"
	"sunkenstar/internal/ent/comment"
	"sunkenstar/internal/ent/conversation"
	"sunkenstar/internal/ent/draw"
	"sunkenstar/internal/ent/heldpost"
	"sunkenstar/internal/ent/invite"
	"sunkenstar/internal/ent/message"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/pollvote"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/pushsub"
	"sunkenstar/internal/ent/reaction"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/shoporder"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/tip"
	"sunkenstar/internal/ent/topupbatch"
	"sunkenstar/internal/ent/topupcode"
	"sunkenstar/internal/ent/upload"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/ent/wagerbet"
)

// 删账号：管理员把一个没发过东西的账号整个删掉，名字和邮箱空出来，像没来过一样。用在乱注册的、名字容易误会的、
// 自己测试时留下的账号上。和注销（account.go）不一样：注销留着用户那一行，这里连那一行一起删，所以只能删没发过东西的：
// 他的帖子、私信、投票删了，别人的帖子和对话就缺一块；充过值、换过东西的，钱的记录不能没。
// 发过东西的人不想让他来用封禁，他自己想走用注销。

// RemoveWhy 是一个人为什么不能删，空的是能删。
type RemoveWhy string

const (
	RemoveOK    RemoveWhy = ""
	RemoveSelf  RemoveWhy = "self"  // 自己
	RemoveAdmin RemoveWhy = "admin" // 管理员：先改成成员
	RemoveBot   RemoveWhy = "bot"   // 机器人账号，外接应用、接口令牌用着它
	RemoveGone  RemoveWhy = "gone"  // 已经注销了：留着就是因为他发过东西
	RemovePosts RemoveWhy = "posts" // 发过主题、回复、评论，删掉了的也算
	RemoveChats RemoveWhy = "chats" // 和人发过私信
	RemovePaid  RemoveWhy = "paid"  // 用过充值码、在商城换过东西、外接应用给过或者扣过星砂和会员
	RemoveActs  RemoveWhy = "acts"  // 点过表情、投过票、下过注、打赏过、举报过
	RemoveStaff RemoveWhy = "staff" // 做过管理，日志、邀请码、充值码、外接应用上记着他
)

// ErrHasPosts 是要删的人发过东西，不能删。它也算 ErrForbidden。
var ErrHasPosts = fmt.Errorf("%w: account has posts", ErrForbidden)

// talked 是真的说过话的对话：只收到一条自动发的欢迎私信、没回过的不算。用谁的名义发的，对谁还是算。
const talked = "(welcome_by IS NULL OR message_count > 1 OR welcome_by = "

// traces 是哪些表里有他就算发过东西。加了新的表、记的是别人也看得到的东西或者钱，要加进来。
// 打赏只看给出去的：收到打赏的一定发过楼层。indexed 是那一列有没有索引，见 untouched。
var traces = []struct {
	why        RemoveWhy
	table, col string
	indexed    bool
	cond       string // 还要满足什么才算
}{
	{RemovePosts, thread.Table, thread.FieldAuthorID, true, ""},
	{RemovePosts, post.Table, post.FieldAuthorID, true, ""},
	{RemovePosts, comment.Table, comment.FieldAuthorID, true, ""},
	{RemoveChats, conversation.Table, conversation.FieldUserA, true, talked + conversation.FieldUserA + ")"},
	{RemoveChats, conversation.Table, conversation.FieldUserB, true, talked + conversation.FieldUserB + ")"},
	{RemovePaid, topupcode.Table, topupcode.FieldUsedBy, false, ""},
	{RemovePaid, shoporder.Table, shoporder.FieldUserID, true, ""},
	{RemovePaid, appcoin.Table, appcoin.FieldUserID, true, ""},
	{RemovePaid, appvip.Table, appvip.FieldUserID, true, ""},
	{RemoveActs, reaction.Table, reaction.FieldUserID, false, ""},
	{RemoveActs, pollvote.Table, pollvote.FieldUserID, true, ""},
	{RemoveActs, wagerbet.Table, wagerbet.FieldUserID, true, ""},
	{RemoveActs, tip.Table, tip.FieldFromID, true, ""},
	{RemoveActs, report.Table, report.FieldReporterID, true, ""},
	{RemoveStaff, modlog.Table, modlog.FieldActorID, false, ""},
	{RemoveStaff, draw.Table, draw.FieldUserID, false, ""},
	{RemoveStaff, invite.Table, invite.FieldCreatedBy, false, ""},
	{RemoveStaff, app.Table, app.FieldUserID, false, ""},
	{RemoveStaff, topupbatch.Table, topupbatch.FieldCreatedBy, false, ""},
}

// queryer 是能直接查一句 SQL 的：数据库，或者一个事务。
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*stdsql.Rows, error)
}

// tracesOf 查这几个人谁发过东西、是哪一种。没发过的不在里面。有索引的表先查，按 traces 的先后取第一种；
// 查到了就不用再去翻没索引的表（表情可能有几百万条），多数人到第一步就有结果了。
func tracesOf(ctx context.Context, db queryer, ids []int) (map[int]RemoveWhy, error) {
	out := map[int]RemoveWhy{}
	for _, indexed := range []bool{true, false} {
		var in []string
		for _, id := range ids {
			if _, ok := out[id]; !ok {
				in = append(in, strconv.Itoa(id))
			}
		}
		if len(in) == 0 {
			break
		}
		if err := tracesIn(ctx, db, strings.Join(in, ", "), indexed, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// tracesIn 用一条查询查完有索引（或者没索引）的那些表，结果写进 out。list 是逗号隔开的编号。
func tracesIn(ctx context.Context, db queryer, list string, indexed bool, out map[int]RemoveWhy) error {
	var parts []string
	for i, t := range traces {
		if t.indexed == indexed {
			q := fmt.Sprintf("SELECT DISTINCT %d AS n, %s AS id FROM %s WHERE %s IN (%s)", i, t.col, t.table, t.col, list)
			if t.cond != "" {
				q += " AND " + t.cond
			}
			parts = append(parts, q)
		}
	}
	rows, err := db.QueryContext(ctx, strings.Join(parts, " UNION ALL "))
	if err != nil {
		return err
	}
	defer rows.Close()
	first := map[int]int{}
	for rows.Next() {
		var n, id int
		if err := rows.Scan(&n, &id); err != nil {
			return err
		}
		if was, ok := first[id]; !ok || n < was {
			first[id], out[id] = n, traces[n].why
		}
	}
	return rows.Err()
}

// untouched 是没发过东西、可以删的人：不是管理员，不是机器人。
func (s *Service) untouched() predicate.User {
	return func(q *sql.Selector) {
		id := q.C(user.FieldID)
		q.Where(sql.And(sql.NEQ(q.C(user.FieldRole), user.RoleAdmin), sql.EQ(q.C(user.FieldBot), false)))
		for _, t := range traces {
			if t.indexed || s.dialect == "postgres" {
				and := ""
				if t.cond != "" {
					and = " AND " + t.cond
				}
				q.Where(sql.ExprP(fmt.Sprintf("NOT EXISTS (SELECT 1 FROM %s WHERE %s.%s = %s%s)", t.table, t.table, t.col, id, and)))
			} else {
				// SQLite 里没有索引的列，一个人一个人地找要把整张表翻一遍又一遍，先把有谁列出来。
				q.Where(sql.ExprP(fmt.Sprintf("%s NOT IN (SELECT DISTINCT %s FROM %s WHERE %s IS NOT NULL)", id, t.col, t.table, t.col)))
			}
		}
	}
}

// Removable 说明 actor 能不能删 u，不能的话为什么。
func (s *Service) Removable(ctx context.Context, actor, u *ent.User) (RemoveWhy, error) {
	why := removeRole(actor, u)
	if why != RemoveOK {
		return why, nil
	}
	m, err := tracesOf(ctx, s.db, []int{u.ID})
	return m[u.ID], err
}

// removeRole 是只看身份就知道不能删的。
func removeRole(actor, u *ent.User) RemoveWhy {
	switch {
	case u.ID == actor.ID:
		return RemoveSelf
	case IsDeleted(u):
		return RemoveGone
	case u.Role == user.RoleAdmin:
		return RemoveAdmin
	case u.Bot:
		return RemoveBot
	}
	return RemoveOK
}

// RemoveRow 是删账号的名单里的一个人。
type RemoveRow struct {
	User *ent.User
	Why  RemoveWhy
}

// RemoveList 是删之前给管理员看的名单，按编号从小到大，一次最多 ManagePerPage 个。已经不在了的不列。
func (s *Service) RemoveList(ctx context.Context, actor *ent.User, ids []int) ([]RemoveRow, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return nil, ErrForbidden
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	us, err := s.db.User.Query().Where(user.IDIn(ids[:min(len(ids), ManagePerPage)]...)).Order(user.ByID()).All(ctx)
	if err != nil {
		return nil, err
	}
	whys, err := s.removeWhys(ctx, actor, us)
	if err != nil {
		return nil, err
	}
	rows := make([]RemoveRow, len(us))
	for i, u := range us {
		rows[i] = RemoveRow{User: u, Why: whys[u.ID]}
	}
	return rows, nil
}

// removeWhys 是这几个人各自为什么不能删，能删的是空的。
func (s *Service) removeWhys(ctx context.Context, actor *ent.User, us []*ent.User) (map[int]RemoveWhy, error) {
	out := make(map[int]RemoveWhy, len(us))
	var ask []int
	for _, u := range us {
		if out[u.ID] = removeRole(actor, u); out[u.ID] == RemoveOK {
			ask = append(ask, u.ID)
		}
	}
	m, err := tracesOf(ctx, s.db, ask)
	if err != nil {
		return nil, err
	}
	for id, why := range m {
		out[id] = why
	}
	return out, nil
}

// Removed 是删账号的结果。
type Removed struct {
	Names   []string // 删掉了谁
	Skipped int      // 跳过了几个：发过东西的、管理员、已经不在了的
	Files   []string // 他们传上来还没发出去的附件，记录没了，文件要调用的人删
}

// RemoveUsers 删掉这几个账号，不能删的跳过。删了找不回来，每一个都记进管理日志。
func (s *Service) RemoveUsers(ctx context.Context, actor *ent.User, ids []int) (Removed, error) {
	var out Removed
	if actor == nil || actor.Role != user.RoleAdmin {
		return out, ErrForbidden
	}
	_, skipped, err := each(ids, func(id int) error {
		name, files, err := s.removeUser(ctx, actor, id)
		if err == nil {
			out.Names, out.Files = append(out.Names, name), append(out.Files, files...)
		}
		return err
	})
	out.Skipped = skipped
	return out, err
}

func (s *Service) removeUser(ctx context.Context, actor *ent.User, id int) (name string, files []string, err error) {
	err = s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockAdmins(ctx, tx); err != nil {
			return err
		}
		// 和注销一样，待审核的先删，再锁住这个人（见 locks.go）。
		if _, err := tx.HeldPost.Delete().Where(heldpost.AuthorID(id)).Exec(ctx); err != nil {
			return err
		}
		// 锁住以后他发不了东西了（帖子、私信都要引用这一行），下面查到没有就是真的没有。
		if err := s.lockRows(ctx, tx, user.Table, forUpdate, id); err != nil {
			return err
		}
		if still, err := tx.User.Query().Where(user.ID(actor.ID), user.RoleEQ(user.RoleAdmin), user.DeletedAtIsNil()).Exist(ctx); err != nil {
			return err
		} else if !still {
			return ErrForbidden
		}
		u, err := tx.User.Get(ctx, id)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if removeRole(actor, u) != RemoveOK {
			return ErrForbidden
		}
		if m, err := tracesOf(ctx, tx, []int{id}); err != nil {
			return err
		} else if m[id] != RemoveOK {
			return ErrHasPosts
		}
		name = u.Username
		if files, err = tx.Attachment.Query().Where(attachment.UserID(id)).Select(attachment.FieldKey).Strings(ctx); err != nil {
			return err
		}
		// 外键会跟着删，这里还是一样一样删：不停机搬家靠变更日志知道少了哪些行，数据库自己删的不记。
		// 传过的图只删记录，文件留着：别人可能在帖子里用了同一张。
		if _, err := tx.PushSub.Delete().Where(pushsub.UserID(id)).Exec(ctx); err != nil { // 要在会话前面
			return err
		}
		if err := clearAccount(ctx, tx, id); err != nil {
			return err
		}
		if _, err := tx.AnonAlias.Delete().Where(anonalias.UserID(id)).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.Attachment.Delete().Where(attachment.UserID(id)).Exec(ctx); err != nil {
			return err
		}
		// 到这里还有的对话只能是没回过的欢迎私信。
		cs, err := tx.Conversation.Query().Where(conversation.Or(conversation.UserA(id), conversation.UserB(id))).IDs(ctx)
		if err != nil {
			return err
		}
		if _, err := tx.Message.Delete().Where(message.ConversationIDIn(cs...)).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.Conversation.Delete().Where(conversation.IDIn(cs...)).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.Upload.Delete().Where(upload.UserID(id)).Exec(ctx); err != nil {
			return err
		}
		if err := tx.User.DeleteOneID(id).Exec(ctx); err != nil {
			return err
		}
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionUserDelete, targetUser: id, subject: u.Username, detail: "#" + strconv.Itoa(id)})
	})
	return name, files, err
}
