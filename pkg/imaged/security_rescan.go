package imaged

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cosign"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
)

// reconcileSecurityScans periodically re-evaluates live image deployments.
// The deploy-time gate protects the admission boundary; this pass catches a
// vulnerability database update that makes an already-live image unsafe.
// It records an append-only audit signal and moves enforce-mode apps into the
// existing evicted_cold drain path. The deployment parking reason makes the
// quarantine durable, so a missed notification cannot reopen the app.
func (l *Loop) reconcileSecurityScans(ctx context.Context, now time.Time, every time.Duration) {
	if l == nil || l.store == nil || l.handler == nil {
		return
	}
	if every <= 0 {
		every = securityScanSweepEvery
	}
	// The sweep runs far more often than a deployment comes due, so a
	// sweep still scanning when the next tick fires lets that tick go.
	if !l.securityScanRunning.CompareAndSwap(false, true) {
		return
	}
	defer l.securityScanRunning.Store(false)
	deployments, err := l.deploymentsWithStatus(ctx, state.DeployLive)
	if err != nil {
		l.log.Warn("imaged: list deployments for security re-scan", "err", err)
		return
	}
	live := make(map[string]struct{}, len(deployments))
	for _, dep := range deployments {
		live[dep.ID] = struct{}{}
	}
	l.rescanBackoff.keep(live)
	due := deployments[:0]
	for _, dep := range deployments {
		// A deployment whose deferred deploy scan is still queued or
		// running here has no scan yet; that scan will stamp it.
		if dep.Status == state.DeployLive && strings.TrimSpace(dep.ImageDigest) != "" && securityScanDue(dep, now.UTC(), every) &&
			!l.handler.deferredScans.running(dep.ID) && !l.rescanBackoff.waiting(dep.ID, now) {
			due = append(due, dep)
		}
	}
	// Oldest evidence first: it is the nearest to its lease running out.
	slices.SortStableFunc(due, func(a, b state.Deployment) int { return a.ScannedAt.Compare(b.ScannedAt) })
	for _, dep := range due {
		if ctx.Err() != nil {
			return
		}
		app, err := l.store.AppByID(ctx, dep.AppID)
		if err != nil {
			l.log.Warn("imaged: load app for security re-scan", "deployment", dep.ID, "app", dep.AppID, "err", err)
			continue
		}
		if app.Status != state.AppActive {
			continue
		}
		l.rescanBackoff.record(dep.ID, l.rescanLiveDeployment(ctx, app, dep), now, every)
	}
}

// rescanLiveDeployment rescans one live deployment and reports whether the
// scan ran; false means it could not, and says nothing about the image.
func (l *Loop) rescanLiveDeployment(ctx context.Context, app state.App, dep state.Deployment) bool {
	if l.rescanProducedRuntime(ctx, app, dep) {
		return true
	}
	if l.handler.scanEvidenceCurrent(ctx, dep) {
		// The skip must renew the evidence, or the enforce lease, which
		// knows only when the evidence was last checked, parks the app
		// once the database has gone unchanged for a lease (bug hunt
		// 2026-10-28 B33).
		l.renewScanEvidence(ctx, dep)
		return true
	}
	previousStatus := dep.ScanStatus
	previous := decodeScanEvidence(dep.ScanResult)
	scanErr := l.handler.runDeployScan(context.WithValue(ctx, liveRescanKey{}, true), app, dep)
	if scanErr != nil {
		// A scan that could not run (storage, Grype, its database, a
		// timeout) says nothing about the image. It used to park the live
		// deployment, so one OOM-killed Grype or a bad database update took
		// every enforce app on the node offline (bug hunt 2026-10-28 H84).
		// The last complete evidence stays in place, the deployment stays
		// due and is retried on later sweeps (rescanBackoff), and the evidence lease
		// decides if no retry succeeds.
		l.log.Warn("imaged: security re-scan could not run; keeping the last evidence", "deployment", dep.ID, "app", app.Slug, "err", scanErr)
		return false
	}
	if ctx.Err() != nil {
		return true
	}
	current, readErr := l.store.DeploymentByID(ctx, dep.ID)
	if readErr != nil {
		l.log.Warn("imaged: read security re-scan result", "deployment", dep.ID, "err", readErr)
		return true
	}
	currentResult := decodeScanEvidence(current.ScanResult)
	if app.SecurityPolicy != api.AppSecurityPolicyEnforce || !securityScanNeedsQuarantine(current.ScanStatus, currentResult) {
		return true
	}
	if securityScanRegression(previousStatus, previous, current.ScanStatus, currentResult) {
		if auditErr := l.appendSecurityScanRegression(ctx, app, dep, previousStatus, previous, current.ScanStatus, currentResult); auditErr != nil {
			l.log.Warn("imaged: append security scan regression audit", "deployment", dep.ID, "err", auditErr)
		}
	}
	if quarantineErr := l.quarantineSecurityRegression(ctx, app, dep); quarantineErr != nil {
		l.log.Warn("imaged: quarantine security regression", "deployment", dep.ID, "app", app.ID, "err", quarantineErr)
	}
	return true
}

