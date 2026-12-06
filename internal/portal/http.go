package portal

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/xinnj/k8s-access/internal/store"
)

const (
	sessionCookieName = "k8s_access_session"
	csrfCookieName    = "k8s_access_csrf"
	csrfHeaderName    = "X-CSRF-Token"
	maxBodyBytes      = 1 << 20
)

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type userResponse struct {
	ID                 string `json:"id"`
	Email              string `json:"email"`
	DisplayName        string `json:"display_name"`
	Enabled            bool   `json:"enabled"`
	IsAdmin            bool   `json:"is_admin"`
	MustChangePassword bool   `json:"must_change_password"`
	SSOLinked          bool   `json:"sso_linked"`
}

type loginResponse struct {
	User      userResponse `json:"user"`
	CSRFToken string       `json:"csrf_token"`
}

type meResponse struct {
	User       userResponse `json:"user"`
	Groups     []string     `json:"groups"`
	AuthMethod string       `json:"auth_method"`
}

type usersResponse struct {
	Users []userResponse `json:"users"`
}

type userProfileResponse struct {
	User   userResponse `json:"user"`
	Groups []string     `json:"groups"`
}

type groupResponse struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	AIAccess bool   `json:"ai_access"`
}

type groupsResponse struct {
	Groups []groupResponse `json:"groups"`
}

func userToResponse(user *store.User) userResponse {
	return userToResponseWithAdmin(user, user.IsAdmin)
}

func userToResponseWithAdmin(user *store.User, isAdmin bool) userResponse {
	return userResponse{
		ID:                 user.ID.String(),
		Email:              user.Email,
		DisplayName:        user.DisplayName,
		Enabled:            user.Enabled,
		IsAdmin:            isAdmin,
		MustChangePassword: user.MustChangePassword,
		SSOLinked:          user.SSOLinked,
	}
}

func usersToResponse(users []store.User) []userResponse {
	result := make([]userResponse, 0, len(users))
	for i := range users {
		result = append(result, userToResponse(&users[i]))
	}
	return result
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func readJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
}

func parseUUID(w http.ResponseWriter, r *http.Request, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue(name))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid "+name)
		return uuid.Nil, false
	}
	return id, true
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
