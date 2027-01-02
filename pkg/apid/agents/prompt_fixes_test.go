package agents_test

// adr: 20261227160000 §3 — a suggested prompt is tested on past runs under one
// spending cap, and only one that helped is proposed.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type promptFixStore struct {
	failureStore
	created agentstore.NewPromptFix
	fix     agentstore.PromptFix
	// ends is how each replay ends, by position; results are the runs' ones.
	ends       map[int]agentstore.Run
	results    map[string]string
	spend      int64
	started    []agentstore.Admission
	startErr   error
	waited     []time.Duration
	applyErr   error
	versionErr error
	cancelled  int
	// agent and latest are the agent as it is now.
	agent  agentstore.Agent
	latest agentstore.Version
	// The second try: what its explanation used and spends, and how its
	// admission ends. output is what a sample's event wrote.
	usedIntegrations map[string]string
	retrySpend       int64
	admitErr         error
	output           string
}

func (f *promptFixStore) RunInputUntrusted(context.Context, string, string) (bool, error) {
	return true, nil
}
func (f *promptFixStore) AdmitDevRun(context.Context, agentstore.Admission, agentstore.DeployTarget, agentstore.DeployedAgent) (agentstore.Run, error) {
	return agentstore.Run{}, errors.New("unused")
}
func (f *promptFixStore) ReserveDevSource(context.Context, string, agentstore.RunSource, int64) (bool, error) {
	return false, errors.New("unused")
}

func (f *promptFixStore) Agent(context.Context, string, string) (agentstore.Agent, agentstore.Version, error) {
	if f.agent.ID != "" {
		return f.agent, f.latest, nil
	}
	return agentstore.Agent{ID: "agent-1", Name: "triage", LatestVersion: 2}, agentstore.Version{Version: 2}, nil
}
func (f *promptFixStore) CompleteDevSource(context.Context, string, string) error {
	return errors.New("unused")
}
func (f *promptFixStore) SweepDevSources(context.Context, string, time.Time, int, agentstore.DevSourceRemover) (int, error) {
	return 0, errors.New("unused")
}

func (f *promptFixStore) Version(context.Context, string, string, int) (agentstore.Version, error) {
	return agentstore.Version{Version: 2, VersionSpec: agentstore.VersionSpec{PromptTemplate: "Old {{x}}\n", Integrations: f.usedIntegrations}}, f.versionErr
}

func (f *promptFixStore) CreatePromptFix(_ context.Context, in agentstore.NewPromptFix) (agentstore.PromptFix, bool, error) {
	f.created = in
	return agentstore.PromptFix{ID: "f1", State: api.AgentPromptFixTesting}, false, f.err
}
func (f *promptFixStore) AgentPromptFix(context.Context, string, string, string) (agentstore.PromptFix, error) {
	return f.fix, f.err
}
func (f *promptFixStore) PromptFixes(context.Context, string, string) ([]agentstore.PromptFix, error) {
	return []agentstore.PromptFix{f.fix}, f.err
}
func (f *promptFixStore) ApplyPromptFix(context.Context, string, string, string, int) (agentstore.PromptFix, error) {
	return f.fix, f.applyErr
}
func (f *promptFixStore) ClaimPromptFixes(context.Context, time.Duration, int) ([]agentstore.PromptFix, error) {
	if f.fix.FinishedAt != nil {
		return nil, nil
	}
	fix := f.fix
	fix.Replays = append([]agentstore.PromptFixReplay(nil), fix.Replays...)
	return []agentstore.PromptFix{fix}, nil
}
func (f *promptFixStore) StartPromptFixReplay(_ context.Context, _ agentstore.PromptFix, position int, a agentstore.Admission, capped bool) error {
	if f.startErr != nil {
		return f.startErr
	}
	f.started = append(f.started, a)
	r := &f.fix.Replays[position-1]
	r.ReplayRunID, r.Capped, r.SpendMillicents = "replay-"+r.PastRunID, capped, f.spend
	return nil
}
func (f *promptFixStore) JudgePromptFixReplay(_ context.Context, _ string, position int, verdict string, changes int, detail string) error {
	r := &f.fix.Replays[position-1]
	r.Verdict, r.Changes, r.Detail = verdict, changes, detail
	return nil
}
func (f *promptFixStore) WaitPromptFix(_ context.Context, _ string, delay time.Duration, _ string) error {
	f.waited = append(f.waited, delay)
	return nil
}
func (f *promptFixStore) OpenPromptFix(context.Context, string) error {
	now := time.Now()
	f.fix.State, f.fix.OpeningAt = api.AgentPromptFixOpening, &now
	return nil
}
func (f *promptFixStore) FinishPromptFix(_ context.Context, _, state, detail string, number int64, url string) error {
	now := time.Now()
	f.fix.State, f.fix.Detail, f.fix.PullRequestNumber, f.fix.PullRequestURL, f.fix.FinishedAt = state, detail, number, url, &now
	return nil
}
func (f *promptFixStore) RunResult(_ context.Context, _, id string) (json.RawMessage, error) {
	return json.RawMessage(f.results[id]), nil
}
func (f *promptFixStore) CancelRun(_ context.Context, _, id string) (agentstore.Run, error) {
	f.cancelled++
	return agentstore.Run{ID: id}, nil
}