type scanEvidenceRenewer interface {
	RenewDeploymentScanEvidence(ctx context.Context, deploymentID string, expected, renewed []byte) (bool, error)
}

// renewScanEvidence stamps verified_at on evidence the installed scanner and
// database would only repeat, keeping scanned_at the time Grype ran. The write
// is conditional on the row still holding the evidence that was checked, so a
// newer scan written meanwhile, possibly by another imaged under a newer
// database, is never replaced.
func (l *Loop) renewScanEvidence(ctx context.Context, dep state.Deployment) {
	renewer, ok := l.store.(scanEvidenceRenewer)
	result := decodeScanEvidence(dep.ScanResult)
	if !ok || result == nil {
		return
	}
	at := time.Now().UTC()
	if l.now != nil {
		at = l.now().UTC()
	}
	result.VerifiedAt = at.Format(time.RFC3339Nano)
	renewed, err := json.Marshal(result)
	if err != nil {
		l.log.Warn("imaged: marshal renewed scan evidence", "deployment", dep.ID, "err", err)
		return
	}
	if _, err := renewer.RenewDeploymentScanEvidence(ctx, dep.ID, dep.ScanResult, renewed); err != nil {
		l.log.Warn("imaged: renew scan evidence", "deployment", dep.ID, "err", err)
	}
}

// reconcileSecurityLeases is the cheap safety net between full scanner runs.
// A complete scan is evidence about one exact live deployment, not a permanent
// allow-list. Once that evidence expires, or its digest/metadata no longer
// matches the deployment row, the worker requests durable quarantine. Cached
// routes and in-flight requests still require consumer revocation evidence.
// The scanner sweep remains responsible
// for refreshing otherwise-valid evidence and for discovering newly published
// vulnerabilities.
func (l *Loop) reconcileSecurityLeases(ctx context.Context, now time.Time, scanEvery time.Duration) {
	if l == nil || l.store == nil {
		return
	}
	if scanEvery <= 0 {
		scanEvery = securityScanSweepEvery
	}
	deployments, err := l.deploymentsWithStatus(ctx, state.DeployLive)
	if err != nil {
		l.log.Warn("imaged: list deployments for security evidence lease", "err", err)
		return
	}
	for _, dep := range deployments {
		if dep.Status != state.DeployLive || strings.TrimSpace(dep.ImageDigest) == "" {
			continue
		}
		app, err := l.store.AppByID(ctx, dep.AppID)
		if err != nil {
			l.log.Warn("imaged: load app for security evidence lease", "deployment", dep.ID, "app", dep.AppID, "err", err)
			continue
		}
		if app.Status != state.AppActive || app.SecurityPolicy != api.AppSecurityPolicyEnforce {
			continue
		}
		l.reconcileDeploymentSecurityLease(ctx, app, dep, now.UTC(), scanEvery)
		if ctx.Err() != nil {
			return
		}
	}
}

func (l *Loop) reconcileDeploymentSecurityLease(ctx context.Context, app state.App, dep state.Deployment, now time.Time, scanEvery time.Duration) {
	private, reason, readErr := l.privateSecurityLeaseFailure(ctx, app, dep)
	if ctx.Err() != nil || producedEvidenceBusy(readErr) {
		return
	}
	if !private {
		reason = securityScanLeaseFailure(dep, now, scanEvery)
	}
	if reason == "" {
		l.forgetLeaseRescan(dep.ID)
	}
	if reason == "" || dep.ParkedReason == string(state.ParkReasonSecurityScanRegressed) {
		return
	}
	if !private && reason == "security_scan_evidence_expired" && l.leaseRescanStarted(ctx, app, dep, now) {
		return
	}
	if auditErr := l.appendSecurityScanLeaseAudit(ctx, app, dep, reason, now); auditErr != nil {
		l.log.Warn("imaged: append security evidence lease audit", "deployment", dep.ID, "err", auditErr)
	}
	if quarantineErr := l.quarantineSecurity(ctx, app, dep, reason); quarantineErr != nil {
		l.log.Warn("imaged: quarantine expired security evidence", "deployment", dep.ID, "app", app.ID, "reason", reason, "err", quarantineErr)
	}
}

