// Package mcp implements a Streamable HTTP MCP client.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	// ProtocolVersion is the MCP protocol version the client negotiates.
	ProtocolVersion = "2025-06-18"
	// MaxResponseBytes is the maximum response body size accepted from a server.
	MaxResponseBytes = 1 << 20
	// MaxTools is the maximum number of tools accepted from a server.
	MaxTools = 100
	// MaxToolsJSONBytes is the maximum serialized tool metadata size.
	MaxToolsJSONBytes = 256 * 1024
	// MaxToolPages is the maximum number of tools/list pages followed.
	MaxToolPages = 20
	// ProviderNameMaxLen is the maximum provider tool name length.
	ProviderNameMaxLen = 64
)

var (
	errResponseTooLarge = errors.New("response is too large")
	errInvalidResponse  = errors.New("invalid response")
	errSessionExpired   = errors.New("session expired")
)

// Header is a configured HTTP header sent with every request to a server.
type Header struct {
	Name, Value string
}

// Tool is a normalized tool discovered from an MCP server.
type Tool struct {
	Name         string          `json:"name"`
	ProviderName string          `json:"provider_name"`
	Description  string          `json:"description"`
	InputSchema  json.RawMessage `json:"input_schema"`
	ReadOnly     bool            `json:"read_only"`
}

// Result is the flattened result of a tool call.
type Result struct {
	Text    string
	IsError bool
}

// Client is a Streamable HTTP MCP client for one server.
type Client struct {
	URL     string
	Headers []Header
	HTTP    *http.Client
}

// NewClient creates a client. The HTTP client does not follow redirects and
// has no timeout; callers bound requests with contexts.
func NewClient(rawURL string, headers []Header) *Client {
	hs := make([]Header, len(headers))
	copy(hs, headers)
	return &Client{
		URL:     rawURL,
		Headers: hs,
		HTTP: &http.Client{
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// scrubValues returns the distinct configured header values of at least 4
// characters, longest first.
func (c *Client) scrubValues() []string {
	if c == nil || len(c.Headers) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(c.Headers))
	values := make([]string, 0, len(c.Headers))
	for _, h := range c.Headers {
		if len(h.Value) < 4 || seen[h.Value] {
			continue
		}
		seen[h.Value] = true
		values = append(values, h.Value)
	}
	sort.SliceStable(values, func(i, j int) bool {
		return len(values[i]) > len(values[j])
	})
	return values
}

// scrub replaces every configured header value of at least 4 characters with
// "[redacted]", longest values first.
func (c *Client) scrub(text string) string {
	if text == "" || c == nil || len(c.Headers) == 0 {
		return text
	}
	values := c.scrubValues()
	if len(values) == 0 {
		return text
	}
	pairs := make([]string, 0, len(values)*2)
	for _, v := range values {
		pairs = append(pairs, v, "[redacted]")
	}
	return strings.NewReplacer(pairs...).Replace(text)
}

// containsHeaderValue reports whether text contains any configured header value
// of at least 4 characters.
func (c *Client) containsHeaderValue(text string) bool {
	if text == "" || c == nil || len(c.Headers) == 0 {
		return false
	}
	for _, value := range c.scrubValues() {
		if strings.Contains(text, value) {
			return true
		}
	}
	return false
}

func truncateUTF8Bytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	i := max
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i]
}

func (c *Client) bodySnippet(body []byte) string {
	s := strings.TrimSpace(string(body))
	if s == "" {
		return ""
	}
	s = c.scrub(s)
	return truncateUTF8Bytes(s, 512)
}

func (c *Client) statusError(status int, body []byte) error {
	msg := fmt.Sprintf("server returned HTTP %d", status)
	if snippet := c.bodySnippet(body); snippet != "" {
		msg += ": " + snippet
	}
	return &httpStatusError{status: status, msg: msg}
}

func (c *Client) rpcError(rpcErr *rpcErrorResponse) error {
	return fmt.Errorf("JSON-RPC error %d: %s", rpcErr.Code, c.scrub(rpcErr.Message))
}

