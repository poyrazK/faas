package sandboxes

// The worker of browser run batches and schedules (ADR-20261226110000 §3): a
// due schedule records a batch of one, and a batch's waiting items start in
// order as the account's active runs end.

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

// ErrBrowserRunKeyEnded is a key that was revoked, expired or lost the scope
// to start runs.
var ErrBrowserRunKeyEnded = errors.New("the API key that asked for the run no longer works")

// codeBrowserRunItemGone marks an item another worker started or its caller
// cancelled meanwhile. It is never shown.
const codeBrowserRunItemGone = "browser_run_item_gone"

const browserBatchLease = api.SandboxBrowserRunBatchClaimSec * time.Second

// RunBrowserBatches starts due runs until ctx ends.
func (h *Handler) RunBrowserBatches(ctx context.Context) {
	store, ok := h.Store.(BrowserBatchStore)
	if !ok || !h.BrowserRuns || !h.BrowserBatches || h.JobAccount == nil {
		return
	}
	go h.runBrowserBatchLoop(ctx, "start a browser run schedule", h.ProcessBrowserRunSchedule)
	var nextPrune time.Time
	h.runBrowserBatchLoop(ctx, "start browser runs of a batch", func(ctx context.Context) error {
		if !h.now().Before(nextPrune) {
			nextPrune = h.now().Add(time.Hour)
			if err := store.PruneBrowserRunBatches(ctx, api.SandboxBrowserRunBatchKeepDays); err != nil {
				return err
			}
		}
		return h.ProcessBrowserRunBatch(ctx)
	})
}

