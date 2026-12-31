// adr: 20261225110748
package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

func rowCheck(name string, params ...string) api.AgentOutcomeCheck {
	one := 1
	query := "SELECT 1 FROM invoices WHERE run_id = $1"
	if len(params) == 0 {
		query = "SELECT 1 FROM invoices"
	}
	return api.AgentOutcomeCheck{Name: name, WithinSec: 60, SQL: &api.AgentOutcomeSQLCheck{Database: "main", Query: query, Params: params,
		Expect: api.AgentOutcomeSQLExpect{Rows: &one}}}
}

func advisory(c api.AgentOutcomeCheck) api.AgentOutcomeCheck {
	c.Advisory = true
	return c
}

// checkFixture is deliveryFixture whose reviewer declares checks.
func checkFixture(t *testing.T, checks ...api.AgentOutcomeCheck) (*pgxpool.Pool, *agents.Store) {
	t.Helper()
	pool, s := deliveryFixture(t)
	version := spec()
	version.Deliveries = []agents.Delivery{{Type: api.AgentDeliveryGitHubComment}}
	version.OutcomeChecks = checks
	if _, v, err := s.AddVersion(context.Background(), account, "reviewer", version, 10); err != nil || len(v.OutcomeChecks) != len(checks) {
		t.Fatalf("version %+v %v", v, err)
	}
	return pool, s
}

// finished drives an admitted run to a successful end with its checks on.
func finished(t *testing.T, s *agents.Store, run agents.Run, checksOn bool) agents.Run {
	t.Helper()
	ctx := context.Background()
	token := "tok-" + run.ID
	if claim, found, err := s.ClaimRun(ctx, "agentd-1", token, ttl, maxLive(100)); err != nil || !found || claim.RunID != run.ID {
		t.Fatalf("claim %+v %v %v", claim, found, err)
	}
	if err := s.MarkRunning(ctx, run.ID, token, "agents-1", "agent-x", 1000); err != nil {
		t.Fatal(err)
	}
	exit := 0
	if err := s.FinishRun(ctx, account, run.ID, token, agents.Finish{State: agents.StateSucceeded, ExitCode: &exit,
		Result: json.RawMessage(`{"comment":"Done.","id":"inv-7"}`), OutcomeChecks: checksOn}); err != nil {
		t.Fatal(err)
	}
	return runState(t, s, run.ID)
}

func verify(t *testing.T, s *agents.Store) agents.Run {
	t.Helper()
	return finished(t, s, admit(t, s, agents.Admission{Agent: "reviewer", GitHub: pr7}), true)
}

var allKinds = []string{api.AgentOutcomeCheckSQL, api.AgentOutcomeCheckObject, api.AgentOutcomeCheckHTTP}

func claimChecks(t *testing.T, s *agents.Store, limit, perAccount int) []agents.OutcomeCheckClaim {
	t.Helper()
	claims, err := s.ClaimOutcomeChecks(context.Background(), uuid.NewString(), time.Minute, allKinds, limit, perAccount)
	if err != nil {
		t.Fatal(err)
	}
	return claims
}

func endTry(t *testing.T, s *agents.Store, c agents.OutcomeCheckClaim, v agents.OutcomeCheckVerdict) {
	t.Helper()
	if err := s.EndOutcomeCheckTry(context.Background(), c, v); err != nil {
		t.Fatal(err)
	}
}

func settle(t *testing.T, s *agents.Store) []agents.VerifiedRun {
	t.Helper()
	moved, err := s.SettleVerifyingRuns(context.Background(), 100, false)
	if err != nil {
		t.Fatal(err)
	}
	return moved
}

func checksOf(t *testing.T, s *agents.Store, runID string) []api.AgentRunOutcomeCheck {
	t.Helper()
	checks, err := s.RunOutcomeChecks(context.Background(), account, runID)
	if err != nil {
		t.Fatal(err)
	}
	return checks
}

func count(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) (n int) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

const deliveriesOfRun = `SELECT count(*) FROM agent_deliveries WHERE run_id = $1`

