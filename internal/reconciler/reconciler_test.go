package reconciler_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xinnj/k8s-access/internal/reconciler"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/testdb"
)

const managedBy = "app.kubernetes.io/managed-by"

type fakeBackend struct {
	mu sync.Mutex

	objects              map[string]reconciler.Object
	unlabelled           map[string]reconciler.Object
	verifyErr            error
	listErr              error
	conflictOne          bool
	createErrByNamespace map[string]error
	updateErrByNamespace map[string]error

	verifyCalls int
	creates     []reconciler.Object
	updates     []reconciler.Object
	deletes     []reconciler.Object
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{
		objects:              make(map[string]reconciler.Object),
		unlabelled:           make(map[string]reconciler.Object),
		createErrByNamespace: make(map[string]error),
		updateErrByNamespace: make(map[string]error),
	}
}

func fakeKey(kind, namespace, name string) string {
	return kind + "\x00" + namespace + "\x00" + name
}

func (f *fakeBackend) VerifyProfiles(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.verifyCalls++
	return f.verifyErr
}

func (f *fakeBackend) ListManaged(ctx context.Context) ([]reconciler.Object, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	result := make([]reconciler.Object, 0, len(f.objects))
	for _, object := range f.objects {
		if object.Labels[managedBy] == "k8s-access" {
			result = append(result, object)
		}
	}
	return result, nil
}

func (f *fakeBackend) Get(ctx context.Context, kind, namespace, name string) (*reconciler.Object, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := fakeKey(kind, namespace, name)
	object, ok := f.objects[key]
	if !ok {
		return nil, reconciler.ErrNotFound
	}
	return &object, nil
}

func (f *fakeBackend) Create(ctx context.Context, object reconciler.Object) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.creates = append(f.creates, object)
	if err := f.createErrByNamespace[object.Namespace]; err != nil {
		return err
	}
	if f.conflictOne {
		f.conflictOne = false
		f.objects[fakeKey(object.Kind, object.Namespace, object.Name)] = object
		return reconciler.ErrConflict
	}
	f.objects[fakeKey(object.Kind, object.Namespace, object.Name)] = object
	return nil
}

func (f *fakeBackend) Update(ctx context.Context, object reconciler.Object) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates = append(f.updates, object)
	if err := f.updateErrByNamespace[object.Namespace]; err != nil {
		return err
	}
	f.objects[fakeKey(object.Kind, object.Namespace, object.Name)] = object
	return nil
}

func (f *fakeBackend) Delete(ctx context.Context, object reconciler.Object) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes = append(f.deletes, object)
	delete(f.objects, fakeKey(object.Kind, object.Namespace, object.Name))
	return nil
}

type fakeFactory struct {
	backend reconciler.Backend
	err     error
	calls   int
}

func (f *fakeFactory) ForCluster(ctx context.Context, cluster *store.Cluster) (reconciler.Backend, error) {
	f.calls++
	return f.backend, f.err
}

type fixture struct {
	db      *store.DB
	cluster *store.Cluster
	backend *fakeBackend
	factory *fakeFactory
	rec     *reconciler.Reconciler
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := testdb.New(t)
	ctx := context.Background()
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "reconcile", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if err := db.SetClusterValidationState(ctx, cluster.ID, store.ValidationReady); err != nil {
		t.Fatalf("SetClusterValidationState: %v", err)
	}
	backend := newFakeBackend()
	factory := &fakeFactory{backend: backend}
	rec := reconciler.New(db, factory, reconciler.Options{
		RetryDelay:      10 * time.Millisecond,
		MaxRetryDelay:   100 * time.Millisecond,
		ConflictRetries: 2,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return &fixture{db: db, cluster: cluster, backend: backend, factory: factory, rec: rec}
}

func (f *fixture) addPolicy(t *testing.T, group string, profile store.Profile, namespaces ...string) *store.Group {
	t.Helper()
	ctx := context.Background()
	created, err := f.db.CreateGroup(ctx, group)
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if _, err := f.db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: created.ID, ClusterID: f.cluster.ID, Profile: profile, Namespaces: namespaces,
	}); err != nil {
		t.Fatalf("PutPolicy: %v", err)
	}
	return created
}

