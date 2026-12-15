package managedpostgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/pgarchive"
	"github.com/onebox-faas/faas/pkg/pgexport"
	"github.com/onebox-faas/faas/pkg/pgextension"
)

type verificationFixtureProvider struct{ *fakeProvider }

func (*verificationFixtureProvider) ExportDatabase(context.Context, string, int, io.Writer) (pgexport.Source, error) {
	return pgexport.Source{}, ErrUnsupported
}

func (*verificationFixtureProvider) ImportArchive(context.Context, string, string, pgarchive.Manifest, io.Reader) (ImportStatus, error) {
	return ImportStatus{}, ErrUnsupported
}

func TestBackupVerificationTargetPreservesSourceAndArchivedMajor(t *testing.T) {
	provider := &verificationFixtureProvider{&fakeProvider{capabilities: testCapabilities(), provisionStatus: ProviderStatusReady, deleteDone: true}}
	registry, err := NewRegistry(Config{
		DefaultRegion: "us-east-1", MaxDatabasesPerAccount: 2, Defaults: map[string]string{"us-east-1": "test-native"},
		Backends: []BackendConfig{{ID: "test-native", Driver: "firecracker", Region: "us-east-1", Namespace: "test"}},
	}, func(string) string { return "" }, map[string]Factory{
		"firecracker": func(BackendConfig, func(string) string) (Provider, error) { return provider, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	store := NewMemoryStore()
	service := testService(t, registry, store)
	const account, organization = "account-a", "org-a"
	ctx := WithOwnership(t.Context(), organization, organization)
	sourceSpec := testSpec()
	sourceSpec.StorageLimitBytes = 50 << 30
	source, err := service.Create(ctx, CreateRequest{AccountID: account, Name: "orders", Spec: sourceSpec})
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.NewSHA1(uuid.NameSpaceOID, []byte("verify-archive")).String()
	digest := sha256.Sum256([]byte("PGDMP"))
	manifest := pgarchive.Manifest{
		Source:    pgexport.Source{Major: 16, DatabaseBytes: 45 << 30, CapturedAt: time.Now().UTC(), Extensions: []pgextension.Installed{}},
		SizeBytes: 5, SHA256: hex.EncodeToString(digest[:]),
	}
	oversized := manifest
	oversized.DatabaseBytes = 50 << 30
	if ready, err := service.EnsureBackupVerificationTarget(ctx, account, source.ID, id, oversized); ready || !errors.Is(err, ErrBackupVerificationTargetTooSmall) {
		t.Fatalf("target for oversized source ready=%v err=%v", ready, err)
	}
	for range 2 {
		if ready, err := service.EnsureBackupVerificationTarget(ctx, account, source.ID, id, manifest); err != nil || !ready {
			t.Fatalf("temporary target ready=%v err=%v", ready, err)
		}
	}
	target, err := store.Get(ctx, account, id)
	if err != nil || target.Spec.PostgresMajor != 16 || target.OrgID != organization || target.Spec.StorageLimitBytes != 100<<30 ||
		target.ProviderResourceID == source.ProviderResourceID || provider.provisionCalls != 2 || provider.restoreCalls != 0 {
		t.Fatalf("unexpected target %+v err=%v", target, err)
	}
	visible, err := service.List(ctx, account)
	if err != nil || len(visible) != 1 || visible[0].ID != source.ID || visible[0].Spec.PostgresMajor != 17 {
		t.Fatalf("customer database list = %+v (%v)", visible, err)
	}
	foreign := WithOwnership(t.Context(), "other-org", "other-org")
	_, _ = service.DeleteBackupVerificationTarget(foreign, account, id)
	if provider.deleteCalls != 0 {
		t.Fatal("cleanup deleted a target under another organization")
	}
	if _, err := service.DeleteBackupVerificationTarget(ctx, account, source.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("cleanup accepted the source database: %v", err)
	}
	if done, err := service.DeleteBackupVerificationTarget(ctx, account, id); err != nil || !done {
		t.Fatalf("cleanup done=%v err=%v", done, err)
	}
}
