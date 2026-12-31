package web

import (
	"net/http"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

// 外接应用放卡片的接口（见 forum 包 appcards.go）。按钮按下去是反过来的，论坛去问应用，见 cards.go。

func init() { apiOps = append(apiOps, cardOps...) }

var (
	pPlace      = apiParam{name: "place", kind: kindString, required: true, enum: forum.CardPlaces, doc: bi{"放在哪：home 首页，thread 帖子里，user 个人主页", "Where: home for the front page, thread for inside a thread, user for a profile"}}
	pCardThread = apiParam{name: "thread_id", kind: kindInt, doc: bi{"哪个主题，place 是 thread 时要写。楼主先把你的卡片放进来了才行", "Which thread, needed when place is thread. The thread's author has to place your card there first"}}
	pCardMember = apiParam{name: "member_id", kind: kindInt, doc: bi{"谁的主页，place 是 user 时要写。他要同意过", "Whose profile, needed when place is user. They must have agreed"}}
	pCardViewer = apiParam{name: "viewer_id", kind: kindInt, doc: bi{"只给这个用户看，别人看到的还是原来那张。比如他答完了题", "Show this version to one member only; everyone else keeps seeing the shared card. For example, after they answered"}}
)

var cardOps = []apiOp{
	{
		name: "set_card", method: http.MethodPost, path: "/cards", scopes: []string{forum.ScopeCard}, quiet: true,
		doc: bi{
			"放一张卡片，或者换掉原来那张。你只给内容，长什么样由论坛画；格式见下面“卡片”一节。内容变了就再发一次，不用一直发一样的。",
			"Put up a card, or replace the one that's there. You send the content and the forum draws it; the format is under Cards below. Send it again when something changes; there is no need to resend the same card.",
		},
		params: []apiParam{
			pPlace, pCardThread, pCardMember, pCardViewer,
			{name: "card", kind: kindObject, required: true, doc: bi{"卡片的内容", "What's on the card"}},
			{name: "minutes", kind: kindInt, doc: bi{"多少分钟里没有新的就算过期，画成灰的，最多 43200。不写是一直有效。写了 viewer_id 的，是给他留多久，过了就看回大家的那张，不写是一天，最多 10080", "After this many minutes without an update the card counts as stale and turns grey, up to 43200. Leave it out for no limit. With viewer_id it is how long they keep their own version before going back to the shared one: a day by default, up to 10080"}},
			{name: "reset", kind: kindBool, doc: bi{"大家的那张换成新的了，把以前只给某个人看的都去掉。比如到了新的一题", "The shared card starts over: drop every version made for one member. For example, a new question"}},
		},
		run: apiSetCard,
	},
	{
		name: "list_cards", method: http.MethodGet, path: "/cards", scopes: []string{forum.ScopeCard},
		doc:    bi{"列出你放着的卡片，后放的在前，一页 100 张。只给某个人看的不算。放进了帖子、你还没给内容的，empty 是 true。", "List the cards you have up, newest first, 100 per page. Versions for one member are left out. Those placed in a thread that you haven't filled in yet have empty set to true."},
		params: []apiParam{{name: "page", kind: kindInt, doc: bi{"第几页", "Page number"}}},
		run: func(s *Server, c *apiCall) (any, error) {
			rows, more, err := s.svc.AppCards(c.ctx, c.app, clampPage(c.num("page", 1)))
			if err != nil {
				return nil, err
			}
			out := cardsJSON{Cards: []cardJSON{}, HasMore: more}
			for _, x := range rows {
				out.Cards = append(out.Cards, cardOf(x))
			}
			return out, nil
		},
	},
	{
		name: "delete_card", method: http.MethodDelete, path: "/cards", scopes: []string{forum.ScopeCard}, quiet: true, destroys: true,
		doc:    bi{"拿掉一张卡片。帖子里的拿掉以后，要楼主重新放才能再放。", "Take a card down. Once removed from a thread, its author has to place it again."},
		params: []apiParam{pPlace, pCardThread, pCardMember, pCardViewer},
		run: func(s *Server, c *apiCall) (any, error) {
			at, err := cardAt(c)
			if err != nil {
				return nil, err
			}
			return okJSON{OK: true}, s.svc.DropCard(c.ctx, c.app, at)
		},
	},
}

type cardsJSON struct {
	Cards   []cardJSON `json:"cards"`
	HasMore bool       `json:"has_more"`
}

type cardJSON struct {
	ID        int        `json:"id"`
	Place     string     `json:"place"`
	Thread    *int       `json:"thread_id,omitempty"`
	Member    *int       `json:"member_id,omitempty"` // 主页上的是谁的主页，帖子里的是谁放进来的
	Viewer    *int       `json:"viewer_id,omitempty"`
	Empty     bool       `json:"empty,omitempty"`
	Hidden    bool       `json:"hidden,omitempty"` // 主页上的：本人不想露出来
	Until     *time.Time `json:"until,omitempty"`
	UpdatedAt time.Time  `json:"updated_at"`
}

func cardOf(x *ent.AppCard) cardJSON {
	return cardJSON{
		ID: x.ID, Place: forum.PlaceName(x), Thread: x.ThreadID, Member: x.UserID, Viewer: x.ViewerID,
		Empty: x.Body == "", Hidden: x.Hidden, Until: x.Until, UpdatedAt: x.UpdatedAt,
	}
}

// cardAt 是参数里写的放在哪，少写了哪个主题、谁的主页时说一声。
func cardAt(c *apiCall) (forum.CardAt, error) {
	at := forum.CardAt{Place: c.str("place"), Viewer: c.num("viewer_id", 0)}
	switch at.Place {
	case forum.PlaceThread:
		if at.Thread = c.num("thread_id", 0); at.Thread <= 0 {
			return at, forum.FormError{"thread_id": "api.err.required"}
		}
	case forum.PlaceUser:
		if at.Member = c.num("member_id", 0); at.Member <= 0 {
			return at, forum.FormError{"member_id": "api.err.required"}
		}
	}
	return at, nil
}

func apiSetCard(s *Server, c *apiCall) (any, error) {
	at, err := cardAt(c)
	if err != nil {
		return nil, err
	}
	if at.Viewer != 0 {
		if _, err := s.svc.Member(c.ctx, at.Viewer); err != nil {
			return nil, err
		}
	}
	card, err := forum.ParseCard(c.app, c.object("card"))
	if err != nil {
		return nil, err
	}
	x, err := s.svc.SetCard(c.ctx, c.app, at, card, cardUntil(s.svc.Now(), at, c.num("minutes", 0)))
	if err != nil {
		return nil, err
	}
	s.wakeApp(c.app)
	if c.on("reset", false) && at.Viewer == 0 {
		if err := s.svc.DropViews(c.ctx, c.app, at); err != nil {
			return nil, err
		}
	}
	return cardOf(x), nil
}

// cardUntil 是这张卡片到什么时候。大家看的没写就一直有效；只给一个人看的没写是一天。
func cardUntil(now time.Time, at forum.CardAt, minutes int) *time.Time {
	most := forum.MaxCardMinutes
	if at.Viewer != 0 {
		most = forum.MaxCardKeep
		if minutes <= 0 {
			minutes = 24 * 60
		}
	}
	if minutes <= 0 {
		return nil
	}
	t := now.Add(time.Duration(min(minutes, most)) * time.Minute)
	return &t
}
