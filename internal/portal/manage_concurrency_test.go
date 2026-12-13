package portal

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/auth"
	"github.com/xinnj/k8s-access/internal/store"
)

// syncLogBuffer collects portal log output written from concurrent requests.
// slog handlers serialize Write calls, but the test also reads the buffer while a
// request may still be logging, so the buffer carries its own lock.
type syncLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// capturePortalLogs points the default slog logger at a buffer. The server takes its
// logger from slog.Default() at construction, so this must run before the test server
// is built. The previous logger is restored after the test server and upstream have
// been closed (cleanups run last-in, first-out).
func capturePortalLogs(t *testing.T) *syncLogBuffer {
	t.Helper()
	logs := &syncLogBuffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return logs
}

// createManageUser creates a local user with a password and a group of its own, so a
// second session can hold different grants from the bootstrap admin.
func createManageUser(t *testing.T, ts *testServer, email, password, groupName string) (*store.User, *store.Group) {
	t.Helper()
	ctx := context.Background()
	hash, err := ts.server.hasher.Hash(password)
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	user, err := ts.db.CreateUser(ctx, store.CreateUserParams{
		Email: email, PasswordHash: &hash,
	})
	if err != nil {
		t.Fatalf("CreateUser(%s): %v", email, err)
	}
	group, err := ts.db.CreateGroup(ctx, groupName)
	if err != nil {
		t.Fatalf("CreateGroup(%s): %v", groupName, err)
	}
	if err := ts.db.AddGroupMember(ctx, group.ID, user.ID); err != nil {
		t.Fatalf("AddGroupMember(%s): %v", groupName, err)
	}
	return user, group
}

// grantExistingCluster gives groupID read access to a cluster that already exists.
// grantManageCluster creates a cluster, so it cannot be reused for a second group.
func grantExistingCluster(t *testing.T, ts *testServer, groupID, clusterID uuid.UUID) {
	t.Helper()
	if _, err := ts.db.PutPolicy(context.Background(), store.PutPolicyParams{
		GroupID: groupID, ClusterID: clusterID, Profile: store.ProfileRead, Namespaces: []string{"*"},
	}); err != nil {
		t.Fatalf("PutPolicy: %v", err)
	}
}

// resetManageUpstream clears the recordings so a test can assert only the traffic it
// generated after warming the token cache.
func (u *manageUpstream) reset() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.seen = nil
}

// manageRequestNoFatal is doManageRequest for goroutines: t.Fatalf is only legal on
// the test goroutine.
func manageRequestNoFatal(client *http.Client, url string, headers map[string]string) (int, string, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return 0, "", err
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	var body bytes.Buffer
	_, err = body.ReadFrom(resp.Body)
	if err != nil {
		return resp.StatusCode, "", err
	}
	return resp.StatusCode, body.String(), nil
}

