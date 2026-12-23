package state

import (
	"github.com/onebox-faas/faas/pkg/api"
)

// cohortEvent is one gregale.analytics event a cohort refresh publishes, in
// the {"type", "data"} shape PublishAnalyticsCohortEvents reads.
type cohortEvent struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

// cohortMembershipEvents diffs a refresh's members, before and after, into
// its gregale.analytics events (ADR-20261218100941): cohort.entered then
// cohort.left, each in customer ID order, at most
// api.AnalyticsCohortEventsPerRefresh, and one cohort.changed summary when
// the refresh changed more members than that. before and after are sorted.
func cohortMembershipEvents(c AnalyticsCohort, before, after []string) []cohortEvent {
	var entered, left []string
	i, j := 0, 0
	for i < len(before) || j < len(after) {
		switch {
		case j == len(after) || i < len(before) && before[i] < after[j]:
			left = append(left, before[i])
			i++
		case i == len(before) || after[j] < before[i]:
			entered = append(entered, after[j])
			j++
		default:
			i++
			j++
		}
	}
	var out []cohortEvent
	add := func(typ string, ids []string) {
		for _, id := range ids {
			if len(out) == api.AnalyticsCohortEventsPerRefresh {
				return
			}
			out = append(out, cohortEvent{Type: typ, Data: api.CohortMemberEvent{CohortID: c.ID, Cohort: c.Key, TenantID: id}})
		}
	}
	add(api.AnalyticsEventCohortEntered, entered)
	add(api.AnalyticsEventCohortLeft, left)
	if changed := len(entered) + len(left); changed > api.AnalyticsCohortEventsPerRefresh {
		out = append(out, cohortEvent{Type: api.AnalyticsEventCohortChanged, Data: api.CohortChangedEvent{CohortID: c.ID, Cohort: c.Key,
			Entered: len(entered), Left: len(left), Published: len(out), Truncated: true}})
	}
	return out
}
