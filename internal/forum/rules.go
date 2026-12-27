package forum

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/comment"
	"sunkenstar/internal/ent/heldpost"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/i18n"
)

// 注册规则和发帖限制：后台填，保存马上生效。数字 0 都是不限，默认全是 0，和没有这些设置时一样。
// 版主、管理员和机器人不受发帖限制。

const (
	rulesKey = "rules"

	MaxRuleLines  = 500 // 用户名、邮箱名单最多几行
	MaxRuleLine   = 100 // 每行最多几个字
	MaxRuleNumber = 100000
)

// Rules 是注册规则和发帖限制。
type Rules struct {
	Names    []string `json:"names,omitempty"`                        // 不让注册的用户名，* 代表任意几个字；看的时候用 BlockedNames
	NamesSet bool     `json:"names_set,omitempty" log:"-"`            // 站长存过这份名单，删空了也算，不再用自带的
	MailOnly []string `json:"mail_only,omitempty"`                    // 只让这些邮箱注册，空的是都行
	MailDeny []string `json:"mail_deny,omitempty"`                    // 不让这些邮箱注册
	RegPerIP int      `json:"reg_per_ip,omitempty"`                   // 同一个 IP 一天最多注册几个账号
	Rename   string   `json:"rename,omitempty" log:"word:rename.|90"` // 用户多久能自己改一次名，见 RenameChoices；空的是 RenameDefault

	Wait    int `json:"wait,omitempty"`    // 注册多少分钟以后才能发言
	Gap     int `json:"gap,omitempty"`     // 两次发言最少隔几秒
	Threads int `json:"threads,omitempty"` // 每天最多发几个主题
	Replies int `json:"replies,omitempty"` // 每天最多回几次，楼中楼也算
	Edit    int `json:"edit,omitempty"`    // 发出去多少分钟以后不能再改
}

// staffNames 是自带的不让注册的用户名，都是容易让人当成管理员的。站长没存过名单时用这一份，第一个注册的人（站长自己）和后台加的人不受限制。
var staffNames = []string{
	"admin*", "*_admin", "*-admin", "root", "webmaster", "moderator*", "support", "official*",
	"*管理员*", "*管理員*", "*站长*", "*站長*", "*版主*", "*客服*", "*官方*",
}

// BlockedNames 是不让注册的用户名，站长没存过名单时是自带的那一份（preset 为真）。
func (r Rules) BlockedNames() (names []string, preset bool) {
	if r.NamesSet || len(r.Names) > 0 {
		return r.Names, false
	}
	return staffNames, true
}

// nameTaken 表示这个用户名在不让注册的名单里。
func (r Rules) nameTaken(username string) bool {
	names, _ := r.BlockedNames()
	name := strings.ToLower(username)
	return slices.ContainsFunc(names, func(p string) bool { return wild(p, name) })
}

// Rules 读注册规则和发帖限制。
func (s *Service) Rules(ctx context.Context) (r Rules, err error) {
	err = s.loadJSON(ctx, rulesKey, &r)
	return r, err
}

// RegisterRulesInput 是后台注册规则的表单，名单每行一个。
type RegisterRulesInput struct {
	Names, MailOnly, MailDeny string
	RegPerIP                  int
	Rename                    string // RenameChoices 里的一个，空的算 RenameDefault
}

// SetRegisterRules 保存注册规则。
func (s *Service) SetRegisterRules(ctx context.Context, actor *ent.User, in RegisterRulesInput) error {
	s.rulesMu.Lock()
	defer s.rulesMu.Unlock()
	r, err := s.Rules(ctx)
	if err != nil {
		return err
	}
	old := r
	old.Names, _ = r.BlockedNames()
	fe := FormError{}
	r.Names = ruleLines(fe, "names", in.Names, func(v string) bool { return strings.Trim(v, "*") != "" })
	r.MailOnly = ruleLines(fe, "mail_only", in.MailOnly, mailDomain)
	r.MailDeny = ruleLines(fe, "mail_deny", in.MailDeny, mailDomain)
	r.NamesSet = true
	r.RegPerIP = ruleNumber(fe, "reg_per_ip", in.RegPerIP)
	if r.Rename = in.Rename; r.Rename == "" || r.Rename == RenameDefault {
		r.Rename = ""
	} else if !slices.Contains(RenameChoices, r.Rename) {
		return ErrForbidden
	}
	if len(fe) > 0 {
		return fe
	}
	return s.saveRules(ctx, actor, "register", old, r)
}

// PostRulesInput 是后台发帖限制的表单。
type PostRulesInput struct{ Wait, Gap, Threads, Replies, Edit int }

// SetPostRules 保存发帖限制。
func (s *Service) SetPostRules(ctx context.Context, actor *ent.User, in PostRulesInput) error {
	s.rulesMu.Lock()
	defer s.rulesMu.Unlock()
	r, err := s.Rules(ctx)
	if err != nil {
		return err
	}
	old := r
	fe := FormError{}
	r.Wait = ruleNumber(fe, "wait", in.Wait)
	r.Gap = ruleNumber(fe, "gap", in.Gap)
	r.Threads = ruleNumber(fe, "threads", in.Threads)
	r.Replies = ruleNumber(fe, "replies", in.Replies)
	r.Edit = ruleNumber(fe, "edit", in.Edit)
	if len(fe) > 0 {
		return fe
	}
	return s.saveRules(ctx, actor, "pace", old, r)
}