func (f *promptFixStore) Run(_ context.Context, _, id string) (agentstore.Run, error) {
	for i, r := range f.fix.Replays {
		if r.ReplayRunID == id && id != "" {
			run := f.ends[i+1]
			run.ID = id
			return run, nil
		}
	}
	run := *pastRun()
	run.ID, run.Checkout, run.GitHub = id, nil, nil
	return run, nil
}

type fakePrompts struct {
	change agents.PromptChange
	err    error
}

func (f *fakePrompts) OpenPromptPullRequest(_ context.Context, c agents.PromptChange) (api.AgentPromptFixPullRequest, error) {
	f.change = c
	return api.AgentPromptFixPullRequest{Number: 12, URL: "https://github.com/acme/shop/pull/12"}, f.err
}

func fixHandler(store *promptFixStore, prompts agents.PromptRepository) *agents.Handler {
	h := newHandler(&store.fakeStore)
	h.Store, h.Prompts = store, prompts
	h.Account = func(_ context.Context, id string) (state.Account, error) {
		return state.Account{ID: id, Plan: api.PlanPro}, nil
	}
	return h
}

func ended(state, code string) agentstore.Run {
	now, exit := time.Now(), 1
	run := agentstore.Run{State: state, OutcomeCode: code, FinishedAt: &now}
	if state == agentstore.StateFailed {
		run.ExitCode = &exit
	}
	return run
}

func newFixStore() *promptFixStore {
	good, bad := ended(agentstore.StateSucceeded, ""), ended(agentstore.StateFailed, "")
	return &promptFixStore{spend: 1000, ends: map[int]agentstore.Run{1: good, 2: good, 3: bad, 4: good},
		results: map[string]string{"s1": `{"a":1}`, "replay-s1": `{"a":1}`, "s2": `{"a":1}`, "replay-s2": `{"a":2}`},
		fix: agentstore.PromptFix{ID: "f1", AccountID: "acct", Agent: "triage", AppID: "app-1", GroupID: "g1", BaseVersion: 2, Prompt: "New {{x}}\n",
			State: api.AgentPromptFixTesting, Untrusted: true, BudgetMillicents: 200_000, CreatedAt: time.Now(), Replays: []agentstore.PromptFixReplay{
				{Position: 1, Attempt: 1, PastRunID: "f1", PastState: agentstore.StateFailed}, {Position: 2, Attempt: 1, PastRunID: "s1", PastState: agentstore.StateSucceeded},
				{Position: 3, Attempt: 1, PastRunID: "f2", PastState: agentstore.StateFailed}, {Position: 4, Attempt: 1, PastRunID: "s2", PastState: agentstore.StateSucceeded}}}}
}

