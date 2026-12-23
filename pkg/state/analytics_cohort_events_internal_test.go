package state

import (
	"fmt"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// ADR-20261218100941 §5: entries then exits in ID order, at most the cap,
// then one cohort.changed summary with the full counts.
func TestCohortMembershipEventsCapAndSummary(t *testing.T) {
	c := AnalyticsCohort{ID: "cohort-1", Key: "power"}
	ids := func(prefix string, n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("%s%05d", prefix, i)
		}
		return out
	}
	if got := cohortMembershipEvents(c, []string{"a", "b"}, []string{"b", "c"}); len(got) != 2 ||
		got[0].Type != api.AnalyticsEventCohortEntered || got[0].Data.(api.CohortMemberEvent).TenantID != "c" ||
		got[1].Type != api.AnalyticsEventCohortLeft || got[1].Data.(api.CohortMemberEvent).TenantID != "a" {
		t.Fatalf("small diff = %+v", got)
	}
	if got := cohortMembershipEvents(c, []string{"a"}, []string{"a"}); len(got) != 0 {
		t.Fatalf("no change published %+v", got)
	}
	capN := api.AnalyticsCohortEventsPerRefresh
	got := cohortMembershipEvents(c, ids("l", 10), ids("n", capN))
	if len(got) != capN+1 {
		t.Fatalf("over the cap: %d events; want %d plus a summary", len(got), capN)
	}
	for _, e := range got[:capN] {
		if e.Type != api.AnalyticsEventCohortEntered {
			t.Fatalf("entries come first: %+v", e)
		}
	}
	summary, ok := got[capN].Data.(api.CohortChangedEvent)
	if !ok || got[capN].Type != api.AnalyticsEventCohortChanged || summary.Entered != capN || summary.Left != 10 ||
		summary.Published != capN || !summary.Truncated {
		t.Fatalf("summary = %+v", got[capN])
	}
	if got := cohortMembershipEvents(c, nil, ids("n", capN)); len(got) != capN || got[capN-1].Type == api.AnalyticsEventCohortChanged {
		t.Fatalf("exactly the cap publishes no summary: %d events", len(got))
	}
}
