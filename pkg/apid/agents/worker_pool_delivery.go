package agents

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Dispatch runs separately so large backlogs never block ordinary callbacks.
func (h *Handler) runWorkerPools(ctx context.Context) {
	ticker := time.NewTicker(runCallbackInterval)
	defer ticker.Stop()
	var nextSweep time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		_, err := h.DeliverWorkerPools(ctx)
		if now := h.now(); !now.Before(nextSweep) {
			nextSweep = now.Add(time.Minute)
			err = errors.Join(err, h.workerPools().SweepAgentWorkerPools(ctx, now))
		}
		if err != nil && ctx.Err() == nil && h.Log != nil {
			h.Log.Warn("agent worker pools", "err", err)
		}
	}
}

func (h *Handler) livePoolThread(ctx context.Context, in state.AgentQueueRequest) (CallbackToken, error) {
	return h.liveToolOwner(ctx, agentstore.EventOwner{AccountID: in.AccountID, EndpointID: in.EndpointID,
		ThreadID: in.ThreadID, IssuerOrg: in.IssuerOrg, IssuerAccount: in.IssuerAccount, IssuerRevision: in.IssuerRevision}, in.IssuedAt)
}

func (h *Handler) fillWorkerPools(ctx context.Context, s workerPoolStore) error {
	pools, err := s.ClaimDueAgentPools(ctx, runCallbackBatch)
	if err != nil {
		return err
	}
	var failures []error
	remaining := int32(runCallbackBatch)
	for _, pool := range pools {
		if remaining == 0 || ctx.Err() != nil {
			break
		}
		if _, err = h.livePoolThread(ctx, pool.Owner); err == nil {
			var n int32
			n, err = s.FillAgentPool(ctx, pool, remaining)
			remaining -= n
		}
		if err != nil && !errors.Is(err, agentstore.ErrNotFound) && !errors.Is(err, state.ErrNotFound) {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// DeliverWorkerPools publishes an idempotent wake for each new lease.
// A lost append acknowledgement retries the same thread and message.
func (h *Handler) DeliverWorkerPools(ctx context.Context) (int, error) {
	s := h.workerPools()
	if s == nil || !h.callbacksConfigured() {
		return 0, nil
	}
	fillErr := h.fillWorkerPools(ctx, s)
	batch, err := s.ClaimAgentPoolDeliveries(ctx, runCallbackBatch)
	if err != nil {
		return 0, errors.Join(fillErr, err)
	}
	n := 0
	failures := []error{fillErr}
	for _, d := range batch {
		err = h.publishPoolAssignment(ctx, d)
		if err == nil {
			n++
		}
		if err == nil || errors.Is(err, agentstore.ErrNotFound) {
			err = s.AckAgentPoolDelivery(ctx, d.ClaimID)
		}
		if err != nil {
			failures = append(failures, err)
		}
	}
	return n, errors.Join(failures...)
}

func (h *Handler) publishPoolAssignment(ctx context.Context, d state.AgentPoolDelivery) error {
	if !d.Active {
		return agentstore.ErrNotFound
	}
	// If the consumer group is paused, wait for it to return or for the
	// normal lease expiry. Never redirect work to a replacement endpoint.
	if !d.Eligible {
		return errPoolRouteUnavailable
	}
	if _, err := h.livePoolThread(ctx, d.Owner); err != nil {
		return err
	}
	g, err := h.livePoolThread(ctx, d.Worker)
	if err != nil {
		return err
	}
	if problem := h.admit(ctx, g); problem != nil {
		if problem == errCallbackGone {
			return agentstore.ErrNotFound
		}
		return errors.New(problem.Title)
	}
	// No prompt, payload, artifact ID or credential travels in user text.
	data, err := json.Marshal(map[string]string{"type": "worker_assignment", "text": "claim-work " + d.Worker.Queue})
	if err != nil {
		return err
	}
	_, problem := h.publish(ctx, g, api.AgentCallbackPost{Kind: "user", MessageID: "assignment-" + d.ClaimID, Data: data})
	if problem != nil {
		return errors.New(problem.Title)
	}
	return nil
}

var errPoolRouteUnavailable = errors.New("worker inbox unavailable until the lease is recovered")
