package reconciler

import (
	"testing"
	"time"
)

func TestNextDelay(t *testing.T) {
	if got := nextDelay(time.Second, 5*time.Second); got != 2*time.Second {
		t.Fatalf("nextDelay(1s) = %v", got)
	}
	if got := nextDelay(4*time.Second, 5*time.Second); got != 5*time.Second {
		t.Fatalf("nextDelay(4s) = %v, want capped 5s", got)
	}
	if got := nextDelay(10*time.Second, 5*time.Second); got != 5*time.Second {
		t.Fatalf("nextDelay(10s) = %v, want capped 5s", got)
	}
}
