package forum

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/app"
	"sunkenstar/internal/ent/appcard"
	"sunkenstar/internal/ent/appcoin"
	"sunkenstar/internal/ent/appgrant"
	"sunkenstar/internal/ent/apphide"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/upload"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/hook"
	"sunkenstar/internal/i18n"
)

// 外接应用在论坛里露面：首页、帖子里、个人主页上的卡片。
//
//   - 哪几个地方能放，站长一个一个打开，默认都关着；
//   - 应用把内容发上来存着，论坛照着画（格式见 cardbody.go）。大家的浏览器不碰它的服务器，它停了页面照常；
//   - 点了卡片上的按钮，论坛替他去问应用（见 web/cards.go），第一次先问他同不同意，和登录它时的同意是同一份；
//   - 帖子里的要楼主自己放进来；主页上的要本人同意过，他能关掉；谁都能把一个应用收起来，不再看到。

// ScopeCard 是放卡片。不在后台"能做的事"里勾，打开了至少一个地方就有（见 AppToken）。
// 用户的同意里也有它：能在他的主页上写一行。
const ScopeCard = "card"

// 能放卡片的地方。
const (
	PlaceHome   = "home"
	PlaceThread = "thread"
	PlaceUser   = "user"
)

// CardPlaces 是后台的顺序。
var CardPlaces = []string{PlaceHome, PlaceThread, PlaceUser}

// 谁看得到卡片。
const (
	CardAll     = "all"
	CardMembers = "members"
	CardStaff   = "staff" // 只有管理员，先看看
)

// CardAudiences 是后台的顺序。
var CardAudiences = []string{CardAll, CardMembers, CardStaff}

const (
	MaxHomeCards   = 2
	MaxCardMinutes = 30 * 24 * 60 // 一张卡片最久多久不更新才算过期，分钟
	MaxCardKeep    = 7 * 24 * 60  // 只给一个人看的最多留多久，分钟
	CardsPerPage   = 100
)

var (
	ErrAppPlace = errors.New("forum: app may not put cards here")
	ErrAppSlot  = errors.New("forum: no card placed in this thread")
	ErrCardHas  = errors.New("forum: thread already has a card")
)

// AppPlaces 是应用能放卡片的地方，AppIn 说明能不能放在 place。
func AppPlaces(a *ent.App) []string { return pick(CardPlaces, strings.Split(a.Places, ",")) }

func AppIn(a *ent.App, place string) bool { return slices.Contains(AppPlaces(a), place) }

// AppSeen 说明 viewer 看不看得到这个应用的卡片。
func AppSeen(a *ent.App, viewer *ent.User) bool {
	switch a.Audience {
	case CardAll:
		return true
	case CardMembers:
		return viewer != nil
	}
	return viewer != nil && viewer.Role == user.RoleAdmin
}

// ---- 后台的设置 ----

// FaceInput 是后台"在论坛里露面"填的。
type FaceInput struct {
	Places   []string
	Audience string
	Pos      int
	URL      string // 按钮按下去问哪里
}

// SetAppFace 存下露面的设置。首页最多放两个应用，排第几是两个里的第几：改了一个，另一个跟着换。
func (s *Service) SetAppFace(ctx context.Context, actor *ent.User, id int, in FaceInput) (*ent.App, error) {
	in.Places, in.URL = pick(CardPlaces, in.Places), strings.TrimSpace(in.URL)
	fe := FormError{}
	if !slices.Contains(CardAudiences, in.Audience) {
		in.Audience = CardStaff
	}
	if in.Pos != 2 {
		in.Pos = 1
	}
	if in.URL != "" && (len(in.URL) > maxAppURL || !hook.CheckURL(in.URL)) {
		fe["card_url"] = "err.app_url"
	}
	if len(fe) > 0 {
		return nil, fe
	}
	return s.changeApp(ctx, actor, id, func(tx *ent.Tx, a *ent.App) error {
		if slices.Contains(in.Places, PlaceHome) {
			all, err := tx.App.Query().Where(app.IDNEQ(id)).Order(app.ByHomePos(), app.ByID()).All(ctx)
			if err != nil {
				return err
			}
			home := slices.DeleteFunc(all, func(x *ent.App) bool { return !AppIn(x, PlaceHome) })
			if len(home) >= MaxHomeCards {
				return FormError{"places": i18n.With("err.card_home", home[0].Name)}
			}
			for _, x := range home {
				if err := tx.App.UpdateOne(x).SetHomePos(3 - in.Pos).Exec(ctx); err != nil {
					return err
				}
			}
		}
		return tx.App.UpdateOne(a).SetPlaces(strings.Join(in.Places, ",")).SetAudience(in.Audience).SetHomePos(in.Pos).SetCardURL(in.URL).Exec(ctx)
	})
}