var (
	holds  = agents.OutcomeCheckVerdict{State: api.AgentOutcomeCheckPassed}
	broken = agents.OutcomeCheckVerdict{State: api.AgentOutcomeCheckFailed, Code: api.AgentOutcomeCodeNotMet, Message: "query returned 0 rows, expected 1"}
	down   = agents.OutcomeCheckVerdict{State: api.AgentOutcomeCheckPending, Code: api.AgentOutcomeCodeUnavailable, Message: "the database is not ready"}
)

// Nothing is delivered, and nobody is told, before every required check holds.
func TestVerifiedRunDelivers(t *testing.T) {
	pool, s := checkFixture(t, advisory(rowCheck("nice")), rowCheck("written", "{{run.id}}/{{result.id}}"))
	run := verify(t, s)
	if run.State != agents.StateVerifying || run.CheckStatus != api.AgentOutcomeCheckPending || run.FinishedAt != nil {
		t.Fatalf("after the agent: %+v", run)
	}
	if moved := settle(t, s); len(moved) != 0 {
		t.Fatalf("moved with an open check: %+v", moved)
	}
	if n := count(t, pool, deliveriesOfRun, run.ID); n != 0 || len(announced(t, pool, run.ID)) != 0 {
		t.Fatalf("%d deliveries before the check held", n)
	}
	claims := claimChecks(t, s, 10, 10)
	if len(claims) != 1 || claims[0].Check.Name != "written" || !slices.Equal(claims[0].Params, []string{run.ID + "/inv-7"}) ||
		claims[0].Check.SQL.Database != "main" || claims[0].LastTry || claims[0].Attempt != 1 || claims[0].AccountID != account {
		t.Fatalf("claims %+v; one database answers one check at a time, the ones the run waits for first", claims)
	}
	endTry(t, s, claims[0], holds)
	if n := count(t, pool, `SELECT count(*) FROM agent_run_outcome_checks WHERE name='written' AND params IS NOT NULL`); n != 0 {
		t.Fatal("an ended check keeps the run's values")
	}
	if moved := settle(t, s); len(moved) != 1 || moved[0] != (agents.VerifiedRun{ID: run.ID, State: agents.StateDelivering}) {
		t.Fatalf("moved %+v", moved)
	}
	if n := count(t, pool, deliveriesOfRun, run.ID); n != 1 {
		t.Fatalf("%d deliveries", n)
	}
	if c := claimOne(t, s); c.RunID != run.ID || c.Body != "Done." {
		t.Fatalf("delivery %+v", c)
	}
	if moved := settle(t, s); len(moved) != 0 {
		t.Fatalf("left verifying twice: %+v", moved)
	}
	if got := runState(t, s, run.ID); got.CheckStatus != api.AgentOutcomeCheckPassed {
		t.Fatalf("status %q", got.CheckStatus)
	}
	// The advisory check goes on after the run has moved.
	if late := claimChecks(t, s, 10, 10); len(late) != 1 || late[0].Check.Name != "nice" {
		t.Fatalf("advisory claims %+v", late)
	}
}

func TestUnmetCheckFailsTheRun(t *testing.T) {
	pool, s := checkFixture(t, rowCheck("written"), rowCheck("sent"))
	run := verify(t, s)
	endTry(t, s, claimChecks(t, s, 1, 10)[0], broken)
	if moved := settle(t, s); len(moved) != 0 {
		t.Fatalf("moved with an open check: %+v", moved)
	}
	next := claimChecks(t, s, 1, 10)[0]
	endTry(t, s, next, holds)
	if moved := settle(t, s); len(moved) != 1 || moved[0].OutcomeCode != api.AgentOutcomeCheckFailedCode {
		t.Fatalf("moved %+v", moved)
	}
	got := runState(t, s, run.ID)
	if got.State != agents.StateFailed || got.OutcomeCode != "outcome_check_failed" || got.OutcomeMessage != "written: query returned 0 rows, expected 1" ||
		got.FinishedAt == nil || got.CheckStatus != api.AgentOutcomeCheckFailed {
		t.Fatalf("run %+v", got)
	}
	if n := count(t, pool, deliveriesOfRun, run.ID); n != 0 {
		t.Fatalf("%d deliveries of a failed run", n)
	}
	told := announced(t, pool, run.ID)
	if len(told) != 1 || told[0].State != agents.StateFailed || len(told[0].OutcomeChecks) != 2 || told[0].OutcomeChecks[0].State != api.AgentOutcomeCheckFailed {
		t.Fatalf("announced %+v", told)
	}
	// What the agent claimed stays readable.
	if out, err := s.RunOutputs(context.Background(), account, run.ID); err != nil || !strings.Contains(string(out.Result), "inv-7") {
		t.Fatalf("outputs %+v %v", out, err)
	}
}

