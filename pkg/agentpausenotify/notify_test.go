// adr: 20261213183141 §4 — a pause emails the person who connected the
// agent once, naming the failures and how to resume, never a body; a
// failed send retries, then gives up.
package agentpausenotify_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentpausenotify"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type mailer struct {
	err  error
	sent []string
}

func (m *mailer) SendEmail(_ context.Context, to, subject, body, key string) error {
	if m.err != nil {
		return m.err
	}
	m.sent = append(m.sent, to+"|"+subject+"|"+body+"|"+key)
	return nil
}

func pause(t *testing.T, store *state.MemStore) state.APIKey {
	t.Helper()
	ctx := t.Context()
	acct, err := store.CreateAccount(ctx, "pause-owner@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	_, hash, _ := api.GenerateAPIKey()
	key, err := store.CreateAPIKey(ctx, acct.ID, hash, "looping-agent", []string{api.ScopeAgent})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.PauseAgentConnection(ctx, state.AgentConnectionPause{KeyID: key.ID, AccountID: acct.ID,
		PausedUntil: time.Now().Add(10 * time.Minute), Failures: 25, LastMethod: "POST", LastPath: "/v1/sandboxes", LastStatus: 500},
		state.AgentPauseNotice{AgentName: "looping-agent", NotifyCooldown: time.Hour}); err != nil {
		t.Fatal(err)
	}
	return key
}

func TestNotifierSendsOnce(t *testing.T) {
	store := state.NewMemStore()
	key := pause(t, store)
	m := &mailer{}
	var outcomes []string
	n := &agentpausenotify.Notifier{Store: store, Mail: m, Outcome: func(o string) { outcomes = append(outcomes, o) }}
	if err := n.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := n.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(m.sent) != 1 || len(outcomes) != 1 || outcomes[0] != agentpausenotify.OutcomeSent {
		t.Fatalf("sent = %v, outcomes = %v; want one email", m.sent, outcomes)
	}
	mail := m.sent[0]
	for _, want := range []string{"pause-owner@example.com|", "looping-agent after 25 failed writes", "POST /v1/sandboxes answered 500",
		"gregale mcp connection limits " + key.ID + " --resume"} {
		if !strings.Contains(mail, want) {
			t.Fatalf("email lacks %q:\n%s", want, mail)
		}
	}
}

func TestNotifierRetriesThenFails(t *testing.T) {
	store := state.NewMemStore()
	pause(t, store)
	m := &mailer{err: errors.New("smtp down")}
	now := time.Now()
	var outcomes []string
	n := &agentpausenotify.Notifier{Store: store, Mail: m, Now: func() time.Time { return now.Add(-2 * time.Minute) },
		Outcome: func(o string) { outcomes = append(outcomes, o) }}
	for range 6 {
		if err := n.RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"retry", "retry", "retry", "retry", "failed"}
	if strings.Join(outcomes, ",") != strings.Join(want, ",") {
		t.Fatalf("outcomes = %v, want %v", outcomes, want)
	}
}
