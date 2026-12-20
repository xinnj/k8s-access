package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

func sha8(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:8]
}

func TestProviderToolName(t *testing.T) {
	cases := []struct {
		server, tool, want string
	}{
		{"support", "ask_agent", "mcp_support_ask_agent"},
		{"x", "a.b/c", "mcp_x_a_b_c"},
		{"s", "keep-AZ_09", "mcp_s_keep-AZ_09"},
		{"s", "", "mcp_s_"},
	}
	for _, tc := range cases {
		if got := ProviderToolName(tc.server, tc.tool); got != tc.want {
			t.Errorf("ProviderToolName(%q, %q) = %q, want %q", tc.server, tc.tool, got, tc.want)
		}
	}
}

func TestProviderToolNameOverflow(t *testing.T) {
	server := strings.Repeat("a", 32)
	tool := strings.Repeat("b", 40)
	name := ProviderToolName(server, tool)
	if len(name) != ProviderNameMaxLen {
		t.Fatalf("len(name) = %d, want %d: %q", len(name), ProviderNameMaxLen, name)
	}
	re := regexp.MustCompile(`_[0-9a-f]{8}$`)
	if !re.MatchString(name) {
		t.Fatalf("name %q does not end in _<8 hex>", name)
	}
	if got := ProviderToolName(server, tool); got != name {
		t.Errorf("not deterministic: %q vs %q", got, name)
	}
	full := "mcp_" + server + "_" + tool
	if name[:ProviderNameMaxLen-9] != full[:ProviderNameMaxLen-9] {
		t.Errorf("prefix = %q, want %q", name[:ProviderNameMaxLen-9], full[:ProviderNameMaxLen-9])
	}
	if want := "_" + sha8(server+"\x00"+tool); !strings.HasSuffix(name, want) {
		t.Errorf("name %q, want suffix %q", name, want)
	}

	other := ProviderToolName(server, strings.Repeat("c", 40))
	if other == name {
		t.Error("different tool names produced the same provider name")
	}
	if other[len(other)-8:] == name[len(name)-8:] {
		t.Errorf("different tool names produced the same hash suffix: %q vs %q", other, name)
	}

	// Sanitization happens before the length check; the hash uses the
	// original (unsanitized) tool name.
	weird := strings.Repeat("b", 40) + ".x"
	wname := ProviderToolName(server, weird)
	if len(wname) != ProviderNameMaxLen {
		t.Errorf("len(weird name) = %d, want %d", len(wname), ProviderNameMaxLen)
	}
	if want := "_" + sha8(server+"\x00"+weird); !strings.HasSuffix(wname, want) {
		t.Errorf("weird name %q, want suffix %q", wname, want)
	}
}

func TestDiscoverCollidingSanitizedToolNames(t *testing.T) {
	fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
		if handshakeResponse(w, req, "") {
			return
		}
		if req.Method != "tools/list" {
			t.Errorf("unexpected method %q", req.Method)
			return
		}
		writeJSONRPCResult(w, req.IDRaw, map[string]any{
			"tools": []map[string]any{
				{"name": "a.b", "description": "dot"},
				{"name": "a-b", "description": "dash"},
				{"name": "a_b", "description": "underscore"},
			},
		})
	})
	tools, err := NewClient(fake.srv.URL, nil).Discover(context.Background(), "srv")
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(tools) != 3 {
		t.Fatalf("got %d tools, want 3", len(tools))
	}
	wantProviders := []string{
		"mcp_srv_a_b",
		"mcp_srv_a-b",
		"mcp_srv_a_b_" + sha8("srv\x00a_b"),
	}
	seen := map[string]bool{}
	for i, want := range wantProviders {
		if tools[i].ProviderName != want {
			t.Errorf("tool[%d] provider = %q, want %q", i, tools[i].ProviderName, want)
		}
		if seen[tools[i].ProviderName] {
			t.Errorf("colliding tools got the same provider name %q", tools[i].ProviderName)
		}
		seen[tools[i].ProviderName] = true
	}
	if tools[0].Name != "a.b" || tools[1].Name != "a-b" || tools[2].Name != "a_b" {
		t.Errorf("original names changed: %q, %q, %q", tools[0].Name, tools[1].Name, tools[2].Name)
	}
}

