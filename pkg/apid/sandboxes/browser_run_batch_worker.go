package sandboxes

// The worker of run batches and schedules, of browsers and desktops
// (ADR-20261226110000 §3, ADR-20261215080439 amendment 10): a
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

// codeRunItemGone marks an item another worker started or its caller
// cancelled meanwhile. It is never shown.
const codeRunItemGone = "run_item_gone"

const browserBatchLease = api.SandboxBrowserRunBatchClaimSec * time.Second

// RunBrowserBatches starts due runs until ctx ends.
func (h *Handler) RunBrowserBatches(ctx context.Context) {
	store, ok := h.Store.(BrowserBatchStore)
	if !ok || len(h.runKinds()) == 0 || h.JobAccount == nil {
		return
	}
	go h.runBrowserBatchLoop(ctx, "start a run schedule", h.ProcessBrowserRunSchedule)
	var nextPrune time.Time
	h.runBrowserBatchLoop(ctx, "start runs of a batch", func(ctx context.Context) error {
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
	runs, ok := h.Store.(RunStore)
	if !ok {
		return agentstore.ErrNotFound
	}
	due, err := store.ClaimBrowserRunSchedule(ctx, browserBatchLease, h.runKinds())
	if err != nil {
		return err
	}
	_, next, err := api.NextSandboxBrowserRun(due.Cron, due.Timezone, h.now())
	if err != nil {
		return err
	}
	acct, err := h.JobAccount(ctx, due.AccountID)
	if err != nil {
		return err
	}
	allowed := h.runsAllowed(acct, runKindOf(due.Kind)) && api.SandboxBrowserRunSchedulesMax[acct.Plan.PlanIndex()] > 0
	if allowed {
		// Also for a time it skips, or the next one could find them deleted.
		// Files that are gone already fail the run, which says so.
		if err := h.keepScheduleFiles(ctx, runs, acct, due.Request, next); err != nil && !errors.Is(err, agentstore.ErrSnapshotUnavailable) {
			return err
		}
	}
	if due.Late > api.SandboxBrowserRunScheduleLateSec*time.Second {
		reason := due.LastError
		if reason == "" {
			reason = api.SandboxBrowserRunScheduleMissed
		}
		return store.SkipBrowserRunSchedule(ctx, due, next, reason)
	}
	if !allowed {
		return store.SkipBrowserRunSchedule(ctx, due, next, api.SandboxBrowserRunScheduleInactive)
	}
	if _, err := h.browserRunCaller(ctx, acct, due.Key); errors.Is(err, ErrBrowserRunKeyEnded) {
		return store.PauseBrowserRunSchedule(ctx, due, api.SandboxBrowserRunScheduleKeyEnded)
	} else if err != nil {
		return err
	}
	err = store.FireBrowserRunSchedule(ctx, due, next, api.SandboxBrowserRunScheduleBusy, api.SandboxBrowserRunItemsWaitingMax[acct.Plan.PlanIndex()], h.runKinds())
	if errors.As(err, new(*agentstore.LimitError)) {
		return store.DelayBrowserRunSchedule(ctx, due, api.SandboxBrowserRunScheduleRetrySec*time.Second, api.SandboxBrowserRunScheduleFull)
	}
	return err
}

func (h *Handler) runsAllowed(acct state.Account, k RunKind) bool {
	return acct.MayDeploy() && k.allowed(h, acct)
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
	batch, err := store.ClaimBrowserRunBatch(ctx, browserBatchLease, h.runKinds())
	if err != nil {
		return err
	}
	delay, err := h.startBrowserRunBatch(ctx, store, runs, runKindOf(batch.Kind), batch)
	if err != nil {
		return err // The lease runs out and another worker goes on.
	}
	return store.ReleaseBrowserRunBatch(ctx, batch.ID, delay)
}

func (h *Handler) startBrowserRunBatch(ctx context.Context, store BrowserBatchStore, runs RunStore, k RunKind,
	batch agentstore.BrowserRunBatchClaim) (time.Duration, error) {
	poll := api.SandboxBrowserRunBatchPollSec * time.Second
	// A batch of a kind that is switched off is claimed only to end its wait.
	if batch.Age > api.SandboxBrowserRunBatchWaitMaxSec*time.Second || !k.on(h) {
		return 0, store.FailBrowserRunItems(ctx, batch.ID, 0, k.waitExpired,
			"the run waited a day for a place among the account's active runs")
	}
	acct, err := h.JobAccount(ctx, batch.AccountID)
	if err != nil {
		return 0, err
	}
	if !h.runsAllowed(acct, k) {
		return 0, store.FailBrowserRunItems(ctx, batch.ID, 0, k.notStarted, "the account may not start "+k.noun)
	}
	callCtx, err := h.browserRunCaller(ctx, acct, batch.Key)
	if errors.Is(err, ErrBrowserRunKeyEnded) {
		return 0, store.FailBrowserRunItems(ctx, batch.ID, 0, k.keyEnded,
			"the API key that posted the batch was revoked, expired or lost the sandboxes:write scope")
	}
	if err != nil {
		return 0, err
	}
	r, err := http.NewRequestWithContext(callCtx, http.MethodPost, k.path, nil)
	if err != nil {
		return 0, err
	}
	items, err := store.WaitingBrowserRunItems(ctx, batch.ID, api.SandboxBrowserRunBatchStartsPerClaim)
	if err != nil {
		return 0, err
	}
	for _, item := range items {
		wait, err := h.startBrowserRunItem(r, store, runs, k, acct, batch, item)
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
func (h *Handler) startBrowserRunItem(r *http.Request, store BrowserBatchStore, runs RunStore, k RunKind, acct state.Account,
	batch agentstore.BrowserRunBatchClaim, item agentstore.WaitingBrowserRunItem) (wait bool, err error) {
	var inputs map[string]string
	if err := json.Unmarshal(item.Inputs, &inputs); err != nil {
		return false, err
	}
	retry, p := k.start(h, r, runs, acct, batch.Request, inputs, &agentstore.BrowserRunItem{BatchID: batch.ID, N: item.N})
	switch {
	case p == nil || p.Code == codeRunItemGone:
		return false, nil
	case r.Context().Err() != nil:
		return false, r.Context().Err()
	case retry:
		return true, nil
	}
	return false, store.FailBrowserRunItems(r.Context(), batch.ID, item.N, p.Code, p.Detail)
}
