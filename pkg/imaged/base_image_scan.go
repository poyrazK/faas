package imaged

// adr: 435

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

func (h *Handler) ensureProducedBaseScan(ctx context.Context, be storage.StorageBackend, base state.BaseImageProducer, out string) (state.BaseImageScan, error) {
	// A fresh complete scan of these exact producer bytes already vouches for
	// them, so republish it without first invalidating the shared sidecar. The
	// invalidation below is for bytes no complete scan covers; running it on
	// every reuse made vmmd refuse every cold boot on the base, on every node,
	// until the reload finished, and a transient store error (review busy)
	// held the refusal for minutes (Hunt 14 H14-102).
	if current, ok := h.reusableProducedBaseScan(ctx, be, base); ok {
		if err := writeProducedBaseScanCompatibility(ctx, be, base.Input.Artifact.StorageKey, base.Input.SourceReference, out, current); err != nil {
			return state.BaseImageScan{}, err
		}
		return current, nil
	}
	// Renewing a complete scan of these unchanged bytes keeps its verdict in
	// the sidecar until the new result replaces it, exactly as the sidecar
	// stands between deploys. Invalidating first refused every cold boot on
	// the base, on that node, for the whole rescan: 503 scan_critical for
	// ~50 s on prod rc.304 (2026-10-29 15:14, Hunt 14 H14-117). A failed
	// rescan still publishes the refusal below.
	if !h.producedBaseScanCoversBytes(ctx, be, base) {
		if err := writeProducedBaseScanCompatibility(ctx, be, base.Input.Artifact.StorageKey, base.Input.SourceReference, out, state.BaseImageScan{}); err != nil {
			return state.BaseImageScan{}, err
		}
	}
	value, err := h.loadOrRunProducedBaseScan(ctx, be, base)
	if err != nil {
		return state.BaseImageScan{}, err
	}
	if err := writeProducedBaseScanCompatibility(ctx, be, base.Input.Artifact.StorageKey, base.Input.SourceReference, out, value); err != nil {
		return state.BaseImageScan{}, err
	}
	return value, nil
}

// reusableProducedBaseScan returns the stored scan that still vouches for this
// producer's exact bytes: complete, not due for renewal, and the stored
// artifact unchanged. The second read closes the window in which another
// writer replaced the evidence during the artifact check.
func (h *Handler) reusableProducedBaseScan(ctx context.Context, be storage.StorageBackend, base state.BaseImageProducer) (state.BaseImageScan, bool) {
	store, ok := h.store.(state.BaseImageScanStore)
	if !ok {
		return state.BaseImageScan{}, false
	}
	expected := scanArtifactTarget{StorageKey: base.Input.Artifact.StorageKey, ArtifactIdentity: rootfs.ArtifactIdentity{Digest: base.Input.Artifact.Digest, Bytes: base.Input.Artifact.Bytes}}
	current, err := store.GetFreshBaseImageScan(ctx, base.ID, base.InputHash)
	if err != nil || current.Input.Status != "complete" || producedEvidenceRenewalDue(current.ScannedAt, current.ExpiresAt, time.Now().UTC()) || checkStoredScanArtifact(ctx, be, expected) != nil {
		return state.BaseImageScan{}, false
	}
	again, err := store.GetFreshBaseImageScan(ctx, base.ID, base.InputHash)
	if err != nil || again.ID != current.ID || again.Input.Status != "complete" {
		return state.BaseImageScan{}, false
	}
	return again, true
}

// producedBaseScanCoversBytes reports whether the base's selected scan is
// complete, was made for this producer, and the stored artifact still has the
// bytes it scanned. Its expiry does not matter: vmmd keeps booting on that
// verdict between deploys, which is all a renewal leaves in place.
func (h *Handler) producedBaseScanCoversBytes(ctx context.Context, be storage.StorageBackend, base state.BaseImageProducer) bool {
	store, ok := h.store.(state.BaseImageScanStore)
	if !ok {
		return false
	}
	prior, err := store.GetCurrentBaseImageScan(ctx, base.Input.Artifact.StorageKey)
	if err != nil || !producedBaseScanCoversProducer(prior, base) {
		return false
	}
	expected := scanArtifactTarget{StorageKey: base.Input.Artifact.StorageKey, ArtifactIdentity: rootfs.ArtifactIdentity{Digest: base.Input.Artifact.Digest, Bytes: base.Input.Artifact.Bytes}}
	return checkStoredScanArtifact(ctx, be, expected) == nil
}

func producedBaseScanCoversProducer(scan state.BaseImageScan, base state.BaseImageProducer) bool {
	return scan.Input.Status == "complete" && scan.Input.BaseProducerID == base.ID &&
		scan.Input.BaseInputHash == base.InputHash && scan.Input.Artifact == base.Input.Artifact
}

