package agents_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestJudgeRollout(t *testing.T) {
	side := func(finished, failed int, spend int64) api.AgentRolloutSide {
		return api.AgentRolloutSide{Finished: finished, Failed: failed, ModelSpendMillicents: spend}
	}
	for name, tc := range map[string]struct {
		old, new      api.AgentRolloutSide
		spend         int
		state, reason string
	}{
		"nothing yet":              {old: side(50, 0, 0), state: "running"},
		"one failure is no reason": {old: side(50, 0, 0), new: side(3, 1, 0), state: "running"},
		"two failures are":         {old: side(50, 5, 0), new: side(3, 2, 0), state: "reverted", reason: "failures"},
		"no worse than the old":    {old: side(10, 5, 0), new: side(4, 2, 0), state: "running"},
		"no old runs":              {new: side(4, 2, 0), state: "reverted", reason: "failures"},
		"enough runs":              {old: side(50, 5, 0), new: side(10, 1, 0), state: "completed"},
		"failed on the last run":   {old: side(50, 5, 0), new: side(10, 2, 0), state: "reverted", reason: "failures"},
		"spend is not compared":    {old: side(50, 0, 5000), new: side(9, 0, 9000), state: "running"},
		"spend at the limit":       {old: side(50, 0, 5000), new: side(6, 0, 900), spend: 50, state: "running"},
		"spend over the limit":     {old: side(50, 0, 5000), new: side(6, 0, 901), spend: 50, state: "reverted", reason: "spend"},
		"too few runs for spend":   {old: side(50, 0, 5000), new: side(4, 0, 9000), spend: 50, state: "running"},
		"too few old runs":         {old: side(4, 0, 400), new: side(6, 0, 9000), spend: 50, state: "running"},
		"old runs were free":       {old: side(50, 0, 0), new: side(6, 0, 9000), spend: 50, state: "running"},
	} {
		t.Run(name, func(t *testing.T) {
			state, reason := agents.JudgeRollout(api.AgentRollout{Old: tc.old, New: tc.new, Settings: api.AgentRolloutSettings{Share: 20, Runs: 10, MaxSpendIncrease: tc.spend}})
			if state != tc.state || reason != tc.reason {
				t.Fatalf("got %s %q, want %s %q", state, reason, tc.state, tc.reason)
			}
		})
	}
}

// rollout is an app whose release moves its agent between versions.
type rollout struct {
	t      *testing.T
	pool   *pgxpool.Pool
	s      *agents.Store
	live   string
	lastID string
	// checks are the outcome checks every version declares.
	checks []api.AgentOutcomeCheck
}

// release puts a version of the agent live; settings are its rollout.
func (r *rollout) release(prompt string, settings *api.AgentRolloutSettings) int {
	r.t.Helper()
	d := declared(prompt)
	d[0].Spec.Rollout, d[0].Spec.OutcomeChecks = settings, r.checks
	pins, err := r.s.ResolveDeployment(context.Background(), agents.DeployTarget{AccountID: account, AppID: shopApp, Scope: "default"}, d, 10)
	if err != nil {
		r.t.Fatal(err)
	}
	if r.live != "" {
		setDeployment(r.t, r.pool, r.live, "superseded", "complete", 0)
	}
	r.live = deployment(r.t, r.pool, `{"triage":`+string(rune('0'+pins["triage"]))+`}`, "live", "complete", 100)
	return pins["triage"]
}

// runs admits n runs and counts those of a version. Every second one comes
// from the release's own trigger.
func (r *rollout) runs(n, version int) int {
	r.t.Helper()
	got := 0
	for i := range n {
		a := agents.Admission{}
		if i%2 == 1 {
			a.DeploymentID = r.live
		}
		if run := admit(r.t, r.s, a); run.AgentVersion == version {
			got, r.lastID = got+1, run.ID
		}
	}
	return got
}

