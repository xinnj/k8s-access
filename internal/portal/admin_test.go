package portal

import (
	"context"
	"net/http"
	"testing"

	"github.com/xinnj/k8s-access/internal/store"
)

func loginAdmin(t *testing.T, ts *testServer) loginResponse {
	t.Helper()
	ts.clearMustChange(t, ts.cfg.DefaultAdminEmail)
	resp, login := ts.login(t, ts.cfg.DefaultAdminEmail, ts.cfg.DefaultAdminPassword)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin login status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
	return login
}

func TestAdminUserCRUD(t *testing.T) {
	ts := newTestServer(t, nil)
	login := loginAdmin(t, ts)

	create := ts.doJSON(t, http.MethodPost, "/api/v1/admin/users", map[string]any{
		"email":        "New.User@Example.com",
		"display_name": "New User",
		"password":     "temporary-password-123",
	}, login.CSRFToken)
	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create user status = %d", create.StatusCode)
	}
	var created userResponse
	decodeJSON(t, create, &created)
	if created.Email != "new.user@example.com" || !created.MustChangePassword {
		t.Fatalf("created user = %+v", created)
	}

	list := ts.doJSON(t, http.MethodGet, "/api/v1/admin/users", nil, "")
	if list.StatusCode != http.StatusOK {
		t.Fatalf("list users status = %d", list.StatusCode)
	}
	var users usersResponse
	decodeJSON(t, list, &users)
	if len(users.Users) != 2 {
		t.Fatalf("list users returned %d users, want 2", len(users.Users))
	}

	// A new admin-created account cannot log in as an admin yet, but it can log in.
	userResp, loginNew := ts.login(t, "new.user@example.com", "temporary-password-123")
	if userResp.StatusCode != http.StatusOK {
		t.Fatalf("new user login status = %d", userResp.StatusCode)
	}
	_ = userResp.Body.Close()
	if !loginNew.User.MustChangePassword {
		t.Fatal("new user does not require a password change")
	}

	// The new user's login replaced the client cookies; sign back in as the admin.
	login = loginAdmin(t, ts)

	// Disable the user and confirm login is rejected.
	disable := ts.doJSON(t, http.MethodPatch, "/api/v1/admin/users/"+created.ID, map[string]any{
		"enabled": false,
	}, login.CSRFToken)
	if disable.StatusCode != http.StatusOK {
		t.Fatalf("disable user status = %d", disable.StatusCode)
	}
	_ = disable.Body.Close()

	disabledLogin, _ := ts.login(t, "new.user@example.com", "temporary-password-123")
	if disabledLogin.StatusCode != http.StatusUnauthorized {
		t.Fatalf("disabled user login status = %d, want 401", disabledLogin.StatusCode)
	}
	_ = disabledLogin.Body.Close()

	// Enable and reset the password.
	enable := ts.doJSON(t, http.MethodPatch, "/api/v1/admin/users/"+created.ID, map[string]any{
		"enabled": true,
	}, login.CSRFToken)
	if enable.StatusCode != http.StatusOK {
		t.Fatalf("enable user status = %d", enable.StatusCode)
	}
	_ = enable.Body.Close()

	reset := ts.doJSON(t, http.MethodPost, "/api/v1/admin/users/"+created.ID+"/password", map[string]any{
		"password": "reset-password-123456",
	}, login.CSRFToken)
	if reset.StatusCode != http.StatusNoContent {
		t.Fatalf("reset password status = %d", reset.StatusCode)
	}
	_ = reset.Body.Close()

	oldLogin, _ := ts.login(t, "new.user@example.com", "temporary-password-123")
	if oldLogin.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old password login status = %d, want 401", oldLogin.StatusCode)
	}
	_ = oldLogin.Body.Close()
	newLogin, newLoginBody := ts.login(t, "new.user@example.com", "reset-password-123456")
	if newLogin.StatusCode != http.StatusOK {
		t.Fatalf("reset password login status = %d, want 200", newLogin.StatusCode)
	}
	_ = newLogin.Body.Close()
	if !newLoginBody.User.MustChangePassword {
		t.Fatal("reset password did not force a password change")
	}
}

func TestCreateUserRejectsEmptyEmail(t *testing.T) {
	ts := newTestServer(t, nil)
	login := loginAdmin(t, ts)

	resp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/users", map[string]any{
		"email":    "  ",
		"password": "temporary-password-123",
	}, login.CSRFToken)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty email status = %d, want 400", resp.StatusCode)
	}
	_ = resp.Body.Close()
}

func TestAdminCannotDisableSelf(t *testing.T) {
	ts := newTestServer(t, nil)
	login := loginAdmin(t, ts)

	user, err := ts.db.GetUserByEmail(context.Background(), ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	resp := ts.doJSON(t, http.MethodPatch, "/api/v1/admin/users/"+user.ID.String(), map[string]any{
		"enabled": false,
	}, login.CSRFToken)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("self-disable status = %d, want 400", resp.StatusCode)
	}
	_ = resp.Body.Close()
}

