package sandboxes

// Batches and schedules of one-call browser runs (ADR-20261226110000): the
// routes. browser_run_batch_worker.go starts the runs.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/desktoprun"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// BrowserBatchStore keeps batches and schedules; *agentstore.Store
// implements it.
type BrowserBatchStore interface {
	CreateBrowserRunBatch(ctx context.Context, accountID string, key agentstore.BrowserRunKey, request, inputs json.RawMessage, maxWaiting int) (string, error)
	BrowserRunBatches(ctx context.Context, accountID, batchID, schedule string, limit int) ([]agentstore.BrowserRunBatch, error)
	BrowserRunItems(ctx context.Context, batchID string, after, limit int) ([]agentstore.BrowserRunBatchItem, error)
	CancelBrowserRunBatch(ctx context.Context, accountID, batchID string) ([]agentstore.SandboxDesktopRun, error)
	ClaimBrowserRunBatch(ctx context.Context, lease time.Duration) (agentstore.BrowserRunBatchClaim, error)
	WaitingBrowserRunItems(ctx context.Context, batchID string, limit int) ([]agentstore.WaitingBrowserRunItem, error)
	FailBrowserRunItems(ctx context.Context, batchID string, n int, code, detail string) error
	ReleaseBrowserRunBatch(ctx context.Context, batchID string, delay time.Duration) error
	PruneBrowserRunBatches(ctx context.Context, keepDays int) error

	SaveBrowserRunSchedule(ctx context.Context, sc agentstore.BrowserRunSchedule, maxSchedules int) (agentstore.BrowserRunSchedule, error)
	BrowserRunSchedules(ctx context.Context, accountID, name string, limit int) ([]agentstore.BrowserRunSchedule, error)
	DeleteBrowserRunSchedule(ctx context.Context, accountID, name string) error
	ClaimBrowserRunSchedule(ctx context.Context, lease time.Duration) (agentstore.BrowserRunDue, error)
	FireBrowserRunSchedule(ctx context.Context, due agentstore.BrowserRunDue, next time.Time, busy string, maxWaiting int) error
	SkipBrowserRunSchedule(ctx context.Context, due agentstore.BrowserRunDue, next time.Time, reason string) error
	DelayBrowserRunSchedule(ctx context.Context, due agentstore.BrowserRunDue, delay time.Duration, reason string) error
	PauseBrowserRunSchedule(ctx context.Context, due agentstore.BrowserRunDue, reason string) error
}

var _ BrowserBatchStore = (*agentstore.Store)(nil)

// schedulesListMax bounds one listing: Scale's SandboxBrowserRunSchedulesMax.
var schedulesListMax = api.SandboxBrowserRunSchedulesMax[len(api.SandboxBrowserRunSchedulesMax)-1]

// browserBatchStore answers for a control plane without batches.
func (h *Handler) browserBatchStore(w http.ResponseWriter) (BrowserBatchStore, bool) {
	if !h.configured(w) {
		return nil, false
	}
	if !h.BrowserRuns || !h.BrowserBatches {
		api.WriteProblem(w, api.ErrBrowserRunBatchUnavailable())
		return nil, false
	}
	store, ok := h.Store.(BrowserBatchStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("browser run batches are unavailable on this control-plane host"))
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

// storedBrowserRun checks body as POST /v1/browser-runs would for its first
// run, and returns it as the batch or schedule keeps it.
func (h *Handler) storedBrowserRun(r *http.Request, store RunStore, acct state.Account, body api.SandboxBrowserRunRequest,
	inputs map[string]string) (json.RawMessage, *api.Problem) {
	for _, c := range body.Credentials {
		if c.Value != "" {
			return nil, api.ErrValidation("a batch or schedule stores its run, so its credentials name a secret group's value with secret, not value")
		}
	}
	raw, err := json.Marshal(body)
	if err != nil || len(raw) > runRequestMaxBytes {
		return nil, api.ErrValidation("run must be at most " + strconv.Itoa(runRequestMaxBytes>>10) + " KB")
	}
	first, p := browserRunFor(raw, inputs)
	if p == nil {
		_, p = h.prepareBrowserRun(r, store, acct, &first)
	}
	return raw, p
}

// browserRunFor is a stored run with one item's inputs: the recipe's, or the
// values of the goal's and start_url's placeholders.
func browserRunFor(raw json.RawMessage, inputs map[string]string) (api.SandboxBrowserRunRequest, *api.Problem) {
	var body api.SandboxBrowserRunRequest
	if err := json.Unmarshal(raw, &body); err != nil {
		return body, api.ErrInternal("the stored run could not be read")
	}
	switch {
	case len(inputs) == 0:
	case body.Recipe != "":
		body.Inputs = inputs
	default:
		run := desktoprun.Recipe{Goal: body.Goal, StartURL: body.StartURL}.Render(inputs)
		body.Goal, body.StartURL = run.Goal, run.StartURL
	}
	return body, nil
}

// batchInputsRefusal says why a batch's inputs do not fit its run, or "".
func batchInputsRefusal(body api.SandboxBrowserRunBatchRequest, maxItems int) string {
	if refusal := api.ValidateSandboxBrowserRunBatchInputs(body.Inputs, maxItems); refusal != "" {
		return refusal
	}
	if len(body.Run.Inputs) > 0 {
		return "a batch's inputs go beside run, one object for each run"
	}
	if body.Run.Recipe != "" {
		return "" // The recipe checks its own.
	}
	given := slices.Sorted(maps.Keys(body.Inputs[0]))
	used := desktoprun.Recipe{Goal: body.Run.Goal, StartURL: body.Run.StartURL}.Placeholders()
	if !slices.Equal(given, used) {
		return fmt.Sprintf("inputs must name exactly the {{name}} placeholders of goal and start_url: they use [%s], inputs have [%s]",
			strings.Join(used, ", "), strings.Join(given, ", "))
	}
	return ""
}

// CreateBrowserRunBatch handles POST /v1/browser-run-batches (§1).
func (h *Handler) CreateBrowserRunBatch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.browserBatchStore(w)
	if !ok {
		return
	}
	runs, ok := h.runStore(w)
	if !ok {
		return
	}
	var body api.SandboxBrowserRunBatchRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.SandboxBrowserRunBatchMaxBytes) {
		return
	}
	id, p := h.createBrowserRunBatch(r, store, runs, acct, body)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	h.writeBrowserRunBatch(w, r, store, acct, id, http.StatusAccepted)
}

