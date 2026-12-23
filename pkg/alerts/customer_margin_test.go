package alerts_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/alerts"
	"github.com/onebox-faas/faas/pkg/audit"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/webhookout"
)

// adr: 20261209093623 — amendment 1: negative_margin_customers counts the
// customers apid's last check found below zero margin, names the worst, and
// reads a stale or other-month check as no data.
func TestEvaluatorNegativeMarginCustomers(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	month := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name      string
		checked   time.Time
		period    time.Time
		negatives int
		wantFire  bool
		wantState state.AlertState
	}{
		{name: "negatives fire", checked: now.Add(-30 * time.Minute), period: month, negatives: 2, wantFire: true},
		{name: "none stays quiet", checked: now.Add(-30 * time.Minute), period: month},
		{name: "stale check degrades", checked: now.Add(-3 * time.Hour), period: month, negatives: 2, wantState: state.AlertStateDegraded},
		{name: "last month degrades", checked: now.Add(-30 * time.Minute), period: month.AddDate(0, -1, 0), negatives: 2, wantState: state.AlertStateDegraded},
		{name: "no check degrades", wantState: state.AlertStateDegraded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			store := state.NewMemStore()
			rule, ident := seedRouteAlertRule(t, store, state.AlertMetricNegativeMarginCustomers)
			if !tc.checked.IsZero() {
				var negatives []state.CustomerMarginNegative
				for i, ref := range []string{"acme", "globex"}[:tc.negatives] {
					tenant, _, err := store.CreatePlatformTenant(ctx, rule.AccountID, ref, "Tenant "+ref, 10)
					if err != nil {
						t.Fatal(err)
					}
					negatives = append(negatives, state.CustomerMarginNegative{TenantID: tenant.ID,
						MarginMillicents: -int64(i+1) * 123_450, CostMillicents: 200_000 + int64(i+1)*123_450, RevenueMillicents: 200_000})
				}
				check := state.CustomerMarginCheck{AccountID: rule.AccountID, PeriodStart: tc.period, CheckedAt: tc.checked, NegativeCustomers: int64(tc.negatives)}
				if err := store.RecordCustomerMarginCheck(ctx, check, negatives); err != nil {
					t.Fatal(err)
				}
			}
			channels := &recordingChannels{}
			ev := alerts.NewEvaluator(alerts.EvaluatorOptions{
				Store: store, Audit: audit.New(store, discardLog(), nil, "meterd"),
				Identity: func() *agekey.Identity { return ident }, Dispatcher: &recordingDispatcher{result: webhookout.Result{StatusCode: 200, Attempts: 1}},
				Channels: channels, Now: func() time.Time { return now }, Log: discardLog(),
			})
			stats, err := ev.RunOnce(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if fired := stats.Fired == 1; fired != tc.wantFire {
				t.Fatalf("fired=%v want %v (stats=%+v)", fired, tc.wantFire, stats)
			}
			if tc.wantState != "" {
				stored, err := store.AlertRuleByID(ctx, rule.ID)
				if err != nil || stored.State != tc.wantState {
					t.Fatalf("rule=%+v err=%v", stored, err)
				}
			}
			if !tc.wantFire {
				if len(channels.sent) != 0 {
					t.Fatalf("sent %+v", channels.sent)
				}
				return
			}
			if len(channels.sent) != 1 {
				t.Fatalf("sent %d notifications, want 1", len(channels.sent))
			}
			msg := channels.sent[0].msg
			want := []string{
				"Tenant globex (ref:globex) margin -USD 2.46: cost USD 4.46, revenue USD 2.00",
				"Tenant acme (ref:acme) margin -USD 1.23: cost USD 3.23, revenue USD 2.00",
			}
			if msg.Event != alertchannels.EventFire || msg.Observed != 2 || len(msg.Notes) != len(want) {
				t.Fatalf("message = %+v", msg)
			}
			for i, note := range want {
				if msg.Notes[i] != note {
					t.Fatalf("note %d = %q, want %q", i, msg.Notes[i], note)
				}
			}
		})
	}
}
