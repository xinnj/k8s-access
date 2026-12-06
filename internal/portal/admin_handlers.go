package portal

import (
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
)

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.db.ListUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list users")
		return
	}
	writeJSON(w, http.StatusOK, usersResponse{Users: usersToResponse(users)})
}

func (s *Server) handleUserProfile(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	user, err := s.db.GetUserByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load user")
		return
	}
	groups, err := s.db.ListUserGroups(r.Context(), user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load user groups")
		return
	}
	writeJSON(w, http.StatusOK, userProfileResponse{User: userToResponse(user), Groups: groups})
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Email       string `json:"email"`
		DisplayName string `json:"display_name"`
		Password    string `json:"password"`
		IsAdmin     bool   `json:"is_admin"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	if strings.TrimSpace(request.Email) == "" {
		writeError(w, http.StatusBadRequest, "email is required")
		return
	}

	// With OIDC enabled a password is optional: the account can be pre-created for
	// group grants and is linked to the SSO identity on first login. The nil hash makes
	// local password login impossible.
	var passwordHash *string
	mustChangePassword := false
	if request.Password != "" {
		hash, err := s.hasher.Hash(request.Password)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		passwordHash = &hash
		mustChangePassword = true
	} else if !s.cfg.OIDCEnabled {
		writeError(w, http.StatusBadRequest, "password is required")
		return
	}
	user, err := s.db.CreateUser(r.Context(), store.CreateUserParams{
		Email:              request.Email,
		DisplayName:        request.DisplayName,
		PasswordHash:       passwordHash,
		IsAdmin:            request.IsAdmin,
		MustChangePassword: mustChangePassword,
	})
	if err != nil {
		if isUniqueViolation(err) {
			writeError(w, http.StatusConflict, "a user with that email already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not create user")
		return
	}
	s.audit(r.Context(), "user.create", "user", user.ID.String(), map[string]any{
		"email": user.Email, "is_admin": user.IsAdmin,
	})
	writeJSON(w, http.StatusCreated, userToResponse(user))
}

func (s *Server) handlePatchUser(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}

	target, err := s.db.GetUserByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load user")
		return
	}

	var request struct {
		DisplayName *string `json:"display_name"`
		Enabled     *bool   `json:"enabled"`
		IsAdmin     *bool   `json:"is_admin"`
	}
	if !readJSON(w, r, &request) {
		return
	}

	current := userFrom(r.Context())
	if target.ID == current.ID {
		if request.Enabled != nil && !*request.Enabled {
			writeError(w, http.StatusBadRequest, "cannot disable your own account")
			return
		}
		if request.IsAdmin != nil && !*request.IsAdmin {
			writeError(w, http.StatusBadRequest, "cannot remove your own admin flag")
			return
		}
	}

	if request.DisplayName != nil {
		if err := s.db.UpdateUserProfile(r.Context(), target.ID, *request.DisplayName, target.IDPName); err != nil {
			writeError(w, http.StatusInternalServerError, "could not update user")
			return
		}
	}
	if request.Enabled != nil {
		if err := s.db.SetUserEnabled(r.Context(), target.ID, *request.Enabled); err != nil {
			writeError(w, http.StatusInternalServerError, "could not update user")
			return
		}
		if !*request.Enabled {
			_ = s.db.DeleteSessionsForUser(r.Context(), target.ID)
		}
	}
	if request.IsAdmin != nil {
		if err := s.db.SetUserAdmin(r.Context(), target.ID, *request.IsAdmin); err != nil {
			writeError(w, http.StatusInternalServerError, "could not update user")
			return
		}
	}

	updated, err := s.db.GetUserByID(r.Context(), target.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load user")
		return
	}
	s.audit(r.Context(), "user.update", "user", updated.ID.String(), map[string]any{
		"enabled": updated.Enabled, "is_admin": updated.IsAdmin,
	})
	writeJSON(w, http.StatusOK, userToResponse(updated))
}

func (s *Server) handleResetUserPassword(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}

	var request struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	hash, err := s.hasher.Hash(request.Password)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.db.SetUserPasswordHash(r.Context(), id, &hash, true); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not reset password")
		return
	}
	if err := s.db.DeleteSessionsForUser(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, "could not clear sessions")
		return
	}
	s.audit(r.Context(), "user.password_reset", "user", id.String(), nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := s.db.ListGroups(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list groups")
		return
	}
	result := make([]groupResponse, 0, len(groups))
	for _, group := range groups {
		result = append(result, groupResponse{ID: group.ID.String(), Name: group.Name, AIAccess: group.AIAccess})
	}
	writeJSON(w, http.StatusOK, groupsResponse{Groups: result})
}

func (s *Server) handleCreateGroup(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	group, err := s.db.CreateGroup(r.Context(), request.Name)
	if err != nil {
		if isUniqueViolation(err) {
			writeError(w, http.StatusConflict, "a group with that name already exists")
			return
		}
		writeError(w, http.StatusBadRequest, "could not create group")
		return
	}
	s.audit(r.Context(), "group.create", "group", group.ID.String(), map[string]any{"name": group.Name})
	writeJSON(w, http.StatusCreated, groupResponse{ID: group.ID.String(), Name: group.Name, AIAccess: group.AIAccess})
}

// handleUpdateGroup changes the group's AI permission. It is the only mutable field today;
// a PATCH without it is rejected rather than treated as a no-op.
func (s *Server) handleUpdateGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	var request struct {
		AIAccess *bool `json:"ai_access"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	if request.AIAccess == nil {
		writeError(w, http.StatusBadRequest, "ai_access is required")
		return
	}
	group, err := s.db.SetGroupAIAccess(r.Context(), id, *request.AIAccess)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "group not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not update group")
		return
	}
	s.audit(r.Context(), "group.ai_access", "group", group.ID.String(),
		map[string]any{"name": group.Name, "ai_access": *request.AIAccess})
	writeJSON(w, http.StatusOK, groupResponse{
		ID: group.ID.String(), Name: group.Name, AIAccess: group.AIAccess,
	})
}

func (s *Server) handleDeleteGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	if err := s.db.DeleteGroup(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "group not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not delete group")
		return
	}
	s.audit(r.Context(), "group.delete", "group", id.String(), nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListGroupMembers(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	members, err := s.db.ListGroupMembers(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list group members")
		return
	}
	writeJSON(w, http.StatusOK, usersResponse{Users: usersToResponse(members)})
}

func (s *Server) handleAddGroupMember(w http.ResponseWriter, r *http.Request) {
	groupID, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	var request struct {
		UserID string `json:"user_id"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	userID, err := uuid.Parse(request.UserID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user_id")
		return
	}
	if err := s.db.AddGroupMember(r.Context(), groupID, userID); err != nil {
		writeError(w, http.StatusBadRequest, "could not add group member")
		return
	}
	s.audit(r.Context(), "group.member_add", "group", groupID.String(), map[string]any{"user_id": userID.String()})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRemoveGroupMember(w http.ResponseWriter, r *http.Request) {
	groupID, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	userID, ok := parseUUID(w, r, "userID")
	if !ok {
		return
	}
	if err := s.db.RemoveGroupMember(r.Context(), groupID, userID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "membership not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not remove group member")
		return
	}
	s.audit(r.Context(), "group.member_remove", "group", groupID.String(), map[string]any{"user_id": userID.String()})
	w.WriteHeader(http.StatusNoContent)
}
