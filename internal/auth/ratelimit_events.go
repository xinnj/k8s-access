package auth

import (
	"sync"
	"time"
)

// EventLimiter allows at most limit events per key in a sliding window. It is used for
// cost-bearing actions such as assistant messages.
type EventLimiter struct {
	mu     sync.Mutex
	events map[string][]time.Time
	limit  int
	window time.Duration
	now    func() time.Time
}

// NewEventLimiter allows limit events per key per window.
func NewEventLimiter(limit int, window time.Duration) *EventLimiter {
	if limit < 1 {
		limit = 1
	}
	return &EventLimiter{events: make(map[string][]time.Time), limit: limit, window: window, now: time.Now}
}

// Allow records one event and reports whether the key is within its limit.
func (l *EventLimiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	cutoff := now.Add(-l.window)
	timestamps := l.events[key]
	kept := timestamps[:0]
	for _, at := range timestamps {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	if len(kept) >= l.limit {
		l.events[key] = kept
		return false
	}
	l.events[key] = append(kept, now)
	if len(l.events) > 1024 {
		for entryKey, entryEvents := range l.events {
			if len(entryEvents) == 0 || !entryEvents[len(entryEvents)-1].After(cutoff) {
				delete(l.events, entryKey)
			}
		}
	}
	return true
}
