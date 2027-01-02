// adr: 20261223120000
package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// testedAgent is an agent with a required and an advisory case, which
// delivers and may use a tool that acts.
func testedAgent(prompt string) agents.DeployedAgent {
	d := declared(prompt)[0]
	d.Spec.Deliveries = []agents.Delivery{{Type: api.AgentDeliveryEmail}}
	d.Spec.CapabilityPolicy = &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilitySandbox, Mode: api.AgentCapabilityAllow}}}
	d.Spec.Tests = []api.AgentTest{{Name: "hint", Advisory: true}, {Name: "main", Inputs: json.RawMessage(`{"pr":7}`),
		Checkout: &api.AgentCheckout{Repository: "acme/shop", Commit: "0123456789abcdef0123456789abcdef01234567"}, PullRequest: 12,
		Expect: []api.AgentTestExpect{{Pointer: "/ok", Equals: json.RawMessage(`true`)}}}}
	return d
}

func resolveTested(t *testing.T, s *agents.Store, prompt string) int {
	t.Helper()
	pins, err := s.ResolveDeployment(context.Background(), agents.DeployTarget{AccountID: account, AppID: shopApp, Scope: "default"},
		[]agents.DeployedAgent{testedAgent(prompt)}, 10)
	if err != nil {
		t.Fatal(err)
	}
	return pins["triage"]
}

func queueTests(t *testing.T, s *agents.Store, deployment string) map[string]api.DeploymentAgentTest {
	t.Helper()
	list, err := s.QueueReleaseTests(context.Background(), deployment)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]api.DeploymentAgentTest{}
	for _, c := range list {
		out[c.Name] = c
	}
	return out
}

