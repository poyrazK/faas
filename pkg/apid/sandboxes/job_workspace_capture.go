package sandboxes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const workspaceCapturePollInterval = time.Second

const workspaceCaptureDispatchGrace = time.Minute

// A reservation only covers admission. Once published, the active marker
// protects the worker for the full archive deadline.
const workspaceCaptureClaimLease = 2 * api.SandboxWorkspaceCaptureTimeout

const workspaceCaptureStartupHeartbeat = 30 * time.Second

func workspaceCaptureDispatchLease() time.Duration {
	return api.SandboxWorkspacePersistTimeout() + workspaceCaptureDispatchGrace
}

func workspaceCaptureBusy(detail string) *api.Problem {
	return api.NewProblem(http.StatusServiceUnavailable, api.CodeSandboxWorkspaceCaptureBusy, "Workspace capture unavailable", detail).
		WithHeader("Retry-After", "2")
}

func (h *Handler) advanceWorkspaceCapture(ctx context.Context, acct state.Account, receipt workspaceCaptureReceipt, retry bool) (string, error) {
	if receipt.AttemptID == "" {
		return receipt.SnapshotID, nil
	}
	snap, err := h.workspaceCaptureSnapshot(ctx, acct.ID, receipt)
	if err != nil {
		return "", err
	}
	if snap.State == agentstore.SandboxSnapshotReady {
		return h.completeWorkspaceCapture(ctx, acct.ID, receipt)
	}
	if _, _, err := h.WorkspaceCaptures.GetIdempotent(ctx, acct.ID, workspaceCaptureCompletionKey(receipt)); err == nil {
		// The worker may have finished between the snapshot read and the
		// completion lookup. Revalidate the snapshot before reporting loss.
		completed, err := h.workspaceCaptureSnapshot(ctx, acct.ID, receipt)
		if err != nil {
			return "", err
		}
		if completed.State == agentstore.SandboxSnapshotReady {
			return receipt.SnapshotID, nil
		}
		return "", agentstore.ErrSnapshotUnavailable
	} else if !errors.Is(err, state.ErrNotFound) {
		return "", err
	}

	dispatchKey := "sandbox workspace dispatch\n" + receipt.AttemptID
	dispatch, err := h.workspaceCaptureDispatch(ctx, acct.ID, dispatchKey)
	if err != nil {
		return "", err
	}
	if snap.State == agentstore.SandboxSnapshotPending {
		return "", h.checkPendingWorkspaceCapture(ctx, snap, dispatch)
	}
	if dispatch.startupActive(h.now()) {
		return "", nil
	}
	if dispatch.Failure != nil && !retry {
		return "", dispatch.recordedFailure()
	}

	h.captureSlotsOnce.Do(func() { h.captureSlots = make(chan struct{}, 3) })
	select {
	case h.captureSlots <- struct{}{}:
	default:
		// A receipt reserves the key, not a worker. Never tell callers to
		// wait on work this replica has not accepted.
		return "", workspaceCaptureBusy("all workspace capture workers are busy; retry with the same key")
	}
	started := false
	defer func() {
		if !started {
			<-h.captureSlots
		}
	}()

	// The same reservation holds the active marker or the last outcome.
	// A successful compare-and-swap is required before redispatch.
	reservation, err := h.WorkspaceCaptures.ReserveIdempotentRequest(ctx, acct.ID, dispatchKey, nil, workspaceCaptureClaimLease)
	if err != nil {
		return "", err
	}
	if reservation.InFlight {
		return "", workspaceCaptureBusy("the workspace capture is being admitted; retry with the same key")
	}
	if !reservation.Reserved {
		dispatch, err = readWorkspaceCaptureDispatch(reservation.Status, reservation.Body)
		if err != nil {
			return "", err
		}
		if dispatch.startupActive(h.now()) {
			return "", nil
		}
		if dispatch.Failure != nil && !retry {
			return "", dispatch.recordedFailure()
		}
		reclaimed, err := h.WorkspaceCaptures.ReclaimIdempotent(ctx, acct.ID, dispatchKey, reservation.Status, reservation.Body)
		if err != nil {
			return "", err
		}
		if !reclaimed {
			return "", workspaceCaptureBusy("another request is retrying the workspace capture; retry with the same key")
		}
	}

	// Recheck after taking ownership. A former worker may have recorded
	// the snapshot just before this request claimed the dispatch.
	snap, err = h.workspaceCaptureSnapshot(ctx, acct.ID, receipt)
	if err != nil || snap.ID != "" {
		h.releaseWorkspaceCapture(ctx, acct.ID, dispatchKey)
		if snap.State == agentstore.SandboxSnapshotReady {
			return h.completeWorkspaceCapture(ctx, acct.ID, receipt)
		}
		if err != nil {
			return "", err
		}
		return "", h.checkPendingWorkspaceCapture(ctx, snap, dispatch)
	}
	token, _, err := h.workspaceCaptureToken(ctx, acct, receipt.Request.SandboxJobWorkspaceSource)
	if err != nil {
		h.releaseWorkspaceCapture(ctx, acct.ID, dispatchKey)
		return "", err
	}

	now := h.now()
	active := workspaceCaptureDispatch{
		WorkerID: uuid.NewString(), StartupUntil: now.Add(workspaceCaptureClaimLease),
		ActiveUntil: now.Add(workspaceCaptureDispatchLease()),
	}
	marker, err := json.Marshal(active)
	if err != nil {
		h.releaseWorkspaceCapture(ctx, acct.ID, dispatchKey)
		return "", err
	}
	if err := h.WorkspaceCaptures.PutIdempotent(ctx, acct.ID, dispatchKey, http.StatusAccepted, marker); err != nil {
		// An interrupted write may have committed. Before starting remote
		// work, confirm it is protected by this worker's active marker.
		check, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		status, stored, lookupErr := h.WorkspaceCaptures.GetIdempotent(check, acct.ID, dispatchKey)
		if lookupErr != nil || status != http.StatusAccepted || !bytes.Equal(stored, marker) {
			return "", err
		}
	}
	started = true
	go h.runWorkspaceCapture(context.WithoutCancel(ctx), acct, receipt, dispatchKey, token, active, marker)
	return "", nil
}

