// adr: 20261226110000 — batches and schedules of browser runs: what they
// take, whom a later run is for, and what waits, fails or stops.
package sandboxes_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// batchFakeStore adds one batch and one schedule to the recipes' store.
type batchFakeStore struct {
	*recipeFakeStore
	batch    agentstore.BrowserRunBatchClaim
	inputs   []map[string]string
	failed   map[int]string
	released []time.Duration
	schedule agentstore.BrowserRunSchedule
	due      agentstore.BrowserRunDue
	outcome  string
	fireErr  error
	counted  []string
}

func (f *batchFakeStore) CreateBrowserRunBatch(_ context.Context, accountID, kind string, key agentstore.BrowserRunKey, request, inputs json.RawMessage, _ int, counted []string) (string, error) {
	f.counted = counted
	f.batch = agentstore.BrowserRunBatchClaim{ID: "b-1", AccountID: accountID, Kind: kind, Key: key, Request: request}
	return "b-1", json.Unmarshal(inputs, &f.inputs)
}

func (f *batchFakeStore) BrowserRunBatches(_ context.Context, _, kind, id, _ string, _ int) ([]agentstore.BrowserRunBatch, error) {
	if kind != f.batch.Kind || (id != "" && id != f.batch.ID) {
		return nil, agentstore.ErrNotFound
	}
	return []agentstore.BrowserRunBatch{{ID: f.batch.ID, Request: f.batch.Request, Counts: api.SandboxBrowserRunBatchCounts{Waiting: len(f.inputs)}}}, nil
}

func (f *batchFakeStore) BrowserRunItems(_ context.Context, _ string, after, limit int) (out []agentstore.BrowserRunBatchItem, _ error) {
	for i := after; i < len(f.inputs) && len(out) < limit; i++ {
		out = append(out, agentstore.BrowserRunBatchItem{N: i + 1, State: api.SandboxBrowserRunItemWaiting})
	}
	return out, nil
}

func (f *batchFakeStore) CancelBrowserRunBatch(context.Context, string, string, string) ([]agentstore.SandboxDesktopRun, error) {
	return nil, nil
}

func (f *batchFakeStore) ClaimBrowserRunBatch(_ context.Context, _ time.Duration, kinds []string) (agentstore.BrowserRunBatchClaim, error) {
	if f.batch.ID == "" || !slices.Contains(kinds, f.batch.Kind) && f.batch.Age <= 24*time.Hour {
		return f.batch, agentstore.ErrNotFound
	}
	return f.batch, nil
}

func (f *batchFakeStore) WaitingBrowserRunItems(context.Context, string, int) (out []agentstore.WaitingBrowserRunItem, _ error) {
	for i, in := range f.inputs {
		raw, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		out = append(out, agentstore.WaitingBrowserRunItem{N: i + 1, Inputs: raw})
	}
	return out, nil
}

func (f *batchFakeStore) FailBrowserRunItems(_ context.Context, _ string, n int, code, _ string) error {
	f.failed[n] = code
	return nil
}

func (f *batchFakeStore) ReleaseBrowserRunBatch(_ context.Context, _ string, delay time.Duration) error {
	f.released = append(f.released, delay)
	return nil
}

func (f *batchFakeStore) PruneBrowserRunBatches(context.Context, int) error { return nil }

func (f *batchFakeStore) SaveBrowserRunSchedule(_ context.Context, sc agentstore.BrowserRunSchedule, _ int) (agentstore.BrowserRunSchedule, error) {
	if f.schedule.Name == sc.Name && f.schedule.Kind != sc.Kind {
		return sc, agentstore.ErrRunScheduleKind
	}
	f.schedule = sc
	return sc, nil
}

func (f *batchFakeStore) BrowserRunSchedules(_ context.Context, _, kind, name string, _ int) ([]agentstore.BrowserRunSchedule, error) {
	if kind != f.schedule.Kind || (name != "" && name != f.schedule.Name) {
		return nil, agentstore.ErrNotFound
	}
	return []agentstore.BrowserRunSchedule{f.schedule}, nil
}

func (f *batchFakeStore) DeleteBrowserRunSchedule(_ context.Context, _, _, name string) error {
	if name != f.schedule.Name {
		return agentstore.ErrNotFound
	}
	return nil
}

func (f *batchFakeStore) ClaimBrowserRunSchedule(_ context.Context, _ time.Duration, kinds []string) (agentstore.BrowserRunDue, error) {
	if !slices.Contains(kinds, f.due.Kind) {
		return f.due, agentstore.ErrNotFound
	}
	return f.due, nil
}

