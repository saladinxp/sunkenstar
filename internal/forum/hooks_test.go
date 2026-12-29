package forum

// SetRecentPosts 改搜索时先看最近多少层楼，返回改回去的函数。
func SetRecentPosts(n int) func() {
	old := recentPosts
	recentPosts = n
	return func() { recentPosts = old }
}

// SetManyTitles 改标题里有几个算很多，返回改回去的函数。
func SetManyTitles(n int) func() {
	old := manyTitles
	manyTitles = n
	return func() { manyTitles = old }
}

// SetSearchIndexed 假装有没有搜索索引，用来比较两种搜法的结果。
func (s *Service) SetSearchIndexed(v bool) { s.searchIndexed.Store(v) }

// HotBatch 是重算热度时一批多少个。
const HotBatch = hotBatch

// HoldSearches 占满所有搜索的位子，返回放开的函数。
func (s *Service) HoldSearches() func() {
	for range cap(s.searching) {
		s.searching <- struct{}{}
	}
	return func() {
		for range cap(s.searching) {
			<-s.searching
		}
	}
}

// SetBestPick 改最佳楼层先挑多少个出来细数，返回改回去的函数。
func SetBestPick(n int) func() {
	old := bestPick
	bestPick = n
	return func() { bestPick = old }
}
