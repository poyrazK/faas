package imaged

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 005
// TestDeploymentReadyActivatesAfterFailedPrimeCapture pins deploy-path
// review P13 on the imaged side: a request deployment whose prime booted
// healthy and whose capture failed goes live on the STOPPED-instance proof,
// with no snapshot published, so its first request cold boots.
func TestDeploymentReadyActivatesAfterFailedPrimeCapture(t *testing.T) {
	store, handler, app, dep := seedModeActivation(t, api.ExecutionModeRequest)
	if err := handler.handleDeploymentReady(context.Background(), failedCaptureReady(t, store, app, dep)); err != nil {
		t.Fatalf("handleDeploymentReady(failed capture): %v", err)
	}
	updated, _ := store.DeploymentByID(context.Background(), dep.ID)
	if updated.Status != state.DeployLive {
		t.Fatalf("deployment status = %q; want live", updated.Status)
	}
	if _, err := store.LatestSnapshot(context.Background(), dep.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("failed-capture activation published a snapshot: %v", err)
	}
}

// adr: 20261219120000
// TestDeploymentReadyFailedCaptureIsSmokedLikeASnapshot: a request
// deployment that goes live without a snapshot is checked by the required
// public hosting smoke first, and its hosting receipt records it. Before,
// this path skipped both, so a broken release could go live unverified and
// its receipt read smoke: null (journey TestSandboxBrowserAccess, prod
// 2026-12-19).
func TestDeploymentReadyFailedCaptureIsSmokedLikeASnapshot(t *testing.T) {
	store, handler, app, dep := seedModeActivation(t, api.ExecutionModeRequest)
	var smoked []string
	handler.WithHostingSmokeRequired(true).WithHostingSmoke(func(_ context.Context, _ state.App, d state.Deployment) (apihostingreceipt.SmokeResult, error) {
		smoked = append(smoked, d.ID)
		return apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeVerified, Path: "/", StatusCode: 200}, nil
	})
	if err := handler.handleDeploymentReady(context.Background(), failedCaptureReady(t, store, app, dep)); err != nil {
		t.Fatalf("handleDeploymentReady(failed capture): %v", err)
	}
	if len(smoked) != 1 || smoked[0] != dep.ID {
		t.Fatalf("hosting smoke ran for %v; want once for %s", smoked, dep.ID)
	}
	updated, _ := store.DeploymentByID(context.Background(), dep.ID)
	if updated.Status != state.DeployLive {
		t.Fatalf("deployment status = %q; want live", updated.Status)
	}
	receipt, err := apihostingreceipt.Decode(updated.APIHostingReceipt)
	if err != nil || receipt.Smoke.Status != apihostingreceipt.SmokeVerified {
		t.Fatalf("hosting receipt %s (%v); want a verified smoke", updated.APIHostingReceipt, err)
	}
}

// TestDeploymentReadyFailedCaptureSmokeFailureFailsTheDeployment: a
// candidate the public smoke cannot verify does not go live.
func TestDeploymentReadyFailedCaptureSmokeFailureFailsTheDeployment(t *testing.T) {
	store, handler, app, dep := seedModeActivation(t, api.ExecutionModeRequest)
	handler.WithHostingSmokeRequired(true).WithHostingSmoke(func(context.Context, state.App, state.Deployment) (apihostingreceipt.SmokeResult, error) {
		return apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeFailed, Path: "/", StatusCode: 500,
			Error: "health probe returned HTTP 500"}, nil
	})
	ready := failedCaptureReady(t, store, app, dep)
	_ = handler.handleDeploymentReady(context.Background(), ready)
	updated, _ := store.DeploymentByID(context.Background(), dep.ID)
	if updated.Status != state.DeployFailed {
		t.Fatalf("deployment status = %q after a failed smoke; want failed", updated.Status)
	}
	// The outbox redelivers after an error: the redelivery is acked, not
	// refused on the deployment's terminal status until the retry cap.
	if err := handler.handleDeploymentReady(context.Background(), ready); err != nil {
		t.Fatalf("redelivery after the failed smoke = %v; want acked", err)
	}
}