// finish ends the unfinished runs of a version.
func (r *rollout) finish(version int, state, outcome string, spend int64) {
	r.t.Helper()
	ctx := context.Background()
	if _, err := r.pool.Exec(ctx, `INSERT INTO agent_run_ai_spend (run_id,account_id,spent_millicents) SELECT id,account_id,$2 FROM agent_runs WHERE agent_version=$1 AND finished_at IS NULL`, version, spend); err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.pool.Exec(ctx, `UPDATE agent_runs SET state=$2, outcome_code=nullif(nullif($3,''),'exit_code'), exit_code=CASE WHEN $3='exit_code' THEN 1 WHEN $3 IN ('outputs_unavailable','workspace') THEN 0 END, started_at=now(), finished_at=now() WHERE agent_version=$1 AND finished_at IS NULL`, version, state, outcome); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rollout) judge() []agents.DecidedRollout {
	r.t.Helper()
	if _, err := r.pool.Exec(context.Background(), `UPDATE agent_rollouts SET next_check_at=now()-interval '1 second'`); err != nil {
		r.t.Fatal(err)
	}
	decided, err := r.s.JudgeRollouts(context.Background(), time.Minute, 10)
	if err != nil {
		r.t.Fatal(err)
	}
	return decided
}

func newRollout(t *testing.T) *rollout {
	pool, s := deployFixture(t)
	r := &rollout{t: t, pool: pool, s: s}
	r.release("one", nil)
	if got := r.runs(4, 1); got != 4 {
		t.Fatalf("the first version took %d of 4 runs", got)
	}
	r.finish(1, agents.StateSucceeded, "", 1000)
	return r
}

var fifth = &api.AgentRolloutSettings{Share: 20, Runs: 5}

// adr: 20261223120000 §11 — a new version takes its share of the runs, from
// the first one on, until enough of them finished well.
func TestRolloutCompletes(t *testing.T) {
	r := newRollout(t)
	if v := r.release("two", fifth); v != 2 {
		t.Fatalf("version %d", v)
	}
	if first := admit(t, r.s, agents.Admission{}); first.AgentVersion != 2 {
		t.Fatalf("the first run got version %d", first.AgentVersion)
	}
	if got := r.runs(19, 2); got != 3 {
		t.Fatalf("version 2 took %d of the next 19 runs, want 3", got)
	}
	if run := admit(t, r.s, agents.Admission{Version: 1}); run.AgentVersion != 1 {
		t.Fatal("a run that names its version did not get it")
	}
	r.finish(2, agents.StateSucceeded, "", 1000)
	if decided := r.judge(); len(decided) != 0 {
		t.Fatalf("decided after 4 runs: %+v", decided)
	}
	if got := r.runs(5, 2); got != 1 {
		t.Fatalf("version 2 took %d of 5 runs", got)
	}
	r.finish(2, agents.StateSucceeded, "", 1000)
	decided := r.judge()
	if len(decided) != 1 || decided[0].State != api.AgentRolloutCompleted || decided[0].New.Finished != 5 || decided[0].Agent != "triage" {
		t.Fatalf("decided %+v", decided)
	}
	if got := r.runs(3, 2); got != 3 {
		t.Fatalf("a completed version took %d of 3 runs", got)
	}
	// Rolling the app back returns every run at once, and forward too.
	r.release("one", nil)
	if got := r.runs(3, 1); got != 3 {
		t.Fatalf("a rollback left %d of 3 runs on version 1", got)
	}
	r.release("two", fifth)
	if got := r.runs(3, 2); got != 3 {
		t.Fatalf("a version that took all runs before took %d of 3", got)
	}
}