type workspaceCaptureDispatch struct {
	WorkerID     string       `json:"worker_id,omitempty"`
	StartupUntil time.Time    `json:"startup_until,omitempty"`
	ActiveUntil  time.Time    `json:"active_until"`
	Failure      *api.Problem `json:"failure,omitempty"`
}

func (d workspaceCaptureDispatch) startupActive(now time.Time) bool {
	startup := d.StartupUntil
	if startup.IsZero() {
		// An older marker only recorded the full deadline. Its start
		// time can be recovered even if no worker ever ran.
		startup = d.ActiveUntil.Add(workspaceCaptureClaimLease - workspaceCaptureDispatchLease())
	}
	return d.Failure == nil && now.Before(startup) && now.Before(d.ActiveUntil)
}

func (d workspaceCaptureDispatch) recordedFailure() *api.Problem {
	return d.Failure.WithHeader(api.SandboxWorkspaceCaptureOutcomeHeader, api.SandboxWorkspaceCaptureOutcomeFailed)
}

func readWorkspaceCaptureDispatch(status int, body []byte) (workspaceCaptureDispatch, error) {
	var dispatch workspaceCaptureDispatch
	if err := json.Unmarshal(body, &dispatch); err != nil {
		return dispatch, err
	}
	if status == http.StatusAccepted && !dispatch.ActiveUntil.IsZero() {
		return dispatch, nil
	}
	if status >= 400 {
		if dispatch.Failure == nil {
			// Outcomes from older dispatchers stored the problem directly.
			var failure api.Problem
			if json.Unmarshal(body, &failure) == nil && failure.Status >= 400 {
				dispatch.Failure = &failure
			}
		}
		if dispatch.Failure != nil && dispatch.Failure.Status >= 400 {
			return dispatch, nil
		}
	}
	return dispatch, api.ErrCapacity("the workspace capture outcome is unavailable")
}