// SetAppAway 把应用的卡片都收起来，或者放出来。它别的功能照常。
func (s *Service) SetAppAway(ctx context.Context, actor *ent.User, id int, away bool) (*ent.App, error) {
	return s.changeApp(ctx, actor, id, func(tx *ent.Tx, a *ent.App) error {
		return tx.App.UpdateOne(a).SetAway(away).Exec(ctx)
	})
}

// ShownApps 是现在能露面的应用，按首页的先后。大多数站一个都没有，网页层存着，不用每一页都查（见 web 包 cards.go）。
func (s *Service) ShownApps(ctx context.Context) ([]*ent.App, error) {
	as, err := s.db.App.Query().Where(app.Disabled(false), app.Away(false), app.PlacesNEQ("")).WithUser().
		Order(app.ByHomePos(), app.ByID()).All(ctx)
	return slices.DeleteFunc(as, s.AppKeyLost), err
}

// ---- 看 ----

// CardView 是画一张卡片要的东西。
type CardView struct {
	App   *ent.App
	ID    int // 大家看的那一张的编号
	Place string
	Card  *Card // 应用还没给内容时是 nil

	People []*ent.User // 头像，只有同意过这个应用的人
	Seats  []CardSeatView
	In     bool // 看的人在头像或者座位里
	Owner  bool // 看的人是把它放进帖子的楼主

	Thread    int
	Hidden    bool // 主页上的，本人关掉了
	Mine      bool // 只给他看的那一张
	Stale     bool // 太久没更新
	UpdatedAt time.Time
}

// CardSeatView 是一个座位。Taken 是有人坐着；User 是 nil 时不知道是谁（他没同意过这个应用），画一个空头像。
type CardSeatView struct {
	User  *ent.User
	Text  string
	Taken bool
	Me    bool
}

func cardSlot(place string, id int) string {
	switch place {
	case PlaceThread:
		return "t" + strconv.Itoa(id)
	case PlaceUser:
		return "u" + strconv.Itoa(id)
	}
	return PlaceHome
}

func placeOf(slot string) string {
	switch slot[0] {
	case 't':
		return PlaceThread
	case 'u':
		return PlaceUser
	}
	return PlaceHome
}

func viewerSlot(slot string, viewer int) string { return slot + "@" + strconv.Itoa(viewer) }

func idOf(u *ent.User) int {
	if u == nil {
		return 0
	}
	return u.ID
}

// placed 从 apps 里挑出 viewer 看得到、开着 place 的。
func placed(apps []*ent.App, viewer *ent.User, place string) map[int]*ent.App {
	out := map[int]*ent.App{}
	for _, a := range apps {
		if AppIn(a, place) && AppSeen(a, viewer) {
			out[a.ID] = a
		}
	}
	return out
}

// HomeCards 是首页上给 viewer 看的卡片，最多两张。apps 是 ShownApps 给的，下面两个也一样。
func (s *Service) HomeCards(ctx context.Context, apps []*ent.App, viewer *ent.User) ([]*CardView, error) {
	in := placed(apps, viewer, PlaceHome)
	vs, err := s.cardViews(ctx, in, viewer, false, appcard.SlotIn(PlaceHome, viewerSlot(PlaceHome, idOf(viewer))))
	if err != nil {
		return nil, err
	}
	slices.SortFunc(vs, func(a, b *CardView) int {
		if d := a.App.HomePos - b.App.HomePos; d != 0 {
			return d
		}
		return a.App.ID - b.App.ID
	})
	return vs[:min(len(vs), MaxHomeCards)], nil
}

