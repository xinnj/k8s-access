package portal

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/auth"
	"github.com/xinnj/k8s-access/internal/store"
)

// mintInternalToken creates one short-lived internal token for a user and cluster.
// source must be store.SourceAssistant or store.SourceManage, so the row never appears
// in the user's kubeconfig list. token_enc holds an encrypted random UUID because the
// column is NOT NULL and the shared queries expect a value; the plaintext token is
// returned to the caller only and is never stored or logged.
func (s *Server) mintInternalToken(ctx context.Context, userID, clusterID uuid.UUID, source string, ttl time.Duration) (string, error) {
	if source != store.SourceAssistant && source != store.SourceManage {
		return "", errors.New("invalid internal token source")
	}
	if s.cipher == nil {
		return "", errors.New("encryption is not configured")
	}
	plaintext, err := auth.NewToken()
	if err != nil {
		return "", err
	}
	dummy, err := s.cipher.Encrypt([]byte(uuid.NewString()))
	if err != nil {
		return "", err
	}
	// Sweep only this source's expired rows for the same user and cluster, so an
	// assistant mint never deletes manage rows and vice versa.
	if _, err := s.db.Pool.Exec(ctx, `
		DELETE FROM kubeconfigs
		WHERE source = $1 AND user_id = $2 AND cluster_id = $3
		  AND expires_at IS NOT NULL AND expires_at < $4`,
		source, userID, clusterID, s.now()); err != nil {
		return "", err
	}
	expiresAt := s.now().Add(ttl)
	if _, err := s.db.CreateKubeconfig(ctx, store.CreateKubeconfigParams{
		UserID:    userID,
		ClusterID: clusterID,
		TokenHash: auth.HashToken(plaintext),
		TokenEnc:  dummy,
		Source:    source,
		ExpiresAt: &expiresAt,
	}); err != nil {
		return "", err
	}
	return plaintext, nil
}
