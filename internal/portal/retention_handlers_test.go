package portal

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestRetentionAPI(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {})
	login := loginAdmin(t, ts.testServer)

	get := ts.doJSON(t, http.MethodGet, "/api/v1/admin/retention", nil, "")
	if get.StatusCode != http.StatusOK {
		t.Fatalf("get status = %d, body = %s", get.StatusCode, readBody(t, get))
	}
	var settings struct {
		AuditDays         int `json:"audit_days"`
		ConversationLimit int `json:"conversation_limit"`
	}
	decodeJSON(t, get, &settings)
	if settings.AuditDays != 30 || settings.ConversationLimit != 20 {
		t.Fatalf("defaults = %+v, want 30/20", settings)
	}

	put := ts.doJSON(t, http.MethodPut, "/api/v1/admin/retention", map[string]any{
		"audit_days": 7, "conversation_limit": 5,
	}, login.CSRFToken)
	if put.StatusCode != http.StatusOK {
		t.Fatalf("put status = %d, body = %s", put.StatusCode, readBody(t, put))
	}
	_ = readBody(t, put)

	stored, err := ts.db.GetRetentionSettings(context.Background())
	if err != nil {
		t.Fatalf("GetRetentionSettings: %v", err)
	}
	if stored.AuditDays != 7 || stored.ConversationLimit != 5 {
		t.Fatalf("stored = %d/%d, want 7/5", stored.AuditDays, stored.ConversationLimit)
	}

	var raw []byte
	if err := ts.db.Pool.QueryRow(context.Background(),
		`SELECT detail FROM audit_events WHERE action = 'retention.update'
		 ORDER BY created_at DESC LIMIT 1`).Scan(&raw); err != nil {
		t.Fatalf("read retention audit event: %v", err)
	}
	var detail map[string]any
	if err := json.Unmarshal(raw, &detail); err != nil {
		t.Fatalf("decode audit detail: %v", err)
	}
	for key, want := range map[string]float64{
		"audit_days":             7,
		"conversation_limit":     5,
		"old_audit_days":         30,
		"old_conversation_limit": 20,
	} {
		if got, _ := detail[key].(float64); got != want {
			t.Fatalf("audit detail[%q] = %v, want %v (detail = %s)", key, detail[key], want, raw)
		}
	}
}

func TestRetentionAPIRejectsInvalidValues(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {})
	login := loginAdmin(t, ts.testServer)

	cases := map[string]map[string]any{
		"negative audit days":   {"audit_days": -1, "conversation_limit": 5},
		"negative conversation": {"audit_days": 7, "conversation_limit": -1},
		"missing limit":         {"audit_days": 7},
		"audit days too large": {"audit_days": 3651, "conversation_limit": 5},
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			resp := ts.doJSON(t, http.MethodPut, "/api/v1/admin/retention", body, login.CSRFToken)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body = %s", resp.StatusCode, readBody(t, resp))
			}
			_ = readBody(t, resp)
		})
	}
}

func TestRetentionAPIRequiresAdmin(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {})
	_, member := createMember(t, ts, "retention-member@example.com", "")

	get := ts.doJSON(t, http.MethodGet, "/api/v1/admin/retention", nil, member.CSRFToken)
	if get.StatusCode != http.StatusForbidden {
		t.Fatalf("member get status = %d, want 403", get.StatusCode)
	}
	_ = readBody(t, get)
	put := ts.doJSON(t, http.MethodPut, "/api/v1/admin/retention", map[string]any{
		"audit_days": 1, "conversation_limit": 1,
	}, member.CSRFToken)
	if put.StatusCode != http.StatusForbidden {
		t.Fatalf("member put status = %d, want 403", put.StatusCode)
	}
	_ = readBody(t, put)
}