// An unmet check is tried again until its time is up, and then once more.
func TestCheckIsRetriedUntilItsTimeIsUp(t *testing.T) {
	pool, s := checkFixture(t, rowCheck("written"))
	run := verify(t, s)
	retry := agents.OutcomeCheckVerdict{State: api.AgentOutcomeCheckPending, Code: api.AgentOutcomeCodeNotMet, Message: "none", Retry: time.Hour}
	endTry(t, s, claimChecks(t, s, 1, 1)[0], retry)
	if n := count(t, pool, `SELECT count(*) FROM agent_run_outcome_checks WHERE next_attempt_at = deadline_at`); n != 1 {
		t.Fatal("the next try is not at the deadline")
	}
	if early := claimChecks(t, s, 1, 1); len(early) != 0 {
		t.Fatalf("claimed before its time: %+v", early)
	}
	elapse(t, pool, "61 seconds")
	last := claimChecks(t, s, 1, 1)
	if len(last) != 1 || !last[0].LastTry || last[0].Attempt != 2 {
		t.Fatalf("last try %+v", last)
	}
	endTry(t, s, last[0], broken)
	settle(t, s)
	if got := runState(t, s, run.ID); got.OutcomeCode != "outcome_check_failed" {
		t.Fatalf("run %+v", got)
	}
}

// elapse moves every open check's times into the past.
func elapse(t *testing.T, pool *pgxpool.Pool, d string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `UPDATE agent_run_outcome_checks SET created_at=created_at-$1::text::interval,
		next_attempt_at=next_attempt_at-$1::text::interval, deadline_at=deadline_at-$1::text::interval, give_up_at=give_up_at-$1::text::interval,
		lease_expires_at=lease_expires_at-$1::text::interval WHERE state='pending'`, d); err != nil {
		t.Fatal(err)
	}
}

// A check nobody could run ends the run with a code of its own, also when no
// apid is left. Another check that did not hold is the clearer answer.
func TestUnavailableCheckIsGivenUp(t *testing.T) {
	pool, s := checkFixture(t, rowCheck("written"))
	ctx := context.Background()
	run := verify(t, s)
	endTry(t, s, claimChecks(t, s, 1, 1)[0], agents.OutcomeCheckVerdict{State: api.AgentOutcomeCheckPending, Code: api.AgentOutcomeCodeNotMet, Message: "none"})
	elapse(t, pool, "959 seconds")
	if moved := settle(t, s); len(moved) != 0 {
		t.Fatalf("given up early: %+v", moved)
	}
	c := claimChecks(t, s, 1, 1)[0]
	elapse(t, pool, "1 second")
	if moved := settle(t, s); len(moved) != 0 {
		t.Fatalf("given up during a try: %+v", moved)
	}
	endTry(t, s, c, down)
	settle(t, s)
	got := runState(t, s, run.ID)
	if got.State != agents.StateFailed || got.OutcomeCode != "outcome_check_unavailable" || got.OutcomeMessage != "written: the database is not ready" ||
		got.CheckStatus != api.AgentOutcomeCheckUnavailable {
		t.Fatalf("run %+v", got)
	}
	if err := s.EndOutcomeCheckTry(ctx, c, holds); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("a late try changed an ended check: %v", err)
	}
	if n := count(t, pool, deliveriesOfRun, run.ID); n != 0 {
		t.Fatalf("%d deliveries", n)
	}

	silent := verify(t, s)
	elapse(t, pool, "961 seconds")
	settle(t, s)
	if got := runState(t, s, silent.ID); got.OutcomeCode != "outcome_check_unavailable" || !strings.Contains(got.OutcomeMessage, "could not run the check in time") {
		t.Fatalf("no apid: %+v", got)
	}
}