func (s *Service) saveRules(ctx context.Context, actor *ent.User, page string, old, r Rules) error {
	empty := !r.NamesSet && r.Rename == "" && len(r.Names)+len(r.MailOnly)+len(r.MailDeny)+r.RegPerIP+r.Wait+r.Gap+r.Threads+r.Replies+r.Edit == 0
	return s.saveJSON(ctx, actor, page, SetDiff("rules", old, r), rulesKey, r, empty)
}

func ruleNumber(fe FormError, field string, n int) int {
	if n < 0 || n > MaxRuleNumber {
		fe[field] = i18n.With("err.number", strconv.Itoa(MaxRuleNumber))
	}
	return n
}

// ruleLines 把每行一个的名单拆开，去掉空行和重复的，都转成小写。
func ruleLines(fe FormError, field, text string, ok func(string) bool) []string {
	var out []string
	seen := map[string]bool{}
	for line := range strings.Lines(text) {
		v := strings.ToLower(strings.TrimSpace(line))
		if field != "names" {
			v = strings.Trim(strings.TrimPrefix(strings.TrimPrefix(v, "*."), "@"), ".") // @qq.com、*.edu.cn、.edu.cn 都有人这么写
		}
		if v == "" || seen[v] {
			continue
		}
		if utf8.RuneCountInString(v) > MaxRuleLine || !ok(v) {
			fe[field] = i18n.With("err.rule_line", excerpt(v, 40))
			return nil
		}
		seen[v] = true
		out = append(out, v)
	}
	if len(out) > MaxRuleLines {
		fe[field] = i18n.With("err.rule_many", strconv.Itoa(MaxRuleLines))
		return nil
	}
	return out
}

// mailDomain 表示 v 像一个域名（qq.com）。
func mailDomain(v string) bool {
	return !strings.ContainsAny(v, " @/:*,;，；") && strings.Contains(v, ".")
}

// wild 用只有 * 一种通配符的 pattern 比对 v，两个都是小写。
func wild(pattern, v string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == v
	}
	first, last := parts[0], parts[len(parts)-1]
	if !strings.HasPrefix(v, first) {
		return false
	}
	v = v[len(first):]
	for _, p := range parts[1 : len(parts)-1] {
		i := strings.Index(v, p)
		if i < 0 {
			return false
		}
		v = v[i+len(p):]
	}
	return strings.HasSuffix(v, last)
}

// inDomain 表示邮箱 email 的域名在 list 里，子域名也算。
func inDomain(list []string, email string) bool {
	d := email[strings.LastIndex(email, "@")+1:]
	for _, x := range list {
		if d == x || strings.HasSuffix(d, "."+x) {
			return true
		}
	}
	return false
}

// checkRegisterRules 按注册规则检查用户名和邮箱（要先转成小写、去掉首尾空白），不行的写进 fe，已经有错的不盖掉。
// 站里还没有人的时候不看：第一个人是站长自己。
func (s *Service) checkRegisterRules(ctx context.Context, fe FormError, username, email string) error {
	r, err := s.Rules(ctx)
	if err != nil {
		return err
	}
	if !r.nameTaken(username) && len(r.MailOnly)+len(r.MailDeny) == 0 {
		return nil
	}
	if first, err := s.IsFirstUser(ctx); err != nil || first {
		return err
	}
	if fe["username"] == "" && r.nameTaken(username) {
		fe["username"] = "err.name_reserved"
	}
	r.checkMail(fe, email)
	return nil
}

// checkMail 按注册规则检查邮箱，注册和改邮箱时用。
func (r Rules) checkMail(fe FormError, email string) {
	switch {
	case fe["email"] != "":
	case len(r.MailOnly) > 0 && !inDomain(r.MailOnly, email):
		fe["email"] = i18n.With("err.mail_only", strings.Join(r.MailOnly[:min(len(r.MailOnly), 5)], "、"))
	case inDomain(r.MailDeny, email):
		fe["email"] = "err.mail_denied"
	}
}

// ---- 发帖限制 ----

// writeKind 是在发什么。
type writeKind int

const (
	writeThread writeKind = iota
	writeReply            // 回帖和楼中楼
	writeDM               // 私信只看注册多久了
)

