package forum

import (
	"context"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/oldname"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/i18n"
)

// 改用户名。站长随时能替人改；用户自己改要看站长给不给，隔多少天才能再改一次。
//
// 老名字留在 old_names 里：别人注册不了、也改不成它，/u/老名字 和以前的 @老名字 还能找到人，登录时填老名字也行。
// 他改回老名字时那一行就删掉，注销或者账号被删时一起没了。

// RenameChoices 是后台能选的几种：off 是不能自己改，别的是多少天改一次。没选过的是 RenameDefault。
var RenameChoices = []string{"off", "30", RenameDefault, "365"}

const (
	RenameDefault = "90"

	// FormerFor 是改名以后多久还在主页上写着"原来叫什么"。
	FormerFor = 30 * 24 * time.Hour
)

// RenameRule 是一个人现在能不能自己改名。
type RenameRule struct {
	Off  bool      // 站长没开
	Days int       // 隔多少天才能再改，0 是不限（管理员）
	Next time.Time // 改过没多久，要到什么时候才能再改；现在就能改时是零值
}

// RenameRule 看 u 现在能不能自己改名。
func (s *Service) RenameRule(ctx context.Context, u *ent.User) (RenameRule, error) {
	if u.Role == user.RoleAdmin {
		return RenameRule{}, nil
	}
	r, err := s.Rules(ctx)
	if err != nil {
		return RenameRule{}, err
	}
	return s.renameRule(r, u), nil
}

func (s *Service) renameRule(r Rules, u *ent.User) RenameRule {
	days, err := strconv.Atoi(r.renameWord())
	if err != nil {
		return RenameRule{Off: true}
	}
	out := RenameRule{Days: days}
	if u.RenamedAt != nil {
		if next := u.RenamedAt.AddDate(0, 0, days); next.After(s.Now()) {
			out.Next = next
		}
	}
	return out
}

func (r Rules) renameWord() string {
	if r.Rename == "" {
		return RenameDefault
	}
	return r.Rename
}

// CheckRename 看 u 能不能自己改成 name，不行时返回 FormError{"username": …}。改名页上边填边查也用它。
func (s *Service) CheckRename(ctx context.Context, u *ent.User, name string) error {
	name = strings.TrimSpace(name)
	if err := checkNewName(u, name); err != nil {
		return err
	}
	if u.Role != user.RoleAdmin {
		if r, err := s.Rules(ctx); err != nil {
			return err
		} else if r.nameTaken(name) {
			return FormError{"username": "err.name_reserved"}
		}
	}
	return nameFree(ctx, s.db, name, u.ID)
}

// checkNewName 检查新名字的格式，和现在的一样也不行。
func checkNewName(u *ent.User, name string) error {
	switch {
	case !usernameRe.MatchString(name) || reservedName(name):
		return FormError{"username": "err.username_invalid"}
	case name == u.Username:
		return FormError{"username": "err.name_same"}
	}
	return nil
}

// nameFree 检查 name 有没有人在用，是不是别人的老名字。me 是在改名的人，他自己的老名字可以改回去；注册时是 0。
func nameFree(ctx context.Context, c *ent.Client, name string, me int) error {
	key := strings.ToLower(name)
	if taken, err := c.User.Query().Where(user.UsernameKey(key), user.IDNEQ(me)).Exist(ctx); err != nil {
		return err
	} else if taken {
		return FormError{"username": "err.username_taken"}
	}
	return nameKept(ctx, c, key, me)
}

// nameKept 检查 key 是不是别人的老名字。用户表写好以后还要再查一次：那个人正好在同一时间改名的话，
// 要等他改完，唯一索引才放我们过去，这时才看得到他留下的老名字。
func nameKept(ctx context.Context, c *ent.Client, key string, me int) error {
	kept, err := c.OldName.Query().Where(oldname.NameKey(key), oldname.UserIDNEQ(me)).Exist(ctx)
	if err == nil && kept {
		return FormError{"username": "err.name_kept"}
	}
	return err
}

// Rename 是 u 自己改名，返回改好的 u。
func (s *Service) Rename(ctx context.Context, u *ent.User, name string) (*ent.User, error) {
	if u == nil || IsDeleted(u) || u.Bot {
		return nil, ErrForbidden
	}
	if err := s.CheckWrite(u); err != nil {
		return nil, err // 禁言的时候不能换个名字接着来，没验证邮箱的也先验证
	}
	name = strings.TrimSpace(name)
	if err := s.CheckRename(ctx, u, name); err != nil {
		return nil, err
	}
	rules, err := s.Rules(ctx) // 先读好：事务里不能再去数据库连接池拿连接
	if err != nil {
		return nil, err
	}
	return s.rename(ctx, u.ID, name, func(cur *ent.User) error {
		if cur.Role == user.RoleAdmin {
			return nil
		}
		rule := s.renameRule(rules, cur)
		switch {
		case rule.Off:
			return FormError{"username": "err.rename_off"}
		case !rule.Next.IsZero():
			return FormError{"username": i18n.With("err.rename_wait", rule.Next.In(s.Zone()).Format(time.DateOnly))}
		}
		return nil
	}, nil)
}

