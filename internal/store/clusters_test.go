package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/xinnj/k8s-access/internal/store"
)

func strptr(value string) *string { return &value }

func TestCreateTunnelCluster(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name:              "Alpha",
		AccessMode:        store.AccessModeTunnel,
		TunnelHost:        strptr("tunnel.example.com"),
		TunnelPrefixEnc:   strptr("enc-prefix"),
		TunnelUser:        strptr("tunnel"),
		TunnelPasswordEnc: strptr("enc-password"),
		TunnelCAEnc:       strptr("enc-ca"),
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if cluster.Name != "alpha" {
		t.Fatalf("cluster name = %q, want alpha", cluster.Name)
	}
	if cluster.AccessMode != store.AccessModeTunnel {
		t.Fatalf("access mode = %q, want tunnel", cluster.AccessMode)
	}
	if cluster.Disabled {
		t.Fatal("new cluster is disabled")
	}
	if cluster.ValidationState != store.ValidationPending {
		t.Fatalf("validation state = %q, want Pending", cluster.ValidationState)
	}
	if cluster.TunnelHost == nil || *cluster.TunnelHost != "tunnel.example.com" {
		t.Fatalf("TunnelHost = %v", cluster.TunnelHost)
	}

	byName, err := db.GetClusterByName(ctx, "ALPHA")
	if err != nil {
		t.Fatalf("GetClusterByName: %v", err)
	}
	if byName.ID != cluster.ID {
		t.Fatalf("GetClusterByName ID = %s, want %s", byName.ID, cluster.ID)
	}

	byID, err := db.GetCluster(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetCluster: %v", err)
	}
	if byID.Name != "alpha" {
		t.Fatalf("GetCluster name = %q, want alpha", byID.Name)
	}
}

func TestCreateDirectCluster(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name:          "beta",
		AccessMode:    store.AccessModeDirect,
		DirectURL:     strptr("https://api.beta.example:6443"),
		DirectCAEnc:   strptr("enc-ca"),
		TLSServerName: strptr("api.beta.example"),
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if cluster.AccessMode != store.AccessModeDirect {
		t.Fatalf("access mode = %q, want direct", cluster.AccessMode)
	}
	if cluster.DirectURL == nil || *cluster.DirectURL != "https://api.beta.example:6443" {
		t.Fatalf("DirectURL = %v", cluster.DirectURL)
	}
}

func TestClusterNameIsUnique(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	if _, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "gamma", AccessMode: store.AccessModeDirect,
	}); err != nil {
		t.Fatalf("first CreateCluster: %v", err)
	}
	if _, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "GAMMA", AccessMode: store.AccessModeDirect,
	}); err == nil {
		t.Fatal("second CreateCluster with the same name succeeded")
	}
}

func TestClusterStateUpdates(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "delta", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if err := db.SetClusterDisabled(ctx, cluster.ID, true); err != nil {
		t.Fatalf("SetClusterDisabled: %v", err)
	}
	if err := db.SetClusterValidationState(ctx, cluster.ID, store.ValidationReady); err != nil {
		t.Fatalf("SetClusterValidationState: %v", err)
	}

	updated, err := db.GetCluster(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetCluster: %v", err)
	}
	if !updated.Disabled {
		t.Fatal("cluster is not disabled")
	}
	if updated.ValidationState != store.ValidationReady {
		t.Fatalf("validation state = %q, want Ready", updated.ValidationState)
	}
}