func TestReconcileCreatesDesiredAndDeletesStale(t *testing.T) {
	f := newFixture(t)
	f.addPolicy(t, "payment-team", store.ProfileRead, "payment", "staging")

	stale := reconciler.Object{
		Kind: "RoleBinding", Namespace: "old", Name: "k8s-access-stale-read",
		Labels:  map[string]string{managedBy: "k8s-access"},
		RoleRef: reconciler.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "k8s-access:read"},
	}
	unlabelled := reconciler.Object{
		Kind: "RoleBinding", Namespace: "keep", Name: "manual-binding",
	}
	f.backend.objects[fakeKey("RoleBinding", "old", "k8s-access-stale-read")] = stale
	f.backend.objects[fakeKey("RoleBinding", "keep", "manual-binding")] = unlabelled

	if err := f.rec.ReconcileCluster(context.Background(), f.cluster.ID); err != nil {
		t.Fatalf("ReconcileCluster: %v", err)
	}
	if len(f.backend.creates) != 2 {
		t.Fatalf("creates = %d, want 2", len(f.backend.creates))
	}
	for _, object := range f.backend.creates {
		if object.Kind != "RoleBinding" || !strings.HasSuffix(object.Name, "-read") {
			t.Fatalf("unexpected create: %+v", object)
		}
		if object.Labels[managedBy] != "k8s-access" || object.Labels["k8s-access.io/profile"] != "read" {
			t.Fatalf("missing managed labels: %+v", object.Labels)
		}
	}
	if len(f.backend.deletes) != 1 || f.backend.deletes[0].Name != "k8s-access-stale-read" {
		t.Fatalf("deletes = %+v", f.backend.deletes)
	}
	if _, ok := f.backend.objects[fakeKey("RoleBinding", "keep", "manual-binding")]; !ok {
		t.Fatal("unlabelled object was deleted")
	}

	updated, err := f.db.GetCluster(context.Background(), f.cluster.ID)
	if err != nil {
		t.Fatalf("GetCluster: %v", err)
	}
	if updated.RBACState != store.RBACApplied {
		t.Fatalf("RBAC state = %q, want Applied", updated.RBACState)
	}
}

func TestReconcileKeepsBindingsForNamespacedRoles(t *testing.T) {
	f := newFixture(t)
	f.addPolicy(t, "payment-team", store.ProfileRead, "payment")

	// The bootstrap creates this binding next to the grants; it references a
	// namespaced Role and is not part of the reconciler's desired set.
	logReader := reconciler.Object{
		Kind:      "RoleBinding",
		Namespace: "logging",
		Name:      "k8s-access:log-reader",
		Labels:    map[string]string{managedBy: "k8s-access"},
		RoleRef: reconciler.RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     "Role",
			Name:     "k8s-access:log-reader",
		},
		Subjects: []reconciler.Subject{{
			Kind: "ServiceAccount", Name: "k8s-access-provisioner", Namespace: "kube-system",
		}},
	}
	staleClusterRoleBinding := reconciler.Object{
		Kind:      "RoleBinding",
		Namespace: "payment",
		Name:      "k8s-access-stale-read",
		Labels:    map[string]string{managedBy: "k8s-access"},
		RoleRef: reconciler.RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     "ClusterRole",
			Name:     "k8s-access:read",
		},
	}
	f.backend.objects[fakeKey("RoleBinding", "logging", "k8s-access:log-reader")] = logReader
	f.backend.objects[fakeKey("RoleBinding", "payment", "k8s-access-stale-read")] = staleClusterRoleBinding

	if err := f.rec.ReconcileCluster(context.Background(), f.cluster.ID); err != nil {
		t.Fatalf("ReconcileCluster: %v", err)
	}
	if _, ok := f.backend.objects[fakeKey("RoleBinding", "logging", "k8s-access:log-reader")]; !ok {
		t.Fatal("reconciler deleted the managed RoleBinding that references a namespaced Role")
	}
	if len(f.backend.deletes) != 1 || f.backend.deletes[0].Name != "k8s-access-stale-read" {
		t.Fatalf("deletes = %+v, want only the stale ClusterRole-kind binding", f.backend.deletes)
	}
}

func TestReconcileIsIdempotent(t *testing.T) {
	f := newFixture(t)
	f.addPolicy(t, "payment-team", store.ProfileRead, "payment")
	if err := f.rec.ReconcileCluster(context.Background(), f.cluster.ID); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}
	f.backend.mu.Lock()
	f.backend.creates = nil
	f.backend.updates = nil
	f.backend.deletes = nil
	f.backend.mu.Unlock()

	if err := f.rec.ReconcileCluster(context.Background(), f.cluster.ID); err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	f.backend.mu.Lock()
	defer f.backend.mu.Unlock()
	if len(f.backend.creates) != 0 || len(f.backend.updates) != 0 || len(f.backend.deletes) != 0 {
		t.Fatalf("second reconcile wrote objects: creates=%d updates=%d deletes=%d",
			len(f.backend.creates), len(f.backend.updates), len(f.backend.deletes))
	}
}

