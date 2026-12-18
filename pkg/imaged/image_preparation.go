// adr: 463 — resume image preparation from private durable checkpoints.
package imaged

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/buildexport"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
)

var errImagePreparationRecovery = errors.New("imaged: image preparation remains recoverable")

type imagePublicationKey struct{}
type imagePreparationClaimKey struct{}
type imagePreparationClaim struct {
	id, token string
	store     state.DeploymentImagePreparationStore
	base      *minimalBaseStage
}
type imagePublication struct {
	deploymentID, path, key string
	replicatedKey           string
	bytes                   int64
	source                  *state.SourceBuildRootfsInput
	registry                *state.DeploymentRegistryRootfsInput
}

// Defer the rootfs stamp until the entire layer assembly (including sidecars
// and its secret gate) succeeds. A crash before atomic publication leaves the
// original export referenced and available for another conversion attempt.
func captureImagePublication(ctx context.Context, id, path, key string, bytes int64) bool {
	p, ok := ctx.Value(imagePublicationKey{}).(*imagePublication)
	if !ok || p.deploymentID != id {
		return false
	}
	p.path, p.key, p.bytes = path, key, bytes
	return true
}

func imageRecoveryError(err error) error {
	return fmt.Errorf("%w: %w", errImagePreparationRecovery, err)
}

func (h *Handler) handleSnapshotBoot(ctx context.Context, payload snapshotBootPayload) (err error) {
	images, ok := h.store.(state.DeploymentImagePreparationStore)
	if !ok {
		return h.handleSnapshotBootLegacy(ctx, payload)
	}
	locker, ok := h.store.(state.DeploymentActivationLocker)
	if !ok {
		return errors.New("imaged: image preparation store cannot serialize deployment work")
	}
	if payload.DeploymentID == "" {
		return errors.New("imaged: snapshot_boot missing deployment_id")
	}
	release, err := locker.AcquireDeploymentActivationLock(ctx, payload.DeploymentID)
	if err != nil {
		return imageRecoveryError(err)
	}
	defer release(ctx)
	dep, err := h.store.DeploymentByID(ctx, payload.DeploymentID)
	if err != nil {
		return err
	}
	if dep.Status.IsTerminal() || dep.Status == state.DeployLive {
		return nil
	}
	if dep.RootfsPath == "" && dep.Kind != state.DeploymentKindImage && (dep.Status == state.DeployPending || dep.Status == state.DeployBuilding) {
		return nil
	}
	node := strings.TrimSpace(payload.NodeID)
	if node == "" {
		node = strings.TrimSpace(h.nodeName)
	}
	p, err := images.BeginImagePreparation(ctx, dep.ID, node)
	if errors.Is(err, state.ErrNotFound) {
		// Legacy in-flight or already handed off. A handed-off release
		// held for approval resumes here (ADR-20261020085706 amendment 12).
		return h.resumeReleaseApprovalHold(ctx, dep)
	}
	if errors.Is(err, state.ErrImagePreparationNotOwned) {
		return db.ErrNotificationNotOwned
	}
	if err != nil {
		return imageRecoveryError(err)
	}
	h.handoffMetrics.commit("claimed")
	defer h.settleImagePreparation(ctx, dep.ID, &err)
	app, err := state.AppForDeployment(ctx, h.store, dep)
	if err != nil {
		return err
	}
	app, err = state.AppForDeploymentRuntime(app, dep)
	if err != nil {
		return err
	}
	claim := imagePreparationClaim{id: dep.ID, token: p.ClaimToken, store: images}
	if p.Phase == state.ImagePreparing && h.runtimeBaseStagingEnabled && canStageMinimalBase(app, dep) {
		claim.base = &minimalBaseStage{}
		defer claim.base.stop()
	}
	workCtx := context.WithValue(ctx, imagePreparationClaimKey{}, claim)
	return h.resumeImagePreparation(workCtx, images, app, dep, p)
}