// TestDeploymentReadyProofLostDuringSmokeRetryFailsTheDeployment: smoke
// retries come by redelivery, which re-checks the STOPPED-instance proof.
// A proof lost between retries fails the deployment instead of leaving it
// snapshotting for good.
func TestDeploymentReadyProofLostDuringSmokeRetryFailsTheDeployment(t *testing.T) {
	store, handler, app, dep := seedModeActivation(t, api.ExecutionModeRequest)
	handler.WithHostingSmokeRequired(true).WithHostingSmoke(func(context.Context, state.App, state.Deployment) (apihostingreceipt.SmokeResult, error) {
		return apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeFailed, Path: "/"},
			&apihostingreceipt.VerificationUnavailableError{Code: apihostingreceipt.SmokeErrorGatewayUnavailable}
	})
	ready := failedCaptureReady(t, store, app, dep)
	if err := handler.handleDeploymentReady(context.Background(), ready); err == nil {
		t.Fatal("a recoverable smoke error was acked; want a retry")
	}
	pending, _ := store.DeploymentByID(context.Background(), dep.ID)
	if pending.Status != state.DeploySnapshotting || !state.DeploymentHostingVerificationPending(pending) {
		t.Fatalf("after a recoverable smoke error: status %q, verification pending %v; want snapshotting and pending",
			pending.Status, state.DeploymentHostingVerificationPending(pending))
	}
	if err := store.UpdateInstanceState(t.Context(), ready.InstanceID, "parked"); err != nil {
		t.Fatal(err)
	}
	if err := handler.handleDeploymentReady(context.Background(), ready); err != nil {
		t.Fatalf("redelivery with the proof lost = %v; want the deployment failed and acked", err)
	}
	updated, _ := store.DeploymentByID(context.Background(), dep.ID)
	if updated.Status != state.DeployFailed || updated.ErrorCode != api.CodeDeploymentVerificationUnavailable {
		t.Fatalf("deployment %q (%s); want failed with %s", updated.Status, updated.ErrorCode, api.CodeDeploymentVerificationUnavailable)
	}
}

// TestDeploymentReadyJobIsNotSmoked: a job has no public HTTP route, so its
// no-snapshot activation stays unsmoked.
func TestDeploymentReadyJobIsNotSmoked(t *testing.T) {
	store, handler, _, dep := seedModeActivation(t, api.ExecutionModeJob)
	handler.WithHostingSmoke(func(context.Context, state.App, state.Deployment) (apihostingreceipt.SmokeResult, error) {
		t.Error("a job deployment was smoked")
		return apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeVerified}, nil
	})
	if err := handler.handleDeploymentReady(context.Background(), deploymentReadyPayload{
		DeploymentID: dep.ID, ExecutionMode: api.ExecutionModeJob,
	}); err != nil {
		t.Fatalf("handleDeploymentReady(job): %v", err)
	}
	if updated, _ := store.DeploymentByID(context.Background(), dep.ID); updated.Status != state.DeployLive {
		t.Fatalf("job deployment status = %q; want live", updated.Status)
	}
}

// failedCaptureReady leaves the STOPPED-instance proof of a healthy prime
// whose capture failed, and returns schedd's deployment_ready for it.
func failedCaptureReady(t *testing.T, store *state.MemStore, app state.App, dep state.Deployment) deploymentReadyPayload {
	t.Helper()
	node, err := store.ComputeNodeByName(t.Context(), state.DefaultLocalNodeName)
	if err != nil {
		t.Fatal(err)
	}
	instance, err := store.CreateInstanceWithMode(t.Context(), app.ID, dep.ID,
		string(state.StateColdBooting), app.RAMMB, node.ID, uuid.NewString(), string(state.InstanceModeNormal))
	if err != nil {
		t.Fatal(err)
	}
	values, err := store.RuntimeAppValuesForDeployment(t.Context(), app.AccountID, app.ID, dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	fence, err := state.NewRuntimeAppConfigFence(values)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.PublishOwnedInstanceRuntime(t.Context(), state.RuntimeInstancePublication{
		AccountID: app.AccountID, AppID: app.ID, InstanceID: instance.ID, NodeID: node.ID, WakeID: instance.WakeID,
		ExpectedState: "cold_booting", Netns: "capture-failed-prime", HostIP: "10.0.0.1", GuestUID: 20002, Fence: fence.SecretFence, ConfigFence: fence,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateInstanceState(t.Context(), instance.ID, "stopped"); err != nil {
		t.Fatal(err)
	}
	return deploymentReadyPayload{DeploymentID: dep.ID, ExecutionMode: api.ExecutionModeRequest,
		InstanceID: instance.ID, NoSnapshotReason: state.SnapshotPrimeCaptureFailedReason}
}