// pace 按发帖限制看 u 现在能不能再发，不能时返回要显示的文案键，能时返回空的。
// 删掉的也算次数，不然发了删、删了发就绕过去了。还在等审核的也算，不然能一口气攒好几篇；驳回的不算，改好了还能再发。
func (s *Service) pace(ctx context.Context, u *ent.User, kind writeKind) (string, error) {
	if IsModerator(u) || u.Bot {
		return "", nil
	}
	r, err := s.Rules(ctx)
	if err != nil {
		return "", err
	}
	now := s.Now()
	if left := u.CreatedAt.Add(time.Duration(r.Wait) * time.Minute).Sub(now); r.Wait > 0 && left > 0 {
		return i18n.With("err.pace_wait", strconv.Itoa(int((left+time.Minute-1)/time.Minute))), nil
	}
	if kind == writeDM {
		return "", nil
	}
	if gap := time.Duration(r.Gap) * time.Second; gap > 0 {
		last, err := s.lastWrote(ctx, u.ID, now.Add(-gap))
		if err != nil {
			return "", err
		}
		if left := last.Add(gap).Sub(now); !last.IsZero() && left > 0 {
			return i18n.With("err.pace_gap", strconv.Itoa(int((left+time.Second-1)/time.Second))), nil
		}
	}
	local := s.LocalNow()
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, local.Location())
	switch {
	case kind == writeThread && r.Threads > 0:
		n, err := s.db.Thread.Query().Where(thread.AuthorID(u.ID), thread.CreatedAtGTE(day)).Count(ctx)
		if err != nil {
			return "", err
		}
		held, err := s.waiting(u.ID, day, heldpost.KindThread).Count(ctx)
		if err != nil || n+held < r.Threads {
			return "", err
		}
		return i18n.With("err.pace_threads", strconv.Itoa(r.Threads)), nil
	case kind == writeReply && r.Replies > 0:
		n, err := s.db.Post.Query().Where(post.AuthorID(u.ID), post.CreatedAtGTE(day), post.FloorGT(1), post.MovedToIsNil()).Count(ctx)
		if err != nil {
			return "", err
		}
		c, err := s.db.Comment.Query().Where(comment.AuthorID(u.ID), comment.CreatedAtGTE(day)).Count(ctx)
		if err != nil {
			return "", err
		}
		held, err := s.waiting(u.ID, day, heldpost.KindReply, heldpost.KindComment).Count(ctx)
		if err != nil || n+c+held < r.Replies {
			return "", err
		}
		return i18n.With("err.pace_replies", strconv.Itoa(r.Replies)), nil
	}
	return "", nil
}

// waiting 是 u 从 since 起提交的、还在等审核的这几种帖子。
func (s *Service) waiting(userID int, since time.Time, kinds ...heldpost.Kind) *ent.HeldPostQuery {
	return s.db.HeldPost.Query().Where(heldpost.AuthorID(userID), heldpost.KindIn(kinds...),
		heldpost.StatusEQ(heldpost.StatusPending), heldpost.CreatedAtGTE(since))
}

// lastWrote 是 u 在 since 以后最近一次发帖、回帖或者楼中楼的时间（等审核的也算），没有时是零值。
func (s *Service) lastWrote(ctx context.Context, userID int, since time.Time) (time.Time, error) {
	var last time.Time
	p, err := s.db.Post.Query().Where(post.AuthorID(userID), post.CreatedAtGT(since), post.MovedToIsNil()).
		Order(post.ByCreatedAt(entsql.OrderDesc())).Select(post.FieldID, post.FieldCreatedAt).First(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return last, err
	}
	if p != nil {
		last = p.CreatedAt
	}
	c, err := s.db.Comment.Query().Where(comment.AuthorID(userID), comment.CreatedAtGT(since)).
		Order(comment.ByCreatedAt(entsql.OrderDesc())).Select(comment.FieldID, comment.FieldCreatedAt).First(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return last, err
	}
	if c != nil && c.CreatedAt.After(last) {
		last = c.CreatedAt
	}
	h, err := s.db.HeldPost.Query().
		Where(heldpost.AuthorID(userID), heldpost.StatusEQ(heldpost.StatusPending), heldpost.CreatedAtGT(since)).
		Order(heldpost.ByCreatedAt(entsql.OrderDesc())).Select(heldpost.FieldID, heldpost.FieldCreatedAt).First(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return last, err
	}
	if h != nil && h.CreatedAt.After(last) {
		last = h.CreatedAt
	}
	return last, nil
}

// paceErr 和 pace 一样，返回能直接交给页面的错误，写在正文那一栏。
func (s *Service) paceErr(ctx context.Context, u *ent.User, kind writeKind) error {
	key, err := s.pace(ctx, u, kind)
	if err != nil {
		return err
	}
	if key != "" {
		return FormError{"body": key}
	}
	return nil
}

// EditLate 表示 u 自己的这层楼发出去太久，不能再改了；limit 是后台定的分钟数。版主不受限制。
func (r Rules) EditLate(u *ent.User, t *ent.Thread, p *ent.Post, now time.Time) bool {
	return r.Edit > 0 && !CanModerateThread(u, t) && (u == nil || !u.Bot) &&
		now.Sub(p.CreatedAt) > time.Duration(r.Edit)*time.Minute
}

// LateErr 是改得太晚时的错误。
func (r Rules) LateErr() FormError {
	return FormError{"body": i18n.With("err.edit_late", strconv.Itoa(r.Edit))}
}