// ThreadCard 是主题 id 里的卡片，没有时返回 nil。
func (s *Service) ThreadCard(ctx context.Context, apps []*ent.App, id int, viewer *ent.User) (*CardView, error) {
	vs, err := s.cardViews(ctx, placed(apps, viewer, PlaceThread), viewer, false, appcard.ThreadID(id))
	if err != nil || len(vs) == 0 {
		return nil, err
	}
	return vs[0], nil
}

// UserCards 是 owner 主页上的几行。他自己关掉的不在里面。
func (s *Service) UserCards(ctx context.Context, apps []*ent.App, owner int, viewer *ent.User) ([]*CardView, error) {
	return s.cardViews(ctx, placed(apps, viewer, PlaceUser), viewer, false, appcard.UserID(owner), appcard.ThreadIDIsNil(), appcard.Hidden(false))
}

// Card 按编号找一张大家看的卡片给 viewer。看不到的当作没有。帖子里的，能不能看那个主题由调用的人查。
func (s *Service) Card(ctx context.Context, apps []*ent.App, id int, viewer *ent.User) (*CardView, error) {
	row, err := s.db.AppCard.Query().Where(appcard.ID(id), appcard.ViewerIDIsNil()).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	// 收起来的也找得到：刚收起来，还能在原地放回来。
	vs, err := s.cardViews(ctx, placed(apps, viewer, placeOf(row.Slot)), viewer, true, appcard.AppID(row.AppID), appcard.SlotIn(row.Slot, viewerSlot(row.Slot, idOf(viewer))))
	if err == nil && len(vs) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return vs[0], nil
}

// AppPreview 是后台预览用的：大家看到的那张，最近更新的一张，没发过返回 nil。
func (s *Service) AppPreview(ctx context.Context, a *ent.App) (*CardView, error) {
	for _, own := range []predicate.AppCard{appcard.Slot(PlaceHome), appcard.ThreadIDNotNil(), appcard.ThreadIDIsNil()} {
		row, err := s.db.AppCard.Query().Where(appcard.AppID(a.ID), appcard.ViewerIDIsNil(), appcard.BodyNEQ(""), own).
			Order(appcard.ByUpdatedAt(entsql.OrderDesc()), appcard.ByID(entsql.OrderDesc())).First(ctx)
		if ent.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		vs, err := s.cardViews(ctx, map[int]*ent.App{a.ID: a}, nil, true, appcard.ID(row.ID))
		if err != nil || len(vs) == 0 {
			return nil, err
		}
		return vs[0], nil
	}
	return nil, nil
}