func TestFailedCheckOutranksUnavailable(t *testing.T) {
	pool, s := checkFixture(t, rowCheck("first"), rowCheck("second"))
	run := verify(t, s)
	endTry(t, s, claimChecks(t, s, 1, 1)[0], down)
	elapse(t, pool, "1 second")
	// The database is free again, and the check that waited longest goes first.
	c := claimChecks(t, s, 1, 1)[0]
	endTry(t, s, c, broken)
	elapse(t, pool, "961 seconds")
	settle(t, s)
	if got := runState(t, s, run.ID); got.OutcomeCode != "outcome_check_failed" || got.CheckStatus != api.AgentOutcomeCheckFailed {
		t.Fatalf("run %+v", got)
	}
}

// Advisory checks never hold a run, and give it no status.
func TestAdvisoryChecksDoNotHoldTheRun(t *testing.T) {
	_, s := checkFixture(t, advisory(rowCheck("nice")))
	run := verify(t, s)
	if run.State != agents.StateDelivering || run.CheckStatus != "" {
		t.Fatalf("run %+v", run)
	}
	endTry(t, s, claimChecks(t, s, 1, 1)[0], broken)
	if got := checksOf(t, s, run.ID); len(got) != 1 || got[0].State != api.AgentOutcomeCheckFailed || !got[0].Advisory || got[0].Outcome.Code != "not_met" {
		t.Fatalf("checks %+v", got)
	}
	if moved := settle(t, s); len(moved) != 0 || runState(t, s, run.ID).State != agents.StateDelivering {
		t.Fatalf("an advisory check moved the run: %+v", moved)
	}
}

// A param without a value fails its check at once, and says no value.
func TestCheckWithoutItsValueFails(t *testing.T) {
	pool, s := checkFixture(t, rowCheck("written", "{{result.missing}}"))
	run := verify(t, s)
	if run.State != agents.StateFailed || run.OutcomeCode != "outcome_check_failed" || run.OutcomeMessage != "written: result.missing is missing" {
		t.Fatalf("run %+v", run)
	}
	if got := checksOf(t, s, run.ID); got[0].Outcome.Code != api.AgentOutcomeCodeValueInvalid || got[0].Attempts != 0 {
		t.Fatalf("checks %+v", got)
	}
	if n := count(t, pool, deliveriesOfRun, run.ID); n != 0 || len(announced(t, pool, run.ID)) != 1 {
		t.Fatalf("%d deliveries", n)
	}
}

// However many agentds settle at once, a run leaves verifying once.
func TestRunLeavesVerifyingOnce(t *testing.T) {
	pool, s := checkFixture(t, rowCheck("written"))
	run := verify(t, s)
	endTry(t, s, claimChecks(t, s, 1, 1)[0], holds)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var moved []agents.VerifiedRun
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := s.SettleVerifyingRuns(context.Background(), 100, false)
			mu.Lock()
			defer mu.Unlock()
			moved = append(moved, got...)
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := count(t, pool, deliveriesOfRun, run.ID); len(moved) != 1 || n != 1 {
		t.Fatalf("moved %+v with %d deliveries", moved, n)
	}
}

func TestCancelVerifyingRun(t *testing.T) {
	pool, s := checkFixture(t, rowCheck("written"), advisory(rowCheck("nice")))
	run := verify(t, s)
	c := claimChecks(t, s, 1, 1)[0]
	if _, err := s.CancelRun(context.Background(), account, run.ID); err != nil {
		t.Fatal(err)
	}
	if moved := settle(t, s); len(moved) != 1 || moved[0].State != agents.StateCancelled {
		t.Fatalf("moved %+v", moved)
	}
	for _, got := range checksOf(t, s, run.ID) {
		if got.State != api.AgentOutcomeCheckCancelled {
			t.Errorf("check %+v", got)
		}
	}
	if err := s.EndOutcomeCheckTry(context.Background(), c, holds); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("a try ended a cancelled check: %v", err)
	}
	if n := count(t, pool, deliveriesOfRun, run.ID); n != 0 {
		t.Fatalf("%d deliveries", n)
	}
}

