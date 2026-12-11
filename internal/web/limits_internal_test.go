package web

import (
	"testing"

	"golang.org/x/time/rate"
)

func TestIPKey(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.7": "203.0.113.7", "2001:db8:1:2:3:4:5:6": "2001:db8:1:2::/64", "2001:db8:1:2:ffff::1": "2001:db8:1:2::/64",
		"2001:db8:1:3::1": "2001:db8:1:3::/64", "": "", "bad": "bad",
	} {
		if got := ipKey(in); got != want {
			t.Errorf("ipKey(%q) = %q，应为 %q", in, got, want)
		}
	}
}

func TestUserLimiterSharedIP(t *testing.T) {
	l := newUserLimiter(rate.Limit(0.0001), 2)
	n := 0
	for range 100 {
		if l.ip.allow("ip") {
			n++
		}
	}
	if n != 2*sharedIP {
		t.Fatalf("同一个 IP 上所有人加起来 %d 次，应为 %d", n, 2*sharedIP)
	}
	if !l.allow("a") || !l.allow("a") || l.allow("a") || !l.allow("b") {
		t.Fatal("每个人各算各的")
	}
	l.forget("a")
	if !l.allow("a") {
		t.Fatal("忘掉以后重新算")
	}
	l.cleanup(0)
	if len(l.m) != 0 || len(l.ip.m) != 0 {
		t.Fatal("清理时两张表都要清")
	}
}
