package portal

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
)

func skillMarkdown(name, description, body string) string {
	return "---\nname: " + name + "\ndescription: " + description + "\n---\n" + body
}

func doMultipart(t *testing.T, ts *testServer, method, path, csrf string, form map[string]string, fileField, fileName string, data []byte) *http.Response {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	for key, value := range form {
		if err := writer.WriteField(key, value); err != nil {
			t.Fatalf("write field %s: %v", key, err)
		}
	}
	if fileField != "" {
		part, err := writer.CreateFormFile(fileField, fileName)
		if err != nil {
			t.Fatalf("create file part: %v", err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatalf("write file part: %v", err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	req, err := http.NewRequest(method, ts.baseURL+path, &buf)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	if csrf != "" {
		req.Header.Set(csrfHeaderName, csrf)
	}
	resp, err := ts.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

func doMultipartSkillZip(t *testing.T, ts *testServer, csrf, name string, entries []zipTestEntry) *http.Response {
	t.Helper()
	zipBytes := makeTestSkillZip(t, entries)
	return doMultipart(t, ts, http.MethodPost, "/api/v1/admin/skills", csrf, nil, "file", name, zipBytes)
}

func seedAdminSkill(t *testing.T, ts *testServer, userID uuid.UUID, name string) *store.Skill {
	t.Helper()
	body := "# " + name
	skill, err := ts.db.CreateSkill(context.Background(), store.CreateSkillParams{
		Name: name, Description: name + " description",
		Files:     []store.SkillFile{{Path: "SKILL.md", Content: body, Size: len(body)}},
		CreatedBy: userID,
	})
	if err != nil {
		t.Fatalf("CreateSkill(%s): %v", name, err)
	}
	return skill
}

func TestAdminSkillCRUD(t *testing.T) {
	ts := newTestServer(t, nil)
	login := loginAdmin(t, ts)
	ctx := context.Background()

	create := doMultipart(t, ts, http.MethodPost, "/api/v1/admin/skills", login.CSRFToken,
		map[string]string{"content": skillMarkdown("checkout", "Checkout troubleshooting", "# Steps\n1. Check pods")},
		"", "", nil)
	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d, body = %s", create.StatusCode, readBody(t, create))
	}
	var created struct {
		Skill adminSkillResponse `json:"skill"`
	}
	decodeJSON(t, create, &created)
	skill := created.Skill
	if skill.Name != "checkout" || skill.Description != "Checkout troubleshooting" {
		t.Fatalf("created skill = %+v", skill)
	}
	if !skill.Enabled || skill.Global {
		t.Fatalf("defaults = enabled %v global %v, want true/false", skill.Enabled, skill.Global)
	}
	if len(skill.Files) != 1 || skill.Files[0].Path != "SKILL.md" || skill.Files[0].Content != "" {
		t.Fatalf("create response files = %+v", skill.Files)
	}
	if skill.Files[0].Size != len("# Steps\n1. Check pods") {
		t.Fatalf("file size = %d", skill.Files[0].Size)
	}

	list := ts.doJSON(t, http.MethodGet, "/api/v1/admin/skills", nil, "")
	if list.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d", list.StatusCode)
	}
	var listed struct {
		Skills []adminSkillResponse `json:"skills"`
	}
	decodeJSON(t, list, &listed)
	if len(listed.Skills) != 1 || listed.Skills[0].ID != skill.ID || listed.Skills[0].Files[0].Content != "" {
		t.Fatalf("list = %+v", listed.Skills)
	}

	detail := ts.doJSON(t, http.MethodGet, "/api/v1/admin/skills/"+skill.ID, nil, "")
	if detail.StatusCode != http.StatusOK {
		t.Fatalf("detail status = %d", detail.StatusCode)
	}
	var detailed struct {
		Skill adminSkillResponse `json:"skill"`
	}
	decodeJSON(t, detail, &detailed)
	if len(detailed.Skill.Files) != 1 || detailed.Skill.Files[0].Content != "# Steps\n1. Check pods" {
		t.Fatalf("detail files = %+v", detailed.Skill.Files)
	}

	replace := doMultipart(t, ts, http.MethodPut, "/api/v1/admin/skills/"+skill.ID, login.CSRFToken,
		map[string]string{"content": skillMarkdown("checkout", "Updated description", "# New body")},
		"", "", nil)
	if replace.StatusCode != http.StatusOK {
		t.Fatalf("replace status = %d, body = %s", replace.StatusCode, readBody(t, replace))
	}
	var replaced struct {
		Skill adminSkillResponse `json:"skill"`
	}
	decodeJSON(t, replace, &replaced)
	if replaced.Skill.Description != "Updated description" || replaced.Skill.Files[0].Size != len("# New body") {
		t.Fatalf("replaced skill = %+v", replaced.Skill)
	}

	settings := ts.doJSON(t, http.MethodPut, "/api/v1/admin/skills/"+skill.ID+"/settings", map[string]any{
		"enabled": true, "global": true,
	}, login.CSRFToken)
	if settings.StatusCode != http.StatusOK {
		t.Fatalf("settings status = %d, body = %s", settings.StatusCode, readBody(t, settings))
	}
	var updated struct {
		Skill adminSkillResponse `json:"skill"`
	}
	decodeJSON(t, settings, &updated)
	if !updated.Skill.Global {
		t.Fatal("settings did not enable global")
	}

	del := ts.doJSON(t, http.MethodDelete, "/api/v1/admin/skills/"+skill.ID, nil, login.CSRFToken)
	if del.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status = %d", del.StatusCode)
	}
	_ = del.Body.Close()
	missing := ts.doJSON(t, http.MethodGet, "/api/v1/admin/skills/"+skill.ID, nil, "")
	if missing.StatusCode != http.StatusNotFound {
		t.Fatalf("get deleted status = %d, want 404", missing.StatusCode)
	}
	_ = missing.Body.Close()

	events, err := ts.db.ListAudit(ctx, 50)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	actions := map[string]bool{}
	for _, event := range events {
		if strings.HasPrefix(event.Action, "assistant.skill.") {
			actions[event.Action] = true
			if strings.Contains(string(event.Detail), "# Steps") || strings.Contains(string(event.Detail), "# New body") {
				t.Fatalf("audit detail leaked skill content: %s", event.Detail)
			}
		}
	}
	for _, want := range []string{"assistant.skill.create", "assistant.skill.replace", "assistant.skill.settings", "assistant.skill.delete"} {
		if !actions[want] {
			t.Fatalf("missing audit action %s in %v", want, actions)
		}
	}
}

type zipTestEntry struct {
	name    string
	content []byte
}

func makeTestSkillZip(t *testing.T, entries []zipTestEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	for _, entry := range entries {
		part, err := writer.Create(entry.name)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", entry.name, err)
		}
		if _, err := part.Write(entry.content); err != nil {
			t.Fatalf("write zip entry %s: %v", entry.name, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func TestAdminSkillUploadZipAndValidation(t *testing.T) {
	ts := newTestServer(t, nil)
	login := loginAdmin(t, ts)

	zipResp := doMultipartSkillZip(t, ts, login.CSRFToken, "bundle.zip", []zipTestEntry{
		{name: "SKILL.md", content: []byte(skillMarkdown("checkout", "Checkout troubleshooting", "# Body"))},
		{name: "references/a.md", content: []byte("reference")},
	})
	if zipResp.StatusCode != http.StatusCreated {
		t.Fatalf("zip create status = %d, body = %s", zipResp.StatusCode, readBody(t, zipResp))
	}
	var zipCreated struct {
		Skill adminSkillResponse `json:"skill"`
	}
	decodeJSON(t, zipResp, &zipCreated)
	if len(zipCreated.Skill.Files) != 2 || zipCreated.Skill.Files[1].Path != "references/a.md" {
		t.Fatalf("zip files = %+v", zipCreated.Skill.Files)
	}

	mdResp := doMultipart(t, ts, http.MethodPost, "/api/v1/admin/skills", login.CSRFToken, nil,
		"file", "note.md", []byte(skillMarkdown("note-skill", "A note", "# Note")))
	if mdResp.StatusCode != http.StatusCreated {
		t.Fatalf("md create status = %d, body = %s", mdResp.StatusCode, readBody(t, mdResp))
	}
	_ = mdResp.Body.Close()

	badZip := doMultipartSkillZip(t, ts, login.CSRFToken, "bad.zip", []zipTestEntry{
		{name: "SKILL.md", content: []byte(skillMarkdown("bundle-script", "Bad", "# Body"))},
		{name: "tools/run.sh", content: []byte("echo hi")},
	})
	if badZip.StatusCode != http.StatusBadRequest {
		t.Fatalf("script zip status = %d, want 400", badZip.StatusCode)
	}
	if body := readBody(t, badZip); !strings.Contains(body, "unsupported file type") {
		t.Fatalf("script zip body = %s", body)
	}

	both := doMultipart(t, ts, http.MethodPost, "/api/v1/admin/skills", login.CSRFToken,
		map[string]string{"content": skillMarkdown("both", "Both", "# Body")},
		"file", "x.md", []byte(skillMarkdown("both-file", "Both", "# Body")))
	if both.StatusCode != http.StatusBadRequest {
		t.Fatalf("both status = %d, want 400", both.StatusCode)
	}
	_ = both.Body.Close()
	neither := doMultipart(t, ts, http.MethodPost, "/api/v1/admin/skills", login.CSRFToken, nil, "", "", nil)
	if neither.StatusCode != http.StatusBadRequest {
		t.Fatalf("neither status = %d, want 400", neither.StatusCode)
	}
	_ = neither.Body.Close()
	tooBig := doMultipart(t, ts, http.MethodPost, "/api/v1/admin/skills", login.CSRFToken,
		map[string]string{"content": skillMarkdown("big", "Big", strings.Repeat("a", 64*1024+10))},
		"", "", nil)
	if tooBig.StatusCode != http.StatusBadRequest {
		t.Fatalf("too big content status = %d, want 400", tooBig.StatusCode)
	}
	_ = tooBig.Body.Close()

	dupe := doMultipart(t, ts, http.MethodPost, "/api/v1/admin/skills", login.CSRFToken,
		map[string]string{"content": skillMarkdown("checkout", "Dupe", "# Body")}, "", "", nil)
	if dupe.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate name status = %d, want 409; body = %s", dupe.StatusCode, readBody(t, dupe))
	}
	_ = dupe.Body.Close()

	unknown := uuid.NewString()
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/admin/skills/" + unknown},
		{http.MethodDelete, "/api/v1/admin/skills/" + unknown},
	} {
		resp := ts.doJSON(t, tc.method, tc.path, nil, login.CSRFToken)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s %s status = %d, want 404", tc.method, tc.path, resp.StatusCode)
		}
		_ = resp.Body.Close()
	}
	unknownSettings := ts.doJSON(t, http.MethodPut, "/api/v1/admin/skills/"+unknown+"/settings",
		map[string]any{"enabled": true, "global": true}, login.CSRFToken)
	if unknownSettings.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown settings status = %d, want 404", unknownSettings.StatusCode)
	}
	_ = unknownSettings.Body.Close()
}

func TestAdminSkillRequiresAdmin(t *testing.T) {
	ts := newTestServer(t, nil)
	hash, err := ts.server.hasher.Hash("member-password-123")
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	if _, err := ts.db.CreateUser(context.Background(), store.CreateUserParams{
		Email: "skills-member@example.com", PasswordHash: &hash,
	}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	resp, member := ts.login(t, "skills-member@example.com", "member-password-123")
	_ = resp.Body.Close()

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/admin/skills"},
		{http.MethodPost, "/api/v1/admin/skills"},
		{http.MethodGet, "/api/v1/admin/clusters/" + uuid.NewString() + "/skills"},
		{http.MethodPut, "/api/v1/admin/clusters/" + uuid.NewString() + "/skills"},
	} {
		var request *http.Response
		if tc.method == http.MethodPost {
			request = doMultipart(t, ts, tc.method, tc.path, member.CSRFToken,
				map[string]string{"content": skillMarkdown("member-skill", "Member", "# Body")}, "", "", nil)
		} else {
			request = ts.doJSON(t, tc.method, tc.path, map[string]any{}, member.CSRFToken)
		}
		if request.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s status = %d, want 403", tc.method, tc.path, request.StatusCode)
		}
		_ = request.Body.Close()
	}
}