// settleImagePreparation ends a claimed preparation attempt. A runtime base
// that another node changed is left for the recovery loop within its retry
// window; any other error that is not recoverable fails the deployment.
func (h *Handler) settleImagePreparation(ctx context.Context, depID string, errp *error) {
	err := *errp
	if errors.Is(err, errRuntimeBaseStale) && ctx.Err() == nil && h.runtimeBaseRetries.hold(depID) {
		if h.log != nil {
			h.log.Warn("imaged: runtime base changed on another node; preparation resumes later",
				"deployment", depID, "retry_in", runtimeBaseRetryEvery, "err", err)
		}
		*errp = imageRecoveryError(err)
		return
	}
	h.runtimeBaseRetries.forget(depID)
	if ctx.Err() == nil && !errors.Is(err, errImagePreparationRecovery) &&
		!errors.Is(err, state.ErrConflict) && !errors.Is(err, state.ErrInvalidStateTransition) {
		h.markFailedOnUnhandledError(ctx, depID, errp)
	}
}

func (h *Handler) resumeImagePreparation(ctx context.Context, images state.DeploymentImagePreparationStore, app state.App, dep state.Deployment, p state.ImagePreparation) (err error) {
	resumedAt := string(p.Phase)
	ctx, timing := withPhaseTimer(ctx, preparationTimingKey{})
	defer func() {
		if err == nil && h.log != nil {
			attrs := []any{
				"deployment", dep.ID, "app", app.Slug, "resumed_at", resumedAt,
			}
			claim, _ := ctx.Value(imagePreparationClaimKey{}).(imagePreparationClaim)
			if claim.base != nil && claim.base.used {
				attrs = append(attrs, "runtime_base_parallel", true, "runtime_base_stage_ms", claim.base.elapsed.Milliseconds())
			} else {
				attrs = append(attrs, "runtime_base_parallel", false)
			}
			h.log.Info("imaged: image preparation timing", append(attrs, timing.attrs()...)...)
		}
	}()
	var replicatedKey string
	if p.Phase == state.ImagePreparing {
		replicatedKey, err = h.prepareImageLayer(ctx, images, app, dep, p)
		if err != nil {
			return err
		}
		markPreparationPhase(ctx, "layer")
		p.Phase = state.ImageLayerPublished
	}
	// Always reload the final artifact and current status. The original input
	// exists only in the private checkpoint and must never be scanned as ext4.
	current, err := h.store.DeploymentByID(ctx, dep.ID)
	if err != nil {
		return imageRecoveryError(err)
	}
	if current.Status.IsTerminal() || current.Status == state.DeployLive {
		return nil
	}
	if p.Phase == state.ImageLayerPublished {
		if err := h.prepareImageScan(ctx, images, app, current, p, replicatedKey); err != nil {
			return err
		}
		p.Phase = state.ImageScanComplete
	}
	if p.Phase != state.ImageScanComplete {
		return errors.New("imaged: unsupported image preparation checkpoint")
	}
	if err := h.finishImageHandoff(ctx, images, current, p); err != nil {
		return err
	}
	markPreparationPhase(ctx, "handoff")
	return nil
}

func (h *Handler) prepareImageLayer(ctx context.Context, images state.DeploymentImagePreparationStore, app state.App, dep state.Deployment, p state.ImagePreparation) (replicatedKey string, err error) {
	ctx, timing := withLayerTiming(ctx)
	defer func() {
		if err == nil && h.log != nil {
			h.log.Info("imaged: layer timing", append([]any{
				"deployment", dep.ID, "app", app.Slug, "kind", dep.Kind,
			}, timing.attrs()...)...)
		}
	}()
	input := dep
	input.RootfsPath, input.RootfsKey, input.RootfsBytes = p.InputPath, p.InputKey, p.InputBytes
	lease, exported, err := buildexport.AcquireArtifact(input.RootfsPath)
	if errors.Is(err, buildexport.ErrBusy) {
		return "", imageRecoveryError(err)
	}
	if err != nil {
		return "", fmt.Errorf("imaged: acquire image preparation input: %w", err)
	}
	if exported {
		defer func() {
			if err := lease.Close(); err != nil {
				h.log.Warn("imaged: release preparation input", "deployment", dep.ID, "err", err)
			}
		}()
	}
	defer h.releaseBuildCacheLease(ctx, input)
	if err := h.openImagePreparationStage(ctx, app, dep); err != nil {
		return "", err
	}
	acct, err := state.AppResourceAccount(ctx, h.store, app)
	if err != nil {
		return "", err
	}
	markLayerPhase(ctx, "open")
	publication := &imagePublication{deploymentID: dep.ID}
	buildCtx := context.WithValue(ctx, imagePublicationKey{}, publication)
	if err := h.buildSnapshotBootLayer(buildCtx, app, input, acct); err != nil {
		return "", err
	}
	if publication.path == "" || publication.key == "" {
		return "", errors.New("imaged: image assembly did not produce a rootfs publication")
	}
	if err := h.publishPreparedImage(ctx, images, p, publication); err != nil {
		return "", imageRecoveryError(err)
	}
	markLayerPhase(ctx, "checkpoint")
	h.handoffMetrics.commit("layer_published")
	return publication.replicatedKey, nil
}