// A version that fails more gives its runs back, stays back when the app is
// deployed again, and tells the account once.
func TestRolloutGoesBack(t *testing.T) {
	r := newRollout(t)
	ctx := context.Background()
	r.release("two", fifth)
	r.runs(6, 2)
	r.finish(2, agents.StateFailed, "lease_lost", 0)
	r.runs(6, 2)
	r.finish(2, agents.StateFailed, "image_unavailable", 0)
	for _, outcome := range []string{"outputs_unavailable", "workspace"} {
		r.runs(6, 2)
		r.finish(2, agents.StateFailed, outcome, 0)
	}
	r.finish(1, agents.StateSucceeded, "", 1000)
	if decided := r.judge(); len(decided) != 0 {
		t.Fatalf("failures of the platform decided it: %+v", decided)
	}
	r.runs(6, 2)
	r.finish(2, agents.StateTimedOut, "", 0)
	if decided := r.judge(); len(decided) != 0 {
		t.Fatalf("one failure decided it: %+v", decided)
	}
	r.runs(5, 2)
	r.finish(2, agents.StateFailed, "exit_code", 0)
	decided := r.judge()
	if len(decided) != 1 || decided[0].State != api.AgentRolloutReverted || decided[0].Reason != api.AgentRolloutReasonFailures {
		t.Fatalf("decided %+v", decided)
	}
	if got := r.runs(3, 1); got != 3 {
		t.Fatalf("the old version took %d of 3 runs", got)
	}
	r.release("two", fifth)
	if got := r.runs(3, 1); got != 3 {
		t.Fatalf("deploying the same version again moved %d of 3 runs", 3-got)
	}
	notices, err := r.s.ClaimRolloutNotices(ctx, 10, time.Minute)
	if err != nil || len(notices) != 1 || notices[0].App != "shop" || notices[0].Agent != "triage" || notices[0].Old.Version != 1 || notices[0].New.Failed != 2 || notices[0].Attempts != 1 {
		t.Fatalf("notices %+v, %v", notices, err)
	}
	if again, err := r.s.ClaimRolloutNotices(ctx, 10, time.Minute); err != nil || len(again) != 0 {
		t.Fatalf("a second worker got %+v, %v", again, err)
	}
	if err := r.s.FinishRolloutNotice(ctx, notices[0].ID); err != nil {
		t.Fatal(err)
	}
	if got, err := r.s.Rollout(ctx, account, "triage"); err != nil || got.State != api.AgentRolloutReverted || got.New.Failed != 2 {
		t.Fatalf("rollout %+v, %v", got, err)
	}
	// A person may use it anyway; a changed version starts over.
	got, err := r.s.ChangeRollout(ctx, account, "triage", api.AgentRolloutPromote)
	if err != nil || got.State != api.AgentRolloutCompleted || got.Reason != api.AgentRolloutReasonPerson || r.runs(3, 2) != 3 {
		t.Fatalf("promoted %+v, %v", got, err)
	}
	if v := r.release("three", fifth); v != 3 || r.runs(5, 3) != 1 {
		t.Fatalf("version %d did not roll out", v)
	}
}

func TestRolloutByAPerson(t *testing.T) {
	r := newRollout(t)
	ctx := context.Background()
	if _, err := r.s.Rollout(ctx, account, "triage"); !errors.Is(err, agents.ErrNoRollout) {
		t.Fatalf("an agent without a rollout: %v", err)
	}
	r.release("two", fifth)
	r.runs(2, 2)
	if _, err := r.s.ChangeRollout(ctx, other, "triage", api.AgentRolloutPromote); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account: %v", err)
	}
	got, err := r.s.ChangeRollout(ctx, account, "triage", api.AgentRolloutRollback)
	if err != nil || got.State != api.AgentRolloutReverted || got.Reason != api.AgentRolloutReasonPerson || r.runs(3, 1) != 3 {
		t.Fatalf("rolled back %+v, %v", got, err)
	}
	if notices, err := r.s.ClaimRolloutNotices(ctx, 10, time.Minute); err != nil || len(notices) != 0 {
		t.Fatalf("a person's own rollback was announced: %+v, %v", notices, err)
	}
	if _, err := r.s.ChangeRollout(ctx, account, "triage", api.AgentRolloutRollback); !errors.Is(err, agents.ErrNoRollout) {
		t.Fatalf("rolling back twice: %v", err)
	}
}

// A rollout ends with the release it belongs to, whatever its runs did.
func TestRolloutEndsWithTheRelease(t *testing.T) {
	r := newRollout(t)
	r.release("two", fifth)
	r.runs(12, 2)
	r.finish(2, agents.StateFailed, "exit_code", 0)
	r.release("one", nil)
	if decided := r.judge(); len(decided) != 0 {
		t.Fatalf("a version that is no longer released was judged: %+v", decided)
	}
	if got := r.runs(3, 1); got != 3 {
		t.Fatalf("version 1 took %d of 3 runs", got)
	}
	got, err := r.s.Rollout(context.Background(), account, "triage")
	if err != nil || got.State != api.AgentRolloutSuperseded {
		t.Fatalf("rollout %+v, %v", got, err)
	}
	if _, err := r.s.ChangeRollout(context.Background(), account, "triage", api.AgentRolloutPromote); !errors.Is(err, agents.ErrNoRollout) {
		t.Fatalf("promoting an ended rollout: %v", err)
	}
}