func TestWildcardAndClusterAdminCreateClusterRoleBindings(t *testing.T) {
	f := newFixture(t)
	f.addPolicy(t, "wildcard-team", store.ProfileExecute, "*")
	f.addPolicy(t, "admin-team", store.ProfileClusterAdmin, "ignored")

	if err := f.rec.ReconcileCluster(context.Background(), f.cluster.ID); err != nil {
		t.Fatalf("ReconcileCluster: %v", err)
	}
	if len(f.backend.creates) != 2 {
		t.Fatalf("creates = %d, want 2", len(f.backend.creates))
	}
	for _, object := range f.backend.creates {
		if object.Kind != "ClusterRoleBinding" || object.Namespace != "" {
			t.Fatalf("unexpected object: %+v", object)
		}
	}
}

func TestWildcardExecuteUsesExecuteRole(t *testing.T) {
	f := newFixture(t)
	f.addPolicy(t, "wildcard-team", store.ProfileExecute, "*")

	if err := f.rec.ReconcileCluster(context.Background(), f.cluster.ID); err != nil {
		t.Fatalf("ReconcileCluster: %v", err)
	}
	if len(f.backend.creates) != 1 {
		t.Fatalf("creates = %d, want 1", len(f.backend.creates))
	}
	object := f.backend.creates[0]
	if object.Kind != "ClusterRoleBinding" {
		t.Fatalf("kind = %q, want ClusterRoleBinding", object.Kind)
	}
	if got := object.RoleRef.Name; got != "k8s-access:execute" {
		t.Errorf("roleRef = %q, want k8s-access:execute", got)
	}
}

func TestNamespacedExecuteUsesNamespacedRole(t *testing.T) {
	f := newFixture(t)
	f.addPolicy(t, "dev-team", store.ProfileExecute, "dev")

	if err := f.rec.ReconcileCluster(context.Background(), f.cluster.ID); err != nil {
		t.Fatalf("ReconcileCluster: %v", err)
	}
	if len(f.backend.creates) != 1 {
		t.Fatalf("creates = %d, want 1", len(f.backend.creates))
	}
	object := f.backend.creates[0]
	if object.Kind != "RoleBinding" {
		t.Fatalf("kind = %q, want RoleBinding", object.Kind)
	}
	if got := object.RoleRef.Name; got != "k8s-access:execute" {
		t.Errorf("roleRef = %q, want k8s-access:execute", got)
	}
}

func TestRoleRefChangeReplacesBinding(t *testing.T) {
	f := newFixture(t)
	f.addPolicy(t, "wildcard-team", store.ProfileExecute, "*")

	if err := f.rec.ReconcileCluster(context.Background(), f.cluster.ID); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}

	// Simulate the cluster-wide execute binding created by the previous
	// role-split release.
	f.backend.mu.Lock()
	var key string
	for k, object := range f.backend.objects {
		if object.Kind == "ClusterRoleBinding" && object.Labels["k8s-access.io/profile"] == "execute" {
			key = k
			old := object
			old.RoleRef.Name = "k8s-access:execute-cluster"
			f.backend.objects[k] = old
		}
	}
	f.backend.creates = nil
	f.backend.updates = nil
	f.backend.deletes = nil
	f.backend.mu.Unlock()
	if key == "" {
		t.Fatal("first reconcile did not create a cluster-wide execute binding")
	}

	if err := f.rec.ReconcileCluster(context.Background(), f.cluster.ID); err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	f.backend.mu.Lock()
	defer f.backend.mu.Unlock()
	if len(f.backend.deletes) != 1 {
		t.Fatalf("deletes = %d, want 1", len(f.backend.deletes))
	}
	if len(f.backend.creates) != 1 {
		t.Fatalf("creates = %d, want 1", len(f.backend.creates))
	}
	if len(f.backend.updates) != 0 {
		t.Fatalf("updates = %d, want 0", len(f.backend.updates))
	}
	if got := f.backend.creates[0].RoleRef.Name; got != "k8s-access:execute" {
		t.Errorf("created roleRef = %q, want k8s-access:execute", got)
	}
}

