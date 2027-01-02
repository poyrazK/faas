// adr: 20261224190100
package agentd_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const verdictSchema = `{"type":"object","required":["verdict"],"properties":{"verdict":{"enum":["ok"]}}}`

// fakeResults records what githubd is asked to write.
type fakeResults struct {
	mu      sync.Mutex
	targets []githubdgrpc.AgentTarget
	review  api.AgentReview
	name    string
	check   api.AgentCheck
	pr      githubdgrpc.AgentPullRequest
	err     error
}

func (f *fakeResults) wrote(t githubdgrpc.AgentTarget) (githubdgrpc.AgentResult, error) {
	f.targets = append(f.targets, t)
	return githubdgrpc.AgentResult{ID: 5, URL: "https://github.com/acme/app/pull/8"}, f.err
}

func (f *fakeResults) CreateAgentReview(_ context.Context, t githubdgrpc.AgentTarget, r api.AgentReview) (githubdgrpc.AgentResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.review = r
	return f.wrote(t)
}

func (f *fakeResults) WriteAgentCheck(_ context.Context, t githubdgrpc.AgentTarget, name string, c api.AgentCheck) (githubdgrpc.AgentResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.name, f.check = name, c
	return f.wrote(t)
}

func (f *fakeResults) OpenAgentPullRequest(_ context.Context, t githubdgrpc.AgentTarget, pr githubdgrpc.AgentPullRequest) (githubdgrpc.AgentResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pr = pr
	return f.wrote(t)
}

// drive creates an agent, runs it once and returns the finished harness turn.
func drive(t *testing.T, store *agentstore.Store, a *agentd.Agentd, v agentstore.VersionSpec, in agentstore.Admission) string {
	t.Helper()
	ctx := context.Background()
	v.PromptTemplate, v.RAMMB, v.TimeoutSec = "Go", 1024, 60
	if _, _, err := store.CreateAgent(ctx, account, "fixer", "", v, 10); err != nil {
		t.Fatal(err)
	}
	in.AccountID, in.Agent, in.Trigger = account, "fixer", "api"
	in.Limits = agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}
	run, _, err := store.AdmitRun(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := a.ClaimOnce(ctx); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	return run.ID
}

// A preset gets its schema, the instruction and, with the switch, a command
// that repairs its result in the same conversation.
func TestSchemaReachesPresets(t *testing.T) {
	for _, on := range []bool{false, true} {
		for _, preset := range agentpresets.All() {
			_, store := openStore(t)
			fake := &fakeSchedd{result: json.RawMessage(`{"verdict":"ok"}`)}
			a := newAgentdWith(t, store, fake, func(c *agentd.Config) { c.RunResults = on })
			id := drive(t, store, a, agentstore.VersionSpec{Harness: agentstore.Harness{Preset: preset.Name}, ResultSchema: json.RawMessage(verdictSchema)}, agentstore.Admission{})
			if run := runState(t, store, id); run.State != agentstore.StateSucceeded {
				t.Fatalf("%s: run %+v", preset.Name, run)
			}
			i := slices.IndexFunc(fake.run.Files, func(f agentrunproto.File) bool { return f.Path == api.AgentResultSchemaFile })
			if i < 0 || !strings.Contains(string(fake.run.Files[i].Content), "verdict") || !strings.Contains(strings.Join(fake.run.Command, " "), "/input/"+api.AgentResultSchemaFile) {
				t.Errorf("%s: files %+v command %q", preset.Name, fake.run.Files, fake.run.Command)
			}
			if (fake.run.Repair != nil) != on || fake.run.Changes != nil {
				t.Errorf("%s with the switch %v: repair %+v changes %+v", preset.Name, on, fake.run.Repair, fake.run.Changes)
			}
			if on && (!slices.Contains(fake.run.Repair.Command, agentrunproto.RepairPlaceholder) || fake.run.Repair.TimeoutSec != 60) {
				t.Errorf("%s: repair %+v", preset.Name, fake.run.Repair)
			}
		}
	}
}

