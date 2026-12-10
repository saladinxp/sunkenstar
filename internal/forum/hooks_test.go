package forum

// SetRecentPosts 改搜索时先看最近多少层楼，返回改回去的函数。
func SetRecentPosts(n int) func() {
	old := recentPosts
	recentPosts = n
	return func() { recentPosts = old }
}

// SetSearchIndexed 假装有没有搜索索引，用来比较两种搜法的结果。
func (s *Service) SetSearchIndexed(v bool) { s.searchIndexed.Store(v) }

// HotBatch 是重算热度时一批多少个。
const HotBatch = hotBatch
