package portal

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/store"
)

func seedPortalSkill(t *testing.T, ts *apiTestServer, userID uuid.UUID, name, body string, supporting map[string]string) *store.Skill {
	t.Helper()
	files := []store.SkillFile{{Path: "SKILL.md", Content: body, Size: len(body)}}
	paths := make([]string, 0, len(supporting))
	for path := range supporting {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		content := supporting[path]
		files = append(files, store.SkillFile{Path: path, Content: content, Size: len(content)})
	}
	skill, err := ts.db.CreateSkill(context.Background(), store.CreateSkillParams{
		Name: name, Description: name + " description",
		Files: files, CreatedBy: userID,
	})
	if err != nil {
		t.Fatalf("CreateSkill(%s): %v", name, err)
	}
	return skill
}

func setPortalSkillSettings(t *testing.T, ts *apiTestServer, userID, skillID uuid.UUID, enabled, global bool) {
	t.Helper()
	if _, err := ts.db.UpdateSkillSettings(context.Background(), skillID, enabled, global, userID); err != nil {
		t.Fatalf("UpdateSkillSettings: %v", err)
	}
}

func addSkillsGrant(t *testing.T, ts *apiTestServer, userID, clusterID uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	group, err := ts.db.CreateGroup(ctx, "skills-team-"+uuid.NewString()[:8])
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := ts.db.AddGroupMember(ctx, group.ID, userID); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	if _, err := ts.db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: group.ID, ClusterID: clusterID, Profile: store.ProfileSkills,
		Namespaces: []string{"*"},
	}); err != nil {
		t.Fatalf("PutPolicy skills: %v", err)
	}
}

