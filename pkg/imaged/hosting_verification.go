package imaged

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

var errHostingVerificationFinalized = errors.New("hosting verification superseded by another transition")

func (h *Handler) verifyHostingCandidate(ctx context.Context, app state.App, dep state.Deployment, required bool, started time.Time) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("hosting verification interrupted: %w", err)
	}
	// The gateway hides an internal app from every public host, so a public
	// smoke can only get 404 until the recovery window fails the deploy
	// (Hunt 14 H14-124). Readiness passed inside the guest before the
	// snapshot was written; the receipt records why no public probe ran.
	if api.NormalizeAppVisibility(app.Visibility) == api.AppVisibilityInternal && dep.StagedResponsePath() == "" {
		smoke := apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeSkipped, Path: HostingHealthPath(app, dep),
			ErrorCode: apihostingreceipt.SmokeErrorInternalApp, Error: "internal app has no public route to verify"}
		return h.finishHostingVerification(ctx, app, dep, smoke, nil, false, started)
	}
	h.releaseCanariesForVerification(ctx, app, dep)
	progress, err := h.beginHostingVerification(ctx, app, dep, started)
	if err != nil {
		return err
	}
	smokeCtx := ctx
	if progress != nil && progress.LastErrorCode == apihostingreceipt.SmokeErrorAuthorizationUnavailable {
		smokeCtx = apihostingreceipt.WithChallengePublicationDeadline(ctx, progress.DeadlineAt)
	} else if progress != nil && apihostingreceipt.IsVerificationRecoveryCode(progress.LastErrorCode) {
		smokeCtx = apihostingreceipt.WithVerificationRecoveryDeadline(ctx, progress.DeadlineAt)
	}
	smoke := apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeSkipped, Path: HostingHealthPath(app, dep), ErrorCode: apihostingreceipt.SmokeErrorNotConfigured}
	var smokeErr error
	if h.hostingSmoke != nil {
		smoke, smokeErr = h.hostingSmoke(smokeCtx, app, dep)
	}
	// Parent cancellation belongs to the consumer, not the candidate. In
	// particular a shutdown must not turn an interrupted probe into a verdict.
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("hosting verification interrupted: %w", err)
	}
	if code := apihostingreceipt.VerificationRecoveryCode(smokeErr); code != "" {
		if crash, ok := h.candidateCrashLoop(ctx, app, dep, smoke.RouteChecks); ok {
			return h.commitHostingFailure(ctx, app, dep, crash, errors.New(crash.Error), started)
		}
		return h.retryHostingVerification(ctx, app, dep, progress, started, code, smokeErr, smoke.RouteChecks)
	}
	if err := h.completeHostingVerification(ctx, dep, progress); err != nil {
		return err
	}
	return h.finishHostingVerification(ctx, app, dep, smoke, smokeErr, required, started)
}

func (h *Handler) finishHostingVerification(ctx context.Context, app state.App, dep state.Deployment, smoke apihostingreceipt.SmokeResult, smokeErr error, required bool, started time.Time) error {
	if smokeErr == nil && smoke.Status == apihostingreceipt.SmokeVerified &&
		dep.PreviewResponseContractSHA() != "" && smoke.PreviewResponseCheck == nil {
		smokeErr = errors.New("the selected PR preview response check did not run")
		smoke.ErrorCode = apihostingreceipt.SmokeErrorVerificationUnavailable
	}
	if spec := dep.MCPDeployBehavior(); smokeErr == nil && spec != nil && smoke.Status != apihostingreceipt.SmokeFailed {
		report := smoke.MCPDeployBehavior
		if report == nil || report.ChecksSHA256 != spec.SHA256 || report.Passed < 1 || report.Failed != 0 || report.Overridden {
			smokeErr = errors.New("the required MCP deployment behavior checks did not pass")
			smoke.ErrorCode = apihostingreceipt.SmokeErrorMCPBehaviorFailed
		}
	}
	if smokeErr == nil && required && smoke.Status != apihostingreceipt.SmokeVerified {
		smoke.Status = apihostingreceipt.SmokeFailed
		if smoke.ErrorCode == "" || h.hostingSmoke == nil {
			smoke.ErrorCode = apihostingreceipt.SmokeErrorVerifierNotConfigured
		}
		if smoke.Error == "" {
			smoke.Error = "public hosting smoke verifier did not verify deployment"
			if h.hostingSmoke == nil {
				smoke.Error = "public hosting smoke verifier is required but not configured"
			}
		}
	}
	if smokeErr == nil {
		smokeErr = hostingSmokeFailure(smoke)
	}
	if smokeErr != nil {
		smoke.Status = apihostingreceipt.SmokeFailed
		if smoke.Error == "" {
			smoke.Error = smokeErr.Error()
		}
		return h.commitHostingFailure(ctx, app, dep, smoke, smokeErr, started)
	}
	// A failed evidence write remains retryable through snapshot_written. It
	// cannot turn a successfully verified candidate into a terminal failure.
	if err := h.persistHostingReceipt(ctx, app, dep, smoke); err != nil {
		return fmt.Errorf("imaged: hosting receipt: %w", err)
	}
	h.observeHostingVerification(app, wire.APIHostingOutcomeComplete, started)
	return nil
}