// TestManageProxyConcurrentUsersKeepTheirOwnTokens drives one Headlamp path from two
// signed-in users at the same time. Both users are granted the same cluster, so the
// path (and the cluster) is identical; only the session differs. Every upstream
// request must carry the token minted for the session that made it, never the other
// user's token, and no plaintext token may reach the portal log.
func TestManageProxyConcurrentUsersKeepTheirOwnTokens(t *testing.T) {
	logs := capturePortalLogs(t)
	upstream := newManageUpstream(t, http.StatusOK, "ok")
	ts := newManageTestServer(t, upstream)
	loginManageTestUser(t, ts)
	admin, adminGroup := manageAdminAndGroup(t, ts)
	cluster := grantManageCluster(t, ts, adminGroup.ID, "concurrent", store.ValidationReady, false)

	other, otherGroup := createManageUser(t, ts,
		"concurrent-other@example.com", "concurrent-other-password", "manage-concurrent-other")
	grantExistingCluster(t, ts, otherGroup.ID, cluster.ID)
	otherClient := loginManageUser(t, ts, "concurrent-other@example.com", "concurrent-other-password")

	path := "/headlamp/clusters/" + cluster.Name + "/api/v1/pods"
	upstreamPath := "/clusters/" + cluster.Name + "/api/v1/pods"

	// Warm the token cache first so the burst below reuses one deterministic token per
	// user. Concurrent cold-cache mints are valid but may legitimately create more than
	// one row per user, which would make per-request hash assertions ambiguous.
	warm := func(client *http.Client, label string) string {
		status, body, err := manageRequestNoFatal(client, ts.baseURL+path+"?warm="+label, nil)
		if err != nil {
			t.Fatalf("warm %s request: %v", label, err)
		}
		if status != http.StatusOK {
			t.Fatalf("warm %s status = %d body = %q, want 200", label, status, body)
		}
		return bearerToken(t, upstream.last(t).Authorization)
	}
	adminToken := warm(ts.client, "admin")
	otherToken := warm(otherClient, "other")
	if adminToken == otherToken {
		t.Fatal("both users were issued the same Manage token")
	}
	if got, want := auth.HashToken(adminToken), manageTokenRowHash(t, ts.db, admin.ID, cluster.ID); got != want {
		t.Fatal("the admin's token is not the Manage token stored for the admin")
	}
	if got, want := auth.HashToken(otherToken), manageTokenRowHash(t, ts.db, other.ID, cluster.ID); got != want {
		t.Fatal("the second user's token is not the Manage token stored for them")
	}
	upstream.reset()

	const perUser = 20
	type userSession struct {
		name   string
		client *http.Client
		token  string
	}
	sessions := []userSession{
		{name: "admin", client: ts.client, token: adminToken},
		{name: "other", client: otherClient, token: otherToken},
	}
	expectedHash := map[string]string{
		"admin": auth.HashToken(adminToken),
		"other": auth.HashToken(otherToken),
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, len(sessions)*perUser)
	for _, session := range sessions {
		for i := 0; i < perUser; i++ {
			wg.Add(1)
			go func(session userSession, i int) {
				defer wg.Done()
				marker := fmt.Sprintf("%s-%02d", session.name, i)
				<-start
				status, body, err := manageRequestNoFatal(session.client, ts.baseURL+path+"?rid="+marker, nil)
				if err != nil {
					errs <- fmt.Errorf("%s: %w", marker, err)
					return
				}
				if status != http.StatusOK {
					errs <- fmt.Errorf("%s: status %d body %q", marker, status, body)
				}
			}(session, i)
		}
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	recorded := upstream.requests()
	if len(recorded) != len(sessions)*perUser {
		t.Fatalf("upstream saw %d requests, want %d", len(recorded), len(sessions)*perUser)
	}

	seen := map[string]int{}
	for _, request := range recorded {
		if request.Path != upstreamPath {
			t.Errorf("upstream path = %q, want %q", request.Path, upstreamPath)
		}
		marker := strings.TrimPrefix(request.RawQuery, "rid=")
		owner, _, ok := strings.Cut(marker, "-")
		if !ok || (owner != "admin" && owner != "other") {
			t.Errorf("recorded query %q does not name a user", request.RawQuery)
			continue
		}
		seen[owner]++

		token := bearerToken(t, request.Authorization)
		if got := auth.HashToken(token); got != expectedHash[owner] {
			t.Errorf("request %s reached the upstream with another user's token", marker)
			continue
		}
		for _, session := range sessions {
			if session.name != owner && token == session.token {
				t.Errorf("request %s carried the %s token", marker, session.name)
			}
		}
	}
	for _, session := range sessions {
		if seen[session.name] != perUser {
			t.Errorf("%s made %d upstream requests, want %d", session.name, seen[session.name], perUser)
		}
	}

	// Force two proxy failures so the log assertion is not vacuous: the reverse proxy's
	// ErrorHandler writes a warning per failed hop. The warning carries the path, never
	// the Authorization header or token.
	upstream.server.Close()
	for _, session := range sessions {
		status, body, err := manageRequestNoFatal(session.client,
			ts.baseURL+path+"?fail="+session.name, nil)
		if err != nil {
			t.Fatalf("failure request %s: %v", session.name, err)
		}
		if status != http.StatusBadGateway {
			t.Fatalf("failure request %s status = %d, want 502", session.name, status)
		}
		for _, token := range []string{adminToken, otherToken} {
			if strings.Contains(body, token) {
				t.Fatalf("the failure response for %s carries a token", session.name)
			}
		}
	}

	output := logs.String()
	if !strings.Contains(output, "manage proxy request failed") {
		t.Fatalf("portal logs did not capture the proxy failures: %q", output)
	}
	for _, token := range []string{adminToken, otherToken} {
		if strings.Contains(output, token) {
			t.Fatalf("portal logs carry a plaintext Manage token: %q", output)
		}
	}
}

// TestManageMultiplexerConcurrentUsersKeepTheirOwnClusterTokens covers the path with
// no cluster in it: both users hit the same /wsMultiplexer URL, and the page cookie
// selects the cluster. The upstream must see each user's own cluster token and auth
// cookie, never the other user's.
func TestManageMultiplexerConcurrentUsersKeepTheirOwnClusterTokens(t *testing.T) {
	upstream := newManageUpstream(t, http.StatusOK, "ok")
	ts := newManageTestServer(t, upstream)
	loginManageTestUser(t, ts)
	admin, adminGroup := manageAdminAndGroup(t, ts)
	adminCluster := grantManageCluster(t, ts, adminGroup.ID, "ws-admin", store.ValidationReady, false)

	other, otherGroup := createManageUser(t, ts,
		"ws-concurrent-other@example.com", "ws-concurrent-other-password", "manage-ws-concurrent-other")
	otherCluster := grantManageCluster(t, ts, otherGroup.ID, "ws-other", store.ValidationReady, false)
	otherClient := loginManageUser(t, ts, "ws-concurrent-other@example.com", "ws-concurrent-other-password")

	setManageClusterCookie(t, ts, ts.client, adminCluster.Name)
	setManageClusterCookie(t, ts, otherClient, otherCluster.Name)

	target := ts.baseURL + "/headlamp/wsMultiplexer"
	wsHeaders := func() map[string]string {
		return map[string]string{
			"Upgrade":        "websocket",
			"Connection":     "Upgrade",
			"Origin":         ts.http.URL,
			"Sec-Fetch-Site": "same-origin",
		}
	}

	warm := func(client *http.Client, label string) (token, cookie string) {
		status, body, err := manageRequestNoFatal(client, target+"?warm="+label, wsHeaders())
		if err != nil {
			t.Fatalf("warm %s request: %v", label, err)
		}
		if status != http.StatusOK {
			t.Fatalf("warm %s status = %d body = %q, want 200", label, status, body)
		}
		recorded := upstream.last(t)
		return bearerToken(t, recorded.Authorization), recorded.Cookie
	}
	adminToken, adminCookie := warm(ts.client, "admin")
	otherToken, otherCookie := warm(otherClient, "other")
	if adminToken == otherToken {
		t.Fatal("both users were issued the same multiplexer token")
	}
	if want := "headlamp-auth-" + adminCluster.Name + ".0=" + adminToken; adminCookie != want {
		t.Fatalf("admin cookie = %q, want %q", adminCookie, want)
	}
	if want := "headlamp-auth-" + otherCluster.Name + ".0=" + otherToken; otherCookie != want {
		t.Fatalf("second user cookie = %q, want %q", otherCookie, want)
	}
	if got, want := auth.HashToken(adminToken), manageTokenRowHash(t, ts.db, admin.ID, adminCluster.ID); got != want {
		t.Fatal("the admin's multiplexer token is not the Manage token stored for the admin")
	}
	if got, want := auth.HashToken(otherToken), manageTokenRowHash(t, ts.db, other.ID, otherCluster.ID); got != want {
		t.Fatal("the second user's multiplexer token is not the Manage token stored for them")
	}
	upstream.reset()

	const perUser = 12
	type session struct {
		name    string
		client  *http.Client
		token   string
		cluster string
	}
	sessions := []session{
		{name: "admin", client: ts.client, token: adminToken, cluster: adminCluster.Name},
		{name: "other", client: otherClient, token: otherToken, cluster: otherCluster.Name},
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, len(sessions)*perUser)
	for _, s := range sessions {
		for i := 0; i < perUser; i++ {
			wg.Add(1)
			go func(s session, i int) {
				defer wg.Done()
				marker := fmt.Sprintf("%s-%02d", s.name, i)
				<-start
				status, body, err := manageRequestNoFatal(s.client, target+"?rid="+marker, wsHeaders())
				if err != nil {
					errs <- fmt.Errorf("%s: %w", marker, err)
					return
				}
				if status != http.StatusOK {
					errs <- fmt.Errorf("%s: status %d body %q", marker, status, body)
				}
			}(s, i)
		}
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	recorded := upstream.requests()
	if len(recorded) != len(sessions)*perUser {
		t.Fatalf("upstream saw %d requests, want %d", len(recorded), len(sessions)*perUser)
	}

	byName := map[string]session{}
	for _, s := range sessions {
		byName[s.name] = s
	}
	counts := map[string]int{}
	for _, request := range recorded {
		if request.Path != "/wsMultiplexer" {
			t.Errorf("upstream path = %q, want /wsMultiplexer", request.Path)
		}
		marker := strings.TrimPrefix(request.RawQuery, "rid=")
		owner, _, ok := strings.Cut(marker, "-")
		s, known := byName[owner]
		if !ok || !known {
			t.Errorf("recorded query %q does not name a user", request.RawQuery)
			continue
		}
		counts[owner]++

		token := bearerToken(t, request.Authorization)
		if token != s.token {
			t.Errorf("request %s reached the multiplexer with another user's token", marker)
			continue
		}
		wantCookie := "headlamp-auth-" + s.cluster + ".0=" + s.token
		if request.Cookie != wantCookie {
			t.Errorf("request %s cookie = %q, want %q", marker, request.Cookie, wantCookie)
		}
		for _, otherSession := range sessions {
			if otherSession.name != owner && strings.Contains(request.Cookie, otherSession.token) {
				t.Errorf("request %s cookie carries the %s token", marker, otherSession.name)
			}
		}
	}
	for _, s := range sessions {
		if counts[s.name] != perUser {
			t.Errorf("%s made %d multiplexer requests, want %d", s.name, counts[s.name], perUser)
		}
	}
}
