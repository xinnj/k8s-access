package assistant

import (
	"fmt"
	"sync"
)

// Capture accumulates command output up to a byte limit while counting everything,
// including the bytes it drops.
type Capture struct {
	mu        sync.Mutex
	limit     int64
	output    []byte
	bytes     int64
	lines     int64
	truncated bool
}

// NewCapture returns a capture that stores at most limit bytes.
func NewCapture(limit int64) *Capture {
	return &Capture{limit: limit}
}

// Write stores as much as fits and counts the rest. It never returns an error.
func (c *Capture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.bytes += int64(len(p))
	c.lines += int64(countNewlines(p))
	remaining := c.limit - int64(len(c.output))
	if remaining <= 0 {
		if len(p) > 0 {
			c.truncated = true
		}
		return len(p), nil
	}
	if int64(len(p)) > remaining {
		c.output = append(c.output, p[:remaining]...)
		c.truncated = true
	} else {
		c.output = append(c.output, p...)
	}
	return len(p), nil
}

// Reset drops everything captured so far; a retried attempt starts clean.
func (c *Capture) Reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.output = nil
	c.bytes = 0
	c.lines = 0
	c.truncated = false
}

// Output returns the stored output.
func (c *Capture) Output() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return string(c.output)
}

// Bytes returns the total bytes written, including dropped bytes.
func (c *Capture) Bytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bytes
}

// Lines returns the total newlines written, including dropped bytes.
func (c *Capture) Lines() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lines
}

// Truncated reports whether output was dropped.
func (c *Capture) Truncated() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.truncated
}

// Excerpt returns head + a truncation marker + tail, or the whole text when it fits.
func Excerpt(text string, headBytes, tailBytes int) string {
	if len(text) <= headBytes+tailBytes {
		return text
	}
	omitted := len(text) - headBytes - tailBytes
	return text[:headBytes] +
		fmt.Sprintf("\n[... truncated: %d bytes omitted ...]\n", omitted) +
		text[len(text)-tailBytes:]
}

func countNewlines(p []byte) int {
	count := 0
	for _, b := range p {
		if b == '\n' {
			count++
		}
	}
	return count
}
