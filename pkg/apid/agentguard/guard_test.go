// adr: 20261213183141 — plan defaults and a connection's own settings within
// the ceilings; the write bucket refills at the rate; the failure breaker
// trips at the threshold, notifies once per cooldown and refuses writes;
// a success or a quiet window resets the count.
package agentguard_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentguard"
	"github.com/onebox-faas/faas/pkg/state"
)

func intp(n int) *int { return &n }

func retryAfter(prob *api.Problem) string {
	rec := httptest.NewRecorder()
	api.WriteProblem(rec, prob)
	return rec.Header().Get("Retry-After")
}

func TestResolve(t *testing.T) {
	cases := []struct {
		name                   string
		plan                   api.Plan
		own                    state.AgentConnectionLimits
		sandboxes, run, writes int
	}{
		{"pro defaults", api.PlanPro, state.AgentConnectionLimits{}, 15, 5, 120},
		{"own values", api.PlanPro, state.AgentConnectionLimits{Sandboxes: intp(3), RunSandboxes: intp(2), WritesPerMinute: intp(30)}, 3, 2, 30},
		{"held at ceilings", api.PlanHobby, state.AgentConnectionLimits{Sandboxes: intp(500), WritesPerMinute: intp(5000)}, 22, 2, 300},
		{"run never above the connection", api.PlanPro, state.AgentConnectionLimits{Sandboxes: intp(1)}, 1, 1, 120},
		{"zero sandboxes allowed", api.PlanPro, state.AgentConnectionLimits{Sandboxes: intp(0)}, 0, 0, 120},
		// ADR-20261222150000: Free holds one session.
		{"free defaults", api.PlanFree, state.AgentConnectionLimits{}, 1, 1, 20},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := agentguard.Resolve(c.plan, c.own)
			if l.Sandboxes != c.sandboxes || l.RunSandboxes != c.run || l.WritesPerMinute != c.writes {
				t.Fatalf("resolved = %d/%d/%d, want %d/%d/%d", l.Sandboxes, l.RunSandboxes, l.WritesPerMinute, c.sandboxes, c.run, c.writes)
			}
		})
	}
}

type fixture struct {
	store *state.MemStore
	guard *agentguard.Guard
	acct  state.Account
	key   state.APIKey
	now   time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	store := state.NewMemStore()
	acct, err := store.CreateAccount(ctx, "guard@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	_, hash, _ := api.GenerateAPIKey()
	key, err := store.CreateAPIKey(ctx, acct.ID, hash, "runaway-agent", []string{api.ScopeAgent})
	if err != nil {
		t.Fatal(err)
	}
	if !key.ProjectLimitable() {
		t.Fatal("an agent-scoped key should be an agent connection")
	}
	f := &fixture{store: store, acct: acct, key: key, now: time.Now()}
	f.guard = &agentguard.Guard{Store: store, Now: func() time.Time { return f.now }}
	return f
}

func (f *fixture) write(t *testing.T) *api.Problem {
	t.Helper()
	return f.guard.AdmitWrite(context.Background(), f.acct, f.key)
}

func TestWriteRate(t *testing.T) {
	f := newFixture(t)
	if err := f.store.SetAgentConnectionLimits(context.Background(), state.AgentConnectionLimits{
		KeyID: f.key.ID, AccountID: f.acct.ID, WritesPerMinute: intp(3)}); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		if prob := f.write(t); prob != nil {
			t.Fatalf("write %d refused: %v", i, prob)
		}
	}
	prob := f.write(t)
	if prob == nil || prob.Status != http.StatusTooManyRequests || prob.Code != api.CodeAgentWriteRateLimited {
		t.Fatalf("fourth write = %+v, want agent_write_rate_limited", prob)
	}
	if got := retryAfter(prob); got != "20" {
		t.Fatalf("Retry-After = %q, want 20 (one token at 3/min)", got)
	}
	f.now = f.now.Add(20 * time.Second)
	if prob := f.write(t); prob != nil {
		t.Fatalf("write after a refill refused: %v", prob)
	}
	if prob := f.write(t); prob == nil {
		t.Fatal("bucket should be empty again")
	}
}

func (f *fixture) outcome(status int) agentguard.WriteOutcome {
	return agentguard.WriteOutcome{Account: f.acct, Key: f.key, AgentName: f.key.Label, Method: "POST", Path: "/v1/sandboxes", Status: status}
}

