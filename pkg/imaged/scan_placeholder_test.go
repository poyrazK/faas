package imaged

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/rootfs"
)

// H10-103: every verified staging attempt used to replace the shared scan
// sidecar with a 9999 refusal before deciding anything. A stage that failed
// before rebuilding (an unreachable registry, a deferred child base) left the
// refusal on unchanged bytes, and vmmd refused every cold boot on that base
// until a later stage rewrote it: 503 scan_critical on production-us
// 2026-10-16 10:02-11:14 UTC. Only an actual rebuild may invalidate it.
func TestVerifiedBaseFailureBeforeRebuildKeepsScanSidecar(t *testing.T) {
	h, _, puller, _, ref := verifiedBaseFixture(t, "complete")
	h.WithGrypeRun(func(context.Context, string) (*ScanResult, error) { return producedScanResult(t, false), nil })
	be, err := h.storageFor()
	if err != nil {
		t.Fatal(err)
	}
	const key, digestKey = "base/verified.ext4", "base/verified.digest"
	if _, err := h.EnsureBaseExt4(t.Context(), ref, key, digestKey, "", "", ""); err != nil {
		t.Fatalf("first stage: %v", err)
	}
	before := readBaseScanCompatibility(t, be, key)
	if before.Findings[SeverityCritical] == 9999 || before.ScannedAt.IsZero() {
		t.Fatalf("fixture: first stage must leave a complete sidecar, got %+v", before)
	}

	// A new guest-init defeats reuse, as on a release upgrade, and the
	// registry is unreachable, so the stage fails before any rebuild.
	if err := os.WriteFile(h.guestInitPath, []byte("NEWER INIT"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The upgraded imaged starts after the old release published the base.
	h.servingSince = time.Now().UTC()
	puller.resolveErr = errors.New("registry unreachable")
	if _, err := h.EnsureBaseExt4(t.Context(), ref, key, digestKey, "", "", ""); err == nil {
		t.Fatal("stage with an unreachable registry succeeded")
	}
	if after := readBaseScanCompatibility(t, be, key); !reflect.DeepEqual(before, after) {
		t.Fatalf("failed stage replaced the sidecar of unchanged bytes:\nbefore %+v\nafter  %+v", before, after)
	}
}

// mkfsHookRunner is a recordingRunner that calls onMkfs before it writes the
// image, then fails the build with err when set.
type mkfsHookRunner struct {
	recordingRunner
	onMkfs func()
	err    error
}

func (r *mkfsHookRunner) Run(ctx context.Context, argv []string) error {
	if r.onMkfs != nil {
		r.onMkfs()
	}
	if r.err != nil {
		return r.err
	}
	return r.recordingRunner.Run(ctx, argv)
}

// rc.415 (bhs-2, 2026-12-20): a new guest-init rebuilt the agent base, and
// the refusal written before the build refused every sandbox session on the
// node for the ~17 min build. The stored base keeps the scanned bytes until
// the Put, so the refusal goes in only right before it.
func TestVerifiedBaseRebuildKeepsScanSidecarUntilPublish(t *testing.T) {
	h, _, _, _, ref := verifiedBaseFixture(t, "complete")
	h.WithGrypeRun(func(context.Context, string) (*ScanResult, error) { return producedScanResult(t, false), nil })
	be, err := h.storageFor()
	if err != nil {
		t.Fatal(err)
	}
	const key, digestKey = "base/verified.ext4", "base/verified.digest"
	if _, err := h.EnsureBaseExt4(t.Context(), ref, key, digestKey, "", "", ""); err != nil {
		t.Fatalf("first stage: %v", err)
	}
	before := readBaseScanCompatibility(t, be, key)
	if before.Findings[SeverityCritical] == 9999 || before.ScannedAt.IsZero() {
		t.Fatalf("fixture: first stage must leave a complete sidecar, got %+v", before)
	}
	// A new guest-init defeats reuse, as on a release upgrade.
	if err := os.WriteFile(h.guestInitPath, []byte("NEWER INIT"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.servingSince = time.Now().UTC()

	// A build that fails in mkfs leaves the scanned bytes and their sidecar.
	failing := &mkfsHookRunner{err: errors.New("mkfs: no space left on device")}
	h.builder = rootfs.NewBuilder(failing)
	if _, err := h.EnsureBaseExt4(t.Context(), ref, key, digestKey, "", "", ""); err == nil {
		t.Fatal("stage with a failing mkfs succeeded")
	}
	if after := readBaseScanCompatibility(t, be, key); !reflect.DeepEqual(before, after) {
		t.Fatalf("failed build replaced the sidecar of unchanged bytes:\nbefore %+v\nafter  %+v", before, after)
	}

	// A build that succeeds keeps the sidecar through mkfs and ends with a
	// complete scan of the new bytes.
	var duringBuild baseScanCompatibility
	ok := &mkfsHookRunner{}
	ok.onMkfs = func() { duringBuild = readBaseScanCompatibility(t, be, key) }
	h.builder = rootfs.NewBuilder(ok)
	if _, err := h.EnsureBaseExt4(t.Context(), ref, key, digestKey, "", "", ""); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if !reflect.DeepEqual(before, duringBuild) {
		t.Fatalf("sidecar withdrawn before the new bytes were published:\nbefore %+v\nduring %+v", before, duringBuild)
	}
	if after := readBaseScanCompatibility(t, be, key); after.Findings[SeverityCritical] == 9999 || after.ScannedAt.IsZero() {
		t.Fatalf("rebuild must end with a complete scan, got %+v", after)
	}
}
