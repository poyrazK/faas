package agentd_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/state/agentsetups"
	"github.com/onebox-faas/faas/pkg/storage"
)

// fakeCommit answers for the lockfiles of every commit.
type fakeCommit struct {
	objects map[string]string
	trusted bool
	asked   int
}

func (f *fakeCommit) AgentSetupSource(_ context.Context, _ githubdgrpc.AgentTarget, paths []string) (map[string]string, bool, error) {
	f.asked++
	out := map[string]string{}
	for _, p := range paths {
		if id := f.objects[p]; id != "" {
			out[p] = id
		}
	}
	return out, f.trusted, nil
}

func TestRunWaitsForItsSetup(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	setups := agentsetups.New(pool)
	commits := &fakeCommit{objects: map[string]string{"package-lock.json": "lock-1", "go.sum": "sum-1"}}
	source, backend := checkouts(t, &fakeSource{archive: repoArchive(t)})
	fake := &fakeSchedd{}
	replica := newAgentd(t, store, fake).WithCheckouts(source).WithSetups(&agentd.Setups{Store: setups, Source: commits, BaseImage: "base@sha256:1",
		Open: func(context.Context) (storage.StorageBackend, error) { return backend, nil }})
	spec := agentstore.VersionSpec{Harness: agentstore.Harness{Image: "ghcr.io/acme/agent:1", Run: []string{"ok", "{prompt}"}},
		PromptTemplate: "{{prompt}}", RAMMB: 1024, TimeoutSec: 60, Setup: &api.AgentSetup{Run: "npm ci"}}
	if _, _, err := store.CreateAgent(ctx, account, "fixer", "", spec, 10); err != nil {
		t.Fatal(err)
	}
	admit := func() string {
		t.Helper()
		prompt := "fix it"
		run, _, err := store.AdmitRun(ctx, agentstore.Admission{AccountID: account, Agent: "fixer", Trigger: "api", Prompt: &prompt,
			Checkout: &agentstore.Checkout{Repository: "acme/app", Commit: commit, InstallationID: 42},
			Limits:   agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
		if err != nil {
			t.Fatal(err)
		}
		return run.ID
	}
	claimOnce := func(want bool) {
		t.Helper()
		if claimed, err := replica.ClaimOnce(ctx); err != nil || claimed != want {
			t.Fatalf("claimed %v, %v; want %v", claimed, err, want)
		}
	}
	// A run that went back to the queue rests before its next claim.
	rested := func() {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE agent_runs SET updated_at=now()-interval '1 hour' WHERE state='queued'`); err != nil {
			t.Fatal(err)
		}
	}
	state := func(id, wantState, wantCode string) agentstore.Run {
		t.Helper()
		run, err := store.Run(ctx, account, id)
		if err != nil || run.State != wantState || run.OutcomeCode != wantCode {
			t.Fatalf("run is %s %s (%s), %v; want %s %s", run.State, run.OutcomeCode, run.OutcomeMessage, err, wantState, wantCode)
		}
		return run
	}
	build := func() agentsetups.Claim {
		t.Helper()
		claim, ok, err := setups.ClaimBuild(ctx, "builder-a")
		if err != nil || !ok {
			t.Fatalf("ClaimBuild: %v, %v", ok, err)
		}
		return claim
	}

	// A commit outside the default branch waits for its own setup. A run that
	// needs none does not wait behind it.
	own := admit()
	claimOnce(true)
	state(own, agentstore.StateQueued, "")
	if view, err := setups.View(ctx, account, own); err != nil || view == nil || view.State != api.AgentRunSetupPreparing {
		t.Fatalf("view %+v, %v", view, err)
	}
	other := queueRun(t, store, "ok")
	claimOnce(true)
	state(other, agentstore.StateSucceeded, "")
	rested()
	claimOnce(false)
	claim := build()
	if claim.Spec.Command != "npm ci" || claim.Spec.BaseImage != "base@sha256:1" || claim.Spec.InputBytes == 0 || !slices.Equal(claim.Spec.Lockfiles, []string{"package-lock.json", "go.sum"}) {
		t.Fatalf("build %+v", claim)
	}
	if err := setups.FinishBuild(ctx, claim, "builder-a", agentsetups.Built{StorageKey: "agent-setups/" + account + "/own.ext4", Bytes: 4096, ChangedFiles: []string{"package.json"}}); err != nil {
		t.Fatal(err)
	}
	claimOnce(true)
	state(own, agentstore.StateSucceeded, "")
	if fake.start.GetSetupKey() != "agent-setups/"+account+"/own.ext4" || !fake.run.Setup || fake.run.Checkout == nil {
		t.Fatalf("started with setup %q, %+v", fake.start.GetSetupKey(), fake.run)
	}
	if untrusted, err := store.RunInputUntrusted(ctx, account, own); err != nil || !untrusted {
		t.Fatalf("input untrusted = %v, %v", untrusted, err)
	}
	events, err := store.RunEvents(ctx, account, own, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var told []string
	for _, e := range events.Items {
		if strings.HasPrefix(e.Type, "setup_") {
			told = append(told, e.Type)
		}
		if e.Type == api.AgentRunEventSetupFinished && !strings.Contains(string(e.Data), `"package.json"`) {
			t.Errorf("setup_finished %s", e.Data)
		}
	}
	if !slices.Equal(told, []string{api.AgentRunEventSetupStarted, api.AgentRunEventSetupFinished}) {
		t.Errorf("timeline %v", told)
	}

	// A run on the default branch does not take that one. A later run outside
	// it takes the default branch's.
	commits.trusted = true
	main := admit()
	claimOnce(true)
	state(main, agentstore.StateQueued, "")
	claim = build()
	if err := setups.FinishBuild(ctx, claim, "builder-a", agentsetups.Built{StorageKey: "agent-setups/" + account + "/main.ext4", Bytes: 4096}); err != nil {
		t.Fatal(err)
	}
	rested()
	claimOnce(true)
	commits.trusted = false
	later := admit()
	claimOnce(true)
	state(later, agentstore.StateSucceeded, "")
	if fake.start.GetSetupKey() != "agent-setups/"+account+"/main.ext4" {
		t.Fatalf("the later run has %q", fake.start.GetSetupKey())
	}
	if untrusted, err := store.RunInputUntrusted(ctx, account, later); err != nil || untrusted {
		t.Fatalf("input untrusted = %v, %v", untrusted, err)
	}

	// A new lockfile builds again. Its failure ends the runs that wait, and
	// those that come soon after.
	commits.objects = map[string]string{"package-lock.json": "lock-2"}
	first, second := admit(), admit()
	claimOnce(true)
	claimOnce(true)
	rested()
	claimOnce(false)
	one := 1
	if err := setups.FailBuild(ctx, build(), "builder-a", agentsetups.Failure{Code: agentsetups.CodeCommand, ExitCode: &one, LogTail: "npm error E404\n"}); err != nil {
		t.Fatal(err)
	}
	claimOnce(true)
	claimOnce(true)
	third := admit()
	claimOnce(true)
	for _, id := range []string{first, second, third} {
		if run := state(id, agentstore.StateFailed, "setup_failed"); !strings.Contains(run.OutcomeMessage, "exit code 1") {
			t.Errorf("message %q", run.OutcomeMessage)
		}
		if view, err := setups.View(ctx, account, id); err != nil || view.State != api.AgentRunSetupFailed || view.LogTail != "npm error E404\n" {
			t.Errorf("view %+v, %v", view, err)
		}
	}

	commits.objects = nil
	none := admit()
	claimOnce(true)
	state(none, agentstore.StateFailed, "setup_lockfile_missing")
}
