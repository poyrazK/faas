package agents_test

// adr: 20261129090000 — the sandbox_sessions trigger queues one event per
// transition for the account's subscribed receivers and the session's own
// webhook, with the outcome and usage on a terminal event.

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxLifecycleEventPerTransition(t *testing.T) {
	pool := open(t)
	ctx := context.Background()
	tests := []struct {
		old, new, reason string
		want             string
	}{
		{"", "queued", "", "sandbox.created"},
		{"starting", "ready", "", "sandbox.ready"},
		{"queued", "ready", "", "sandbox.ready"},
		{"resuming", "ready", "", "sandbox.resumed"},
		{"frozen", "ready", "", ""},
		{"ready", "frozen", "", ""},
		{"pausing", "paused", "requested", "sandbox.paused"},
		{"pausing", "paused", "idle", "sandbox.idle_paused"},
		{"ready", "paused", "vm_lost", "sandbox.paused"},
		{"resuming", "paused", "idle", ""},
		{"ready", "closed", "", "sandbox.closed"},
		{"paused", "expired", "", "sandbox.expired"},
		{"starting", "failed", "", "sandbox.failed"},
		{"ready", "ready", "", ""},
	}
	for _, tc := range tests {
		var got *string
		var old, reason any
		if tc.old != "" {
			old = tc.old
		}
		if tc.reason != "" {
			reason = tc.reason
		}
		if err := pool.QueryRow(ctx, `SELECT sandbox_lifecycle_event($1::text, $2::text, $3::text)`, old, tc.new, reason).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if g := deref(got); g != tc.want {
			t.Errorf("%s -> %s (%s) = %q, want %q", tc.old, tc.new, tc.reason, g, tc.want)
		}
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func TestSandboxLifecycleWebhooksFanOut(t *testing.T) {
	pool := open(t)
	ctx := context.Background()
	s := agents.New(pool)
	if _, err := pool.Exec(ctx, `INSERT INTO app_webhooks (account_id, scope, event_filter) VALUES
		($1, 'account', ARRAY['sandbox.ready', 'sandbox.closed']),
		($2, 'account', ARRAY['sandbox.ready', 'sandbox.closed'])`, account, other); err != nil {
		t.Fatal(err)
	}
	sb := admitSandbox(t, s, agents.SandboxAdmission{Labels: map[string]string{"team": "a"}, Webhook: &agents.SandboxWebhook{
		URL: "https://hooks.example/sbx", Events: []string{"sandbox.created", "sandbox.ready", "sandbox.closed"}, SecretSealed: []byte("sealed")}})
	hook, err := s.SandboxWebhook(ctx, account, sb.ID)
	if err != nil || hook.URL != "https://hooks.example/sbx" || len(hook.Events) != 3 {
		t.Fatalf("session webhook = %+v, %v", hook, err)
	}
	const token = "tok-hooks"
	if _, found, err := s.ClaimSandbox(ctx, "agentd", token, ttl, maxLive(5)); err != nil || !found {
		t.Fatalf("claim: %v %v", found, err)
	}
	if err := s.MarkSandboxReady(ctx, sb.ID, token, "node-a", "sandbox-vm"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordSandboxUsage(ctx, sb.ID, token, agents.SandboxUsage{Usage: agents.Usage{Method: 1, Samples: 1, ExpectedSamples: 1,
		MeasuredMillis: 5000, BillableMBMillis: 1024}, Final: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishSandbox(ctx, sb.ID, token, agents.SandboxClosed, "closed", "closed by the API"); err != nil {
		t.Fatal(err)
	}

	rows, err := pool.Query(ctx, `SELECT w.scope, w.account_id::text, d.event, d.payload, d.source_event_id::text
		FROM app_webhook_deliveries d JOIN app_webhooks w ON w.id = d.webhook_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string][]string{}
	var closed map[string]any
	for rows.Next() {
		var scope, acct, event, source string
		var raw []byte
		if err := rows.Scan(&scope, &acct, &event, &raw, &source); err != nil {
			t.Fatal(err)
		}
		if acct != account || source != sb.ID {
			t.Fatalf("delivery %s to account %s for %s", event, acct, source)
		}
		got[scope] = append(got[scope], event)
		if scope == "sandbox_session" && event == "sandbox.closed" {
			if err := json.Unmarshal(raw, &closed); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for scope, want := range map[string][]string{
		"sandbox_session": {"sandbox.closed", "sandbox.created", "sandbox.ready"},
		"account":         {"sandbox.closed", "sandbox.ready"},
	} {
		slices.Sort(got[scope])
		if !slices.Equal(got[scope], want) {
			t.Errorf("%s deliveries = %v, want %v", scope, got[scope], want)
		}
	}
	outcome, _ := closed["outcome"].(map[string]any)
	usage, _ := closed["usage"].(map[string]any)
	labels, _ := closed["labels"].(map[string]any)
	if closed["sandbox_id"] != sb.ID || closed["state"] != "closed" || closed["previous_state"] != "ready" ||
		outcome["code"] != "closed" || usage["measured_ms"] != float64(5000) || usage["billable_mb_ms"] != float64(1024) ||
		usage["final"] != true || labels["team"] != "a" {
		t.Fatalf("sandbox.closed payload = %v", closed)
	}
}
