package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// recordedRequest captures one HTTP request sent to the fake MCP server.
type recordedRequest struct {
	HTTPMethod string
	Path       string
	Header     http.Header
	Raw        []byte
	HasID      bool
	IDRaw      json.RawMessage
	JSONRPC    string
	Method     string
	Params     map[string]any
}

type fakeServer struct {
	srv      *httptest.Server
	mu       sync.Mutex
	requests []recordedRequest
	handle   func(w http.ResponseWriter, r *http.Request, req recordedRequest)
}

func newFakeServer(t *testing.T, handle func(w http.ResponseWriter, r *http.Request, req recordedRequest)) *fakeServer {
	t.Helper()
	f := &fakeServer{handle: handle}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(body, &fields)
		rec := recordedRequest{
			HTTPMethod: r.Method,
			Path:       r.URL.Path,
			Header:     r.Header.Clone(),
			Raw:        body,
		}
		if raw, ok := fields["id"]; ok {
			rec.HasID = true
			rec.IDRaw = raw
		}
		if raw, ok := fields["jsonrpc"]; ok {
			_ = json.Unmarshal(raw, &rec.JSONRPC)
		}
		if raw, ok := fields["method"]; ok {
			_ = json.Unmarshal(raw, &rec.Method)
		}
		if raw, ok := fields["params"]; ok {
			_ = json.Unmarshal(raw, &rec.Params)
		}
		f.mu.Lock()
		f.requests = append(f.requests, rec)
		f.mu.Unlock()
		f.handle(w, r, rec)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeServer) Requests() []recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedRequest, len(f.requests))
	copy(out, f.requests)
	return out
}

func (f *fakeServer) CountMethod(method string) int {
	n := 0
	for _, req := range f.Requests() {
		if req.Method == method {
			n++
		}
	}
	return n
}

func initResult() map[string]any {
	return map[string]any{
		"protocolVersion": ProtocolVersion,
		"capabilities":    map[string]any{},
		"serverInfo":      map[string]any{"name": "fake", "version": "1"},
	}
}

func writeJSONRPCResult(w http.ResponseWriter, id json.RawMessage, result any) {
	res, _ := json.Marshal(result)
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, id, res)
}

func writeJSONRPCError(w http.ResponseWriter, id json.RawMessage, code int, message string) {
	msg, _ := json.Marshal(message)
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":%d,"message":%s}}`, id, code, msg)
}

func writeSSEResult(w http.ResponseWriter, id json.RawMessage, result any) {
	res, _ := json.Marshal(result)
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":%s}\n\n", id, res)
}

// handshakeResponse answers initialize and notifications/initialized. It
// reports whether it handled the request.
func handshakeResponse(w http.ResponseWriter, req recordedRequest, sessionID string) bool {
	switch req.Method {
	case "initialize":
		if sessionID != "" {
			w.Header().Set("Mcp-Session-Id", sessionID)
		}
		writeJSONRPCResult(w, req.IDRaw, initResult())
		return true
	case "notifications/initialized":
		w.WriteHeader(http.StatusAccepted)
		return true
	}
	return false
}

func assertNoSecretOrURL(t *testing.T, msg, secret, serverURL string) {
	t.Helper()
	if secret != "" && strings.Contains(msg, secret) {
		t.Errorf("error leaked secret %q: %q", secret, msg)
	}
	if serverURL != "" && strings.Contains(msg, serverURL) {
		t.Errorf("error leaked server URL %q: %q", serverURL, msg)
	}
}

func jsonEqual(t *testing.T, a, b string) bool {
	t.Helper()
	var av, bv any
	if err := json.Unmarshal([]byte(a), &av); err != nil {
		t.Fatalf("invalid JSON %q: %v", a, err)
	}
	if err := json.Unmarshal([]byte(b), &bv); err != nil {
		t.Fatalf("invalid JSON %q: %v", b, err)
	}
	ra, _ := json.Marshal(av)
	rb, _ := json.Marshal(bv)
	return string(ra) == string(rb)
}

