package fcvm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"

	"github.com/onebox-faas/faas/pkg/api"
	"golang.org/x/mod/semver"
)

// WithSparseInitSnapshots opts a node into the first-capture experiment.
// Firecracker documents a first Diff since boot as directly resumable. Use
// KVM dirty tracking from boot so correctness never depends on host swap.
// https://github.com/firecracker-microvm/firecracker/blob/v1.14.0/docs/snapshotting/snapshot-support.md
func (v *JailerVMM) WithSparseInitSnapshots(enabled bool, fcVersion string) *JailerVMM {
	version := "v" + fcVersion
	v.sparseInitSnapshots = enabled && semver.IsValid(version) && semver.Compare(version, "v1.14.0") >= 0
	return v
}

func (v *JailerVMM) trackInitPages(l Lease, s ColdBootSpec) bool {
	return v.sparseInitSnapshots && v.nativeRecovery == nil &&
		!l.IsBuilder && !l.Networkless && l.SandboxManifest == "" &&
		s.SandboxVolume == "" && len(s.SandboxNamedVolumes) == 0 && s.SandboxLayerBytes == 0 &&
		!s.SkipReady && !s.Networkless && !s.ExecutionGuest && !s.AppTask && !s.FunctionRunner && !s.AgentInput &&
		(s.ExecutionMode == "" || s.ExecutionMode == api.ExecutionModeRequest || s.ExecutionMode == api.ExecutionModeService)
}

// Manager serializes captures with the instance flight. Consume the marker
// before ANY create, even a warm capture or failed request. Once Firecracker
// may have cleared the dirty log, another Diff would need a parent. Restored
// and adopted processes start with no marker, even under a reused ID.
func (v *JailerVMM) takeFirstSnapshotBytes(instance string) int64 {
	if !v.sparseInitSnapshots {
		return 0
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	rec := v.recs[instance]
	if rec == nil || rec.exited || rec.stopping {
		return 0
	}
	size := rec.firstSnapshotBytes
	rec.firstSnapshotBytes = 0
	return size
}

// Only the two freshly created jail outputs are eligible for removal before
// a Full retry. Never retry an ambiguous transport failure or cancellation:
// Firecracker could still be writing the first request.
func createSparseInit(ctx context.Context, instance, root string, size int64, create func(string) error) (string, error) {
	mem, vmstate := filepath.Join(root, "mem"), filepath.Join(root, "vmstate")
	for _, path := range []string{mem, vmstate} {
		if _, err := os.Lstat(path); err == nil {
			return "sparse_init", fmt.Errorf("expected a fresh snapshot output at %s", path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return "sparse_init", err
		}
	}
	if err := ctx.Err(); err != nil {
		return "sparse_init", err
	}
	err := create("Diff")
	if err == nil {
		err = validateInitOutputs(mem, vmstate, size)
	} else {
		var rejection *fcAPIError
		if !errors.As(err, &rejection) || rejection.statusCode != http.StatusBadRequest {
			return "sparse_init", err
		}
	}
	if err == nil {
		return "sparse_init", nil
	}
	if ctx.Err() != nil {
		return "sparse_init", errors.Join(err, ctx.Err())
	}
	slog.Warn("vmm: sparse init snapshot failed, retrying Full while paused", "instance", instance, "err", err)
	for _, path := range []string{mem, vmstate} {
		fi, statErr := os.Lstat(path)
		if errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		if statErr != nil || !fi.Mode().IsRegular() {
			return "sparse_init", fmt.Errorf("unsafe snapshot retry output %s: %w", path, err)
		}
		if removeErr := os.Remove(path); removeErr != nil {
			return "sparse_init", errors.Join(err, removeErr)
		}
	}
	if retryErr := create("Full"); retryErr != nil {
		return "full_retry", errors.Join(err, retryErr)
	}
	return "full_retry", validateInitOutputs(mem, vmstate, size)
}

func validateInitOutputs(mem, vmstate string, size int64) error {
	fi, err := os.Lstat(mem)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() || fi.Size() != size || allocatedBytesOrLogical(mem, -1) <= 0 {
		return fmt.Errorf("invalid init memory image, expected %d logical bytes with data", size)
	}
	fi, err = os.Lstat(vmstate)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() || fi.Size() <= 0 {
		return errors.New("invalid init vmstate")
	}
	return nil
}