func TestFailureBreaker(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for i := range api.AgentFailureBreakerThreshold - 1 {
		if f.guard.RecordWrite(ctx, f.outcome(500)) {
			t.Fatalf("tripped at failure %d", i+1)
		}
		f.guard.RecordWrite(ctx, f.outcome(429)) // a 429 neither counts nor resets
	}
	if !f.guard.RecordWrite(ctx, f.outcome(422)) {
		t.Fatal("did not trip at the threshold")
	}
	prob := f.write(t)
	if prob == nil || prob.Code != api.CodeAgentPaused || retryAfter(prob) != "600" {
		t.Fatalf("write while paused = %+v, want agent_paused with Retry-After 600", prob)
	}
	p, paused, err := f.store.AgentConnectionPause(ctx, f.key.ID)
	if err != nil || !paused || p.Failures != api.AgentFailureBreakerThreshold || p.LastStatus != 422 || p.LastPath != "/v1/sandboxes" {
		t.Fatalf("stored pause = %+v, %v, %v", p, paused, err)
	}
	if n := f.store.AgentPauseWebhookEventsForTest(f.acct.ID); n != 1 {
		t.Fatalf("webhook events = %d, want 1", n)
	}
	due, _ := f.store.ClaimAgentPauseNotifications(ctx, 10, time.Minute)
	if len(due) != 1 || due[0].AgentName != "runaway-agent" {
		t.Fatalf("emails = %+v, want one", due)
	}

	// A person resumes it; the next trip inside the notify cooldown tells
	// no one again.
	if _, err := f.store.EndAgentConnectionPause(ctx, f.key.ID); err != nil {
		t.Fatal(err)
	}
	f.guard.Forget(f.key.ID)
	if prob := f.write(t); prob != nil {
		t.Fatalf("write after resume refused: %v", prob)
	}
	for range api.AgentFailureBreakerThreshold {
		f.guard.RecordWrite(ctx, f.outcome(500))
	}
	if n := f.store.AgentPauseWebhookEventsForTest(f.acct.ID); n != 1 {
		t.Fatalf("webhook events after a second trip = %d, want still 1", n)
	}
	if _, paused, _ := f.store.AgentConnectionPause(ctx, f.key.ID); !paused {
		t.Fatal("second trip did not pause")
	}
}

func TestFailureBreakerResets(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for range api.AgentFailureBreakerThreshold - 1 {
		f.guard.RecordWrite(ctx, f.outcome(500))
	}
	f.guard.RecordWrite(ctx, f.outcome(201))
	if f.guard.RecordWrite(ctx, f.outcome(500)) {
		t.Fatal("a success did not reset the count")
	}
	for range api.AgentFailureBreakerThreshold - 2 {
		f.guard.RecordWrite(ctx, f.outcome(500))
	}
	f.now = f.now.Add(api.AgentFailureBreakerWindow + time.Second)
	if f.guard.RecordWrite(ctx, f.outcome(500)) {
		t.Fatal("a quiet window did not reset the count")
	}
}

func TestSandboxCaps(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	caps, err := f.guard.SandboxCaps(ctx, f.acct, f.key)
	if err != nil || !caps.Enforce || caps.KeyMax != 15 || caps.RunTokenID != "" {
		t.Fatalf("caps = %+v, %v; want the Pro connection default only", caps, err)
	}
	person := f.key
	person.Scopes = []string{api.ScopeDeployWrite}
	if caps, err := f.guard.SandboxCaps(ctx, f.acct, person); err != nil || caps.Enforce {
		t.Fatalf("a person's key caps = %+v, %v; want none", caps, err)
	}
	_, hash, _ := api.GenerateAgentRunToken()
	tokenID, err := f.store.InsertOIDCExchangedToken(ctx, &state.OIDCExchangedToken{AccountID: f.acct.ID, AgentKeyID: f.key.ID,
		TokenHash: hash, ExpiresAt: f.now.Add(time.Hour), IssuerURL: "https://token.actions.githubusercontent.com",
		Subject: "repo:acme/api:ref:refs/heads/main", Audience: []string{"gregale"}, Scopes: []string{api.ScopePreviewsRead},
		AgentRun: &state.AgentRunIdentity{Repository: "acme/api", RunID: 7, RunAttempt: 1}})
	if err != nil {
		t.Fatal(err)
	}
	run := f.key
	run.AgentRunTokenID = tokenID
	caps, err = f.guard.SandboxCaps(ctx, f.acct, run)
	if err != nil || caps.RunTokenID != tokenID || caps.RunMax != 5 || len(caps.RunTokenIDs) != 1 {
		t.Fatalf("run caps = %+v, %v", caps, err)
	}
}

// TestFailed: the agent's own 4xx and a 500 count; a limit (429) and
// Gregale unavailable or out of capacity (502, 503, 504) never do.
func TestFailed(t *testing.T) {
	for status, want := range map[int]bool{
		200: false, 204: false, 304: false,
		400: true, 403: true, 404: true, 409: true, 422: true, 428: true,
		429: false,
		500: true, 502: false, 503: false, 504: false,
	} {
		if got := agentguard.Failed(status); got != want {
			t.Errorf("Failed(%d) = %v, want %v", status, got, want)
		}
	}
}