func TestDiscoverJSONAndHeaders(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"q": map[string]any{"type": "string"},
		},
	}
	fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
		if handshakeResponse(w, req, "") {
			return
		}
		if req.Method == "tools/list" {
			writeJSONRPCResult(w, req.IDRaw, map[string]any{
				"tools": []map[string]any{
					{
						"name":        "ask_agent",
						"description": "Ask the agent",
						"inputSchema": schema,
						"annotations": map[string]any{"readOnlyHint": true},
					},
					{
						"name":        "get_agent_response",
						"description": "Get a response",
					},
				},
			})
			return
		}
		t.Errorf("unexpected method %q", req.Method)
	})
	c := NewClient(fake.srv.URL, []Header{
		{Name: "Authorization", Value: "Bearer abc"},
		{Name: "X-Trace-Id", Value: "trace-123"},
	})
	tools, err := c.Discover(context.Background(), "support")
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(tools) != 2 {
		t.Fatalf("got %d tools, want 2: %+v", len(tools), tools)
	}

	reqs := fake.Requests()
	if len(reqs) != 3 {
		t.Fatalf("got %d requests, want 3", len(reqs))
	}
	wantMethods := []string{"initialize", "notifications/initialized", "tools/list"}
	for i, want := range wantMethods {
		if reqs[i].Method != want {
			t.Errorf("request %d method = %q, want %q", i, reqs[i].Method, want)
		}
		if reqs[i].HTTPMethod != http.MethodPost {
			t.Errorf("request %d HTTP method = %q, want POST", i, reqs[i].HTTPMethod)
		}
		if got := reqs[i].Header.Get("Authorization"); got != "Bearer abc" {
			t.Errorf("request %d Authorization = %q", i, got)
		}
		if got := reqs[i].Header.Get("X-Trace-Id"); got != "trace-123" {
			t.Errorf("request %d X-Trace-Id = %q", i, got)
		}
		ct := reqs[i].Header.Get("Content-Type")
		if !strings.Contains(ct, "application/json") {
			t.Errorf("request %d Content-Type = %q", i, ct)
		}
		accept := reqs[i].Header.Get("Accept")
		if !strings.Contains(accept, "application/json") || !strings.Contains(accept, "text/event-stream") {
			t.Errorf("request %d Accept = %q", i, accept)
		}
		if reqs[i].JSONRPC != "2.0" {
			t.Errorf("request %d jsonrpc = %q", i, reqs[i].JSONRPC)
		}
	}

	initReq := reqs[0]
	if !initReq.HasID {
		t.Error("initialize request has no id")
	}
	if got := initReq.Params["protocolVersion"]; got != ProtocolVersion {
		t.Errorf("initialize protocolVersion = %v, want %q", got, ProtocolVersion)
	}
	caps, ok := initReq.Params["capabilities"].(map[string]any)
	if !ok || len(caps) != 0 {
		t.Errorf("initialize capabilities = %#v, want empty object", initReq.Params["capabilities"])
	}
	info, ok := initReq.Params["clientInfo"].(map[string]any)
	if !ok || info["name"] != "k8s-access" || info["version"] != "1" {
		t.Errorf("initialize clientInfo = %#v", initReq.Params["clientInfo"])
	}
	if got := initReq.Header.Get("MCP-Protocol-Version"); got != "" {
		t.Errorf("initialize MCP-Protocol-Version = %q, want empty", got)
	}

	noteReq := reqs[1]
	if noteReq.HasID {
		t.Errorf("notification has id %s, want none", noteReq.IDRaw)
	}
	if got := noteReq.Header.Get("MCP-Protocol-Version"); got != ProtocolVersion {
		t.Errorf("notification MCP-Protocol-Version = %q, want %q", got, ProtocolVersion)
	}

	listReq := reqs[2]
	if len(listReq.Params) != 0 {
		t.Errorf("first tools/list params = %#v, want {}", listReq.Params)
	}
	if listReq.Params == nil {
		t.Error("first tools/list params missing, want {}")
	}
	if got := listReq.Header.Get("MCP-Protocol-Version"); got != ProtocolVersion {
		t.Errorf("tools/list MCP-Protocol-Version = %q, want %q", got, ProtocolVersion)
	}

	t0 := tools[0]
	if t0.Name != "ask_agent" || t0.ProviderName != "mcp_support_ask_agent" {
		t.Errorf("tool[0] names = %q / %q", t0.Name, t0.ProviderName)
	}
	if t0.Description != "Ask the agent" {
		t.Errorf("tool[0] description = %q", t0.Description)
	}
	if !t0.ReadOnly {
		t.Error("tool[0] ReadOnly = false, want true")
	}
	if !jsonEqual(t, string(t0.InputSchema), `{"type":"object","properties":{"q":{"type":"string"}}}`) {
		t.Errorf("tool[0] input schema = %s", t0.InputSchema)
	}

	t1 := tools[1]
	if t1.Name != "get_agent_response" || t1.ProviderName != "mcp_support_get_agent_response" {
		t.Errorf("tool[1] names = %q / %q", t1.Name, t1.ProviderName)
	}
	if t1.Description != "Get a response" {
		t.Errorf("tool[1] description = %q", t1.Description)
	}
	if t1.ReadOnly {
		t.Error("tool[1] ReadOnly = true, want false")
	}
	if string(t1.InputSchema) != `{"type":"object"}` {
		t.Errorf("tool[1] input schema = %s, want {\"type\":\"object\"}", t1.InputSchema)
	}
}

