package fcvm

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
)

func TestExecutionTemplatePrivatePublicationCannotOverwriteOrEscape(t *testing.T) {
	v, canonical, native := nativeSnapshotTreesFixture(t)
	key := state.SnapshotCaptureMemKey(uuid.Nil.String(), "", uuid.NewString())
	backend, err := v.executionTemplateStorage(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := backend.(storage.LocalPathResolver); ok {
		t.Fatal("private producer exposed the shared local-path shortcut")
	}
	if err := backend.Put(t.Context(), key, strings.NewReader("pristine")); err != nil {
		t.Fatal(err)
	}
	if err := backend.Put(t.Context(), key, strings.NewReader("replacement")); !errors.Is(err, storage.ErrArtifactExists) {
		t.Fatalf("overwrote an exclusive artifact: %v", err)
	}
	other := state.SnapshotCaptureMemKey(uuid.Nil.String(), "", uuid.NewString())
	if err := backend.Put(t.Context(), other, strings.NewReader("foreign")); !errors.Is(err, storage.ErrInvalidKey) {
		t.Fatal("capture writer escaped its own namespace")
	}
	if _, err := canonical.Get(t.Context(), key); !storage.IsNotFound(err) {
		t.Fatal("template escaped into the shared writable store")
	}
	reader, err := native.Get(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	_ = reader.Close()
	m := &Manager{vmm: v}
	if err := m.RetireNativeRuntimeSnapshotObject(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if _, err := native.Get(t.Context(), key); !storage.IsNotFound(err) {
		t.Fatal("manager did not forward private artifact retirement")
	}
}

// adr: 171
// A snapshot drive paired with its app layer for delta storage (#7339) is
// published into the template's private tree as the complete drive.
func TestExecutionTemplatePublicationStoresDeltaPairedDriveWhole(t *testing.T) {
	v, _, native := nativeSnapshotTreesFixture(t)
	mem := state.SnapshotCaptureMemKey(uuid.Nil.String(), "", uuid.NewString())
	backend, err := v.executionTemplateStorage(t.Context(), mem)
	if err != nil {
		t.Fatal(err)
	}
	drivePath := filepath.Join(t.TempDir(), "drive.ext4")
	if err := os.WriteFile(drivePath, []byte("complete drive bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(drivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	driveKey := state.SnapshotDriveKey(state.Snapshot{StorageKey: mem})
	if err := backend.Put(t.Context(), driveKey, storage.WithDriveDeltaBase(f, "layers/app.ext4")); err != nil {
		t.Fatalf("delta-paired drive refused: %v", err)
	}
	reader, err := native.Get(t.Context(), driveKey)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	got, err := io.ReadAll(reader)
	if err != nil || string(got) != "complete drive bytes" {
		t.Fatalf("stored drive = %q, %v; want the complete drive", got, err)
	}
}

// ADR-171 amendment 2: the legacy producer writes only the private native
// tree, so a remote shared backend (production S3) no longer refuses it.
func TestExecutionTemplateLegacyProducerAcceptsRemoteSharedBackend(t *testing.T) {
	v, canonical, native := nativeSnapshotTreesFixture(t)
	if v.nativeRecovery != nil {
		t.Fatal("fixture must exercise the legacy producer")
	}
	t.Setenv("FAAS_STORAGE_BACKEND", "s3")
	key := state.SnapshotCaptureMemKey(uuid.Nil.String(), "", uuid.NewString())
	backend, err := v.executionTemplateStorage(t.Context(), key)
	if err != nil {
		t.Fatalf("remote shared backend refused the node-local template: %v", err)
	}
	if err := backend.Put(t.Context(), key, strings.NewReader("pristine")); err != nil {
		t.Fatal(err)
	}
	if _, err := canonical.Get(t.Context(), key); !storage.IsNotFound(err) {
		t.Fatal("template escaped into the shared store")
	}
	reader, err := native.Get(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	_ = reader.Close()
}
