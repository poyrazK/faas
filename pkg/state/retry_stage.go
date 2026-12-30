package state

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	canarycatalog "github.com/onebox-faas/faas/pkg/api/canary"
)

// RetryStageState reports the actual executable starting point. Intermediate
// files are mutable, node-local outputs; they are not retained checkpoints for
// a new deployment ID. Rebuild prerequisites and rerun all security gates.
func RetryStageState(requested StageName) StageState {
	return StageState{
		Current:             StageSourceDownload,
		History:             []StageStateItem{},
		RetryRequestedStage: requested,
		RetryRestartReason:  "Intermediate stage checkpoints are not retained; rebuilding from the original source or image.",
	}
}

// RetryStageStateAt seeds a retry's actual source stage with the time the new
// attempt was enqueued. RetryStageState remains available for callers that
// only need the declarative restart metadata.
func RetryStageStateAt(requested StageName, startedAt time.Time) StageState {
	state := RetryStageState(requested)
	if startedAt.IsZero() {
		startedAt = time.Now().UTC()
	}
	startedAt = stageTimestamp(startedAt)
	state.CurrentStartedAt = &startedAt
	return state
}

// retryDeploymentInput creates a fresh attempt from the immutable inputs on a
// failed deployment. Mutable execution state is reset: canaries restart at
// their first rung with a new soak timer, service rollouts restart their
// readiness gate, and prior wake/scan/failure state stays on the old row.
func retryDeploymentInput(src Deployment, now time.Time, legacyServiceMode ...bool) (Deployment, error) {
	if src.EnvironmentWorkloadManaged() {
		return Deployment{}, ErrInvalidArgument
	}
	// A live source is deployed again to read newer volume versions
	// (ADR-20261228093500 §2). apid offers a retry only for a failed one.
	if src.Status != DeployFailed && src.Status != DeployLive {
		return Deployment{}, fmt.Errorf("%w: deployment %s has status %s", ErrConflict, src.ID, src.Status)
	}

	canaryPreset := src.CanaryPreset
	if canaryPreset == "" {
		canaryPreset = "none"
	}
	intent, err := readDeploymentRetryIntent(src)
	if err != nil {
		return Deployment{}, err
	}
	if intent == nil {
		// A legacy failed explicit zero could have requested any percentage.
		// Canary ladders retain their first rung independently of live weights.
		if src.CanaryTotalSteps == 0 && src.TrafficPercentExplicit && src.TrafficPercent == 0 {
			return Deployment{}, ErrRetryIntentUnavailable
		}
		fallback := newDeploymentRetryIntent(src)
		fallback.ServiceRollout = src.CanaryTotalSteps == 0 && (IsServiceRollout(src) || len(legacyServiceMode) > 0 && legacyServiceMode[0] && !src.TrafficPercentExplicit)
		intent = &fallback
	}
	trafficPercent := intent.TrafficPercent
	if src.CanaryTotalSteps > 0 {
		preset, err := deploymentCanaryPreset(src, canaryPreset)
		if err != nil {
			return Deployment{}, err
		}
		if preset.TotalSteps() != src.CanaryTotalSteps {
			return Deployment{}, fmt.Errorf("retry deployment %s: canary preset %q has %d stages, row records %d", src.ID, canaryPreset, preset.TotalSteps(), src.CanaryTotalSteps)
		}
		first, ok := preset.StageAt(0)
		if !ok {
			return Deployment{}, fmt.Errorf("retry deployment %s: canary preset %q has no first stage", src.ID, canaryPreset)
		}
		trafficPercent = first.Percent
	}

	stepStartedAt := now.UTC()
	rolloutState := "pending"
	var rolloutStartedAt *time.Time
	if intent.ServiceRollout && src.CanaryTotalSteps == 0 {
		rolloutState = "rolling_out"
		trafficPercent = 0
		started := stepStartedAt
		rolloutStartedAt = &started
	}
	var fullRootfsOverride *bool
	if src.FullRootfsOverride != nil {
		value := *src.FullRootfsOverride
		fullRootfsOverride = &value
	}
	imageDigest := src.ImageDigest
	if src.Kind != DeploymentKindImage && src.Kind != "" {
		// A source retry rebuilds its artifact. Its previous OCI digest is an
		// output, while a registry image's digest remains its immutable input.
		imageDigest = ""
	}

	return Deployment{
		AppID:                  src.AppID,
		ImageDigest:            imageDigest,
		Kind:                   src.Kind,
		SourcePath:             src.SourcePath,
		SourceRoot:             src.SourceRoot,
		SourceBytes:            src.SourceBytes,
		SourceSHA256:           src.SourceSHA256,
		Handler:                src.Handler,
		SourceURL:              src.SourceURL,
		CommitSHA:              src.CommitSHA,
		GitHubSourceRef:        src.GitHubSourceRef,
		GitHubInstallationID:   src.GitHubInstallationID,
		OverrideEntrypoint:     append([]string(nil), src.OverrideEntrypoint...),
		OverrideCmd:            append([]string(nil), src.OverrideCmd...),
		OverrideEnv:            append(json.RawMessage(nil), src.OverrideEnv...),
		OverrideEnvSecrets:     append(json.RawMessage(nil), src.OverrideEnvSecrets...),
		OverridePort:           src.OverridePort,
		OverrideHealthcheck:    append(json.RawMessage(nil), src.OverrideHealthcheck...),
		OverrideLivenessProbe:  append(json.RawMessage(nil), src.OverrideLivenessProbe...),
		OverrideReadinessProbe: append(json.RawMessage(nil), src.OverrideReadinessProbe...),
		OverrideMainDependsOn:  append(json.RawMessage(nil), src.OverrideMainDependsOn...),
		Sidecars:               append(json.RawMessage(nil), src.Sidecars...),
		Workflows:              append(json.RawMessage(nil), src.Workflows...),
		FullRootfsAllowAuto:    retryFullRootfsAllowAuto(src),
		FullRootfsOverride:     fullRootfsOverride,
		MinInstances:           src.MinInstances,
		TrafficPercent:         trafficPercent,
		TrafficPercentExplicit: intent.TrafficPercentExplicit,
		Scope:                  src.Scope,
		Priority:               src.Priority,
		DeployedVia:            src.DeployedVia,
		DeployedByUserID:       src.DeployedByUserID,
		DeployedFromIP:         src.DeployedFromIP,
		PusherLogin:            src.PusherLogin,
		Reason:                 src.Reason,
		Tag:                    src.Tag,
		DeployedBy:             src.DeployedBy,
		PRNumber:               src.PRNumber,
		RollbackOn5xx:          src.RollbackOn5xx,
		DisableStartupCPUBoost: src.DisableStartupCPUBoost,
		CanaryPreset:           canaryPreset,
		CanaryStep:             0,
		CanaryTotalSteps:       src.CanaryTotalSteps,
		CanaryStepStartedAt:    &stepStartedAt,
		CanaryStages:           append(json.RawMessage(nil), src.CanaryStages...),
		InferredProfile:        append(json.RawMessage(nil), src.InferredProfile...),
		ReleaseCommand:         append([]string(nil), src.ReleaseCommand...),
		ReleaseCommandShell:    src.ReleaseCommandShell,
		RolloutState:           rolloutState,
		RolloutStartedAt:       rolloutStartedAt,
		RolloutCompletedAt:     nil,
		RolloutAbortedAt:       nil,
		RolloutAbortedReason:   "",
		Status:                 DeployPending,
	}, nil
}