func TestConflictIsRetried(t *testing.T) {
	f := newFixture(t)
	f.addPolicy(t, "payment-team", store.ProfileRead, "payment")
	f.backend.conflictOne = true

	if err := f.rec.ReconcileCluster(context.Background(), f.cluster.ID); err != nil {
		t.Fatalf("ReconcileCluster: %v", err)
	}
	if len(f.backend.creates) != 1 || len(f.backend.updates) != 1 {
		t.Fatalf("creates=%d updates=%d, want 1 and 1", len(f.backend.creates), len(f.backend.updates))
	}
}

func TestBackendErrorMarksDegradedWithoutWrites(t *testing.T) {
	f := newFixture(t)
	f.addPolicy(t, "payment-team", store.ProfileRead, "payment")
	f.backend.verifyErr = errors.New("profile role missing")

	err := f.rec.ReconcileCluster(context.Background(), f.cluster.ID)
	if err == nil {
		t.Fatal("ReconcileCluster succeeded despite a backend error")
	}
	if len(f.backend.creates) != 0 || len(f.backend.deletes) != 0 {
		t.Fatal("reconciler wrote objects after a verification failure")
	}
	updated, err := f.db.GetCluster(context.Background(), f.cluster.ID)
	if err != nil {
		t.Fatalf("GetCluster: %v", err)
	}
	if updated.RBACState != store.RBACDegraded || !strings.Contains(updated.RBACMessage, "profile role missing") {
		t.Fatalf("RBAC status = %q/%q", updated.RBACState, updated.RBACMessage)
	}
}

func TestDisabledClusterDeletesManagedObjects(t *testing.T) {
	f := newFixture(t)
	f.addPolicy(t, "payment-team", store.ProfileRead, "payment")
	managed := reconciler.Object{
		Kind: "RoleBinding", Namespace: "payment", Name: "k8s-access-old-read",
		Labels: map[string]string{managedBy: "k8s-access"},
	}
	f.backend.objects[fakeKey("RoleBinding", "payment", "k8s-access-old-read")] = managed
	if err := f.db.SetClusterDisabled(context.Background(), f.cluster.ID, true); err != nil {
		t.Fatalf("SetClusterDisabled: %v", err)
	}

	if err := f.rec.ReconcileCluster(context.Background(), f.cluster.ID); err != nil {
		t.Fatalf("ReconcileCluster: %v", err)
	}
	if len(f.backend.deletes) != 1 || f.backend.deletes[0].Name != "k8s-access-old-read" {
		t.Fatalf("deletes = %+v", f.backend.deletes)
	}
	if f.backend.verifyCalls != 0 {
		t.Fatal("disabled cluster verified profile roles")
	}
}

