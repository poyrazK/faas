package sched_test

// adr: 20261229103500 §4 — a team trigger's workflow starts the team's mission
// and ends without waiting for it.
import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Without GitHub's own time the event's counts, and last the workflow run's.
func TestPullRequestEventTime(t *testing.T) {
	made := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	for input, want := range map[string]int{
		`{"time":"2026-12-31T09:00:00Z","data":{"pull_request":{"updated_at":"2026-12-31T08:00:00Z"}}}`: 8,
		`{"time":"2026-12-31T09:00:00Z","data":{"pull_request":{}}}`:                                    9,
		`{"data":[]}`: 10,
	} {
		if got := sched.PullRequestEventTime(&state.WorkflowRun{Input: json.RawMessage(input), CreatedAt: made}); got.Hour() != want {
			t.Errorf("%s: %s, want hour %d", input, got, want)
		}
	}
}

type fakeTeams struct {
	got []agentstore.TeamTrigger
	out agentstore.TeamTriggered
	err error
}

func (f *fakeTeams) TriggerTeam(_ context.Context, e agentstore.TeamTrigger, _ time.Time) (agentstore.TeamTriggered, error) {
	f.got = append(f.got, e)
	return f.out, f.err
}

func teamStepRun(t *testing.T, store state.Store) *state.WorkflowRun {
	t.Helper()
	ctx := context.Background()
	account, err := store.CreateAccount(ctx, uuid.NewString()+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "team-" + uuid.NewString()[:8], Type: state.AppTypeApp, RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	trigger, err := api.NewAgentPullRequestTrigger("notes", 1, "acme/app", []string{"opened"}, api.AgentPullRequestFilter{})
	if err == nil {
		trigger, err = api.NewAgentTeamTrigger("notes", 1, trigger, "")
	}
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := json.Marshal(trigger.Workflow)
	if err != nil {
		t.Fatal(err)
	}
	run := &state.WorkflowRun{AppID: app.ID, WorkflowName: trigger.Workflow.Name, DefinitionSnapshot: snapshot, ScheduledFor: time.Now().UTC().Add(-time.Second),
		Input: json.RawMessage(`{"time":"2026-12-31T09:00:00Z","data":{"action":"opened","repository":{"full_name":"acme/app"},"pull_request":{"updated_at":"2026-12-31T08:00:05Z","number":7,"title":"Fix {{it}}","draft":false,
		 "head":{"ref":"fix","sha":"0123456789abcdef0123456789abcdef01234567"},"base":{"ref":"main","sha":"1123456789abcdef0123456789abcdef01234567"}}}}`)}
	if err := store.CreateWorkflowRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	return run
}

func TestWorkflowTeamStep(t *testing.T) {
	allowed := func(state.Account, state.App) bool { return true }
	for name, tc := range map[string]struct {
		teams  *fakeTeams
		off    bool
		want   string
		output string
		calls  int
	}{
		"starts": {teams: &fakeTeams{out: agentstore.TeamTriggered{MissionID: "m-1", Replaced: []string{"m-0"}}}, want: state.WorkflowRunStatusSucceeded,
			output: `"mission_id":"m-1"`, calls: 1},
		"skips":                {teams: &fakeTeams{out: agentstore.TeamTriggered{Skipped: agentstore.TeamSkippedOpen}}, want: state.WorkflowRunStatusSucceeded, output: "still open", calls: 1},
		"switched off":         {teams: &fakeTeams{}, off: true, want: state.WorkflowRunStatusSucceeded, output: "agent teams are off"},
		"at the limit":         {teams: &fakeTeams{err: &agentstore.LimitError{Limit: "AgentTeamMissionsOpenMax", Max: 20, Observed: 20}}, want: state.WorkflowRunStatusFailed, calls: 1},
		"no scheduler support": {want: state.WorkflowRunStatusFailed},
	} {
		t.Run(name, func(t *testing.T) {
			store := state.NewMemStore()
			run := teamStepRun(t, store)
			o := sched.NewWorkflowOrchestrator(store, &recordingExecutor{}, nil, nil, nil)
			if tc.teams != nil {
				o = o.WithTeams(tc.teams, func(a state.Account, p state.App) bool { return !tc.off && allowed(a, p) })
			}
			if err := o.DispatchTick(t.Context()); err != nil {
				t.Fatal(err)
			}
			got, err := store.GetWorkflowRun(t.Context(), run.ID)
			if err != nil || got.Status != tc.want {
				t.Fatalf("workflow run %+v %v, want %s", got, err, tc.want)
			}
			steps, err := store.GetWorkflowSteps(t.Context(), run.ID)
			if err != nil || len(steps) != 1 || !strings.Contains(string(steps[0].Output), tc.output) {
				t.Fatalf("steps %+v %v, want %s", steps, err, tc.output)
			}
			if tc.teams == nil {
				return
			}
			if len(tc.teams.got) != tc.calls {
				t.Fatalf("%d starts, want %d", len(tc.teams.got), tc.calls)
			}
			for _, e := range tc.teams.got {
				if e.RunID != run.ID || e.Team != "notes" || e.Overlap != "replace" || !e.Untrusted || e.GitHub == nil || e.GitHub.Repository != "acme/app" ||
					e.GitHub.Number != 7 || !strings.HasPrefix(e.Commit, "0123") || !strings.Contains(string(e.Inputs), "Fix {{it}}") || !e.At.Equal(time.Date(2026, 12, 31, 8, 0, 5, 0, time.UTC)) {
					t.Fatalf("trigger %+v", e)
				}
			}
		})
	}
}

// An error that can pass leaves the step for another try.
func TestWorkflowTeamStepRetries(t *testing.T) {
	store := state.NewMemStore()
	run := teamStepRun(t, store)
	teams := &fakeTeams{err: errors.New("connection reset")}
	o := sched.NewWorkflowOrchestrator(store, &recordingExecutor{}, nil, nil, nil).WithTeams(teams, func(state.Account, state.App) bool { return true })
	_ = o.DispatchTick(t.Context())
	if got, err := store.GetWorkflowRun(t.Context(), run.ID); err != nil || got.Status == state.WorkflowRunStatusFailed || got.Status == state.WorkflowRunStatusSucceeded {
		t.Fatalf("workflow run %+v %v", got, err)
	}
}