func (h *Handler) workspaceCaptureDispatch(ctx context.Context, account, key string) (workspaceCaptureDispatch, error) {
	status, body, err := h.WorkspaceCaptures.GetIdempotent(ctx, account, key)
	if errors.Is(err, state.ErrNotFound) {
		return workspaceCaptureDispatch{}, nil
	}
	if err != nil {
		return workspaceCaptureDispatch{}, err
	}
	return readWorkspaceCaptureDispatch(status, body)
}

type pendingWorkspaceCaptureStore interface {
	RequestPendingSandboxWorkspaceCaptureDelete(context.Context, agentstore.SandboxSnapshot) (bool, error)
}

func (h *Handler) checkPendingWorkspaceCapture(ctx context.Context, snap agentstore.SandboxSnapshot, dispatch workspaceCaptureDispatch) error {
	activeUntil := dispatch.ActiveUntil
	if activeUntil.IsZero() {
		// Older dispatchers only left a snapshot reservation.
		activeUntil = snap.CreatedAt.Add(workspaceCaptureDispatchLease())
	}
	if snap.DeleteRequestedAt != nil {
		if snap.DeleteRequestedAt.Before(activeUntil) {
			return agentstore.ErrSnapshotUnavailable
		}
		return workspaceCaptureBusy("an interrupted workspace capture is being cleaned up; retry with the same key")
	}
	if h.now().Before(activeUntil) {
		if dispatch.Failure != nil {
			return dispatch.recordedFailure()
		}
		return nil
	}

	// The remote write deadline, including the grace window, has elapsed.
	// Fence only this pending reservation, never a snapshot that became ready.
	store, ok := h.Store.(pendingWorkspaceCaptureStore)
	if !ok {
		return api.ErrCapacity("the interrupted workspace capture cannot be retired on this control plane")
	}
	if _, err := store.RequestPendingSandboxWorkspaceCaptureDelete(ctx, snap); err != nil {
		return err
	}
	return workspaceCaptureBusy("an interrupted workspace capture is being cleaned up; retry with the same key")
}

func workspaceCaptureCompletionKey(receipt workspaceCaptureReceipt) string {
	return "sandbox workspace completed\n" + receipt.AttemptID
}

func (h *Handler) completeWorkspaceCapture(ctx context.Context, account string, receipt workspaceCaptureReceipt) (string, error) {
	if err := h.WorkspaceCaptures.PutIdempotent(ctx, account, workspaceCaptureCompletionKey(receipt), http.StatusCreated, []byte(receipt.SnapshotID)); err != nil {
		return "", err
	}
	return receipt.SnapshotID, nil
}

func (h *Handler) workspaceCaptureSnapshot(ctx context.Context, account string, receipt workspaceCaptureReceipt) (agentstore.SandboxSnapshot, error) {
	if _, _, err := h.WorkspaceCaptures.GetIdempotent(ctx, account, agentstore.SandboxWorkspaceCancellationKey(receipt.SnapshotID)); err == nil {
		return agentstore.SandboxSnapshot{}, agentstore.ErrSnapshotUnavailable
	} else if !errors.Is(err, state.ErrNotFound) {
		return agentstore.SandboxSnapshot{}, err
	}
	snap, err := h.Store.SandboxSnapshot(ctx, account, receipt.SnapshotID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return agentstore.SandboxSnapshot{}, nil
	}
	if err != nil {
		return agentstore.SandboxSnapshot{}, err
	}
	if snap.SandboxID != receipt.Request.SandboxID || !h.now().Before(snap.ExpiresAt) ||
		(snap.State != agentstore.SandboxSnapshotPending && snap.DeleteRequestedAt != nil) {
		return agentstore.SandboxSnapshot{}, agentstore.ErrSnapshotUnavailable
	}
	return snap, nil
}

