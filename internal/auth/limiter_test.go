package auth

import (
	"fmt"
	"testing"
	"time"
)

func TestSharedExitBurstAndRefill(t *testing.T) {
	var l BurstLimiter
	now := time.Now()
	for i := 0; i < 40; i++ {
		if !l.Allow("shared", now) {
			t.Fatalf("同一出口第 %d 人被拒", i+1)
		}
	}
	for i := 0; i < 20; i++ {
		if !l.Allow("shared", now) {
			t.Fatal(i)
		}
	}
	if l.Allow("shared", now) {
		t.Fatal("超额应拒绝")
	}
	if !l.Allow("shared", now.Add(500*time.Millisecond)) {
		t.Fatal("令牌未恢复")
	}
	for i := 0; i < 40; i++ {
		if !l.Allow(fmt.Sprint(i), now) {
			t.Fatal(i)
		}
	}
}
