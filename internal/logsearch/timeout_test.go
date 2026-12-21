package logsearch

import (
	"testing"
	"time"
)

func TestVictoriaLogsSearchTimeoutIsBelowTheServiceProxyCap(t *testing.T) {
	if vlSearchTimeout != 25*time.Second {
		t.Fatalf("vlSearchTimeout = %v, want 25s", vlSearchTimeout)
	}
	// The kube-apiserver service proxy cuts a request at 30 s; the adapter must
	// report its own timeout before the connection is dropped (design D107).
	if vlSearchTimeout >= 30*time.Second {
		t.Fatalf("vlSearchTimeout = %v, must stay below the 30 s service proxy cap", vlSearchTimeout)
	}
}