func (h *Handler) createBrowserRunBatch(r *http.Request, store BrowserBatchStore, runs RunStore, acct state.Account,
	body api.SandboxBrowserRunBatchRequest) (string, *api.Problem) {
	maxWaiting := api.SandboxBrowserRunItemsWaitingMax[acct.Plan.PlanIndex()]
	if maxWaiting == 0 {
		return "", api.ErrAgentLimit(acct.Plan, agentstore.LimitBrowserRunItemsWaiting, 0, len(body.Inputs))
	}
	if refusal := batchInputsRefusal(body, maxWaiting); refusal != "" {
		return "", api.ErrValidation(refusal)
	}
	key, p := browserRunKey(r.Context())
	if p != nil {
		return "", p
	}
	request, p := h.storedBrowserRun(r, runs, acct, body.Run, body.Inputs[0])
	if p != nil {
		return "", p
	}
	inputs, err := json.Marshal(body.Inputs)
	if err != nil {
		return "", api.ErrValidation("inputs could not be stored")
	}
	id, err := store.CreateBrowserRunBatch(r.Context(), acct.ID, key, request, inputs, maxWaiting)
	if err != nil {
		return "", h.browserBatchProblem(acct, "", err)
	}
	return id, nil
}

func (h *Handler) browserBatchProblem(acct state.Account, schedule string, err error) *api.Problem {
	if errors.Is(err, agentstore.ErrNotFound) {
		if schedule != "" {
			return api.ErrBrowserRunScheduleNotFound(schedule)
		}
		return api.ErrBrowserRunBatchNotFound()
	}
	return h.problem(acct, "sandbox.browser_run_batch", err)
}

// writeBrowserRunBatch answers with a batch and a page of its items.
func (h *Handler) writeBrowserRunBatch(w http.ResponseWriter, r *http.Request, store BrowserBatchStore, acct state.Account, id string, status int) {
	after, limit, p := batchPage(r)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	list, err := store.BrowserRunBatches(r.Context(), acct.ID, id, "", 1)
	var items []agentstore.BrowserRunBatchItem
	if err == nil {
		// One more than the page says whether another follows.
		items, err = store.BrowserRunItems(r.Context(), list[0].ID, after, limit+1)
	}
	if err != nil {
		api.WriteProblem(w, h.browserBatchProblem(acct, "", err))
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
		Data: i.Data, FinishedAt: i.FinishedAt}
	if i.State == agentstore.BrowserRunItemStarted { // Its run was deleted.
		out.State, i.ErrorCode, i.ErrorDetail = api.SandboxDesktopRunFailed, api.CodeSandboxDesktopRunNotFound, "the run's record was deleted"
	}
	if i.ErrorCode != "" {
		out.Error = &api.SandboxDesktopRunError{Code: i.ErrorCode, Detail: i.ErrorDetail}
	}
	return out
}