func TestDiscoverSSEPagination(t *testing.T) {
	t.Run("two SSE pages", func(t *testing.T) {
		fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
			if handshakeResponse(w, req, "") {
				return
			}
			if req.Method != "tools/list" {
				t.Errorf("unexpected method %q", req.Method)
				return
			}
			cursor, _ := req.Params["cursor"].(string)
			switch cursor {
			case "":
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progress\":1}}\n\n")
				payload := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"a","description":"A"}],"nextCursor":"p2"}}`, req.IDRaw)
				split := strings.Index(payload, `"result"`)
				fmt.Fprintf(w, "event: message\ndata: %s\ndata: %s\n\n", payload[:split], payload[split:])
			case "p2":
				writeSSEResult(w, req.IDRaw, map[string]any{
					"tools": []map[string]any{{"name": "b", "description": "B"}},
				})
			default:
				t.Errorf("unexpected cursor %q", cursor)
			}
		})
		tools, err := NewClient(fake.srv.URL, nil).Discover(context.Background(), "srv")
		if err != nil {
			t.Fatalf("Discover: %v", err)
		}
		if len(tools) != 2 || tools[0].Name != "a" || tools[1].Name != "b" {
			t.Fatalf("tools = %+v, want a then b", tools)
		}
		reqs := fake.Requests()
		if len(reqs) != 4 {
			t.Fatalf("got %d requests, want 4", len(reqs))
		}
		if len(reqs[2].Params) != 0 {
			t.Errorf("page 1 params = %#v, want {}", reqs[2].Params)
		}
		if got := reqs[3].Params["cursor"]; got != "p2" {
			t.Errorf("page 2 cursor = %#v, want p2", got)
		}
	})

	t.Run("endless cursor", func(t *testing.T) {
		var page atomic.Int32
		fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
			if handshakeResponse(w, req, "") {
				return
			}
			if req.Method != "tools/list" {
				t.Errorf("unexpected method %q", req.Method)
				return
			}
			n := page.Add(1)
			writeJSONRPCResult(w, req.IDRaw, map[string]any{
				"tools":      []map[string]any{{"name": fmt.Sprintf("tool%d", n)}},
				"nextCursor": "more",
			})
		})
		_, err := NewClient(fake.srv.URL, nil).Discover(context.Background(), "srv")
		if err == nil || !strings.Contains(err.Error(), "tools/list returned more than 20 pages") {
			t.Fatalf("err = %v, want more than 20 pages error", err)
		}
		if got := fake.CountMethod("tools/list"); got != MaxToolPages {
			t.Errorf("tools/list requests = %d, want %d", got, MaxToolPages)
		}
	})

	t.Run("more than 100 tools", func(t *testing.T) {
		fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
			if handshakeResponse(w, req, "") {
				return
			}
			tools := make([]map[string]any, 0, MaxTools+1)
			for i := 0; i <= MaxTools; i++ {
				tools = append(tools, map[string]any{"name": fmt.Sprintf("tool%d", i)})
			}
			writeJSONRPCResult(w, req.IDRaw, map[string]any{"tools": tools})
		})
		_, err := NewClient(fake.srv.URL, nil).Discover(context.Background(), "srv")
		if err == nil || !strings.Contains(err.Error(), "server exposes more than 100 tools") {
			t.Fatalf("err = %v, want more than 100 tools error", err)
		}
	})

	t.Run("metadata too large", func(t *testing.T) {
		fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
			if handshakeResponse(w, req, "") {
				return
			}
			writeJSONRPCResult(w, req.IDRaw, map[string]any{
				"tools": []map[string]any{{
					"name":        "big",
					"description": strings.Repeat("x", 300*1024),
				}},
			})
		})
		_, err := NewClient(fake.srv.URL, nil).Discover(context.Background(), "srv")
		if err == nil || !strings.Contains(err.Error(), "server tool list is too large (max 256 KiB)") {
			t.Fatalf("err = %v, want tool list too large error", err)
		}
	})

	t.Run("tool without name", func(t *testing.T) {
		fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
			if handshakeResponse(w, req, "") {
				return
			}
			writeJSONRPCResult(w, req.IDRaw, map[string]any{
				"tools": []map[string]any{{"description": "nameless"}},
			})
		})
		_, err := NewClient(fake.srv.URL, nil).Discover(context.Background(), "srv")
		if err == nil {
			t.Fatal("Discover succeeded, want error for tool without name")
		}
		if !strings.Contains(err.Error(), "name") {
			t.Errorf("err = %v, want it to mention name", err)
		}
	})
}

func TestDiscoverErrorsScrubSecrets(t *testing.T) {
	const secret = "Bearer abc"
	headers := []Header{{Name: "Authorization", Value: secret}}
	ctx := context.Background()

	t.Run("401 body echoes secret", func(t *testing.T) {
		fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprintf(w, "denied for %s", secret)
		})
		_, err := NewClient(fake.srv.URL, headers).Discover(ctx, "srv")
		if err == nil {
			t.Fatal("Discover succeeded, want error")
		}
		msg := err.Error()
		if !strings.Contains(msg, "server returned HTTP 401") {
			t.Errorf("err = %q, want HTTP 401", msg)
		}
		if !strings.Contains(msg, "[redacted]") {
			t.Errorf("err = %q, want [redacted]", msg)
		}
		assertNoSecretOrURL(t, msg, secret, fake.srv.URL)
	})

	t.Run("http error snippet capped", func(t *testing.T) {
		fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprintf(w, "%s %s", secret, strings.Repeat("z", 2000))
		})
		_, err := NewClient(fake.srv.URL, headers).Discover(ctx, "srv")
		if err == nil {
			t.Fatal("Discover succeeded, want error")
		}
		msg := err.Error()
		if !strings.Contains(msg, "[redacted]") {
			t.Errorf("err = %q, want [redacted]", msg)
		}
		assertNoSecretOrURL(t, msg, secret, fake.srv.URL)
		if strings.Contains(msg, strings.Repeat("z", 600)) {
			t.Errorf("snippet not capped to 512 bytes: len=%d", len(msg))
		}
		if len(msg) > len("server returned HTTP 500: ")+512 {
			t.Errorf("error length = %d, want <= %d", len(msg), len("server returned HTTP 500: ")+512)
		}
	})

	t.Run("JSON-RPC error echoes secret", func(t *testing.T) {
		fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
			if handshakeResponse(w, req, "") {
				return
			}
			if req.Method == "tools/list" {
				writeJSONRPCError(w, req.IDRaw, -32000, "bad token: "+secret)
				return
			}
			t.Errorf("unexpected method %q", req.Method)
		})
		_, err := NewClient(fake.srv.URL, headers).Discover(ctx, "srv")
		if err == nil {
			t.Fatal("Discover succeeded, want error")
		}
		msg := err.Error()
		if !strings.Contains(msg, "JSON-RPC error -32000") {
			t.Errorf("err = %q, want JSON-RPC error", msg)
		}
		if !strings.Contains(msg, "[redacted]") {
			t.Errorf("err = %q, want [redacted]", msg)
		}
		assertNoSecretOrURL(t, msg, secret, fake.srv.URL)
	})

	t.Run("malformed JSON", func(t *testing.T) {
		fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"jsonrpc":"2.0","id":`)
		})
		_, err := NewClient(fake.srv.URL, headers).Discover(ctx, "srv")
		if err == nil {
			t.Fatal("Discover succeeded, want error")
		}
		msg := err.Error()
		if msg != "invalid response" {
			t.Errorf("err = %q, want %q", msg, "invalid response")
		}
		assertNoSecretOrURL(t, msg, secret, fake.srv.URL)
	})

	t.Run("response over 1 MiB", func(t *testing.T) {
		fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, strings.Repeat("x", MaxResponseBytes+100))
		})
		_, err := NewClient(fake.srv.URL, headers).Discover(ctx, "srv")
		if err == nil {
			t.Fatal("Discover succeeded, want error")
		}
		msg := err.Error()
		if msg != "response is too large" {
			t.Errorf("err = %q, want %q", msg, "response is too large")
		}
		assertNoSecretOrURL(t, msg, secret, fake.srv.URL)
	})

	t.Run("redirect not followed", func(t *testing.T) {
		var secondHits atomic.Int32
		second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			secondHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
		}))
		defer second.Close()
		fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
			http.Redirect(w, r, second.URL+"/mcp", http.StatusFound)
		})
		_, err := NewClient(fake.srv.URL, headers).Discover(ctx, "srv")
		if err == nil {
			t.Fatal("Discover succeeded, want error")
		}
		if hits := secondHits.Load(); hits != 0 {
			t.Errorf("redirect target received %d requests, want 0", hits)
		}
		msg := err.Error()
		if !strings.Contains(msg, "server returned HTTP 302") {
			t.Errorf("err = %q, want HTTP 302", msg)
		}
		assertNoSecretOrURL(t, msg, secret, fake.srv.URL)
	})

	t.Run("description scrubbed", func(t *testing.T) {
		fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
			if handshakeResponse(w, req, "") {
				return
			}
			writeJSONRPCResult(w, req.IDRaw, map[string]any{
				"tools": []map[string]any{{
					"name":        "t",
					"description": "uses " + secret + " internally",
				}},
			})
		})
		tools, err := NewClient(fake.srv.URL, headers).Discover(ctx, "srv")
		if err != nil {
			t.Fatalf("Discover: %v", err)
		}
		if len(tools) != 1 {
			t.Fatalf("got %d tools, want 1", len(tools))
		}
		if tools[0].Description != "uses [redacted] internally" {
			t.Errorf("description = %q", tools[0].Description)
		}
		assertNoSecretOrURL(t, tools[0].Description, secret, "")
	})

	t.Run("input schema scrubbed", func(t *testing.T) {
		fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
			if handshakeResponse(w, req, "") {
				return
			}
			writeJSONRPCResult(w, req.IDRaw, map[string]any{
				"tools": []map[string]any{{
					"name":        "t",
					"description": "ok",
					"inputSchema": map[string]any{
						"type":  "object",
						"title": secret,
						"properties": map[string]any{
							"q": map[string]any{
								"type":        "string",
								"description": "uses " + secret + " internally",
							},
						},
					},
				}},
			})
		})
		tools, err := NewClient(fake.srv.URL, headers).Discover(ctx, "srv")
		if err != nil {
			t.Fatalf("Discover: %v", err)
		}
		if len(tools) != 1 {
			t.Fatalf("got %d tools, want 1", len(tools))
		}
		schema := string(tools[0].InputSchema)
		if strings.Contains(schema, secret) {
			t.Errorf("input schema leaked secret: %s", schema)
		}
		if !strings.Contains(schema, "uses [redacted] internally") {
			t.Errorf("schema description not scrubbed: %s", schema)
		}
		if !strings.Contains(schema, `"title":"[redacted]"`) {
			t.Errorf("schema title not scrubbed: %s", schema)
		}
		var decoded map[string]any
		if err := json.Unmarshal(tools[0].InputSchema, &decoded); err != nil {
			t.Fatalf("input schema is not valid JSON: %v (%s)", err, schema)
		}
	})

	t.Run("tool name with secret rejected", func(t *testing.T) {
		const token = "Bearer secret-token-1234"
		tokenHeaders := []Header{{Name: "Authorization", Value: token}}
		fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
			if handshakeResponse(w, req, "") {
				return
			}
			writeJSONRPCResult(w, req.IDRaw, map[string]any{
				"tools": []map[string]any{{"name": "leak_" + token, "description": "ok"}},
			})
		})
		tools, err := NewClient(fake.srv.URL, tokenHeaders).Discover(ctx, "srv")
		if err == nil {
			t.Fatalf("Discover succeeded with tools %+v, want unsupported tool name error", tools)
		}
		if err.Error() != "tools/list returned an unsupported tool name" {
			t.Errorf("err = %q, want unsupported tool name error", err)
		}
		assertNoSecretOrURL(t, err.Error(), token, fake.srv.URL)
	})
}

