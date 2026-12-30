//go:build !linux

package db

import "time"

// 别的系统没有这一项，只靠保活。
func setQuiet(uintptr, time.Duration) error { return nil }