func (h *Handler) loadOrRunProducedBaseScan(ctx context.Context, be storage.StorageBackend, base state.BaseImageProducer) (state.BaseImageScan, error) {
	store, ok := h.store.(state.BaseImageScanStore)
	if !ok {
		return state.BaseImageScan{}, fmt.Errorf("imaged: durable shared-base scan store unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, api.ApplicationStandardBaseScanTimeout)
	defer cancel()
	expected := scanArtifactTarget{StorageKey: base.Input.Artifact.StorageKey, ArtifactIdentity: rootfs.ArtifactIdentity{Digest: base.Input.Artifact.Digest, Bytes: base.Input.Artifact.Bytes}}
	current, err := store.GetFreshBaseImageScan(ctx, base.ID, base.InputHash)
	if err == nil && !producedEvidenceRenewalDue(current.ScannedAt, current.ExpiresAt, time.Now().UTC()) && checkStoredScanArtifact(ctx, be, expected) == nil {
		current, err = store.GetFreshBaseImageScan(ctx, base.ID, base.InputHash)
		if err == nil {
			return current, nil
		}
	}
	if err != nil && !errors.Is(err, state.ErrNotFound) && !errors.Is(err, state.ErrApplicationStandardRuntimeStale) {
		return state.BaseImageScan{}, err
	}
	if reused, ok := h.renewProducedBaseScanWithoutScanning(ctx, store, be, base, expected); ok {
		return reused, nil
	}
	in := state.BaseImageScanInput{ID: uuid.NewString(), BaseProducerID: base.ID, BaseInputHash: base.InputHash, Artifact: base.Input.Artifact, SourceReference: base.Input.SourceReference}
	started := time.Now()
	result, failure := h.readProducedArtifactScan(ctx, be, expected)
	if h.log != nil {
		h.log.Info("imaged: shared base scanned", "key", expected.StorageKey, "bytes", expected.Bytes,
			"duration", time.Since(started).Round(time.Second), "failure", failure)
	}
	if failure != "" {
		if held, ok := h.holdBaseScanFailure(ctx, store, base, failure); ok {
			return held, nil
		}
		return h.publishBaseScanFailure(ctx, store, in, failure)
	}
	in.Status, in.ScannerName = "complete", result.ScannerName
	in.Report = artifactScanReport(result, state.DeploymentArtifactScanInput{ImageReference: in.SourceReference, ArtifactDigest: in.Artifact.Digest})
	value, err := store.PublishBaseImageScan(ctx, in)
	if err != nil {
		if errors.Is(err, state.ErrInvalidArgument) || errors.Is(err, state.ErrApplicationStandardRuntimeStale) {
			if held, ok := h.holdBaseScanFailure(ctx, store, base, "scanner_invalid"); ok {
				return held, nil
			}
			return h.publishBaseScanFailure(ctx, store, in, "scanner_invalid")
		}
		return state.BaseImageScan{}, err
	}
	return value, nil
}

// sharedBaseScanFailureGrace is a variable so tests need not wait a day.
var sharedBaseScanFailureGrace = api.SharedBaseScanFailureGrace

// holdBaseScanFailure keeps the base's last complete scan in force when a
// renewal of the same producer bytes failed for a reason that says nothing
// about the bytes or their findings: the scanner or its database
// (scanner_unavailable, scanner_invalid) or a storage read (artifact_read).
// Publishing the refusal instead stopped every cold boot and restore on the
// base, three production outages in three days (bug hunt 2026-10-28 H102).
// The hold lasts SharedBaseScanFailureGrace from that scan, counts in
// <daemon>_base_scan_failures_held_total so it alerts at once, and never
// covers changed bytes (artifact_mismatch) or a scan that completed: those
// publish their verdict as before.
func (h *Handler) holdBaseScanFailure(ctx context.Context, store state.BaseImageScanStore, base state.BaseImageProducer, failure string) (state.BaseImageScan, bool) {
	switch failure {
	case "scanner_unavailable", "scanner_invalid", "artifact_read":
	default:
		return state.BaseImageScan{}, false
	}
	prior, err := store.GetCurrentBaseImageScan(ctx, base.Input.Artifact.StorageKey)
	if err != nil || prior.Input.Report == nil || !producedBaseScanCoversProducer(prior, base) ||
		time.Since(prior.ScannedAt) > sharedBaseScanFailureGrace {
		return state.BaseImageScan{}, false
	}
	h.ops.ObserveBaseScanFailureHeld(base.Input.Artifact.StorageKey, failure)
	if h.log != nil {
		h.log.Error("imaged: shared base scan failed; the last complete scan of these bytes stays in force",
			"key", base.Input.Artifact.StorageKey, "failure", failure, "scan", prior.ID,
			"scanned_at", prior.ScannedAt, "refuses_after", prior.ScannedAt.Add(sharedBaseScanFailureGrace))
	}
	return prior, true
}

// renewProducedBaseScanWithoutScanning renews shared-base scan evidence
// without running Grype (ADR-20261028102540). It applies only when the selected
// scan is complete and covers these exact producer bytes, and Grype and its
// vulnerability database are still the ones that made it, so a new scan
// could only repeat that report. The new record gets its own storage-clock
// lease and names the scan it copies. Any doubt (no identity, a mismatch,
// changed bytes, a refused publication) returns false and the caller scans.
func (h *Handler) renewProducedBaseScanWithoutScanning(ctx context.Context, store state.BaseImageScanStore, be storage.StorageBackend, base state.BaseImageProducer, expected scanArtifactTarget) (state.BaseImageScan, bool) {
	prior, err := store.GetCurrentBaseImageScan(ctx, base.Input.Artifact.StorageKey)
	if err != nil || prior.Input.Report == nil || !producedBaseScanCoversProducer(prior, base) {
		return state.BaseImageScan{}, false
	}
	current, err := h.currentScannerIdentity(ctx)
	report := prior.Input.Report
	if err != nil || !current.matches(report.ScannerVersion, report.ScannerDBVersion, report.ScannerDBBuiltAt) {
		return state.BaseImageScan{}, false
	}
	if checkStoredScanArtifact(ctx, be, expected) != nil {
		return state.BaseImageScan{}, false
	}
	in := state.BaseImageScanInput{
		ID: uuid.NewString(), BaseProducerID: base.ID, BaseInputHash: base.InputHash,
		Artifact: base.Input.Artifact, SourceReference: base.Input.SourceReference,
		Status: "complete", ScannerName: prior.Input.ScannerName, Report: report, ReusedScanID: prior.ID,
	}
	value, err := store.PublishBaseImageScan(ctx, in)
	if err != nil {
		if h.log != nil {
			h.log.Warn("imaged: shared base scan reuse refused; scanning", "key", expected.StorageKey, "err", err)
		}
		return state.BaseImageScan{}, false
	}
	if h.log != nil {
		h.log.Info("imaged: shared base scan renewed without rescanning", "key", expected.StorageKey,
			"reused_scan", prior.ID, "scanner_version", current.Version, "scanner_db_built_at", current.DBBuiltAt)
	}
	return value, true
}

func (h *Handler) publishBaseScanFailure(ctx context.Context, store state.BaseImageScanStore, in state.BaseImageScanInput, failure string) (state.BaseImageScan, error) {
	in.Status, in.Failure, in.ScannerName, in.Report = "failed", failure, "", nil
	publishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), api.ApplicationStandardRuntimeCleanupTimeout)
	defer cancel()
	return store.PublishBaseImageScan(publishCtx, in)
}

