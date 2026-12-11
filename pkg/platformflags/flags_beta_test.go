package platformflags

import "testing"

// ADR-20261210122852: flags, experiments and product analytics are beta. With
// no operator write, Flags, edge routing and flag notifications are on for
// every plan; product analytics and saved insights for the plans with events.
func TestFlagsBetaDefaultsByPlan(t *testing.T) {
	snap := NewSet(nil).Snapshot()
	everywhere := []string{CustomerFlags, EdgeFlags, FlagNotifications}
	withEvents := []string{ProductAnalytics, SavedInsights}
	for _, plan := range []string{"free", "hobby", "pro", "scale"} {
		subject := Subject{AccountID: "11111111-1111-4111-8111-111111111111", Plan: plan}
		for _, key := range everywhere {
			if !snap.Enabled(key, subject) {
				t.Errorf("%s is off for a %s account", key, plan)
			}
		}
		for _, key := range withEvents {
			if got, want := snap.Enabled(key, subject), plan != "free"; got != want {
				t.Errorf("%s for a %s account = %v, want %v", key, plan, got, want)
			}
		}
	}
}
