package insights

import (
	"cmp"
	"context"
	"encoding/base64"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

// This is a fixed response page size, independent of the analytics query cap.
const analyticsAccountsPageSize = 25

type FunnelAccountsRequest struct {
	Funnel               api.InsightFunnelRequest        `json:"funnel"`
	Step                 int                             `json:"step"`
	Outcome              string                          `json:"outcome"`
	Sort                 string                          `json:"sort,omitempty"`
	After                string                          `json:"after,omitempty"`
	CohortRefreshedAt    *time.Time                      `json:"cohort_refreshed_at,omitempty"`
	FullConversionWindow bool                            `json:"full_conversion_window,omitempty"`
	Segment              *api.InsightFunnelSegmentFilter `json:"segment,omitempty"`
}

type FunnelAccountEvent struct {
	Step  int       `json:"step"`
	Event string    `json:"event"`
	At    time.Time `json:"at"`
}

type FunnelFollowingEvent struct {
	Event string    `json:"event"`
	At    time.Time `json:"at"`
}

type FunnelAccount struct {
	CustomerID   string                `json:"customer_id"`
	Name         string                `json:"name,omitempty"`
	ExternalRef  string                `json:"external_ref,omitempty"`
	Breakdown    string                `json:"breakdown,omitempty"`
	WindowEndsAt time.Time             `json:"window_ends_at"`
	Events       []FunnelAccountEvent  `json:"events"`
	NextEvent    *FunnelFollowingEvent `json:"next_event,omitempty"`
	ElapsedMS    *float64              `json:"elapsed_ms,omitempty"`
}

type FunnelAccountsPage struct {
	From       time.Time       `json:"from"`
	Until      time.Time       `json:"until"`
	AsOf       time.Time       `json:"as_of"`
	Total      int             `json:"total"`
	Accounts   []FunnelAccount `json:"accounts"`
	NextCursor string          `json:"next_cursor,omitempty"`
	Truncated  bool            `json:"truncated"`
}

// FunnelAccounts lists account units for a one-based step in the funnel.
// Missing next step means the same reached-minus-next-step population in the
// aggregate, including accounts whose conversion window remains open.
func FunnelAccounts(ctx context.Context, store Store, environmentID string, req FunnelAccountsRequest, r Range, now time.Time) (FunnelAccountsPage, error) {
	if req.Funnel.Unit != "" && req.Funnel.Unit != "customer" {
		return FunnelAccountsPage{}, invalid("account drill-down requires customer units")
	}
	if req.Funnel.ComparisonCohort != "" || (req.CohortRefreshedAt != nil && req.Funnel.Cohort == "") {
		return FunnelAccountsPage{}, invalid("select one cohort for account drill-down")
	}
	if req.Outcome != "reached" && req.Outcome != "missing_next" {
		return FunnelAccountsPage{}, invalid("outcome is reached or missing_next")
	}
	if req.Step < 1 || req.Step > len(req.Funnel.Steps) ||
		(req.Outcome == "missing_next" && req.Step == len(req.Funnel.Steps)) {
		return FunnelAccountsPage{}, invalid("step must exist and missing_next requires a following step")
	}
	var after string
	var afterTiming funnelTimingKey
	var err error
	switch req.Sort {
	case "":
		after, err = accountCursor(req.After)
	case "slowest":
		if req.Outcome != "reached" || req.Step < 2 {
			return FunnelAccountsPage{}, invalid("slowest requires a completed transition to step 2 or later")
		}
		afterTiming, err = parseFunnelTimingCursor(req.After)
	default:
		return FunnelAccountsPage{}, invalid("sort is slowest when provided")
	}
	if err != nil {
		return FunnelAccountsPage{}, err
	}

	if req.FullConversionWindow {
		if req.Funnel.From == nil || req.Funnel.Until == nil || !r.From.Equal(*req.Funnel.From) || !r.Until.Equal(*req.Funnel.Until) {
			return FunnelAccountsPage{}, invalid("the complete entry range must still be retained; rerun the period comparison")
		}
		window, err := funnelWindow(req.Funnel.Window)
		if err != nil {
			return FunnelAccountsPage{}, err
		}
		if r.Until.Add(window).After(now) {
			return FunnelAccountsPage{}, invalid("the full conversion window must have elapsed for all entries")
		}
	}
	query := FunnelQuery{EnvironmentID: environmentID, Request: req.Funnel, Range: r,
		cohortRefreshedAt: req.CohortRefreshedAt, fullConversionWindow: req.FullConversionWindow}
	var matchSegment func(string) bool
	if req.Segment != nil {
		matchSegment, err = funnelSegmentMatcher(*req.Segment)
		if err != nil {
			return FunnelAccountsPage{}, err
		}
		query.entryProperty = req.Segment.Property
	}
	run, err := runFunnel(ctx, store, query, true)
	if err != nil {
		return FunnelAccountsPage{}, err
	}
	result := FunnelAccountsPage{
		From: run.report.From, Until: run.report.Until, AsOf: now.UTC(),
		Truncated: run.report.Truncated, Accounts: make([]FunnelAccount, 0, analyticsAccountsPageSize),
	}
	if req.FullConversionWindow {
		result.AsOf = run.report.Until.Add(run.window)
	} else if run.report.Cohort != nil {
		result.AsOf = run.report.Until
	}
	var groups map[string]string
	if matchSegment != nil {
		run.traced = slices.DeleteFunc(run.traced, func(u *funnelUnit) bool { return !matchSegment(u.breakdown) })
	} else {
		groups = topValues(run.counts[0])
	}
	if req.Sort == "slowest" {
		addSlowFunnelAccounts(&result, run, req, groups, afterTiming)
		return result, nil
	}
	// Both stores return the first-step accounts in ID order. The walk retains
	// this order, including accounts that dropped out of later steps.
	for _, u := range run.traced {
		reached := len(u.matches)
		if reached < req.Step || (req.Outcome == "missing_next" && reached > req.Step) {
			continue
		}
		result.Total++
		if u.ref.CustomerID <= after {
			continue
		}
		if len(result.Accounts) == analyticsAccountsPageSize {
			result.NextCursor = result.Accounts[len(result.Accounts)-1].CustomerID
			continue
		}
		result.Accounts = append(result.Accounts, funnelAccount(u, req.Funnel, run.window, groups[u.breakdown]))
	}
	return result, nil
}

type funnelTimingKey struct {
	elapsed time.Duration
	id      string
}

func compareFunnelTiming(a, b funnelTimingKey) int {
	if order := cmp.Compare(b.elapsed, a.elapsed); order != 0 {
		return order
	}
	return strings.Compare(a.id, b.id)
}

func (key funnelTimingKey) cursor() string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(int64(key.elapsed), 10) + "/" + key.id))
}

