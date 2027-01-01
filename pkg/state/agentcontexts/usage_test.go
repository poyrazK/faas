package agentcontexts_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// adr: 20261218233807
func TestUsageCountsEachFileOverTheVersionsRuns(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	push := func(name string, files map[string]string) {
		t.Helper()
		if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, name, files), "", true); err != nil {
			t.Fatal(err)
		}
	}
	resolve := func(name string, version int) api.AgentContextResolution {
		t.Helper()
		res, err := s.Resolve(ctx, acct, name, version)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	big := strings.Repeat("Use the Dialog component. ", 600)
	push("base", map[string]string{"instructions/style.md": "Short sentences.\n", "knowledge/go.md": "go\n"})
	push("frontend", map[string]string{"context.yaml": "requires: [base@live]\n", "instructions/ui.md": big,
		"knowledge/nav.md": "drawer\n", "knowledge/old.md": "old\n"})
	since := time.Now().Add(-time.Hour)

	empty, err := s.Usage(ctx, acct, "frontend", 0, since)
	if err != nil || empty.Version != 1 || empty.Runs != 0 || len(empty.Files) != 5 || empty.SuccessRate != nil {
		t.Fatalf("usage without runs = %+v, %v", empty, err)
	}

	first := resolve("frontend", 1)
	push("base", map[string]string{"instructions/style.md": "Long sentences.\n", "knowledge/go.md": "go\n"})
	second := resolve("frontend", 1)
	alone := resolve("base", 2)
	record := func(run string, res api.AgentContextResolution, kind, pkg string, version int, path string) {
		t.Helper()
		if err := s.RecordRead(ctx, acct, run, agentcontexts.ReadEvent{Kind: kind, Resolution: res, Package: pkg, Version: version, Path: path}); err != nil {
			t.Fatal(err)
		}
	}
	// 20 runs with the first base, 4 with the second. Each gets two injected
	// calls; the first 18 read nav.md, twice. The first 10 succeed, the next 10 fail.
	for i := range 24 {
		run, res := fmt.Sprintf("run-%d", i), first
		if i >= 20 {
			res = second
		}
		for range 2 {
			record(run, res, api.AgentContextEventInject, "frontend", 1, "")
			if i < 18 {
				record(run, res, api.AgentContextEventRead, "frontend", 1, "knowledge/nav.md")
			}
		}
		if err := s.RecordTurn(ctx, turn(run, `{"messages":[{"role":"user","content":"hi"}]}`, 40, 0)); err != nil {
			t.Fatal(err)
		}
		if i < 20 {
			result := "success"
			if i >= 10 {
				result = "failure"
			}
			if _, err := s.SetOutcome(ctx, acct, run, api.AgentContextOutcomeRequest{Result: result}); err != nil {
				t.Fatal(err)
			}
		}
	}
	// base@2 got injected into a run that pinned base@1, and another package's
	// own run and a run before the window do not count.
	record("run-0", alone, api.AgentContextEventInject, "base", 2, "")
	record("base-run", alone, api.AgentContextEventInject, "base", 2, "")
	record("old-run", first, api.AgentContextEventRead, "frontend", 1, "knowledge/old.md")
	if _, err := pool.Exec(ctx, `UPDATE agent_context_runs SET created_at = now() - interval '2 hours' WHERE run_key = 'old-run'`); err != nil {
		t.Fatal(err)
	}
	for _, run := range []string{"run-1", "run-2", "old-run"} { // old-run is not counted.
		if _, err := s.RecordNeed(ctx, acct, run, "", api.AgentContextNeedRequest{Topic: "Refund policy", Question: "How long can a customer ask?"}); err != nil {
			t.Fatal(err)
		}
	}

	u, err := s.Usage(ctx, acct, "frontend", 0, since)
	if err != nil {
		t.Fatal(err)
	}
	if u.Runs != 24 || u.RunsWithOutcome != 20 || u.Successes != 10 || *u.SuccessRate != 0.5 || u.Tokens != 24*50 || u.CostMillicents != 24*7 || u.RunsTruncated {
		t.Fatalf("totals = %+v", u)
	}
	if len(u.Unanswered) != 1 || u.Unanswered[0] != (api.AgentContextUsageNeed{Topic: "Refund policy", Count: 2, Runs: 2}) {
		t.Fatalf("unanswered = %+v", u.Unanswered)
	}
	rate := func(r *float64) string {
		if r == nil {
			return "-"
		}
		return fmt.Sprintf("%.2f", *r)
	}
	got := map[string]string{}
	for _, f := range u.Files {
		got[fmt.Sprintf("%s@%d/%s", f.Package, f.Version, f.Path)] = fmt.Sprintf("runs %d injected %d/%d read %d with %s without %s %s", f.Runs, f.RunsInjected,
			f.CallsInjected, f.RunsRead, rate(f.SuccessRateUsed), rate(f.SuccessRateUnused), f.Finding)
		if f.TokensSent != int64(f.Tokens)*f.CallsInjected || (f.LastUsedAt == nil) != (f.RunsInjected+f.RunsRead == 0) {
			t.Errorf("%s = %+v", f.Path, f)
		}
	}
	for file, want := range map[string]string{
		"frontend@1/instructions/ui.md": "runs 24 injected 24/48 read 0 with 0.50 without - large",
		"frontend@1/knowledge/nav.md":   "runs 24 injected 0/0 read 18 with 0.56 without 0.00 ",
		"frontend@1/knowledge/old.md":   "runs 24 injected 0/0 read 0 with - without 0.50 unused",
		"base@1/instructions/style.md":  "runs 20 injected 20/40 read 0 with 0.50 without - ",
		"base@1/knowledge/go.md":        "runs 20 injected 0/0 read 0 with - without 0.50 unused",
		"base@2/instructions/style.md":  "runs 4 injected 4/8 read 0 with - without - ",
		"base@2/knowledge/go.md":        "runs 4 injected 0/0 read 0 with - without - ",
	} {
		if got[file] != want {
			t.Errorf("%s = %q, want %q", file, got[file], want)
		}
		delete(got, file)
	}
	for file, v := range got {
		if !strings.HasSuffix(file, "context.yaml") {
			t.Errorf("unexpected file %s = %s", file, v)
		}
	}
	if u.Files[0].Path != "instructions/ui.md" {
		t.Errorf("the largest sender is not first: %+v", u.Files[0])
	}

	// Two more readers pass 80 % of the runs.
	record("run-18", first, api.AgentContextEventRead, "frontend", 1, "knowledge/nav.md")
	record("run-19", first, api.AgentContextEventRead, "frontend", 1, "knowledge/nav.md")
	if u, err = s.Usage(ctx, acct, "frontend", 1, since); err != nil {
		t.Fatal(err)
	}
	for _, f := range u.Files {
		if f.Path == "knowledge/nav.md" && f.Finding != api.AgentContextUsagePin {
			t.Errorf("nav.md = %+v", f)
		}
	}
	for name, version := range map[string]int{"ghost": 0, "frontend": 9} {
		if _, err := s.Usage(ctx, acct, name, version, since); !errors.Is(err, agentcontexts.ErrNotFound) {
			t.Errorf("%s@%d err = %v", name, version, err)
		}
	}
	usageCountsRules(t, s)
	if _, err := s.Usage(ctx, other, "frontend", 0, since); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Errorf("another account err = %v", err)
	}
}

