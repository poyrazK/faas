package state_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261213183141 — a connection's overrides round-trip and reset, a
// pause notifies once per cooldown and ends early, the email outbox leases
// and finishes, and a run token finds its run's other tokens.
func exerciseAgentGuardrails(t *testing.T, store contractTestStore) {
	t.Helper()
	ctx := context.Background()
	acct, err := store.CreateAccount(ctx, "guardrails-"+time.Now().Format("150405.000000")+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	_, keyHash, _ := api.GenerateAPIKey()
	key, err := store.CreateAPIKey(ctx, acct.ID, keyHash, "guarded-agent", []string{api.ScopeAgent})
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}

	if _, ok, err := store.AgentConnectionLimits(ctx, key.ID); err != nil || ok {
		t.Fatalf("limits before set = %v, %v; want none", ok, err)
	}
	three, sixty := 3, 60
	if err := store.SetAgentConnectionLimits(ctx, state.AgentConnectionLimits{KeyID: key.ID, AccountID: acct.ID,
		Sandboxes: &three, WritesPerMinute: &sixty}); err != nil {
		t.Fatalf("SetAgentConnectionLimits: %v", err)
	}
	got, ok, err := store.AgentConnectionLimits(ctx, key.ID)
	if err != nil || !ok || got.Sandboxes == nil || *got.Sandboxes != 3 || got.RunSandboxes != nil ||
		got.WritesPerMinute == nil || *got.WritesPerMinute != 60 {
		t.Fatalf("limits = %+v, %v, %v; want sandboxes 3, writes 60, run default", got, ok, err)
	}
	if err := store.SetAgentConnectionLimits(ctx, state.AgentConnectionLimits{KeyID: key.ID, AccountID: acct.ID}); err != nil {
		t.Fatalf("reset limits: %v", err)
	}
	if _, ok, err := store.AgentConnectionLimits(ctx, key.ID); err != nil || ok {
		t.Fatalf("limits after reset = %v, %v; want none", ok, err)
	}

	pause := state.AgentConnectionPause{KeyID: key.ID, AccountID: acct.ID, PausedUntil: time.Now().Add(10 * time.Minute),
		Failures: 25, LastMethod: "POST", LastPath: "/v1/sandboxes", LastStatus: 500}
	notice := state.AgentPauseNotice{AgentName: "guarded-agent", NotifyCooldown: time.Hour, EventID: uuid.NewString(),
		WebhookPayload: []byte(`{"event":"agent.connection.paused"}`)}
	if notified, err := store.PauseAgentConnection(ctx, pause, notice); err != nil || !notified {
		t.Fatalf("first pause notified = %v, %v; want true", notified, err)
	}
	notice.EventID = uuid.NewString()
	if notified, err := store.PauseAgentConnection(ctx, pause, notice); err != nil || notified {
		t.Fatalf("second pause in the cooldown notified = %v, %v; want false", notified, err)
	}
	p, ok, err := store.AgentConnectionPause(ctx, key.ID)
	if err != nil || !ok || p.Failures != 25 || p.LastStatus != 500 || p.LastPath != "/v1/sandboxes" {
		t.Fatalf("pause = %+v, %v, %v", p, ok, err)
	}

	due, err := store.ClaimAgentPauseNotifications(ctx, 10, time.Minute)
	if err != nil || len(due) != 1 || due[0].KeyID != key.ID || due[0].AgentName != "guarded-agent" || due[0].Failures != 25 {
		t.Fatalf("claimed = %+v, %v; want the one notification", due, err)
	}
	if again, err := store.ClaimAgentPauseNotifications(ctx, 10, time.Minute); err != nil || len(again) != 0 {
		t.Fatalf("leased row claimed again = %+v, %v", again, err)
	}
	if err := store.FinishAgentPauseNotification(ctx, due[0].ID, state.AgentPauseNotificationPending, time.Now().Add(-time.Second)); err != nil {
		t.Fatalf("retry: %v", err)
	}
	retried, err := store.ClaimAgentPauseNotifications(ctx, 10, time.Minute)
	if err != nil || len(retried) != 1 || retried[0].Attempts != 1 {
		t.Fatalf("retried = %+v, %v; want one row at attempt 1", retried, err)
	}
	if err := store.FinishAgentPauseNotification(ctx, due[0].ID, state.AgentPauseNotificationSent, time.Time{}); err != nil {
		t.Fatalf("finish: %v", err)
	}

	if ended, err := store.EndAgentConnectionPause(ctx, key.ID); err != nil || !ended {
		t.Fatalf("EndAgentConnectionPause = %v, %v", ended, err)
	}
	if _, ok, err := store.AgentConnectionPause(ctx, key.ID); err != nil || ok {
		t.Fatalf("pause after end = %v, %v; want none", ok, err)
	}
	if ended, err := store.EndAgentConnectionPause(ctx, key.ID); err != nil || ended {
		t.Fatalf("second end = %v, %v; want false", ended, err)
	}

	insertRun := func(runID int64, withRun bool) string {
		t.Helper()
		_, hash, _ := api.GenerateAgentRunToken()
		tok := &state.OIDCExchangedToken{AccountID: acct.ID, AgentKeyID: key.ID, TokenHash: hash,
			ExpiresAt: time.Now().Add(time.Hour), IssuerURL: "https://token.actions.githubusercontent.com",
			Subject: "repo:acme/api:ref:refs/heads/main", Audience: []string{"gregale"}, Scopes: []string{api.ScopePreviewsRead}}
		if withRun {
			tok.AgentRun = &state.AgentRunIdentity{Repository: "acme/api", WorkflowRef: "acme/api/.github/workflows/a.yml@refs/heads/main",
				Ref: "refs/heads/main", SHA: "0123456789abcdef0123456789abcdef01234567", RunID: runID, RunAttempt: 1}
		}
		id, err := store.InsertOIDCExchangedToken(ctx, tok)
		if err != nil {
			t.Fatalf("InsertOIDCExchangedToken: %v", err)
		}
		return id
	}
	a, b, other, bare := insertRun(111, true), insertRun(111, true), insertRun(222, true), insertRun(0, false)
	ids, err := store.AgentRunTokenIDs(ctx, a)
	slices.Sort(ids)
	want := []string{a, b}
	slices.Sort(want)
	if err != nil || !slices.Equal(ids, want) {
		t.Fatalf("run tokens of %s = %v, %v; want %v (not %s)", a, ids, err, want, other)
	}
	if ids, err := store.AgentRunTokenIDs(ctx, bare); err != nil || !slices.Equal(ids, []string{bare}) {
		t.Fatalf("run tokens of a token without a run = %v, %v; want itself", ids, err)
	}
}