func parseFunnelTimingCursor(raw string) (funnelTimingKey, error) {
	if raw == "" {
		return funnelTimingKey{}, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return funnelTimingKey{}, invalid("after must be a slowest account cursor")
	}
	nanos, id, ok := strings.Cut(string(decoded), "/")
	duration, durationErr := strconv.ParseInt(nanos, 10, 64)
	account, idErr := uuid.Parse(id)
	if !ok || durationErr != nil || idErr != nil || duration < 0 || time.Duration(duration) > api.AnalyticsFunnelMaxWindow {
		return funnelTimingKey{}, invalid("after must be a slowest account cursor")
	}
	return funnelTimingKey{elapsed: time.Duration(duration), id: account.String()}, nil
}

func addSlowFunnelAccounts(page *FunnelAccountsPage, run funnelRun, req FunnelAccountsRequest, groups map[string]string, after funnelTimingKey) {
	type timed struct {
		key  funnelTimingKey
		unit *funnelUnit
	}
	accounts := make([]timed, 0, len(run.traced))
	for _, u := range run.traced {
		if len(u.matches) < req.Step {
			continue
		}
		page.Total++
		key := funnelTimingKey{elapsed: u.matches[req.Step-1].Sub(u.matches[req.Step-2]), id: u.ref.CustomerID}
		if after.id == "" || compareFunnelTiming(key, after) > 0 {
			accounts = append(accounts, timed{key: key, unit: u})
		}
	}
	slices.SortFunc(accounts, func(a, b timed) int { return compareFunnelTiming(a.key, b.key) })
	if len(accounts) > analyticsAccountsPageSize {
		accounts = accounts[:analyticsAccountsPageSize]
		page.NextCursor = accounts[len(accounts)-1].key.cursor()
	}
	for _, account := range accounts {
		row := funnelAccount(account.unit, req.Funnel, run.window, groups[account.unit.breakdown])
		elapsed := durationMS(account.key.elapsed)
		row.ElapsedMS = &elapsed
		page.Accounts = append(page.Accounts, row)
	}
}

func funnelAccount(u *funnelUnit, funnel api.InsightFunnelRequest, window time.Duration, breakdown string) FunnelAccount {
	row := FunnelAccount{
		CustomerID: u.ref.CustomerID, Breakdown: breakdown, WindowEndsAt: u.first.Add(window),
		Events: make([]FunnelAccountEvent, 0, len(u.matches)),
	}
	for i, at := range u.matches {
		row.Events = append(row.Events, FunnelAccountEvent{Step: i + 1, Event: funnel.Steps[i].Event, At: at})
	}
	return row
}

func accountCursor(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return "", invalid("after must be an account cursor")
	}
	return id.String(), nil
}
