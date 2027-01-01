package webagents_test

// adr: 20261223163000

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/webagents"
)

var (
	two    = []api.WebAgentTest{{Question: "a"}, {Question: "b", Expect: "c"}}
	passed = webagents.Result{State: api.WebAgentTestPassed, Answer: "yes"}
)

// begin starts a run of two tests with changed settings and takes it.
func begin(t *testing.T, s *webagents.Store, publish bool) webagents.Run {
	t.Helper()
	run, err := s.StartRun(t.Context(), webagents.NewRun{AccountID: account, AppID: app, URL: "https://a", Change: to(`{"name":"tested"}`), Publish: publish}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if run, err = s.ClaimRun(t.Context(), app, run.ID); err != nil || run.State != api.WebAgentTestRunning || len(run.Tests) != 2 || run.URL != "https://a" {
		t.Fatalf("claimed = %+v, %v", run, err)
	}
	return run
}

func withTests(t *testing.T) *webagents.Store {
	t.Helper()
	s := open(t)
	if _, err := s.Tests(t.Context(), app); !errors.Is(err, webagents.ErrNotFound) {
		t.Fatalf("an app without settings: %v", err)
	}
	if err := s.Change(t.Context(), app, to(`{"name":"now"}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTests(t.Context(), app, two); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Tests(t.Context(), app); err != nil || len(got) != 2 || got[1] != two[1] {
		t.Fatalf("tests = %+v, %v", got, err)
	}
	return s
}

func report(t *testing.T, s *webagents.Store, run webagents.Run, results ...webagents.Result) webagents.Run {
	t.Helper()
	for i, result := range results {
		var err error
		if run, err = s.Report(t.Context(), app, run.ID, i, result); err != nil {
			t.Fatal(err)
		}
	}
	return run
}

func TestTestedSettingsArePublishedOnlyWhenAllPass(t *testing.T) {
	failed, broken := webagents.Result{State: api.WebAgentTestFailed}, webagents.Result{State: api.WebAgentTestError}
	for name, tc := range map[string]struct {
		publish   bool
		meanwhile string
		results   []webagents.Result
		state     string
		published bool
	}{
		"passed":            {true, "", []webagents.Result{passed, passed}, api.WebAgentTestPassed, true},
		"not asked for":     {false, "", []webagents.Result{passed, passed}, api.WebAgentTestPassed, false},
		"one failed":        {true, "", []webagents.Result{failed, broken}, api.WebAgentTestFailed, false},
		"one broke":         {true, "", []webagents.Result{broken, passed}, api.WebAgentTestError, false},
		"changed meanwhile": {true, `{"name":"other"}`, []webagents.Result{passed, passed}, api.WebAgentTestPassed, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := withTests(t)
			run := begin(t, s, tc.publish)
			if tc.meanwhile != "" {
				if err := s.Change(t.Context(), app, to(tc.meanwhile)); err != nil {
					t.Fatal(err)
				}
			}
			before, _ := s.Get(t.Context(), app)
			run = report(t, s, run, tc.results...)
			agent, err := s.Get(t.Context(), app)
			if err != nil || run.State != tc.state || (run.PublishedRevision != 0) != tc.published || strings.Contains(string(agent.Settings), "tested") != tc.published {
				t.Fatalf("run = %+v, settings %s, %v", run, agent.Settings, err)
			}
			if tc.published && (run.PublishedRevision != agent.Revision || agent.Revision != before.Revision+1) {
				t.Errorf("published %d, agent at %d", run.PublishedRevision, agent.Revision)
			}
			if (tc.meanwhile != "") != strings.Contains(run.Detail, "changed meanwhile") {
				t.Errorf("detail = %q", run.Detail)
			}
			stored, err := s.Run(t.Context(), app, run.ID, time.Now())
			if err != nil || stored.State != run.State || stored.PublishedRevision != run.PublishedRevision || stored.Detail != run.Detail || stored.FinishedAt.IsZero() || stored.Results[0] != tc.results[0] {
				t.Errorf("stored = %+v, %v", stored, err)
			}
			if _, err := s.Report(t.Context(), app, run.ID, 0, passed); !errors.Is(err, webagents.ErrRunOver) {
				t.Errorf("a late result: %v", err)
			}
		})
	}
}

func TestOneRunAtATime(t *testing.T) {
	s, ctx := withTests(t), t.Context()
	start := func(now time.Time) (webagents.Run, error) {
		return s.StartRun(ctx, webagents.NewRun{AccountID: account, AppID: app, Change: func(now json.RawMessage) (json.RawMessage, error) { return now, nil }}, now)
	}
	var wg sync.WaitGroup
	errs := make([]error, 6)
	for i := range errs {
		wg.Go(func() { _, errs[i] = start(time.Now()) })
	}
	wg.Wait()
	started := 0
	for _, err := range errs {
		if err == nil {
			started++
		} else if !errors.Is(err, webagents.ErrRunActive) {
			t.Errorf("start: %v", err)
		}
	}
	runs, err := s.Runs(ctx, app, time.Now())
	if err != nil || started != 1 || len(runs) != 1 {
		t.Fatalf("%d started, %d kept, %v", started, len(runs), err)
	}
	if _, err := s.Run(ctx, otherApp, runs[0].ID, time.Now()); !errors.Is(err, webagents.ErrNotFound) {
		t.Errorf("another app reads it: %v", err)
	}
	if _, err := s.ClaimRun(ctx, otherApp, runs[0].ID); !errors.Is(err, webagents.ErrNotFound) {
		t.Errorf("another app takes it: %v", err)
	}
	if _, err := s.Run(ctx, app, "nonsense", time.Now()); !errors.Is(err, webagents.ErrNotFound) {
		t.Errorf("a made-up id: %v", err)
	}
	if _, err := s.ClaimRun(ctx, app, runs[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimRun(ctx, app, runs[0].ID); !errors.Is(err, webagents.ErrRunOver) {
		t.Errorf("taken twice: %v", err)
	}
	if err := s.EndRun(ctx, app, runs[0].ID, "x"); err != nil {
		t.Fatal(err)
	}
	if run, err := s.Run(ctx, app, runs[0].ID, time.Now()); err != nil || run.State != api.WebAgentTestRunning {
		t.Errorf("a taken run was ended: %+v %v", run, err)
	}
	// An agent that stopped does not block the next run.
	later := time.Now().Add(api.WebAgentTestRunTimeout + time.Minute)
	if run, err := s.Run(ctx, app, runs[0].ID, later); err != nil || run.State != api.WebAgentTestError || run.Detail == "" {
		t.Errorf("a stopped run = %+v, %v", run, err)
	}
	if _, err := start(later); err != nil {
		t.Errorf("after it: %v", err)
	}
}

func TestRunsAreCountedPerAccount(t *testing.T) {
	s, ctx := withTests(t), t.Context()
	for range api.WebAgentTestRunsPerHour {
		report(t, s, begin(t, s, false), passed, passed)
	}
	if err := s.SetTests(ctx, otherApp, two); err != nil {
		t.Fatal(err)
	}
	next := webagents.NewRun{AccountID: account, AppID: otherApp, Change: to(`{}`)}
	if _, err := s.StartRun(ctx, next, time.Now()); !errors.Is(err, webagents.ErrTooManyRuns) {
		t.Fatalf("the account's other app: %v", err)
	}
	if _, err := s.StartRun(ctx, next, time.Now().Add(2*time.Hour)); err != nil {
		t.Fatalf("later: %v", err)
	}
	if err := s.SetTests(ctx, otherApp, nil); err != nil {
		t.Fatal(err)
	}
}

// A long run that keeps reporting goes on, however long ago it began.
func TestAReportingRunIsNotStale(t *testing.T) {
	s, ctx := withTests(t), t.Context()
	run := begin(t, s, false)
	begun := time.Now()
	time.Sleep(50 * time.Millisecond)
	report(t, s, run, passed)
	// The timeout has passed since the run began, not since its last report.
	if got, err := s.Run(ctx, app, run.ID, begun.Add(api.WebAgentTestRunTimeout)); err != nil || got.State != api.WebAgentTestRunning {
		t.Errorf("a reporting run = %+v, %v", got, err)
	}
	if got, err := s.Run(ctx, app, run.ID, time.Now().Add(api.WebAgentTestRunTimeout+time.Second)); err != nil || got.State != api.WebAgentTestError {
		t.Errorf("a silent run = %+v, %v", got, err)
	}
}