// Showing or saving an offer takes no run of a rollout, and shows the most
// that either version can cost.
func TestOffersDuringARollout(t *testing.T) {
	r := newRollout(t)
	ctx := context.Background()
	d := declared("two")
	d[0].Spec.Rollout, d[0].Spec.TimeoutSec = fifth, 60
	pins, err := r.s.ResolveDeployment(ctx, agents.DeployTarget{AccountID: account, AppID: shopApp, Scope: "default"}, d, 10)
	if err != nil {
		t.Fatal(err)
	}
	setDeployment(t, r.pool, r.live, "superseded", "complete", 0)
	r.live = deployment(t, r.pool, `{"triage":2}`, "live", "complete", 100)
	if pins["triage"] != 2 {
		t.Fatalf("version %d", pins["triage"])
	}
	usage := agents.OfferSpec{Title: "Triage", PricingModel: api.AgentPricingUsage, ComputeMillicentsPerGBHour: 100_000}
	saved, version, err := r.s.PutOffer(ctx, account, "triage", usage, 5)
	if err != nil || version.Version != 2 || saved.MaxRunMillicents == nil {
		t.Fatalf("offer %+v of version %d, %v", saved, version.Version, err)
	}
	var plan string
	if err := r.pool.QueryRow(ctx, `SELECT plan FROM accounts WHERE id = $1`, account).Scan(&plan); err != nil {
		t.Fatal(err)
	}
	next := agents.MaxRunMillicents(usage, version, api.Plan(plan))
	version.TimeoutSec = spec().TimeoutSec
	old := agents.MaxRunMillicents(usage, version, api.Plan(plan))
	if old <= next || *saved.MaxRunMillicents != old {
		t.Fatalf("shows at most %d, want the old version's %d, not %d", *saved.MaxRunMillicents, old, next)
	}
	if first := admit(t, r.s, agents.Admission{}); first.AgentVersion != 2 {
		t.Fatalf("the first run got version %d", first.AgentVersion)
	}
	for range 5 {
		if list, err := r.s.Offers(ctx, account); err != nil || len(list) != 1 || list[0].MaxRunMillicents == nil || *list[0].MaxRunMillicents != old {
			t.Fatalf("offers %+v, %v", list, err)
		}
	}
	if got := r.runs(4, 2); got != 0 {
		t.Fatalf("version 2 took %d of the next 4 runs", got)
	}
	if _, err := r.s.ChangeRollout(ctx, account, "triage", api.AgentRolloutPromote); err != nil {
		t.Fatal(err)
	}
	if got, err := r.s.Offer(ctx, account, "triage"); err != nil || got.MaxRunMillicents == nil || *got.MaxRunMillicents != next {
		t.Fatalf("after the rollout: %+v, %v; want %d", got, err, next)
	}
}

// finishRun ends one run.
func (r *rollout) finishRun(id, state string) {
	r.t.Helper()
	if _, err := r.pool.Exec(context.Background(), `UPDATE agent_runs SET state=$2, exit_code=1, started_at=now(), finished_at=now() WHERE id=$1`, id, state); err != nil {
		r.t.Fatal(err)
	}
}

// Runs whose caller chose the version decide nothing.
func TestRolloutIgnoresNamedVersions(t *testing.T) {
	r := newRollout(t)
	r.release("two", fifth)
	r.runs(1, 2)
	for range 6 {
		r.finishRun(admit(t, r.s, agents.Admission{Version: 2}).ID, agents.StateFailed)
	}
	if decided := r.judge(); len(decided) != 0 {
		t.Fatalf("runs that name the version decided it: %+v", decided)
	}
	if got, err := r.s.Rollout(context.Background(), account, "triage"); err != nil || got.New.Finished != 0 || got.Old.Finished != 4 {
		t.Fatalf("rollout %+v, %v", got, err)
	}
}

