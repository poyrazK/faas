package sandboxes

// Batches and schedules of one-call browser runs (ADR-20261226110000) and
// desktop runs (ADR-20261215080439 amendment 10): the routes. run_kinds.go has
// what differs between the two, and browser_run_batch_worker.go starts the runs.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// BrowserBatchStore keeps batches and schedules; *agentstore.Store
// implements it.
type BrowserBatchStore interface {
	CreateBrowserRunBatch(ctx context.Context, accountID, kind string, key agentstore.BrowserRunKey, request, inputs json.RawMessage, maxWaiting int, counted []string) (string, error)
	BrowserRunBatches(ctx context.Context, accountID, kind, batchID, schedule string, limit int) ([]agentstore.BrowserRunBatch, error)
	BrowserRunItems(ctx context.Context, batchID string, after, limit int) ([]agentstore.BrowserRunBatchItem, error)
	CancelBrowserRunBatch(ctx context.Context, accountID, kind, batchID string) ([]agentstore.SandboxDesktopRun, error)
	ClaimBrowserRunBatch(ctx context.Context, lease time.Duration, kinds []string) (agentstore.BrowserRunBatchClaim, error)
	WaitingBrowserRunItems(ctx context.Context, batchID string, limit int) ([]agentstore.WaitingBrowserRunItem, error)
	FailBrowserRunItems(ctx context.Context, batchID string, n int, code, detail string) error
	ReleaseBrowserRunBatch(ctx context.Context, batchID string, delay time.Duration) error
	PruneBrowserRunBatches(ctx context.Context, keepDays int) error

	SaveBrowserRunSchedule(ctx context.Context, sc agentstore.BrowserRunSchedule, maxSchedules int) (agentstore.BrowserRunSchedule, error)
	BrowserRunSchedules(ctx context.Context, accountID, kind, name string, limit int) ([]agentstore.BrowserRunSchedule, error)
	DeleteBrowserRunSchedule(ctx context.Context, accountID, kind, name string) error
	ClaimBrowserRunSchedule(ctx context.Context, lease time.Duration, kinds []string) (agentstore.BrowserRunDue, error)
	FireBrowserRunSchedule(ctx context.Context, due agentstore.BrowserRunDue, next time.Time, busy string, maxWaiting int, counted []string) error
	SkipBrowserRunSchedule(ctx context.Context, due agentstore.BrowserRunDue, next time.Time, reason string) error
	DelayBrowserRunSchedule(ctx context.Context, due agentstore.BrowserRunDue, delay time.Duration, reason string) error
	PauseBrowserRunSchedule(ctx context.Context, due agentstore.BrowserRunDue, reason string) error
}

var _ BrowserBatchStore = (*agentstore.Store)(nil)

// schedulesListMax bounds one listing: Scale's SandboxBrowserRunSchedulesMax.
var schedulesListMax = api.SandboxBrowserRunSchedulesMax[len(api.SandboxBrowserRunSchedulesMax)-1]

// startStore is store for a request that starts runs, now or later: it
// answers for a control plane without the kind's batches.
func (k RunKind) startStore(h *Handler, w http.ResponseWriter) (BrowserBatchStore, bool) {
	store, ok := k.store(h, w)
	if ok && !k.on(h) {
		api.WriteProblem(w, k.unavailable())
		return nil, false
	}
	return store, ok
}

// store serves reads, cancels and deletes. They work while the kind is
// switched off too: what is stored counts toward limits both kinds share.
func (k RunKind) store(h *Handler, w http.ResponseWriter) (BrowserBatchStore, bool) {
	if !h.configured(w) {
		return nil, false
	}
	store, ok := h.Store.(BrowserBatchStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("run batches are unavailable on this control-plane host"))
	}
	return store, ok
}

// browserRunKey is the key a batch's runs count against when they start
// later. A caller without a stored key of its own cannot start runs later:
// its access ends with the request or the run that has it.
func browserRunKey(ctx context.Context) (agentstore.BrowserRunKey, *api.Problem) {
	actor, key, _ := middleware.AccountFromCtx(ctx)
	if key == nil || key.Label == api.CLILoginKeyLabel {
		return agentstore.BrowserRunKey{}, nil
	}
	if _, err := uuid.Parse(key.ID); err != nil || key.AgentRunTokenID != "" {
		return agentstore.BrowserRunKey{}, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Key cannot start runs later",
			"batches and schedules need an API key or a sign-in; a run's own token and a keyless CI token cannot start runs after they end")
	}
	return agentstore.BrowserRunKey{AccountID: actor.ID, ID: key.ID}, nil
}