// runFix works on the fix until it ended or n steps passed.
func runFix(h *agents.Handler, store *promptFixStore, n int) {
	for range n {
		if store.fix.FinishedAt != nil {
			return
		}
		h.RunPromptFixesOnce(context.Background(), store)
	}
}

func verdicts(f agentstore.PromptFix) string {
	var out []string
	for _, r := range f.Replays {
		out = append(out, r.Verdict)
	}
	return strings.Join(out, ",")
}

func TestPromptFixOpensADraftPullRequest(t *testing.T) {
	store, prompts := newFixStore(), &fakePrompts{}
	runFix(fixHandler(store, prompts), store, 20)
	if store.fix.State != api.AgentPromptFixReady || store.fix.PullRequestNumber != 12 || verdicts(store.fix) != "fixed,same,still_fails,changed" {
		t.Fatalf("%s %q %s", store.fix.State, store.fix.Detail, verdicts(store.fix))
	}
	if len(store.started) != 4 || store.started[0].Trigger != api.AgentRunTriggerTest || !store.started[0].InputUntrusted || store.started[0].AIBudgetMillicents != 0 {
		t.Errorf("replays %+v", store.started)
	}
	c := prompts.change
	if c.Base != "Old {{x}}\n" || c.Prompt != "New {{x}}\n" || c.AppID != "app-1" || !strings.HasSuffix(c.Branch, "f1") {
		t.Errorf("change %+v", c)
	}
	for _, want := range []string{"| 2 failed | 1 succeeded, 1 still fail |", "| 2 succeeded | 1 with the same result, 1 with another result, 0 now fail |", "$0.04", "Read the change with care", "failure explanation list triage g1"} {
		if !strings.Contains(c.Body, want) {
			t.Errorf("the body lacks %q:\n%s", want, c.Body)
		}
	}
}

func TestPromptFixEnds(t *testing.T) {
	bad := ended(agentstore.StateFailed, "")
	for _, tc := range []struct {
		name     string
		change   func(*promptFixStore)
		prompts  *fakePrompts
		state    string
		detail   string
		verdicts string
	}{
		{"fixes nothing", func(f *promptFixStore) { f.ends[1] = bad }, nil, api.AgentPromptFixRejected, "none of the failed runs", "still_fails,same,still_fails,changed"},
		{"breaks as many", func(f *promptFixStore) { f.ends[2] = bad }, nil, api.AgentPromptFixRejected, "1 successful ones failed", "fixed,worse,still_fails,changed"},
		{"an agent made through the API", func(f *promptFixStore) { f.fix.AppID = "" }, nil, api.AgentPromptFixReady, "", "fixed,same,still_fails,changed"},
		{"the budget ends early", func(f *promptFixStore) { f.spend = 150_000 }, &fakePrompts{}, api.AgentPromptFixReady, "", "fixed,same,,"},
		{"a capped replay says nothing", func(f *promptFixStore) {
			f.spend = 199_999
			f.ends[2] = ended(agentstore.StateFailed, api.AgentOutcomeBudgetExhausted)
		}, &fakePrompts{}, api.AgentPromptFixReady, "", "fixed,not_judged,,"},
		{"a cancelled replay", func(f *promptFixStore) { f.ends[1] = ended(agentstore.StateCancelled, "cancelled") }, nil, api.AgentPromptFixRejected, "none", "not_judged,same,still_fails,changed"},
		{"no failed run could be judged", func(f *promptFixStore) {
			f.ends[1], f.ends[3] = ended(agentstore.StateCancelled, "cancelled"), ended(agentstore.StateFailed, "infra")
		}, nil, api.AgentPromptFixFailed, "was not tested", "not_judged,same,not_judged,changed"},
		{"no run may start", func(f *promptFixStore) { f.startErr = &agentstore.SpendCapError{CapCents: 100, ObservedCents: 100} }, nil, api.AgentPromptFixFailed, "Raise the cap", "not_judged,not_judged,not_judged,not_judged"},
		{"GitHub refuses", nil, &fakePrompts{err: &agents.PromptRefused{Detail: "no repository"}}, api.AgentPromptFixFailed, "no repository", "fixed,same,still_fails,changed"},
		{"the version is gone", func(f *promptFixStore) { f.versionErr = agentstore.ErrNotFound }, nil, api.AgentPromptFixFailed, "no longer exists", ",,,"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newFixStore()
			if tc.change != nil {
				tc.change(store)
			}
			h := fixHandler(store, nil)
			if tc.prompts != nil {
				h.Prompts = tc.prompts
			}
			runFix(h, store, 20)
			if store.fix.State != tc.state || !strings.Contains(store.fix.Detail, tc.detail) || verdicts(store.fix) != tc.verdicts {
				t.Fatalf("%s %q %s", store.fix.State, store.fix.Detail, verdicts(store.fix))
			}
		})
	}
}

