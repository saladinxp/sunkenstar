package forum

import "testing"

// FixVisitSalt 让这个测试里数访客用的盐每次都一样：第一份全是 1，第二份全是 2。
// 盐是随机的时候，几个人里正好有两个落进同一格就会少数一个，三百次里有一次，测试就碰巧不过。
// 每份都不同，重启以后忘了接着用旧的盐照样查得出来。
func FixVisitSalt(t *testing.T) {
	old, n := newSalt, byte(0)
	newSalt = func(b []byte) {
		n++
		for i := range b {
			b[i] = n
		}
	}
	t.Cleanup(func() { newSalt = old })
}