func TestAdminSkillSettingsCap(t *testing.T) {
	ts := newTestServer(t, nil)
	login := loginAdmin(t, ts)
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if _, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "cap-http", AccessMode: store.AccessModeDirect,
	}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	for i := 0; i < 20; i++ {
		skill := seedAdminSkill(t, ts, admin.ID, "cap-http-"+string(rune('a'+i)))
		if _, err := ts.db.UpdateSkillSettings(ctx, skill.ID, true, true, admin.ID); err != nil {
			t.Fatalf("make global %d: %v", i, err)
		}
	}
	extra := seedAdminSkill(t, ts, admin.ID, "cap-http-extra")
	resp := ts.doJSON(t, http.MethodPut, "/api/v1/admin/skills/"+extra.ID.String()+"/settings",
		map[string]any{"enabled": true, "global": true}, login.CSRFToken)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("cap status = %d, want 400", resp.StatusCode)
	}
	body := readBody(t, resp)
	if !strings.Contains(body, "cap-http") || !strings.Contains(body, "maximum is 20") {
		t.Fatalf("cap error = %s", body)
	}
}

func TestAdminClusterSkills(t *testing.T) {
	ts := newTestServer(t, nil)
	login := loginAdmin(t, ts)
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	prod, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "skills-http-prod", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	alpha := seedAdminSkill(t, ts, admin.ID, "alpha")
	if _, err := ts.db.UpdateSkillSettings(ctx, alpha.ID, true, true, admin.ID); err != nil {
		t.Fatalf("alpha global: %v", err)
	}
	beta := seedAdminSkill(t, ts, admin.ID, "beta")
	gamma := seedAdminSkill(t, ts, admin.ID, "gamma")
	delta := seedAdminSkill(t, ts, admin.ID, "delta")
	if _, err := ts.db.UpdateSkillSettings(ctx, delta.ID, false, true, admin.ID); err != nil {
		t.Fatalf("delta disabled global: %v", err)
	}

	get := ts.doJSON(t, http.MethodGet, "/api/v1/admin/clusters/"+prod.ID.String()+"/skills", nil, "")
	if get.StatusCode != http.StatusOK {
		t.Fatalf("GET status = %d, body = %s", get.StatusCode, readBody(t, get))
	}
	var initial struct {
		Skills []adminClusterSkillResponse `json:"skills"`
	}
	decodeJSON(t, get, &initial)
	byName := map[string]adminClusterSkillResponse{}
	for _, state := range initial.Skills {
		byName[state.Name] = state
	}
	if !byName["alpha"].Effective || byName["alpha"].Overridden {
		t.Fatalf("alpha state = %+v", byName["alpha"])
	}
	if byName["beta"].Effective || byName["beta"].Overridden {
		t.Fatalf("beta state = %+v", byName["beta"])
	}
	if byName["delta"].Effective {
		t.Fatalf("disabled delta effective: %+v", byName["delta"])
	}

	choices := []map[string]any{
		{"skill_id": alpha.ID.String(), "enabled": false},
		{"skill_id": beta.ID.String(), "enabled": true},
		{"skill_id": gamma.ID.String(), "enabled": false},
		{"skill_id": delta.ID.String(), "enabled": true},
	}
	put := ts.doJSON(t, http.MethodPut, "/api/v1/admin/clusters/"+prod.ID.String()+"/skills",
		map[string]any{"skills": choices}, login.CSRFToken)
	if put.StatusCode != http.StatusOK {
		t.Fatalf("PUT status = %d, body = %s", put.StatusCode, readBody(t, put))
	}
	var updated struct {
		Skills []adminClusterSkillResponse `json:"skills"`
	}
	decodeJSON(t, put, &updated)
	byName = map[string]adminClusterSkillResponse{}
	for _, state := range updated.Skills {
		byName[state.Name] = state
	}
	if byName["alpha"].Effective || !byName["alpha"].Overridden {
		t.Fatalf("alpha after override = %+v", byName["alpha"])
	}
	if !byName["beta"].Effective || !byName["beta"].Overridden {
		t.Fatalf("beta after pick = %+v", byName["beta"])
	}
	if byName["gamma"].Effective || byName["gamma"].Overridden {
		t.Fatalf("gamma after default = %+v", byName["gamma"])
	}
	if byName["delta"].Effective || byName["delta"].Overridden {
		t.Fatalf("disabled delta after choice = %+v", byName["delta"])
	}

	// Sending the defaults clears the override rows.
	cleared := ts.doJSON(t, http.MethodPut, "/api/v1/admin/clusters/"+prod.ID.String()+"/skills",
		map[string]any{"skills": []map[string]any{
			{"skill_id": alpha.ID.String(), "enabled": true},
			{"skill_id": beta.ID.String(), "enabled": false},
		}}, login.CSRFToken)
	if cleared.StatusCode != http.StatusOK {
		t.Fatalf("clear status = %d, body = %s", cleared.StatusCode, readBody(t, cleared))
	}
	var clearedResp struct {
		Skills []adminClusterSkillResponse `json:"skills"`
	}
	decodeJSON(t, cleared, &clearedResp)
	for _, state := range clearedResp.Skills {
		if state.Overridden {
			t.Fatalf("%s still overridden after defaults: %+v", state.Name, state)
		}
	}

	unknownSkill := ts.doJSON(t, http.MethodPut, "/api/v1/admin/clusters/"+prod.ID.String()+"/skills",
		map[string]any{"skills": []map[string]any{{"skill_id": uuid.NewString(), "enabled": true}}}, login.CSRFToken)
	if unknownSkill.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown skill status = %d, want 400", unknownSkill.StatusCode)
	}
	_ = unknownSkill.Body.Close()
	unknownCluster := ts.doJSON(t, http.MethodGet, "/api/v1/admin/clusters/"+uuid.NewString()+"/skills", nil, "")
	if unknownCluster.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown cluster status = %d, want 404", unknownCluster.StatusCode)
	}
	_ = unknownCluster.Body.Close()

	events, err := ts.db.ListAudit(ctx, 50)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	var audited bool
	for _, event := range events {
		if event.Action == "assistant.cluster.skills.update" {
			audited = true
			var detail map[string]any
			if err := json.Unmarshal(event.Detail, &detail); err == nil {
				if _, ok := detail["override_count"]; !ok {
					t.Fatalf("audit detail missing override_count: %s", event.Detail)
				}
			}
		}
	}
	if !audited {
		t.Fatal("missing assistant.cluster.skills.update audit event")
	}
}