// stored checks run as the kind's own route would for its first run, and
// returns it as the batch or schedule keeps it.
func (k RunKind) stored(h *Handler, r *http.Request, runs RunStore, acct state.Account, later laterRun,
	inputs map[string]string) (json.RawMessage, *api.Problem) {
	for _, c := range later.credentials {
		if c.Value != "" {
			return nil, api.ErrValidation("a batch or schedule stores its run, so its credentials name a secret group's value with secret, not value")
		}
	}
	raw, err := json.Marshal(later.run)
	if err != nil || len(raw) > runRequestMaxBytes {
		return nil, api.ErrValidation("run must be at most " + strconv.Itoa(runRequestMaxBytes>>10) + " KB")
	}
	return raw, k.check(h, r, runs, acct, raw, inputs)
}

// CreateBatch handles POST /v1/browser-run-batches (§1) and
// /v1/desktop-run-batches.
func (k RunKind) CreateBatch(h *Handler, w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := k.startStore(h, w)
	if !ok {
		return
	}
	runs, ok := h.runStore(w)
	if !ok {
		return
	}
	body, ok := k.decodeBatch(w, r)
	if !ok {
		return
	}
	id, p := k.createBatch(h, r, store, runs, acct, body)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	k.writeBatch(h, w, r, store, acct, id, http.StatusAccepted)
}

func (k RunKind) createBatch(h *Handler, r *http.Request, store BrowserBatchStore, runs RunStore, acct state.Account,
	body laterRun) (string, *api.Problem) {
	maxWaiting := api.SandboxBrowserRunItemsWaitingMax[acct.Plan.PlanIndex()]
	if maxWaiting == 0 {
		return "", api.ErrAgentLimit(acct.Plan, agentstore.LimitBrowserRunItemsWaiting, 0, len(body.inputs))
	}
	if refusal := api.ValidateSandboxBrowserRunBatchInputs(body.inputs, maxWaiting); refusal != "" {
		return "", api.ErrValidation(refusal)
	}
	if body.refusal != "" {
		return "", api.ErrValidation(body.refusal)
	}
	key, p := browserRunKey(r.Context())
	if p != nil {
		return "", p
	}
	request, p := k.stored(h, r, runs, acct, body, body.inputs[0])
	if p != nil {
		return "", p
	}
	inputs, err := json.Marshal(body.inputs)
	if err != nil {
		return "", api.ErrValidation("inputs could not be stored")
	}
	id, err := store.CreateBrowserRunBatch(r.Context(), acct.ID, k.id, key, request, inputs, maxWaiting, h.runKinds())
	if err != nil {
		return "", k.problem(h, acct, "", err)
	}
	return id, nil
}

func (k RunKind) problem(h *Handler, acct state.Account, schedule string, err error) *api.Problem {
	if errors.Is(err, agentstore.ErrNotFound) {
		if schedule != "" {
			return k.scheduleMissing(schedule)
		}
		return k.batchMissing()
	}
	if errors.Is(err, agentstore.ErrRunScheduleKind) {
		return api.ErrRunScheduleNameTaken(schedule)
	}
	return h.problem(acct, "sandbox."+k.id+"_run_batch", err)
}

// writeBatch answers with a batch and a page of its items.
func (k RunKind) writeBatch(h *Handler, w http.ResponseWriter, r *http.Request, store BrowserBatchStore, acct state.Account, id string, status int) {
	after, limit, p := batchPage(r)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	list, err := store.BrowserRunBatches(r.Context(), acct.ID, k.id, id, "", 1)
	var items []agentstore.BrowserRunBatchItem
	if err == nil {
		// One more than the page says whether another follows.
		items, err = store.BrowserRunItems(r.Context(), list[0].ID, after, limit+1)
	}
	if err != nil {
		api.WriteProblem(w, k.problem(h, acct, "", err))
		return
	}
	out := browserBatchView(list[0])
	if len(items) > limit {
		items = items[:limit]
		out.NextAfter = items[limit-1].N
	}
	for _, item := range items {
		out.Items = append(out.Items, browserBatchItemView(item))
	}
	httpkit.WriteJSON(w, status, out)
}

