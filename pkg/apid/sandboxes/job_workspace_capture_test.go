package sandboxes

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"testing/synctest"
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

type captureCompletingFixture struct {
	WorkspaceCaptureStore
	key      string
	complete func()
}

func (s *captureCompletingFixture) GetIdempotent(ctx context.Context, account, key string) (int, []byte, error) {
	if key == s.key {
		s.complete()
	}
	return s.WorkspaceCaptureStore.GetIdempotent(ctx, account, key)
}

func TestWorkspaceCaptureRechecksSnapshotAfterCompletion(t *testing.T) {
	for _, deleted := range []bool{false, true} {
		name := "ready"
		if deleted {
			name = "deleted"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			acct := state.Account{ID: "account"}
			now := time.Now()
			snapshots := &captureSnapshotFixture{snapshot: agentstore.SandboxSnapshot{
				ID: "snapshot", SandboxID: "sandbox", State: agentstore.SandboxSnapshotPending,
				ExpiresAt: now.Add(time.Hour),
			}}
			receipt := workspaceCaptureReceipt{SnapshotID: snapshots.snapshot.ID, AttemptID: "attempt",
				Request: api.SandboxJobWorkspaceRerunRequest{SandboxJobWorkspaceSource: api.SandboxJobWorkspaceSource{SandboxID: snapshots.snapshot.SandboxID}}}
			key := workspaceCaptureCompletionKey(receipt)
			store := state.NewMemStore()
			completing := &captureCompletingFixture{
				WorkspaceCaptureStore: store, key: key,
				complete: func() {
					snapshots.snapshot.State = agentstore.SandboxSnapshotReady
					if deleted {
						snapshots.snapshot.DeleteRequestedAt = &now
					}
					if err := store.PutIdempotent(ctx, acct.ID, key, http.StatusCreated, []byte(receipt.SnapshotID)); err != nil {
						t.Fatal(err)
					}
				},
			}
			h := &Handler{Store: snapshots, WorkspaceCaptures: completing}
			id, err := h.advanceWorkspaceCapture(ctx, acct, receipt, false)
			if deleted {
				if id != "" || !errors.Is(err, agentstore.ErrSnapshotUnavailable) {
					t.Fatalf("deleted capture = %q, %v", id, err)
				}
				return
			}
			if id != receipt.SnapshotID || err != nil {
				t.Fatalf("completed capture = %q, %v", id, err)
			}
		})
	}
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
	marker, err := json.Marshal(workspaceCaptureDispatch{ActiveUntil: time.Now().Add(workspaceCaptureDispatchLease())})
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

func TestWorkspaceCaptureReclaimsPublishedMarkerWithoutStartup(t *testing.T) {
	for _, name := range []string{"startup lease", "legacy marker"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			acct := state.Account{ID: "account"}
			now := time.Now()
			store := state.NewMemStore()
			h := &Handler{Store: &captureSnapshotFixture{}, WorkspaceCaptures: store, Now: func() time.Time { return now }}
			receipt := workspaceCaptureReceipt{SnapshotID: "snapshot", AttemptID: "attempt"}
			key := "sandbox workspace dispatch\n" + receipt.AttemptID
			active := workspaceCaptureDispatch{ActiveUntil: now.Add(workspaceCaptureDispatchLease())}
			if name == "startup lease" {
				active.WorkerID = "worker"
				active.StartupUntil = now.Add(workspaceCaptureClaimLease)
			}
			body, err := json.Marshal(active)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.PutIdempotent(ctx, acct.ID, key, http.StatusAccepted, body); err != nil {
				t.Fatal(err)
			}
			if snapshot, err := h.advanceWorkspaceCapture(ctx, acct, receipt, true); err != nil || snapshot != "" {
				t.Fatalf("poll before the startup deadline = %q, %v", snapshot, err)
			}
			now = now.Add(workspaceCaptureClaimLease)
			// A retry reaches token admission even though the full upload
			// deadline has not arrived. This fixture has no gateway client.
			var problem *api.Problem
			if _, err := h.advanceWorkspaceCapture(ctx, acct, receipt, true); !errors.As(err, &problem) ||
				problem.Detail != "sandbox jobs cannot access the compute service" {
				t.Fatalf("poll after the startup deadline = %v", err)
			}
			if _, _, err := store.GetIdempotent(ctx, acct.ID, key); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("abandoned marker remained after reclaim: %v", err)
			}
		})
	}
}