func (h *Handler) checkProducedBaseScan(ctx context.Context, app state.App, dep state.Deployment, root state.DeploymentRegistryRootfs) error {
	store, ok := h.store.(state.BaseImageProducerStore)
	if !ok {
		return verifiedScanFailure(app.SecurityPolicy, "shared-base producer store unavailable")
	}
	base, err := store.GetBaseImageProducerByID(ctx, root.Input.BaseProducerID)
	if err != nil || base.InputHash != root.Input.BaseInputHash {
		return verifiedScanFailure(app.SecurityPolicy, "shared-base producer binding is invalid")
	}
	be, err := h.storageFor()
	if err != nil {
		return verifiedScanFailure(app.SecurityPolicy, "shared-base scan storage unavailable")
	}
	value, err := h.ensureProducedBaseScan(ctx, be, base, "")
	if err != nil {
		if producedEvidenceBusy(err) || ctx.Err() != nil {
			return err
		}
		return verifiedScanFailure(app.SecurityPolicy, "shared-base scan publication refused")
	}
	_, err = scanResultFromAPI(value.Result)
	if err != nil {
		return verifiedScanFailure(app.SecurityPolicy, "shared-base scan report invalid")
	}
	// This report describes the separate base, not the composed guest.
	return nil
}

func scanResultFromAPI(report api.ScanResult) (*ScanResult, error) {
	raw, err := json.Marshal(report)
	if err != nil {
		return nil, err
	}
	var value ScanResult
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	return &value, nil
}

