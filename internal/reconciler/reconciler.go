// Package reconciler turns local-group policies into backend RBAC bindings.
package reconciler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/bootstrap"
	"github.com/xinnj/k8s-access/internal/store"
)

const managedByLabel = "app.kubernetes.io/managed-by"

var (
	// ErrNotFound means a backend object does not exist.
	ErrNotFound = errors.New("object not found")
	// ErrConflict means the backend rejected a write with a conflict.
	ErrConflict = errors.New("object conflict")
)

// RoleRef and Subject mirror the RBAC fields the reconciler writes.
type RoleRef struct {
	APIGroup string `json:"apiGroup"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
}

type Subject struct {
	Kind      string `json:"kind"`
	APIGroup  string `json:"apiGroup"`
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
}

// Object is a RoleBinding or ClusterRoleBinding.
type Object struct {
	Kind      string
	Namespace string
	Name      string
	Labels    map[string]string
	RoleRef   RoleRef
	Subjects  []Subject
}

// Backend is the subset of the Kubernetes API the reconciler needs.
type Backend interface {
	VerifyProfiles(ctx context.Context) error
	ListManaged(ctx context.Context) ([]Object, error)
	Get(ctx context.Context, kind, namespace, name string) (*Object, error)
	Create(ctx context.Context, object Object) error
	Update(ctx context.Context, object Object) error
	Delete(ctx context.Context, object Object) error
}

// BackendFactory builds a backend client for one cluster.
type BackendFactory interface {
	ForCluster(ctx context.Context, cluster *store.Cluster) (Backend, error)
}

// LocalNaming identifies the local-cluster RBAC objects of one installation.
// The host cluster may also be bootstrapped by another k8s-access platform, so
// local names and labels are per release and never share the remote ones.
type LocalNaming struct {
	// RolePrefix is prefixed to profile role names, e.g. "k8s-access-local:".
	RolePrefix string
	// BindingPrefix is prefixed to binding names, e.g. "k8s-access-local-".
	BindingPrefix string
	// Owner and Namespace are the Helm release fullname and its namespace. They
	// form the owner selector, so same-named releases in different namespaces do
	// not see each other's bindings.
	Owner     string
	Namespace string
}

// LocalSelector returns the label selector that lists only this installation's
// local bindings.
func (n LocalNaming) LocalSelector() string {
	return managedByLabel + "=" + bootstrap.LocalManagedBy + "," +
		bootstrap.LocalOwnerLabel + "=" + n.Owner + "," +
		bootstrap.LocalNamespaceLabel + "=" + n.Namespace
}

func localNamingFor(cluster *store.Cluster, opts Options) (LocalNaming, bool) {
	if cluster.AccessMode != store.AccessModeLocal {
		return LocalNaming{}, false
	}
	return opts.Local, true
}

// Options controls retries and the local cluster naming.
type Options struct {
	RetryDelay      time.Duration
	MaxRetryDelay   time.Duration
	ConflictRetries int
	Logger          *slog.Logger
	// Local names the local-cluster objects. Ignored for other clusters.
	Local LocalNaming
	// ResyncInterval is the maximum time between full reconciles even without a
	// database notification. It heals status written by a stale process during a
	// rolling update, where the new pod never saw the row's change event.
	// Zero means the default (5 minutes); negative disables the resync.
	ResyncInterval time.Duration
}

func defaultOptions() Options {
	return Options{
		RetryDelay:      time.Second,
		MaxRetryDelay:   2 * time.Minute,
		ConflictRetries: 3,
		Logger:          slog.Default(),
		ResyncInterval:  5 * time.Minute,
	}
}

// Reconciler compares desired grants with backend RBAC objects.
type Reconciler struct {
	db      *store.DB
	factory BackendFactory
	opts    Options
}

// New constructs a reconciler.
func New(db *store.DB, factory BackendFactory, opts Options) *Reconciler {
	defaults := defaultOptions()
	if opts.RetryDelay == 0 {
		opts.RetryDelay = defaults.RetryDelay
	}
	if opts.MaxRetryDelay == 0 {
		opts.MaxRetryDelay = defaults.MaxRetryDelay
	}
	if opts.ConflictRetries == 0 {
		opts.ConflictRetries = defaults.ConflictRetries
	}
	if opts.Logger == nil {
		opts.Logger = defaults.Logger
	}
	if opts.ResyncInterval == 0 {
		opts.ResyncInterval = defaults.ResyncInterval
	}
	return &Reconciler{db: db, factory: factory, opts: opts}
}

// ReconcileAll converges every cluster.
func (r *Reconciler) ReconcileAll(ctx context.Context) error {
	clusters, err := r.db.ListClusters(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for i := range clusters {
		if err := r.ReconcileCluster(ctx, clusters[i].ID); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", clusters[i].Name, err))
		}
	}
	return errors.Join(errs...)
}

// ReconcileCluster converges one cluster.
func (r *Reconciler) ReconcileCluster(ctx context.Context, id uuid.UUID) error {
	cluster, err := r.db.GetCluster(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	}

	if cluster.ValidationState != store.ValidationReady {
		r.setStatus(ctx, cluster.ID, store.RBACPending, "cluster is not ready")
		return nil
	}

	grants, err := r.db.ListClusterGrants(ctx, cluster.ID)
	if err != nil {
		r.setStatus(ctx, cluster.ID, store.RBACDegraded, err.Error())
		return err
	}
	if cluster.Disabled {
		grants = nil
	}
	if cluster.AccessMode == store.AccessModeLocal && r.opts.Local.RolePrefix == "" {
		// Without the chart's local names the reconciler would write to the shared
		// k8s-access:* roles another platform may own. Refuse instead.
		r.setStatus(ctx, cluster.ID, store.RBACDegraded, "local cluster naming is not configured")
		return errors.New("local cluster naming is not configured")
	}

	backend, err := r.factory.ForCluster(ctx, cluster)
	if err != nil {
		r.setStatus(ctx, cluster.ID, store.RBACDegraded, err.Error())
		return err
	}
	if !cluster.Disabled {
		if err := backend.VerifyProfiles(ctx); err != nil {
			r.setStatus(ctx, cluster.ID, store.RBACDegraded, err.Error())
			return err
		}
	}

	desired := desiredObjects(cluster, grants, r.opts.Local)
	if err := r.apply(ctx, backend, desired); err != nil {
		r.setStatus(ctx, cluster.ID, store.RBACDegraded, err.Error())
		return err
	}
	r.setStatus(ctx, cluster.ID, store.RBACApplied, "")
	return nil
}

// CleanupCluster removes every managed binding before a cluster row is deleted.
// Callers should invoke it while the row and provisioner credentials still exist.
func (r *Reconciler) CleanupCluster(ctx context.Context, id uuid.UUID) error {
	cluster, err := r.db.GetCluster(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	}
	backend, err := r.factory.ForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	existing, err := backend.ListManaged(ctx)
	if err != nil {
		return err
	}
	sort.Slice(existing, func(i, j int) bool { return objectKey(existing[i]) < objectKey(existing[j]) })
	for _, object := range existing {
		if err := backend.Delete(ctx, object); err != nil {
			return fmt.Errorf("delete %s %s/%s: %w", object.Kind, object.Namespace, object.Name, err)
		}
	}
	r.setStatus(ctx, cluster.ID, store.RBACApplied, "cleanup complete")
	return nil
}

func (r *Reconciler) setStatus(ctx context.Context, id uuid.UUID, state store.RBACState, message string) {
	if err := r.db.SetClusterRBACStatus(ctx, id, state, message); err != nil {
		r.opts.Logger.Warn("set cluster RBAC status failed", "cluster_id", id, "error", err)
	}
}

func (r *Reconciler) apply(ctx context.Context, backend Backend, desired map[string]Object) error {
	existingList, err := backend.ListManaged(ctx)
	if err != nil {
		return fmt.Errorf("list managed objects: %w", err)
	}
	existing := make(map[string]Object, len(existingList))
	for _, object := range existingList {
		existing[objectKey(object)] = object
	}

	var errs []error
	for _, key := range sortedKeys(desired) {
		want := desired[key]
		current, ok := existing[key]
		if ok && objectMatches(current, want) {
			continue
		}
		// Kubernetes forbids changing a binding's roleRef, so the only way
		// to switch an existing binding to another role is delete and recreate.
		if ok && current.RoleRef != want.RoleRef {
			if err := backend.Delete(ctx, current); err != nil {
				errs = append(errs, fmt.Errorf("delete for roleRef change %s %s/%s: %w", current.Kind, current.Namespace, current.Name, err))
				continue
			}
			ok = false
		}
		if err := r.put(ctx, backend, want, ok); err != nil {
			if !ok && want.Kind == "RoleBinding" && errors.Is(err, ErrNotFound) {
				err = fmt.Errorf("namespace %q does not exist", want.Namespace)
			}
			errs = append(errs, fmt.Errorf("apply %s %s/%s: %w", want.Kind, want.Namespace, want.Name, err))
		}
	}

	for _, key := range sortedKeys(existing) {
		object := existing[key]
		if _, ok := desired[key]; ok {
			continue
		}
		// Bindings the reconciler creates always reference a ClusterRole. A
		// managed binding that references a namespaced Role (the bootstrap
		// log-reader RoleBinding) is not ours to prune.
		if object.RoleRef.Kind == "Role" {
			continue
		}
		if err := backend.Delete(ctx, object); err != nil {
			errs = append(errs, fmt.Errorf("delete stale %s %s/%s: %w", object.Kind, object.Namespace, object.Name, err))
		}
	}
	return errors.Join(errs...)
}

func (r *Reconciler) put(ctx context.Context, backend Backend, want Object, exists bool) error {
	var err error
	for attempt := 0; attempt <= r.opts.ConflictRetries; attempt++ {
		if exists {
			err = backend.Update(ctx, want)
		} else {
			err = backend.Create(ctx, want)
		}
		if err == nil {
			return nil
		}
		if !errors.Is(err, ErrConflict) {
			return err
		}

		_, getErr := backend.Get(ctx, want.Kind, want.Namespace, want.Name)
		switch {
		case getErr == nil:
			exists = true
		case errors.Is(getErr, ErrNotFound):
			exists = false
		default:
			return getErr
		}
		if attempt < r.opts.ConflictRetries {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt+1) * 50 * time.Millisecond):
			}
		}
	}
	return err
}

func desiredObjects(cluster *store.Cluster, grants []store.ClusterGrant, local LocalNaming) map[string]Object {
	desired := make(map[string]Object)
	naming, isLocal := localNamingFor(cluster, Options{Local: local})
	for _, grant := range grants {
		if grant.Profile == store.ProfileSkills {
			// Skills is a console-only profile with no backend RBAC.
			continue
		}
		if grant.Profile == store.ProfileMCP {
			// MCP is a console-only profile with no backend RBAC.
			continue
		}
		profile := string(grant.Profile)
		if profile == "" {
			continue
		}
		clusterWide := grant.Profile == store.ProfileClusterAdmin || contains(grant.Namespaces, "*")
		if clusterWide {
			object := bindingObject(cluster, grant, "", "ClusterRoleBinding", naming, isLocal)
			desired[objectKey(object)] = object
			continue
		}
		for _, namespace := range grant.Namespaces {
			if strings.TrimSpace(namespace) == "" {
				continue
			}
			object := bindingObject(cluster, grant, namespace, "RoleBinding", naming, isLocal)
			desired[objectKey(object)] = object
		}
	}
	return desired
}

// bindingObject builds one grant binding. Remote clusters keep the shared
// k8s-access names and the "k8s-access" managed-by label. Local clusters use the
// installation's own prefix and the local managed-by value plus owner labels,
// so another platform on the same host cluster never lists or deletes them.
func bindingObject(cluster *store.Cluster, grant store.ClusterGrant, namespace, kind string, local LocalNaming, isLocal bool) Object {
	hash := groupHash(grant.GroupName)
	profile := string(grant.Profile)
	var name, roleName string
	labels := map[string]string{
		"k8s-access.io/group-hash": hash,
		"k8s-access.io/profile":    profile,
	}
	if isLocal {
		name = local.BindingPrefix + hash + "-" + profile
		roleName = local.RolePrefix + profile
		labels[managedByLabel] = bootstrap.LocalManagedBy
		labels[bootstrap.LocalOwnerLabel] = local.Owner
		labels[bootstrap.LocalNamespaceLabel] = local.Namespace
	} else {
		name = "k8s-access-" + hash + "-" + profile
		roleName = "k8s-access:" + profile
		labels[managedByLabel] = "k8s-access"
	}
	return Object{
		Kind:      kind,
		Namespace: namespace,
		Name:      name,
		Labels:    labels,
		RoleRef: RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     "ClusterRole",
			Name:     roleName,
		},
		Subjects: []Subject{{
			Kind:     "Group",
			APIGroup: "rbac.authorization.k8s.io",
			Name:     "k8s-access:" + grant.GroupName,
		}},
	}
}

func groupHash(group string) string {
	sum := sha256.Sum256([]byte(group))
	return hex.EncodeToString(sum[:])[:10]
}

func objectKey(object Object) string {
	return object.Kind + "\x00" + object.Namespace + "\x00" + object.Name
}

func objectMatches(existing, desired Object) bool {
	if existing.RoleRef != desired.RoleRef {
		return false
	}
	for name, value := range desired.Labels {
		if existing.Labels[name] != value {
			return false
		}
	}
	return subjectsEqual(existing.Subjects, desired.Subjects)
}

func subjectsEqual(first, second []Subject) bool {
	if len(first) != len(second) {
		return false
	}
	a := append([]Subject(nil), first...)
	b := append([]Subject(nil), second...)
	sort.Slice(a, func(i, j int) bool { return subjectKey(a[i]) < subjectKey(a[j]) })
	sort.Slice(b, func(i, j int) bool { return subjectKey(b[i]) < subjectKey(b[j]) })
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func subjectKey(subject Subject) string {
	return subject.Kind + "\x00" + subject.APIGroup + "\x00" + subject.Namespace + "\x00" + subject.Name
}

func sortedKeys(objects map[string]Object) []string {
	keys := make([]string, 0, len(objects))
	for key := range objects {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func nextDelay(current, max time.Duration) time.Duration {
	next := current * 2
	if next > max {
		return max
	}
	return next
}

// Run reconciles on startup, on relevant notifications, and on retry timeouts.
func (r *Reconciler) Run(ctx context.Context) error {
	events := make(chan struct{}, 1)
	go r.watch(ctx, events)

	delay := r.opts.RetryDelay
	for {
		err := r.ReconcileAll(ctx)
		if err == nil {
			delay = r.opts.RetryDelay
		}

		var retry <-chan time.Time
		if err != nil {
			r.opts.Logger.Warn("RBAC reconcile failed", "error", err)
			retry = time.After(delay)
			delay = nextDelay(delay, r.opts.MaxRetryDelay)
		}
		var resync <-chan time.Time
		if r.opts.ResyncInterval > 0 {
			resync = time.After(r.opts.ResyncInterval)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-events:
		case <-retry:
		case <-resync:
			r.opts.Logger.Debug("RBAC periodic resync")
		}
	}
}

func (r *Reconciler) watch(ctx context.Context, events chan<- struct{}) {
	for {
		err := r.listenOnce(ctx, events)
		if ctx.Err() != nil {
			return
		}
		r.opts.Logger.Warn("RBAC listener disconnected", "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
		select {
		case events <- struct{}{}:
		default:
		}
	}
}

func (r *Reconciler) listenOnce(ctx context.Context, events chan<- struct{}) error {
	conn, err := r.db.Pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	var schema string
	if err := conn.QueryRow(ctx, "SELECT current_schema()").Scan(&schema); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, "LISTEN k8s_access_changes"); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, "SELECT set_config('application_name', 'k8s-access-reconciler', false)"); err != nil {
		return err
	}

	for {
		notification, err := conn.Conn().WaitForNotification(ctx)
		if err != nil {
			return err
		}
		parts := strings.SplitN(notification.Payload, ":", 4)
		if len(parts) < 3 || parts[0] != schema {
			continue
		}
		switch parts[1] {
		case "clusters", "policies", "groups":
			select {
			case events <- struct{}{}:
			default:
			}
		}
	}
}