// runBrowserBatchLoop runs process until nothing is due, then waits a tick.
func (h *Handler) runBrowserBatchLoop(ctx context.Context, what string, process func(context.Context) error) {
	ticker := time.NewTicker(jobStepDelay)
	defer ticker.Stop()
	for ctx.Err() == nil {
		step, stop := context.WithTimeout(ctx, browserBatchLease-5*time.Second)
		err := process(step)
		stop()
		if err == nil {
			continue
		}
		if !errors.Is(err, agentstore.ErrNotFound) && ctx.Err() == nil && h.Log != nil {
			h.Log.WarnContext(ctx, what, "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// ProcessBrowserRunSchedule records the run of one due slot.
func (h *Handler) ProcessBrowserRunSchedule(ctx context.Context) error {
	store, ok := h.Store.(BrowserBatchStore)
	if !ok {
		return agentstore.ErrNotFound
	}
	due, err := store.ClaimBrowserRunSchedule(ctx, browserBatchLease)
	if err != nil {
		return err
	}
	_, next, err := api.NextSandboxBrowserRun(due.Cron, due.Timezone, h.now())
	if err != nil {
		return err
	}
	if due.Late > api.SandboxBrowserRunScheduleLateSec*time.Second {
		reason := due.LastError
		if reason == "" {
			reason = api.SandboxBrowserRunScheduleMissed
		}
		return store.SkipBrowserRunSchedule(ctx, due, next, reason)
	}
	acct, err := h.JobAccount(ctx, due.AccountID)
	if err != nil {
		return err
	}
	if !h.browserRunsAllowed(acct) || api.SandboxBrowserRunSchedulesMax[acct.Plan.PlanIndex()] == 0 {
		return store.SkipBrowserRunSchedule(ctx, due, next, api.SandboxBrowserRunScheduleInactive)
	}
	if _, err := h.browserRunCaller(ctx, acct, due.Key); errors.Is(err, ErrBrowserRunKeyEnded) {
		return store.PauseBrowserRunSchedule(ctx, due, api.SandboxBrowserRunScheduleKeyEnded)
	} else if err != nil {
		return err
	}
	err = store.FireBrowserRunSchedule(ctx, due, next, api.SandboxBrowserRunScheduleBusy, api.SandboxBrowserRunItemsWaitingMax[acct.Plan.PlanIndex()])
	if errors.As(err, new(*agentstore.LimitError)) {
		return store.DelayBrowserRunSchedule(ctx, due, api.SandboxBrowserRunScheduleRetrySec*time.Second, api.SandboxBrowserRunScheduleFull)
	}
	return err
}

func (h *Handler) browserRunsAllowed(acct state.Account) bool {
	return acct.MayDeploy() && (h.BrowserRunsAllowed == nil || h.BrowserRunsAllowed(acct))
}

// browserRunCaller is ctx for a request by the key that asked for the run, so
// its budget and caps hold; for a sign-in it is the account's.
func (h *Handler) browserRunCaller(ctx context.Context, acct state.Account, key agentstore.BrowserRunKey) (context.Context, error) {
	if key.ID == "" {
		return ctx, nil
	}
	if h.BrowserRunCaller == nil {
		return nil, errors.New("browser run batches cannot check API keys on this control-plane host")
	}
	return h.BrowserRunCaller(ctx, key.AccountID, key.ID)
}

// ProcessBrowserRunBatch starts what it can of one batch.
func (h *Handler) ProcessBrowserRunBatch(ctx context.Context) error {
	store, ok := h.Store.(BrowserBatchStore)
	if !ok {
		return agentstore.ErrNotFound
	}
	runs, ok := h.Store.(RunStore)
	if !ok {
		return agentstore.ErrNotFound
	}
	batch, err := store.ClaimBrowserRunBatch(ctx, browserBatchLease)
	if err != nil {
		return err
	}
	delay, err := h.startBrowserRunBatch(ctx, store, runs, batch)
	if err != nil {
		return err // The lease runs out and another worker goes on.
	}
	return store.ReleaseBrowserRunBatch(ctx, batch.ID, delay)
}

func (h *Handler) startBrowserRunBatch(ctx context.Context, store BrowserBatchStore, runs RunStore,
	batch agentstore.BrowserRunBatchClaim) (time.Duration, error) {
	poll := api.SandboxBrowserRunBatchPollSec * time.Second
	if batch.Age > api.SandboxBrowserRunBatchWaitMaxSec*time.Second {
		return 0, store.FailBrowserRunItems(ctx, batch.ID, 0, api.CodeBrowserRunItemWaitExpired,
			"the run waited a day for a place among the account's active runs")
	}
	acct, err := h.JobAccount(ctx, batch.AccountID)
	if err != nil {
		return 0, err
	}
	if !h.browserRunsAllowed(acct) {
		return 0, store.FailBrowserRunItems(ctx, batch.ID, 0, api.CodeBrowserRunItemRunNotStarted, "the account may not start browser runs")
	}
	callCtx, err := h.browserRunCaller(ctx, acct, batch.Key)
	if errors.Is(err, ErrBrowserRunKeyEnded) {
		return 0, store.FailBrowserRunItems(ctx, batch.ID, 0, api.CodeBrowserRunItemKeyEnded,
			"the API key that posted the batch was revoked, expired or lost the sandboxes:write scope")
	}
	if err != nil {
		return 0, err
	}
	r, err := http.NewRequestWithContext(callCtx, http.MethodPost, "/v1/browser-runs", nil)
	if err != nil {
		return 0, err
	}
	items, err := store.WaitingBrowserRunItems(ctx, batch.ID, api.SandboxBrowserRunBatchStartsPerClaim)
	if err != nil {
		return 0, err
	}
	for _, item := range items {
		wait, err := h.startBrowserRunItem(r, store, runs, acct, batch, item)
		if err != nil {
			return 0, err
		}
		if wait {
			return poll, nil
		}
	}
	return 0, nil
}

// startBrowserRunItem starts one run. wait says there is no place for one
// now; any other refusal fails the item, and the batch goes on.
func (h *Handler) startBrowserRunItem(r *http.Request, store BrowserBatchStore, runs RunStore, acct state.Account,
	batch agentstore.BrowserRunBatchClaim, item agentstore.WaitingBrowserRunItem) (wait bool, err error) {
	var inputs map[string]string
	if err := json.Unmarshal(item.Inputs, &inputs); err != nil {
		return false, err
	}
	body, p := browserRunFor(batch.Request, inputs)
	retry := false
	if p == nil {
		_, _, retry, p = h.startBrowserRun(r, runs, acct, body, &agentstore.BrowserRunItem{BatchID: batch.ID, N: item.N})
	}
	switch {
	case p == nil || p.Code == codeBrowserRunItemGone:
		return false, nil
	case r.Context().Err() != nil:
		return false, r.Context().Err()
	case retry:
		return true, nil
	}
	return false, store.FailBrowserRunItems(r.Context(), batch.ID, item.N, p.Code, p.Detail)
}
