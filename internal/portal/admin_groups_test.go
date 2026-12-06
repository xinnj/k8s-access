package portal

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
)

func TestAdminGroupAIAccess(t *testing.T) {
	ts := newTestServer(t, nil)
	login := loginAdmin(t, ts)

	create := ts.doJSON(t, http.MethodPost, "/api/v1/admin/groups",
		map[string]any{"name": "ai-toggle"}, login.CSRFToken)
	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d", create.StatusCode)
	}
	var created groupResponse
	decodeJSON(t, create, &created)
	if created.AIAccess {
		t.Fatal("a new group must start without AI access")
	}

	patch := ts.doJSON(t, http.MethodPatch, "/api/v1/admin/groups/"+created.ID,
		map[string]any{"ai_access": true}, login.CSRFToken)
	if patch.StatusCode != http.StatusOK {
		t.Fatalf("patch status = %d", patch.StatusCode)
	}
	var updated groupResponse
	decodeJSON(t, patch, &updated)
	if !updated.AIAccess {
		t.Fatal("the PATCH response must show AI access on")
	}

	list := ts.doJSON(t, http.MethodGet, "/api/v1/admin/groups", nil, "")
	var groups groupsResponse
	decodeJSON(t, list, &groups)
	var found bool
	for _, group := range groups.Groups {
		if group.ID == created.ID && group.AIAccess {
			found = true
		}
	}
	if !found {
		t.Fatal("the list must show the updated group")
	}

	bad := ts.doJSON(t, http.MethodPatch, "/api/v1/admin/groups/"+created.ID,
		map[string]any{}, login.CSRFToken)
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty patch status = %d, want 400", bad.StatusCode)
	}
	missing := ts.doJSON(t, http.MethodPatch, "/api/v1/admin/groups/"+uuid.NewString(),
		map[string]any{"ai_access": true}, login.CSRFToken)
	if missing.StatusCode != http.StatusNotFound {
		t.Fatalf("missing group status = %d, want 404", missing.StatusCode)
	}

	events, err := ts.db.ListAudit(context.Background(), 20)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	var audited bool
	for _, event := range events {
		if event.Action == "group.ai_access" && event.TargetID == created.ID {
			audited = true
		}
	}
	if !audited {
		t.Fatal("the change must be audited as group.ai_access")
	}
}

func TestGroupAIAccessIsAdminOnly(t *testing.T) {
	ts := newTestServer(t, nil)
	login := loginAdmin(t, ts)
	create := ts.doJSON(t, http.MethodPost, "/api/v1/admin/groups",
		map[string]any{"name": "locked"}, login.CSRFToken)
	var created groupResponse
	decodeJSON(t, create, &created)

	hash, err := ts.server.hasher.Hash("member-password-123")
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	if _, err := ts.db.CreateUser(context.Background(), store.CreateUserParams{
		Email: "not-admin@example.com", PasswordHash: &hash,
	}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	resp, memberLogin := ts.login(t, "not-admin@example.com", "member-password-123")
	_ = resp.Body.Close()
	patch := ts.doJSON(t, http.MethodPatch, "/api/v1/admin/groups/"+created.ID,
		map[string]any{"ai_access": true}, memberLogin.CSRFToken)
	body := readBody(t, patch)
	if patch.StatusCode != http.StatusForbidden {
		t.Fatalf("member patch status = %d, want 403; body = %s", patch.StatusCode, body)
	}
}
