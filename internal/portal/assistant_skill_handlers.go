package portal

import (
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/store"
)

type adminSkillOverrideResponse struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Included bool   `json:"included"`
}

type adminSkillFileResponse struct {
	Path    string `json:"path"`
	Size    int    `json:"size"`
	Content string `json:"content,omitempty"`
}

type adminSkillResponse struct {
	ID          string                       `json:"id"`
	Name        string                       `json:"name"`
	Description string                       `json:"description"`
	Enabled     bool                         `json:"enabled"`
	Global      bool                         `json:"global"`
	Overrides   []adminSkillOverrideResponse `json:"overrides"`
	Files       []adminSkillFileResponse     `json:"files"`
	TotalBytes  int                          `json:"total_bytes"`
	CreatedAt   time.Time                    `json:"created_at"`
	UpdatedAt   time.Time                    `json:"updated_at"`
}

type adminClusterSkillResponse struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
	Global      bool   `json:"global"`
	Effective   bool   `json:"effective"`
	Overridden  bool   `json:"overridden"`
}

func adminSkillToResponse(skill *store.Skill, withContent bool) adminSkillResponse {
	response := adminSkillResponse{
		ID:          skill.ID.String(),
		Name:        skill.Name,
		Description: skill.Description,
		Enabled:     skill.Enabled,
		Global:      skill.IsGlobal,
		Overrides:   make([]adminSkillOverrideResponse, 0, len(skill.Overrides)),
		Files:       make([]adminSkillFileResponse, 0, len(skill.Files)),
		CreatedAt:   skill.CreatedAt,
		UpdatedAt:   skill.UpdatedAt,
	}
	for _, override := range skill.Overrides {
		response.Overrides = append(response.Overrides, adminSkillOverrideResponse{
			ID: override.ClusterID.String(), Name: override.ClusterName, Included: override.Included,
		})
	}
	for _, file := range skill.Files {
		entry := adminSkillFileResponse{Path: file.Path, Size: file.Size}
		if withContent {
			entry.Content = file.Content
		}
		response.Files = append(response.Files, entry)
		response.TotalBytes += file.Size
	}
	return response
}

func skillAuditDetail(skill *store.Skill) map[string]any {
	total := 0
	for _, file := range skill.Files {
		total += file.Size
	}
	return map[string]any{
		"name": skill.Name, "enabled": skill.Enabled, "global": skill.IsGlobal,
		"files": len(skill.Files), "total_bytes": total,
	}
}

func skillFilesFromBundle(bundle *assistant.SkillBundle) []store.SkillFile {
	files := []store.SkillFile{
		{Path: "SKILL.md", Content: bundle.Body, Size: len(bundle.Body)},
	}
	for _, file := range bundle.Files {
		files = append(files, store.SkillFile{Path: file.Path, Content: file.Content, Size: file.Size})
	}
	return files
}

