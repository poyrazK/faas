package sandboxes

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type captureSnapshotFixture struct {
	Store
	snapshot agentstore.SandboxSnapshot
}

func (s *captureSnapshotFixture) SandboxSnapshot(_ context.Context, _, _ string) (agentstore.SandboxSnapshot, error) {
	if s.snapshot.ID == "" {
		return s.snapshot, agentstore.ErrNotFound
	}
	return s.snapshot, nil
}

func (s *captureSnapshotFixture) RequestPendingSandboxWorkspaceCaptureDelete(_ context.Context, snap agentstore.SandboxSnapshot) (bool, error) {
	if snap.ID != s.snapshot.ID || s.snapshot.State != agentstore.SandboxSnapshotPending {
		return false, nil
	}
	deleted := snap.CreatedAt.Add(workspaceCaptureDispatchLease())
	s.snapshot.DeleteRequestedAt = &deleted
	return true, nil
}

type captureClaimFixture struct {
	WorkspaceCaptureStore
	lease time.Duration
}

func (s *captureClaimFixture) ReserveIdempotentRequest(_ context.Context, _, _ string, _ []byte, lease time.Duration) (state.IdempotencyReservation, error) {
	s.lease = lease
	return state.IdempotencyReservation{InFlight: true}, nil
}

func TestWorkspaceCaptureUsesShortDispatchReservation(t *testing.T) {
	claims := &captureClaimFixture{WorkspaceCaptureStore: state.NewMemStore()}
	h := &Handler{Store: &captureSnapshotFixture{}, WorkspaceCaptures: claims}
	receipt := workspaceCaptureReceipt{SnapshotID: "snapshot", AttemptID: "attempt"}
	var problem *api.Problem
	if _, err := h.advanceWorkspaceCapture(t.Context(), state.Account{ID: "account"}, receipt, false); !errors.As(err, &problem) || problem.Code != api.CodeSandboxWorkspaceCaptureBusy {
		t.Fatalf("unpublished claim = %v", err)
	}
	if claims.lease <= 0 || claims.lease > 2*api.SandboxWorkspaceCaptureTimeout {
		t.Fatalf("unpublished claim lease = %s", claims.lease)
	}
}

func TestWorkspaceCaptureBackpressureSeparatesNewAndActiveWork(t *testing.T) {
	ctx := t.Context()
	acct := state.Account{ID: "account"}
	h := &Handler{Store: &captureSnapshotFixture{}, WorkspaceCaptures: state.NewMemStore()}
	h.captureSlotsOnce.Do(func() {
		h.captureSlots = make(chan struct{}, 1)
		h.captureSlots <- struct{}{}
	})
	receipt := workspaceCaptureReceipt{SnapshotID: "snapshot", AttemptID: "attempt"}
	var busy *api.Problem
	if _, err := h.advanceWorkspaceCapture(ctx, acct, receipt, false); !errors.As(err, &busy) || busy.Code != api.CodeSandboxWorkspaceCaptureBusy {
		t.Fatalf("busy admission = %v", err)
	}
	marker, err := json.Marshal(workspaceCaptureDispatch{ActiveUntil: time.Now().Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.WorkspaceCaptures.PutIdempotent(ctx, acct.ID, "sandbox workspace dispatch\n"+receipt.AttemptID, http.StatusAccepted, marker); err != nil {
		t.Fatal(err)
	}
	if ready, err := h.advanceWorkspaceCapture(ctx, acct, receipt, false); err != nil || ready != "" {
		t.Fatalf("polling active work with a full replica = %q, %v", ready, err)
	}
}

func TestWorkspaceCaptureRecoversAbandonedPendingReservation(t *testing.T) {
	ctx := t.Context()
	acct := state.Account{ID: "account"}
	now := time.Now()
	store := &captureSnapshotFixture{snapshot: agentstore.SandboxSnapshot{
		ID: "snapshot", AccountID: acct.ID, SandboxID: "sandbox", State: agentstore.SandboxSnapshotPending,
		CreatedAt: now.Add(-workspaceCaptureDispatchLease()), ExpiresAt: now.Add(time.Hour),
	}}
	h := &Handler{Store: store, WorkspaceCaptures: state.NewMemStore(), Now: func() time.Time { return now }}
	receipt := workspaceCaptureReceipt{SnapshotID: store.snapshot.ID, AttemptID: "attempt", Request: api.SandboxJobWorkspaceRerunRequest{
		SandboxJobWorkspaceSource: api.SandboxJobWorkspaceSource{SandboxID: store.snapshot.SandboxID},
	}}
	key := "sandbox workspace dispatch\n" + receipt.AttemptID
	failure := api.ErrCapacity("capture storage failed")
	outcome, err := json.Marshal(workspaceCaptureDispatch{ActiveUntil: now.Add(time.Minute), Failure: failure})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.WorkspaceCaptures.PutIdempotent(ctx, acct.ID, key, failure.Status, outcome); err != nil {
		t.Fatal(err)
	}
	var problem *api.Problem
	if _, err := h.advanceWorkspaceCapture(ctx, acct, receipt, false); !errors.As(err, &problem) || problem.Detail != failure.Detail || store.snapshot.DeleteRequestedAt != nil ||
		len(problem.HasHeader(api.SandboxWorkspaceCaptureOutcomeHeader)) == 0 {
		t.Fatalf("active failed capture = %v, deletion %v", err, store.snapshot.DeleteRequestedAt)
	}
	deletedDuringCapture := now
	store.snapshot.DeleteRequestedAt = &deletedDuringCapture
	if _, err := h.advanceWorkspaceCapture(ctx, acct, receipt, false); !errors.Is(err, agentstore.ErrSnapshotUnavailable) {
		t.Fatalf("a user-deleted pending capture was treated as recoverable: %v", err)
	}
	store.snapshot.DeleteRequestedAt = nil
	now = now.Add(2 * time.Minute)
	if _, err := h.advanceWorkspaceCapture(ctx, acct, receipt, true); !errors.As(err, &problem) || problem.Code != api.CodeSandboxWorkspaceCaptureBusy || store.snapshot.DeleteRequestedAt == nil {
		t.Fatalf("abandoned capture = %v, deletion %v", err, store.snapshot.DeleteRequestedAt)
	}
}

func TestWorkspaceCaptureDoesNotReviveSweptCancellation(t *testing.T) {
	ctx := t.Context()
	acct := state.Account{ID: "account"}
	h := &Handler{Store: &captureSnapshotFixture{}, WorkspaceCaptures: state.NewMemStore()}
	receipt := workspaceCaptureReceipt{SnapshotID: "swept-snapshot", AttemptID: "attempt"}
	if err := h.WorkspaceCaptures.PutIdempotent(ctx, acct.ID, agentstore.SandboxWorkspaceCancellationKey(receipt.SnapshotID), http.StatusNoContent, nil); err != nil {
		t.Fatal(err)
	}
	for _, retry := range []bool{false, true} {
		if _, err := h.advanceWorkspaceCapture(ctx, acct, receipt, retry); !errors.Is(err, agentstore.ErrSnapshotUnavailable) {
			t.Fatalf("advance swept cancellation with retry=%t = %v", retry, err)
		}
	}
}
