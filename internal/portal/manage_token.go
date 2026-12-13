package portal

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
)

const (
	// manageTokenTTL is how long a Manage token stays valid.
	manageTokenTTL = 15 * time.Minute
	// manageTokenCacheFloor is the remaining lifetime below which a cached token is
	// not reused, so a request never carries a token that is about to expire.
	manageTokenCacheFloor = 2 * time.Minute
)

// manageTokenEntry is one cached plaintext Manage token and its expiry.
type manageTokenEntry struct {
	plaintext string
	expiresAt time.Time
}

// manageTokenCache holds minted Manage tokens in portal memory. It is per Server and
// keyed by user/cluster, so one user's token is never handed to another user. The
// portal runs one replica; a restart just drops the cache and mints new tokens.
type manageTokenCache struct {
	mu      sync.Mutex
	entries map[string]manageTokenEntry
}

func newManageTokenCache() *manageTokenCache {
	return &manageTokenCache{entries: make(map[string]manageTokenEntry)}
}

// get returns the cached plaintext while more than manageTokenCacheFloor remains.
func (c *manageTokenCache) get(key string, now time.Time) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return "", false
	}
	if entry.expiresAt.Sub(now) <= manageTokenCacheFloor {
		delete(c.entries, key)
		return "", false
	}
	return entry.plaintext, true
}

func (c *manageTokenCache) put(key, plaintext string, expiresAt time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[key] = manageTokenEntry{plaintext: plaintext, expiresAt: expiresAt}
}

// manageToken returns the plaintext Manage token for a user and cluster, minting a
// fresh 15-minute token when the cache has no reusable one. The plaintext stays in
// portal memory: the database row holds only its hash and a dummy encrypted value.
func (s *Server) manageToken(ctx context.Context, userID, clusterID uuid.UUID) (string, error) {
	if s.manageTokens == nil {
		return "", errors.New("manage token cache is not configured")
	}
	key := userID.String() + "/" + clusterID.String()
	if plaintext, ok := s.manageTokens.get(key, s.now()); ok {
		return plaintext, nil
	}
	mintedAt := s.now()
	plaintext, err := s.mintInternalToken(ctx, userID, clusterID, store.SourceManage, manageTokenTTL)
	if err != nil {
		return "", err
	}
	s.manageTokens.put(key, plaintext, mintedAt.Add(manageTokenTTL))
	return plaintext, nil
}