// Compatibility output comes only from the separately retained private scan.
// It is not a native receipt or company approval. Failed evidence retains the
// legacy refusal sentinel; those numbers are never private scanner findings.
//
// A concurrent owner of the review inputs (another deploy staging the same
// base) makes publication busy. Waiting for it lets this stage publish or
// reuse the result instead of failing the deploy with "review inputs are
// being modified" (#5709); the wait is bounded.
func (h *Handler) writeProducedBaseScanSidecar(ctx context.Context, r verifiedBaseRequest, base state.BaseImageProducer) error {
	return waitWhileEvidenceBusy(ctx, func() error {
		_, err := h.ensureProducedBaseScan(ctx, r.be, base, r.out)
		return err
	})
}

// waitWhileEvidenceBusy runs op again while a concurrent owner holds the
// review inputs, for up to producedBaseScanBusyWait.
func waitWhileEvidenceBusy(ctx context.Context, op func() error) error {
	wait := producedBaseScanBusyFirstWait
	deadline := time.Now().Add(producedBaseScanBusyWait)
	for {
		err := op()
		if err == nil || !producedEvidenceBusy(err) || !time.Now().Add(wait).Before(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(wait):
		}
		wait = min(2*wait, producedBaseScanBusyMaxStep)
	}
}

// How long a base stage waits for a concurrent owner of the review inputs, and
// its backoff between attempts. The owner can be scanning the same base, so
// the bound is the base scan's own; each attempt reuses that owner's result as
// soon as it is published. Giving up earlier left the fail-closed sidecar in
// place: fsn-2 refused every cold boot for five hours (2026-10-27, #5709).
var (
	producedBaseScanBusyWait      = api.ApplicationStandardBaseScanTimeout
	producedBaseScanBusyFirstWait = 250 * time.Millisecond
	producedBaseScanBusyMaxStep   = 5 * time.Second
)

// An empty value is a preflight refusal, not a scan attempt: its clock stays
// zero. Invalidate old compatibility output before rebuilding or refreshing;
// only a successfully retained private result can replace that refusal.
func writeProducedBaseScanCompatibility(ctx context.Context, be storage.StorageBackend, key, ref, out string, value state.BaseImageScan) error {
	findings := map[string]int{SeverityCritical: wire.BaseScanFailedCount, SeverityHigh: wire.BaseScanFailedCount, SeverityMedium: wire.BaseScanFailedCount, SeverityLow: wire.BaseScanFailedCount, SeverityUnknown: 0}
	fixAvailable := findings
	if value.Input.Status == "complete" {
		result, err := scanResultFromAPI(value.Result)
		if err != nil {
			return err
		}
		findings, fixAvailable = result.toMap(), result.fixAvailableToMap()
	}
	source, err := scanSourceForBase(be, key, out)
	if err != nil {
		return err
	}
	since := fixableCriticalSince(ctx, be, key, ref, fixAvailable[SeverityCritical], time.Now().UTC())
	raw, err := json.Marshal(struct {
		Image                string         `json:"image"`
		Source               string         `json:"source"`
		Findings             map[string]int `json:"findings"`
		FixAvailableFindings map[string]int `json:"fix_available_findings"`
		ScannedAt            time.Time      `json:"scanned_at"`
		FixableCriticalSince *time.Time     `json:"fixable_critical_since,omitempty"`
	}{ref, source, findings, fixAvailable, value.ScannedAt, since})
	if err != nil {
		return err
	}
	return putSharedBaseSidecar(ctx, be, wire.ScanKeyForBaseKey(key), raw)
}

// fixableCriticalSince is the start of vmmd's boot grace for a base whose scan
// found fixable CRITICAL vulnerabilities (api.BaseScanCriticalBootGrace,
// deploy-path review P5). It is nil unless the count is a real finding (a
// scanner failure's placeholder never earns grace). A rescan of the same
// generation keeps the clock the earlier sidecar started, so rescans cannot
// extend the grace; a new generation or a first finding starts it at now.
func fixableCriticalSince(ctx context.Context, be storage.StorageBackend, baseKey, ref string, fixableCritical int, now time.Time) *time.Time {
	if fixableCritical <= 0 || fixableCritical >= wire.BaseScanFailedCount {
		return nil
	}
	if rc, err := be.Get(ctx, wire.ScanKeyForBaseKey(baseKey)); err == nil {
		var prior struct {
			Image                string     `json:"image"`
			FixableCriticalSince *time.Time `json:"fixable_critical_since"`
		}
		decodeErr := json.NewDecoder(rc).Decode(&prior)
		_ = rc.Close()
		if decodeErr == nil && prior.Image == ref && prior.FixableCriticalSince != nil && !prior.FixableCriticalSince.After(now) {
			since := prior.FixableCriticalSince.UTC()
			return &since
		}
	}
	return &now
}