// agentd refuses the result whether or not the guest checked it, and never
// asks for a repair turn of a seller's own command.
func TestResultMustMatchItsSchema(t *testing.T) {
	for result, says := range map[string]string{`{"verdict":"bad"}`: "verdict", `{}`: "verdict"} {
		_, store := openStore(t)
		fake := &fakeSchedd{result: json.RawMessage(result)}
		a := newAgentdWith(t, store, fake, func(c *agentd.Config) { c.RunResults = true })
		id := drive(t, store, a, agentstore.VersionSpec{Harness: agentstore.Harness{Image: "ghcr.io/acme/agent:1", Run: []string{"ok", "{prompt}"}},
			ResultSchema: json.RawMessage(verdictSchema)}, agentstore.Admission{})
		run := runState(t, store, id)
		out, err := store.RunOutputs(context.Background(), account, id)
		if err != nil || run.State != agentstore.StateFailed || run.OutcomeCode != api.AgentOutcomeResultSchema || !strings.Contains(run.OutcomeMessage, says) ||
			len(out.Result) != 0 || fake.run.Repair != nil || fake.run.Command[1] != "Go" {
			t.Errorf("%s: %+v result %s request %+v", result, run, out.Result, fake.run)
		}
	}
}

func TestRunWritesReviewsAndChecks(t *testing.T) {
	for _, kind := range []string{api.AgentDeliveryGitHubReview, api.AgentDeliveryGitHubCheck} {
		_, store := openStore(t)
		github := &fakeResults{}
		deliverer := agentd.NewDeliverer(store, nil, agentd.DeliveryConfig{LeaseTTL: 3 * time.Second}, nil).WithGitHubResults(github, nil)
		fake := &fakeSchedd{result: json.RawMessage(`{"review":{"body":"b","comments":[{"path":"a.go","line":3,"body":"c"}]},"check":{"conclusion":"failure","title":"t"}}`)}
		id := drive(t, store, newAgentd(t, store, fake).WithDeliveries(deliverer),
			agentstore.VersionSpec{Harness: agentstore.Harness{Image: "ghcr.io/acme/agent:1", Run: []string{"ok", "{prompt}"}}, Deliveries: []agentstore.Delivery{{Type: kind}}},
			agentstore.Admission{GitHub: &agentstore.GitHubTarget{Repository: "acme/app", Number: 7}})
		if n, err := deliverer.DeliverOnce(context.Background()); err != nil || n != 1 {
			t.Fatalf("%s: deliver %d %v", kind, n, err)
		}
		out, _ := store.RunOutputs(context.Background(), account, id)
		if run := runState(t, store, id); run.State != agentstore.StateSucceeded || len(github.targets) != 1 || out.Deliveries[0].URL == "" {
			t.Fatalf("%s: run %+v targets %+v deliveries %+v", kind, run, github.targets, out.Deliveries)
		}
		if got := github.targets[0]; got.Repository != "acme/app" || got.Number != 7 || got.InstallationID != 42 || got.AccountID != account || got.Marker == "" {
			t.Errorf("%s: target %+v", kind, got)
		}
		if kind == api.AgentDeliveryGitHubReview && (github.review.Body != "b" || len(github.review.Comments) != 1) ||
			kind == api.AgentDeliveryGitHubCheck && (github.check.Conclusion != "failure" || github.name != "Gregale agent: fixer") {
			t.Errorf("%s: review %+v check %q %+v", kind, github.review, github.name, github.check)
		}
	}
}