func (h *Handler) openImagePreparationStage(ctx context.Context, app state.App, dep state.Deployment) error {
	var stages state.StageState
	if len(dep.StageState) > 0 {
		if err := json.Unmarshal(dep.StageState, &stages); err != nil {
			return err
		}
	}
	from := stages.Current
	if from == "" {
		from = state.StageDependencyRestore
	}
	if from != state.StageDependencyRestore && from != state.StageSourceDownload && from != state.StageImageBuild {
		return fmt.Errorf("imaged: unsupported image preparation stage %q", from)
	}
	if dep.Status == state.DeployImaging && from == state.StageImageBuild {
		return nil
	}
	if from == state.StageImageBuild {
		return h.transition(ctx, dep.ID, state.DeployImaging, "")
	}
	return h.transitionWithStage(ctx, dep.ID, from, state.StageImageBuild, state.DeployImaging, "", hostingFlowForApp(app))
}

func (h *Handler) buildSnapshotBootLayer(ctx context.Context, app state.App, dep state.Deployment, acct state.Account) error {
	switch dep.Kind {
	case state.DeploymentKindImage:
		if app.Type == state.AppTypeFunction {
			return h.buildFunctionLayer(ctx, app, dep, acct, nil)
		}
		return h.buildImageLayer(ctx, app, dep, acct)
	case state.DeploymentKindTarball, state.DeploymentKindDockerfile, state.DeploymentKindGitHub, state.DeploymentKindPreview:
		return h.consumeSourceBuild(ctx, app, dep, acct)
	default:
		return fmt.Errorf("imaged: snapshot_boot: unknown deployment kind %q", dep.Kind)
	}
}

// Record only a successful synchronous transfer of this attempt's main
// layer. Sidecars and asynchronous uploads call replicateLayer directly.
func (h *Handler) replicateAssembledLayer(ctx context.Context, key string) error {
	if err := h.replicateLayer(ctx, key); err != nil {
		return err
	}
	if p, ok := ctx.Value(imagePublicationKey{}).(*imagePublication); ok && p.key == key && h.replicator != nil {
		p.replicatedKey = key
	}
	return nil
}