func (f *batchFakeStore) FireBrowserRunSchedule(context.Context, agentstore.BrowserRunDue, time.Time, string, int, []string) error {
	f.outcome = "fired"
	return f.fireErr
}

func (f *batchFakeStore) SkipBrowserRunSchedule(_ context.Context, _ agentstore.BrowserRunDue, _ time.Time, reason string) error {
	f.outcome = "skipped " + reason
	return nil
}

func (f *batchFakeStore) DelayBrowserRunSchedule(_ context.Context, _ agentstore.BrowserRunDue, _ time.Duration, reason string) error {
	f.outcome = "delayed " + reason
	return nil
}

func (f *batchFakeStore) PauseBrowserRunSchedule(_ context.Context, _ agentstore.BrowserRunDue, reason string) error {
	f.outcome = "paused " + reason
	return nil
}

const batchKeyID = "6f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11"

func batchesFixture(t *testing.T) (*fixture, *batchFakeStore) {
	f, recipes := recipesFixture(t)
	store := &batchFakeStore{recipeFakeStore: recipes, failed: map[int]string{}}
	f.h.Store, f.h.BrowserBatches = store, true
	f.h.JobAccount = func(context.Context, string) (state.Account, error) {
		acct := pro()
		acct.Status = state.AccountActive
		return acct, nil
	}
	f.h.BrowserRunCaller = func(ctx context.Context, _, keyID string) (context.Context, error) {
		return middleware.WithPrincipal(ctx, pro(), &state.APIKey{ID: keyID, AccountID: account}, nil), nil
	}
	return f, store
}

func (f *fixture) batch(handle func(*sandboxes.Handler, http.ResponseWriter, *http.Request, state.Account), query, name, body string, key *state.APIKey) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/v1/browser-run-batches"+query, strings.NewReader(body))
	r.SetPathValue("name", name)
	r.SetPathValue("id", name)
	if key != nil {
		r = r.WithContext(middleware.WithPrincipal(r.Context(), pro(), key, nil))
	}
	w := httptest.NewRecorder()
	handle(f.h, w, r, pro())
	return w
}

const batchRun = `"goal":"Find the price of {{product}}","start_url":"https://shop.example.com/?q={{product:query}}","integration_id":"` + recipeIntegration + `","model":"claude-sonnet-5-6"`

func TestCreateBrowserRunBatch(t *testing.T) {
	f, store := batchesFixture(t)
	create := sandboxes.BrowserRunKind.CreateBatch
	w := f.batch(create, "?limit=1", "", `{"run":{`+batchRun+`},"inputs":[{"product":"mug"},{"product":"red cup"}]}`, &state.APIKey{ID: batchKeyID})
	if w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), `"next_after":1`) || !strings.Contains(w.Body.String(), `"state":"active"`) {
		t.Fatalf("create = %d %s", w.Code, w.Body)
	}
	if len(store.created) != 0 || store.batch.Key != (agentstore.BrowserRunKey{AccountID: account, ID: batchKeyID}) ||
		!strings.Contains(string(store.batch.Request), "{{product}}") {
		t.Fatalf("stored %s for %+v, started %d", store.batch.Request, store.batch.Key, len(store.created))
	}
	for name, tc := range map[string]struct {
		body, code string
		key        *state.APIKey
	}{
		"no inputs":             {`{"run":{` + batchRun + `},"inputs":[]}`, api.CodeValidation, nil},
		"another name":          {`{"run":{` + batchRun + `},"inputs":[{"product":"mug"},{"item":"cup"}]}`, api.CodeValidation, nil},
		"an unused name":        {`{"run":{` + batchRun + `},"inputs":[{"product":"mug","size":"xl"}]}`, api.CodeValidation, nil},
		"a placeholder unset":   {`{"run":{` + batchRun + `},"inputs":[{}]}`, api.CodeValidation, nil},
		"inputs on the run":     {`{"run":{` + batchRun + `,"inputs":{"product":"mug"}},"inputs":[{"product":"mug"}]}`, api.CodeValidation, nil},
		"an unknown recipe":     {`{"run":{"recipe":"none"},"inputs":[{"product":"mug"}]}`, api.CodeBrowserRecipeNotFound, nil},
		"a credential's value":  {`{"run":{` + batchRun + `,"credentials":[{"use":"type","name":"shop","hosts":["shop.example.com"],"value":"hunter2"}]},"inputs":[{"product":"mug"}]}`, api.CodeValidation, nil},
		"a run's own token":     {`{"run":{` + batchRun + `},"inputs":[{"product":"mug"}]}`, api.CodeForbidden, &state.APIKey{ID: "callback"}},
		"a keyless CI token":    {`{"run":{` + batchRun + `},"inputs":[{"product":"mug"}]}`, api.CodeForbidden, &state.APIKey{ID: batchKeyID, AgentRunTokenID: "t"}},
		"a page that is no URL": {`{"run":{"goal":"Read {{u}}","start_url":"{{u}}","integration_id":"` + recipeIntegration + `","model":"m"},"inputs":[{"u":"shop"}]}`, api.CodeValidation, nil},
	} {
		t.Run(name, func(t *testing.T) {
			if w := f.batch(create, "", "", tc.body, tc.key); w.Code < 400 || !strings.Contains(w.Body.String(), `"`+tc.code+`"`) {
				t.Errorf("= %d %s, want %s", w.Code, w.Body, tc.code)
			}
		})
	}
	if w := f.batch(sandboxes.BrowserRunKind.GetBatch, "?limit=0", "b-1", "", nil); w.Code != http.StatusBadRequest && w.Code != http.StatusUnprocessableEntity {
		t.Errorf("limit 0 = %d", w.Code)
	}
	f.h.BrowserBatches = false
	if w := f.batch(create, "", "", `{}`, nil); w.Code != http.StatusServiceUnavailable {
		t.Errorf("switched off = %d", w.Code)
	}
}