// Claims keep to the account's share and to one check per database, and a
// lost worker's check is claimed again.
func TestCheckClaimLimits(t *testing.T) {
	inOther := func(name, database string) api.AgentOutcomeCheck {
		c := rowCheck(name)
		c.SQL.Database = database
		return c
	}
	pool, s := checkFixture(t, inOther("a", "one"), inOther("b", "one"), inOther("c", "two"), inOther("d", "three"))
	verify(t, s)
	first := claimChecks(t, s, 10, 2)
	if len(first) != 2 || first[0].Check.SQL.Database == first[1].Check.SQL.Database {
		t.Fatalf("claims %+v", first)
	}
	if more := claimChecks(t, s, 10, 2); len(more) != 0 {
		t.Fatalf("over the account's share: %+v", more)
	}
	if more := claimChecks(t, s, 10, 3); len(more) != 1 || more[0].Check.SQL.Database == first[0].Check.SQL.Database || more[0].Check.SQL.Database == first[1].Check.SQL.Database {
		t.Fatalf("a busy database got a second check: %+v", more)
	}
	stolen := first[0]
	stolen.LeaseToken = "someone-else"
	if err := s.EndOutcomeCheckTry(context.Background(), stolen, holds); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("a foreign lease recorded a verdict: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `UPDATE agent_run_outcome_checks SET lease_expires_at=now()-interval '1 second' WHERE id=$1`, first[0].ID); err != nil {
		t.Fatal(err)
	}
	if again := claimChecks(t, s, 10, 3); len(again) != 1 || again[0].Check.SQL.Database != first[0].Check.SQL.Database {
		t.Fatalf("a lost worker's database: %+v", again)
	}
}

// Only a database takes one check at a time, a worker gets the kinds it can
// run, and each kind keeps the run's values as it uses them.
func TestCheckKinds(t *testing.T) {
	object := func(name string) api.AgentOutcomeCheck {
		return api.AgentOutcomeCheck{Name: name, WithinSec: 60, Object: &api.AgentOutcomeObjectCheck{Bucket: "main", Key: "out/{{run.id}}/" + name, MinBytes: 1}}
	}
	request := func(name string) api.AgentOutcomeCheck {
		return api.AgentOutcomeCheck{Name: name, WithinSec: 60, HTTP: &api.AgentOutcomeHTTPCheck{Path: "/runs/{{run.id}}?check=" + name,
			Expect: api.AgentOutcomeHTTPExpect{Status: []int{200}, JSON: map[string]json.RawMessage{"/state": json.RawMessage(`"done"`)}}}}
	}
	_, s := checkFixture(t, rowCheck("sql-a"), rowCheck("sql-b"), object("object-a"), object("object-b"), request("http-a"), request("http-b"))
	run := verify(t, s)
	claim := func(want []string, kinds ...string) []agents.OutcomeCheckClaim {
		t.Helper()
		claims, err := s.ClaimOutcomeChecks(context.Background(), uuid.NewString(), time.Minute, kinds, 10, 10)
		var names []string
		for _, c := range claims {
			names = append(names, c.Check.Name)
		}
		slices.Sort(names)
		if err != nil || !slices.Equal(names, want) {
			t.Fatalf("claimed %v %v, want %v", names, err, want)
		}
		return claims
	}
	claim(nil)
	for _, c := range claim([]string{"object-a", "object-b"}, api.AgentOutcomeCheckObject) {
		started, err := time.Parse(time.RFC3339Nano, c.Params[1])
		if err != nil || c.Params[0] != "out/"+run.ID+"/"+c.Check.Name || run.StartedAt == nil || !started.Equal(*run.StartedAt) || c.Check.Object.MinBytes != 1 {
			t.Errorf("%s: %q %v, the run started at %v", c.Check.Name, c.Params, err, run.StartedAt)
		}
	}
	for _, c := range claim([]string{"http-a", "http-b", "sql-a"}, allKinds...) {
		if c.Check.HTTP != nil && (!slices.Equal(c.Params, []string{"/runs/" + run.ID + "?check=" + c.Check.Name}) || string(c.Check.HTTP.Expect.JSON["/state"]) != `"done"`) {
			t.Errorf("%s: %q", c.Check.Name, c.Params)
		}
	}
	claim(nil, allKinds...)
}