func TestDiscoverDuplicateOriginalToolNames(t *testing.T) {
	fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
		if handshakeResponse(w, req, "") {
			return
		}
		if req.Method != "tools/list" {
			t.Errorf("unexpected method %q", req.Method)
			return
		}
		writeJSONRPCResult(w, req.IDRaw, map[string]any{
			"tools": []map[string]any{
				{"name": "dup"},
				{"name": "dup"},
				{"name": "dup"},
			},
		})
	})
	tools, err := NewClient(fake.srv.URL, nil).Discover(context.Background(), "srv")
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(tools) != 3 {
		t.Fatalf("got %d tools, want 3", len(tools))
	}
	h1 := sha8("srv\x00dup")
	h2 := sha8("srv\x00dup\x002")
	want := []string{
		"mcp_srv_dup",
		"mcp_srv_dup_" + h1,
		"mcp_srv_dup_" + h1 + "_" + h2,
	}
	seen := map[string]bool{}
	for i, tool := range tools {
		if tool.ProviderName != want[i] {
			t.Errorf("tool[%d] provider = %q, want %q", i, tool.ProviderName, want[i])
		}
		if seen[tool.ProviderName] {
			t.Errorf("duplicate provider name %q", tool.ProviderName)
		}
		seen[tool.ProviderName] = true
	}
}

func TestDiscoverLongDuplicateToolNames(t *testing.T) {
	serverName := strings.Repeat("a", 32)
	toolName := strings.Repeat("b", 40)
	fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
		if handshakeResponse(w, req, "") {
			return
		}
		if req.Method != "tools/list" {
			t.Errorf("unexpected method %q", req.Method)
			return
		}
		writeJSONRPCResult(w, req.IDRaw, map[string]any{
			"tools": []map[string]any{
				{"name": toolName},
				{"name": toolName},
				{"name": toolName},
			},
		})
	})
	tools, err := NewClient(fake.srv.URL, nil).Discover(context.Background(), serverName)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(tools) != 3 {
		t.Fatalf("got %d tools, want 3", len(tools))
	}
	seen := map[string]bool{}
	for i, tool := range tools {
		if len(tool.ProviderName) > ProviderNameMaxLen {
			t.Errorf("tool[%d] provider len = %d, want <= %d", i, len(tool.ProviderName), ProviderNameMaxLen)
		}
		if seen[tool.ProviderName] {
			t.Errorf("tool[%d] duplicate provider name %q", i, tool.ProviderName)
		}
		seen[tool.ProviderName] = true
	}
}

func TestDiscoverDuplicateProviderNameError(t *testing.T) {
	const serverName = "s"
	const orig = "a.b"
	// Craft a tool at index 0 whose base provider name equals the indexed
	// hash-suffixed fallback computed for a duplicate at index 3.
	h2 := sha8(serverName + "\x00" + orig)
	h3 := sha8(serverName + "\x00" + orig + "\x003")
	crafted := "a.b_" + h2 + "_" + h3

	fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
		if handshakeResponse(w, req, "") {
			return
		}
		if req.Method != "tools/list" {
			t.Errorf("unexpected method %q", req.Method)
			return
		}
		writeJSONRPCResult(w, req.IDRaw, map[string]any{
			"tools": []map[string]any{
				{"name": crafted},
				{"name": orig},
				{"name": orig},
				{"name": orig},
			},
		})
	})
	_, err := NewClient(fake.srv.URL, nil).Discover(context.Background(), serverName)
	if err == nil {
		t.Fatal("Discover succeeded, want duplicate tool name error")
	}
	if !strings.Contains(err.Error(), "tools/list returned duplicate tool name "+orig) {
		t.Errorf("err = %q, want duplicate tool name error naming %q", err, orig)
	}
}