// ListBrowserRunBatches handles GET /v1/browser-run-batches: the newest,
// with ?schedule= only that schedule's.
func (h *Handler) ListBrowserRunBatches(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.browserBatchStore(w)
	if !ok {
		return
	}
	list, err := store.BrowserRunBatches(r.Context(), acct.ID, "", r.URL.Query().Get("schedule"), api.SandboxBrowserRunBatchListMax)
	if err != nil {
		api.WriteProblem(w, h.browserBatchProblem(acct, "", err))
		return
	}
	out := api.SandboxBrowserRunBatchList{Batches: make([]api.SandboxBrowserRunBatch, 0, len(list))}
	for _, b := range list {
		b.Request = nil // Up to 64 KB each; GET …/{id} has it.
		out.Batches = append(out.Batches, browserBatchView(b))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetBrowserRunBatch handles GET /v1/browser-run-batches/{id}.
func (h *Handler) GetBrowserRunBatch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if store, ok := h.browserBatchStore(w); ok {
		h.writeBrowserRunBatch(w, r, store, acct, r.PathValue("id"), http.StatusOK)
	}
}

// CancelBrowserRunBatch handles POST /v1/browser-run-batches/{id}/cancel: no
// waiting run starts, and the active ones are cancelled.
func (h *Handler) CancelBrowserRunBatch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.browserBatchStore(w)
	if !ok {
		return
	}
	runs, ok := h.runStore(w)
	if !ok {
		return
	}
	active, err := store.CancelBrowserRunBatch(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.browserBatchProblem(acct, "", err))
		return
	}
	for _, run := range active {
		if _, err := runs.CancelSandboxDesktopRun(r.Context(), acct.ID, run.SessionID, run.ID); err != nil {
			// A repeated cancel takes the rest.
			api.WriteProblem(w, h.problem(acct, "sandbox.run.cancel", err))
			return
		}
	}
	h.writeBrowserRunBatch(w, r, store, acct, r.PathValue("id"), http.StatusOK)
}

// PutBrowserRunSchedule handles PUT /v1/browser-run-schedules/{name} (§2).
func (h *Handler) PutBrowserRunSchedule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.browserBatchStore(w)
	if !ok {
		return
	}
	runs, ok := h.runStore(w)
	if !ok {
		return
	}
	var body api.SandboxBrowserRunScheduleRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, runRequestMaxBytes) {
		return
	}
	schedule, p := h.browserRunSchedule(r, runs, acct, body)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	saved, err := store.SaveBrowserRunSchedule(r.Context(), schedule, api.SandboxBrowserRunSchedulesMax[acct.Plan.PlanIndex()])
	if err != nil {
		api.WriteProblem(w, h.browserBatchProblem(acct, schedule.Name, err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, browserScheduleView(saved))
}

func (h *Handler) browserRunSchedule(r *http.Request, runs RunStore, acct state.Account,
	body api.SandboxBrowserRunScheduleRequest) (agentstore.BrowserRunSchedule, *api.Problem) {
	sc := agentstore.BrowserRunSchedule{AccountID: acct.ID, Name: r.PathValue("name"), Cron: strings.TrimSpace(body.Cron), Paused: body.Paused}
	if !api.ValidSandboxBrowserRunScheduleName(sc.Name) {
		return sc, api.ErrValidation("a schedule's name must be 1-63 lowercase letters, digits, - or _, starting with a letter or digit")
	}
	p := api.ValidateSandboxBrowserRunCron(sc.Cron, body.Timezone)
	if p != nil {
		return sc, p
	}
	timezone, next, err := api.NextSandboxBrowserRun(sc.Cron, body.Timezone, h.now())
	if err != nil {
		return sc, api.ErrValidation("cron must be a five-field cron expression that can occur, such as 0 9 * * 1-5")
	}
	sc.Timezone, sc.NextAt = timezone, &next
	if sc.Key, p = browserRunKey(r.Context()); p != nil {
		return sc, p
	}
	sc.Request, p = h.storedBrowserRun(r, runs, acct, body.Run, nil)
	return sc, p
}

func browserScheduleView(s agentstore.BrowserRunSchedule) api.SandboxBrowserRunSchedule {
	return api.SandboxBrowserRunSchedule{Name: s.Name, Cron: s.Cron, Timezone: s.Timezone, Paused: s.Paused, Run: s.Request, NextRunAt: s.NextAt,
		LastError: s.LastError, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt}
}

// ListBrowserRunSchedules handles GET /v1/browser-run-schedules.
func (h *Handler) ListBrowserRunSchedules(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.browserBatchStore(w)
	if !ok {
		return
	}
	list, err := store.BrowserRunSchedules(r.Context(), acct.ID, "", schedulesListMax)
	if err != nil {
		api.WriteProblem(w, h.browserBatchProblem(acct, "", err))
		return
	}
	out := api.SandboxBrowserRunScheduleList{Schedules: make([]api.SandboxBrowserRunSchedule, 0, len(list))}
	for _, s := range list {
		out.Schedules = append(out.Schedules, browserScheduleView(s))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetBrowserRunSchedule handles GET /v1/browser-run-schedules/{name}.
func (h *Handler) GetBrowserRunSchedule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.browserBatchStore(w)
	if !ok {
		return
	}
	list, err := store.BrowserRunSchedules(r.Context(), acct.ID, r.PathValue("name"), 1)
	if err != nil {
		api.WriteProblem(w, h.browserBatchProblem(acct, r.PathValue("name"), err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, browserScheduleView(list[0]))
}

// DeleteBrowserRunSchedule handles DELETE /v1/browser-run-schedules/{name}.
// Runs it started go on.
func (h *Handler) DeleteBrowserRunSchedule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.browserBatchStore(w)
	if !ok {
		return
	}
	if err := store.DeleteBrowserRunSchedule(r.Context(), acct.ID, r.PathValue("name")); err != nil {
		api.WriteProblem(w, h.browserBatchProblem(acct, r.PathValue("name"), err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