// reconcileSecuritySignatures revalidates every live image whose app requires
// trusted provenance. It runs at startup and after trusted-signer changes so
// removing or replacing the last signer cannot leave an already-running image
// grandfathered into service. The deployment's durable parked reason keeps
// the quarantine closed across missed notifications and daemon restarts.
func (l *Loop) reconcileSecuritySignatures(ctx context.Context, now time.Time) {
	if l == nil || l.store == nil || l.handler == nil {
		return
	}
	deployments, err := l.deploymentsWithStatus(ctx, state.DeployLive)
	if err != nil {
		l.log.Warn("imaged: list deployments for signature revalidation", "err", err)
		return
	}
	for _, dep := range deployments {
		if dep.Status != state.DeployLive || dep.Kind != state.DeploymentKindImage ||
			strings.TrimSpace(dep.ImageDigest) == "" || strings.TrimSpace(dep.ParkedReason) != "" {
			continue
		}
		app, err := l.store.AppByID(ctx, dep.AppID)
		if err != nil {
			l.log.Warn("imaged: load app for signature revalidation", "deployment", dep.ID, "app", dep.AppID, "err", err)
			continue
		}
		if app.Status != state.AppActive || (!app.RequireSigned && !app.SecurityPolicy.RequiresSignedImage()) {
			continue
		}
		handled, verifyErr := l.handler.renewProducedDeploymentSignatures(ctx, app, dep)
		if !handled {
			_, verifyErr = l.handler.checkImageSignature(ctx, app, dep.ImageDigest)
		}
		if verifyErr == nil {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if producedEvidenceBusy(verifyErr) {
			continue
		}
		if errors.Is(verifyErr, errTrustedPublishersUnavailable) {
			// The trust list could not be read, which says nothing about
			// the image. Stop the sweep; the next signer change or restart
			// revalidates.
			l.log.Warn("imaged: signature revalidation skipped", "deployment", dep.ID, "app", app.ID, "err", verifyErr)
			return
		}
		if !errors.Is(verifyErr, cosign.ErrSignatureMissing) && !errors.Is(verifyErr, cosign.ErrSignatureInvalid) {
			// A registry timeout or 429 while fetching the signature says
			// nothing about it, and parked the already-verified image with
			// security_signature_unavailable (bug hunt 2026-10-28 H84). The
			// next signer change or restart verifies it again.
			l.log.Warn("imaged: signature revalidation could not fetch the signature; keeping the verified image",
				"deployment", dep.ID, "app", app.ID, "err", verifyErr)
			continue
		}

		l.quarantineSignatureFailure(ctx, app, dep, verifyErr, now)
	}
}

func (l *Loop) quarantineSignatureFailure(ctx context.Context, app state.App, dep state.Deployment, verifyErr error, now time.Time) {
	reason, auditKind := "security_signature_unavailable", "app.signature_invalid"
	switch {
	case errors.Is(verifyErr, cosign.ErrSignatureMissing):
		reason, auditKind = "security_signature_missing", "app.signature_missing"
	case errors.Is(verifyErr, cosign.ErrSignatureInvalid):
		reason, auditKind = "security_signature_revoked", "app.signature_revoked"
	}
	l.handler.emitSignatureAudit(ctx, auditKind, app, dep, dep.ImageDigest, "")
	if err := l.quarantineSecurity(ctx, app, dep, reason); err != nil {
		l.log.Warn("imaged: quarantine signature regression", "deployment", dep.ID, "app", app.ID, "reason", reason, "observed_at", now.UTC(), "err", err)
	}
}

// securityScanLeaseFailure returns a stable reason code when live scan
// evidence is no longer sufficient to keep an enforce-mode app serving.
// The lease is intentionally tied to the scheduled sweep interval rather than
// the five-minute deploy-admission window: a healthy live deployment has to
// survive until the next scanner pass, while a failed pass still expires it
// promptly on the following lease tick. One lease tick of grace prevents the
// cheap checker from racing a scanner result that is being persisted at the
// same boundary.
// leaseRescanGrace is how long a live release whose scan evidence merely
// expired keeps serving while imaged rescans it (ADR-20261020085706 amendment
// 14). Rescans cover live releases only, so a release that serves again after
// a rollback carries evidence from when it last served, hours old: the lease
// parked the app about a minute into the rollback meant to end an incident.
// A rescan that fails or finds the image unsafe still parks it: the first by
// the lease once the grace ends, the second at once.
const leaseRescanGrace = 15 * time.Minute

// leaseRescanStarted starts one rescan of dep and reports whether its lease
// should wait for it. It waits through leaseRescanGrace once per expiry.
func (l *Loop) leaseRescanStarted(ctx context.Context, app state.App, dep state.Deployment, now time.Time) bool {
	if l.handler == nil {
		return false
	}
	l.leaseRescanMu.Lock()
	if l.leaseRescans == nil {
		l.leaseRescans = map[string]time.Time{}
	}
	started, ok := l.leaseRescans[dep.ID]
	if ok && now.Sub(started) >= leaseRescanGrace {
		delete(l.leaseRescans, dep.ID)
		l.leaseRescanMu.Unlock()
		return false
	}
	if !ok {
		l.leaseRescans[dep.ID] = now
	}
	l.leaseRescanMu.Unlock()
	if !ok {
		l.log.Info("imaged: scan evidence expired; rescanning before the lease parks the release",
			"deployment", dep.ID, "app", app.ID, "grace", leaseRescanGrace)
		go l.rescanLiveDeployment(ctx, app, dep)
	}
	return true
}

func (l *Loop) forgetLeaseRescan(deploymentID string) {
	l.leaseRescanMu.Lock()
	delete(l.leaseRescans, deploymentID)
	l.leaseRescanMu.Unlock()
}

func securityScanLeaseFailure(dep state.Deployment, now time.Time, scanEvery time.Duration) string {
	if dep.ScanStatus != "complete" {
		return "security_scan_evidence_incomplete"
	}
	result := decodeScanEvidence(dep.ScanResult)
	if result == nil {
		return "security_scan_evidence_missing"
	}
	if strings.TrimSpace(result.ImageDigest) == "" || strings.TrimSpace(result.ImageDigest) != strings.TrimSpace(dep.ImageDigest) {
		return "security_scan_digest_drift"
	}
	if strings.TrimSpace(result.ArtifactDigest) == "" || strings.TrimSpace(result.ScannerVersion) == "" ||
		strings.TrimSpace(result.ScannerDBVersion) == "" || strings.TrimSpace(result.ScannerDBBuiltAt) == "" ||
		!strings.EqualFold(strings.TrimSpace(result.ScannerDBStatus), "valid") {
		return "security_scan_evidence_invalid"
	}
	checkedAt, err := parseScanEvidenceTime(result.ScannedAt)
	if err != nil {
		return "security_scan_evidence_invalid"
	}
	if strings.TrimSpace(result.VerifiedAt) != "" {
		verifiedAt, err := parseScanEvidenceTime(result.VerifiedAt)
		if err != nil || verifiedAt.Before(checkedAt) {
			return "security_scan_evidence_invalid"
		}
		checkedAt = verifiedAt
	}
	lease := scanEvery + securityScanLeaseSweepEvery
	if checkedAt.After(now) || now.Sub(checkedAt) > lease {
		return "security_scan_evidence_expired"
	}
	dbBuiltAt, err := parseScanEvidenceTime(result.ScannerDBBuiltAt)
	if err != nil || dbBuiltAt.After(now) || now.Sub(dbBuiltAt) > verifiedScannerDBAge {
		return "security_scan_database_stale"
	}
	counts := result.SeverityCounts
	if counts.Critical > 0 || counts.High > 0 || counts.Unknown > 0 || strings.TrimSpace(result.Error) != "" {
		return "security_scan_regressed"
	}
	return ""
}

type appStatusCompareAndSetter interface {
	CompareAndSetAppStatus(context.Context, string, state.AppStatus, state.AppStatus) (bool, error)
}

// quarantineSecurityRegression projects a scan regression into the existing
// app lifecycle drain path. It is deliberately idempotent: a retry after a
// missed notification or a partial failure keeps the first parked timestamp
// and only emits the app_changed hint again.
func (l *Loop) quarantineSecurityRegression(ctx context.Context, app state.App, dep state.Deployment) error {
	return l.quarantineSecurity(ctx, app, dep, "security_scan_regressed")
}

// quarantineSecurity projects any security evidence failure into the existing
// app lifecycle drain path. The parked reason remains the durable closed-set
// value used by the gateway; the finer-grained reason is carried in audit and
// notification payloads for operators.
func (l *Loop) quarantineSecurity(ctx context.Context, app state.App, dep state.Deployment, reason string) error {
	if l == nil || l.store == nil {
		return fmt.Errorf("imaged: security quarantine is not wired")
	}
	at := time.Now().UTC()
	if l.now != nil {
		at = l.now().UTC()
	}
	if err := l.store.SetDeploymentParked(ctx, dep.ID, string(state.ParkReasonSecurityScanRegressed), at); err != nil {
		return fmt.Errorf("stamp deployment quarantine: %w", err)
	}

	if app.Status != state.AppEvictedCold {
		if cas, ok := l.store.(appStatusCompareAndSetter); ok {
			claimed, err := cas.CompareAndSetAppStatus(ctx, app.ID, state.AppActive, state.AppEvictedCold)
			if err != nil {
				return fmt.Errorf("quarantine app status: %w", err)
			}
			if !claimed {
				current, readErr := l.store.AppByID(ctx, app.ID)
				if readErr != nil {
					return fmt.Errorf("read quarantined app status: %w", readErr)
				}
				if current.Status != state.AppEvictedCold {
					return fmt.Errorf("quarantine app status lost race: status=%s", current.Status)
				}
			}
		} else {
			parked := state.AppEvictedCold
			if _, err := l.store.UpdateApp(ctx, app.ID, state.UpdateAppParams{Status: &parked}); err != nil {
				return fmt.Errorf("quarantine app status: %w", err)
			}
		}
	}

	if l.handler == nil || l.handler.notif == nil {
		return nil
	}
	payload, err := json.Marshal(map[string]string{
		"kind":            "parked",
		"app_id":          app.ID,
		"slug":            app.Slug,
		"deployment_id":   dep.ID,
		"image_digest":    dep.ImageDigest,
		"status":          string(state.AppEvictedCold),
		"reason":          string(state.ParkReasonSecurityScanRegressed),
		"evidence_reason": reason,
	})
	if err != nil {
		return fmt.Errorf("marshal quarantine notification: %w", err)
	}
	if err := l.handler.notif.Notify(ctx, db.NotifyAppChanged, string(payload)); err != nil {
		return fmt.Errorf("notify security quarantine: %w", err)
	}
	return nil
}

func (l *Loop) appendSecurityScanLeaseAudit(ctx context.Context, app state.App, dep state.Deployment, reason string, observedAt time.Time) error {
	deploymentID, err := uuid.Parse(dep.ID)
	if err != nil {
		return fmt.Errorf("parse deployment id: %w", err)
	}
	var accountID *uuid.UUID
	if parsed, parseErr := uuid.Parse(app.AccountID); parseErr == nil {
		accountID = &parsed
	}
	data, err := json.Marshal(map[string]any{
		"app_id":              app.ID,
		"app_slug":            app.Slug,
		"image_digest":        dep.ImageDigest,
		"reason":              reason,
		"quarantine_required": true,
		"observed_at":         observedAt.Format(time.RFC3339Nano),
		"source":              "scheduled_security_evidence_lease",
	})
	if err != nil {
		return fmt.Errorf("marshal lease evidence: %w", err)
	}
	_, err = l.store.AppendDeploymentAudit(ctx, state.DeploymentAudit{
		DeploymentID: deploymentID,
		AccountID:    accountID,
		Kind:         state.DeployScanRegressed,
		Actor:        "system:imaged-security-lease",
		Data:         data,
	})
	return err
}

// securityScanDue reports whether a deployment's evidence should be checked
// again. The enforce lease expires one lease tick after every, and scanned_at
// is stamped when a scan finishes, so a deployment due exactly at every was
// checked by a sweep that landed anywhere up to a whole sweep interval late:
// the lease won that race on almost every tick (bug hunt 2026-10-28 B34). It
// is due securityScanRenewMargin early instead, and the sweep runs every
// securityScanCheckEvery, well inside that margin.
func securityScanDue(dep state.Deployment, now time.Time, every time.Duration) bool {
	if dep.ScannedAt.IsZero() {
		return true
	}
	return !now.Before(dep.ScannedAt.UTC().Add(every - securityScanRenewMargin(every)))
}

// securityScanRenewMargin is how long before a full interval a deployment
// comes due: an hour of the default six.
func securityScanRenewMargin(every time.Duration) time.Duration {
	return every / 6
}

// securityScanCheckEvery is the sweep cadence: a sixth of the renew margin,
// ten minutes by default. The sweep picks only due deployments.
func securityScanCheckEvery(every time.Duration) time.Duration {
	return max(securityScanRenewMargin(every)/6, time.Millisecond)
}

// scanEvidenceCurrent reports whether a live deployment's last scan already
// answers what a rescan would (ADR-20261028102540): it completed safely, and
// Grype and its vulnerability database are still the ones that made it. The
// deployment's layer is immutable, so only a new scanner or database can
// change its findings. Anything unknown, failed or unsafe rescans as before.
func (h *Handler) scanEvidenceCurrent(ctx context.Context, dep state.Deployment) bool {
	prior := decodeScanEvidence(dep.ScanResult)
	if securityScanNeedsQuarantine(dep.ScanStatus, prior) {
		return false
	}
	current, err := h.currentScannerIdentity(ctx)
	return err == nil && current.matches(prior.ScannerVersion, prior.ScannerDBVersion, prior.ScannerDBBuiltAt)
}

func decodeScanEvidence(raw []byte) *ScanResult {
	if len(raw) == 0 {
		return nil
	}
	var result ScanResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil
	}
	return &result
}