type captureHeartbeatFault struct {
	WorkspaceCaptureStore
	key       string
	lostReply bool
	lostRead  bool
}

func (s *captureHeartbeatFault) ReplaceIdempotentResponse(ctx context.Context, account, key string, status int, body []byte, nextStatus int, nextBody []byte) (bool, error) {
	updated, err := s.WorkspaceCaptureStore.ReplaceIdempotentResponse(ctx, account, key, status, body, nextStatus, nextBody)
	if err == nil && updated && key == s.key && !s.lostReply {
		s.lostReply = true
		return false, errors.New("heartbeat reply was lost after commit")
	}
	return updated, err
}

func (s *captureHeartbeatFault) GetIdempotent(ctx context.Context, account, key string) (int, []byte, error) {
	if key == s.key && s.lostReply && !s.lostRead {
		s.lostRead = true
		return 0, nil, errors.New("heartbeat verification temporarily unavailable")
	}
	return s.WorkspaceCaptureStore.GetIdempotent(ctx, account, key)
}

func TestWorkspaceCaptureStartupHeartbeatRecoversLostReplyAndStopsAfterTakeover(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		const account, key = "account", "dispatch"
		store := &captureHeartbeatFault{WorkspaceCaptureStore: state.NewMemStore(), key: key}
		h := &Handler{Store: &captureSnapshotFixture{}, WorkspaceCaptures: store}
		active := workspaceCaptureDispatch{
			WorkerID: "first", StartupUntil: time.Now().Add(workspaceCaptureClaimLease),
			ActiveUntil: time.Now().Add(workspaceCaptureDispatchLease()),
		}
		marker, err := json.Marshal(active)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.PutIdempotent(ctx, account, key, http.StatusAccepted, marker); err != nil {
			t.Fatal(err)
		}
		finished := make(chan []byte, 1)
		go func() {
			finished <- h.maintainWorkspaceCaptureStartup(ctx, cancel, account, key, workspaceCaptureReceipt{SnapshotID: "snapshot"}, active, marker)
		}()
		// First the renewal commits without a reply, then its read-back
		// fails. The next tick sees a CAS miss and rediscovers its lease.
		time.Sleep(3 * workspaceCaptureStartupHeartbeat)
		synctest.Wait()
		renewed, err := h.workspaceCaptureDispatch(ctx, account, key)
		if err != nil || !store.lostReply || !store.lostRead || renewed.WorkerID != active.WorkerID ||
			!renewed.StartupUntil.Equal(active.StartupUntil.Add(3*workspaceCaptureStartupHeartbeat)) ||
			!renewed.ActiveUntil.Equal(active.ActiveUntil) {
			t.Fatalf("renewed marker = %+v, %v", renewed, err)
		}

		replacement := renewed
		replacement.WorkerID = "replacement"
		body, err := json.Marshal(replacement)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.PutIdempotent(ctx, account, key, http.StatusAccepted, body); err != nil {
			t.Fatal(err)
		}
		time.Sleep(workspaceCaptureStartupHeartbeat)
		synctest.Wait()
		select {
		case superseded := <-finished:
			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Fatal("superseded startup was still running")
			}
			if replaced, err := store.ReplaceIdempotentResponse(t.Context(), account, key, http.StatusAccepted, superseded,
				http.StatusServiceUnavailable, []byte("late failure")); replaced || err != nil {
				t.Fatalf("superseded worker replaced the current marker: %t, %v", replaced, err)
			}
		default:
			t.Fatal("superseded worker kept renewing its startup lease")
		}
	})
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