// deploymentCanaryPreset resolves the ladder a deployment row recorded: a
// catalog preset by name, or its persisted custom stages.
// legacyFreeFullRootfsRefusal is the failure text imaged wrote while Free
// deployments defaulted full_rootfs_allow_auto to false (before the ADR-147
// amendment of 2026-11-28).
const legacyFreeFullRootfsRefusal = "plan free does not auto-dispatch to full-rootfs"

// retryFullRootfsAllowAuto keeps the failed deployment's full-rootfs choice,
// except for a Free deployment that the old default refused: its stored false
// was the plan default, not a customer opt-out, so the retry takes the current
// default and deploys the image. Explicit false was a no-op on Free then.
func retryFullRootfsAllowAuto(src Deployment) bool {
	return src.FullRootfsAllowAuto || strings.Contains(src.Error, legacyFreeFullRootfsRefusal)
}

func deploymentCanaryPreset(src Deployment, name string) (canarycatalog.Preset, error) {
	if name != "custom" {
		preset, ok := canarycatalog.LookupPreset(name)
		if !ok {
			return canarycatalog.Preset{}, fmt.Errorf("deployment %s: unknown canary preset %q", src.ID, name)
		}
		return preset, nil
	}
	var stages []canarycatalog.CustomStage
	if err := json.Unmarshal(src.CanaryStages, &stages); err != nil {
		return canarycatalog.Preset{}, fmt.Errorf("deployment %s: decode custom canary stages: %w", src.ID, err)
	}
	preset, err := canarycatalog.LookupCustomPreset(stages)
	if err != nil {
		return canarycatalog.Preset{}, fmt.Errorf("deployment %s: validate custom canary stages: %w", src.ID, err)
	}
	return preset, nil
}