// Renew the short startup lease only while a worker is alive and the node
// has not left its own durable snapshot reservation. Return the precise
// marker this worker last wrote so a late outcome cannot replace its successor.
func (h *Handler) maintainWorkspaceCaptureStartup(ctx context.Context, cancel context.CancelFunc, account, key string,
	receipt workspaceCaptureReceipt, active workspaceCaptureDispatch, marker []byte) []byte {
	tick := time.NewTicker(workspaceCaptureStartupHeartbeat)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return marker
		case <-tick.C:
		}
		check, stop := context.WithTimeout(ctx, 5*time.Second)
		snap, err := h.workspaceCaptureSnapshot(check, account, receipt)
		if err == nil && snap.ID != "" {
			stop()
			return marker
		}
		now := h.now()
		if errors.Is(err, agentstore.ErrSnapshotUnavailable) || !active.startupActive(now) {
			stop()
			cancel()
			return marker
		}
		next := active
		next.StartupUntil = now.Add(workspaceCaptureClaimLease)
		body, err := json.Marshal(next)
		if err != nil {
			stop()
			cancel()
			return marker
		}
		updated, err := h.WorkspaceCaptures.ReplaceIdempotentResponse(check, account, key, http.StatusAccepted, marker, http.StatusAccepted, body)
		stop()
		if err == nil && updated {
			active, marker = next, body
			continue
		}

		// A lost response can leave a renewal committed. Even a clean
		// compare-and-swap miss can reflect an earlier ambiguous renewal.
		verify, stop := context.WithTimeout(ctx, 5*time.Second)
		status, stored, err := h.WorkspaceCaptures.GetIdempotent(verify, account, key)
		stop()
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			// Retry while the last confirmed lease is still valid.
			continue
		}
		if err == nil && status == http.StatusAccepted {
			current, err := readWorkspaceCaptureDispatch(status, stored)
			if err == nil && current.WorkerID == active.WorkerID && current.ActiveUntil.Equal(active.ActiveUntil) &&
				current.startupActive(h.now()) {
				active, marker = current, stored
				continue
			}
		}
		cancel()
		return marker
	}
}

func (h *Handler) runWorkspaceCapture(parent context.Context, acct state.Account, receipt workspaceCaptureReceipt, dispatchKey, token string,
	dispatch workspaceCaptureDispatch, marker []byte) {
	defer func() { <-h.captureSlots }()
	now := h.now()
	if !dispatch.startupActive(now) {
		return
	}
	ctx, cancel := context.WithTimeout(parent, dispatch.ActiveUntil.Sub(now)-workspaceCaptureDispatchGrace)
	defer cancel()
	lease := make(chan []byte, 1)
	go func() {
		lease <- h.maintainWorkspaceCaptureStartup(ctx, cancel, acct.ID, dispatchKey, receipt, dispatch, marker)
	}()
	source := receipt.Request.SandboxJobWorkspaceSource
	snap, err := h.persistJobWorkspace(ctx, source.SandboxID, token, source.Workdir, receipt.AttemptID)
	cancel()
	marker = <-lease
	save, stop := context.WithTimeout(parent, 5*time.Second)
	defer stop()
	if err == nil && snap.SnapshotID == receipt.SnapshotID {
		// The snapshot ID was recorded before dispatch. If this write
		// fails, a later request can recover the same ready snapshot.
		_, _ = h.completeWorkspaceCapture(save, acct.ID, receipt)
		return
	}
	if err == nil {
		// Older workers cannot correlate this capture. Only discard a
		// receipt from the source sandbox.
		if snap.SnapshotID != "" {
			unmatched, lookupErr := h.Store.SandboxSnapshot(save, acct.ID, snap.SnapshotID)
			if lookupErr == nil && unmatched.SandboxID == source.SandboxID {
				_ = h.Store.RequestSandboxSnapshotDelete(save, acct.ID, unmatched.ID)
			}
		}
		err = api.ErrCapacity("the compute gateway did not confirm the workspace capture attempt")
	}
	var remote *api.APIError
	if errors.As(err, &remote) {
		err = &remote.Problem
	}
	dispatch.Failure = h.sandboxJobProblem(acct, err)
	if body, marshalErr := json.Marshal(dispatch); marshalErr == nil {
		_, _ = h.WorkspaceCaptures.ReplaceIdempotentResponse(save, acct.ID, dispatchKey, http.StatusAccepted, marker, dispatch.Failure.Status, body)
	}
}