// A run that proves nothing about the agent's work says why its checks did
// not run, and never shows them as passed.
func TestRunsThatSkipChecks(t *testing.T) {
	_, s := checkFixture(t, rowCheck("written"))
	for name, tc := range map[string]struct {
		change func(*agents.Admission)
		off    bool
		want   string
	}{
		"dev run":         {change: func(a *agents.Admission) { a.Trigger = "dev" }, want: "dev_run"},
		"release test":    {change: func(a *agents.Admission) { a.Trigger = "test" }, want: "release_test"},
		"conversation":    {change: func(a *agents.Admission) { a.Conversation = true }, want: "conversation"},
		"comment request": {change: func(a *agents.Admission) { a.FollowUp = true }, want: "comment_request"},
		"checks off":      {off: true, want: "checks_off"},
	} {
		t.Run(name, func(t *testing.T) {
			a := agents.Admission{Agent: "reviewer", GitHub: pr7}
			if tc.change != nil {
				tc.change(&a)
			}
			run := finished(t, s, admit(t, s, a), !tc.off)
			if run.State != agents.StateDelivering || run.CheckStatus != api.AgentOutcomeCheckSkipped {
				t.Fatalf("run %+v", run)
			}
			if got := checksOf(t, s, run.ID); len(got) != 1 || got[0].State != api.AgentOutcomeCheckSkipped || got[0].Outcome.Code != tc.want || got[0].FinishedAt == nil {
				t.Fatalf("checks %+v, want %s", got, tc.want)
			}
		})
	}
	if claims := claimChecks(t, s, 10, 10); len(claims) != 0 {
		t.Fatalf("claimed skipped checks: %+v", claims)
	}
}

// While a version rolls out, the runs of both are checked, and unmet checks
// send the new one back.
func TestUnmetChecksSendAVersionBack(t *testing.T) {
	pool, s := deployFixture(t)
	r := &rollout{t: t, pool: pool, s: s, checks: []api.AgentOutcomeCheck{rowCheck("written")}}
	r.release("one", nil)
	run := func(a agents.Admission, version int, verdict agents.OutcomeCheckVerdict) {
		t.Helper()
		got := finished(t, s, admit(t, s, a), true)
		if got.AgentVersion != version || got.State != agents.StateVerifying {
			t.Fatalf("run %+v, want version %d verifying", got, version)
		}
		claims := claimChecks(t, s, 10, 10)
		if len(claims) != 1 {
			t.Fatalf("claims %+v", claims)
		}
		endTry(t, s, claims[0], verdict)
		settle(t, s)
	}
	run(agents.Admission{}, 1, holds)
	r.release("two", &api.AgentRolloutSettings{Share: 50, Runs: 5})
	run(agents.Admission{}, 2, broken)
	run(agents.Admission{DeploymentID: r.live}, 1, holds)
	run(agents.Admission{Version: 1}, 1, holds)
	if decided := r.judge(); len(decided) != 0 {
		t.Fatalf("one failure decided it: %+v", decided)
	}
	run(agents.Admission{}, 2, broken)
	decided := r.judge()
	if len(decided) != 1 || decided[0].State != api.AgentRolloutReverted || decided[0].Reason != api.AgentRolloutReasonFailures || decided[0].New.Failed != 2 {
		t.Fatalf("decided %+v", decided)
	}
	run(agents.Admission{Version: 1}, 1, holds)
}