// An agent that ran before rollouts existed goes back to the version it ran.
func TestRolloutOfAnAgentWithHistory(t *testing.T) {
	r := newRollout(t)
	if _, err := r.pool.Exec(context.Background(), `DELETE FROM agent_rollouts`); err != nil {
		t.Fatal(err)
	}
	r.release("two", fifth)
	// A run of another version by name is not the history.
	r.finishRun(admit(t, r.s, agents.Admission{Version: 2}).ID, agents.StateSucceeded)
	if got := r.runs(10, 2); got != 2 {
		t.Fatalf("version 2 took %d of 10 runs, want 2", got)
	}
	r.finish(2, agents.StateFailed, "exit_code", 0)
	if decided := r.judge(); len(decided) != 1 || decided[0].State != api.AgentRolloutReverted || decided[0].Old.Version != 1 {
		t.Fatalf("decided %+v", decided)
	}
	if got := r.runs(3, 1); got != 3 {
		t.Fatalf("version 1 took %d of 3 runs", got)
	}
}

// A deployment of another environment runs the version it pins, also when
// production rolls the same one out.
func TestRolloutLeavesOtherEnvironmentsAlone(t *testing.T) {
	r := newRollout(t)
	r.release("two", fifth)
	staging := deployment(t, r.pool, `{"triage":2}`, "live", "complete", 100)
	if _, err := r.pool.Exec(context.Background(), `UPDATE deployments SET scope='staging' WHERE id=$1`, staging); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		run := admit(t, r.s, agents.Admission{DeploymentID: staging})
		if run.AgentVersion != 2 {
			t.Fatalf("staging got version %d", run.AgentVersion)
		}
		r.finishRun(run.ID, agents.StateFailed)
	}
	if _, err := r.s.Rollout(context.Background(), account, "triage"); !errors.Is(err, agents.ErrNoRollout) {
		t.Fatalf("staging started production's rollout: %v", err)
	}
	if got := r.runs(5, 2); got != 1 {
		t.Fatalf("version 2 took %d of 5 production runs", got)
	}
	if decided := r.judge(); len(decided) != 0 {
		t.Fatalf("staging decided it: %+v", decided)
	}
}

// A run that one version refuses gets the other, whichever refuses it, and
// a refusal by both is the run's answer.
func TestRolloutWhenAVersionRefusesTheRun(t *testing.T) {
	r := newRollout(t)
	ctx := context.Background()
	d := declared("two")
	d[0].Spec.Rollout, d[0].Spec.TimeoutSec = fifth, 900
	if _, err := r.s.ResolveDeployment(ctx, agents.DeployTarget{AccountID: account, AppID: shopApp, Scope: "default"}, d, 10); err != nil {
		t.Fatal(err)
	}
	setDeployment(t, r.pool, r.live, "superseded", "complete", 0)
	r.live = deployment(t, r.pool, `{"triage":2}`, "live", "complete", 100)
	short := roomy
	short.TimeoutMaxSec = 600
	for i := range 3 {
		if run := admit(t, r.s, agents.Admission{Limits: short}); run.AgentVersion != 1 {
			t.Fatalf("run %d got version %d, which refuses it", i, run.AgentVersion)
		}
	}
	counts := func() (admitted, taken int) {
		t.Helper()
		if err := r.pool.QueryRow(ctx, `SELECT runs_admitted, runs_new FROM agent_rollouts WHERE state='running'`).Scan(&admitted, &taken); err != nil {
			t.Fatal(err)
		}
		return admitted, taken
	}
	if admitted, taken := counts(); admitted != 3 || taken != 0 {
		t.Fatalf("counted %d runs, %d of them on version 2", admitted, taken)
	}
	if run := admit(t, r.s, agents.Admission{}); run.AgentVersion != 2 {
		t.Fatalf("a run version 2 takes got version %d", run.AgentVersion)
	}
	short.TimeoutMaxSec = 60
	var limit *agents.LimitError
	if _, _, err := r.s.AdmitRun(ctx, agents.Admission{AccountID: account, Agent: "triage", Trigger: "api", Limits: short}); !errors.As(err, &limit) || limit.Observed != 300 {
		t.Fatalf("both versions refuse the run: %v", err)
	}
	if admitted, taken := counts(); admitted != 4 || taken != 1 {
		t.Fatalf("counted %d runs, %d of them on version 2", admitted, taken)
	}
}