// cardViews 取出几张卡片，换成给 viewer 看的样子：有只给他看的就用那一张，他收起来的应用去掉（all 时不去）。
func (s *Service) cardViews(ctx context.Context, apps map[int]*ent.App, viewer *ent.User, all bool, where ...predicate.AppCard) ([]*CardView, error) {
	if len(apps) == 0 {
		return nil, nil
	}
	ids, me, now := make([]int, 0, len(apps)), idOf(viewer), s.Now()
	for id := range apps {
		ids = append(ids, id)
	}
	open := appcard.ViewerIDIsNil()
	if me != 0 {
		open = appcard.Or(open, appcard.And(appcard.ViewerID(me), appcard.UntilGT(now)))
	}
	rows, err := s.db.AppCard.Query().Where(append(where, appcard.AppIDIn(ids...), open)...).Order(appcard.ByID()).All(ctx)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	hides := map[int]bool{}
	if me != 0 && !all {
		if hides, err = s.appHides(ctx, me); err != nil {
			return nil, err
		}
	}
	mine := map[[2]string]*ent.AppCard{}
	for _, r := range rows {
		if r.ViewerID != nil {
			slot, _, _ := strings.Cut(r.Slot, "@")
			mine[[2]string{strconv.Itoa(r.AppID), slot}] = r
		}
	}
	var out []*CardView
	for _, r := range rows {
		if r.ViewerID != nil || hides[r.AppID] {
			continue
		}
		v := &CardView{App: apps[r.AppID], ID: r.ID, Place: placeOf(r.Slot), Hidden: r.Hidden, UpdatedAt: r.UpdatedAt}
		if r.ThreadID != nil {
			v.Thread, v.Owner = *r.ThreadID, me != 0 && r.UserID != nil && *r.UserID == me
		}
		body := r.Body
		if m := mine[[2]string{strconv.Itoa(r.AppID), r.Slot}]; m != nil {
			body, v.Mine = m.Body, true
		} else {
			v.Stale = r.Until != nil && !r.Until.After(now)
		}
		if body == "" && !v.Owner {
			continue // 刚放进来，应用还没给内容：只有楼主看得到
		}
		if body != "" {
			v.Card = &Card{}
			if err := json.Unmarshal([]byte(body), v.Card); err != nil {
				continue // 以后的版本写的，退回来以后认不得
			}
		}
		if err := s.fillCard(ctx, v, viewer); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// CardWith 是把 v 里的内容换成 c，应用刚回了一张、不用存的时候用。
func (s *Service) CardWith(ctx context.Context, v *CardView, c *Card, viewer *ent.User) (*CardView, error) {
	x := *v
	x.Card, x.People, x.Seats, x.In, x.Stale, x.Mine = c, nil, nil, false, false, true
	return &x, s.fillCard(ctx, &x, viewer)
}

// fillCard 把卡片上的用户编号换成人。没同意过这个应用的、注销了的不画：应用说他在里面，不等于他愿意露出来。
func (s *Service) fillCard(ctx context.Context, v *CardView, viewer *ent.User) error {
	if v.Card == nil {
		return nil
	}
	who := map[int]*ent.User{}
	if ids := v.Card.memberIDs(); len(ids) > 0 {
		gs, err := s.db.AppGrant.Query().Where(appgrant.AppID(v.App.ID), appgrant.UserIDIn(ids...)).WithUser().All(ctx)
		if err != nil {
			return err
		}
		for _, g := range gs {
			if u := g.Edges.User; u != nil && !IsDeleted(u) {
				who[u.ID] = u
			}
		}
	}
	me := idOf(viewer)
	for _, id := range v.Card.People {
		if u := who[id]; u != nil {
			v.People = append(v.People, u)
			v.In = v.In || u.ID == me
		}
	}
	for _, x := range v.Card.Seats {
		seat := CardSeatView{User: who[x.MemberID], Text: x.Text, Taken: x.MemberID > 0}
		seat.Me = seat.User != nil && seat.User.ID == me
		v.In = v.In || seat.Me
		v.Seats = append(v.Seats, seat)
	}
	return nil
}

// Buttons 是 viewer 看得到的按钮。
func (v *CardView) Buttons() []CardButton {
	var out []CardButton
	for _, b := range v.Card.Buttons {
		if b.For == CardForIn && !v.In || b.For == CardForOut && v.In || b.For == CardForOwner && !v.Owner {
			continue
		}
		out = append(out, b)
	}
	return out
}

// ---- 应用来放 ----

// CardAt 是放在哪：主题里的写 Thread，主页上的写 Member；Viewer 不是 0 时只给这个人看。
type CardAt struct {
	Place  string
	Thread int
	Member int
	Viewer int
}

func (at CardAt) slot() string {
	id := at.Thread
	if at.Place == PlaceUser {
		id = at.Member
	}
	slot := cardSlot(at.Place, id)
	if at.Viewer != 0 {
		slot = viewerSlot(slot, at.Viewer)
	}
	return slot
}

// SetCard 是应用发来一张卡片，换掉原来那张。until 是到什么时候算太久没更新（只给一个人看的，是留到什么时候）。
func (s *Service) SetCard(ctx context.Context, a *ent.App, at CardAt, c *Card, until *time.Time) (*ent.AppCard, error) {
	if !AppIn(a, at.Place) {
		return nil, ErrAppPlace
	}
	if at.Place == PlaceUser && (c.Asks() || len(c.Buttons)+len(c.Options)+len(c.Seats)+len(c.People) > 0 || c.Image != "" || c.Time != nil) {
		return nil, FormError{"card": "err.card_user"} // 主页上只有一行，画不下的不收
	}
	if err := s.CardImage(ctx, a, c); err != nil {
		return nil, err
	}
	body, err := c.encode()
	if err != nil {
		return nil, err
	}
	var id int
	err = s.tx(ctx, func(tx *ent.Tx) error {
		now := s.Now()
		up := tx.AppCard.Create().SetAppID(a.ID).SetSlot(at.slot()).SetBody(body).SetNillableUntil(until).SetCreatedAt(now).SetUpdatedAt(now)
		if at.Viewer != 0 {
			up.SetViewerID(at.Viewer)
		}
		switch at.Place {
		case PlaceThread:
			// 帖子里的要楼主先放进来（PlaceCard），应用不能自己往帖子里塞。
			row, err := tx.AppCard.Query().Where(appcard.AppID(a.ID), appcard.Slot(cardSlot(PlaceThread, at.Thread))).Only(ctx)
			if ent.IsNotFound(err) {
				return ErrAppSlot
			}
			if err != nil {
				return err
			}
			up.SetThreadID(at.Thread).SetNillableUserID(row.UserID)
		case PlaceUser:
			g, err := grantOf(ctx, tx.AppGrant, at.Member, a.ID)
			if err != nil {
				return err
			}
			if !GrantHas(g, ScopeCard) {
				return ErrAppGrant
			}
			up.SetUserID(at.Member)
		}
		id, err = up.OnConflictColumns(appcard.FieldAppID, appcard.FieldSlot).
			Update(func(u *ent.AppCardUpsert) {
				u.SetBody(body).SetUpdatedAt(now)
				if until == nil {
					u.ClearUntil()
				} else {
					u.SetUntil(*until)
				}
			}).ID(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.db.AppCard.Get(ctx, id)
}

// CardImage 看卡片上的图是不是传到论坛里的，换成库里存的地址。别处的图不行：大家的浏览器会连过去。
func (s *Service) CardImage(ctx context.Context, a *ent.App, c *Card) error {
	if c.Image == "" {
		return nil
	}
	link := c.Image
	if i := strings.Index(link, "/uploads/"); i >= 0 {
		link = link[i:] // 接口返回的是完整的地址
	}
	q := s.db.Upload.Query().Where(upload.URLIn(link, c.Image))
	if m := picFileRe.FindStringSubmatch(c.Image); m != nil {
		q.Where(upload.Hash(m[1]))
	} else {
		q.Where(upload.TokenID(-a.ID)) // 外部图床会改文件名，只能一张一张地对：只对它自己传的
	}
	u, err := q.First(ctx)
	if ent.IsNotFound(err) {
		return FormError{"card.image": "err.card_image"}
	}
	if err == nil {
		c.Image = u.URL
	}
	return err
}

// AppCards 是应用放着的卡片，只给一个人看的不算，后放的在前。
func (s *Service) AppCards(ctx context.Context, a *ent.App, page int) ([]*ent.AppCard, bool, error) {
	rows, err := s.db.AppCard.Query().Where(appcard.AppID(a.ID), appcard.ViewerIDIsNil()).Order(appcard.ByID(entsql.OrderDesc())).
		Offset((max(page, 1) - 1) * CardsPerPage).Limit(CardsPerPage + 1).All(ctx)
	if err != nil {
		return nil, false, err
	}
	return rows[:min(len(rows), CardsPerPage)], len(rows) > CardsPerPage, nil
}

// PlaceName 是这张卡片放在哪种地方。
func PlaceName(c *ent.AppCard) string { return placeOf(c.Slot) }

// DropCard 是应用自己拿掉一张卡片，连同只给某个人看的那些。
func (s *Service) DropCard(ctx context.Context, a *ent.App, at CardAt) error {
	return s.tx(ctx, func(tx *ent.Tx) error { return dropSlot(ctx, tx, a.ID, at.slot()) })
}

func dropSlot(ctx context.Context, tx *ent.Tx, appID int, slot string) error {
	n, err := tx.AppCard.Delete().Where(appcard.AppID(appID), appcard.Or(appcard.Slot(slot), appcard.SlotHasPrefix(slot+"@"))).Exec(ctx)
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// DropViews 去掉只给某个人看的：大家看的那张换了，按下去的人看到的也该跟着换。
func (s *Service) DropViews(ctx context.Context, a *ent.App, at CardAt) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		_, err := tx.AppCard.Delete().Where(appcard.AppID(a.ID), appcard.SlotHasPrefix(at.slot()+"@")).Exec(ctx)
		return err
	})
}

// AppCharged 是应用为这一次点击扣了他多少星砂：key 是这次点击的编号，应用照说明用它（或者它开头的）做 key 的都算；
// 没照着做的，看 since 以后有没有动过。退回来的、又加上的抵掉。没说结果的时候告诉他扣没扣，不让他猜。
func (s *Service) AppCharged(ctx context.Context, a *ent.App, userID int, key string, since time.Time) (int, error) {
	n, err := sumCoins(ctx, s.db.AppCoin.Query().Where(appcoin.AppID(a.ID), appcoin.UserID(userID),
		appcoin.Or(appcoin.KeyHasPrefix(key), appcoin.KeyHasPrefix(refundPrefix+key), appcoin.CreatedAtGTE(since))))
	return max(-n, 0), err
}

// CleanupCards 删掉过了时间的、只给一个人看的卡片。
func (s *Service) CleanupCards(ctx context.Context) (int, error) {
	old := appcard.And(appcard.ViewerIDNotNil(), appcard.UntilLT(s.Now()))
	if any, err := s.db.AppCard.Query().Where(old).Exist(ctx); err != nil || !any {
		return 0, err
	}
	var n int
	return n, s.tx(ctx, func(tx *ent.Tx) (err error) {
		n, err = tx.AppCard.Delete().Where(old).Exec(ctx)
		return err
	})
}

// ---- 楼主放进帖子 ----

// CanPlaceCard 说明 u 能不能往主题里放卡片：只有楼主。匿名主题不行，应用会知道楼主是谁。
func CanPlaceCard(u *ent.User, t *ent.Thread) bool {
	return u != nil && u.ID == t.AuthorID && !t.Anonymous && !t.Locked && t.DeletedAt == nil
}

// PlaceCard 是楼主把一个应用的卡片放进自己的主题，内容等应用来给。一个主题只放一张。
func (s *Service) PlaceCard(ctx context.Context, u *ent.User, a *ent.App, t *ent.Thread) (*ent.AppCard, error) {
	if !CanPlaceCard(u, t) {
		return nil, ErrForbidden
	}
	if !AppIn(a, PlaceThread) || !AppSeen(a, u) {
		return nil, ErrAppPlace
	}
	var row *ent.AppCard
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockUser(ctx, tx, u.ID); err != nil {
			return err
		}
		has, err := tx.AppCard.Query().Where(appcard.ThreadID(t.ID), appcard.ViewerIDIsNil()).Exist(ctx)
		if err != nil {
			return err
		}
		if has {
			return ErrCardHas
		}
		row, err = tx.AppCard.Create().SetAppID(a.ID).SetSlot(cardSlot(PlaceThread, t.ID)).SetThreadID(t.ID).SetUserID(u.ID).
			SetCreatedAt(s.Now()).SetUpdatedAt(s.Now()).Save(ctx)
		return err
	})
	return row, err
}

// TakeCard 把帖子里的卡片拿掉，楼主和管得了这个版块的版主都行。
func (s *Service) TakeCard(ctx context.Context, u *ent.User, t *ent.Thread, id int) (*ent.AppCard, error) {
	row, err := s.db.AppCard.Query().Where(appcard.ID(id), appcard.ThreadID(t.ID), appcard.ViewerIDIsNil()).WithApp().Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if u == nil || u.ID != t.AuthorID && !CanModerateThread(u, t) {
		return nil, ErrForbidden
	}
	return row, s.tx(ctx, func(tx *ent.Tx) error { return dropSlot(ctx, tx, row.AppID, row.Slot) })
}

// ---- 用户自己管 ----

func (s *Service) appHides(ctx context.Context, userID int) (map[int]bool, error) {
	rows, err := s.db.AppHide.Query().Where(apphide.UserID(userID)).All(ctx)
	out := map[int]bool{}
	for _, r := range rows {
		out[r.AppID] = true
	}
	return out, err
}

// HideApp 是 userID 不想再看到这个应用的卡片，或者又想看了。
func (s *Service) HideApp(ctx context.Context, userID, appID int, hide bool) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		if !hide {
			_, err := tx.AppHide.Delete().Where(apphide.UserID(userID), apphide.AppID(appID)).Exec(ctx)
			return err
		}
		if ok, err := tx.App.Query().Where(app.ID(appID)).Exist(ctx); err != nil {
			return err
		} else if !ok {
			return ErrNotFound
		}
		return tx.AppHide.Create().SetUserID(userID).SetAppID(appID).SetCreatedAt(s.Now()).
			OnConflictColumns(apphide.FieldUserID, apphide.FieldAppID).Ignore().Exec(ctx)
	})
}