// batchPage is ?after= and ?limit= of a batch's items.
func batchPage(r *http.Request) (after, limit int, p *api.Problem) {
	limit = api.SandboxBrowserRunBatchItemsPageMax
	for name, v := range map[string]*int{"after": &after, "limit": &limit} {
		raw := r.URL.Query().Get(name)
		if raw == "" {
			continue
		}
		n, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || n < 0 {
			return 0, 0, api.ErrValidation(name + " must be a whole number, 0 or more")
		}
		*v = int(n)
	}
	if limit < 1 || limit > api.SandboxBrowserRunBatchItemsPageMax {
		return 0, 0, api.ErrValidation("limit must be 1 to " + strconv.Itoa(api.SandboxBrowserRunBatchItemsPageMax))
	}
	return after, limit, nil
}

func browserBatchView(b agentstore.BrowserRunBatch) api.SandboxBrowserRunBatch {
	out := api.SandboxBrowserRunBatch{ID: b.ID, State: api.SandboxBrowserRunBatchFinished, Schedule: b.Schedule, Runs: b.Counts, Run: b.Request,
		CreatedAt: b.CreatedAt, CancelledAt: b.CancelledAt}
	if b.Counts.Waiting+b.Counts.Active > 0 {
		out.State = api.SandboxBrowserRunBatchActive
	}
	return out
}

func browserBatchItemView(i agentstore.BrowserRunBatchItem) api.SandboxBrowserRunBatchItem {
	out := api.SandboxBrowserRunBatchItem{N: i.N, Inputs: i.Inputs, State: i.State, SandboxID: i.SessionID, RunID: i.RunID, Answer: i.Answer,
		Data: i.Data, GoalReached: i.GoalReached, GoalProblem: i.GoalProblem, FinishedAt: i.FinishedAt}
	if i.State == agentstore.BrowserRunItemStarted { // Its run was deleted.
		out.State, i.ErrorCode, i.ErrorDetail = api.SandboxDesktopRunFailed, api.CodeSandboxDesktopRunNotFound, "the run's record was deleted"
	}
	if i.ErrorCode != "" {
		out.Error = &api.SandboxDesktopRunError{Code: i.ErrorCode, Detail: i.ErrorDetail}
	}
	return out
}

