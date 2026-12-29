package views

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// PurgeData 是彻底删除的确认页。
type PurgeData struct {
	Replies bool // 删的是楼层
	Plan    *forum.PurgePlan
	By      map[int]*ent.User // 当初删帖的人
	Back    string            // 不删了回哪里
}

// purgeURL 是彻底删除一个主题（或者一层楼）的确认页，back 是不删了回哪里。
func purgeURL(replies bool, id int, back string) string {
	q := url.Values{"tab": {"bin"}, "id": {strconv.Itoa(id)}, "back": {back}}
	if replies {
		q.Set("tab", "replies_bin")
	}
	return "/admin/posts/purge?" + q.Encode()
}

func (d PurgeData) tab() string {
	if d.Replies {
		return "replies_bin"
	}
	return "bin"
}

// n 是几个主题、几层楼写成的字，key 后面接 _one（一个）、_many，回复的再加 _re。
func (d PurgeData) n(ctx context.Context, key string) string {
	n := len(d.Plan.Items)
	if d.Replies {
		key += "_re"
	}
	if n == 1 {
		return i18n.T(ctx, key+"_one")
	}
	return i18n.T(ctx, key, n)
}

func (d PurgeData) title(ctx context.Context) string {
	if len(d.Plan.Items) == 0 {
		return i18n.T(ctx, "purge.none")
	}
	return d.n(ctx, "purge.heading")
}

// intro 是标题下面的一句：一个都删不了时说为什么，跳过了几个时也说。
func (d PurgeData) intro(ctx context.Context) string {
	switch {
	case d.Plan.Wait > 0 && len(d.Plan.Items) == 0:
		return i18n.T(ctx, "purge.wait_all")
	case d.Plan.Wait > 0:
		return i18n.T(ctx, "purge.wait", d.Plan.Wait)
	case len(d.Plan.Items) == 0:
		return i18n.T(ctx, "purge.none_why")
	}
	return i18n.T(ctx, "purge.intro")
}

// picSum 是"4 张，删 3 张、留 1 张"。
func (d PurgeData) picSum(ctx context.Context) string {
	all, keep := len(d.Plan.Pics), 0
	for _, p := range d.Plan.Pics {
		if len(p.Uses) > 0 {
			keep++
		}
	}
	switch keep {
	case 0:
		return i18n.T(ctx, "purge.sum_all", all)
	case all:
		return i18n.T(ctx, "purge.sum_keep", all)
	}
	return i18n.T(ctx, "purge.sum", all, all-keep, keep)
}

// beyond 是论坛管不到的。
func (d PurgeData) beyond(ctx context.Context) string {
	keys := []string{"purge.beyond"}
	if d.Replies {
		keys = append(keys, "purge.beyond_quote")
	}
	var out []string
	for _, k := range keys {
		out = append(out, i18n.T(ctx, k))
	}
	if n := len(d.Plan.Out); n > 0 {
		out = append(out, i18n.T(ctx, "purge.beyond_host", n))
	}
	return strings.Join(out, i18n.T(ctx, "purge.sep"))
}

// useText 是还在用这张图的一个地方。
func useText(ctx context.Context, u forum.PicUse) string {
	if u.Thread == nil {
		return i18n.T(ctx, "purge.use_"+u.Kind)
	}
	if u.Floor > 1 {
		return i18n.T(ctx, "purge.use_floor", u.Thread.Title, u.Floor)
	}
	return i18n.T(ctx, "purge.use_thread", u.Thread.Title)
}
