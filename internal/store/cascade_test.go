package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/xinnj/k8s-access/internal/store"
)

func TestDeleteClusterCascadesDependentRows(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	group, err := db.CreateGroup(ctx, "cascade")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "cascade", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if err := db.PutProvisionerCreds(ctx, cluster.ID, "token", "ca"); err != nil {
		t.Fatalf("PutProvisionerCreds: %v", err)
	}
	if err := db.PutImpersonatorCreds(ctx, cluster.ID, "token", "ca"); err != nil {
		t.Fatalf("PutImpersonatorCreds: %v", err)
	}
	policy, err := db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: group.ID, ClusterID: cluster.ID, Profile: store.ProfileRead,
	})
	if err != nil {
		t.Fatalf("PutPolicy: %v", err)
	}
	user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "cascade-cluster@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	config, err := db.CreateKubeconfig(ctx, store.CreateKubeconfigParams{
		UserID: user.ID, ClusterID: cluster.ID, TokenHash: "cascade-cluster-hash",
		TokenEnc: "encrypted", Label: "laptop",
	})
	if err != nil {
		t.Fatalf("CreateKubeconfig: %v", err)
	}

	if err := db.DeleteCluster(ctx, cluster.ID); err != nil {
		t.Fatalf("DeleteCluster: %v", err)
	}

	if _, err := db.GetProvisionerCreds(ctx, cluster.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("provisioner creds after delete = %v, want ErrNotFound", err)
	}
	if _, err := db.GetImpersonatorCreds(ctx, cluster.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("impersonator creds after delete = %v, want ErrNotFound", err)
	}
	if _, err := db.GetPolicy(ctx, policy.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("policy after delete = %v, want ErrNotFound", err)
	}
	if _, err := db.GetKubeconfigForUser(ctx, config.ID, user.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("kubeconfig after cluster delete = %v, want ErrNotFound", err)
	}
}

func TestDeleteUserCascadesIdentityKubeconfigsAndSessions(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "cascade-user@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	identity, err := db.CreateIdentity(ctx, user.ID, "https://idp.example/realms/main", "cascade")
	if err != nil {
		t.Fatalf("CreateIdentity: %v", err)
	}
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "cascade-user-cluster", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	config, err := db.CreateKubeconfig(ctx, store.CreateKubeconfigParams{
		UserID: user.ID, ClusterID: cluster.ID, TokenHash: "cascade-kubeconfig",
		TokenEnc: "encrypted", Label: "laptop",
	})
	if err != nil {
		t.Fatalf("CreateKubeconfig: %v", err)
	}
	session, err := db.CreateSession(ctx, user.ID, "cascade-session", "local", time.Now().UTC().Add(time.Hour), false)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	if _, err := db.Pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, user.ID); err != nil {
		t.Fatalf("delete user: %v", err)
	}

	if _, err := db.GetIdentityForUser(ctx, user.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("identity after delete = %v, want ErrNotFound", err)
	}
	if _, err := db.GetKubeconfigByHash(ctx, config.TokenHash); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("kubeconfig after delete = %v, want ErrNotFound", err)
	}
	if _, err := db.GetSessionByHash(ctx, session.TokenHash); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("session after delete = %v, want ErrNotFound", err)
	}
	if _, err := db.GetUserByIdentity(ctx, identity.Issuer, identity.Subject); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("identity lookup after delete = %v, want ErrNotFound", err)
	}
}