// parseSkillUpload reads either a multipart file (.md or .zip) or a pasted content field.
func parseSkillUpload(w http.ResponseWriter, r *http.Request) (*assistant.SkillBundle, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, assistant.MaxSkillUploadRequestBytes)
	if err := r.ParseMultipartForm(assistant.MaxSkillUploadRequestBytes); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusBadRequest, "upload is too large (max 2 MiB)")
			return nil, false
		}
		writeError(w, http.StatusBadRequest, "invalid multipart form")
		return nil, false
	}
	if r.MultipartForm != nil {
		defer func() { _ = r.MultipartForm.RemoveAll() }()
	}

	content := r.FormValue("content")
	file, header, fileErr := r.FormFile("file")
	hasFile := fileErr == nil
	if fileErr != nil && !errors.Is(fileErr, http.ErrMissingFile) {
		writeError(w, http.StatusBadRequest, "invalid file upload")
		return nil, false
	}
	if hasFile {
		defer file.Close()
	}
	hasContent := strings.TrimSpace(content) != ""
	if hasFile && hasContent {
		writeError(w, http.StatusBadRequest, "send either a file or pasted content, not both")
		return nil, false
	}
	if !hasFile && !hasContent {
		writeError(w, http.StatusBadRequest, "a file or pasted content is required")
		return nil, false
	}

	if hasContent {
		data := []byte(content)
		if len(data) > assistant.MaxSkillSingleFileBytes {
			writeError(w, http.StatusBadRequest, "skill Markdown is too large (max 64 KiB)")
			return nil, false
		}
		bundle, err := assistant.ParseSkillMarkdown(data)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return nil, false
		}
		return bundle, true
	}

	ext := strings.ToLower(filepath.Ext(header.Filename))
	var limit int
	switch ext {
	case ".zip":
		limit = assistant.MaxSkillZipBytes
	case ".md":
		limit = assistant.MaxSkillSingleFileBytes
	default:
		writeError(w, http.StatusBadRequest, "file must be a .zip or .md")
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "could not read the uploaded file")
		return nil, false
	}
	if len(data) > limit {
		if ext == ".zip" {
			writeError(w, http.StatusBadRequest, "zip is too large (max 1 MiB)")
		} else {
			writeError(w, http.StatusBadRequest, "skill Markdown is too large (max 64 KiB)")
		}
		return nil, false
	}
	var bundle *assistant.SkillBundle
	if ext == ".zip" {
		bundle, err = assistant.ParseSkillZip(data)
	} else {
		bundle, err = assistant.ParseSkillMarkdown(data)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, false
	}
	return bundle, true
}

func (s *Server) handleListSkills(w http.ResponseWriter, r *http.Request) {
	skills, err := s.db.ListSkills(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load skills")
		return
	}
	list := make([]adminSkillResponse, 0, len(skills))
	for i := range skills {
		list = append(list, adminSkillToResponse(&skills[i], false))
	}
	writeJSON(w, http.StatusOK, map[string]any{"skills": list})
}

func (s *Server) handleGetSkill(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	skill, err := s.db.GetSkill(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "skill not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load the skill")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"skill": adminSkillToResponse(skill, true)})
}

func (s *Server) handleCreateSkill(w http.ResponseWriter, r *http.Request) {
	bundle, ok := parseSkillUpload(w, r)
	if !ok {
		return
	}
	user := userFrom(r.Context())
	created, err := s.db.CreateSkill(r.Context(), store.CreateSkillParams{
		Name: bundle.Name, Description: bundle.Description,
		Files: skillFilesFromBundle(bundle), CreatedBy: user.ID,
	})
	if err != nil {
		if errors.Is(err, store.ErrSkillNameExists) {
			writeError(w, http.StatusConflict, "skill name already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not save the skill")
		return
	}
	s.audit(r.Context(), "assistant.skill.create", "assistant_skill", created.ID.String(), skillAuditDetail(created))
	writeJSON(w, http.StatusCreated, map[string]any{"skill": adminSkillToResponse(created, false)})
}

func (s *Server) handleReplaceSkill(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	bundle, ok := parseSkillUpload(w, r)
	if !ok {
		return
	}
	user := userFrom(r.Context())
	replaced, err := s.db.ReplaceSkill(r.Context(), id, store.ReplaceSkillParams{
		Name: bundle.Name, Description: bundle.Description,
		Files: skillFilesFromBundle(bundle), UpdatedBy: user.ID,
	})
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, "skill not found")
		case errors.Is(err, store.ErrSkillNameExists):
			writeError(w, http.StatusConflict, "skill name already exists")
		default:
			writeError(w, http.StatusInternalServerError, "could not save the skill")
		}
		return
	}
	s.audit(r.Context(), "assistant.skill.replace", "assistant_skill", replaced.ID.String(), skillAuditDetail(replaced))
	writeJSON(w, http.StatusOK, map[string]any{"skill": adminSkillToResponse(replaced, false)})
}