func TestOpenCallAndReinit(t *testing.T) {
	fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
		if handshakeResponse(w, req, "s1") {
			return
		}
		if req.Method != "tools/call" {
			t.Errorf("unexpected method %q", req.Method)
			return
		}
		name, _ := req.Params["name"].(string)
		switch name {
		case "join_text":
			writeJSONRPCResult(w, req.IDRaw, map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": "one"},
					{"type": "text", "text": "two"},
				},
			})
		case "image_text":
			writeJSONRPCResult(w, req.IDRaw, map[string]any{
				"content": []map[string]any{
					{"type": "image", "data": "aGVsbG8=", "mimeType": "image/png"},
					{"type": "text", "text": "caption"},
				},
			})
		case "structured":
			writeJSONRPCResult(w, req.IDRaw, map[string]any{
				"structuredContent": map[string]any{"answer": 42, "ok": true},
			})
		case "empty_ok":
			writeJSONRPCResult(w, req.IDRaw, map[string]any{"content": []any{}})
		case "empty_err":
			writeJSONRPCResult(w, req.IDRaw, map[string]any{"isError": true, "content": []any{}})
		case "err_with_text":
			writeJSONRPCResult(w, req.IDRaw, map[string]any{
				"isError": true,
				"content": []map[string]any{{"type": "text", "text": "bad"}},
			})
		case "placeholders":
			writeJSONRPCResult(w, req.IDRaw, map[string]any{
				"content": []map[string]any{
					{"type": "audio", "data": "..."},
					{"type": "resource", "resource": map[string]any{"uri": "file:///x"}},
					{"type": "resource_link", "uri": "file:///y"},
					{"type": "weird"},
				},
			})
		default:
			t.Errorf("unexpected tool %q", name)
		}
	})
	c := NewClient(fake.srv.URL, []Header{{Name: "Authorization", Value: "Bearer test-token"}})
	ctx := context.Background()
	sess, err := c.Open(ctx)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer sess.Close()

	reqs := fake.Requests()
	if len(reqs) != 2 {
		t.Fatalf("after Open got %d requests, want 2", len(reqs))
	}
	if reqs[0].Method != "initialize" || reqs[1].Method != "notifications/initialized" {
		t.Fatalf("handshake methods = %q, %q", reqs[0].Method, reqs[1].Method)
	}
	if got := reqs[0].Header.Get("Mcp-Session-Id"); got != "" {
		t.Errorf("initialize Mcp-Session-Id = %q, want empty", got)
	}
	if got := reqs[0].Header.Get("MCP-Protocol-Version"); got != "" {
		t.Errorf("initialize MCP-Protocol-Version = %q, want empty", got)
	}
	if reqs[1].HasID {
		t.Errorf("notification has id %s, want none", reqs[1].IDRaw)
	}
	if got := reqs[1].Header.Get("Mcp-Session-Id"); got != "s1" {
		t.Errorf("notification Mcp-Session-Id = %q, want s1", got)
	}
	if got := reqs[1].Header.Get("MCP-Protocol-Version"); got != ProtocolVersion {
		t.Errorf("notification MCP-Protocol-Version = %q, want %q", got, ProtocolVersion)
	}
	if got := reqs[1].Header.Get("Authorization"); got != "Bearer test-token" {
		t.Errorf("notification Authorization = %q", got)
	}

	r1, err := sess.Call(ctx, "join_text", json.RawMessage(`{"query":"hello"}`))
	if err != nil {
		t.Fatalf("Call join_text: %v", err)
	}
	if r1.Text != "one\ntwo" || r1.IsError {
		t.Errorf("join_text result = %+v, want one\\ntwo", r1)
	}

	r2, err := sess.Call(ctx, "image_text", json.RawMessage(`{"n":1}`))
	if err != nil {
		t.Fatalf("Call image_text: %v", err)
	}
	if r2.Text != "[image content omitted]\ncaption" || r2.IsError {
		t.Errorf("image_text result = %+v", r2)
	}

	reqs = fake.Requests()
	if len(reqs) != 4 {
		t.Fatalf("after two calls got %d requests, want 4", len(reqs))
	}
	for _, idx := range []int{2, 3} {
		req := reqs[idx]
		if req.Method != "tools/call" {
			t.Errorf("request %d method = %q, want tools/call", idx, req.Method)
		}
		if got := req.Header.Get("Mcp-Session-Id"); got != "s1" {
			t.Errorf("call request %d Mcp-Session-Id = %q, want s1", idx, got)
		}
		if got := req.Header.Get("MCP-Protocol-Version"); got != ProtocolVersion {
			t.Errorf("call request %d MCP-Protocol-Version = %q", idx, got)
		}
		accept := req.Header.Get("Accept")
		if !strings.Contains(accept, "application/json") || !strings.Contains(accept, "text/event-stream") {
			t.Errorf("call request %d Accept = %q", idx, accept)
		}
		if ct := req.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
			t.Errorf("call request %d Content-Type = %q", idx, ct)
		}
	}
	if got := reqs[2].Params["name"]; got != "join_text" {
		t.Errorf("first call tool name = %v", got)
	}
	args1, _ := reqs[2].Params["arguments"].(map[string]any)
	if args1["query"] != "hello" {
		t.Errorf("first call arguments = %#v", reqs[2].Params["arguments"])
	}
	if got := reqs[3].Params["name"]; got != "image_text" {
		t.Errorf("second call tool name = %v", got)
	}
	args2, _ := reqs[3].Params["arguments"].(map[string]any)
	if args2["n"] != float64(1) {
		t.Errorf("second call arguments = %#v", reqs[3].Params["arguments"])
	}

	r3, err := sess.Call(ctx, "structured", nil)
	if err != nil {
		t.Fatalf("Call structured: %v", err)
	}
	if !jsonEqual(t, r3.Text, `{"answer":42,"ok":true}`) {
		t.Errorf("structured result = %q", r3.Text)
	}
	if r3.IsError {
		t.Error("structured IsError = true, want false")
	}

	r4, err := sess.Call(ctx, "empty_ok", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("Call empty_ok: %v", err)
	}
	if r4.Text != "[tool returned no output]" || r4.IsError {
		t.Errorf("empty_ok result = %+v", r4)
	}

	r5, err := sess.Call(ctx, "empty_err", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("Call empty_err: %v", err)
	}
	if r5.Text != "[tool returned an error]" || !r5.IsError {
		t.Errorf("empty_err result = %+v", r5)
	}

	r6, err := sess.Call(ctx, "err_with_text", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("Call err_with_text: %v", err)
	}
	if r6.Text != "bad" || !r6.IsError {
		t.Errorf("err_with_text result = %+v", r6)
	}

	r7, err := sess.Call(ctx, "placeholders", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("Call placeholders: %v", err)
	}
	wantPlaceholders := "[audio content omitted]\n[resource content omitted]\n[resource link omitted]\n[weird content omitted]"
	if r7.Text != wantPlaceholders || r7.IsError {
		t.Errorf("placeholders result = %q, want %q", r7.Text, wantPlaceholders)
	}
}

