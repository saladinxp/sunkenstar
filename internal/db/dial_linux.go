package db

import (
	"syscall"
	"time"
)

const tcpUserTimeout = 0x12 // TCP_USER_TIMEOUT，标准库里没有

// setQuiet 让发出去的数据过了 d 还没有回音时断开。只靠保活不够：有数据没送到时，系统不发保活包。
func setQuiet(fd uintptr, d time.Duration) error {
	return syscall.SetsockoptInt(int(fd), syscall.IPPROTO_TCP, tcpUserTimeout, int(d.Milliseconds()))
}