func TestMemStoreAgentGuardrails(t *testing.T) {
	exerciseAgentGuardrails(t, state.NewMemStore())
}

func TestPgStoreAgentGuardrails(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(context.Background(), pool); err != nil {
		t.Fatalf("db.MigrateUp: %v", err)
	}
	exerciseAgentGuardrails(t, state.NewPgStore(pool))
}

// TestPgStoreAgentPauseWebhookDelivery: an account receiver may name
// agent.connection.paused (the receiver CHECK allows it), and a pause that
// notifies queues one delivery for it.
func TestPgStoreAgentPauseWebhookDelivery(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatalf("db.MigrateUp: %v", err)
	}
	store := state.NewPgStore(pool)
	exercisePauseWebhookReceiver(t, store)
	acct, key := pauseWebhookAccount(t, store)
	limits, _ := api.LimitsFor(api.PlanPro)
	hook, err := store.CreateAccountReleaseWebhookIfUnderQuota(ctx, state.AppWebhook{AccountID: acct, TargetURL: "https://example.com/paused",
		SecretSealed: []byte("sealed"), Enabled: true, EventFilter: []string{api.AgentConnectionPausedWebhookEvent}}, limits)
	if err != nil {
		t.Fatalf("subscribe to %s: %v", api.AgentConnectionPausedWebhookEvent, err)
	}
	pause := state.AgentConnectionPause{KeyID: key, AccountID: acct, PausedUntil: time.Now().Add(10 * time.Minute),
		Failures: 25, LastMethod: "POST", LastPath: "/v1/apps", LastStatus: 400}
	notice := state.AgentPauseNotice{AgentName: "paused-agent", NotifyCooldown: time.Hour, EventID: uuid.NewString(),
		WebhookPayload: []byte(`{"key_id":"` + key + `"}`)}
	if notified, err := store.PauseAgentConnection(ctx, pause, notice); err != nil || !notified {
		t.Fatalf("pause notified = %v, %v; want true", notified, err)
	}
	var n int
	var event string
	if err := pool.QueryRow(ctx, `SELECT count(*), max(event) FROM app_webhook_deliveries WHERE webhook_id = $1`, hook.ID).Scan(&n, &event); err != nil {
		t.Fatal(err)
	}
	if n != 1 || event != api.AgentConnectionPausedWebhookEvent {
		t.Fatalf("deliveries = %d (%q); want one %s", n, event, api.AgentConnectionPausedWebhookEvent)
	}
}

func TestMemStoreAgentPauseWebhookReceiver(t *testing.T) {
	exercisePauseWebhookReceiver(t, state.NewMemStore())
}

// exercisePauseWebhookReceiver: both stores accept an account receiver
// that names agent.connection.paused.
func exercisePauseWebhookReceiver(t *testing.T, store contractTestStore) {
	t.Helper()
	acct, _ := pauseWebhookAccount(t, store)
	limits, _ := api.LimitsFor(api.PlanPro)
	if _, err := store.CreateAccountReleaseWebhookIfUnderQuota(context.Background(), state.AppWebhook{AccountID: acct,
		TargetURL: "https://example.com/paused", SecretSealed: []byte("sealed"), Enabled: true,
		EventFilter: []string{api.AgentApprovalDeniedWebhookEvent, api.AgentConnectionPausedWebhookEvent}}, limits); err != nil {
		t.Fatalf("subscribe to %s: %v", api.AgentConnectionPausedWebhookEvent, err)
	}
}

func pauseWebhookAccount(t *testing.T, store contractTestStore) (accountID, keyID string) {
	t.Helper()
	ctx := context.Background()
	acct, err := store.CreateAccount(ctx, "paused-"+uuid.NewString()+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	_, keyHash, _ := api.GenerateAPIKey()
	key, err := store.CreateAPIKey(ctx, acct.ID, keyHash, "paused-agent", []string{api.ScopeAgent})
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	return acct.ID, key.ID
}
