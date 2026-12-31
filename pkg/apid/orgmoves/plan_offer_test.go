// adr: 20261225143614
package orgmoves_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/orgmoves"
	"github.com/onebox-faas/faas/pkg/state"
)

// A refused move is about the target organization's plan. A client applies
// plan_upgrade to the caller's own account, or to the organization the move
// starts from, so the answer carries none and the hint names the target.
func TestMoveRefusalsOfferNoPlanUpgrade(t *testing.T) {
	hobby := api.MustLimitsFor(api.PlanHobby)
	target := state.Org{Slug: "acme"}
	for name, err := range map[string]error{
		"apps":        &state.QuotaError{Kind: state.QuotaErrorKindApps, Plan: api.PlanHobby, Limit: hobby.DeployedApps, Observed: hobby.DeployedApps + 1},
		"RAM":         &state.OrgResourceMoveRAMError{AppSlug: "web", RAMMB: hobby.RAMMB * 2, Limits: hobby},
		"crons":       &state.CronQuotaError{Scope: state.CronQuotaScopeApp, Limit: hobby.CronLimitPerApp, Observed: hobby.CronLimitPerApp + 1},
		"no crons":    &state.CronQuotaError{Scope: state.CronQuotaScopeApp},
		"alert rules": &state.AlertRuleQuotaError{Limit: 1, Observed: 2},
	} {
		if got := orgmoves.Problem(err, api.OrgMoveKindApp, "web", target, api.PlanHobby); got.Status < 400 || got.PlanUpgrade != nil || got.Hint == "" {
			t.Errorf("%s: %+v; want a hint and no offer", name, got)
		}
	}
}
