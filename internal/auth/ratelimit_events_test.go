package auth

import (
	"testing"
	"time"
)

func TestEventLimiterWindow(t *testing.T) {
	current := time.Unix(1000, 0)
	limiter := NewEventLimiter(2, time.Minute)
	limiter.now = func() time.Time { return current }

	if !limiter.Allow("user") || !limiter.Allow("user") {
		t.Fatal("first two events must be allowed")
	}
	if limiter.Allow("user") {
		t.Fatal("third event in the window must be refused")
	}
	current = current.Add(61 * time.Second)
	if !limiter.Allow("user") {
		t.Fatal("event after the window must be allowed")
	}
	if !limiter.Allow("other") {
		t.Fatal("limits are per key")
	}
}
