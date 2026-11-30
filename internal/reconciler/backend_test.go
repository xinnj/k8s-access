package reconciler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClientCreateUsesRBACJSONAndMapsConflict(t *testing.T) {
	var created map[string]any
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/rolebindings"):
			if err := json.NewDecoder(r.Body).Decode(&created); err != nil {
				t.Errorf("decode create: %v", err)
			}
			w.WriteHeader(http.StatusConflict)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := &Client{baseURL: server.URL, token: "token", http: server.Client()}
	err := client.Create(context.Background(), Object{
		Kind:      "RoleBinding",
		Namespace: "payment",
		Name:      "k8s-access-test-read",
		Labels:    map[string]string{managedByLabel: "k8s-access"},
		RoleRef: RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     "ClusterRole",
			Name:     "k8s-access:read",
		},
		Subjects: []Subject{{
			Kind:     "Group",
			APIGroup: "rbac.authorization.k8s.io",
			Name:     "k8s-access:payment-team",
		}},
	})
	if err != ErrConflict {
		t.Fatalf("Create error = %v, want ErrConflict", err)
	}
	roleRef, ok := created["roleRef"].(map[string]any)
	if !ok || roleRef["apiGroup"] != "rbac.authorization.k8s.io" || roleRef["name"] != "k8s-access:read" {
		t.Fatalf("roleRef JSON = %#v", created["roleRef"])
	}
	subjects, ok := created["subjects"].([]any)
	if !ok || len(subjects) != 1 {
		t.Fatalf("subjects JSON = %#v", created["subjects"])
	}
	subject := subjects[0].(map[string]any)
	if subject["kind"] != "Group" || subject["name"] != "k8s-access:payment-team" {
		t.Fatalf("subject JSON = %#v", subject)
	}
}

func TestClientListManagedAndUpdate(t *testing.T) {
	var put map[string]any
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/rolebindings"):
			// Kubernetes list responses omit apiVersion and kind on each item.
			writeTestJSON(w, map[string]any{"items": []any{map[string]any{
				"metadata": map[string]any{
					"name": "k8s-access-test-read", "namespace": "payment",
					"labels": map[string]string{managedByLabel: "k8s-access"},
				},
				"roleRef":  map[string]any{"apiGroup": "rbac.authorization.k8s.io", "kind": "ClusterRole", "name": "k8s-access:read"},
				"subjects": []any{map[string]any{"kind": "Group", "apiGroup": "rbac.authorization.k8s.io", "name": "k8s-access:payment-team"}},
			}}})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/clusterrolebindings"):
			writeTestJSON(w, map[string]any{"items": []any{map[string]any{
				"metadata": map[string]any{
					"name":   "k8s-access-test-cluster-admin",
					"labels": map[string]string{managedByLabel: "k8s-access"},
				},
				"roleRef":  map[string]any{"apiGroup": "rbac.authorization.k8s.io", "kind": "ClusterRole", "name": "k8s-access:cluster-admin"},
				"subjects": []any{map[string]any{"kind": "Group", "apiGroup": "rbac.authorization.k8s.io", "name": "k8s-access:platform-admins"}},
			}}})
		case r.Method == http.MethodGet:
			writeTestJSON(w, map[string]any{"metadata": map[string]any{"resourceVersion": "7"}})
		case r.Method == http.MethodPut:
			if err := json.NewDecoder(r.Body).Decode(&put); err != nil {
				t.Errorf("decode put: %v", err)
			}
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := &Client{baseURL: server.URL, token: "token", http: server.Client()}
	objects, err := client.ListManaged(context.Background())
	if err != nil {
		t.Fatalf("ListManaged: %v", err)
	}
	if len(objects) != 2 {
		t.Fatalf("objects = %+v, want 2", objects)
	}
	if objects[0].Kind != "RoleBinding" || objects[0].Namespace != "payment" {
		t.Fatalf("rolebinding = %+v", objects[0])
	}
	if objects[1].Kind != "ClusterRoleBinding" || objects[1].Namespace != "" ||
		objects[1].Name != "k8s-access-test-cluster-admin" {
		t.Fatalf("clusterrolebinding = %+v", objects[1])
	}

	if err := client.Update(context.Background(), objects[0]); err != nil {
		t.Fatalf("Update: %v", err)
	}
	metadata, ok := put["metadata"].(map[string]any)
	if !ok || metadata["resourceVersion"] != "7" {
		t.Fatalf("PUT metadata = %#v", put["metadata"])
	}
}

func TestClientGetNotFoundAndDeleteNotFound(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer server.Close()

	client := &Client{baseURL: server.URL, token: "token", http: server.Client()}
	if _, err := client.Get(context.Background(), "RoleBinding", "payment", "missing"); err != ErrNotFound {
		t.Fatalf("Get error = %v, want ErrNotFound", err)
	}
	if err := client.Delete(context.Background(), Object{Kind: "RoleBinding", Namespace: "payment", Name: "missing"}); err != nil {
		t.Fatalf("Delete missing error = %v, want nil", err)
	}
}

func writeTestJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}
