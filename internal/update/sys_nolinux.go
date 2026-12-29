//go:build !linux

package update

func noExec(string) bool { return false }