func TestRunOpensAPullRequest(t *testing.T) {
	changed := agentrunproto.RepositoryChanges{Files: []agentrunproto.RepositoryChange{{Path: "a.go", Mode: agentrunproto.ModeFile, Content: []byte("x")}, {Path: "b.go", Deleted: true}}}
	for name, tc := range map[string]struct {
		changes agentrunproto.RepositoryChanges
		err     error
		state   string
		code    string // of the delivery's outcome
	}{
		"changes":       {changes: changed, state: agentstore.StateSucceeded},
		"nothing":       {state: agentstore.StateSucceeded, code: "no_changes"},
		"too large":     {changes: agentrunproto.RepositoryChanges{Error: "more than 300 files"}, state: agentstore.StateFailed, code: "changes_too_large"},
		"no permission": {changes: changed, err: status.Error(codes.FailedPrecondition, "needs Contents write access"), state: agentstore.StateFailed, code: "github_rejected"},
	} {
		t.Run(name, func(t *testing.T) {
			_, store := openStore(t)
			github, files := &fakeResults{err: tc.err}, &memStorage{}
			deliverer := agentd.NewDeliverer(store, nil, agentd.DeliveryConfig{LeaseTTL: 3 * time.Second}, nil).WithGitHubResults(github, files)
			body, _ := json.Marshal(tc.changes)
			fake := &fakeSchedd{files: []agentrunproto.OutputFile{agentrunproto.NewOutputFile(api.AgentRepositoryChangesFile, body)}}
			source, _ := checkouts(t, &fakeSource{archive: repoArchive(t)})
			a := newAgentdWith(t, store, fake, func(c *agentd.Config) { c.RunResults = true }).WithCheckouts(source).
				WithOutputFiles(&agentd.OutputFiles{Storage: files}).WithDeliveries(deliverer)
			id := drive(t, store, a, agentstore.VersionSpec{Harness: agentstore.Harness{Image: "ghcr.io/acme/agent:1", Run: []string{"ok", "{prompt}"}},
				Deliveries: []agentstore.Delivery{{Type: api.AgentDeliveryGitHubPullRequest}}},
				agentstore.Admission{Checkout: &agentstore.Checkout{Repository: "acme/app", Commit: commit, InstallationID: 42}})
			if fake.run.Changes == nil {
				t.Fatal("the guest was not asked for the changes")
			}
			if n, err := deliverer.DeliverOnce(context.Background()); err != nil || n != 1 {
				t.Fatalf("deliver %d %v", n, err)
			}
			run := runState(t, store, id)
			out, _ := store.RunOutputs(context.Background(), account, id)
			d := out.Deliveries[0]
			if run.State != tc.state || (d.Outcome != nil) != (tc.code != "") || d.Outcome != nil && d.Outcome.Code != tc.code {
				t.Fatalf("run %+v delivery %+v outcome %+v", run, d, d.Outcome)
			}
			if tc.changes.Files == nil {
				if len(github.targets) != 0 {
					t.Fatalf("opened %+v", github.pr)
				}
				return
			}
			if pr := github.pr; pr.Branch != "gregale/agent/fixer-"+id || pr.Title != "Changes from agent fixer" || !strings.Contains(pr.Body, id) ||
				len(pr.Files) != 2 || pr.Files[0].Path != "a.go" || !pr.Files[1].Deleted || github.targets[0].Commit != commit {
				t.Fatalf("pull request %+v on %+v", pr, github.targets)
			}
		})
	}
}

// GitHub shows a team's check and pull request under the team's name.
func TestTeamResultsNameTheirTeam(t *testing.T) {
	const mission = "c0000000-0000-4000-8000-000000000001"
	pool, store := openStore(t)
	github, files := &fakeResults{}, &memStorage{}
	deliverer := agentd.NewDeliverer(store, nil, agentd.DeliveryConfig{LeaseTTL: 3 * time.Second}, nil).WithGitHubResults(github, files)
	body, _ := json.Marshal(agentrunproto.RepositoryChanges{Files: []agentrunproto.RepositoryChange{{Path: "a.go", Mode: agentrunproto.ModeFile, Content: []byte("x")}}})
	fake := &fakeSchedd{result: json.RawMessage(`{"check":{"conclusion":"success","title":"t"}}`), files: []agentrunproto.OutputFile{agentrunproto.NewOutputFile(api.AgentRepositoryChangesFile, body)}}
	source, _ := checkouts(t, &fakeSource{archive: repoArchive(t)})
	a := newAgentdWith(t, store, fake, func(c *agentd.Config) { c.RunResults = true }).WithCheckouts(source).
		WithOutputFiles(&agentd.OutputFiles{Storage: files}).WithDeliveries(deliverer)
	id := drive(t, store, a, agentstore.VersionSpec{Harness: agentstore.Harness{Image: "ghcr.io/acme/agent:1", Run: []string{"ok", "{prompt}"}},
		Deliveries: []agentstore.Delivery{{Type: api.AgentDeliveryGitHubCheck}, {Type: api.AgentDeliveryGitHubPullRequest}}},
		agentstore.Admission{Checkout: &agentstore.Checkout{Repository: "acme/app", Commit: commit, InstallationID: 42}, GitHub: &agentstore.GitHubTarget{Repository: "acme/app", Number: 7}})
	if _, err := pool.Exec(context.Background(), `INSERT INTO agent_missions (id) VALUES ('`+mission+`');
		INSERT INTO agent_mission_tasks (mission_id, number, title, state, created_by, created_by_name, created_at, updated_at, finished_at)
		 VALUES ('`+mission+`', 1, 't', 'done', '`+account+`', 'x', now(), now(), now());
		INSERT INTO agent_mission_task_claims (mission_id, number, claim_number, participant_id, participant, claimed_at, ended_at, outcome, run_id, run_budget_millicents)
		 VALUES ('`+mission+`', 1, 1, '`+account+`', 'fixer', now(), now(), 'done', '`+id+`', 1);
		INSERT INTO agent_mission_teams (mission_id, account_id, app_id, app, name, version, result_task, created_at)
		 VALUES ('`+mission+`', '`+account+`', '`+account+`', 'docs', 'notes', 1, 1, now());`); err != nil {
		t.Fatal(err)
	}
	if n, err := deliverer.DeliverOnce(context.Background()); err != nil || n != 2 {
		t.Fatalf("deliver %d %v", n, err)
	}
	if github.name != "Gregale team: notes" || github.pr.Title != "Changes from team notes" ||
		!strings.Contains(github.pr.Body, "Opened by the Gregale team `notes`, agent `fixer`, run `"+id+"`.") {
		t.Fatalf("check %q, pull request %+v", github.name, github.pr)
	}
}