func (h *Handler) prepareImageScan(ctx context.Context, images state.DeploymentImagePreparationStore, app state.App, dep state.Deployment, p state.ImagePreparation, replicatedKey string) error {
	// A fresh assembly transferred the signed layer before publishing its
	// checkpoint. A resumed attempt has no such evidence and must transfer
	// again, as must a different rootfs returned by the store.
	if replicatedKey == "" || replicatedKey != dep.RootfsKey {
		if err := h.replicateLayer(ctx, dep.RootfsKey); err != nil {
			return imageRecoveryError(err)
		}
	}
	markPreparationPhase(ctx, "replicate")
	h.announceLayerPublished(ctx, app.ID, dep)
	if err := h.ensureDeploymentRuntimeBaseForDeployment(ctx, app, dep); err != nil {
		return err
	}
	markPreparationPhase(ctx, "runtime_base")
	var stages state.StageState
	if len(dep.StageState) > 0 {
		if err := json.Unmarshal(dep.StageState, &stages); err != nil {
			return err
		}
	}
	if stages.Current != state.StageSecurityScan {
		if err := h.transitionWithStage(ctx, dep.ID, state.StageImageBuild, state.StageSecurityScan, state.DeployImaging, "", hostingFlowForApp(app)); err != nil {
			return err
		}
	}
	// The stage still records the security gate; a scan the app does not
	// gate on runs after the handoff (ADR-075 amendment 2026-11-17).
	if h.deployScanGatesHandoff(ctx, app, dep) {
		if err := h.runDeployScan(ctx, app, dep); err != nil {
			return err
		}
		markPreparationPhase(ctx, "scan")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := images.AdvanceImagePreparation(ctx, dep.ID, p.ClaimToken, state.ImageLayerPublished, state.ImageScanComplete); err != nil {
		return imageRecoveryError(err)
	}
	h.handoffMetrics.commit("scan_complete")
	return nil
}

func (h *Handler) finishImageHandoff(ctx context.Context, images state.DeploymentImagePreparationStore, dep state.Deployment, p state.ImagePreparation) error {
	current, err := h.store.DeploymentByID(ctx, dep.ID)
	if err != nil {
		return imageRecoveryError(err)
	}
	if current.Status.IsTerminal() || current.Status == state.DeployLive {
		return nil
	}
	dep = current
	app, err := state.AppForDeployment(ctx, h.store, dep)
	if err != nil {
		return imageRecoveryError(err)
	}
	app, err = state.AppForDeploymentRuntime(app, dep)
	if err != nil {
		return err
	}
	if err := h.validatePreparedImageScan(ctx, app, dep); err != nil {
		return err
	}

	var stages state.StageState
	if len(dep.StageState) > 0 {
		if err := json.Unmarshal(dep.StageState, &stages); err != nil {
			return err
		}
	}
	// Repair the status-to-stage crash window without replaying a completed
	// stage or moving an already-running readiness check backwards.
	if dep.Status != state.DeploySnapshotting || stages.Current == state.StageSecurityScan {
		if err := h.transitionWithStage(ctx, dep.ID, state.StageSecurityScan, state.StageSnapshotPrepare, state.DeploySnapshotting, "", hostingFlowForApp(app)); err != nil {
			return imageRecoveryError(err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// A successful release-task admission is also a durable handoff; its
	// existing terminal outbox notification owns the later snapshot_prime.
	if err := h.handoffSnapshotPrime(ctx, app, dep); err != nil {
		return imageRecoveryError(err)
	}
	current, err = h.store.DeploymentByID(ctx, dep.ID)
	if err != nil {
		return imageRecoveryError(err)
	}
	if current.Status.IsTerminal() || current.Status == state.DeployLive {
		return nil
	}
	if err := images.AdvanceImagePreparation(ctx, dep.ID, p.ClaimToken, state.ImageScanComplete, state.ImageHandedOff); err != nil {
		return imageRecoveryError(err)
	}
	h.handoffMetrics.commit("handed_off")
	// Started only once the handoff is durable, so a crash before it
	// resumes here and queues the scan exactly once.
	if current.ScanStatus == "" && !h.deployScanGatesHandoff(ctx, app, current) {
		h.startDeferredDeployScan(ctx, app, current)
	}
	return nil
}

func transitionImagePreparation(ctx context.Context, id string, status state.DeploymentStatus) (bool, error) {
	claim, ok := ctx.Value(imagePreparationClaimKey{}).(imagePreparationClaim)
	if !ok || claim.id != id {
		return false, nil
	}
	return true, claim.store.TransitionImagePreparation(ctx, id, claim.token, status)
}

// Direct OCI deployments enter the same durable preparation pipeline. A
// checkpoint records the input reference before the first imaging transition.
func (h *Handler) handleDeployment(ctx context.Context, p deploymentChangedPayload) error {
	if p.Kind != string(state.DeploymentKindImage) {
		return nil
	}
	if _, ok := h.store.(state.DeploymentImagePreparationStore); !ok {
		return h.handleDeploymentLegacy(ctx, p)
	}
	return h.handleSnapshotBoot(ctx, snapshotBootPayload{AppID: p.AppID, DeploymentID: p.To, NodeID: h.nodeName})
}

// A completed checkpoint must not bypass a tightened policy or the existing
// five-minute freshness gate after a long restart. Reuse only matching fresh
// evidence about the bytes still stored; otherwise refresh the scan alone.
func (h *Handler) validatePreparedImageScan(ctx context.Context, app state.App, dep state.Deployment) error {
	if app.SecurityPolicy != api.AppSecurityPolicyEnforce {
		return nil
	}
	var result ScanResult
	if json.Unmarshal(dep.ScanResult, &result) == nil && checkVerifiedScanGate(app.SecurityPolicy, dep, dep.ScanStatus, &result) == nil {
		be, err := h.storageFor()
		if err != nil {
			return err
		}
		digest, hashErr := h.digestStoredScanArtifact(ctx, be, app, dep)
		if hashErr == nil && digest == result.ArtifactDigest && checkVerifiedScanGate(app.SecurityPolicy, dep, dep.ScanStatus, &result) == nil {
			return nil
		}
	}
	return h.runDeployScan(ctx, app, dep)
}
