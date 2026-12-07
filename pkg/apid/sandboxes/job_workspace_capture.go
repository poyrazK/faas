package sandboxes

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const workspaceCapturePollInterval = time.Second

func (h *Handler) advanceWorkspaceCapture(ctx context.Context, acct state.Account, receipt workspaceCaptureReceipt, retry bool) (string, error) {
	// Receipts written by older APID versions already refer to a finished
	// snapshot. New receipts are written before the snapshot exists.
	if receipt.AttemptID == "" {
		return receipt.SnapshotID, nil
	}
	known, ready, err := h.workspaceCaptureSnapshot(ctx, acct.ID, receipt)
	if err != nil {
		return "", err
	}
	if ready != "" {
		return h.completeWorkspaceCapture(ctx, acct.ID, receipt)
	}
	if known {
		return "", nil
	}
	if _, _, err := h.WorkspaceCaptures.GetIdempotent(ctx, acct.ID, workspaceCaptureCompletionKey(receipt)); err == nil {
		// The original capture was completed and later deleted. A replay
		// never replaces it with a new copy of the live workspace.
		return "", agentstore.ErrSnapshotUnavailable
	} else if !errors.Is(err, state.ErrNotFound) {
		return "", err
	}

	h.captureSlotsOnce.Do(func() { h.captureSlots = make(chan struct{}, 3) })
	select {
	case h.captureSlots <- struct{}{}:
	default:
		return "", nil
	}
	started := false
	defer func() {
		if !started {
			<-h.captureSlots
		}
	}()

	// Take a separate cross-replica dispatch reservation. Its takeover
	// window exceeds the remote deadline, including time to record failure.
	dispatchKey := "sandbox workspace dispatch\n" + receipt.AttemptID
	lease := api.SandboxWorkspacePersistTimeout() + time.Minute
	dispatch, err := h.WorkspaceCaptures.ReserveIdempotentRequest(ctx, acct.ID, dispatchKey, nil, lease)
	if err != nil || dispatch.InFlight {
		return "", err
	}
	if !dispatch.Reserved {
		if !retry {
			var failure api.Problem
			if json.Unmarshal(dispatch.Body, &failure) != nil || failure.Status < 400 {
				return "", api.ErrCapacity("the workspace capture outcome is unavailable")
			}
			return "", &failure
		}
		reclaimed, err := h.WorkspaceCaptures.ReclaimIdempotent(ctx, acct.ID, dispatchKey, dispatch.Status, dispatch.Body)
		if err != nil || !reclaimed {
			return "", err
		}
	}

	// Another worker may have recorded the snapshot just before takeover.
	known, ready, err = h.workspaceCaptureSnapshot(ctx, acct.ID, receipt)
	if err != nil || known {
		h.releaseWorkspaceCapture(ctx, acct.ID, dispatchKey)
		if ready != "" {
			return h.completeWorkspaceCapture(ctx, acct.ID, receipt)
		}
		return "", err
	}
	token, err := h.workspaceCaptureToken(ctx, acct, receipt.Request.SandboxJobWorkspaceSource)
	if err != nil {
		h.releaseWorkspaceCapture(ctx, acct.ID, dispatchKey)
		return "", err
	}
	started = true
	go h.runWorkspaceCapture(context.WithoutCancel(ctx), acct, receipt, dispatchKey, token)
	return "", nil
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

func (h *Handler) workspaceCaptureSnapshot(ctx context.Context, account string, receipt workspaceCaptureReceipt) (known bool, ready string, err error) {
	snap, err := h.Store.SandboxSnapshot(ctx, account, receipt.SnapshotID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	if snap.SandboxID != receipt.Request.SandboxID || snap.DeleteRequestedAt != nil || !h.now().Before(snap.ExpiresAt) {
		return true, "", agentstore.ErrSnapshotUnavailable
	}
	if snap.State != agentstore.SandboxSnapshotReady {
		return true, "", nil
	}
	return true, snap.ID, nil
}

func (h *Handler) runWorkspaceCapture(parent context.Context, acct state.Account, receipt workspaceCaptureReceipt, dispatchKey, token string) {
	defer func() { <-h.captureSlots }()
	ctx, cancel := context.WithTimeout(parent, api.SandboxWorkspacePersistTimeout())
	defer cancel()
	source := receipt.Request.SandboxJobWorkspaceSource
	snap, err := h.persistJobWorkspace(ctx, source.SandboxID, token, source.Workdir, receipt.AttemptID)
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
	failure := h.sandboxJobProblem(acct, err)
	if body, marshalErr := json.Marshal(failure); marshalErr == nil {
		_ = h.WorkspaceCaptures.PutIdempotent(save, acct.ID, dispatchKey, failure.Status, body)
	}
}
