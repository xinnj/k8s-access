package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
)

func TestPersistBootstrapResultStoresDirectCA(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name:       "persist-direct",
		AccessMode: store.AccessModeDirect,
		DirectURL:  strptr("https://api.example:6443"),
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if err := db.PersistBootstrapResult(ctx, cluster.ID, "prov-enc", "imp-enc", "ca-enc"); err != nil {
		t.Fatalf("PersistBootstrapResult: %v", err)
	}

	updated, err := db.GetCluster(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetCluster: %v", err)
	}
	if updated.ValidationState != store.ValidationReady {
		t.Fatalf("validation state = %q, want Ready", updated.ValidationState)
	}
	if updated.DirectCAEnc == nil || *updated.DirectCAEnc != "ca-enc" {
		t.Fatalf("direct CA = %v", updated.DirectCAEnc)
	}
	provisioner, err := db.GetProvisionerCreds(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetProvisionerCreds: %v", err)
	}
	if provisioner.TokenEnc != "prov-enc" || provisioner.CAEnc != "ca-enc" {
		t.Fatalf("provisioner creds = %+v", provisioner)
	}
	impersonator, err := db.GetImpersonatorCreds(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetImpersonatorCreds: %v", err)
	}
	if impersonator.TokenEnc != "imp-enc" || impersonator.CAEnc != "ca-enc" {
		t.Fatalf("impersonator creds = %+v", impersonator)
	}
}

func TestPersistBootstrapResultResetsRBACStatus(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name:       "persist-rbac",
		AccessMode: store.AccessModeDirect,
		DirectURL:  strptr("https://api.example:6443"),
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if err := db.SetClusterRBACStatus(ctx, cluster.ID, store.RBACDegraded, "old error"); err != nil {
		t.Fatalf("SetClusterRBACStatus: %v", err)
	}
	if err := db.PersistBootstrapResult(ctx, cluster.ID, "prov-enc", "imp-enc", "ca-enc"); err != nil {
		t.Fatalf("PersistBootstrapResult: %v", err)
	}

	updated, err := db.GetCluster(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetCluster: %v", err)
	}
	if updated.RBACState != store.RBACPending {
		t.Errorf("rbac state = %q, want Pending", updated.RBACState)
	}
	if updated.RBACMessage != "" {
		t.Errorf("rbac message = %q, want empty", updated.RBACMessage)
	}
	if updated.RBACSyncedAt != nil {
		t.Errorf("rbac synced at = %v, want nil", updated.RBACSyncedAt)
	}
}

func TestPersistBootstrapResultLeavesTunnelDirectCAEmpty(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name:       "persist-tunnel",
		AccessMode: store.AccessModeTunnel,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if err := db.PersistBootstrapResult(ctx, cluster.ID, "prov-enc", "imp-enc", "ca-enc"); err != nil {
		t.Fatalf("PersistBootstrapResult: %v", err)
	}

	updated, err := db.GetCluster(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetCluster: %v", err)
	}
	if updated.ValidationState != store.ValidationReady {
		t.Fatalf("validation state = %q, want Ready", updated.ValidationState)
	}
	if updated.DirectCAEnc != nil {
		t.Fatalf("tunnel direct CA = %v, want nil", updated.DirectCAEnc)
	}
}

func TestPersistBootstrapResultNotFound(t *testing.T) {
	db := testDB(t)
	err := db.PersistBootstrapResult(context.Background(), uuid.New(), "prov", "imp", "ca")
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("PersistBootstrapResult = %v, want ErrNotFound", err)
	}
}

func TestUpdateClusterConnectionOnlyForNonReadyDirect(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name:       "edit-direct",
		AccessMode: store.AccessModeDirect,
		DirectURL:  strptr("https://old.example:6443"),
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if err := db.UpdateClusterConnection(ctx, cluster.ID, "https://new.example:6443", "new.example"); err != nil {
		t.Fatalf("UpdateClusterConnection: %v", err)
	}
	updated, err := db.GetCluster(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetCluster: %v", err)
	}
	if updated.DirectURL == nil || *updated.DirectURL != "https://new.example:6443" {
		t.Fatalf("direct URL = %v", updated.DirectURL)
	}
	if updated.TLSServerName == nil || *updated.TLSServerName != "new.example" {
		t.Fatalf("TLS server name = %v", updated.TLSServerName)
	}

	if err := db.SetClusterValidationState(ctx, cluster.ID, store.ValidationReady); err != nil {
		t.Fatalf("SetClusterValidationState: %v", err)
	}
	if err := db.UpdateClusterConnection(ctx, cluster.ID, "https://ready.example:6443", ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("UpdateClusterConnection on Ready = %v, want ErrNotFound", err)
	}
}