func TestAdminGroupCRUD(t *testing.T) {
	ts := newTestServer(t, nil)
	login := loginAdmin(t, ts)

	createGroup := ts.doJSON(t, http.MethodPost, "/api/v1/admin/groups", map[string]string{
		"name": "Payment-Team",
	}, login.CSRFToken)
	if createGroup.StatusCode != http.StatusCreated {
		t.Fatalf("create group status = %d", createGroup.StatusCode)
	}
	var group groupResponse
	decodeJSON(t, createGroup, &group)
	if group.Name != "payment-team" {
		t.Fatalf("group name = %q", group.Name)
	}

	createUser := ts.doJSON(t, http.MethodPost, "/api/v1/admin/users", map[string]any{
		"email":    "member@example.com",
		"password": "member-password-123",
	}, login.CSRFToken)
	if createUser.StatusCode != http.StatusCreated {
		t.Fatalf("create user status = %d", createUser.StatusCode)
	}
	var member userResponse
	decodeJSON(t, createUser, &member)

	add := ts.doJSON(t, http.MethodPost, "/api/v1/admin/groups/"+group.ID+"/members", map[string]string{
		"user_id": member.ID,
	}, login.CSRFToken)
	if add.StatusCode != http.StatusNoContent {
		t.Fatalf("add member status = %d", add.StatusCode)
	}
	_ = add.Body.Close()

	members := ts.doJSON(t, http.MethodGet, "/api/v1/admin/groups/"+group.ID+"/members", nil, "")
	if members.StatusCode != http.StatusOK {
		t.Fatalf("list members status = %d", members.StatusCode)
	}
	var memberList usersResponse
	decodeJSON(t, members, &memberList)
	if len(memberList.Users) != 1 || memberList.Users[0].ID != member.ID {
		t.Fatalf("members = %+v", memberList.Users)
	}

	remove := ts.doJSON(t, http.MethodDelete, "/api/v1/admin/groups/"+group.ID+"/members/"+member.ID, nil, login.CSRFToken)
	if remove.StatusCode != http.StatusNoContent {
		t.Fatalf("remove member status = %d", remove.StatusCode)
	}
	_ = remove.Body.Close()

	deleteGroup := ts.doJSON(t, http.MethodDelete, "/api/v1/admin/groups/"+group.ID, nil, login.CSRFToken)
	if deleteGroup.StatusCode != http.StatusNoContent {
		t.Fatalf("delete group status = %d", deleteGroup.StatusCode)
	}
	_ = deleteGroup.Body.Close()
}

func TestAdminEndpointsRequireAdmin(t *testing.T) {
	ts := newTestServer(t, nil)

	hash, err := ts.server.hasher.Hash("regular-password-123")
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	user, err := ts.db.CreateUser(context.Background(), store.CreateUserParams{
		Email:        "regular@example.com",
		PasswordHash: &hash,
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := ts.db.SetUserPasswordHash(context.Background(), user.ID, &hash, false); err != nil {
		t.Fatalf("clear must change: %v", err)
	}

	resp, _ := ts.login(t, "regular@example.com", "regular-password-123")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("regular login status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()

	adminUsers := ts.doJSON(t, http.MethodGet, "/api/v1/admin/users", nil, "")
	if adminUsers.StatusCode != http.StatusForbidden {
		t.Fatalf("regular user admin list status = %d, want 403", adminUsers.StatusCode)
	}
	_ = adminUsers.Body.Close()
}

func TestAdminUserProfileIncludesGroups(t *testing.T) {
	ts := newTestServer(t, nil)
	loginAdmin(t, ts)
	ctx := context.Background()

	user, err := ts.db.CreateUser(ctx, store.CreateUserParams{
		Email: "profile@example.com", DisplayName: "Profile User",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	group, err := ts.db.CreateGroup(ctx, "platform-admins")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := ts.db.AddGroupMember(ctx, group.ID, user.ID); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}

	resp := ts.doJSON(t, http.MethodGet, "/api/v1/admin/users/"+user.ID.String()+"/profile", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("user profile status = %d", resp.StatusCode)
	}
	var profile userProfileResponse
	decodeJSON(t, resp, &profile)
	if profile.User.Email != "profile@example.com" || profile.User.DisplayName != "Profile User" {
		t.Fatalf("profile user = %+v", profile.User)
	}
	if len(profile.Groups) != 1 || profile.Groups[0] != "platform-admins" {
		t.Fatalf("profile groups = %v", profile.Groups)
	}
}

func TestCreateUserWithoutPasswordWhenOIDCEnabled(t *testing.T) {
	fake, caFile := newFakeOIDC(t, "k8s-access")
	fake.setIdentity("sub-admin", "admin@example.com", "Admin", "admin", []string{"k8s-access_admin"})
	ts := newOIDCTestServer(t, fake, caFile, nil)

	resp := ts.oidcLogin(t)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("OIDC login status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
	csrf := ts.csrfToken(t)

	create := ts.doJSON(t, http.MethodPost, "/api/v1/admin/users", map[string]any{
		"email":        "precreated@example.com",
		"display_name": "Precreated User",
	}, csrf)
	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create user status = %d, want 201", create.StatusCode)
	}
	var created userResponse
	decodeJSON(t, create, &created)
	if created.MustChangePassword {
		t.Fatal("passwordless pre-created user must not require a password change")
	}

	user, err := ts.db.GetUserByEmail(context.Background(), "precreated@example.com")
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if user.PasswordHash != nil {
		t.Fatal("passwordless pre-created user has a password hash")
	}

	list := ts.doJSON(t, http.MethodGet, "/api/v1/admin/users", nil, "")
	if list.StatusCode != http.StatusOK {
		t.Fatalf("list users status = %d", list.StatusCode)
	}
	var users usersResponse
	decodeJSON(t, list, &users)
	linked := false
	for _, listed := range users.Users {
		if listed.Email == "admin@example.com" {
			linked = listed.SSOLinked
		}
	}
	if !linked {
		t.Fatal("list did not mark the SSO admin as linked")
	}
}

func TestCreateUserRequiresPasswordWhenOIDCDisabled(t *testing.T) {
	ts := newTestServer(t, nil)
	login := loginAdmin(t, ts)

	resp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/users", map[string]any{
		"email": "nopassword@example.com",
	}, login.CSRFToken)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing password status = %d, want 400", resp.StatusCode)
	}
	_ = resp.Body.Close()
}
