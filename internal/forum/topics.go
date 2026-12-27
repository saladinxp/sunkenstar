package forum

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
)

// 每日话题：自带 30 个，管理员在后台能改成自己的（一行一个），每天按日期轮到一个，显示在首页顶上。
// 从话题点"聊两句"去发帖，标题先填好话题，发出去的主题记着是哪天的哪个话题；首页上能看到今天有几个人在聊。

// 话题的上限。整串话题存成一个设置项，设置的值最长 4000 字节（中文一个字 3 字节），
// 所以除了个数和每个的长度，加起来也有上限：中文大约 1300 个字。
const (
	MaxTopics     = 100
	MaxTopicRunes = 60
	TopicThreads  = 3 // 首页话题卡上列几个今天的话题帖

	maxSettingValue = 4000 // settings.value 的上限（字节），见 ent/schema/setting.go
)

const topicsKey = "daily_topics"

// DailyTopics 是话题列表：后台写过的用后台的（own 为 true，清空了就是空的），没写过的用自带的（BuiltinTopics）。
func (s *Service) DailyTopics(ctx context.Context) (ts []string, own bool, err error) {
	v, err := s.setting(ctx, topicsKey)
	if err != nil {
		return nil, false, err
	}
	if v == "" {
		if s.BuiltinTopics != nil {
			ts = s.BuiltinTopics()
		}
		return ts, false, nil
	}
	if err := json.Unmarshal([]byte(v), &ts); err != nil {
		return nil, false, err
	}
	return ts, true, nil
}

// TopicLines 把后台文本框里的话题拆成一行一个：去掉首尾空白、合并中间的空白，空行和重复的不算。
func TopicLines(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.Join(strings.Fields(line), " ")
		if line == "" || seen[line] {
			continue
		}
		seen[line] = true
		out = append(out, line)
	}
	return out
}

// SetDailyTopics 保存话题列表（只有管理员能改）。一个都不写就是关掉每日话题。
func (s *Service) SetDailyTopics(ctx context.Context, actor *ent.User, topics []string) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	switch {
	case len(topics) > MaxTopics:
		return FormError{"topics": "err.topics_many"}
	}
	for _, t := range topics {
		if utf8.RuneCountInString(t) > MaxTopicRunes {
			return FormError{"topics": "err.topic_long"}
		}
	}
	value := "[]" // 空的也要存：没存过的站用自带的话题
	if len(topics) > 0 {
		b, err := json.Marshal(topics)
		if err != nil {
			return err
		}
		value = string(b)
	}
	if len(value) > maxSettingValue {
		return FormError{"topics": "err.topics_size"}
	}
	old, _, _ := s.DailyTopics(ctx)
	var ch []SetChange
	if c, ok := ListChange("topics.list", old, topics); ok {
		ch = []SetChange{c}
	}
	return s.saveSettings(ctx, actor, "front", ch, topicsKey, value)
}

// Topic 是某一天的话题。
type Topic struct {
	Day  string // 2006-01-02，站点时区
	Text string
}

// TodayTopic 是今天的话题：从 1970-01-01 起第几天，对话题个数取余。话题关着时 ok 为 false。
// 话题列表改了以后，今天的话题可能跟着变，已经发的话题帖还记着原来的话题。
func (s *Service) TodayTopic(ctx context.Context) (Topic, bool, error) {
	ts, _, err := s.DailyTopics(ctx)
	if err != nil || len(ts) == 0 {
		return Topic{}, false, err
	}
	day := s.day(s.Now())
	d, _ := time.Parse(time.DateOnly, day)
	n := int(d.Unix() / 86400)
	return Topic{Day: day, Text: ts[n%len(ts)]}, true, nil
}

// topicFor 是发帖时带着的话题：只认今天的（过了零点才发出去的就不算话题帖了）。
func (s *Service) topicFor(ctx context.Context, day string) (Topic, bool) {
	if day == "" {
		return Topic{}, false
	}
	t, ok, err := s.TodayTopic(ctx)
	if err != nil || !ok || t.Day != day {
		return Topic{}, false
	}
	return t, true
}

// TopicThreads 是某一天的话题帖（没删的，只算谁都能看的版块），最新的在前，最多 limit 个；还有一共几个。
func (s *Service) TopicThreads(ctx context.Context, day string, limit int) ([]*ent.Thread, int, error) {
	hidden, err := s.hiddenFrom(ctx, 0)
	if err != nil {
		return nil, 0, err
	}
	q := s.db.Thread.Query().Where(append(outside(hidden), thread.TopicDay(day), thread.DeletedAtIsNil())...)
	n, err := q.Clone().Count(ctx)
	if err != nil || n == 0 {
		return nil, n, err
	}
	ts, err := q.Order(thread.ByCreatedAt(entsql.OrderDesc()), thread.ByID(entsql.OrderDesc())).
		Limit(limit).WithAuthor().All(ctx)
	return ts, n, err
}