// ListBatches handles GET /v1/browser-run-batches: the newest,
// with ?schedule= only that schedule's.
func (k RunKind) ListBatches(h *Handler, w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := k.store(h, w)
	if !ok {
		return
	}
	list, err := store.BrowserRunBatches(r.Context(), acct.ID, k.id, "", r.URL.Query().Get("schedule"), api.SandboxBrowserRunBatchListMax)
	if err != nil {
		api.WriteProblem(w, k.problem(h, acct, "", err))
		return
	}
	out := api.SandboxBrowserRunBatchList{Batches: make([]api.SandboxBrowserRunBatch, 0, len(list))}
	for _, b := range list {
		b.Request = nil // Up to 64 KB each; GET …/{id} has it.
		out.Batches = append(out.Batches, browserBatchView(b))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetBatch handles GET /v1/browser-run-batches/{id}.
func (k RunKind) GetBatch(h *Handler, w http.ResponseWriter, r *http.Request, acct state.Account) {
	if store, ok := k.store(h, w); ok {
		k.writeBatch(h, w, r, store, acct, r.PathValue("id"), http.StatusOK)
	}
}

// CancelBatch handles POST /v1/browser-run-batches/{id}/cancel: no
// waiting run starts, and the active ones are cancelled.
func (k RunKind) CancelBatch(h *Handler, w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := k.store(h, w)
	if !ok {
		return
	}
	runs, ok := h.runStore(w)
	if !ok {
		return
	}
	active, err := store.CancelBrowserRunBatch(r.Context(), acct.ID, k.id, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, k.problem(h, acct, "", err))
		return
	}
	for _, run := range active {
		if _, err := runs.CancelSandboxDesktopRun(r.Context(), acct.ID, run.SessionID, run.ID); err != nil {
			// A repeated cancel takes the rest.
			api.WriteProblem(w, h.problem(acct, "sandbox.run.cancel", err))
			return
		}
	}
	k.writeBatch(h, w, r, store, acct, r.PathValue("id"), http.StatusOK)
}

// PutSchedule handles PUT /v1/browser-run-schedules/{name} (§2).
func (k RunKind) PutSchedule(h *Handler, w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := k.startStore(h, w)
	if !ok {
		return
	}
	runs, ok := h.runStore(w)
	if !ok {
		return
	}
	body, ok := k.decodeSchedule(w, r)
	if !ok {
		return
	}
	schedule, p := k.schedule(h, r, runs, acct, body)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	saved, err := store.SaveBrowserRunSchedule(r.Context(), schedule, api.SandboxBrowserRunSchedulesMax[acct.Plan.PlanIndex()])
	if err != nil {
		api.WriteProblem(w, k.problem(h, acct, schedule.Name, err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, browserScheduleView(saved))
}

func (k RunKind) schedule(h *Handler, r *http.Request, runs RunStore, acct state.Account,
	body laterRun) (agentstore.BrowserRunSchedule, *api.Problem) {
	sc := agentstore.BrowserRunSchedule{AccountID: acct.ID, Name: r.PathValue("name"), Kind: k.id, Cron: strings.TrimSpace(body.cron), Paused: body.paused}
	if !api.ValidSandboxBrowserRunScheduleName(sc.Name) {
		return sc, api.ErrValidation("a schedule's name must be 1-63 lowercase letters, digits, - or _, starting with a letter or digit")
	}
	p := api.ValidateSandboxBrowserRunCron(sc.Cron, body.timezone)
	if p != nil {
		return sc, p
	}
	timezone, next, err := api.NextSandboxBrowserRun(sc.Cron, body.timezone, h.now())
	if err != nil {
		return sc, api.ErrValidation("cron must be a five-field cron expression that can occur, such as 0 9 * * 1-5")
	}
	sc.Timezone, sc.NextAt = timezone, &next
	if sc.Key, p = browserRunKey(r.Context()); p != nil {
		return sc, p
	}
	if sc.Request, p = k.stored(h, r, runs, acct, body, nil); p != nil || sc.Paused {
		return sc, p
	}
	if err := h.keepScheduleFiles(r.Context(), runs, acct, sc.Request, next); err != nil {
		return sc, h.problem(acct, "sandbox.run.files", err)
	}
	return sc, nil
}

func browserScheduleView(s agentstore.BrowserRunSchedule) api.SandboxBrowserRunSchedule {
	return api.SandboxBrowserRunSchedule{Name: s.Name, Cron: s.Cron, Timezone: s.Timezone, Paused: s.Paused, Run: s.Request, NextRunAt: s.NextAt,
		LastError: s.LastError, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt}
}

// ListSchedules handles GET /v1/browser-run-schedules.
func (k RunKind) ListSchedules(h *Handler, w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := k.store(h, w)
	if !ok {
		return
	}
	list, err := store.BrowserRunSchedules(r.Context(), acct.ID, k.id, "", schedulesListMax)
	if err != nil {
		api.WriteProblem(w, k.problem(h, acct, "", err))
		return
	}
	out := api.SandboxBrowserRunScheduleList{Schedules: make([]api.SandboxBrowserRunSchedule, 0, len(list))}
	for _, s := range list {
		out.Schedules = append(out.Schedules, browserScheduleView(s))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetSchedule handles GET /v1/browser-run-schedules/{name}.
func (k RunKind) GetSchedule(h *Handler, w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := k.store(h, w)
	if !ok {
		return
	}
	list, err := store.BrowserRunSchedules(r.Context(), acct.ID, k.id, r.PathValue("name"), 1)
	if err != nil {
		api.WriteProblem(w, k.problem(h, acct, r.PathValue("name"), err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, browserScheduleView(list[0]))
}

// DeleteSchedule handles DELETE /v1/browser-run-schedules/{name}.
// Runs it started go on.
func (k RunKind) DeleteSchedule(h *Handler, w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := k.store(h, w)
	if !ok {
		return
	}
	if err := store.DeleteBrowserRunSchedule(r.Context(), acct.ID, k.id, r.PathValue("name")); err != nil {
		api.WriteProblem(w, k.problem(h, acct, r.PathValue("name"), err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