// A rule counts in the runs that got it, from the call it joined.
func usageCountsRules(t *testing.T, s *agentcontexts.Store) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "ruled", map[string]string{"instructions/a.md": "Be brief.\n",
		"rules/sql.md": "---\npaths: ['*.sql']\n---\nUpper case.\n", "rules/never.md": "---\nwords: [mango]\n---\nNo.\n"}), "", true); err != nil {
		t.Fatal(err)
	}
	res, err := s.Resolve(ctx, acct, "ruled", 1)
	if err != nil {
		t.Fatal(err)
	}
	rule := []agentcontext.PinnedFile{{Package: "ruled", Version: 1, Path: "rules/sql.md"}}
	// Run a gets the rule on its second of four calls, run b never.
	for run, calls := range map[string][][]agentcontext.PinnedFile{"rule-a": {nil, rule, rule, rule}, "rule-b": {nil, nil}} {
		for _, rules := range calls {
			if err := s.RecordRead(ctx, acct, run, agentcontexts.ReadEvent{Kind: api.AgentContextEventInject, Resolution: res,
				Package: "ruled", Version: 1, Rules: rules}); err != nil {
				t.Fatal(err)
			}
		}
		result := map[bool]string{true: api.AgentContextOutcomeSuccess, false: api.AgentContextOutcomeFailure}[run == "rule-a"]
		if _, err := s.SetOutcome(ctx, acct, run, api.AgentContextOutcomeRequest{Result: result}); err != nil {
			t.Fatal(err)
		}
	}
	u, err := s.Usage(ctx, acct, "ruled", 1, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][2]int64{"instructions/a.md": {2, 6}, "rules/sql.md": {1, 3}, "rules/never.md": {0, 0}}
	for _, f := range u.Files {
		w, ok := want[f.Path]
		if !ok {
			continue
		}
		delete(want, f.Path)
		if f.Runs != 2 || f.RunsInjected != w[0] || f.CallsInjected != w[1] || f.TokensSent != w[1]*int64(f.Tokens) {
			t.Errorf("%s = %+v, want injected %v", f.Path, f, w)
		}
		if f.Path == "rules/sql.md" && (f.SuccessRateUsed == nil || *f.SuccessRateUsed != 1 || f.SuccessRateUnused == nil || *f.SuccessRateUnused != 0) {
			t.Errorf("success with and without the rule = %+v", f)
		}
	}
	if len(want) != 0 {
		t.Errorf("not reported: %v", want)
	}
	// A rule that most runs read is not to be pinned: every call would get it.
	for i := range api.AgentContextUsageFindingRunsMin {
		if err := s.RecordRead(ctx, acct, fmt.Sprintf("reader-%d", i), agentcontexts.ReadEvent{Kind: api.AgentContextEventRead, Resolution: res,
			Package: "ruled", Version: 1, Path: "rules/never.md"}); err != nil {
			t.Fatal(err)
		}
	}
	if u, err = s.Usage(ctx, acct, "ruled", 1, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, f := range u.Files {
		if f.Path == "rules/never.md" && (f.RunsRead != api.AgentContextUsageFindingRunsMin || f.Finding != "") {
			t.Errorf("a rule that is read = %+v", f)
		}
	}
	usageCountsARunOnce(t, s)
}