// §3: runs start in order for the key that asked, wait at a cap, and one that
// can never start does not hold the rest.
func TestProcessBrowserRunBatch(t *testing.T) {
	f, store := batchesFixture(t)
	ctx := context.Background()
	reset := func() {
		store.batch = agentstore.BrowserRunBatchClaim{ID: "b-1", AccountID: account, Kind: agentstore.RunKindBrowser, Key: agentstore.BrowserRunKey{AccountID: account, ID: batchKeyID},
			Request: json.RawMessage(`{` + batchRun + `}`)}
		store.inputs = []map[string]string{{"product": "mug"}, {"product": "red cup"}}
		store.created, store.admitted, store.released, store.oneCallErr = nil, nil, nil, nil
		clear(store.failed)
	}
	reset()
	if err := f.h.ProcessBrowserRunBatch(ctx); err != nil {
		t.Fatal(err)
	}
	if len(store.created) != 2 || store.created[1].Goal != "Find the price of red cup" || store.startURL != "https://shop.example.com/?q=red+cup" ||
		*store.admitted[1].BrowserRunItem != (agentstore.BrowserRunItem{BatchID: "b-1", N: 2}) || store.admitted[1].CreatedByKeyID != batchKeyID {
		t.Fatalf("started %+v at %s, admitted %+v", store.created, store.startURL, store.admitted)
	}
	for name, tc := range map[string]struct {
		setup  func()
		failed map[int]string
		delay  time.Duration
	}{
		"the active runs are at the cap": {func() { store.oneCallErr = &agentstore.SandboxDesktopRunsBusyError{Active: 5} }, nil, 10 * time.Second},
		"the key's sessions are": {func() {
			store.oneCallErr = &agentstore.LimitError{Limit: agentstore.LimitAgentConnectionSandboxes, Max: 1, Observed: 2}
		}, nil, 10 * time.Second},
		"the profile is in use":     {func() { store.oneCallErr = &agentstore.BrowserProfileInUseError{} }, nil, 10 * time.Second},
		"a run can never start":     {func() { store.inputs[0]["product"] = strings.Repeat("x", 17000) }, map[int]string{1: api.CodeValidation}, 0},
		"an item is already taken":  {func() { store.oneCallErr = agentstore.ErrBrowserRunItemGone }, nil, 0},
		"the batch waited a day":    {func() { store.batch.Age = 25 * time.Hour }, map[int]string{0: api.CodeBrowserRunItemWaitExpired}, 0},
		"the key was revoked":       {func() { store.batch.Key.ID = "gone" }, map[int]string{0: api.CodeBrowserRunItemKeyEnded}, 0},
		"runs are off for the plan": {func() { f.h.BrowserRunsAllowed = func(state.Account) bool { return false } }, map[int]string{0: api.CodeBrowserRunItemRunNotStarted}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			reset()
			f.h.BrowserRunsAllowed = nil
			caller := f.h.BrowserRunCaller
			f.h.BrowserRunCaller = func(ctx context.Context, a, id string) (context.Context, error) {
				if id == "gone" {
					return nil, sandboxes.ErrBrowserRunKeyEnded
				}
				return caller(ctx, a, id)
			}
			defer func() { f.h.BrowserRunCaller = caller }()
			tc.setup()
			if err := f.h.ProcessBrowserRunBatch(ctx); err != nil {
				t.Fatal(err)
			}
			if len(store.failed) != len(tc.failed) || len(store.released) != 1 || store.released[0] != tc.delay {
				t.Fatalf("failed %v, released %v", store.failed, store.released)
			}
			for n, code := range tc.failed {
				if store.failed[n] != code {
					t.Errorf("item %d failed with %q, want %q", n, store.failed[n], code)
				}
			}
		})
	}
}