// Only what an app released to production is checked. A continued run does
// what the run it continues does.
func TestUnreleasedVersionsSkipChecks(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	version := func(prompt string) {
		t.Helper()
		v := declared(prompt)
		v[0].Spec.OutcomeChecks, v[0].Spec.KeepWorkspace = []api.AgentOutcomeCheck{rowCheck("written")}, true
		if _, err := s.ResolveDeployment(ctx, agents.DeployTarget{AccountID: account, AppID: shopApp, Scope: "default"}, v, 10); err != nil {
			t.Fatal(err)
		}
	}
	version("one")
	live := deployment(t, pool, `{"triage":1}`, "live", "complete", 100)
	version("two")
	staging := deployment(t, pool, `{"triage":2}`, "live", "complete", 100)
	if _, err := pool.Exec(ctx, `UPDATE deployments SET scope='staging' WHERE id=$1`, staging); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		admission agents.Admission
		want      string
	}{
		"released":             {agents.Admission{}, api.AgentOutcomeCheckPending},
		"the released version": {agents.Admission{Version: 1}, api.AgentOutcomeCheckPending},
		"a newer version":      {agents.Admission{Version: 2}, api.AgentOutcomeCheckSkipped},
		"the live deployment":  {agents.Admission{DeploymentID: live}, api.AgentOutcomeCheckPending},
		"a staging deployment": {agents.Admission{DeploymentID: staging}, api.AgentOutcomeCheckSkipped},
	} {
		run := finished(t, s, admit(t, s, tc.admission), true)
		got := checksOf(t, s, run.ID)
		if len(got) != 1 || got[0].State != tc.want || tc.want == api.AgentOutcomeCheckSkipped && got[0].Outcome.Code != "not_released" {
			t.Errorf("%s: checks %+v, want %s", name, got, tc.want)
		}
		if tc.want == api.AgentOutcomeCheckPending {
			if app := count(t, pool, `SELECT count(*) FROM agent_run_outcome_checks WHERE run_id=$1 AND app_id='`+shopApp+`'`, run.ID); app != 1 {
				t.Errorf("%s: the check does not name its app", name)
			}
		}
	}
}

// Only the run that fanned out is checked, once, and for the winner's work:
// the agent knew the winner's run ID (ADR-20261225110748 §4).
func TestFanoutIsCheckedOnce(t *testing.T) {
	for name, c := range map[string]struct {
		verdict           agents.OutcomeCheckVerdict
		state             string
		deliveries        int
		checksOff, cancel bool
	}{
		"holds":      {verdict: holds, state: agents.StateDelivering, deliveries: 1},
		"fails":      {verdict: broken, state: agents.StateFailed},
		"cancelled":  {cancel: true, state: agents.StateCancelled},
		"switch off": {checksOff: true, state: agents.StateDelivering, deliveries: 1},
	} {
		t.Run(name, func(t *testing.T) {
			pool, s := checkFixture(t, rowCheck("written", "{{run.id}}"), rowCheck("fresh", "{{run.started_at}}"))
			r := fanoutRig{t, pool, s.WithRunFanout(anyRunFanout)}
			run := admit(t, r.s, agents.Admission{Agent: "reviewer", GitHub: pr7, Fanout: &api.AgentFanout{Count: 2, Pick: "cheapest"}})
			dear, cheap := r.claim(), r.claim()
			r.finish(dear, 500, `{"comment":"dear"}`)
			r.finish(cheap, 200, `{"comment":"cheap"}`)
			if n := count(t, pool, `SELECT count(*) FROM agent_run_outcome_checks`); n != 0 {
				t.Fatalf("%d checks of a candidate", n)
			}
			if _, _, err := r.s.AdvanceFanouts(context.Background(), 0, 10, true, !c.checksOff); err != nil {
				t.Fatal(err)
			}
			if !c.checksOff {
				if got := runState(t, r.s, run.ID); got.State != agents.StateVerifying || count(t, pool, deliveriesOfRun, run.ID) != 0 {
					t.Fatalf("before the checks: %+v", got)
				}
			}
			if c.cancel {
				if _, err := r.s.CancelRun(context.Background(), account, run.ID); err != nil {
					t.Fatal(err)
				}
			} else if !c.checksOff {
				var started time.Time
				if err := pool.QueryRow(context.Background(), `SELECT started_at FROM agent_runs WHERE id = $1`, cheap.RunID).Scan(&started); err != nil {
					t.Fatal(err)
				}
				for range 2 { // one of a database at a time
					claims := claimChecks(t, r.s, 10, 10)
					if len(claims) != 1 || claims[0].RunID != run.ID {
						t.Fatalf("claims %+v", claims)
					}
					switch got := claims[0].Params[0]; claims[0].Check.Name {
					case "written":
						if got != cheap.RunID {
							t.Fatalf("checked run ID %s, want the winner %s", got, cheap.RunID)
						}
					case "fresh":
						if at, err := time.Parse(time.RFC3339Nano, got); err != nil || !at.Equal(started) {
							t.Fatalf("checked from %s, want the winner's start %s", got, started)
						}
					}
					endTry(t, r.s, claims[0], c.verdict)
				}
			}
			settle(t, r.s)
			if got := runState(t, r.s, run.ID); got.State != c.state || count(t, pool, deliveriesOfRun, run.ID) != c.deliveries {
				t.Fatalf("ended %+v with %d deliveries", got, count(t, pool, deliveriesOfRun, run.ID))
			}
		})
	}
}

