package imaged

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/wire"
)

const PythonDataBaseRefEnv = "FAAS_EXECUTION_PYTHON_DATA_V1_BASE_REF"

// EnsureExecutionProfileBases stages only explicitly configured profiles.
// Use the existing digest-verified staging path and distinct base keys; unused
// profiles consume no shared-base residency and never replace function bases.
func (h *Handler) EnsureExecutionProfileBases(ctx context.Context, arch string, envLookup func(string) string) ([]EnsureBasesResult, error) {
	if envLookup == nil {
		return nil, fmt.Errorf("imaged: execution profile environment lookup is required")
	}
	ref := strings.TrimSpace(envLookup(PythonDataBaseRefEnv))
	if ref == "" {
		return nil, nil
	}
	if arch != "amd64" {
		return nil, fmt.Errorf("imaged: python-data-v1 image requires amd64")
	}
	return h.EnsureBases(ctx, arch, []RuntimeBaseRef{{Runtime: string(api.ExecutionProfilePythonDataV1), Ref: ref, EnvOverride: PythonDataBaseRefEnv}}, envLookup)
}

// StageExecutionProfiles stages everything a python-data-v1 run boots on this
// node: the profile's base, its marker layer and a complete scan of the base.
// Only data runs boot them, so a failure is logged and retried in the
// background with backoff, like the optional sandbox bases, and never keeps
// imaged from preparing customers' images. "imaged: run profile ready" is
// logged only when a data run can boot here.
func (h *Handler) StageExecutionProfiles(ctx context.Context, arch string, envLookup func(string) string) {
	if envLookup == nil || strings.TrimSpace(envLookup(PythonDataBaseRefEnv)) == "" {
		return
	}
	err := h.stagePythonDataProfile(ctx, arch, envLookup)
	if err == nil {
		return
	}
	h.log.Error("imaged: a run profile was not staged; its runs cannot boot on this node until a retry stages it",
		"profile", api.ExecutionProfilePythonDataV1, "err", err)
	go h.retryExecutionProfile(ctx, arch, envLookup)
}

func (h *Handler) retryExecutionProfile(ctx context.Context, arch string, envLookup func(string) string) {
	wait := h.sandboxBaseRetryFirst
	if wait <= 0 {
		wait = sandboxBaseRetryFirst
	}
	for attempt := 1; ; attempt++ {
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		err := h.stagePythonDataProfile(ctx, arch, envLookup)
		if err == nil {
			return
		}
		h.log.Warn("imaged: run profile staging failed again", "profile", api.ExecutionProfilePythonDataV1, "attempt", attempt, "err", err)
		wait = min(2*wait, sandboxBaseRetryMax)
	}
}

// stagePythonDataProfile returns an error for anything a retry can fix. A
// base with a fixable CRITICAL needs a new image instead, so it is only
// reported.
func (h *Handler) stagePythonDataProfile(ctx context.Context, arch string, envLookup func(string) string) error {
	bases, err := h.EnsureExecutionProfileBases(ctx, arch, envLookup)
	if err != nil {
		return err
	}
	if len(bases) != 1 {
		return fmt.Errorf("imaged: python-data-v1 staging returned %d bases", len(bases))
	}
	backend, err := h.storageFor()
	if err != nil {
		return err
	}
	if envLookup(ExecutionMarkerLayersEnv) == "1" {
		if _, err := h.ensureExecutionMarkerLayer(ctx, backend, string(api.ExecutionProfilePythonDataV1), pythonDataExecutionMarker); err != nil {
			return err
		}
	}
	critical, err := executionBaseCriticals(ctx, backend, storagekey.BaseForArch(string(api.ExecutionProfilePythonDataV1), arch))
	if err != nil {
		return err
	}
	if critical > 0 {
		h.log.Error("imaged: a run profile's base has fixable CRITICAL findings; pin a patched image",
			"profile", api.ExecutionProfilePythonDataV1, "ref", bases[0].Ref, "critical", critical)
		return nil
	}
	h.log.Info("imaged: run profile ready", "profile", api.ExecutionProfilePythonDataV1, "digest", bases[0].ConfigDigest, "skipped", bases[0].Skipped)
	return nil
}

// executionBaseCriticals reads the scan vmmd's admission gate reads and
// returns the CRITICAL count it gates on. A missing, incomplete or failed
// scan is an error: vmmd refuses to boot the base.
func executionBaseCriticals(ctx context.Context, backend storage.StorageBackend, baseKey string) (int, error) {
	scanKey := wire.ScanKeyForBaseKey(baseKey)
	rc, err := backend.Get(ctx, scanKey)
	if err != nil {
		return 0, fmt.Errorf("imaged: read scan sidecar %q: %w", scanKey, err)
	}
	defer func() { _ = rc.Close() }()
	var scan struct {
		Findings             map[string]int `json:"findings"`
		FixAvailableFindings map[string]int `json:"fix_available_findings"`
	}
	if err := json.NewDecoder(io.LimitReader(rc, 1<<20)).Decode(&scan); err != nil {
		return 0, fmt.Errorf("imaged: decode scan sidecar %q: %w", scanKey, err)
	}
	findings := scan.FixAvailableFindings
	if findings == nil {
		findings = scan.Findings
	}
	critical, ok := findings[SeverityCritical]
	if !ok {
		return 0, fmt.Errorf("imaged: scan sidecar %q has no CRITICAL total", scanKey)
	}
	if critical >= wire.BaseScanFailedCount {
		return 0, fmt.Errorf("imaged: the scan of %q did not complete", baseKey)
	}
	return critical, nil
}
