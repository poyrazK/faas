//go:build !no_pg

// adr: 20261223120000
package state_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const triageSchedule = "gregale.agent.triage.schedule"

type agentTriggerFixture struct {
	store    *state.PgStore
	owner    *pgxpool.Pool
	app      state.App
	endpoint state.InboundWebhookEndpoint
}

func newAgentTriggerFixture(t *testing.T) agentTriggerFixture {
	t.Helper()
	store, owner := lifecycleCompletionPGStore(t)
	ctx := t.Context()
	acct, err := store.CreateAccount(ctx, uuid.NewString()+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "triggers-" + uuid.NewString()[:8], Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := store.CreateInboundWebhookEndpointIfUnderQuota(ctx, state.InboundWebhookEndpoint{AppID: app.ID, AccountID: acct.ID,
		Name: "crm", Provider: state.InboundWebhookProviderGeneric, DeliveryPath: "/", TokenHash: bytes.Repeat([]byte{9}, 32),
		SigningSecretSealed: []byte("sealed"), Enabled: true}, api.MustLimitsFor(api.PlanPro))
	if err != nil {
		t.Fatal(err)
	}
	return agentTriggerFixture{store: store, owner: owner, app: app, endpoint: endpoint}
}

// pins resolves the triage agent with every kind of trigger, as a deploy does.
func (f agentTriggerFixture) pins(ctx context.Context, t *testing.T, prompt string) json.RawMessage {
	t.Helper()
	var triggers []api.AgentTrigger
	add := func(trigger api.AgentTrigger, err error) {
		if err != nil {
			t.Fatal(err)
		}
		triggers = append(triggers, trigger)
	}
	add(api.NewAgentScheduleTrigger("triage", 1, "* * * * *", "", "", json.RawMessage(`{"depth":2}`), nil))
	add(api.NewAgentPullRequestTrigger("triage", 1, "acme/shop", []string{"opened"}, api.AgentPullRequestFilter{}))
	add(api.NewAgentWebhookTrigger("triage", 1, "crm", []string{"deal.*"}, nil))
	add(api.NewAgentEventTrigger("triage", 1, api.IssueEventSource, []string{"issue.created"}, json.RawMessage(`{"data":{"kind":{"$or":["crash","error"]}}}`),
		&api.AgentCheckout{Repository: "acme/shop", Branch: "main"}))
	versions, err := agentstore.New(f.owner).ResolveDeployment(ctx, agentstore.DeployTarget{AccountID: f.app.AccountID, AppID: f.app.ID, Scope: "default"},
		[]agentstore.DeployedAgent{{Name: "triage", Spec: agentstore.VersionSpec{Harness: agentstore.Harness{Preset: "codex"},
			PromptTemplate: prompt, TimeoutSec: 300, Triggers: triggers}}}, 10)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(versions)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// release inserts a live deployment.
func (f agentTriggerFixture) release(t *testing.T, scope, rollout string, traffic int, pins, workflows json.RawMessage) string {
	t.Helper()
	d, err := f.store.CreateDeployment(t.Context(), state.Deployment{AppID: f.app.ID, Kind: state.DeploymentKindTarball, Status: state.DeployPending,
		SourcePath: "/spool/x.tar.gz", Scope: scope, AgentVersions: pins, Workflows: workflows})
	if err != nil {
		t.Fatal(err)
	}
	f.exec(t, `update deployments set status = 'live', traffic_percent = $2, rollout_state = $3 where id = $1`, d.ID, traffic, rollout)
	return d.ID
}

func (f agentTriggerFixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := f.owner.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// starts returns the deployment each trigger would start on: the schedule's
// candidate, the pull request's recipient and the webhook's receipt. Empty
// means it starts nothing.
func (f agentTriggerFixture) starts(t *testing.T) (schedule, github, webhook string) {
	t.Helper()
	ctx := t.Context()
	candidates, err := f.store.ListAgentTriggerScheduleCandidates(ctx, "", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range candidates {
		schedule = c.DeploymentID
	}
	recipients, err := f.store.ListMatchingEventWorkflows(ctx, f.app.AccountID, api.GitHubEventSource, "pull_request.opened", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recipients {
		github = r.DeploymentID
	}
	receipt, handled, err := f.accept(ctx, "deal.won")
	if err != nil {
		t.Fatal(err)
	}
	if handled {
		if err := f.owner.QueryRow(ctx, `select recipient_snapshot->0->>'deployment_id' from event_fanout_outbox where event_id = $1`,
			receipt.ProviderEventID).Scan(&webhook); err != nil {
			t.Fatal(err)
		}
	}
	return schedule, github, webhook
}

func (f agentTriggerFixture) accept(ctx context.Context, eventType string) (state.WebhookWorkflowReceipt, bool, error) {
	return f.store.AcceptVerifiedWebhookWorkflow(ctx, f.endpoint, "evt_"+uuid.NewString(), eventType, json.RawMessage(`{"id":1}`), true)
}

func (f agentTriggerFixture) want(t *testing.T, what, deployment string) {
	t.Helper()
	if s, g, w := f.starts(t); s != deployment || g != deployment || w != deployment {
		t.Fatalf("%s: schedule on %q, pull request on %q, webhook on %q; want %q", what, s, g, w, deployment)
	}
}

// Triggers follow the release that serves: a canary, a stage and a removed
// agent change nothing until the release does, and an image deploy keeps them.
func TestAgentTriggersFollowRelease(t *testing.T) {
	f := newAgentTriggerFixture(t)
	f.want(t, "never released", "")
	first := f.release(t, "default", "complete", 100, f.pins(t.Context(), t, "one"), nil)
	f.want(t, "released", first)

	f.release(t, "staging", "complete", 100, f.pins(t.Context(), t, "two"), nil)
	f.want(t, "a stage deploys", first)
	canary := f.release(t, "default", "rolling_out", 50, f.pins(t.Context(), t, "two"), nil)
	f.want(t, "canary", first)
	f.exec(t, `update deployments set traffic_percent = 0 where id = $1`, first)
	f.exec(t, `update deployments set traffic_percent = 100, rollout_state = 'complete' where id = $1`, canary)
	f.want(t, "canary completes", canary)

	image := f.release(t, "default", "rolling_out", 0, nil, nil)
	f.exec(t, `update deployments set traffic_percent = 0 where id = $1`, canary)
	f.exec(t, `update deployments set traffic_percent = 100, rollout_state = 'complete' where id = $1`, image)
	f.want(t, "image deploy keeps the triggers", image)
	f.exec(t, `update deployments set traffic_percent = 0 where id = $1`, image)
	f.release(t, "default", "complete", 100, json.RawMessage(`{}`), nil)
	f.want(t, "agent removed", "")
}

// adr: 20261223120000 §4 — a pull request preview never starts a run from a
// trigger, even with a full production-scope release of its own.
func TestAgentTriggersNeverStartInPreview(t *testing.T) {
	for _, scope := range []string{"default", "staging"} {
		f := newAgentTriggerFixture(t)
		id := f.release(t, scope, "complete", 100, f.pins(t.Context(), t, "one"), nil)
		f.exec(t, `update apps set preview_of_slug = 'shop' where id = $1`, f.app.ID)
		f.want(t, "preview in "+scope, "")
		at := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
		for i := range 3 {
			if c, changed, err := f.store.AdmitAgentTriggerSchedule(t.Context(), f.app.ID, id, triageSchedule, at.Add(time.Duration(i)*time.Minute)); err != nil || changed || c.LastRunID != "" {
				t.Fatalf("preview schedule admitted: %+v %v %v", c, changed, err)
			}
		}
	}
}

// An agent's schedule and the app's own keep separate cursors although they
// can be admitted from different deployments.
func TestAgentScheduleAdmission(t *testing.T) {
	f := newAgentTriggerFixture(t)
	ctx := t.Context()
	nightly := json.RawMessage(`[{"name":"nightly","trigger":{"type":"schedule","schedule":"* * * * *"},"steps":[{"name":"a","path":"/a"}]}]`)
	first := f.release(t, "default", "complete", 50, f.pins(t.Context(), t, "one"), nightly)
	canary := f.release(t, "default", "rolling_out", 50, f.pins(t.Context(), t, "two"), nightly)
	at := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	var cursor state.WorkflowScheduleCursor
	for i := range 2 {
		now := at.Add(time.Duration(i) * time.Minute)
		var err error
		if cursor, _, err = f.store.AdmitAgentTriggerSchedule(ctx, f.app.ID, first, triageSchedule, now); err != nil {
			t.Fatal(err)
		}
		own, _, err := f.store.AdmitScheduledWorkflow(ctx, f.app.ID, canary, "nightly", now)
		if err != nil || i == 1 && own.Status != state.WorkflowScheduleStarted {
			t.Fatalf("the app's own schedule: %+v %v", own, err)
		}
	}
	if cursor.Status != state.WorkflowScheduleStarted {
		t.Fatalf("agent schedule %+v", cursor)
	}
	run, err := f.store.GetWorkflowRun(ctx, cursor.LastRunID)
	if err != nil || run.DeploymentID != first || run.WorkflowName != triageSchedule {
		t.Fatalf("run %+v %v", run, err)
	}
	var input map[string]int
	if json.Unmarshal(run.Input, &input) != nil || input["depth"] != 2 {
		t.Fatalf("run input %s", run.Input)
	}
	if _, changed, err := f.store.AdmitAgentTriggerSchedule(ctx, f.app.ID, canary, triageSchedule, at.Add(2*time.Minute)); err != nil || changed {
		t.Fatalf("a canary admitted the schedule: %v %v", changed, err)
	}
	if _, _, err := f.store.AdmitAgentTriggerSchedule(ctx, f.app.ID, first, "nightly", at); err == nil {
		t.Fatal("the agent pass admitted a customer's workflow")
	}
	if next, _, err := f.store.AdmitAgentTriggerSchedule(ctx, f.app.ID, first, triageSchedule, at.Add(2*time.Minute)); err != nil || next.Status != state.WorkflowScheduleSkippedOverlap {
		t.Fatalf("overlap %+v %v", next, err)
	}
}

func TestAgentTriggerEvents(t *testing.T) {
	f := newAgentTriggerFixture(t)
	ctx := t.Context()
	first := f.release(t, "default", "complete", 100, f.pins(t.Context(), t, "one"), nil)

	recipients, err := f.store.ListMatchingEventWorkflows(ctx, f.app.AccountID, api.GitHubEventSource, "pull_request.closed", "", 10)
	if err != nil || len(recipients) != 0 {
		t.Fatalf("an undeclared action matched: %+v %v", recipients, err)
	}
	data, err := json.Marshal(api.GitHubPullRequestEvent{Action: "opened", InstallationID: 7, Repository: api.GitHubEventRepository{FullName: "acme/shop"},
		PullRequest: api.GitHubEventPullRequest{Number: 42, Title: "Fix", State: "open", Head: api.GitHubEventRef{Ref: "fix", SHA: strings.Repeat("c", 40)},
			Base: api.GitHubEventRef{Ref: "main", SHA: strings.Repeat("d", 40)}}})
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := (eventcontract.Envelope{ID: uuid.NewString(), Source: api.GitHubEventSource, Type: "pull_request.opened", Data: data}).Normalize(f.app.AccountID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(envelope)
	if _, err := f.store.AcceptPublishedEvent(ctx, "githubd", f.app.AccountID, payload); err != nil {
		t.Fatal(err)
	}
	work, err := f.store.ClaimDuePublishedEvent(ctx, time.Now().UTC())
	if err != nil || len(work.RecipientSnapshot) != 1 {
		t.Fatalf("captured %+v %v", work.RecipientSnapshot, err)
	}
	if want := `"fork"`; !strings.Contains(string(work.RecipientSnapshot[0].Filter), want) {
		t.Fatalf("filter %s", work.RecipientSnapshot[0].Filter)
	}
	runID, err := f.store.AdmitEventWorkflow(ctx, work.ID, work.ClaimToken, work.RecipientSnapshot[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if run, err := f.store.GetWorkflowRun(ctx, runID); err != nil || run.DeploymentID != first || run.WorkflowName != "gregale.agent.triage.github" {
		t.Fatalf("run %+v %v", run, err)
	}

	receipt, handled, err := f.accept(ctx, "contact.created")
	if err != nil || !handled || receipt.Status != "ignored" || receipt.IgnoredReason != "event_filtered" {
		t.Fatalf("other event type %+v %v %v", receipt, handled, err)
	}
	receipt, handled, err = f.accept(ctx, "deal.won")
	if err != nil || !handled || receipt.Status != "accepted" || receipt.WorkflowName != "gregale.agent.triage.webhook" {
		t.Fatalf("webhook %+v %v %v", receipt, handled, err)
	}
	if work, err = f.store.ClaimDuePublishedEvent(ctx, time.Now().UTC()); err != nil || len(work.RecipientSnapshot) != 1 {
		t.Fatalf("webhook captured %+v %v", work.RecipientSnapshot, err)
	}
	if runID, err = f.store.AdmitEventWorkflow(ctx, work.ID, work.ClaimToken, work.RecipientSnapshot[0].ID); err != nil || runID == "" {
		t.Fatalf("webhook run %q %v", runID, err)
	}
	// adr: 20261231160000 §3 — a platform event starts the agent too.
	for _, typ := range []string{"issue.resolved", "issue.created"} {
		envelope, err := (eventcontract.Envelope{ID: uuid.NewString(), Source: api.IssueEventSource, Type: typ, Data: json.RawMessage(`{"kind":"crash"}`)}).Normalize(f.app.AccountID, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		payload, _ := json.Marshal(envelope)
		if _, err := f.store.AcceptPublishedEvent(ctx, "platform", f.app.AccountID, payload); err != nil {
			t.Fatal(err)
		}
	}
	if work, err = f.store.ClaimDuePublishedEvent(ctx, time.Now().UTC()); err != nil || len(work.RecipientSnapshot) != 1 || work.RecipientSnapshot[0].Type != "issue.created" {
		t.Fatalf("issue captured %+v %v", work.RecipientSnapshot, err)
	}
	if runID, err = f.store.AdmitEventWorkflow(ctx, work.ID, work.ClaimToken, work.RecipientSnapshot[0].ID); err != nil {
		t.Fatal(err)
	}
	if run, err := f.store.GetWorkflowRun(ctx, runID); err != nil || run.DeploymentID != first || run.WorkflowName != "gregale.agent.triage.event" {
		t.Fatalf("issue run %+v %v", run, err)
	}
}

// adr: 20261229103500 §4 — the triggers of a released team follow the same
// rules as an agent's, also in an app that declares no agent.
func TestTeamTriggersFollowRelease(t *testing.T) {
	f := newAgentTriggerFixture(t)
	first := f.releaseTeam(t, f.teamPins(t, 100))
	f.want(t, "team released", first)
	second := f.releaseTeam(t, f.teamPins(t, 200))
	f.want(t, "team changed", second)
	if at := f.admitTeam(t, second); at == "" {
		t.Fatal("the schedule started nothing")
	}
	f.prune(t, time.Now().Add(1000*time.Hour), 0)

	f.exec(t, `update apps set preview_of_slug = 'shop' where id = $1`, f.app.ID)
	f.want(t, "preview", "")
	f.exec(t, `update apps set preview_of_slug = null where id = $1`, f.app.ID)
	f.releaseTeam(t, json.RawMessage(`{}`))
	f.want(t, "team removed", "")
	// Its retired versions still pin the cursor's name until they go.
	f.exec(t, `delete from agent_team_versions where app_id = $1`, f.app.ID)
	f.prune(t, time.Now().Add(1000*time.Hour), 1)
}

// teamPins resolves a team with every kind of trigger, as a deploy does.
func (f agentTriggerFixture) teamPins(t *testing.T, budget int64) json.RawMessage {
	t.Helper()
	def := api.AgentTeamDefinition{BudgetCents: budget}
	add := func(trigger api.AgentTrigger, err error) {
		if err == nil {
			trigger, err = api.NewAgentTeamTrigger("notes", 1, trigger, "")
		}
		if err != nil {
			t.Fatal(err)
		}
		def.Triggers = append(def.Triggers, trigger)
	}
	add(api.NewAgentScheduleTrigger("notes", 1, "* * * * *", "", "", nil, nil))
	add(api.NewAgentPullRequestTrigger("notes", 1, "acme/shop", []string{"opened"}, api.AgentPullRequestFilter{}))
	add(api.NewAgentWebhookTrigger("notes", 1, "crm", []string{"deal.*"}, nil))
	pins, err := agentstore.New(f.owner).ResolveTeams(t.Context(), f.app.AccountID, f.app.ID, map[string]api.AgentTeamDefinition{"notes": def}, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(pins)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// releaseTeam makes a new deployment with these teams the only live one.
func (f agentTriggerFixture) releaseTeam(t *testing.T, teams json.RawMessage) string {
	t.Helper()
	f.exec(t, `update deployments set traffic_percent = 0, status = 'superseded' where app_id = $1 and status = 'live'`, f.app.ID)
	d, err := f.store.CreateDeployment(t.Context(), state.Deployment{AppID: f.app.ID, Kind: state.DeploymentKindTarball, Status: state.DeployPending,
		SourcePath: "/spool/x.tar.gz", Scope: "default", AgentVersions: json.RawMessage(`{}`), AgentTeams: teams})
	if err != nil {
		t.Fatal(err)
	}
	f.exec(t, `update deployments set status = 'live', traffic_percent = 100, rollout_state = 'complete' where id = $1`, d.ID)
	return d.ID
}

func (f agentTriggerFixture) admitTeam(t *testing.T, deployment string) string {
	t.Helper()
	var cursor state.WorkflowScheduleCursor
	at := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	for i := range 2 {
		var err error
		if cursor, _, err = f.store.AdmitAgentTriggerSchedule(t.Context(), f.app.ID, deployment, "gregale.team.notes.schedule", at.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	return cursor.LastRunID
}