// What may pass is tried again: a full queue, GitHub out of reach, a store
// that fails. A fix that takes too long stops its replay.
func TestPromptFixWaits(t *testing.T) {
	store := newFixStore()
	store.startErr = &agentstore.LimitError{Limit: "AgentRunsQueuedMax", Max: 1, Observed: 1}
	h := fixHandler(store, &fakePrompts{err: errors.New("GitHub is down")})
	runFix(h, store, 2)
	if verdicts(store.fix) != ",,," || store.fix.FinishedAt != nil || len(store.waited) != 2 {
		t.Fatalf("%s %v", verdicts(store.fix), store.waited)
	}
	store.startErr, store.versionErr = nil, errors.New("down")
	runFix(h, store, 1)
	if store.fix.FinishedAt != nil {
		t.Fatalf("a passing store error ended it: %s", store.fix.Detail)
	}
	store.versionErr = nil
	runFix(h, store, 12)
	if store.fix.State != api.AgentPromptFixOpening {
		t.Fatalf("%s %s", store.fix.State, store.fix.Detail)
	}
	// The tests used up their own time; the pull request has its own.
	store.fix.CreatedAt = time.Now().Add(-(api.AgentPromptFixMaxSec + 60) * time.Second)
	runFix(h, store, 1)
	if store.fix.FinishedAt != nil {
		t.Fatalf("one failed attempt ended a tested fix: %s", store.fix.Detail)
	}
	opening := time.Now().Add(-(api.AgentPromptFixOpenMaxSec + 60) * time.Second)
	store.fix.OpeningAt = &opening
	runFix(h, store, 1)
	if store.fix.State != api.AgentPromptFixFailed || !strings.Contains(store.fix.Detail, "could not be reached") {
		t.Fatalf("%s %s", store.fix.State, store.fix.Detail)
	}

	slow := newFixStore()
	slow.ends[1] = agentstore.Run{State: agentstore.StateRunning}
	h = fixHandler(slow, nil)
	runFix(h, slow, 2)
	if slow.cancelled != 0 {
		t.Fatal("cancelled in time")
	}
	slow.fix.CreatedAt = store.fix.CreatedAt
	runFix(h, slow, 1)
	if slow.cancelled != 1 || slow.fix.FinishedAt != nil {
		t.Fatalf("cancelled %d", slow.cancelled)
	}
}

func fixAnswer(prompt string) json.RawMessage {
	raw, _ := json.Marshal(api.AgentFailureAnswer{Summary: "s", Cause: "c", Confidence: "high", SuggestedPrompt: prompt,
		Evidence: []api.AgentFailureEvidence{{Reference: "r1 event 1", Detail: "d"}}, NextSteps: []string{}, Unknowns: []string{}})
	return raw
}

