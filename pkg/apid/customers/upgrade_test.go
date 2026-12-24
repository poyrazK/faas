package customers_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/customers"
	"github.com/onebox-faas/faas/pkg/state"
)

func refusal(day int, kind, feature string, n int64) state.PlatformTenantRefusal {
	at := time.Date(2026, 12, day, 9, 0, 0, 0, time.UTC)
	row := state.PlatformTenantRefusal{Day: at.Truncate(24 * time.Hour), Kind: kind, Refusals: n, LastRefusedAt: at}
	if feature != "" {
		row.Features = strings.Split(feature, ",")
	}
	return row
}

// adr: 20261223120000 — §3: refused on two days, or 20 times in one.
func TestUpgradeSignal(t *testing.T) {
	for _, tc := range []struct {
		name    string
		rows    []state.PlatformTenantRefusal
		signal  bool
		days    int
		total   int64
		reasons string // kind/feature/refusals/days, in order
	}{
		{name: "none"},
		{name: "one stray request", rows: []state.PlatformTenantRefusal{refusal(23, "feature", "sso", 1)}, days: 1, total: 1, reasons: "feature/sso"},
		{name: "19 in a day", rows: []state.PlatformTenantRefusal{refusal(23, "requests_day", "", 19)}, days: 1, total: 19, reasons: "requests_day/"},
		{name: "20 in a day over two limits", signal: true, days: 1, total: 20, reasons: "requests_day/ feature/sso",
			rows: []state.PlatformTenantRefusal{refusal(23, "feature", "sso", 8), refusal(23, "requests_day", "", 12)}},
		{name: "two days", signal: true, days: 2, total: 2, reasons: "ai_tokens/ spend_cap/",
			rows: []state.PlatformTenantRefusal{refusal(20, "spend_cap", "", 1), refusal(22, "ai_tokens", "", 1)}},
		{name: "a reason adds up over days", signal: true, days: 2, total: 9, reasons: "feature/exports feature/sso",
			rows: []state.PlatformTenantRefusal{refusal(20, "feature", "exports", 3), refusal(20, "feature", "sso", 4), refusal(22, "feature", "exports", 2)}},
		{name: "a request lacking two features counts once", days: 1, total: 19, reasons: "feature/exports feature/sso",
			rows: []state.PlatformTenantRefusal{refusal(23, "feature", "exports,sso", 19)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := customers.UpgradeSignal(tc.rows)
			var reasons []string
			for _, r := range got.Reasons {
				reasons = append(reasons, r.Kind+"/"+r.Feature)
			}
			if got.Signal != tc.signal || got.Days != tc.days || got.Refusals != tc.total || strings.Join(reasons, " ") != tc.reasons || got.Reasons == nil {
				t.Fatalf("signal = %+v", got)
			}
		})
	}
	got := customers.UpgradeSignal([]state.PlatformTenantRefusal{refusal(22, "feature", "a", 2), refusal(20, "feature", "a", 3)})
	if len(got.Reasons) != 1 || got.Reasons[0].Days != 2 || got.Reasons[0].Refusals != 5 || got.LastRefusedAt.Day() != 22 {
		t.Fatalf("one reason over two days = %+v, last %v", got.Reasons, got.LastRefusedAt)
	}
}

// adr: 20261223120000 — a reason's days are distinct days, and one limit of
// the customer's own keeps a plan from being the fix.
func TestUpgradeSignalReasons(t *testing.T) {
	plan, own := refusal(22, "ai_tokens", "", 1), refusal(23, "ai_tokens", "", 1)
	plan.Limit, plan.DefaultLimit = 300, 500
	own.Limit, own.DefaultLimit, own.OwnLimit = 100, 200, true
	got := customers.UpgradeSignal([]state.PlatformTenantRefusal{refusal(22, "feature", "sso", 1), refusal(22, "feature", "exports,sso", 1), plan})
	for _, r := range got.Reasons {
		if r.Days != 1 || r.Feature == "sso" && r.Refusals != 2 || r.Kind == "ai_tokens" && (r.OwnLimit || r.Limit != 300 || r.DefaultLimit != 500) {
			t.Errorf("reason = %+v", r)
		}
	}
	if got = customers.UpgradeSignal([]state.PlatformTenantRefusal{plan, own}); !got.Reasons[0].OwnLimit || got.Reasons[0].Limit != 300 || got.Reasons[0].DefaultLimit != 200 {
		t.Errorf("mixed limits = %+v", got.Reasons)
	}
}

// adr: 20261223120000 — §5: once per UTC day, and only after a refusal the
// last signal did not count. The refusals here end on the 22nd at 09:00.
func TestUpgradeSignalDue(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	signal := customers.UpgradeSignal([]state.PlatformTenantRefusal{refusal(20, "feature", "a", 1), refusal(22, "feature", "a", 1)})
	at := func(day, hour int) time.Time { return time.Date(2026, 12, day, hour, 0, 0, 0, time.UTC) }
	mark := func(published, refused time.Time) state.PlatformTenantUpgradeMark {
		return state.PlatformTenantUpgradeMark{PublishedAt: published, RefusedThrough: refused}
	}
	for name, tc := range map[string]struct {
		last state.PlatformTenantUpgradeMark
		due  bool
	}{
		"never published":              {due: true},
		"refused again since":          {last: mark(at(22, 8), at(22, 7)), due: true},
		"not refused since":            {last: mark(at(22, 10), at(22, 9))},
		"counted after the pass began": {last: mark(at(22, 8), at(22, 9))},
		"already published today":      {last: mark(at(23, 1), at(22, 8))},
		"published today, before more": {last: mark(at(23, 0), at(20, 9))},
	} {
		if got := customers.UpgradeDue(signal, tc.last, now); got != tc.due {
			t.Errorf("%s: due = %v", name, got)
		}
	}
	stray := customers.UpgradeSignal([]state.PlatformTenantRefusal{refusal(22, "feature", "a", 1)})
	if customers.UpgradeDue(stray, state.PlatformTenantUpgradeMark{}, now) {
		t.Error("a stray refusal is due")
	}
}

// adr: 20261223120000 — §5: signals first, then the most refusals.
func TestRankByUpgrade(t *testing.T) {
	got := customers.Rank(customers.RankInputs{Sort: api.Customer360SortUpgrade,
		Tenants: []state.PlatformTenant{{ID: "none", Name: "A"}, {ID: "few", Name: "B"}, {ID: "stray", Name: "C"}, {ID: "many", Name: "D"}},
		Upgrades: map[string]api.CustomerUpgradeSummary{"stray": {Refusals: 19, Days: 1}, "few": {Signal: true, Refusals: 2, Days: 2},
			"many": {Signal: true, Refusals: 40, Days: 1}}})
	var order []string
	for _, c := range got {
		order = append(order, c.Customer.ID)
	}
	if !slices.Equal(order, []string{"many", "few", "stray", "none"}) || got[3].UpgradeSignal != nil || !got[0].UpgradeSignal.Signal {
		t.Fatalf("order = %v, entries %+v", order, got)
	}
}