// AdminRename 是站长替人改名，不受天数和"不让注册的用户名"限制。改完告诉他本人，记进管理日志。
func (s *Service) AdminRename(ctx context.Context, actor *ent.User, userID int, name string) (*ent.User, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return nil, ErrForbidden
	}
	name = strings.TrimSpace(name)
	old := ""
	return s.rename(ctx, userID, name, func(cur *ent.User) error {
		if IsDeleted(cur) || cur.Bot {
			return ErrNotFound // 机器人的名字跟着接口令牌走
		}
		old = cur.Username
		return checkNewName(cur, name)
	}, func(tx *ent.Tx, now time.Time) error {
		if userID != actor.ID {
			if err := s.tellRenamed(ctx, tx, actor.ID, userID, name, old, now); err != nil {
				return err
			}
		}
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionUserName, targetUser: userID, subject: name, detail: old + " → " + name})
	})
}

// rename 把一个人的名字改成 name，老的留在 old_names。锁住这个人以后先问 can，改好以后在同一个事务里做 then。
func (s *Service) rename(ctx context.Context, id int, name string, can func(cur *ent.User) error, then func(tx *ent.Tx, now time.Time) error) (*ent.User, error) {
	var out *ent.User
	key := strings.ToLower(name)
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockRows(ctx, tx, user.Table, forNoKeyUpdate, id); err != nil {
			return err
		}
		cur, err := tx.User.Get(ctx, id)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := can(cur); err != nil {
			return err
		}
		if err := nameFree(ctx, tx.Client(), name, id); err != nil {
			return err
		}
		now := s.Now()
		if key != cur.UsernameKey { // 只改大小写的话老名字还是他，不用留
			if _, err := tx.OldName.Delete().Where(oldname.NameKey(key), oldname.UserID(id)).Exec(ctx); err != nil {
				return err
			}
			if err := tx.OldName.Create().SetUserID(id).SetName(cur.Username).SetNameKey(cur.UsernameKey).SetCreatedAt(now).Exec(ctx); err != nil {
				return err
			}
		}
		out, err = tx.User.UpdateOneID(id).SetUsername(name).SetUsernameKey(key).SetRenamedAt(now).SetUpdatedAt(now).Save(ctx)
		if ent.IsConstraintError(err) {
			return FormError{"username": "err.username_taken"}
		}
		if err != nil {
			return err
		}
		if err := nameKept(ctx, tx.Client(), key, id); err != nil {
			return err
		}
		if then == nil {
			return nil
		}
		return then(tx, now)
	})
	return out, err
}

// userByOldName 按老名字找人，没有时返回 ErrNotFound。
func (s *Service) userByOldName(ctx context.Context, name string) (*ent.User, error) {
	u, err := s.db.User.Query().Where(user.HasOldNamesWith(oldname.NameKey(strings.ToLower(name)))).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	return u, err
}

// OldNames 是一个人以前用过的名字，最近不用的在前。
func (s *Service) OldNames(ctx context.Context, userID int) ([]string, error) {
	return s.db.OldName.Query().Where(oldname.UserID(userID)).
		Order(ent.Desc(oldname.FieldCreatedAt, oldname.FieldID)).Select(oldname.FieldName).Strings(ctx)
}

// FormerName 是主页上写的"原来叫什么"：改名不到 FormerFor 的才有。站长不让注册的那种名字不写，
// 本来就是因为名字不好才替他改的。
func (s *Service) FormerName(ctx context.Context, u *ent.User) (string, error) {
	if u.RenamedAt == nil || s.Now().Sub(*u.RenamedAt) >= FormerFor {
		return "", nil
	}
	o, err := s.db.OldName.Query().Where(oldname.UserID(u.ID), oldname.CreatedAtGT(s.Now().Add(-FormerFor))).
		Order(ent.Desc(oldname.FieldCreatedAt, oldname.FieldID)).First(ctx)
	if ent.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if r, err := s.Rules(ctx); err != nil || r.nameTaken(o.Name) {
		return "", err
	}
	return o.Name, nil
}
