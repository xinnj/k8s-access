package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ProviderToolName returns the model-facing provider name for a tool:
// mcp_<server>_<sanitized tool>, limited to 64 characters with a hash suffix
// on overflow.
func ProviderToolName(serverName, toolName string) string {
	base := "mcp_" + serverName + "_" + sanitizeToolName(toolName)
	if len(base) <= ProviderNameMaxLen {
		return base
	}
	return appendHashSuffix(base, hash8(serverName+"\x00"+toolName))
}

func sanitizeToolName(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		switch {
		case r >= 'A' && r <= 'Z',
			r >= 'a' && r <= 'z',
			r >= '0' && r <= '9',
			r == '_',
			r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

func appendHashSuffix(name, hash string) string {
	keep := ProviderNameMaxLen - len(hash) - 1
	if len(name) > keep {
		name = name[:keep]
	}
	return name + "_" + hash
}

func hash8(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:8]
}

// providerNameFor chooses the provider name for a tool at the given 0-based
// position, resolving collisions on the same server with hash suffixes.
func providerNameFor(serverName, toolName string, index int, used map[string]bool) (string, bool) {
	base := ProviderToolName(serverName, toolName)
	if !used[base] {
		return base, true
	}
	hashed := appendHashSuffix(base, hash8(serverName+"\x00"+toolName))
	if !used[hashed] {
		return hashed, true
	}
	indexed := appendHashSuffix(hashed, hash8(serverName+"\x00"+toolName+"\x00"+strconv.Itoa(index)))
	if !used[indexed] {
		return indexed, true
	}
	return "", false
}

type rawTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Annotations *struct {
		ReadOnlyHint bool `json:"readOnlyHint"`
	} `json:"annotations"`
}

type listToolsResult struct {
	Tools      []rawTool `json:"tools"`
	NextCursor string    `json:"nextCursor"`
}

// Discover performs a one-shot initialize handshake and returns all tools the
// server exposes, following nextCursor pagination up to MaxToolPages.
func (c *Client) Discover(ctx context.Context, serverName string) ([]Tool, error) {
	s, err := c.Open(ctx)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	return s.discover(ctx, serverName)
}

func (s *Session) discover(ctx context.Context, serverName string) ([]Tool, error) {
	tools := make([]Tool, 0)
	used := make(map[string]bool)
	cursor := ""
	for page := 1; ; page++ {
		result, err := s.listToolsPage(ctx, cursor)
		if err != nil {
			return nil, err
		}
		if len(tools)+len(result.Tools) > MaxTools {
			return nil, errors.New("server exposes more than 100 tools")
		}
		for _, rt := range result.Tools {
			if rt.Name == "" {
				return nil, errors.New("tool is missing a name")
			}
			// A tool name cannot be redacted without breaking tools/call
			// addressing, so reject the whole discovery without echoing it.
			if s.client.containsHeaderValue(rt.Name) {
				return nil, errors.New("tools/list returned an unsupported tool name")
			}
			index := len(tools)
			provider, ok := providerNameFor(serverName, rt.Name, index, used)
			if !ok {
				return nil, fmt.Errorf("tools/list returned duplicate tool name %s", s.client.scrub(rt.Name))
			}
			used[provider] = true
			readOnly := rt.Annotations != nil && rt.Annotations.ReadOnlyHint
			schema := rt.InputSchema
			if len(s.client.scrubValues()) > 0 {
				trimmed := bytes.TrimSpace(schema)
				if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
					scrubbed, err := s.client.scrubStructured(trimmed)
					if err != nil {
						return nil, err
					}
					schema = json.RawMessage(scrubbed)
				}
			}
			tools = append(tools, Tool{
				Name:         rt.Name,
				ProviderName: provider,
				Description:  s.client.scrub(rt.Description),
				InputSchema:  normalizeInputSchema(schema),
				ReadOnly:     readOnly,
			})
		}
		if err := checkToolsMetadataSize(tools); err != nil {
			return nil, err
		}
		if result.NextCursor == "" {
			return tools, nil
		}
		if page >= MaxToolPages {
			return nil, errors.New("tools/list returned more than 20 pages")
		}
		cursor = result.NextCursor
	}
}

func (s *Session) listToolsPage(ctx context.Context, cursor string) (*listToolsResult, error) {
	var params json.RawMessage
	if cursor == "" {
		params = json.RawMessage(`{}`)
	} else {
		encoded, err := json.Marshal(struct {
			Cursor string `json:"cursor"`
		}{Cursor: cursor})
		if err != nil {
			return nil, errInvalidResponse
		}
		params = encoded
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	env, _, err := s.requestLocked(ctx, "tools/list", params)
	if err != nil {
		return nil, err
	}
	return parseListToolsResult(env.Result)
}

func parseListToolsResult(raw json.RawMessage) (*listToolsResult, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errInvalidResponse
	}
	var result listToolsResult
	if err := json.Unmarshal(trimmed, &result); err != nil {
		return nil, errInvalidResponse
	}
	return &result, nil
}

func normalizeInputSchema(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return json.RawMessage(`{"type":"object"}`)
	}
	return json.RawMessage(trimmed)
}

func checkToolsMetadataSize(tools []Tool) error {
	data, err := json.Marshal(tools)
	if err != nil {
		return errInvalidResponse
	}
	if len(data) > MaxToolsJSONBytes {
		return errors.New("server tool list is too large (max 256 KiB)")
	}
	return nil
}