// The fix of an issue returns its changes with no delivery to open a pull
// request (ADR-20261226173000); an explanation of it does not.
func TestIssueFixReturnsItsChanges(t *testing.T) {
	const app, issue = "a0000000-0000-4000-8000-000000000001", "b0000000-0000-4000-8000-000000000001"
	for explanation, want := range map[string]bool{"": false, "d0000000-0000-4000-8000-000000000001": true} {
		pool, store := openStore(t)
		if _, err := pool.Exec(context.Background(), `INSERT INTO apps (id, account_id, slug) VALUES ('`+app+`', '`+account+`', 'shop');
			INSERT INTO app_issues (id, app_id) VALUES ('`+issue+`', '`+app+`');`); err != nil {
			t.Fatal(err)
		}
		fake := &fakeSchedd{result: json.RawMessage(`{"summary":"s"}`)}
		source, _ := checkouts(t, &fakeSource{archive: repoArchive(t)})
		a := newAgentdWith(t, store, fake, func(c *agentd.Config) { c.RunResults = true }).WithCheckouts(source)
		drive(t, store, a, agentstore.VersionSpec{Harness: agentstore.Harness{Preset: "codex"}}, agentstore.Admission{
			Checkout: &agentstore.Checkout{Repository: "acme/app", Commit: commit, InstallationID: 42},
			Issue:    &agentstore.IssueLink{AppID: app, IssueID: issue, ExplanationRunID: explanation, PerDay: 5}})
		if got := fake.run.Changes != nil; got != want {
			t.Errorf("explanation %q: asked for the changes %v, want %v", explanation, got, want)
		}
	}
}

// jsonb writes 1e4000 out in full. A schema that grew over the limit costs the
// repair turn, not the run; and a reason that quotes a long value still ends it.
func TestRunsEndWithLargeSchemasAndReasons(t *testing.T) {
	big := `{"type":"object","properties":{"n":{"enum":[` + strings.TrimSuffix(strings.Repeat("1e4000,", 9), ",") + `]}}}`
	pattern := `{"type":"object","properties":{"s":{"type":"string","pattern":"^OK"}}}`
	for name, tc := range map[string]struct{ schema, result, state, code string }{
		"a schema that grows": {big, `{"verdict":"ok"}`, agentstore.StateSucceeded, ""},
		"a quoted long value": {pattern, `{"s":"` + strings.Repeat("no", 3_000) + `"}`, agentstore.StateFailed, api.AgentOutcomeResultSchema},
	} {
		_, store := openStore(t)
		fake := &fakeSchedd{result: json.RawMessage(tc.result)}
		a := newAgentdWith(t, store, fake, func(c *agentd.Config) { c.RunResults = true })
		id := drive(t, store, a, agentstore.VersionSpec{Harness: agentstore.Harness{Preset: agentpresets.All()[0].Name}, ResultSchema: json.RawMessage(tc.schema)}, agentstore.Admission{})
		if run := runState(t, store, id); run.State != tc.state || run.OutcomeCode != tc.code || (fake.run.Repair == nil) != (tc.schema == big) {
			t.Errorf("%s: %s %s %.200s, repair %v", name, run.State, run.OutcomeCode, run.OutcomeMessage, fake.run.Repair != nil)
		}
	}
}
