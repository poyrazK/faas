package agents

// ADR-20261218143724 slice 5c: calls to servers outside Gregale. Sending a
// task, checking it and posting a push webhook each wait on someone else's
// server, so they run apart from the callback worker's other deliveries,
// each kind with its own bounded slots. An attempt ends before its database
// lease does, so no other apid repeats it while it runs.
import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type a2aOutsideJob func(context.Context) error

// a2aWorkerKey carries the worker's own context into an attempt, for work
// that outlives it.
type a2aWorkerKey struct{}

func (h *Handler) a2aOutsideClaims() []func(context.Context, int32) ([]a2aOutsideJob, error) {
	return []func(context.Context, int32) ([]a2aOutsideJob, error){h.claimA2AOutbound, h.claimA2APushes, h.claimA2AOutboundPolls}
}

// runA2AOutside starts one worker per kind of outside call.
func (h *Handler) runA2AOutside(ctx context.Context) {
	for _, claim := range h.a2aOutsideClaims() {
		go h.runA2AOutsideWorker(ctx, claim)
	}
}

func (h *Handler) runA2AOutsideWorker(ctx context.Context, claim func(context.Context, int32) ([]a2aOutsideJob, error)) {
	slots := make(chan struct{}, api.AgentA2AOutsideWorkers)
	ticker := time.NewTicker(runCallbackInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		// Claim only what can start now: a lease runs from its claim.
		free := cap(slots) - len(slots)
		if free == 0 {
			continue
		}
		jobs, err := claim(ctx, int32(free))
		if err != nil && ctx.Err() == nil {
			h.warn("outside a2a work", "err", err)
		}
		for _, job := range jobs {
			slots <- struct{}{}
			go func() {
				defer func() { <-slots }()
				if err := runA2AOutsideJob(ctx, job); err != nil && ctx.Err() == nil {
					h.warn("outside a2a work", "err", err)
				}
			}()
		}
	}
}

func runA2AOutsideJob(ctx context.Context, job a2aOutsideJob) error {
	attempt, cancel := context.WithTimeout(context.WithValue(ctx, a2aWorkerKey{}, ctx), api.AgentA2AOutsideTaskSeconds*time.Second)
	defer cancel()
	return job(attempt)
}

// DeliverA2AOutside makes one pass over everything due outside and waits
// for it.
func (h *Handler) DeliverA2AOutside(ctx context.Context) error {
	var failures []error
	for _, claim := range h.a2aOutsideClaims() {
		jobs, err := claim(ctx, api.AgentA2AOutsideWorkers)
		failures = append(failures, err)
		errs := make([]error, len(jobs))
		var wg sync.WaitGroup
		for i, job := range jobs {
			wg.Go(func() { errs[i] = runA2AOutsideJob(ctx, job) })
		}
		wg.Wait()
		failures = append(failures, errs...)
	}
	return errors.Join(failures...)
}

func a2aOutsideLease(now time.Time) time.Time {
	return now.Add(api.AgentA2AOutsideLeaseSeconds * time.Second)
}

// claimA2AOutbound takes tasks to send outside agents, answers to their
// questions, and news of those tasks for the sending threads.
func (h *Handler) claimA2AOutbound(ctx context.Context, limit int32) ([]a2aOutsideJob, error) {
	store, ok := h.Store.(a2aOutboundStore)
	hs := h.handoffStore()
	if !ok || hs == nil || !h.callbacksConfigured() {
		return nil, nil
	}
	batch, err := store.ClaimA2AOutbound(ctx, h.now(), a2aOutsideLease(h.now()), limit)
	if err != nil {
		err = fmt.Errorf("claim outbound a2a tasks: %w", err)
	}
	jobs := make([]a2aOutsideJob, 0, len(batch))
	for _, leased := range batch {
		jobs = append(jobs, func(ctx context.Context) error {
			_, err := h.deliverClaimedHandoff(ctx, hs, leased)
			if err != nil {
				retry := h.now().Add(api.AgentA2AOutsideRetrySeconds * time.Second)
				err = errors.Join(err, store.RetryHandoffDelivery(context.WithoutCancel(ctx), leased, retry))
			}
			return err
		})
	}
	return jobs, err
}

// claimA2AOutboundPolls takes open outbound tasks due for a status check.
func (h *Handler) claimA2AOutboundPolls(ctx context.Context, limit int32) ([]a2aOutsideJob, error) {
	store, ok := h.Store.(a2aOutboundStore)
	if !ok || h.handoffStore() == nil || !h.callbacksConfigured() {
		return nil, nil
	}
	batch, err := store.ClaimA2AOutboundPolls(ctx, h.now(), a2aOutsideLease(h.now()), limit)
	if err != nil {
		err = fmt.Errorf("claim outbound a2a checks: %w", err)
	}
	jobs := make([]a2aOutsideJob, 0, len(batch))
	for _, r := range batch {
		jobs = append(jobs, func(ctx context.Context) error {
			err := h.checkA2AOutbound(ctx, store, r)
			if err != nil {
				retry := h.now().Add(api.AgentA2AOutsideRetrySeconds * time.Second)
				err = errors.Join(fmt.Errorf("outbound a2a %s: %w", r.ID, err), store.RetryA2AOutboundPoll(context.WithoutCancel(ctx), r, retry))
			}
			return err
		})
	}
	return jobs, err
}

// checkA2AOutbound asks the outside agent for one open task's state.
func (h *Handler) checkA2AOutbound(ctx context.Context, store a2aOutboundStore, r agentstore.Handoff) error {
	remote, err := store.A2ARemoteForTask(ctx, r.Remote)
	if err != nil {
		return err
	}
	if !remote.RevokedAt.IsZero() && remote.RevokedAt.Year() > 1 {
		// Reading the handoff cancels it; its delivery then asks the outside
		// agent to cancel the task.
		_, err := h.handoffStore().Handoff(ctx, r.Sender.EventOwner, r.ID, h.now())
		if errors.Is(err, agentstore.ErrNotFound) {
			return nil
		}
		return err
	}
	var t a2aTask
	err = h.a2aCall(ctx, remote, "GetTask", map[string]any{"id": r.Recipient.CallID}, &t)
	reason, gone := a2aTaskGone(err)
	switch {
	case gone:
		return h.declineA2AOutbound(ctx, store, r, r.Recipient.CallID, r.RemoteState, reason)
	case err != nil:
		return err
	case t.ID != r.Recipient.CallID:
		return h.declineA2AOutbound(ctx, store, r, r.Recipient.CallID, r.RemoteState, "the outside agent answered with another task")
	}
	return h.applyA2ARemoteTask(ctx, store, r, t)
}
