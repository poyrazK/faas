//go:build !no_pg

// adr: 20261225110748
package state_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (f agentTriggerFixture) schedules(t *testing.T) []state.AgentSchedule {
	t.Helper()
	list, err := f.store.ListAgentSchedules(t.Context(), state.AgentScheduleFilter{AppID: f.app.ID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// schedule returns the fixture's one schedule and its missed times.
func (f agentTriggerFixture) schedule(t *testing.T, now time.Time) (state.AgentSchedule, int) {
	t.Helper()
	list := f.schedules(t)
	if len(list) != 1 {
		t.Fatalf("schedules %+v", list)
	}
	missed, err := list[0].Missed(now)
	if err != nil {
		t.Fatal(err)
	}
	return list[0], missed
}

func (f agentTriggerFixture) id(t *testing.T, sql string, args ...any) string {
	t.Helper()
	var id string
	if err := f.owner.QueryRow(t.Context(), sql, args...).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f agentTriggerFixture) hold(t *testing.T, now time.Time, want int64) {
	t.Helper()
	if n, err := f.store.HoldBlockedAgentScheduleCursors(t.Context(), now); err != nil || n != want {
		t.Fatalf("held %d %v, want %d", n, err, want)
	}
}

func (f agentTriggerFixture) prune(t *testing.T, idleBefore time.Time, want int64) {
	t.Helper()
	if n, err := f.store.PruneRetiredAgentScheduleCursors(t.Context(), idleBefore); err != nil || n != want {
		t.Fatalf("pruned %d %v, want %d", n, err, want)
	}
}

// admitOnce lets the schedule start a run now, two hours after it took its
// times, and returns that run.
func (f agentTriggerFixture) admitOnce(t *testing.T, deployment string, now time.Time) string {
	t.Helper()
	var cursor state.WorkflowScheduleCursor
	for i := range 2 {
		var err error
		if cursor, _, err = f.store.AdmitAgentTriggerSchedule(t.Context(), f.app.ID, deployment, triageSchedule, now.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if cursor.LastRunID == "" {
		t.Fatalf("no run: %+v", cursor)
	}
	f.exec(t, `update workflow_schedule_cursors set schedule_since = $2 where app_id = $1`, f.app.ID, now.Add(-2*time.Hour))
	return cursor.LastRunID
}

// A schedule's times are missed whatever stopped it, and stop counting when a
// run succeeds or a live release no longer declares it.
func TestPgAgentSchedules(t *testing.T) {
	f := newAgentTriggerFixture(t)
	now := time.Now().UTC()
	first := f.release(t, "default", "complete", 100, f.pins(t.Context(), t, "one"), nil)
	run := f.admitOnce(t, first, now)

	// The fixture's agent may run 5 minutes, so the last 20 minutes are not
	// missed yet.
	const late = 95
	s, missed := f.schedule(t, now)
	if s.AgentName != "triage" || s.AccountID != f.app.AccountID || s.AppSlug != f.app.Slug || s.OrgID != f.app.OrgID || s.WorkflowName != triageSchedule || s.Timeout != 5*time.Minute ||
		!s.Released || s.Plan != api.PlanPro || len(s.ActiveRunTimes) != 1 || !s.SucceededAt.IsZero() || missed < late {
		t.Fatalf("missed %d, schedule %+v", missed, s)
	}
	f.exec(t, `update deployments set status = 'superseded' where id = $1`, first)
	if s, missed := f.schedule(t, now); s.Released || s.Timeout != 5*time.Minute || missed < late || s.MissedReason() != "the app has no live release" {
		t.Fatalf("without a live release: missed %d, schedule %+v", missed, s)
	}
	f.prune(t, now.Add(time.Hour), 0)
	f.exec(t, `update deployments set status = 'live' where id = $1`, first)
	f.exec(t, `update workflow_schedule_cursors set status = $2 where app_id = $1`, f.app.ID, state.WorkflowScheduleSkippedOverlap)
	if s, missed := f.schedule(t, now); missed < late || s.MissedReason() != "the run before it was still going" {
		t.Fatalf("always skipped: missed %d, schedule %+v", missed, s)
	}

	f.exec(t, `update workflow_runs set status = 'succeeded', created_at = $2, finished_at = $3 where id = $1`, run, now.Add(-30*time.Minute), now.Add(-29*time.Minute))
	if s, missed := f.schedule(t, now); missed < 5 || missed > 11 || s.LastRunFailed() || s.SucceededAt.IsZero() || len(s.ActiveRunTimes) != 0 {
		t.Fatalf("after a success: missed %d, schedule %+v", missed, s)
	}
	f.runFails(t, now)
	f.keepsSince(t, now)

	f.release(t, "default", "complete", 100, json.RawMessage(`{}`), nil)
	f.exec(t, `update deployments set traffic_percent = 0 where id = $1`, first)
	if list := f.schedules(t); len(list) != 0 {
		t.Fatalf("the schedule was removed: %+v", list)
	}
	f.prune(t, now.Add(-time.Hour), 0)
	f.prune(t, now.Add(time.Hour), 1)
}

// The times an account could not run its schedules are not missed when it comes
// back. A plan that runs no schedules is not that: its times count.
func TestPgAgentSchedulesOfBlockedAccount(t *testing.T) {
	for name, tc := range map[string]struct {
		block, unblock string
		held           int64
	}{
		"suspended":       {`status = 'suspended'`, `status = 'active'`, 1},
		"on a hold":       {`abuse_hold_at = now(), abuse_hold_reason = 'operator'`, `abuse_hold_at = null, abuse_hold_reason = null`, 1},
		"past due":        {`status = 'past_due'`, `status = 'active'`, 0},
		"on another plan": {`plan = 'free'`, `plan = 'pro'`, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAgentTriggerFixture(t)
			now := time.Now().UTC().Truncate(time.Microsecond)
			f.admitOnce(t, f.release(t, "default", "complete", 100, f.pins(t.Context(), t, "one"), nil), now)
			f.exec(t, `update workflow_runs set status = 'failed', finished_at = $2 where app_id = $1`, f.app.ID, now)
			f.hold(t, now, 0)
			before, missed := f.schedule(t, now)
			if missed == 0 {
				t.Fatalf("nothing missed before the block: %+v", before)
			}
			f.exec(t, `update accounts set `+tc.block+` where id = $1`, f.app.AccountID)
			f.hold(t, now, tc.held)
			f.hold(t, now.Add(10*time.Second), 0)
			f.exec(t, `update accounts set `+tc.unblock+` where id = $1`, f.app.AccountID)
			after, missed := f.schedule(t, now)
			if want := tc.held == 0; (missed > 0) != want || after.Since.Equal(before.Since) != want || !want && !after.Since.Equal(now) {
				t.Fatalf("missed %d, since %s, was %s", missed, after.Since, before.Since)
			}
		})
	}
}

// runFails checks how the newest finished run reads: a failure with its agent
// run, and one someone cancelled.
func (f agentTriggerFixture) runFails(t *testing.T, now time.Time) {
	t.Helper()
	workflowRun := f.id(t, `insert into workflow_runs (app_id, workflow_name, status, definition_snapshot, created_at, finished_at)
		values ($1, $2, 'failed', '{}', $3, $4) returning id`, f.app.ID, triageSchedule, now.Add(-10*time.Minute), now.Add(-8*time.Minute))
	agentRun := f.id(t, `insert into agent_runs (account_id, agent_id, agent_version, trigger, state, timeout_sec, outcome_code, finished_at, workflow_run_id, workflow_step, workflow_event)
		select account_id, id, 1, 'workflow', 'timed_out', 300, 'timed_out', $2, $3::uuid, 'agent', 'workflow.agent.' || gen_random_uuid()
		from agents where app_id = $1 returning id`, f.app.ID, now.Add(-9*time.Minute), workflowRun)
	if s, _ := f.schedule(t, now); !s.LastRunFailed() || s.FailedRunID != agentRun || s.FailedCode != "timed_out" || s.EndedWorkflowRunID != workflowRun {
		t.Fatalf("after a failure: %+v", s)
	}
	f.exec(t, `update agent_runs set state = 'cancelled' where id = $1`, agentRun)
	if s, _ := f.schedule(t, now); s.LastRunFailed() {
		t.Fatalf("a cancelled agent run failed the schedule: %+v", s)
	}
	f.exec(t, `update workflow_runs set cancelled_at = $2 where id = $1`, workflowRun, now)
	if s, _ := f.schedule(t, now); s.LastRunFailed() || s.EndedUnsuccessful {
		t.Fatalf("a cancelled workflow run failed the schedule: %+v", s)
	}
}

// keepsSince checks that schedule_since moves only with the schedule's times.
func (f agentTriggerFixture) keepsSince(t *testing.T, now time.Time) {
	t.Helper()
	before, _ := f.schedule(t, now)
	f.exec(t, `update deployments set status = 'superseded' where app_id = $1`, f.app.ID)
	second := f.release(t, "default", "complete", 100, f.pins(t.Context(), t, "two"), nil)
	if _, _, err := f.store.AdmitAgentTriggerSchedule(t.Context(), f.app.ID, second, triageSchedule, now.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if after, _ := f.schedule(t, now); !after.Since.Equal(before.Since) {
		t.Fatalf("a deploy that keeps the schedule moved since from %s to %s", before.Since, after.Since)
	}
	trigger, err := api.NewAgentScheduleTrigger("triage", 1, "0 6 * * 1", "", "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	versions, err := agentstore.New(f.owner).ResolveDeployment(t.Context(), agentstore.DeployTarget{AccountID: f.app.AccountID, AppID: f.app.ID, Scope: "default"},
		[]agentstore.DeployedAgent{{Name: "triage", Spec: agentstore.VersionSpec{Harness: agentstore.Harness{Preset: "codex"},
			PromptTemplate: "two", TimeoutSec: 300, Triggers: []api.AgentTrigger{trigger}}}}, 10)
	if err != nil {
		t.Fatal(err)
	}
	pins, err := json.Marshal(versions)
	if err != nil {
		t.Fatal(err)
	}
	f.exec(t, `update deployments set status = 'superseded' where app_id = $1`, f.app.ID)
	third := f.release(t, "default", "complete", 100, pins, nil)
	if _, _, err := f.store.AdmitAgentTriggerSchedule(t.Context(), f.app.ID, third, triageSchedule, now.Add(6*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if after, missed := f.schedule(t, now); after.Schedule != "0 6 * * 1" || !after.Since.After(before.Since) || missed != 0 {
		t.Fatalf("new times: missed %d, schedule %+v", missed, after)
	}
	f.exec(t, `update deployments set status = 'superseded' where id = $1`, third)
}

// A rule counts the app's agents and those no app declares, and on an
// organization's app only the app's.
func TestPgAgentRunFailures(t *testing.T) {
	f := newAgentTriggerFixture(t)
	ctx := t.Context()
	now := time.Now().UTC()
	f.release(t, "default", "complete", 100, f.pins(ctx, t, "one"), nil)
	fromAPI := f.id(t, `insert into agents (account_id, name, latest_version) values ($1, 'from-api', 1) returning id`, f.app.AccountID)
	f.exec(t, `insert into agent_versions select (jsonb_populate_record(v, jsonb_build_object('agent_id', $1::text))).* from agent_versions v
		join agents a on a.id = v.agent_id where a.app_id = $2`, fromAPI, f.app.ID)
	other, err := f.store.CreateApp(ctx, state.App{AccountID: f.app.AccountID, Slug: "other-" + uuid.NewString()[:8], Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	fail := func(agent, trigger, runState string, ago time.Duration) {
		t.Helper()
		f.exec(t, `insert into agent_runs (account_id, agent_id, agent_version, trigger, state, timeout_sec, outcome_code, finished_at)
			select account_id, id, 1, $3, $4, 300, 'harness_failed', $5 from agents where account_id = $1 and name = $2`, f.app.AccountID, agent, trigger, runState, now.Add(-ago))
	}
	fail("triage", "api", "failed", time.Minute)
	fail("triage", "trigger", "out_of_memory", 2*time.Minute)
	fail("triage", "api", "timed_out", 2*time.Hour)
	fail("triage", "test", "failed", time.Minute)
	fail("triage", "dev", "failed", time.Minute)
	fail("triage", "api", "succeeded", time.Minute)
	fail("triage", "api", "cancelled", time.Minute)
	fail("from-api", "api", "failed", 3*time.Minute)
	// A try of a fan-out that failed is no failure of the run it belongs to.
	f.exec(t, `with parent as (insert into agent_runs (account_id, agent_id, agent_version, trigger, state, timeout_sec, finished_at)
			select account_id, id, 1, 'api', 'succeeded', 300, $3 from agents where account_id = $1 and name = $2 returning id),
		try as (insert into agent_runs (account_id, agent_id, agent_version, trigger, state, timeout_sec, outcome_code, finished_at)
			select account_id, id, 1, 'api', 'failed', 300, 'harness_failed', $3 from agents where account_id = $1 and name = $2 returning id),
		fanout as (insert into agent_run_fanouts (run_id, account_id, spec) select id, $1, '{}' from parent returning run_id)
		insert into agent_run_fanout_members (run_id, fanout_run_id, account_id, role, ordinal) select try.id, fanout.run_id, $1, 'candidate', 1 from try, fanout`,
		f.app.AccountID, "triage", now.Add(-time.Second))

	count := func(appID, agent string) int64 {
		t.Helper()
		n, err := f.store.CountAgentRunFailures(ctx, f.app.AccountID, appID, agent, now.Add(-time.Hour), now)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	target := func(appID, agent string) string {
		t.Helper()
		declared, err := f.store.AlertAgentTarget(ctx, f.app.AccountID, appID, agent)
		switch {
		case errors.Is(err, state.ErrNotFound):
			return "none"
		case err != nil:
			t.Fatal(err)
		case declared:
			return "declared"
		}
		return "account's"
	}
	for _, tc := range []struct {
		what, appID, agent string
		count              int64
		target             string
	}{
		{"every agent", f.app.ID, "", 3, "none"},
		{"the app's agent", f.app.ID, "triage", 2, "declared"},
		{"an agent no app declares", f.app.ID, "from-api", 1, "account's"},
		{"another app's agent", other.ID, "triage", 0, "none"},
		{"another app", other.ID, "", 1, "none"},
	} {
		if n, got := count(tc.appID, tc.agent), target(tc.appID, tc.agent); n != tc.count || got != tc.target {
			t.Errorf("%s: %d runs, target %s; want %d, %s", tc.what, n, got, tc.count, tc.target)
		}
	}
	runs, err := f.store.ListAgentRunFailures(ctx, f.app.AccountID, f.app.ID, "", now.Add(-time.Hour), now, 2)
	if err != nil || len(runs) != 2 || runs[0].AgentName != "triage" || runs[0].State != "failed" || runs[1].State != "out_of_memory" || runs[0].OutcomeCode != "harness_failed" {
		t.Fatalf("newest failures %+v %v", runs, err)
	}

	// adr: 20261222121500 amendment 5 — loops and spend count the same agents.
	f.exec(t, `insert into agent_run_loops (run_id, account_id, tool, repeats, calls, first_at, stopped_at)
		select r.id, r.account_id, t.tool, 5, 1, r.finished_at, case when t.tool = 'Bash' then now() end from agent_runs r, (values ('Bash'), ('Edit')) t(tool)
		where r.account_id = $1`, f.app.AccountID)
	f.exec(t, `insert into agent_run_ai_spend (run_id, account_id, spent_millicents, updated_at)
		select id, account_id, case when trigger = 'dev' then 7000 else 1000 end, finished_at from agent_runs where account_id = $1`, f.app.AccountID)
	for _, tc := range []struct {
		what, appID, agent string
		loops, spent       int64
	}{
		// The spend also has the test and dev runs, and both also have the
		// runs that succeeded and were cancelled, and a fan-out and its try.
		{"every agent", f.app.ID, "", 7, 15_000},
		{"an agent no app declares", f.app.ID, "from-api", 1, 1000},
		{"another app's agent", other.ID, "triage", 0, 0},
	} {
		n, err := f.store.CountAgentRunLoops(ctx, f.app.AccountID, tc.appID, tc.agent, now.Add(-time.Hour), now)
		if err != nil || n != tc.loops {
			t.Errorf("%s: %d loops %v, want %d", tc.what, n, err, tc.loops)
		}
		spend, err := f.store.AgentRunSpend(ctx, f.app.AccountID, tc.appID, tc.agent, now.Add(-time.Hour), now.Add(time.Hour), 2)
		if err != nil || spend.Millicents != tc.spent || len(spend.Runs) > 2 {
			t.Errorf("%s: spend %+v %v, want %d", tc.what, spend, err, tc.spent)
		}
		if tc.agent == "" && (len(spend.Runs) != 2 || spend.Runs[0].Trigger != "dev" || spend.Runs[0].Millicents != 7000) {
			t.Errorf("dearest runs %+v", spend.Runs)
		}
	}
	loops, err := f.store.ListAgentRunLoops(ctx, f.app.AccountID, f.app.ID, "from-api", now.Add(-time.Hour), now, 5)
	if err != nil || len(loops) != 2 || loops[0].Tool != "Bash" || !loops[0].Stopped || loops[1].Stopped || loops[0].AgentName != "from-api" {
		t.Fatalf("loops %+v %v", loops, err)
	}

	// adr: 20261222121500 amendment 8 — a run counts once, however many scores
	// it has, and neither dev nor test runs count.
	f.exec(t, `insert into agent_run_scores (run_id, account_id, name, source, rater, value)
		select r.id, r.account_id, t.name, t.source, t.rater, t.value from agent_runs r, (values ('accuracy', 'auto', '', 0.5::float8), ('accuracy', 'user', 'u1', 0.3), ('tone', 'api', '', 1)) t(name, source, rater, value)
		where r.account_id = $1`, f.app.AccountID)
	scores, err := f.store.AgentRunScoreAverage(ctx, f.app.AccountID, f.app.ID, "", "accuracy", now.Add(-time.Hour), time.Now().Add(time.Hour), 2)
	if err != nil || scores.Runs < 3 || len(scores.Lowest) != 2 || scores.Average < 0.399 || scores.Average > 0.401 || scores.Lowest[0].AgentName == "" {
		t.Fatalf("scores %+v %v", scores, err)
	}
	if one, err := f.store.AgentRunScoreAverage(ctx, f.app.AccountID, f.app.ID, "from-api", "", now.Add(-time.Hour), time.Now().Add(time.Hour), 2); err != nil || one.Runs != 1 || one.Average < 0.599 || one.Average > 0.601 {
		t.Fatalf("one agent's scores %+v %v", one, err)
	}
	if none, err := f.store.AgentRunScoreAverage(ctx, f.app.AccountID, f.app.ID, "", "accuracy", now.Add(-2*time.Hour), now.Add(-time.Hour), 2); err != nil || none.Runs != 0 {
		t.Fatalf("scores before the window %+v %v", none, err)
	}

	org := f.id(t, `insert into orgs (slug, name) values ($1, 'Team') returning id`, "team-"+uuid.NewString()[:8])
	f.exec(t, `update apps set org_id = $2 where id = $1`, f.app.ID, org)
	if n, got := count(f.app.ID, ""), target(f.app.ID, "from-api"); n != 2 || got != "none" {
		t.Errorf("an organization's app: %d runs, the creator's own agent is %s", n, got)
	}
}

// The database keeps an agent rule a production app webhook rule on gt or gte,
// and agent_name a filter of these metrics only.
func TestPgAgentAlertRule(t *testing.T) {
	f := newAgentTriggerFixture(t)
	ctx := t.Context()
	rule := pgSampleAlertRule(f.app.AccountID, f.app.ID)
	rule.Metric, rule.Comparison, rule.Threshold, rule.AgentName = state.AlertMetricAgentMissedRuns, state.AlertGte, 2, "triage"
	created, err := f.store.CreateAlertRule(ctx, rule)
	if err != nil || created.AgentName != "triage" {
		t.Fatalf("rule %+v %v", created, err)
	}
	for name, stmt := range map[string]string{
		"lt comparison":       `update alert_rules set comparison = 'lt' where id = $1::uuid`,
		"rollback action":     `update alert_rules set action = 'rollback' where id = $1::uuid`,
		"no app":              `update alert_rules set app_id = null where id = $1::uuid`,
		"not an agent name":   `update alert_rules set agent_name = 'Triage' where id = $1::uuid`,
		"another metric":      `update alert_rules set metric = 'job_failures' where id = $1::uuid`,
		"an empty agent name": `update alert_rules set agent_name = '' where id = $1::uuid`,
	} {
		_, err := f.owner.Exec(ctx, stmt, created.ID)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
			t.Errorf("%s: err = %v, want check violation", name, err)
		}
	}
	for _, want := range []string{"reporter", ""} {
		updated, err := f.store.UpdateAlertRule(ctx, created.ID, state.UpdateAlertRuleParams{AgentName: &want})
		if err != nil || updated.AgentName != want {
			t.Fatalf("agent filter %q: %+v %v", want, updated, err)
		}
	}
	renamed := "renamed"
	if updated, err := f.store.UpdateAlertRule(ctx, created.ID, state.UpdateAlertRuleParams{Name: &renamed}); err != nil || updated.AgentName != "" || updated.Name != renamed {
		t.Fatalf("rename: %+v %v", updated, err)
	}
}

func TestPgAgentScheduleHealth(t *testing.T) {
	f := newAgentTriggerFixture(t)
	ctx := t.Context()
	f.release(t, "default", "complete", 100, f.pins(ctx, t, "one"), nil)
	agent := f.id(t, `select id from agents where app_id = $1`, f.app.ID)
	now := time.Now().UTC().Truncate(time.Microsecond)
	health := func() state.AgentScheduleHealth {
		t.Helper()
		all, err := f.store.AgentScheduleHealth(ctx, []string{agent, uuid.NewString()})
		if err != nil || len(all) != 1 {
			t.Fatalf("health %+v %v", all, err)
		}
		return all[agent]
	}
	record := func(h state.AgentScheduleHealth, want bool) {
		t.Helper()
		if ok, err := f.store.RecordAgentScheduleState(ctx, h); err != nil || ok != want {
			t.Fatalf("record %s: %v %v", h.State, ok, err)
		}
	}
	// Every claim offers a text of its own; the first one's is kept.
	claim := func(h state.AgentScheduleHealth, at time.Time, want string) {
		t.Helper()
		h.Subject, h.Body = "about "+at.String(), "sent "+at.String()
		got, ok, err := f.store.ClaimAgentScheduleNotice(ctx, h, at, at.Add(time.Minute))
		if err != nil || ok != (want != "") || ok && (got.Body != want || got.Subject != strings.Replace(want, "sent", "about", 1)) {
			t.Fatalf("claim at %s: %v %v %+v, want %q", at, ok, err, got, want)
		}
	}
	finish := func(h state.AgentScheduleHealth, notice string, at time.Time) {
		t.Helper()
		if err := f.store.FinishAgentScheduleNotice(ctx, h, notice, at, at.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}

	stopped := state.AgentScheduleHealth{AgentID: agent, AccountID: f.app.AccountID, State: state.AgentSchedulesStopped, WorkflowNames: []string{triageSchedule},
		ChangedAt: now, Notice: state.AgentScheduleNoticePending, DueAt: now}
	record(stopped, true)
	record(stopped, false)
	first := "sent " + now.String()
	claim(stopped, now.Add(-time.Second), "")
	claim(stopped, now, first)
	claim(stopped, now, "")
	stopped.WorkflowNames = []string{triageSchedule, triageSchedule + "-2"}
	if err := f.store.SetStoppedAgentSchedules(ctx, stopped); err != nil || !slices.Equal(health().WorkflowNames, stopped.WorkflowNames) {
		t.Fatalf("schedules %v %+v", err, health())
	}
	finish(stopped, state.AgentScheduleNoticePending, now)
	if got := health(); got.Attempts != 1 || got.Notice != state.AgentScheduleNoticePending || !got.StoppedNoticeAt.IsZero() || !got.ChangedAt.Equal(now) || got.Body != first {
		t.Fatalf("after a failed attempt: %+v", got)
	}
	claim(stopped, now, "")
	sent := now.Add(time.Minute)
	claim(stopped, sent, first)
	finish(stopped, state.AgentScheduleNoticeSent, sent)
	if got := health(); got.Attempts != 2 || got.Notice != state.AgentScheduleNoticeSent || !got.StoppedNoticeAt.Equal(sent) || got.Subject+got.Body != "" {
		t.Fatalf("after the email: %+v", got)
	}

	working := stopped
	working.State, working.ChangedAt, working.DueAt = state.AgentSchedulesWorking, sent.Add(time.Hour), sent.Add(time.Hour)
	record(working, true)
	finish(stopped, state.AgentScheduleNoticeFailed, sent)
	if got := health(); got.State != state.AgentSchedulesWorking || got.Notice != state.AgentScheduleNoticePending || got.Attempts != 0 || !got.StoppedNoticeAt.Equal(sent) {
		t.Fatalf("a late finish changed the next email: %+v", got)
	}
	claim(stopped, working.DueAt, "")
	claim(working, working.DueAt, "sent "+working.DueAt.String())
}