func securityScanNeedsQuarantine(status string, result *ScanResult) bool {
	if status != "complete" || result == nil || strings.TrimSpace(result.Error) != "" {
		return true
	}
	counts := result.SeverityCounts
	return counts.Critical > 0 || counts.High > 0 || counts.Unknown > 0
}

func securityScanRegression(previousStatus string, previous *ScanResult, currentStatus string, current *ScanResult) bool {
	if !securityScanNeedsQuarantine(currentStatus, current) {
		return false
	}
	if previousStatus == "" && previous == nil {
		return true
	}
	return !securityScanNeedsQuarantine(previousStatus, previous)
}

func (l *Loop) appendSecurityScanRegression(ctx context.Context, app state.App, dep state.Deployment, previousStatus string, previous *ScanResult, currentStatus string, current *ScanResult) error {
	deploymentID, err := uuid.Parse(dep.ID)
	if err != nil {
		return fmt.Errorf("parse deployment id: %w", err)
	}
	var accountID *uuid.UUID
	if parsed, parseErr := uuid.Parse(app.AccountID); parseErr == nil {
		accountID = &parsed
	}
	data, err := json.Marshal(map[string]any{
		"app_id":              app.ID,
		"app_slug":            app.Slug,
		"image_digest":        dep.ImageDigest,
		"previous_status":     previousStatus,
		"previous_counts":     scanSeverityCounts(previous),
		"current_status":      currentStatus,
		"current_counts":      scanSeverityCounts(current),
		"scanner_db_version":  scanString(current, func(r *ScanResult) string { return r.ScannerDBVersion }),
		"scanner_db_built_at": scanString(current, func(r *ScanResult) string { return r.ScannerDBBuiltAt }),
		"quarantine_required": true,
		"source":              "scheduled_security_rescan",
	})
	if err != nil {
		return fmt.Errorf("marshal regression evidence: %w", err)
	}
	_, err = l.store.AppendDeploymentAudit(ctx, state.DeploymentAudit{
		DeploymentID: deploymentID,
		AccountID:    accountID,
		Kind:         state.DeployScanRegressed,
		Actor:        "system:imaged-security-rescan",
		Data:         data,
	})
	return err
}

func scanSeverityCounts(result *ScanResult) SeverityCounts {
	if result == nil {
		return SeverityCounts{}
	}
	return result.SeverityCounts
}

func scanString(result *ScanResult, pick func(*ScanResult) string) string {
	if result == nil {
		return ""
	}
	return pick(result)
}
