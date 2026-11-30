package auth

import (
	"sync"
	"time"
)

// LoginLimiter is a per-key in-memory failure counter. Keys usually combine the
// normalized email and the client IP. State is per process and resets on restart.
type LoginLimiter struct {
	mu       sync.Mutex
	failures map[string]*failureEntry
	limit    int
	window   time.Duration
	now      func() time.Time
}

type failureEntry struct {
	count int
	first time.Time
}

// NewLoginLimiter allows limit failures per key per window.
func NewLoginLimiter(limit int, window time.Duration) *LoginLimiter {
	if limit < 1 {
		limit = 1
	}
	return &LoginLimiter{
		failures: make(map[string]*failureEntry),
		limit:    limit,
		window:   window,
		now:      time.Now,
	}
}

// Allow reports whether the key may attempt a login now.
func (l *LoginLimiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	entry, ok := l.failures[key]
	if !ok {
		return true
	}
	if now.Sub(entry.first) >= l.window {
		delete(l.failures, key)
		return true
	}
	return entry.count < l.limit
}

// Fail records one failed login.
func (l *LoginLimiter) Fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	entry, ok := l.failures[key]
	if !ok || now.Sub(entry.first) >= l.window {
		l.failures[key] = &failureEntry{count: 1, first: now}
	} else {
		entry.count++
	}
	l.cleanupLocked(now)
}

// Reset clears a key after a successful login.
func (l *LoginLimiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.failures, key)
}

func (l *LoginLimiter) cleanupLocked(now time.Time) {
	if len(l.failures) < 1024 {
		return
	}
	for key, entry := range l.failures {
		if now.Sub(entry.first) >= l.window {
			delete(l.failures, key)
		}
	}
}