// What the checks of a fan-out say decides whether its version failed and
// whether the winner teaches the agent, as for any run.
func TestCheckedFanoutJudgesItsVersion(t *testing.T) {
	unavailable := agents.OutcomeCheckVerdict{State: api.AgentOutcomeCheckUnavailable, Code: api.AgentOutcomeCodeUnavailable}
	for name, c := range map[string]struct {
		verdict                agents.OutcomeCheckVerdict
		finished, failed, jobs int
	}{
		"holds":       {holds, 1, 0, 1},
		"fails":       {broken, 1, 1, 0},
		"unavailable": {unavailable, 0, 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			r := newFanoutRig(t)
			ctx := context.Background()
			_, latest, err := r.s.Agent(ctx, account, "triage")
			if err != nil {
				t.Fatal(err)
			}
			latest.RecordContent, latest.Memory = true, &api.AgentMemory{Provider: "openai", Model: "gpt-5-mini"}
			latest.OutcomeChecks = []api.AgentOutcomeCheck{rowCheck("written", "{{run.id}}")}
			version := r.addVersion("triage", latest.VersionSpec)
			run := admit(t, r.s, agents.Admission{Fanout: &api.AgentFanout{Count: 2, Pick: "cheapest"}})
			r.finish(r.claim(), 500, `{"n":1}`)
			r.finish(r.claim(), 200, `{"n":2}`)
			r.advance()
			const jobs = `SELECT count(*) FROM agent_run_memory_jobs`
			if n := count(t, r.pool, jobs); n != 0 {
				t.Fatalf("%d runs to remember before the checks", n)
			}
			claims := claimChecks(t, r.s, 10, 10)
			if len(claims) != 1 || claims[0].RunID != run.ID {
				t.Fatalf("claims %+v", claims)
			}
			endTry(t, r.s, claims[0], c.verdict)
			settle(t, r.s)
			if n := count(t, r.pool, jobs); n != c.jobs {
				t.Errorf("%d runs to remember, want %d", n, c.jobs)
			}
			stats, err := sqlc.New().AgentVersionRunStats(ctx, r.pool, sqlc.AgentVersionRunStatsParams{AgentID: run.AgentID, Version: int32(version.Version),
				MaxRows: 100, JudgingOutcomes: api.AgentRunJudgingOutcomes()})
			if err != nil || int(stats.Finished) != c.finished || int(stats.Failed) != c.failed {
				t.Errorf("a rollout sees %+v %v", stats, err)
			}
			compared, err := r.s.Stats(ctx, account, "triage", time.Now().Add(-time.Hour))
			if err != nil || len(compared.Versions) != 1 || compared.Versions[0].Failed != c.failed {
				t.Errorf("the stats see %+v %v", compared, err)
			}
		})
	}
}

// A candidate started later skips its checks for the reason its fan-out does,
// so a follow-up of it does too.
func TestLaterCandidateKeepsTheSkipReason(t *testing.T) {
	r := newFanoutRig(t)
	_, latest, err := r.s.Agent(context.Background(), account, "triage")
	if err != nil {
		t.Fatal(err)
	}
	latest.OutcomeChecks = []api.AgentOutcomeCheck{rowCheck("written", "{{run.id}}")}
	version := r.addVersion("triage", latest.VersionSpec)
	admit(t, r.s, agents.Admission{Version: version.Version, Fanout: &api.AgentFanout{Count: 2, Pick: "escalate"}})
	r.finish(r.claim(), 100, "")
	r.advance()
	if n := count(t, r.pool, `SELECT count(*) FROM agent_runs WHERE outcome_checks_skip = $1`, api.AgentOutcomeSkipNotReleased); n != 3 {
		t.Fatalf("%d of the fan-out and its 2 candidates skip their checks", n)
	}
}
