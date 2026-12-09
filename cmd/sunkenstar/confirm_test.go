package main

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestConfirmed(t *testing.T) {
	for in, want := range map[string]bool{"y\n": true, " YES \r\n": true, "y": true, "\n": false, "n\n": false, "yep\n": false, "": false} {
		if got := confirmed(context.Background(), strings.NewReader(in)); got != want {
			t.Errorf("%q：得到 %v，应该是 %v", in, got, want)
		}
	}

	// 一直没人回答时按了 Ctrl+C，马上算不同意。
	r, w := io.Pipe()
	defer w.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan bool, 1)
	go func() { done <- confirmed(ctx, r) }()
	cancel()
	select {
	case got := <-done:
		if got {
			t.Error("按了 Ctrl+C 不该算同意")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("按了 Ctrl+C 还在等")
	}
}