func (s *Server) handlePutSkillSettings(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	var request struct {
		Enabled *bool `json:"enabled"`
		Global  *bool `json:"global"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	if request.Enabled == nil || request.Global == nil {
		writeError(w, http.StatusBadRequest, "enabled and global are required")
		return
	}
	user := userFrom(r.Context())
	updated, err := s.db.UpdateSkillSettings(r.Context(), id, *request.Enabled, *request.Global, user.ID)
	if err != nil {
		var limitErr *store.SkillLimitError
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, "skill not found")
		case errors.As(err, &limitErr):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, "could not save the skill")
		}
		return
	}
	s.audit(r.Context(), "assistant.skill.settings", "assistant_skill", updated.ID.String(), skillAuditDetail(updated))
	writeJSON(w, http.StatusOK, map[string]any{"skill": adminSkillToResponse(updated, false)})
}

func (s *Server) handleDeleteSkill(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	skill, err := s.db.GetSkill(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "skill not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load the skill")
		return
	}
	if err := s.db.DeleteSkill(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "skill not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not delete the skill")
		return
	}
	s.audit(r.Context(), "assistant.skill.delete", "assistant_skill", id.String(), skillAuditDetail(skill))
	w.WriteHeader(http.StatusNoContent)
}

func clusterSkillStatesToResponse(states []store.ClusterSkillState) []adminClusterSkillResponse {
	list := make([]adminClusterSkillResponse, 0, len(states))
	for _, state := range states {
		list = append(list, adminClusterSkillResponse{
			ID: state.ID.String(), Name: state.Name, Description: state.Description,
			Enabled: state.Enabled, Global: state.IsGlobal,
			Effective: state.Effective, Overridden: state.Overridden,
		})
	}
	return list
}

func (s *Server) handleGetClusterSkills(w http.ResponseWriter, r *http.Request) {
	clusterID, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	if _, err := s.db.GetCluster(r.Context(), clusterID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cluster not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load the cluster")
		return
	}
	states, err := s.db.ListClusterSkills(r.Context(), clusterID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load cluster skills")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"skills": clusterSkillStatesToResponse(states)})
}

func (s *Server) handlePutClusterSkills(w http.ResponseWriter, r *http.Request) {
	clusterID, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	if _, err := s.db.GetCluster(r.Context(), clusterID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cluster not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load the cluster")
		return
	}
	var request struct {
		Skills []struct {
			SkillID string `json:"skill_id"`
			Enabled bool   `json:"enabled"`
		} `json:"skills"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	choices := make(map[uuid.UUID]bool, len(request.Skills))
	auditChoices := make([]map[string]any, 0, len(request.Skills))
	for _, entry := range request.Skills {
		skillID, err := uuid.Parse(strings.TrimSpace(entry.SkillID))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid skill_id")
			return
		}
		if _, duplicate := choices[skillID]; duplicate {
			writeError(w, http.StatusBadRequest, "duplicate skill_id")
			return
		}
		choices[skillID] = entry.Enabled
		auditChoices = append(auditChoices, map[string]any{
			"skill_id": skillID.String(), "enabled": entry.Enabled,
		})
	}
	if err := s.db.SetClusterSkills(r.Context(), clusterID, choices); err != nil {
		var limitErr *store.SkillLimitError
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusBadRequest, "unknown skill id")
		case errors.As(err, &limitErr):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, "could not save cluster skills")
		}
		return
	}
	states, err := s.db.ListClusterSkills(r.Context(), clusterID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load cluster skills")
		return
	}
	overrideCount := 0
	for _, state := range states {
		if state.Overridden {
			overrideCount++
		}
	}
	s.audit(r.Context(), "assistant.cluster.skills.update", "cluster", clusterID.String(), map[string]any{
		"choices": auditChoices, "override_count": overrideCount,
	})
	writeJSON(w, http.StatusOK, map[string]any{"skills": clusterSkillStatesToResponse(states)})
}

// handleUserClusterSkills lists the effective skills for the console picker.
func (s *Server) handleUserClusterSkills(w http.ResponseWriter, r *http.Request) {
	clusterID, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	user := userFrom(r.Context())
	allowed, err := s.capabilityAccessFor(r.Context(), user, clusterID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load skills")
		return
	}
	if !allowed {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "skills": []any{}})
		return
	}
	skills, err := s.db.ListEffectiveSkills(r.Context(), clusterID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load skills")
		return
	}
	list := make([]map[string]string, 0, len(skills))
	for _, skill := range skills {
		list = append(list, map[string]string{"name": skill.Name, "description": skill.Description})
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "skills": list})
}