func TestCreatePromptFix(t *testing.T) {
	for _, tc := range []struct {
		name, body, suggested, state string
		err                          error
		status                       int
		want                         string
	}{
		{name: "tested", suggested: "Triage {{event.title}} briefly", status: http.StatusAccepted},
		{name: "own budget", body: `{"budget_millicents":5000}`, suggested: "Triage {{event.title}} briefly", status: http.StatusAccepted},
		{name: "budget too high", body: `{"budget_millicents":2000001}`, suggested: "x", status: http.StatusBadRequest, want: "budget_millicents"},
		{name: "not an ID", body: `{"explanation_id":"x"}`, suggested: "x", status: http.StatusBadRequest, want: "explanation_id"},
		{name: "another explanation", body: `{"explanation_id":"11111111-1111-4111-8111-111111111111"}`, suggested: "Triage {{event.title}} briefly", status: http.StatusConflict, want: "explain the failure first"},
		{name: "no suggestion", status: http.StatusConflict, want: "explain the failure first"},
		{name: "still explaining", suggested: "Triage {{event.title}} briefly", state: agentstore.StateRunning, status: http.StatusConflict, want: "explain the failure first"},
		{name: "drops a value", suggested: "Triage it", status: http.StatusConflict, want: "same {{...}} values"},
		{name: "changes nothing", suggested: "Triage {{event.title}}  ", status: http.StatusConflict, want: "already has"},
		{name: "nothing to replay", suggested: "Triage {{event.title}} briefly", err: agentstore.ErrNoReplayableRuns, status: http.StatusConflict, want: "can be replayed"},
		{name: "over the day's limit", suggested: "Triage {{event.title}} briefly", err: &agentstore.LimitError{Limit: "AgentPromptFixesPerDay", Max: 10, Observed: 10}, status: http.StatusTooManyRequests, want: "10"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &promptFixStore{failureStore: *newFailureStore()}
			store.failures.Groups[0].RunIDs = []string{"r1"}
			store.answer = agentstore.FailureExplanation{RunID: runID, GroupID: "g1", State: agentstore.StateSucceeded, Version: 2,
				PromptTemplate: "Triage {{event.title}}\n", Result: fixAnswer(tc.suggested), Untrusted: true}
			if tc.state != "" {
				store.answer.State = tc.state
			}
			h := fixHandler(store, nil)
			// The store's own error comes only from the write.
			create := &createErrStore{promptFixStore: store, createErr: tc.err}
			h.Store = create
			w := serve(h.CreatePromptFix, api.PlanPro, http.MethodPost, "/", tc.body, map[string]string{"agent": "triage", "group": "g1"})
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.want) {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if tc.status != http.StatusAccepted {
				return
			}
			in := store.created
			budget := api.AgentPromptFixBudgetDefaultMillicents
			if tc.body != "" {
				budget = 5000
			}
			if in.Prompt != "Triage {{event.title}} briefly\n" || in.BaseVersion != 2 || in.BudgetMillicents != budget || !in.Untrusted || len(in.FailedRuns) != 1 || in.PerDay != 10 {
				t.Fatalf("%+v", in)
			}
		})
	}
}

