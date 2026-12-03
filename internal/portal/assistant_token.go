package portal

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/auth"
	"github.com/xinnj/k8s-access/internal/store"
)

const chatTokenTTL = 15 * time.Minute

// mintChatToken creates the short-lived assistant token for a user and cluster. The
// row is marked source='assistant' so it never appears in the user's kubeconfig list;
// its token_enc column holds a random dummy because the column is NOT NULL and the
// shared queries expect a value. The plaintext is returned to the caller only.
func (s *Server) mintChatToken(ctx context.Context, userID, clusterID uuid.UUID) (string, error) {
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
	if _, err := s.db.Pool.Exec(ctx, `
		DELETE FROM kubeconfigs
		WHERE source = 'assistant' AND user_id = $1 AND cluster_id = $2
		  AND expires_at IS NOT NULL AND expires_at < now()`, userID, clusterID); err != nil {
		return "", err
	}
	expiresAt := s.now().Add(chatTokenTTL)
	if _, err := s.db.CreateKubeconfig(ctx, store.CreateKubeconfigParams{
		UserID:    userID,
		ClusterID: clusterID,
		TokenHash: auth.HashToken(plaintext),
		TokenEnc:  dummy,
		Source:    store.SourceAssistant,
		ExpiresAt: &expiresAt,
	}); err != nil {
		return "", err
	}
	return plaintext, nil
}

// executorKubeconfig builds a kubeconfig for the sidecar that points at the internal
// gateway, not the public URL.
func (s *Server) executorKubeconfig(clusterName, userName, token string) ([]byte, error) {
	url := s.chatGatewayURL(clusterName)
	if url == "" {
		return nil, errors.New("assistant gateway URL is not configured")
	}
	return BuildKubeconfig(clusterName, url, userName, token, nil)
}

// chatGatewayURL returns <AssistantGatewayURL>/<cluster>.
func (s *Server) chatGatewayURL(clusterName string) string {
	base := strings.TrimRight(s.cfg.AssistantGatewayURL, "/")
	if base == "" || clusterName == "" {
		return ""
	}
	return base + "/" + clusterName
}