// A run that read a file and also got it with two resolutions is one run.
func usageCountsARunOnce(t *testing.T, s *agentcontexts.Store) {
	t.Helper()
	ctx := context.Background()
	push := func(name, manifest, body string) api.AgentContextResolution {
		t.Helper()
		if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, name, map[string]string{"context.yaml": manifest, "instructions/" + name + ".md": body}), "", true); err != nil {
			t.Fatal(err)
		}
		res, err := s.Resolve(ctx, acct, name, 0)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	push("low", "description: a\n", "One.\n")
	first := push("top", "requires: [low@live]\n", "Top.\n")
	push("low", "description: a\n", "Two.\n")
	second, err := s.Resolve(ctx, acct, "top", 1)
	if err != nil || second.ID == first.ID {
		t.Fatalf("second resolution = %+v, %v", second, err)
	}
	for _, e := range []agentcontexts.ReadEvent{{Kind: api.AgentContextEventInject, Resolution: first}, {Kind: api.AgentContextEventInject, Resolution: second},
		{Kind: api.AgentContextEventRead, Resolution: first, Path: "instructions/top.md"}} {
		e.Package, e.Version = "top", 1
		if err := s.RecordRead(ctx, acct, "both", e); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SetOutcome(ctx, acct, "both", api.AgentContextOutcomeRequest{Result: api.AgentContextOutcomeSuccess}); err != nil {
		t.Fatal(err)
	}
	u, err := s.Usage(ctx, acct, "top", 1, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range u.Files {
		if f.Path == "instructions/top.md" && (f.Runs != 1 || f.RunsInjected != 1 || f.CallsInjected != 2 || f.RunsRead != 1 ||
			f.SuccessRateUsed == nil || *f.SuccessRateUsed != 1 || f.SuccessRateUnused != nil) {
			t.Errorf("top.md = %+v", f)
		}
	}
}
