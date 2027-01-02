package alerts_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/alerts"
	"github.com/onebox-faas/faas/pkg/audit"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
	"github.com/onebox-faas/faas/pkg/webhookout"
)

type sandboxRefusalStore struct {
	MemStore *state.MemStore
	n        int64
	err      error
}

func (s *sandboxRefusalStore) CountSandboxRefusals(context.Context, string, time.Time) (int64, error) {
	return s.n, s.err
}

func (s *sandboxRefusalStore) ListSandboxRefusals(context.Context, string, time.Time, int) ([]state.SandboxRefusal, error) {
	return []state.SandboxRefusal{{Host: "evil.example", Port: 443, Reason: "policy", Refusals: 12, Sandboxes: 2},
		{Reason: "no_hostname", Refusals: 1, Sandboxes: 1}}, nil
}

// adr: 20270101090000 §5 — a sandbox_refused_connections rule fires on what
// the account's sessions were refused and names the destinations.
func TestEvaluatorSandboxRefusals(t *testing.T) {
	for _, tc := range []struct {
		name  string
		n     int64
		err   error
		fires bool
	}{{"refusals fire", 13, nil, true}, {"none stays quiet", 0, nil, false}, {"a failed read degrades", 0, errors.New("down"), false}} {
		t.Run(tc.name, func(t *testing.T) {
			base := state.NewMemStore()
			rule, ident := seedRouteAlertRule(t, base, state.AlertMetricSandboxRefusedConnections)
			channels := &recordingChannels{}
			ev := alerts.NewEvaluator(alerts.EvaluatorOptions{
				Store: statetest.NewMem(&sandboxRefusalStore{MemStore: base, n: tc.n, err: tc.err}), Audit: audit.New(base, discardLog(), nil, "meterd"),
				Identity: func() *agekey.Identity { return ident }, Dispatcher: &recordingDispatcher{result: webhookout.Result{StatusCode: 200, Attempts: 1}},
				Channels: channels, Now: time.Now, Log: discardLog(),
			})
			if _, err := ev.RunOnce(context.Background()); err != nil {
				t.Fatal(err)
			}
			stored, err := base.AlertRuleByID(context.Background(), rule.ID)
			if err != nil || (stored.State == state.AlertStateDegraded) != (tc.err != nil) {
				t.Fatalf("rule = %+v, %v", stored, err)
			}
			if fired := len(channels.sent) == 1; fired != tc.fires {
				t.Fatalf("sent %+v, want a notification %v", channels.sent, tc.fires)
			}
			if !tc.fires {
				return
			}
			msg := channels.sent[0].msg
			want := []string{"evil.example:443 refused 12 times in 2 sandboxes (policy)", "unknown host refused 1 times in 1 sandboxes (no_hostname)"}
			if msg.Observed != 13 || len(msg.Notes) != 2 || msg.Notes[0] != want[0] || msg.Notes[1] != want[1] {
				t.Fatalf("message = %+v", msg)
			}
		})
	}
}
