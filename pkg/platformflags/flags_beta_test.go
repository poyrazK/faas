package platformflags

import "testing"

// ADR-20261210122852 (amendment 4): flags, experiments and product analytics
// are beta. With no operator write, all five flags are on for every plan;
// Free's handlers, not the flags, refuse what needs events.
func TestFlagsBetaDefaultsByPlan(t *testing.T) {
	snap := NewSet(nil).Snapshot()
	for _, plan := range []string{"free", "hobby", "pro", "scale"} {
		subject := Subject{AccountID: "11111111-1111-4111-8111-111111111111", Plan: plan}
		for _, key := range []string{CustomerFlags, EdgeFlags, FlagNotifications, ProductAnalytics, SavedInsights} {
			if !snap.Enabled(key, subject) {
				t.Errorf("%s is off for a %s account", key, plan)
			}
		}
	}
}