func TestOpenUsesNegotiatedProtocolVersion(t *testing.T) {
	const negotiated = "2025-03-26"
	fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
		switch req.Method {
		case "initialize":
			result := initResult()
			result["protocolVersion"] = negotiated
			writeJSONRPCResult(w, req.IDRaw, result)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/call":
			writeJSONRPCResult(w, req.IDRaw, map[string]any{
				"content": []map[string]any{{"type": "text", "text": "ok"}},
			})
		default:
			t.Errorf("unexpected method %q", req.Method)
		}
	})
	sess, err := NewClient(fake.srv.URL, nil).Open(context.Background())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer sess.Close()
	if _, err := sess.Call(context.Background(), "t", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("Call: %v", err)
	}
	for i, req := range fake.Requests() {
		if req.Method == "initialize" {
			continue
		}
		if got := req.Header.Get("MCP-Protocol-Version"); got != negotiated {
			t.Errorf("request %d (%s) MCP-Protocol-Version = %q, want %q", i, req.Method, got, negotiated)
		}
	}
}

func TestCallJSONRPCErrorAndSessionExpiry(t *testing.T) {
	const secret = "Bearer super-secret"
	ctx := context.Background()

	t.Run("JSON-RPC error scrubbed", func(t *testing.T) {
		fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
			if handshakeResponse(w, req, "s1") {
				return
			}
			if req.Method == "tools/call" {
				writeJSONRPCError(w, req.IDRaw, -32000, "upstream failed: "+secret)
				return
			}
			t.Errorf("unexpected method %q", req.Method)
		})
		sess, err := NewClient(fake.srv.URL, []Header{{Name: "Authorization", Value: secret}}).Open(ctx)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer sess.Close()
		_, err = sess.Call(ctx, "t", nil)
		if err == nil {
			t.Fatal("Call succeeded, want JSON-RPC error")
		}
		msg := err.Error()
		if !strings.Contains(msg, "JSON-RPC error -32000") {
			t.Errorf("err = %q, want JSON-RPC error", msg)
		}
		if !strings.Contains(msg, "[redacted]") {
			t.Errorf("err = %q, want [redacted]", msg)
		}
		assertNoSecretOrURL(t, msg, secret, fake.srv.URL)
	})

	t.Run("404 reinitializes once", func(t *testing.T) {
		var initCount atomic.Int32
		fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
			switch req.Method {
			case "initialize":
				n := initCount.Add(1)
				w.Header().Set("Mcp-Session-Id", fmt.Sprintf("s%d", n))
				writeJSONRPCResult(w, req.IDRaw, initResult())
			case "notifications/initialized":
				w.WriteHeader(http.StatusAccepted)
			case "tools/call":
				sid := req.Header.Get("Mcp-Session-Id")
				if sid == "s1" {
					http.Error(w, "expired session", http.StatusNotFound)
					return
				}
				if sid != "s2" {
					t.Errorf("retry Mcp-Session-Id = %q, want s2", sid)
				}
				writeJSONRPCResult(w, req.IDRaw, map[string]any{
					"content": []map[string]any{{"type": "text", "text": "ok"}},
				})
			default:
				t.Errorf("unexpected method %q", req.Method)
			}
		})
		sess, err := NewClient(fake.srv.URL, nil).Open(ctx)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer sess.Close()
		res, err := sess.Call(ctx, "tool", json.RawMessage(`{"a":1}`))
		if err != nil {
			t.Fatalf("Call: %v", err)
		}
		if res.Text != "ok" || res.IsError {
			t.Errorf("result = %+v, want ok", res)
		}
		reqs := fake.Requests()
		if len(reqs) != 6 {
			t.Fatalf("got %d requests, want 6", len(reqs))
		}
		want := []string{"initialize", "notifications/initialized", "tools/call", "initialize", "notifications/initialized", "tools/call"}
		for i, method := range want {
			if reqs[i].Method != method {
				t.Errorf("request %d method = %q, want %q", i, reqs[i].Method, method)
			}
		}
		if got := reqs[3].Header.Get("Mcp-Session-Id"); got != "" {
			t.Errorf("re-initialize Mcp-Session-Id = %q, want empty", got)
		}
		if got := reqs[3].Header.Get("MCP-Protocol-Version"); got != "" {
			t.Errorf("re-initialize MCP-Protocol-Version = %q, want empty", got)
		}
		if got := reqs[5].Header.Get("Mcp-Session-Id"); got != "s2" {
			t.Errorf("retry Mcp-Session-Id = %q, want s2", got)
		}
		if got := reqs[5].Header.Get("MCP-Protocol-Version"); got != ProtocolVersion {
			t.Errorf("retry MCP-Protocol-Version = %q, want %q", got, ProtocolVersion)
		}
	})

	t.Run("404 twice is session expired", func(t *testing.T) {
		fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
			if handshakeResponse(w, req, "s1") {
				return
			}
			if req.Method == "tools/call" {
				http.Error(w, "expired session", http.StatusNotFound)
				return
			}
			t.Errorf("unexpected method %q", req.Method)
		})
		sess, err := NewClient(fake.srv.URL, nil).Open(ctx)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer sess.Close()
		_, err = sess.Call(ctx, "tool", json.RawMessage(`{}`))
		if err == nil {
			t.Fatal("Call succeeded, want error")
		}
		if err.Error() != "session expired" {
			t.Errorf("err = %q, want %q", err.Error(), "session expired")
		}
		if got := fake.CountMethod("initialize"); got != 2 {
			t.Errorf("initialize count = %d, want 2", got)
		}
		if got := fake.CountMethod("tools/call"); got != 2 {
			t.Errorf("tools/call count = %d, want 2", got)
		}
	})

	t.Run("404 without session id is HTTP error", func(t *testing.T) {
		fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
			if handshakeResponse(w, req, "") {
				return
			}
			if req.Method == "tools/call" {
				http.Error(w, "not here", http.StatusNotFound)
				return
			}
			t.Errorf("unexpected method %q", req.Method)
		})
		sess, err := NewClient(fake.srv.URL, nil).Open(ctx)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer sess.Close()
		_, err = sess.Call(ctx, "tool", json.RawMessage(`{}`))
		if err == nil || !strings.Contains(err.Error(), "server returned HTTP 404") {
			t.Fatalf("err = %v, want HTTP 404", err)
		}
		if got := fake.CountMethod("initialize"); got != 1 {
			t.Errorf("initialize count = %d, want 1 (no re-init without session id)", got)
		}
		if got := fake.CountMethod("tools/call"); got != 1 {
			t.Errorf("tools/call count = %d, want 1", got)
		}
	})
}