func TestClusterCredentials(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "creds", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if _, err := db.GetProvisionerCreds(ctx, cluster.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetProvisionerCreds before write = %v, want ErrNotFound", err)
	}
	if err := db.PutProvisionerCreds(ctx, cluster.ID, "token-1", "ca-1"); err != nil {
		t.Fatalf("PutProvisionerCreds: %v", err)
	}
	provisioner, err := db.GetProvisionerCreds(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetProvisionerCreds: %v", err)
	}
	if provisioner.TokenEnc != "token-1" || provisioner.CAEnc != "ca-1" {
		t.Fatalf("provisioner creds = %+v", provisioner)
	}

	if err := db.PutImpersonatorCreds(ctx, cluster.ID, "token-2", "ca-2"); err != nil {
		t.Fatalf("PutImpersonatorCreds: %v", err)
	}
	impersonator, err := db.GetImpersonatorCreds(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetImpersonatorCreds: %v", err)
	}
	if impersonator.TokenEnc != "token-2" || impersonator.CAEnc != "ca-2" {
		t.Fatalf("impersonator creds = %+v", impersonator)
	}

	if err := db.PutProvisionerCreds(ctx, cluster.ID, "token-3", "ca-3"); err != nil {
		t.Fatalf("update PutProvisionerCreds: %v", err)
	}
	provisioner, err = db.GetProvisionerCreds(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetProvisionerCreds after update: %v", err)
	}
	if provisioner.TokenEnc != "token-3" || provisioner.CAEnc != "ca-3" {
		t.Fatalf("updated provisioner creds = %+v", provisioner)
	}
}

func TestListClustersIsSorted(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	for _, name := range []string{"zulu", "alpha", "mike"} {
		if _, err := db.CreateCluster(ctx, store.CreateClusterParams{
			Name: name, AccessMode: store.AccessModeDirect,
		}); err != nil {
			t.Fatalf("CreateCluster(%s): %v", name, err)
		}
	}

	clusters, err := db.ListClusters(ctx)
	if err != nil {
		t.Fatalf("ListClusters: %v", err)
	}
	if len(clusters) != 3 {
		t.Fatalf("ListClusters returned %d clusters, want 3", len(clusters))
	}
	for i, want := range []string{"alpha", "mike", "zulu"} {
		if clusters[i].Name != want {
			t.Fatalf("clusters[%d].Name = %q, want %q", i, clusters[i].Name, want)
		}
	}
}

func TestClusterRBACStatus(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "rbac-status", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if cluster.RBACState != store.RBACPending {
		t.Fatalf("initial RBAC state = %q, want Pending", cluster.RBACState)
	}

	if err := db.SetClusterRBACStatus(ctx, cluster.ID, store.RBACDegraded, "backend unreachable"); err != nil {
		t.Fatalf("SetClusterRBACStatus: %v", err)
	}
	updated, err := db.GetCluster(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetCluster: %v", err)
	}
	if updated.RBACState != store.RBACDegraded || updated.RBACMessage != "backend unreachable" {
		t.Fatalf("RBAC status = %q/%q", updated.RBACState, updated.RBACMessage)
	}
	if updated.RBACSyncedAt == nil {
		t.Fatal("RBAC synced timestamp was not set")
	}

	if err := db.SetClusterRBACStatus(ctx, cluster.ID, store.RBACApplied, ""); err != nil {
		t.Fatalf("SetClusterRBACStatus applied: %v", err)
	}
	updated, err = db.GetCluster(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetCluster: %v", err)
	}
	if updated.RBACState != store.RBACApplied || updated.RBACMessage != "" {
		t.Fatalf("RBAC status after applied = %q/%q", updated.RBACState, updated.RBACMessage)
	}
}

func TestUpdateClusterConfig(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "update-config", AccessMode: store.AccessModeDirect,
		DirectURL: strptr("https://old.example:6443"),
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	updated, err := db.UpdateClusterConfig(ctx, cluster.ID, store.CreateClusterParams{
		Name:          "update-config-renamed",
		AccessMode:    store.AccessModeDirect,
		DirectURL:     strptr("https://new.example:6443"),
		TLSServerName: strptr("new.example"),
	})
	if err != nil {
		t.Fatalf("UpdateClusterConfig: %v", err)
	}
	if updated.Name != "update-config-renamed" || updated.DirectURL == nil || *updated.DirectURL != "https://new.example:6443" {
		t.Fatalf("updated cluster = %+v", updated)
	}
	if updated.TLSServerName == nil || *updated.TLSServerName != "new.example" {
		t.Fatalf("server name = %v", updated.TLSServerName)
	}
}
