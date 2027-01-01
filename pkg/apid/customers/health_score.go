package customers

import (
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// HealthInputs are the signals of one platform tenant's health score
// (ADR-20261220191127 §1), read by the hourly pass.
type HealthInputs struct {
	// Requests in the last api.CustomerHealthWindow and in the one before.
	RequestsLast, RequestsPrior int64
	// WorseApps counts apps where Customer 360's verdict is worse.
	WorseApps int
	// OpenIssues counts unresolved issues linked to the tenant.
	OpenIssues int
	// LimitRefusals counts the UTC days in the last api.CustomerHealthWindow
	// on which an AI limit or the request budget refused the tenant.
	LimitRefusals int64
	// NegativeMargin: the current or last month's margin is below zero.
	NegativeMargin bool
	// OverdueStatements counts statements past their due date and unpaid.
	OverdueStatements int
	// TrialEndsAt is a running trial's end; PlanAfterTrial is whether a plan
	// is assigned for after it.
	TrialEndsAt    *time.Time
	PlanAfterTrial bool
	Suspended      bool
}

// ScoreHealth scores one tenant at now. The owner's view counts every
// signal; the tenant's own view leaves out negative margin, which it must
// never learn (§4). Reasons are listed largest first, at most
// api.CustomerHealthMaxReasons.
func ScoreHealth(in HealthInputs, now time.Time) (owner, tenant api.CustomerHealth) {
	reasons := healthReasons(in, now)
	owner = healthFrom(in, reasons)
	tenant = healthFrom(in, slices.DeleteFunc(slices.Clone(reasons), func(r api.CustomerHealthReason) bool { return r.Private }))
	return owner, tenant
}

func healthFrom(in HealthInputs, reasons []api.CustomerHealthReason) api.CustomerHealth {
	if healthUnknown(in) {
		return api.CustomerHealth{Score: api.CustomerHealthMax, Band: api.CustomerHealthUnknown, Reasons: []api.CustomerHealthReason{}}
	}
	if in.Suspended {
		return api.CustomerHealth{Score: 0, Band: api.CustomerHealthCritical,
			Reasons: []api.CustomerHealthReason{{Code: api.CustomerHealthReasonSuspended, Points: api.CustomerHealthMax}}}
	}
	score := api.CustomerHealthMax
	for _, r := range reasons {
		score -= r.Points
	}
	score = max(score, 0)
	if len(reasons) > api.CustomerHealthMaxReasons {
		reasons = reasons[:api.CustomerHealthMaxReasons]
	}
	return api.CustomerHealth{Score: score, Band: api.CustomerHealthBand(score), Reasons: reasons}
}

// healthUnknown: no requests in either window and no billing signal.
func healthUnknown(in HealthInputs) bool {
	return in.RequestsLast == 0 && in.RequestsPrior == 0 && !in.Suspended &&
		in.OverdueStatements == 0 && in.TrialEndsAt == nil
}

func healthReasons(in HealthInputs, now time.Time) []api.CustomerHealthReason {
	var out []api.CustomerHealthReason
	add := func(code string, points int, observed *int64, private bool) {
		if points > 0 {
			out = append(out, api.CustomerHealthReason{Code: code, Points: points, Observed: observed, Private: private})
		}
	}
	if points, drop := usagePoints(in.RequestsLast, in.RequestsPrior); points > 0 {
		add(api.CustomerHealthReasonUsageDown, points, &drop, false)
	}
	if in.WorseApps > 0 {
		n := int64(in.WorseApps)
		add(api.CustomerHealthReasonErrorsWorse, api.CustomerHealthErrorsWorsePoints, &n, false)
	}
	if in.OpenIssues > 0 {
		n := int64(in.OpenIssues)
		add(api.CustomerHealthReasonOpenIssues, min(in.OpenIssues*api.CustomerHealthOpenIssuePoints, api.CustomerHealthOpenIssuesMax), &n, false)
	}
	if in.LimitRefusals > 0 {
		n := in.LimitRefusals
		add(api.CustomerHealthReasonLimitsHit, api.CustomerHealthLimitsHitPoints, &n, false)
	}
	if in.NegativeMargin {
		add(api.CustomerHealthReasonNegativeMargin, api.CustomerHealthNegMarginPoints, nil, true)
	}
	if in.OverdueStatements > 0 {
		n := int64(in.OverdueStatements)
		add(api.CustomerHealthReasonOverdue, api.CustomerHealthOverduePoints, &n, false)
	}
	if in.TrialEndsAt != nil && !in.PlanAfterTrial && in.TrialEndsAt.After(now) &&
		in.TrialEndsAt.Sub(now) <= api.CustomerHealthTrialEndingAhead {
		days := int64(in.TrialEndsAt.Sub(now) / (24 * time.Hour))
		add(api.CustomerHealthReasonTrialEnding, api.CustomerHealthTrialEndingPoints, &days, false)
	}
	// Largest first; equal points keep the order above.
	slices.SortStableFunc(out, func(a, b api.CustomerHealthReason) int { return b.Points - a.Points })
	return out
}

// usagePoints is the usage signal's points and the drop in whole percent.
// A tenant with no requests in the earlier window has no usage signal.
func usagePoints(last, prior int64) (int, int64) {
	if prior <= 0 || last >= prior {
		return 0, 0
	}
	drop := (prior - last) * 100 / prior
	switch {
	case last == 0:
		return api.CustomerHealthUsageStoppedPoints, 100
	case drop >= 50:
		return api.CustomerHealthUsageDown50Points, drop
	case drop >= 25:
		return api.CustomerHealthUsageDown25Points, drop
	}
	return 0, drop
}