func TestBrowserRunSchedule(t *testing.T) {
	f, store := batchesFixture(t)
	put := sandboxes.BrowserRunKind.PutSchedule
	run := `"run":{"goal":"Read the price","start_url":"https://shop.example.com/","integration_id":"` + recipeIntegration + `","model":"m"}`
	w := f.batch(put, "", "daily", `{"cron":"0 9 * * 1-5","timezone":"Europe/Istanbul",`+run+`}`, nil)
	if w.Code != http.StatusOK || store.schedule.Timezone != "Europe/Istanbul" || store.schedule.NextAt == nil || !strings.Contains(w.Body.String(), `"next_run_at"`) {
		t.Fatalf("put = %d %s", w.Code, w.Body)
	}
	for name, tc := range map[string][2]string{
		"a bad name":     {"Daily Run", `{"cron":"0 9 * * *",` + run + `}`},
		"no cron":        {"daily", `{` + run + `}`},
		"every minute":   {"daily", `{"cron":"* * * * *",` + run + `}`},
		"no such day":    {"daily", `{"cron":"0 0 30 2 *",` + run + `}`},
		"no such zone":   {"daily", `{"cron":"0 9 * * *","timezone":"Mars/Base",` + run + `}`},
		"a run it lacks": {"daily", `{"cron":"0 9 * * *"}`},
	} {
		if w := f.batch(put, "", tc[0], tc[1], nil); w.Code < 400 || w.Code >= 500 {
			t.Errorf("%s = %d %s", name, w.Code, w.Body)
		}
	}
	if w := f.batch(sandboxes.BrowserRunKind.GetSchedule, "", "none", "", nil); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), api.CodeBrowserRunScheduleNotFound) {
		t.Errorf("an unknown schedule = %d %s", w.Code, w.Body)
	}
}

// §2: when a due slot records no run, and why.
func TestProcessBrowserRunSchedule(t *testing.T) {
	f, store := batchesFixture(t)
	base := f.h.BrowserRunCaller
	for name, tc := range map[string]struct {
		setup func()
		want  string
	}{
		"due":                {func() {}, "fired"},
		"two hours late":     {func() { store.due.Late = 2 * time.Hour }, "skipped " + api.SandboxBrowserRunScheduleMissed},
		"browser runs off":   {func() { f.h.BrowserRunsAllowed = func(state.Account) bool { return false } }, "skipped " + api.SandboxBrowserRunScheduleInactive},
		"too many waiting":   {func() { store.fireErr = &agentstore.LimitError{} }, "delayed " + api.SandboxBrowserRunScheduleFull},
		"its key is revoked": {func() { f.h.BrowserRunCaller = endedKey }, "paused " + api.SandboxBrowserRunScheduleKeyEnded},
	} {
		t.Run(name, func(t *testing.T) {
			store.due = agentstore.BrowserRunDue{AccountID: account, Name: "daily", Kind: agentstore.RunKindBrowser, Cron: "0 9 * * *", Timezone: "UTC",
				Request: json.RawMessage(`{` + batchRun + `}`),
				Key:     agentstore.BrowserRunKey{AccountID: account, ID: batchKeyID}}
			store.outcome, store.fireErr, f.h.BrowserRunsAllowed, f.h.BrowserRunCaller = "", nil, nil, base
			tc.setup()
			if err := f.h.ProcessBrowserRunSchedule(context.Background()); err != nil {
				t.Fatal(err)
			}
			if store.outcome != tc.want {
				t.Errorf("outcome %q, want %q", store.outcome, tc.want)
			}
		})
	}
	f.h.BrowserRunCaller = func(context.Context, string, string) (context.Context, error) {
		return nil, errors.New("database down")
	}
	// The cases above run in any order: the last may leave a late slot or a refusal.
	store.outcome, store.fireErr, store.due.Late, f.h.BrowserRunsAllowed = "", nil, 0, nil
	if err := f.h.ProcessBrowserRunSchedule(context.Background()); err == nil || store.outcome != "" {
		t.Errorf("an unreadable key = %v, outcome %q; the slot must stay for the next try", err, store.outcome)
	}
}

func endedKey(context.Context, string, string) (context.Context, error) {
	return nil, sandboxes.ErrBrowserRunKeyEnded
}