func (c *Client) transportError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("request timed out: %w", context.DeadlineExceeded)
	}
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("request canceled: %w", context.Canceled)
	}
	if ctx != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			if errors.Is(ctxErr, context.DeadlineExceeded) {
				return fmt.Errorf("request timed out: %w", context.DeadlineExceeded)
			}
			if errors.Is(ctxErr, context.Canceled) {
				return fmt.Errorf("request canceled: %w", context.Canceled)
			}
		}
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return errors.New("request timed out")
	}
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		err = ue.Err
	}
	msg := c.scrub(err.Error())
	if c.URL != "" {
		msg = strings.ReplaceAll(msg, c.URL, "[server]")
		if parsed, parseErr := url.Parse(c.URL); parseErr == nil {
			if parsed.Host != "" {
				msg = strings.ReplaceAll(msg, parsed.Host, "[server]")
			}
			if host := parsed.Hostname(); host != "" {
				msg = strings.ReplaceAll(msg, host, "[server]")
			}
		}
	}
	return fmt.Errorf("request failed: %s", msg)
}

type httpStatusError struct {
	status int
	msg    string
}

func (e *httpStatusError) Error() string {
	return e.msg
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int64          `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcEnvelope struct {
	JSONRPC string            `json:"jsonrpc"`
	ID      json.RawMessage   `json:"id"`
	Method  string            `json:"method"`
	Result  json.RawMessage   `json:"result"`
	Error   *rpcErrorResponse `json:"error"`
}

type rpcErrorResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Session is an initialized MCP session. It is safe for concurrent use.
type Session struct {
	client          *Client
	mu              sync.Mutex
	nextID          int64
	sessionID       string
	protocolVersion string
}

// Open performs the initialize handshake and sends
// notifications/initialized.
func (c *Client) Open(ctx context.Context) (*Session, error) {
	s := &Session{client: c, nextID: 1}
	if err := s.init(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// Close releases the session. It is a no-op for now.
func (s *Session) Close() {}

func (s *Session) init(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.initLocked(ctx)
}

type initializeParams struct {
	ProtocolVersion string         `json:"protocolVersion"`
	Capabilities    map[string]any `json:"capabilities"`
	ClientInfo      clientInfo     `json:"clientInfo"`
}

type clientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

func (s *Session) initLocked(ctx context.Context) (err error) {
	prevSessionID, prevProtocolVersion := s.sessionID, s.protocolVersion
	// Initialize is a fresh handshake: it carries no session id or protocol
	// version from a previous session.
	s.sessionID = ""
	s.protocolVersion = ""
	defer func() {
		if err != nil {
			// A failed re-initialization must not poison the cached session:
			// restore the previous state so a later call can try again.
			s.sessionID, s.protocolVersion = prevSessionID, prevProtocolVersion
		}
	}()

	params, err := json.Marshal(initializeParams{
		ProtocolVersion: ProtocolVersion,
		Capabilities:    map[string]any{},
		ClientInfo:      clientInfo{Name: "k8s-access", Version: "1"},
	})
	if err != nil {
		return errInvalidResponse
	}
	env, headers, err := s.requestLocked(ctx, "initialize", params)
	if err != nil {
		return err
	}
	version, err := parseInitializeResult(env.Result)
	if err != nil {
		return err
	}
	s.protocolVersion = version
	s.sessionID = headers.Get("Mcp-Session-Id")

	return s.notifyLocked(ctx, "notifications/initialized")
}

func parseInitializeResult(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", errInvalidResponse
	}
	var result struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := json.Unmarshal(trimmed, &result); err != nil {
		return "", errInvalidResponse
	}
	if result.ProtocolVersion == "" {
		return ProtocolVersion, nil
	}
	return result.ProtocolVersion, nil
}

func (s *Session) requestLocked(ctx context.Context, method string, params json.RawMessage) (*rpcEnvelope, http.Header, error) {
	id := s.nextID
	s.nextID++
	msg := rpcMessage{
		JSONRPC: "2.0",
		ID:      &id,
		Method:  method,
		Params:  params,
	}
	payload, err := json.Marshal(msg)
	if err != nil {
		return nil, nil, errInvalidResponse
	}
	return s.exchangeLocked(ctx, method, payload, id)
}

func (s *Session) exchangeLocked(ctx context.Context, method string, payload []byte, id int64) (*rpcEnvelope, http.Header, error) {
	resp, err := s.postLocked(ctx, method, payload)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, s.statusErrorLocked(ctx, resp)
	}

	if isEventStream(resp.Header.Get("Content-Type")) {
		env, err := s.client.readSSE(ctx, resp.Body, id)
		if err != nil {
			return nil, nil, err
		}
		if env.Error != nil {
			return nil, nil, s.client.rpcError(env.Error)
		}
		return env, resp.Header, nil
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return nil, nil, s.client.transportError(ctx, err)
	}
	if len(body) > MaxResponseBytes {
		return nil, nil, errResponseTooLarge
	}
	env, err := parseJSONResponse(body, id)
	if err != nil {
		return nil, nil, err
	}
	if env.Error != nil {
		return nil, nil, s.client.rpcError(env.Error)
	}
	return env, resp.Header, nil
}

func (s *Session) postLocked(ctx context.Context, method string, payload []byte) (*http.Response, error) {
	c := s.client
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(payload))
	if err != nil {
		return nil, errors.New("invalid server URL")
	}
	for _, h := range c.Headers {
		if h.Name == "" {
			continue
		}
		req.Header.Set(h.Name, h.Value)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if method != "initialize" {
		if s.protocolVersion != "" {
			req.Header.Set("MCP-Protocol-Version", s.protocolVersion)
		}
		if s.sessionID != "" {
			req.Header.Set("Mcp-Session-Id", s.sessionID)
		}
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, c.transportError(ctx, err)
	}
	return resp, nil
}

func (s *Session) statusErrorLocked(ctx context.Context, resp *http.Response) error {
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return s.client.transportError(ctx, err)
	}
	return s.client.statusError(resp.StatusCode, body)
}

func (s *Session) notifyLocked(ctx context.Context, method string) error {
	msg := rpcMessage{
		JSONRPC: "2.0",
		Method:  method,
	}
	payload, err := json.Marshal(msg)
	if err != nil {
		return errInvalidResponse
	}
	resp, err := s.postLocked(ctx, method, payload)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return s.statusErrorLocked(ctx, resp)
	}
	n, err := io.Copy(io.Discard, io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return s.client.transportError(ctx, err)
	}
	if n > MaxResponseBytes {
		return errResponseTooLarge
	}
	return nil
}

func isEventStream(contentType string) bool {
	if contentType == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "text/event-stream")
	}
	return strings.EqualFold(mediaType, "text/event-stream")
}

func validResponseEnvelope(env *rpcEnvelope) bool {
	if env.Method != "" {
		return false
	}
	if env.Error != nil {
		return true
	}
	trimmed := bytes.TrimSpace(env.Result)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func idMatches(raw json.RawMessage, id int64) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return false
	}
	switch x := v.(type) {
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n == id
		}
		if f, err := x.Float64(); err == nil {
			return f == float64(id)
		}
	case string:
		if n, err := strconv.ParseInt(x, 10, 64); err == nil {
			return n == id
		}
	}
	return false
}

func parseJSONResponse(body []byte, id int64) (*rpcEnvelope, error) {
	var env rpcEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, errInvalidResponse
	}
	if !validResponseEnvelope(&env) {
		return nil, errInvalidResponse
	}
	if !idMatches(env.ID, id) {
		return nil, errInvalidResponse
	}
	return &env, nil
}

// readSSE scans a text/event-stream response for the JSON-RPC response whose
// id matches id. It joins consecutive data: lines per event, ignores
// notifications and stops as soon as the matching response is found.
func (c *Client) readSSE(ctx context.Context, r io.Reader, id int64) (*rpcEnvelope, error) {
	limited := &io.LimitedReader{R: r, N: MaxResponseBytes + 1}
	reader := bufio.NewReader(limited)
	var total int64
	var dataLines []string

	dispatch := func() (*rpcEnvelope, bool) {
		if len(dataLines) == 0 {
			return nil, false
		}
		payload := strings.Join(dataLines, "\n")
		dataLines = nil
		var env rpcEnvelope
		if err := json.Unmarshal([]byte(payload), &env); err != nil {
			return nil, false
		}
		if !validResponseEnvelope(&env) || !idMatches(env.ID, id) {
			return nil, false
		}
		return &env, true
	}

	for {
		lineBytes, err := reader.ReadBytes('\n')
		total += int64(len(lineBytes))
		if total > MaxResponseBytes {
			return nil, errResponseTooLarge
		}
		if len(lineBytes) > 0 {
			line := strings.TrimSuffix(string(lineBytes), "\n")
			line = strings.TrimSuffix(line, "\r")
			if line == "" {
				if env, ok := dispatch(); ok {
					return env, nil
				}
			} else if !strings.HasPrefix(line, ":") {
				field, value, found := strings.Cut(line, ":")
				if found && field == "data" {
					if strings.HasPrefix(value, " ") {
						value = value[1:]
					}
					dataLines = append(dataLines, value)
				} else if !found && line == "data" {
					dataLines = append(dataLines, "")
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if env, ok := dispatch(); ok {
					return env, nil
				}
				return nil, errInvalidResponse
			}
			return nil, c.transportError(ctx, err)
		}
	}
}

// Call invokes a tool. The original MCP tool name and arguments are sent in
// tools/call; a 404 with a session id triggers one re-initialization and one
// retry.
func (s *Session) Call(ctx context.Context, tool string, arguments json.RawMessage) (Result, error) {
	if len(bytes.TrimSpace(arguments)) == 0 {
		arguments = json.RawMessage(`{}`)
	}
	params, err := json.Marshal(struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}{
		Name:      tool,
		Arguments: arguments,
	})
	if err != nil {
		return Result{}, errors.New("invalid arguments")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	retried := false
	for {
		env, _, err := s.requestLocked(ctx, "tools/call", params)
		if err == nil {
			return s.client.flattenResult(env.Result)
		}
		var statusErr *httpStatusError
		if errors.As(err, &statusErr) && statusErr.status == http.StatusNotFound {
			if retried {
				return Result{}, errSessionExpired
			}
			if s.sessionID != "" {
				if reinitErr := s.initLocked(ctx); reinitErr != nil {
					return Result{}, reinitErr
				}
				retried = true
				continue
			}
		}
		return Result{}, err
	}
}

type toolResultPayload struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StructuredContent json.RawMessage `json:"structuredContent"`
	IsError           bool            `json:"isError"`
}

func (c *Client) flattenResult(raw json.RawMessage) (Result, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return Result{}, errInvalidResponse
	}
	var payload toolResultPayload
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return Result{}, errInvalidResponse
	}
	parts := make([]string, 0, len(payload.Content))
	for _, block := range payload.Content {
		switch block.Type {
		case "text":
			parts = append(parts, block.Text)
		case "image":
			parts = append(parts, "[image content omitted]")
		case "audio":
			parts = append(parts, "[audio content omitted]")
		case "resource":
			parts = append(parts, "[resource content omitted]")
		case "resource_link":
			parts = append(parts, "[resource link omitted]")
		default:
			parts = append(parts, fmt.Sprintf("[%s content omitted]", block.Type))
		}
	}
	text := strings.Join(parts, "\n")
	fromStructured := false
	if len(payload.Content) == 0 {
		structured := bytes.TrimSpace(payload.StructuredContent)
		if len(structured) > 0 && !bytes.Equal(structured, []byte("null")) {
			scrubbed, err := c.scrubStructured(structured)
			if err != nil {
				return Result{}, err
			}
			text = scrubbed
			fromStructured = true
		}
	}
	if !fromStructured {
		text = c.scrub(text)
	}
	if text == "" {
		if payload.IsError {
			text = "[tool returned an error]"
		} else {
			text = "[tool returned no output]"
		}
	}
	return Result{Text: text, IsError: payload.IsError}, nil
}

// scrubStructured re-marshals a structuredContent JSON value after scrubbing
// all of its string values (and keys), so scrubbing cannot match JSON syntax
// and still catches values JSON escaped.
func (c *Client) scrubStructured(raw []byte) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return "", errInvalidResponse
	}
	value = c.scrubJSONValue(value)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return "", errInvalidResponse
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

func (c *Client) scrubJSONValue(value any) any {
	switch v := value.(type) {
	case string:
		return c.scrub(v)
	case []any:
		for i := range v {
			v[i] = c.scrubJSONValue(v[i])
		}
		return v
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			out[c.scrub(k)] = c.scrubJSONValue(item)
		}
		return out
	default:
		return value
	}
}