// Every version a run can get must be one the offer can sell.
func TestOfferChecksBothVersions(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	r := &rollout{t: t, pool: pool, s: s}
	d := declared("one")
	d[0].Spec.Harness.Preset = api.AgentPresetClaudeCode
	if _, err := s.ResolveDeployment(ctx, agents.DeployTarget{AccountID: account, AppID: shopApp, Scope: "default"}, d, 10); err != nil {
		t.Fatal(err)
	}
	r.live = deployment(t, pool, `{"triage":1}`, "live", "complete", 100)
	r.runs(1, 1)
	r.release("two", fifth)
	offer := agents.OfferSpec{Title: "Triage", PricingModel: api.AgentPricingUsage}
	if _, _, err := s.PutOffer(ctx, account, "triage", offer, 5); !errors.Is(err, agents.ErrPresetNotOfferable) {
		t.Fatalf("offered while the old version still takes runs: %v", err)
	}
	r.runs(1, 2)
	if _, err := s.ChangeRollout(ctx, account, "triage", api.AgentRolloutPromote); err != nil {
		t.Fatal(err)
	}
	if _, version, err := s.PutOffer(ctx, account, "triage", offer, 5); err != nil || version.Version != 2 {
		t.Fatalf("after the rollout: version %d, %v", version.Version, err)
	}
}

// A replay starts tainted when the past run did, also by its pull request.
func TestPullRequestRunInputUntrusted(t *testing.T) {
	r := newRollout(t)
	ctx := context.Background()
	id := admit(t, r.s, agents.Admission{}).ID
	for _, step := range []struct {
		sql  string
		want bool
	}{{"", false}, {`UPDATE agent_runs SET github_repository='acme/shop', github_number=7, github_installation_id=1 WHERE id=$1`, true},
		{`UPDATE agent_runs SET github_repository=NULL, github_number=NULL, github_installation_id=NULL, input_untrusted=true WHERE id=$1`, true}} {
		if step.sql != "" {
			exec(t, r.pool, step.sql, id)
		}
		if got, err := r.s.RunInputUntrusted(ctx, account, id); err != nil || got != step.want {
			t.Fatalf("%q: %v, %v", step.sql, got, err)
		}
	}
}

// Moving a conversation is no run: the rollout does not count it, and "the
// version of a new conversation" is the one most of them get.
func TestRolloutIgnoresMovedConversations(t *testing.T) {
	r := newRollout(t)
	ctx := context.Background()
	limits := agents.ConversationLimits{Open: 50, Runs: roomy}
	conv, _, err := r.s.StartConversation(ctx, agents.NewConversation{AccountID: account, Agent: "triage", Limits: limits})
	if err != nil {
		t.Fatal(err)
	}
	r.release("two", fifth)
	r.runs(1, 2) // starts the rollout
	counts := func() (admitted, taken int) {
		t.Helper()
		if err := r.pool.QueryRow(ctx, `SELECT runs_admitted, runs_new FROM agent_rollouts WHERE state='running'`).Scan(&admitted, &taken); err != nil {
			t.Fatal(err)
		}
		return admitted, taken
	}
	admitted, taken := counts()
	for i, step := range []struct{ to, want int }{{0, 1}, {2, 2}, {0, 2}, {1, 1}, {0, 1}} {
		got, err := r.s.UpdateConversation(ctx, account, conv.ID, agents.ConversationUpdate{Version: &step.to, Limits: limits})
		if err != nil || got.AgentVersion != step.want {
			t.Fatalf("move %d to %d: version %d, %v", i, step.to, got.AgentVersion, err)
		}
	}
	if a, n := counts(); a != admitted || n != taken {
		t.Fatalf("the moves changed the counts from %d, %d to %d, %d", admitted, taken, a, n)
	}
	if _, err := r.s.ChangeRollout(ctx, account, "triage", api.AgentRolloutPromote); err != nil {
		t.Fatal(err)
	}
	latest := 0
	if got, err := r.s.UpdateConversation(ctx, account, conv.ID, agents.ConversationUpdate{Version: &latest, Limits: limits}); err != nil || got.AgentVersion != 2 {
		t.Fatalf("after the rollout: version %d, %v", got.AgentVersion, err)
	}
}