func (h *Handler) commitHostingFailure(ctx context.Context, app state.App, dep state.Deployment, smoke apihostingreceipt.SmokeResult, smokeErr error, started time.Time) error {
	store, ok := h.store.(state.DeploymentHostingFailureStore)
	if !ok {
		return fmt.Errorf("imaged: atomic hosting failure store is not configured")
	}
	raw, err := apihostingreceipt.Encode(buildHostingReceipt(app, dep, smoke))
	if err != nil {
		return fmt.Errorf("imaged: encode hosting failure: %w", err)
	}
	code := api.CodeDeploymentSmokeFailed
	message := "post-readiness smoke failed: " + smokeErr.Error()
	switch smoke.ErrorCode {
	case apihostingreceipt.SmokeErrorVerificationUnavailable:
		code = api.CodeDeploymentVerificationUnavailable
		message = "hosting verification unavailable: " + smokeErr.Error()
	case apihostingreceipt.SmokeErrorCandidateCrashLoop:
		code = api.CodeAppStartupCrash
		message = smokeErr.Error()
	case apihostingreceipt.SmokeErrorVerificationContractFailed:
		code = api.CodeDeploymentVerificationContractFailed
		message = smokeErr.Error()
	case apihostingreceipt.SmokeErrorMCPContractBreaking:
		code = api.CodeMCPContractBreaking
		message = smokeErr.Error()
	case apihostingreceipt.SmokeErrorMCPToolScanBlocked:
		code = api.CodeMCPToolScanBlocked
		message = smokeErr.Error()
	case apihostingreceipt.SmokeErrorMCPBehaviorFailed:
		code = api.CodeMCPBehaviorFailed
		message = smokeErr.Error()
	case apihostingreceipt.SmokeErrorMCPProbeSecretMissing:
		code = api.CodeMCPProbeSecretMissing
		message = smokeErr.Error()
	}
	changed, err := store.FailDeploymentWithHostingReceipt(ctx, dep.ID, raw, code, message)
	if err != nil {
		return fmt.Errorf("imaged: commit hosting failure: %w", err)
	}
	if !changed {
		// A concurrent cancellation, promotion or earlier finalizer won. Its
		// terminal evidence and lifecycle events belong to that transition.
		return errHostingVerificationFinalized
	}
	h.observeHostingVerification(app, wire.APIHostingOutcomeFailed, started)
	h.notifyDeploymentState(ctx, dep.AppID, dep.ID, state.DeployFailed)
	return fmt.Errorf("imaged: post-readiness smoke: %w", smokeErr)
}

func (h *Handler) observeHostingVerification(app state.App, outcome string, started time.Time) {
	if h.ops != nil {
		h.ops.ObserveAPIHostingPhase(hostingFlowForApp(app), "verified_url", outcome, time.Since(started))
	}
}

// releaseCanariesForVerification frees the rollout grant an older in-flight
// canary holds when this candidate could not otherwise be woken for its smoke
// (ADR-20261030102813 amendment, Hunt 31 H31-4). With the default
// max_concurrency of 1, the serving deployment and the canary use both
// instances the app may run, so the smoke was refused 429 until the recovery
// window failed the deploy. A failure here leaves the verification as it was.
func (h *Handler) releaseCanariesForVerification(ctx context.Context, app state.App, dep state.Deployment) {
	releaser, ok := h.store.(state.CanaryVerificationReleaser)
	if !ok {
		return
	}
	acct, err := state.AppResourceAccount(ctx, h.store, app)
	if err != nil {
		h.log.Warn("hosting verification: read plan for canary release", "deployment_id", dep.ID, "err", err)
		return
	}
	released, err := releaser.ReleaseCanariesForVerification(ctx, dep.ID, api.TrafficSplitMaxReleases(app.MaxConcurrency, acct.Plan))
	if err != nil {
		h.log.Warn("hosting verification: release in-flight canary", "deployment_id", dep.ID, "err", err)
		return
	}
	if len(released) > 0 {
		h.log.Info("hosting verification: superseded in-flight canary to verify a newer candidate",
			"deployment_id", dep.ID, "app_id", app.ID, "released", released)
	}
}
