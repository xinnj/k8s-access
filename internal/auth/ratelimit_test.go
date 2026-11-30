package auth

import (
	"testing"
	"time"
)

func TestLoginLimiterBlocksAfterFailures(t *testing.T) {
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	limiter := NewLoginLimiter(3, time.Minute)
	limiter.now = func() time.Time { return now }

	key := "alice@example.com|192.0.2.1"
	if !limiter.Allow(key) {
		t.Fatal("new key is blocked")
	}

	for i := 0; i < 3; i++ {
		limiter.Fail(key)
	}
	if limiter.Allow(key) {
		t.Fatal("key is allowed after reaching the limit")
	}
	if !limiter.Allow("bob@example.com|192.0.2.1") {
		t.Fatal("one key's failures blocked another key")
	}

	now = now.Add(time.Minute)
	if !limiter.Allow(key) {
		t.Fatal("key is still blocked after the window")
	}
}

func TestLoginLimiterReset(t *testing.T) {
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	limiter := NewLoginLimiter(2, time.Minute)
	limiter.now = func() time.Time { return now }

	key := "carol@example.com|192.0.2.1"
	limiter.Fail(key)
	limiter.Fail(key)
	if limiter.Allow(key) {
		t.Fatal("key is allowed after reaching the limit")
	}
	limiter.Reset(key)
	if !limiter.Allow(key) {
		t.Fatal("Reset did not clear the failures")
	}
}