// A fix that could not be applied is not tested: the agent has a newer
// version, unless a pull request would still find the same prompt.
func TestCreatePromptFixOutdated(t *testing.T) {
	const prompt = "Triage {{event.title}}\n"
	for _, tc := range []struct {
		name, app, latest string
		status            int
	}{{"made through the API", "", prompt, http.StatusConflict}, {"managed, same prompt", "app-1", prompt, http.StatusAccepted},
		{"managed, new prompt", "app-1", "Other {{event.title}}\n", http.StatusConflict}} {
		t.Run(tc.name, func(t *testing.T) {
			store := &promptFixStore{failureStore: *newFailureStore(), agent: agentstore.Agent{ID: "agent-1", LatestVersion: 3, AppID: tc.app},
				latest: agentstore.Version{Version: 3, VersionSpec: agentstore.VersionSpec{PromptTemplate: tc.latest}}}
			store.answer = agentstore.FailureExplanation{RunID: runID, GroupID: "g1", State: agentstore.StateSucceeded, Version: 2,
				PromptTemplate: prompt, Result: fixAnswer("Triage {{event.title}} briefly")}
			w := serve(fixHandler(store, nil).CreatePromptFix, api.PlanPro, http.MethodPost, "/", "", map[string]string{"agent": "triage", "group": "g1"})
			if w.Code != tc.status || tc.status == http.StatusConflict && (!strings.Contains(w.Body.String(), "newer version") || store.created.Prompt != "") {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
		})
	}
}

type createErrStore struct {
	*promptFixStore
	createErr error
}

func (f *createErrStore) CreatePromptFix(ctx context.Context, in agentstore.NewPromptFix) (agentstore.PromptFix, bool, error) {
	if f.createErr != nil {
		return agentstore.PromptFix{}, false, f.createErr
	}
	return f.promptFixStore.CreatePromptFix(ctx, in)
}

func TestApplyPromptFixRefusals(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{{nil, http.StatusOK}, {agentstore.ErrFixNotReady, http.StatusConflict}, {agentstore.ErrFixOutdated, http.StatusConflict}, {agentstore.ErrNotFound, http.StatusNotFound}} {
		store := newFixStore()
		store.applyErr = tc.err
		if w := serve(fixHandler(store, nil).ApplyPromptFix, api.PlanPro, http.MethodPost, "/", "", map[string]string{"agent": "triage", "id": "f1"}); w.Code != tc.status {
			t.Errorf("%v: %d %s", tc.err, w.Code, w.Body)
		}
	}
}

func repository(t *testing.T, files ...[2]string) *bytes.Reader {
	t.Helper()
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		if err := tw.WriteHeader(&tar.Header{Name: "acme-shop-1234/" + f[0], Mode: 0o644, Size: int64(len(f[1])), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(f[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(out.Bytes())
}

func TestFindPromptFile(t *testing.T) {
	manifest := func(agent, prompt string) string {
		return "agents:\n  - name: " + agent + "\n    harness: { preset: codex }\n    prompt: " + prompt + "\n"
	}
	for _, tc := range []struct {
		name  string
		files [][2]string
		path  string
		want  string
	}{
		{"before its manifest", [][2]string{{"agents/triage.md", "Old"}, {"gregale.yaml", manifest("triage", "agents/triage.md")}}, "agents/triage.md", ""},
		{"in a folder", [][2]string{{"svc/gregale.yml", manifest("triage", "t.md")}, {"svc/t.md", "Old"}, {"t.md", "Old"}}, "svc/t.md", ""},
		{"another folder has another prompt", [][2]string{{"a/gregale.yaml", manifest("triage", "t.md")}, {"a/t.md", "Old"}, {"b/gregale.yaml", manifest("triage", "t.md")}, {"b/t.md", "New"}}, "a/t.md", ""},
		{"changed since", [][2]string{{"gregale.yaml", manifest("triage", "t.md")}, {"t.md", "Odd"}}, "", "has changed"},
		{"not declared", [][2]string{{"gregale.yaml", manifest("other", "t.md")}, {"t.md", "Old"}, {"x/gregale.yaml", "a: [b"}}, "", "declares an agent"},
		{"twice", [][2]string{{"a/gregale.yaml", manifest("triage", "t.md")}, {"a/t.md", "Old"}, {"b/gregale.yaml", manifest("triage", "t.md")}, {"b/t.md", "Old"}}, "", "more than one"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := agents.FindPromptFile(repository(t, tc.files...), "triage", "Old")
			var refused *agents.PromptRefused
			if tc.want == "" && (err != nil || got.Path != tc.path) || tc.want != "" && (!errors.As(err, &refused) || !strings.Contains(refused.Detail, tc.want)) {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
}