func claimTests(t *testing.T, pool *pgxpool.Pool, s *agents.Store) map[string]agents.ReleaseTest {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `UPDATE deployment_agent_tests SET next_check_at=now()-interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	list, err := s.ClaimReleaseTests(context.Background(), time.Minute, 10)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]agents.ReleaseTest{}
	for _, c := range list {
		out[c.Case] = c
	}
	return out
}

// §5 — a case runs once per version: a test run has no deliveries and no
// acting tool, and an unchanged agent is not tested again.
func TestReleaseTests(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO github_installations (account_id, installation_id) VALUES ($1, 7)`, account); err != nil {
		t.Fatal(err)
	}
	resolveTested(t, s, "one")
	first := deployment(t, pool, `{"triage":1}`, "snapshotting", "complete", 0)
	if got := queueTests(t, s, first); len(got) != 2 || got["main"].State != api.AgentTestPending || !got["hint"].Advisory {
		t.Fatalf("queued = %+v", got)
	}
	if got := queueTests(t, s, first); len(got) != 2 {
		t.Fatalf("queuing again = %+v", got)
	}
	due := claimTests(t, pool, s)
	if len(due) != 2 || !due["main"].Wanted {
		t.Fatalf("due = %+v", due)
	}
	if again, err := s.ClaimReleaseTests(ctx, time.Minute, 10); err != nil || len(again) != 0 {
		t.Fatalf("a second worker claimed %+v, %v", again, err)
	}
	c, err := s.ReleaseTestCase(ctx, due["main"])
	if err != nil || string(c.Inputs) != `{"pr": 7}` && string(c.Inputs) != `{"pr":7}` {
		t.Fatalf("case = %+v, %v", c, err)
	}
	for range 2 { // the second start finds the case running
		if err := s.StartReleaseTest(ctx, due["main"], c, roomy); err != nil {
			t.Fatal(err)
		}
	}
	running := claimTests(t, pool, s)["main"]
	run, err := s.Run(ctx, account, running.RunID)
	if err != nil || running.State != api.AgentTestRunning || running.Attempt != 1 || run.Trigger != api.AgentRunTriggerTest {
		t.Fatalf("running = %+v, run %+v, %v", running, run, err)
	}
	if run.Checkout == nil || run.Checkout.Repository != "acme/shop" || run.Checkout.Commit != "0123456789abcdef0123456789abcdef01234567" {
		t.Fatalf("the case's checkout is lost: %+v", run.Checkout)
	}
	if run.GitHub == nil || run.GitHub.Repository != "acme/shop" || run.GitHub.Number != 12 {
		t.Fatalf("the case's pull request is lost: %+v", run.GitHub)
	}
	var deliveries, policy string
	if err := pool.QueryRow(ctx, `SELECT v.deliveries::text, v.capability_policy->'tools'->0->>'mode' FROM agent_versions v
		JOIN agent_runs r ON r.agent_id=v.agent_id AND r.agent_version=v.version WHERE r.id=$1`, run.ID).Scan(&deliveries, &policy); err != nil {
		t.Fatal(err)
	}
	if deliveries != "[]" || policy != api.AgentCapabilityDeny {
		t.Fatalf("test run delivers %s, sandbox is %s", deliveries, policy)
	}
	for id, state := range map[string]string{running.ID: api.AgentTestPassed, due["hint"].ID: api.AgentTestFailed} {
		if err := s.FinishReleaseTest(ctx, id, state, "why"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.FinishReleaseTest(ctx, running.ID, api.AgentTestFailed, "late"); err != nil {
		t.Fatal(err)
	}
	if got := queueTests(t, s, first); got["main"].State != api.AgentTestPassed || got["main"].FinishedAt == nil || got["hint"].State != api.AgentTestFailed {
		t.Fatalf("results = %+v", got)
	}

	same := deployment(t, pool, `{"triage":1}`, "snapshotting", "complete", 0)
	if got := queueTests(t, s, same); len(got) != 0 {
		t.Fatalf("an unchanged agent was tested again: %+v", got)
	}
	if v := resolveTested(t, s, "two"); v != 2 {
		t.Fatalf("version %d", v)
	}
	changed := deployment(t, pool, `{"triage":2}`, "snapshotting", "complete", 0)
	if got := queueTests(t, s, changed); len(got) != 2 {
		t.Fatalf("a changed agent was not tested: %+v", got)
	}
}

// §5 — a required case that failed runs again with the next deployment of the
// same version, and a deployment that ended wants none.
func TestReleaseTestsAfterAFailure(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	resolveTested(t, s, "one")
	first := deployment(t, pool, `{"triage":1}`, "snapshotting", "complete", 0)
	queueTests(t, s, first)
	main := claimTests(t, pool, s)["main"]
	if err := s.RetryReleaseTest(ctx, main.ID, "the VM was lost", 30*time.Second); err != nil {
		t.Fatal(err)
	}
	if got := queueTests(t, s, first)["main"]; got.State != api.AgentTestPending || got.Detail != "the VM was lost" {
		t.Fatalf("after a retry: %+v", got)
	}
	if err := s.FinishReleaseTest(ctx, main.ID, api.AgentTestFailed, "wrong verdict"); err != nil {
		t.Fatal(err)
	}
	setDeployment(t, pool, first, "failed", "complete", 0)
	if hint := claimTests(t, pool, s)["hint"]; hint.Wanted {
		t.Fatal("a failed deployment still wants its cases")
	}
	second := deployment(t, pool, `{"triage":1}`, "snapshotting", "complete", 0)
	if got := queueTests(t, s, second); got["main"].State != api.AgentTestPending {
		t.Fatalf("second deployment = %+v", got)
	}
}

// §7 — handing an agent to an app changes nothing for callers until the app
// releases a deployment made after it.
func TestAdoptAgent(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	if _, _, err := s.CreateAgent(ctx, account, "triage", "", spec(), 10); err != nil {
		t.Fatal(err)
	}
	before := deployment(t, pool, "", "live", "complete", 100)
	var unmanaged *agents.UnmanagedError
	target := agents.DeployTarget{AccountID: account, AppID: shopApp, Scope: "default"}
	if _, err := s.ResolveDeployment(ctx, target, declared("mine"), 10); !errors.As(err, &unmanaged) {
		t.Fatalf("deploy before the adoption: %v", err)
	}
	for range 2 {
		if a, err := s.Adopt(ctx, account, "triage", shopApp); err != nil || a.AppID != shopApp {
			t.Fatalf("adopt = %+v, %v", a, err)
		}
	}
	var managed *agents.ManagedError
	if _, err := s.Adopt(ctx, account, "triage", docsApp); !errors.As(err, &managed) || managed.App != "shop" {
		t.Fatalf("a second app adopted it: %v", err)
	}
	for _, id := range []string{"", before} {
		if v := admitVersion(t, s, id); v != 1 {
			t.Fatalf("run of deployment %q got version %d before the release", id, v)
		}
	}
	if v := resolve(t, s, shopApp, "mine"); v != 2 {
		t.Fatalf("the app's version is %d", v)
	}
	if v := admitVersion(t, s, ""); v != 1 {
		t.Fatalf("an unreleased version ran: %d", v)
	}
	after := deployment(t, pool, `{"triage":2}`, "live", "complete", 100)
	setDeployment(t, pool, before, "superseded", "complete", 0)
	if v := admitVersion(t, s, ""); v != 2 {
		t.Fatalf("after the release: version %d", v)
	}
	setDeployment(t, pool, after, "superseded", "complete", 0)
	deployment(t, pool, `{}`, "live", "complete", 100)
	if _, _, err := s.AdmitRun(ctx, agents.Admission{AccountID: account, Agent: "triage", Trigger: "api", Limits: roomy}); !errors.Is(err, agents.ErrNotReleased) {
		t.Fatalf("a release without the agent still runs it: %v", err)
	}
}

// ADR-20261218233807 amendment 18 — a suite trial is a test run too: it
// delivers nothing, and its model calls get the package version it tests.
func TestSuiteTrial(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO github_installations (account_id, installation_id) VALUES ($1, 7)`, account); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SuiteAgent(ctx, account, "gone"); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("an unknown agent = %v", err)
	}
	spec := testedAgent("one").Spec
	if _, _, err := s.CreateAgent(ctx, account, "solo", "", spec, 10); err != nil {
		t.Fatal(err)
	}
	version, _, err := s.SuiteAgent(ctx, account, "solo")
	if err != nil || version != 1 {
		t.Fatalf("suite agent = %d, %v", version, err)
	}
	trial := agents.SuiteTrial{AccountID: account, Agent: "solo", Version: version, Case: spec.Tests[1], Package: "shop", PackageVersion: 2, Key: "suite-1-1", Limits: roomy}
	run, existing, err := s.StartSuiteTrial(ctx, trial)
	if err != nil || existing || run.Trigger != api.AgentRunTriggerTest || run.Checkout == nil || run.Context != nil {
		t.Fatalf("run = %+v, %v, %v", run, existing, err)
	}
	if again, existing, err := s.StartSuiteTrial(ctx, trial); err != nil || !existing || again.ID != run.ID {
		t.Fatalf("a second start = %+v, %v, %v", again, existing, err)
	}
	var deliveries, pkg string
	var pinned int
	if err := pool.QueryRow(ctx, `SELECT v.deliveries::text, p.package, p.version FROM agent_runs r JOIN agent_versions v ON v.agent_id=r.agent_id AND v.version=r.agent_version
		JOIN agent_context_run_pins p ON p.run_id=r.id WHERE r.id=$1`, run.ID).Scan(&deliveries, &pkg, &pinned); err != nil || deliveries != "[]" || pkg != "shop" || pinned != 2 {
		t.Fatalf("delivers %s with %s@%d, %v", deliveries, pkg, pinned, err)
	}
}