// A conversation counts as one run: its first turn is compared, and a version
// that refuses it leaves it to the other one.
func TestRolloutOfConversations(t *testing.T) {
	r := newRollout(t)
	ctx := context.Background()
	start := func(version int, limits agents.AdmitLimits) agents.Conversation {
		t.Helper()
		c, _, err := r.s.StartConversation(ctx, agents.NewConversation{AccountID: account, Agent: "triage", Version: version,
			Message: &agents.NewMessage{Content: "hi"}, Limits: agents.ConversationLimits{Open: 50, Runs: limits}})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	d := declared("two")
	d[0].Spec.Rollout, d[0].Spec.TimeoutSec = fifth, 900
	if _, err := r.s.ResolveDeployment(ctx, agents.DeployTarget{AccountID: account, AppID: shopApp, Scope: "default"}, d, 10); err != nil {
		t.Fatal(err)
	}
	setDeployment(t, r.pool, r.live, "superseded", "complete", 0)
	r.live = deployment(t, r.pool, `{"triage":2}`, "live", "complete", 100)
	short := roomy
	short.TimeoutMaxSec = 600
	if c := start(0, short); c.AgentVersion != 1 {
		t.Fatalf("a conversation version 2 refuses got version %d", c.AgentVersion)
	}
	first := start(0, roomy)
	if named := start(2, roomy); first.AgentVersion != 2 || named.AgentVersion != 2 {
		t.Fatalf("versions %d, %d", first.AgentVersion, named.AgentVersion)
	}
	r.finish(2, agents.StateSucceeded, "", 1000)
	if _, _, err := r.s.SendMessage(ctx, account, first.ID, agents.NewMessage{Content: "more"}, agents.ConversationLimits{Open: 50, Runs: roomy}); err != nil {
		t.Fatal(err)
	}
	r.finish(2, agents.StateSucceeded, "", 1000)
	got, err := r.s.Rollout(ctx, account, "triage")
	if err != nil || got.New.Finished != 1 {
		t.Fatalf("compared %d runs of version 2, want the first turn only; %v", got.New.Finished, err)
	}
}

// adr: 20261222121500 amendment 8 — the average of a criterion sends a version
// back only when it fell by more than the limit on enough runs of both sides.
func TestJudgeRolloutScores(t *testing.T) {
	score := func(runs int, average float64) []api.AgentRolloutScore {
		return []api.AgentRolloutScore{{Name: "accuracy", Runs: runs, Average: average}, {Name: "tone", Runs: 20, Average: 0.5}}
	}
	for name, tc := range map[string]struct {
		old, new []api.AgentRolloutScore
		drop     int
		state    string
	}{
		"fell too far":            {score(5, 0.8), score(5, 0.69), 10, "reverted"},
		"fell by the limit":       {score(5, 0.8), score(5, 0.7), 10, "completed"},
		"rose":                    {score(5, 0.5), score(5, 0.9), 10, "completed"},
		"few new graded runs":     {score(5, 0.8), score(4, 0.1), 10, "completed"},
		"few old graded runs":     {score(4, 0.8), score(5, 0.1), 10, "completed"},
		"scores are not compared": {score(5, 0.8), score(5, 0.1), 0, "completed"},
		"no scores":               {nil, nil, 10, "completed"},
	} {
		r := api.AgentRollout{Settings: api.AgentRolloutSettings{Share: 20, Runs: 10, MaxScoreDrop: tc.drop},
			Old: api.AgentRolloutSide{Finished: 10, Scores: tc.old}, New: api.AgentRolloutSide{Finished: 10, Scores: tc.new}}
		state, reason := agents.JudgeRollout(r)
		if state != tc.state || (reason == api.AgentRolloutReasonScore) != (state == "reverted") {
			t.Errorf("%s: %s %q", name, state, reason)
		}
	}
}

// Every run of both versions is queued for the new version's scoring while it
// rolls out, and the last grades decide before it takes all runs.
func TestRolloutScores(t *testing.T) {
	r := newRollout(t)
	ctx := context.Background()
	r.release("two", &api.AgentRolloutSettings{Share: 50, Runs: 5, MaxScoreDrop: 10})
	if _, err := r.pool.Exec(ctx, `UPDATE agent_versions SET scoring='{"sample":0}' WHERE version=2`); err != nil {
		t.Fatal(err)
	}
	r.runs(10, 2)
	fixed := admit(t, r.s, agents.Admission{Version: 1})
	// End them as the store does, so that they are queued.
	rows, err := r.pool.Query(ctx, `SELECT id::text FROM agent_runs WHERE finished_at IS NULL`)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if _, err := r.pool.Exec(ctx, `UPDATE agent_runs SET state='running', started_at=now(), running_at=now(), lease_token='00000000-0000-4000-8000-000000000001', lease_expires_at=now()+interval '1 minute' WHERE id=$1`, id); err != nil {
			t.Fatal(err)
		}
		if err := r.s.FinishRun(ctx, account, id, "00000000-0000-4000-8000-000000000001", agents.Finish{State: agents.StateSucceeded}); err != nil {
			t.Fatal(err)
		}
	}
	var queued, byNew int
	if err := r.pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE rubric_version=2 AND run_id<>$1) FROM agent_run_gradings`, fixed.ID).Scan(&queued, &byNew); err != nil || queued != 10 || byNew != 10 {
		t.Fatalf("%d runs queued, %d for the new rubric: %v", queued, byNew, err)
	}
	if decided := r.judge(); len(decided) != 0 {
		t.Fatalf("decided before the grades: %+v", decided)
	}
	if _, err := r.pool.Exec(ctx, `INSERT INTO agent_run_scores (run_id,account_id,name,source,value)
		SELECT id,account_id,'accuracy','auto',CASE WHEN agent_version=2 THEN 0.6 ELSE 0.8 END FROM agent_runs WHERE id IN (SELECT run_id FROM agent_run_gradings)`); err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(ctx, `UPDATE agent_run_gradings SET state='done', finished_at=now()`); err != nil {
		t.Fatal(err)
	}
	decided := r.judge()
	if len(decided) != 1 || decided[0].State != api.AgentRolloutReverted || decided[0].Reason != api.AgentRolloutReasonScore || len(decided[0].Old.Scores) != 1 || decided[0].Old.Scores[0].Runs != 5 {
		t.Fatalf("decided %+v", decided)
	}
	notices, err := r.s.ClaimRolloutNotices(ctx, 5, time.Minute)
	if err != nil || len(notices) != 1 || notices[0].Settings.MaxScoreDrop != 10 || len(notices[0].New.Scores) != 1 {
		t.Fatalf("notices %+v %v", notices, err)
	}
}

// Runs that end while the last grades are due do not hold the rollout up, and
// neither does a grade that never comes.
func TestRolloutWaitsOnlyForTheGradesItNeeds(t *testing.T) {
	for name, settled := range map[string]string{"graded": `UPDATE agent_run_gradings SET state='done', finished_at=now()`,
		"never graded": `UPDATE agent_rollouts SET settling_since=settling_since-interval '2 hours'`} {
		t.Run(name, func(t *testing.T) {
			r := newRollout(t)
			exec := func(sql string) {
				t.Helper()
				if _, err := r.pool.Exec(context.Background(), sql); err != nil {
					t.Fatal(err)
				}
			}
			const queue = `INSERT INTO agent_run_gradings (run_id,account_id,agent_id,rubric_version) SELECT id,account_id,agent_id,2 FROM agent_runs ON CONFLICT DO NOTHING`
			r.release("two", &api.AgentRolloutSettings{Share: 50, Runs: 5, MaxScoreDrop: 10})
			r.runs(10, 2)
			r.finish(1, agents.StateSucceeded, "", 0)
			r.finish(2, agents.StateSucceeded, "", 0)
			exec(queue)
			if decided := r.judge(); len(decided) != 0 {
				t.Fatalf("decided before the grades: %+v", decided)
			}
			exec(settled)
			r.runs(4, 2)
			r.finish(1, agents.StateSucceeded, "", 0)
			r.finish(2, agents.StateSucceeded, "", 0)
			exec(queue)
			if decided := r.judge(); len(decided) != 1 || decided[0].State != api.AgentRolloutCompleted {
				t.Fatalf("later runs hold the rollout up: %+v", decided)
			}
		})
	}
}