func TestRunReconcilesWhenClusterBecomesReady(t *testing.T) {
	f := newFixture(t)
	f.addPolicy(t, "payment-team", store.ProfileRead, "payment")
	if err := f.db.SetClusterValidationState(context.Background(), f.cluster.ID, store.ValidationPending); err != nil {
		t.Fatalf("SetClusterValidationState pending: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = f.rec.Run(ctx) }()

	deadline := time.Now().Add(15 * time.Second)
	for {
		updated, err := f.db.GetCluster(context.Background(), f.cluster.ID)
		if err != nil {
			t.Fatalf("GetCluster: %v", err)
		}
		if updated.RBACState == store.RBACPending {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("RBAC state = %q, want Pending while cluster is not ready", updated.RBACState)
		}
		time.Sleep(20 * time.Millisecond)
	}

	waitReconcilerListener(t, f.db)
	if err := f.db.SetClusterValidationState(context.Background(), f.cluster.ID, store.ValidationReady); err != nil {
		t.Fatalf("SetClusterValidationState ready: %v", err)
	}

	deadline = time.Now().Add(3 * time.Second)
	for {
		f.backend.mu.Lock()
		creates := len(f.backend.creates)
		f.backend.mu.Unlock()
		if creates > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("reconciler did not run after the cluster became Ready")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func waitReconcilerListener(t *testing.T, db *store.DB) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		var count int
		if err := db.Pool.QueryRow(context.Background(),
			`SELECT count(*) FROM pg_stat_activity WHERE application_name = 'k8s-access-reconciler'`).Scan(&count); err != nil {
			t.Fatalf("count reconciler listener: %v", err)
		}
		if count > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("reconciler listener did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestCleanupClusterDeletesManagedObjects(t *testing.T) {
	f := newFixture(t)
	managed := reconciler.Object{
		Kind: "ClusterRoleBinding", Name: "k8s-access-old-read",
		Labels: map[string]string{managedBy: "k8s-access"},
	}
	unlabelled := reconciler.Object{Kind: "RoleBinding", Namespace: "keep", Name: "manual"}
	f.backend.objects[fakeKey("ClusterRoleBinding", "", "k8s-access-old-read")] = managed
	f.backend.objects[fakeKey("RoleBinding", "keep", "manual")] = unlabelled

	if err := f.rec.CleanupCluster(context.Background(), f.cluster.ID); err != nil {
		t.Fatalf("CleanupCluster: %v", err)
	}
	if len(f.backend.deletes) != 1 || f.backend.deletes[0].Name != "k8s-access-old-read" {
		t.Fatalf("deletes = %+v", f.backend.deletes)
	}
	if _, ok := f.backend.objects[fakeKey("RoleBinding", "keep", "manual")]; !ok {
		t.Fatal("cleanup deleted an unlabelled object")
	}
}

func TestCreateNotFoundDoesNotBlockOtherBindings(t *testing.T) {
	f := newFixture(t)
	f.addPolicy(t, "good-team", store.ProfileRead, "payment")
	f.addPolicy(t, "bad-team", store.ProfileExecute, "missing")
	f.backend.createErrByNamespace = map[string]error{"missing": reconciler.ErrNotFound}

	err := f.rec.ReconcileCluster(context.Background(), f.cluster.ID)
	if err == nil {
		t.Fatal("ReconcileCluster succeeded despite a missing namespace")
	}
	if len(f.backend.creates) != 2 {
		t.Fatalf("creates = %d, want 2: %+v", len(f.backend.creates), f.backend.creates)
	}

	found := false
	for _, object := range f.backend.objects {
		if object.Kind == "RoleBinding" && object.Namespace == "payment" &&
			object.Labels["k8s-access.io/profile"] == "read" {
			found = true
		}
	}
	if !found {
		t.Fatal("valid binding was not created after the failing one")
	}

	updated, err := f.db.GetCluster(context.Background(), f.cluster.ID)
	if err != nil {
		t.Fatalf("GetCluster: %v", err)
	}
	if updated.RBACState != store.RBACDegraded {
		t.Fatalf("RBAC state = %q, want Degraded", updated.RBACState)
	}
	if !strings.Contains(updated.RBACMessage, `namespace "missing" does not exist`) {
		t.Fatalf("RBAC message = %q, want the missing namespace name", updated.RBACMessage)
	}
}

func TestUpdateNotFoundIsNotReportedAsMissingNamespace(t *testing.T) {
	f := newFixture(t)
	f.addPolicy(t, "payment-team", store.ProfileRead, "payment")
	if err := f.rec.ReconcileCluster(context.Background(), f.cluster.ID); err != nil {
		t.Fatalf("seed reconcile: %v", err)
	}
	for key, object := range f.backend.objects {
		object.Subjects = nil
		f.backend.objects[key] = object
	}
	f.backend.updates = nil
	f.backend.updateErrByNamespace = map[string]error{"payment": reconciler.ErrNotFound}

	err := f.rec.ReconcileCluster(context.Background(), f.cluster.ID)
	if err == nil {
		t.Fatal("ReconcileCluster succeeded despite an update error")
	}
	updated, err := f.db.GetCluster(context.Background(), f.cluster.ID)
	if err != nil {
		t.Fatalf("GetCluster: %v", err)
	}
	if !strings.Contains(updated.RBACMessage, "object not found") {
		t.Fatalf("RBAC message = %q, want object not found", updated.RBACMessage)
	}
	if strings.Contains(updated.RBACMessage, "does not exist") {
		t.Fatalf("update 404 was mislabeled as a missing namespace: %q", updated.RBACMessage)
	}
}

func TestReconcileSkipsSkillsGrants(t *testing.T) {
	f := newFixture(t)
	f.addPolicy(t, "skills-team", store.ProfileSkills, "*")

	if err := f.rec.ReconcileCluster(context.Background(), f.cluster.ID); err != nil {
		t.Fatalf("ReconcileCluster: %v", err)
	}
	if len(f.backend.creates) != 0 {
		t.Fatalf("creates = %+v, want none for a skills grant", f.backend.creates)
	}
	for _, object := range f.backend.objects {
		if object.Labels["k8s-access.io/profile"] == "skills" || strings.HasSuffix(object.Name, "-skills") {
			t.Fatalf("skills grant produced a backend object: %+v", object)
		}
	}
}