func adminUser(t *testing.T, ts *apiTestServer) *store.User {
	t.Helper()
	admin, err := ts.db.GetUserByEmail(context.Background(), ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	return admin
}

func TestUserClusterSkillsEndpoint(t *testing.T) {
	ts := newAPITestServer(t, nil)
	loginAdmin(t, ts.testServer)
	ctx := context.Background()
	admin := adminUser(t, ts)

	prod := seedAssistantCluster(t, ts, admin.ID, "skills-endpoint-prod")
	staging := seedAssistantCluster(t, ts, admin.ID, "skills-endpoint-staging")
	alpha := seedPortalSkill(t, ts, admin.ID, "alpha", "# Alpha", nil)
	setPortalSkillSettings(t, ts, admin.ID, alpha.ID, true, true)
	beta := seedPortalSkill(t, ts, admin.ID, "beta", "# Beta", nil)
	gamma := seedPortalSkill(t, ts, admin.ID, "gamma", "# Gamma", nil)
	setPortalSkillSettings(t, ts, admin.ID, gamma.ID, true, true)
	delta := seedPortalSkill(t, ts, admin.ID, "delta", "# Delta", nil)
	setPortalSkillSettings(t, ts, admin.ID, delta.ID, false, true)
	epsilon := seedPortalSkill(t, ts, admin.ID, "epsilon", "# Epsilon", nil)
	addSkillsGrant(t, ts, admin.ID, prod.ID)
	if err := ts.db.SetClusterSkills(ctx, prod.ID, map[uuid.UUID]bool{
		beta.ID: true, gamma.ID: false, epsilon.ID: false,
	}); err != nil {
		t.Fatalf("SetClusterSkills prod: %v", err)
	}
	if err := ts.db.SetClusterSkills(ctx, staging.ID, map[uuid.UUID]bool{epsilon.ID: true}); err != nil {
		t.Fatalf("SetClusterSkills staging: %v", err)
	}

	resp := ts.doJSON(t, http.MethodGet, "/api/v1/me/assistant/clusters/"+prod.ID.String()+"/skills", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, readBody(t, resp))
	}
	var body struct {
		Enabled bool `json:"enabled"`
		Skills  []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"skills"`
	}
	decodeJSON(t, resp, &body)
	if !body.Enabled {
		t.Fatal("enabled = false, want true")
	}
	if len(body.Skills) != 2 || body.Skills[0].Name != "alpha" || body.Skills[1].Name != "beta" {
		t.Fatalf("skills = %+v, want [alpha beta]", body.Skills)
	}

	// No skills grant on the cluster: enabled false, empty list.
	noGrant := seedAssistantCluster(t, ts, admin.ID, "skills-endpoint-none")
	resp = ts.doJSON(t, http.MethodGet, "/api/v1/me/assistant/clusters/"+noGrant.ID.String()+"/skills", nil, "")
	var none struct {
		Enabled bool `json:"enabled"`
		Skills  []struct {
			Name string `json:"name"`
		} `json:"skills"`
	}
	decodeJSON(t, resp, &none)
	if none.Enabled || len(none.Skills) != 0 {
		t.Fatalf("no-grant response = %+v", none)
	}

	// Grant on a non-Ready cluster does not enable skills.
	pending, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "skills-endpoint-pending", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	addSkillsGrant(t, ts, admin.ID, pending.ID)
	resp = ts.doJSON(t, http.MethodGet, "/api/v1/me/assistant/clusters/"+pending.ID.String()+"/skills", nil, "")
	none = struct {
		Enabled bool `json:"enabled"`
		Skills  []struct {
			Name string `json:"name"`
		} `json:"skills"`
	}{}
	decodeJSON(t, resp, &none)
	if none.Enabled || len(none.Skills) != 0 {
		t.Fatalf("non-ready cluster response = %+v", none)
	}
}

func doPinnedChat(t *testing.T, ts *apiTestServer, login loginResponse, conversationID, content, skill string) (int, string) {
	t.Helper()
	body := map[string]any{"content": content}
	if skill != "" {
		body["skill"] = skill
	}
	resp := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/messages", body, login.CSRFToken)
	return resp.StatusCode, readBody(t, resp)
}

func TestChatPinnedSkillReachesPromptAndStoredMessage(t *testing.T) {
	ts, login, fakeProvider, _, conversationID := setupAssistantRun(t,
		[]provider.Response{textTurn("ok")}, nil)
	admin, conversation := loadLogRun(t, ts, conversationID)
	skill := seedPortalSkill(t, ts, admin.ID, "checkout", "# Checkout steps\n1. Check pods", map[string]string{
		"references/runbook.md": "runbook",
	})
	setPortalSkillSettings(t, ts, admin.ID, skill.ID, true, true)
	addSkillsGrant(t, ts, admin.ID, conversation.ClusterID)

	status, body := doPinnedChat(t, ts, login, conversationID, "help", "checkout")
	if status != http.StatusOK {
		t.Fatalf("status = %d, body = %s", status, body)
	}
	if len(fakeProvider.requests) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(fakeProvider.requests))
	}
	req := fakeProvider.requests[0]
	if !strings.Contains(req.System, "## Selected skill: checkout") || !strings.Contains(req.System, "# Checkout steps") {
		t.Fatalf("system prompt missing selected skill:\n%s", req.System)
	}
	if !strings.Contains(req.System, "## Skills") || !strings.Contains(req.System, "- checkout:") {
		t.Fatalf("system prompt missing skill catalog:\n%s", req.System)
	}
	if got := messageTextOf(req); !strings.Contains(got, "help") {
		t.Fatalf("provider messages missing the user text: %q", got)
	}
	messages, err := ts.db.ListMessages(context.Background(), mustUUID(t, conversationID))
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	found := false
	for _, message := range messages {
		if message.Role == "user" && strings.Contains(string(message.Content), `"skill": "checkout"`) {
			found = true
		}
	}
	if !found {
		t.Fatalf("stored user message missing skill field: %+v", messages)
	}
}

func TestChatPinnedSkillRejectsUnavailable(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, ts *apiTestServer, admin *store.User, clusterID uuid.UUID) string
	}{
		{"unknown name", func(t *testing.T, ts *apiTestServer, admin *store.User, clusterID uuid.UUID) string {
			addSkillsGrant(t, ts, admin.ID, clusterID)
			return "nope"
		}},
		{"disabled skill", func(t *testing.T, ts *apiTestServer, admin *store.User, clusterID uuid.UUID) string {
			addSkillsGrant(t, ts, admin.ID, clusterID)
			skill := seedPortalSkill(t, ts, admin.ID, "disabled", "# Body", nil)
			setPortalSkillSettings(t, ts, admin.ID, skill.ID, false, true)
			return "disabled"
		}},
		{"global overridden off", func(t *testing.T, ts *apiTestServer, admin *store.User, clusterID uuid.UUID) string {
			addSkillsGrant(t, ts, admin.ID, clusterID)
			skill := seedPortalSkill(t, ts, admin.ID, "override", "# Body", nil)
			setPortalSkillSettings(t, ts, admin.ID, skill.ID, true, true)
			if err := ts.db.SetClusterSkills(context.Background(), clusterID, map[uuid.UUID]bool{skill.ID: false}); err != nil {
				t.Fatalf("SetClusterSkills: %v", err)
			}
			return "override"
		}},
		{"picked on another cluster", func(t *testing.T, ts *apiTestServer, admin *store.User, clusterID uuid.UUID) string {
			addSkillsGrant(t, ts, admin.ID, clusterID)
			skill := seedPortalSkill(t, ts, admin.ID, "elsewhere", "# Body", nil)
			other, err := ts.db.CreateCluster(context.Background(), store.CreateClusterParams{
				Name: "skills-other-" + uuid.NewString()[:8], AccessMode: store.AccessModeDirect,
			})
			if err != nil {
				t.Fatalf("CreateCluster: %v", err)
			}
			if err := ts.db.SetClusterSkills(context.Background(), other.ID, map[uuid.UUID]bool{skill.ID: true}); err != nil {
				t.Fatalf("SetClusterSkills: %v", err)
			}
			return "elsewhere"
		}},
		{"no skills grant", func(t *testing.T, ts *apiTestServer, admin *store.User, clusterID uuid.UUID) string {
			skill := seedPortalSkill(t, ts, admin.ID, "nogrant", "# Body", nil)
			setPortalSkillSettings(t, ts, admin.ID, skill.ID, true, true)
			return "nogrant"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts, login, fakeProvider, _, conversationID := setupAssistantRun(t,
				[]provider.Response{textTurn("ok")}, nil)
			admin, conversation := loadLogRun(t, ts, conversationID)
			skillName := tc.setup(t, ts, admin, conversation.ClusterID)
			status, body := doPinnedChat(t, ts, login, conversationID, "help", skillName)
			if status != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body = %s", status, body)
			}
			if !strings.Contains(body, "skill is not available") {
				t.Fatalf("body = %s", body)
			}
			if len(fakeProvider.requests) != 0 {
				t.Fatalf("provider calls = %d, want 0", len(fakeProvider.requests))
			}
			messages, err := ts.db.ListMessages(context.Background(), mustUUID(t, conversationID))
			if err != nil {
				t.Fatalf("ListMessages: %v", err)
			}
			if len(messages) != 0 {
				t.Fatalf("messages stored = %d, want 0", len(messages))
			}
		})
	}
}

func TestAnalyzePinnedSkill(t *testing.T) {
	ts, login, fakeProvider, _, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	admin := adminUser(t, ts)
	run := runTypedCommand(t, ts, login, cluster, "kubectl get pods")
	enableAssistant(t, ts)
	skill := seedPortalSkill(t, ts, admin.ID, "checkout", "# Checkout steps", nil)
	setPortalSkillSettings(t, ts, admin.ID, skill.ID, true, true)
	addSkillsGrant(t, ts, admin.ID, cluster.ID)

	resp := ts.doJSON(t, http.MethodPost, analyzeURL(run), map[string]any{
		"question": "why?", "skill": "checkout",
	}, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}
	if len(fakeProvider.requests) != 1 {
		t.Fatalf("provider calls = %d", len(fakeProvider.requests))
	}
	if !strings.Contains(fakeProvider.requests[0].System, "## Selected skill: checkout") {
		t.Fatalf("system prompt missing selected skill:\n%s", fakeProvider.requests[0].System)
	}
	messages, err := ts.db.ListMessages(context.Background(), run.ConversationID)
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	found := false
	for _, message := range messages {
		if message.Role == "user" && strings.Contains(string(message.Content), `"skill": "checkout"`) {
			found = true
		}
	}
	if !found {
		t.Fatalf("stored analyze user message missing skill field: %+v", messages)
	}
}

func TestPromptSkillCatalogAndNoSkills(t *testing.T) {
	t.Run("catalog offered", func(t *testing.T) {
		ts, login, fakeProvider, _, conversationID := setupAssistantRun(t,
			[]provider.Response{textTurn("ok")}, nil)
		admin, conversation := loadLogRun(t, ts, conversationID)
		skill := seedPortalSkill(t, ts, admin.ID, "checkout", "# Body", nil)
		setPortalSkillSettings(t, ts, admin.ID, skill.ID, true, true)
		addSkillsGrant(t, ts, admin.ID, conversation.ClusterID)
		status, body := doPinnedChat(t, ts, login, conversationID, "hi", "")
		if status != http.StatusOK {
			t.Fatalf("status = %d body = %s", status, body)
		}
		req := fakeProvider.requests[0]
		if !strings.Contains(req.System, "## Skills") || !strings.Contains(req.System, "- checkout: checkout description") {
			t.Fatalf("system prompt missing catalog:\n%s", req.System)
		}
		if !hasToolNamed(req.Tools, assistant.SkillToolName) {
			t.Fatal("load_skill not offered in tools")
		}
	})
	t.Run("no skills", func(t *testing.T) {
		ts, login, fakeProvider, _, conversationID := setupAssistantRun(t,
			[]provider.Response{textTurn("ok")}, nil)
		status, body := doPinnedChat(t, ts, login, conversationID, "hi", "")
		if status != http.StatusOK {
			t.Fatalf("status = %d body = %s", status, body)
		}
		req := fakeProvider.requests[0]
		if !strings.Contains(req.System, "Do not call the load_skill tool.") {
			t.Fatalf("system prompt missing no-skills guidance:\n%s", req.System)
		}
		if hasToolNamed(req.Tools, assistant.SkillToolName) {
			t.Fatal("load_skill offered with no skills")
		}
	})
}

func hasToolNamed(tools []provider.Tool, name string) bool {
	for _, tool := range tools {
		if tool.Name == name {
			return true
		}
	}
	return false
}

func TestRunLoadSkillToolAndEvent(t *testing.T) {
	input, _ := json.Marshal(map[string]any{"name": "checkout", "file": "references/runbook.md"})
	ts, login, fakeProvider, _, conversationID := setupAssistantRun(t,
		[]provider.Response{
			{StopReason: "tool_use", Content: []provider.Block{{
				Type: "tool_call", ToolCallID: "sk-1", ToolName: assistant.SkillToolName, Input: input,
			}}},
			textTurn("done"),
		}, nil)
	admin, conversation := loadLogRun(t, ts, conversationID)
	skill := seedPortalSkill(t, ts, admin.ID, "checkout", "# Checkout body", map[string]string{
		"references/runbook.md": "runbook content",
	})
	setPortalSkillSettings(t, ts, admin.ID, skill.ID, true, true)
	addSkillsGrant(t, ts, admin.ID, conversation.ClusterID)

	status, body := doPinnedChat(t, ts, login, conversationID, "hi", "")
	if status != http.StatusOK {
		t.Fatalf("status = %d, body = %s", status, body)
	}
	if !strings.Contains(body, `"type":"skill_loaded"`) || !strings.Contains(body, `"skill":"checkout"`) ||
		!strings.Contains(body, `"skill_file":"references/runbook.md"`) {
		t.Fatalf("stream missing skill_loaded event:\n%s", body)
	}
	if len(fakeProvider.requests) != 2 {
		t.Fatalf("provider calls = %d, want 2", len(fakeProvider.requests))
	}
	lastRequest := fakeProvider.requests[1]
	lastContent := lastRequest.Messages[len(lastRequest.Messages)-1].Content
	if len(lastContent) != 1 || lastContent[0].Type != "tool_result" || lastContent[0].Text != "runbook content" {
		t.Fatalf("tool result = %+v", lastContent)
	}
	messages, err := ts.db.ListMessages(context.Background(), mustUUID(t, conversationID))
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	joined := ""
	for _, message := range messages {
		joined += string(message.Content) + "\n"
	}
	if !strings.Contains(joined, assistant.SkillToolName) || !strings.Contains(joined, "runbook content") {
		t.Fatalf("stored messages missing skill call/result:\n%s", joined)
	}
}

func TestSkillToolForSkipsWithoutGrantOrSkills(t *testing.T) {
	ts, _, _, _, conversationID := setupAssistantRun(t, nil, nil)
	admin, conversation := loadLogRun(t, ts, conversationID)
	ctx := context.Background()

	tool, catalog, err := ts.server.skillToolFor(ctx, admin, conversation)
	if err != nil || tool != nil || len(catalog) != 0 {
		t.Fatalf("no grant: tool=%v catalog=%v err=%v", tool, catalog, err)
	}
	addSkillsGrant(t, ts, admin.ID, conversation.ClusterID)
	tool, catalog, err = ts.server.skillToolFor(ctx, admin, conversation)
	if err != nil || tool != nil || len(catalog) != 0 {
		t.Fatalf("no skills: tool=%v catalog=%v err=%v", tool, catalog, err)
	}
	skill := seedPortalSkill(t, ts, admin.ID, "checkout", "# Body", map[string]string{"notes.md": "n"})
	setPortalSkillSettings(t, ts, admin.ID, skill.ID, true, true)
	tool, catalog, err = ts.server.skillToolFor(ctx, admin, conversation)
	if err != nil || tool == nil || len(tool.Skills) != 1 || len(catalog) != 1 {
		t.Fatalf("with skills: tool=%+v catalog=%+v err=%v", tool, catalog, err)
	}
	if catalog[0].Name != "checkout" || tool.Skills[0].Body != "# Body" || len(tool.Skills[0].Files) != 1 {
		t.Fatalf("catalog = %+v docs = %+v", catalog, tool.Skills)
	}
}

func TestConversationMessagesReplaysSkillResults(t *testing.T) {
	ts, _, _, _, conversationID := setupAssistantRun(t, nil, nil)
	ctx := context.Background()
	convID := mustUUID(t, conversationID)
	appendPair := func(index int, isError bool) {
		callID := fmt.Sprintf("sk-%02d", index)
		input, _ := json.Marshal(map[string]any{"name": "checkout"})
		callContent, err := json.Marshal([]provider.Block{{
			Type: "tool_call", ToolCallID: callID, ToolName: assistant.SkillToolName, Input: input,
		}})
		if err != nil {
			t.Fatalf("marshal call: %v", err)
		}
		if _, err := ts.db.AppendMessage(ctx, store.NewMessage{
			ConversationID: convID, Role: "assistant", Content: callContent,
		}); err != nil {
			t.Fatalf("AppendMessage call: %v", err)
		}
		text := fmt.Sprintf("skill-content-%02d", index)
		if isError {
			text = "boom"
		}
		resultContent, err := json.Marshal([]provider.Block{{
			Type: "tool_result", ToolCallID: callID, Text: text, IsError: isError,
		}})
		if err != nil {
			t.Fatalf("marshal result: %v", err)
		}
		if _, err := ts.db.AppendMessage(ctx, store.NewMessage{
			ConversationID: convID, Role: "user", Content: resultContent,
		}); err != nil {
			t.Fatalf("AppendMessage result: %v", err)
		}
	}
	for i := 1; i <= 13; i++ {
		appendPair(i, false)
	}
	appendPair(14, true)

	messages, err := ts.server.conversationMessages(ctx, convID)
	if err != nil {
		t.Fatalf("conversationMessages: %v", err)
	}
	byCall := map[string]provider.Block{}
	for _, message := range messages {
		for _, block := range message.Content {
			if block.Type == "tool_result" {
				byCall[block.ToolCallID] = block
			}
		}
	}
	if byCall["sk-01"].Text != clearedSkillMarker {
		t.Fatalf("oldest skill result = %q, want cleared marker", byCall["sk-01"].Text)
	}
	for i := 2; i <= 13; i++ {
		callID := fmt.Sprintf("sk-%02d", i)
		want := fmt.Sprintf("skill-content-%02d", i)
		if byCall[callID].Text != want {
			t.Fatalf("recent skill result %s = %q, want %q", callID, byCall[callID].Text, want)
		}
	}
	if byCall["sk-14"].Text != "boom" {
		t.Fatalf("failed skill result = %q, want stored error text", byCall["sk-14"].Text)
	}
	for id, block := range byCall {
		if block.Text == assistant.WithheldMarker {
			t.Fatalf("skill result %s was treated as withheld command output", id)
		}
	}
}

func TestDebugCaptureIncludesSkills(t *testing.T) {
	t.Run("catalog and selected skill", func(t *testing.T) {
		ts, login, _, _, conversationID := setupAssistantRun(t,
			[]provider.Response{textTurn("ok")}, nil)
		admin, conversation := loadLogRun(t, ts, conversationID)
		skill := seedPortalSkill(t, ts, admin.ID, "checkout", "# Checkout body", nil)
		setPortalSkillSettings(t, ts, admin.ID, skill.ID, true, true)
		addSkillsGrant(t, ts, admin.ID, conversation.ClusterID)
		enableDebugMode(t, ts)

		status, body := doPinnedChat(t, ts, login, conversationID, "help", "checkout")
		if status != http.StatusOK {
			t.Fatalf("status = %d, body = %s", status, body)
		}
		runs := waitForCapturedRuns(t, ts, 1)
		calls := capturedCalls(t, ts, runs[0].ID)
		call := capturedCall(t, ts, calls[0].ID)
		var request captureRequest
		if err := json.Unmarshal(call.Request, &request); err != nil {
			t.Fatalf("decode captured request: %v", err)
		}
		if !strings.Contains(request.System, "- checkout: checkout description") ||
			!strings.Contains(request.System, "## Selected skill: checkout") ||
			!strings.Contains(request.System, "# Checkout body") {
			t.Fatalf("captured system missing skill content:\n%s", request.System)
		}
		found := false
		for _, tool := range request.Tools {
			if tool.Name == assistant.SkillToolName {
				found = true
			}
		}
		if !found {
			t.Fatalf("captured tools missing load_skill: %+v", request.Tools)
		}
	})
	t.Run("loaded file content", func(t *testing.T) {
		input, _ := json.Marshal(map[string]any{"name": "checkout", "file": "references/runbook.md"})
		ts, login, _, _, conversationID := setupAssistantRun(t, []provider.Response{
			{StopReason: "tool_use", Content: []provider.Block{{
				Type: "tool_call", ToolCallID: "sk-1", ToolName: assistant.SkillToolName, Input: input,
			}}},
			textTurn("done"),
		}, nil)
		admin, conversation := loadLogRun(t, ts, conversationID)
		skill := seedPortalSkill(t, ts, admin.ID, "checkout", "# Checkout body", map[string]string{
			"references/runbook.md": "runbook content",
		})
		setPortalSkillSettings(t, ts, admin.ID, skill.ID, true, true)
		addSkillsGrant(t, ts, admin.ID, conversation.ClusterID)
		enableDebugMode(t, ts)

		status, body := doPinnedChat(t, ts, login, conversationID, "help", "")
		if status != http.StatusOK {
			t.Fatalf("status = %d, body = %s", status, body)
		}
		runs := waitForCapturedRuns(t, ts, 1)
		calls := capturedCalls(t, ts, runs[0].ID)
		if len(calls) != 2 {
			t.Fatalf("captured calls = %d, want 2", len(calls))
		}
		second := capturedCall(t, ts, calls[1].ID)
		if !strings.Contains(string(second.Request), "runbook content") {
			t.Fatalf("captured second request missing loaded file content: %s", second.Request)
		}
	})
}
