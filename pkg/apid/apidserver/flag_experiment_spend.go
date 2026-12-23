package apidserver

import (
	"sort"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// flagExperimentSpendResponse lists each variant's AI use and issue events
// per exposed customer, control first, with the change of each mean against
// control's (ADR-20261215190241 §3). Money stays in integer millicents: the
// mean cost is rounded half up, and the change is a ratio of integer totals.
func flagExperimentSpendResponse(control string, arms []state.FlagExperimentSpendArm) []api.FlagExperimentSpend {
	var base state.FlagExperimentSpendArm
	for _, a := range arms {
		if a.Variant == control {
			base = a
		}
	}
	// change is (total/exposed) / (baseTotal/baseExposed) - 1.
	change := func(variant string, total, exposed, baseTotal, baseExposed int64) *float64 {
		if variant == control || exposed == 0 || baseTotal == 0 || baseExposed == 0 {
			return nil
		}
		c := float64(total)*float64(baseExposed)/(float64(baseTotal)*float64(exposed)) - 1
		return &c
	}
	out := make([]api.FlagExperimentSpend, 0, len(arms))
	for _, a := range arms {
		var meanCost int64
		var issues float64
		if a.Exposed > 0 {
			meanCost = (2*a.AICostMillicents + a.Exposed) / (2 * a.Exposed)
			issues = float64(a.IssueEvents) / float64(a.Exposed)
		}
		out = append(out, api.FlagExperimentSpend{Variant: a.Variant, Exposed: a.Exposed,
			AI: api.FlagExperimentAISpend{CustomersWithAI: a.CustomersWithAI, Requests: a.AIRequests, Tokens: a.AITokens,
				CostMillicents: a.AICostMillicents, MeanCostMillicents: meanCost,
				ChangeVsControl: change(a.Variant, a.AICostMillicents, a.Exposed, base.AICostMillicents, base.Exposed)},
			Issues: api.FlagExperimentIssuesSpend{CustomersWithIssues: a.CustomersWithIssues, Events: a.IssueEvents,
				IssueDays: a.IssueDays, EventsPerCustomer: issues,
				ChangeVsControl: change(a.Variant, a.IssueEvents, a.Exposed, base.IssueEvents, base.Exposed)}})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Variant == control && out[j].Variant != control })
	return out
}