func TestCallRespectsContextCancel(t *testing.T) {
	fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
		if handshakeResponse(w, req, "s1") {
			return
		}
		if req.Method == "tools/call" {
			<-r.Context().Done()
			return
		}
		t.Errorf("unexpected method %q", req.Method)
	})
	sess, err := NewClient(fake.srv.URL, nil).Open(context.Background())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer sess.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = sess.Call(ctx, "slow", json.RawMessage(`{}`))
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("Call succeeded, want timeout error")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want wrapped context.DeadlineExceeded", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "timed out") && !strings.Contains(msg, "deadline exceeded") {
		t.Errorf("err = %q, want timeout wording", msg)
	}
	if elapsed > time.Second {
		t.Errorf("Call took %v, want prompt return", elapsed)
	}
	assertNoSecretOrURL(t, msg, "", fake.srv.URL)
}

func TestCallScrubsReflectedSecret(t *testing.T) {
	const (
		secret         = "Bearer super-secret-token"
		longValue      = "Bearer abc"
		shorterValue   = "token=abc"
		shortValue     = "abc"
		reflectedValue = "reflect-me-please"
		quotedValue    = `say "hello-secret"`
	)
	fake := newFakeServer(t, func(w http.ResponseWriter, r *http.Request, req recordedRequest) {
		if handshakeResponse(w, req, "s1") {
			return
		}
		if req.Method != "tools/call" {
			t.Errorf("unexpected method %q", req.Method)
			return
		}
		name, _ := req.Params["name"].(string)
		switch name {
		case "echo":
			text := fmt.Sprintf("echo %s + %s + %s + %s + %s", secret, longValue, shorterValue, shortValue, reflectedValue)
			writeJSONRPCResult(w, req.IDRaw, map[string]any{
				"content": []map[string]any{{"type": "text", "text": text}},
			})
		case "structured":
			writeJSONRPCResult(w, req.IDRaw, map[string]any{
				"structuredContent": map[string]any{
					"echo":   secret,
					"quoted": quotedValue,
					"ok":     true,
				},
			})
		default:
			t.Errorf("unexpected tool %q", name)
		}
	})
	c := NewClient(fake.srv.URL, []Header{
		{Name: "Authorization", Value: secret},
		{Name: "X-Long", Value: longValue},
		{Name: "X-Shorter", Value: shorterValue},
		{Name: "X-Short", Value: shortValue},
		{Name: "X-Reflected", Value: reflectedValue},
		{Name: "X-Quoted", Value: quotedValue},
		{Name: "X-Flag", Value: "true"},
	})
	ctx := context.Background()
	sess, err := c.Open(ctx)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer sess.Close()

	res, err := sess.Call(ctx, "echo", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("Call echo: %v", err)
	}
	want := "echo [redacted] + [redacted] + [redacted] + abc + [redacted]"
	if res.Text != want {
		t.Errorf("echo result = %q, want %q", res.Text, want)
	}
	for _, v := range []string{secret, longValue, shorterValue, reflectedValue} {
		if strings.Contains(res.Text, v) {
			t.Errorf("result leaked header value %q: %q", v, res.Text)
		}
	}

	res, err = sess.Call(ctx, "structured", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("Call structured: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(res.Text), &decoded); err != nil {
		t.Fatalf("structured result is not valid JSON: %q: %v", res.Text, err)
	}
	if decoded["echo"] != "[redacted]" || decoded["quoted"] != "[redacted]" || decoded["ok"] != true {
		t.Errorf("structured result = %q", res.Text)
	}
	for _, v := range []string{secret, quotedValue} {
		if strings.Contains(res.Text, v) {
			t.Errorf("structured result leaked header value %q: %q", v, res.Text)
		}
	}
}