// HiddenApps 是 userID 收起来的应用。
func (s *Service) HiddenApps(ctx context.Context, userID int) ([]*ent.App, error) {
	return s.db.App.Query().Where(app.HasHidesWith(apphide.UserID(userID))).Order(app.ByID()).All(ctx)
}

// ProfileCards 说明 userID 的主页上有哪几个应用写了一行：应用编号 → 是不是露着。
func (s *Service) ProfileCards(ctx context.Context, userID int) (map[int]bool, error) {
	rows, err := s.db.AppCard.Query().Where(appcard.UserID(userID), appcard.ThreadIDIsNil(), appcard.ViewerIDIsNil()).All(ctx)
	out := map[int]bool{}
	for _, r := range rows {
		out[r.AppID] = !r.Hidden
	}
	return out, err
}

// ShowProfileCard 是本人选要不要在主页上露出这个应用的那一行。
func (s *Service) ShowProfileCard(ctx context.Context, userID, appID int, show bool) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		n, err := tx.AppCard.Update().Where(appcard.AppID(appID), appcard.Slot(cardSlot(PlaceUser, userID))).SetHidden(!show).Save(ctx)
		if err == nil && n == 0 {
			return ErrNotFound
		}
		return err
	})
}

// dropCards 去掉和这个人有关的卡片：他主页上的、只给他看的，appID 是 0 时所有应用的都算，他放进帖子的也算。
func dropCards(ctx context.Context, tx *ent.Tx, userID, appID int) (int, error) {
	p := appcard.Or(appcard.UserID(userID), appcard.ViewerID(userID))
	if appID != 0 {
		p = appcard.And(appcard.AppID(appID), appcard.Or(appcard.ViewerID(userID), appcard.And(appcard.UserID(userID), appcard.ThreadIDIsNil())))
	}
	return tx.AppCard.Delete().Where(p).Exec(ctx)
}

// CardThread 是一张卡片放在哪个主题里，不在主题里的当作没有。
func (s *Service) CardThread(ctx context.Context, id int) (*ent.Thread, error) {
	t, err := s.db.AppCard.Query().Where(appcard.ID(id), appcard.ViewerIDIsNil()).QueryThread().Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	return t, err
}
