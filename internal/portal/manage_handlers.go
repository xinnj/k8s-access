package portal

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	// manageHealthTimeout bounds the sidecar health probe so a hung sidecar cannot
	// hold the status request open.
	manageHealthTimeout = 2 * time.Second
	// manageStatusCacheTTL is how long one health result is reused. Every cluster page
	// asks once, and several browser tabs must not each hammer the sidecar.
	manageStatusCacheTTL = 5 * time.Second
)

// manageStatusResponse is the SPA's view of the Manage feature.
type manageStatusResponse struct {
	Enabled   bool `json:"enabled"`
	Available bool `json:"available"`
}

// manageStatusCache remembers the last sidecar health result and when it was taken.
type manageStatusCache struct {
	mu        sync.Mutex
	available bool
	checkedAt time.Time
}

func newManageStatusCache() *manageStatusCache {
	return &manageStatusCache{}
}

// get returns the cached result while it is younger than the TTL.
func (c *manageStatusCache) get(now time.Time) (available, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.checkedAt.IsZero() || now.Sub(c.checkedAt) >= manageStatusCacheTTL {
		return false, false
	}
	return c.available, true
}

func (c *manageStatusCache) put(available bool, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.available = available
	c.checkedAt = now
}

// handleManageStatus reports whether Manage is enabled and whether its sidecar is
// healthy. It always answers 200 with a JSON body: when the sidecar is down the SPA
// must hide the tab and render its fallback, not surface an error.
func (s *Server) handleManageStatus(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.ManageEnabled {
		writeJSON(w, http.StatusOK, manageStatusResponse{})
		return
	}
	writeJSON(w, http.StatusOK, manageStatusResponse{
		Enabled:   true,
		Available: s.manageAvailable(r.Context()),
	})
}

// manageAvailable returns the cached sidecar health, probing HEADLAMP_URL/healthz when
// the cache is cold or older than the TTL.
func (s *Server) manageAvailable(ctx context.Context) bool {
	if available, ok := s.manageStatus.get(s.now()); ok {
		return available
	}
	available := s.checkManageHealth(ctx)
	s.manageStatus.put(available, s.now())
	return available
}

// checkManageHealth probes Headlamp's /healthz with a short timeout. A transport error
// or a non-2xx status means "not available"; the caller turns that into a normal status
// response, never an HTTP error.
func (s *Server) checkManageHealth(ctx context.Context) bool {
	// The result is shared by every user and cached, so one browser closing its tab
	// must not turn a healthy sidecar into a cached failure.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), manageHealthTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimRight(s.cfg.HeadlampURL, "/")+"/healthz", nil)
	if err != nil {
		return false
	}
	response, err := manageHealthClient.Do(request)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<10))
	return response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices
}

// manageHealthClient is shared so repeated probes reuse one connection pool.
var manageHealthClient = &http.Client{Timeout: manageHealthTimeout}
