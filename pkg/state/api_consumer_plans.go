package state

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/lazyregexp"
)

// APIConsumerPlan is a named consumer plan (ADR-953): enforcement limits
// plus its own rate-card history (APIConsumerRateCard.PlanID). App-wide
// cards are the default plan. Zero limits mean unlimited.
type APIConsumerPlan struct {
	ID                   string
	AccountID            string
	AppID                string
	Name                 string
	MaxRequestsPerMinute int64
	MaxUnitsPerMonth     int64
	// AlertThresholdsPercent are ascending percentages of MaxUnitsPerMonth
	// at which a consumer.usage_threshold webhook fires (ADR-849).
	AlertThresholdsPercent []int32
	// RouteLimits cap single billing routes, such as one MCP tool, per
	// consumer (ADR-20261123192254). Keys are billing route labels.
	RouteLimits map[string]APIConsumerPlanRouteLimit
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// APIConsumerPlanRouteLimit caps a consumer's requests on one billing route
// per UTC minute and per UTC month. Zero means unlimited; at least one is
// set. Every admitted request counts one, whatever the route's weight.
type APIConsumerPlanRouteLimit struct {
	MaxRequestsPerMinute int64 `json:"max_requests_per_minute,omitempty"`
	MaxRequestsPerMonth  int64 `json:"max_requests_per_month,omitempty"`
}

// MaxAPIConsumerPlanRouteLimits bounds a plan's route limits
// (api.APIConsumerPlanMaxRouteLimits).
const MaxAPIConsumerPlanRouteLimits = api.APIConsumerPlanMaxRouteLimits

// apiConsumerPlanRouteLimitsDocs explains plan route limits.
const apiConsumerPlanRouteLimitsDocs = "https://gregale.dev/docs/api-monetization#route-limits"

// ValidateAPIConsumerPlanRouteLimits checks a plan's route limits.
func ValidateAPIConsumerPlanRouteLimits(limits map[string]APIConsumerPlanRouteLimit) error {
	if len(limits) > MaxAPIConsumerPlanRouteLimits {
		return fmt.Errorf("consumer plan: %d route limits exceed the limit of %d; see %s", len(limits), MaxAPIConsumerPlanRouteLimits, apiConsumerPlanRouteLimitsDocs)
	}
	for route, limit := range limits {
		if !ValidBillingRoute(route) {
			return fmt.Errorf("consumer plan: route limit %q is not a \"METHOD /template\" route", route)
		}
		if limit.MaxRequestsPerMinute < 0 || limit.MaxRequestsPerMonth < 0 || limit.MaxRequestsPerMinute == 0 && limit.MaxRequestsPerMonth == 0 {
			return fmt.Errorf("consumer plan: route limit %q needs a positive per-minute or per-month limit", route)
		}
	}
	return nil
}

// APIConsumerPlanAssignment moves one consumer onto a plan from a UTC
// minute. Assignments are append-only; an empty PlanID returns the consumer
// to the default plan.
type APIConsumerPlanAssignment struct {
	ID            string
	AccountID     string
	AppID         string
	ConsumerID    string
	PlanID        string
	EffectiveFrom time.Time
	CreatedAt     time.Time
}

// APIConsumerPlanPolicy is what the gateway enforces for a consumer now:
// the current plan's limits and its current card's route weights, so the
// monthly cap counts the same weighted units as billing.
type APIConsumerPlanPolicy struct {
	PlanID               string
	AppID                string
	MaxRequestsPerMinute int64
	MaxUnitsPerMonth     int64
	RouteWeights         map[string]int64
	// RouteLimits are the plan's per-route caps (ADR-20261123192254).
	RouteLimits map[string]APIConsumerPlanRouteLimit
	// AlertThresholdsPercent are the plan's usage alert thresholds (ADR-849).
	AlertThresholdsPercent []int32
	// SpendCapped is set, on any plan, while the consumer's last spend check
	// this month found its amount due past its cap (ADR-1306); the cap,
	// amount due and currency explain the denial.
	SpendCapped        bool
	SpendCapMillicents int64
	SpendDueMillicents int64
	SpendCurrency      string
	// OverdueBlocked is set, on any plan, while the consumer has an
	// exported invoice its app's policy considers overdue (ADR-1315);
	// OverdueDueAt is that invoice's due date.
	OverdueBlocked bool
	OverdueDueAt   time.Time
	// Members are the consumer's active team members by ID; nil when the
	// consumer has no team (ADR-20261209184216 §5).
	Members map[string]APIConsumerPolicyMember
	// MemberID and MemberMonthlyUnitCap are one request's member and that
	// member's monthly unit cap (0 = none), set per request by the gateway.
	MemberID             string
	MemberMonthlyUnitCap int64
}

// APIConsumerPolicyMember is an active team member as admission sees it.
type APIConsumerPolicyMember struct {
	MonthlyUnitCap int64
	// Manager is an owner or admin, the only members a plan refusal offers
	// the team's upgrade link.
	Manager bool
}

func (p *APIConsumerPlanPolicy) attachSpendCap(c APIConsumerSpendCap, at time.Time) {
	monthStart, _ := creditMonth(at)
	if !c.CappedIn(monthStart) {
		return
	}
	p.SpendCapped, p.SpendCapMillicents, p.SpendCurrency = true, c.MonthlyCapMillicents, c.Currency
	if c.AmountDueMillicents != nil {
		p.SpendDueMillicents = *c.AmountDueMillicents
	}
}

// Limited reports whether admission must consult the counter.
func (p APIConsumerPlanPolicy) Limited() bool {
	return p.MaxRequestsPerMinute > 0 || p.MaxUnitsPerMonth > 0 || len(p.RouteLimits) > 0 || p.memberCapped()
}

func (p APIConsumerPlanPolicy) memberCapped() bool {
	return p.MemberID != "" && p.MemberMonthlyUnitCap > 0
}

// Units returns the weighted units one request on route consumes.
func (p APIConsumerPlanPolicy) Units(route string) int64 {
	if weight, ok := p.RouteWeights[route]; ok && weight > 0 {
		return weight
	}
	return 1
}

// APIConsumerPlanDecision is one admission outcome. Scope is "minute",
// "month", "route_minute", "route_month" or "member_month" (a team
// member's own cap, ADR-20261209184216 §5) when a limit denied the request.
type APIConsumerPlanDecision struct {
	Allowed           bool
	Scope             string
	Limit             int64
	Observed          int64
	RetryAfterSeconds int64
}

var (
	_ APIConsumerPlanStore = (*MemStore)(nil)
	_ APIConsumerPlanStore = (*PgStore)(nil)
)

// MaxAPIConsumerPlansPerApp bounds plans per app.
const MaxAPIConsumerPlansPerApp = 20

// APIConsumerPlanStore persists plans, assignments, and admission
// counters. Optional, like the other pricing stores.
type APIConsumerPlanStore interface {
	CreateAPIConsumerPlan(context.Context, APIConsumerPlan) (APIConsumerPlan, error)
	// UpdateAPIConsumerPlanLimits replaces a plan's limits. A nil
	// alertThresholds keeps the plan's alert thresholds; an empty one clears them.
	// A nil routeLimits keeps the plan's route limits; an empty one clears them.
	UpdateAPIConsumerPlanLimits(ctx context.Context, accountID, appID, planID string, perMinute, perMonth int64, alertThresholds []int32, routeLimits map[string]APIConsumerPlanRouteLimit) (APIConsumerPlan, error)
	GetAPIConsumerPlan(ctx context.Context, accountID, appID, planID string) (APIConsumerPlan, error)
	ListAPIConsumerPlans(ctx context.Context, accountID, appID string) ([]APIConsumerPlan, error)
	AssignAPIConsumerPlan(context.Context, APIConsumerPlanAssignment) (APIConsumerPlanAssignment, error)
	// ListAPIConsumerPlanAssignments returns a consumer's assignments,
	// oldest first.
	ListAPIConsumerPlanAssignments(ctx context.Context, accountID, appID, consumerID string) ([]APIConsumerPlanAssignment, error)
	GetAPIConsumerPlanPolicy(ctx context.Context, accountID, appID, consumerID string, at time.Time) (APIConsumerPlanPolicy, error)
	// AdmitAPIConsumerPlanRequest admits one request of units on billing
	// route against the plan's limits and the route's limit, if any.
	AdmitAPIConsumerPlanRequest(ctx context.Context, accountID, consumerID string, policy APIConsumerPlanPolicy, route string, units int64) (APIConsumerPlanDecision, error)
	// ListAPIConsumerUsageAlerts returns a consumer's recorded usage alerts,
	// newest first, at most limit.
	ListAPIConsumerUsageAlerts(ctx context.Context, accountID, appID, consumerID string, limit int) ([]APIConsumerUsageAlert, error)
}

var apiConsumerPlanNameRE = lazyregexp.New(`^[a-z0-9][a-z0-9-]{0,62}$`)

// ValidateAPIConsumerPlan checks a plan's name and limits.
func ValidateAPIConsumerPlan(plan APIConsumerPlan) error {
	if !apiConsumerPlanNameRE.MatchString(plan.Name) {
		return fmt.Errorf("consumer plan: name must be 1-63 lowercase letters, digits, or hyphens")
	}
	if plan.MaxRequestsPerMinute < 0 || plan.MaxUnitsPerMonth < 0 {
		return fmt.Errorf("consumer plan: limits must be non-negative")
	}
	if err := ValidateAPIConsumerPlanRouteLimits(plan.RouteLimits); err != nil {
		return err
	}
	return validateAPIConsumerPlanAlerts(plan.AlertThresholdsPercent, plan.MaxUnitsPerMonth)
}

func validateAPIConsumerPlanAssignment(a APIConsumerPlanAssignment) error {
	for name, value := range map[string]string{"account_id": a.AccountID, "app_id": a.AppID, "consumer_id": a.ConsumerID} {
		if _, err := uuid.Parse(value); err != nil {
			return fmt.Errorf("consumer plan assignment: %s must be a UUID: %w", name, err)
		}
	}
	if a.PlanID != "" {
		if _, err := uuid.Parse(a.PlanID); err != nil {
			return fmt.Errorf("consumer plan assignment: plan_id must be a UUID: %w", err)
		}
	}
	if a.EffectiveFrom.IsZero() || !a.EffectiveFrom.Equal(a.EffectiveFrom.UTC().Truncate(time.Minute)) {
		return fmt.Errorf("consumer plan assignment: effective_from must be a UTC minute")
	}
	return nil
}

// planAdmissionCounter is one consumer's admission window state.
type planAdmissionCounter struct {
	MinuteStart time.Time
	MinuteUsed  int64
	MonthStart  time.Time
	MonthUsed   int64
}

// decidePlanAdmission applies one request of units at now. It resets
// expired windows, denies a request that would exceed a limit without
// consuming anything, and otherwise consumes one request and the units.
//
// crossed lists the alert thresholds this request crossed (ADR-849): those
// the admitted units reached, or 100 when the monthly limit denied it.
func decidePlanAdmission(counter planAdmissionCounter, policy APIConsumerPlanPolicy, units int64, now time.Time) (next planAdmissionCounter, decision APIConsumerPlanDecision, crossed []int32) {
	now = now.UTC()
	minute := now.Truncate(time.Minute)
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	if !counter.MinuteStart.Equal(minute) {
		counter.MinuteStart, counter.MinuteUsed = minute, 0
	}
	if !counter.MonthStart.Equal(month) {
		counter.MonthStart, counter.MonthUsed = month, 0
	}
	if policy.MaxRequestsPerMinute > 0 && counter.MinuteUsed+1 > policy.MaxRequestsPerMinute {
		return counter, APIConsumerPlanDecision{Scope: "minute", Limit: policy.MaxRequestsPerMinute, Observed: counter.MinuteUsed,
			RetryAfterSeconds: max(1, int64(minute.Add(time.Minute).Sub(now).Seconds()))}, nil
	}
	if policy.MaxUnitsPerMonth > 0 && counter.MonthUsed+units > policy.MaxUnitsPerMonth {
		if slices.Contains(policy.AlertThresholdsPercent, 100) {
			crossed = []int32{100}
		}
		return counter, APIConsumerPlanDecision{Scope: "month", Limit: policy.MaxUnitsPerMonth, Observed: counter.MonthUsed,
			RetryAfterSeconds: max(1, int64(month.AddDate(0, 1, 0).Sub(now).Seconds()))}, crossed
	}
	before := counter.MonthUsed
	counter.MinuteUsed++
	counter.MonthUsed += units
	return counter, APIConsumerPlanDecision{Allowed: true},
		crossedUsageAlertThresholds(policy.AlertThresholdsPercent, policy.MaxUnitsPerMonth, before, counter.MonthUsed)
}

// decideRouteAdmission applies one request on a limited route at now, like
// decidePlanAdmission: expired windows reset, a request past either limit
// is denied without consuming anything. Scope is "route_minute" or
// "route_month" on denial.
func decideRouteAdmission(counter planAdmissionCounter, limit APIConsumerPlanRouteLimit, now time.Time) (planAdmissionCounter, APIConsumerPlanDecision) {
	now = now.UTC()
	minute := now.Truncate(time.Minute)
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	if !counter.MinuteStart.Equal(minute) {
		counter.MinuteStart, counter.MinuteUsed = minute, 0
	}
	if !counter.MonthStart.Equal(month) {
		counter.MonthStart, counter.MonthUsed = month, 0
	}
	if limit.MaxRequestsPerMinute > 0 && counter.MinuteUsed+1 > limit.MaxRequestsPerMinute {
		return counter, APIConsumerPlanDecision{Scope: "route_minute", Limit: limit.MaxRequestsPerMinute, Observed: counter.MinuteUsed,
			RetryAfterSeconds: max(1, int64(minute.Add(time.Minute).Sub(now).Seconds()))}
	}
	if limit.MaxRequestsPerMonth > 0 && counter.MonthUsed+1 > limit.MaxRequestsPerMonth {
		return counter, APIConsumerPlanDecision{Scope: "route_month", Limit: limit.MaxRequestsPerMonth, Observed: counter.MonthUsed,
			RetryAfterSeconds: max(1, int64(month.AddDate(0, 1, 0).Sub(now).Seconds()))}
	}
	counter.MinuteUsed++
	counter.MonthUsed++
	return counter, APIConsumerPlanDecision{Allowed: true}
}

// decideMemberAdmission applies one request of units to a team member's
// monthly cap at now, like decidePlanAdmission: the expired month resets,
// a request past the cap is denied ("member_month") without consuming.
func decideMemberAdmission(counter planAdmissionCounter, limit, units int64, now time.Time) (planAdmissionCounter, APIConsumerPlanDecision) {
	now = now.UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	if !counter.MonthStart.Equal(month) {
		counter.MonthStart, counter.MonthUsed = month, 0
	}
	if counter.MonthUsed+units > limit {
		return counter, APIConsumerPlanDecision{Scope: "member_month", Limit: limit, Observed: counter.MonthUsed,
			RetryAfterSeconds: max(1, int64(month.AddDate(0, 1, 0).Sub(now).Seconds()))}
	}
	counter.MonthUsed += units
	return counter, APIConsumerPlanDecision{Allowed: true}
}

// --- MemStore ---

func (m *MemStore) CreateAPIConsumerPlan(_ context.Context, plan APIConsumerPlan) (APIConsumerPlan, error) {
	if err := ValidateAPIConsumerPlan(plan); err != nil {
		return APIConsumerPlan{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for _, existing := range m.apiConsumerPlans {
		if existing.AppID == plan.AppID {
			count++
			if existing.Name == plan.Name {
				return APIConsumerPlan{}, ErrConflict
			}
		}
	}
	if count >= MaxAPIConsumerPlansPerApp {
		return APIConsumerPlan{}, ErrConflict
	}
	now := time.Now().UTC()
	plan.AlertThresholdsPercent = normalizeAPIConsumerPlanAlerts(plan.AlertThresholdsPercent)
	plan.RouteLimits = normalizeAPIConsumerPlanRouteLimits(plan.RouteLimits)
	plan.ID, plan.CreatedAt, plan.UpdatedAt = uuid.NewString(), now, now
	m.apiConsumerPlans[plan.ID] = plan
	return plan, nil
}

func (m *MemStore) UpdateAPIConsumerPlanLimits(_ context.Context, accountID, appID, planID string, perMinute, perMonth int64, alertThresholds []int32, routeLimits map[string]APIConsumerPlanRouteLimit) (APIConsumerPlan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	plan, ok := m.apiConsumerPlans[planID]
	if !ok || plan.AccountID != accountID || plan.AppID != appID {
		return APIConsumerPlan{}, ErrNotFound
	}
	plan.MaxRequestsPerMinute, plan.MaxUnitsPerMonth = perMinute, perMonth
	if alertThresholds != nil {
		plan.AlertThresholdsPercent = normalizeAPIConsumerPlanAlerts(alertThresholds)
	}
	if routeLimits != nil {
		plan.RouteLimits = normalizeAPIConsumerPlanRouteLimits(routeLimits)
	}
	if err := ValidateAPIConsumerPlan(plan); err != nil {
		return APIConsumerPlan{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	plan.UpdatedAt = time.Now().UTC()
	m.apiConsumerPlans[planID] = plan
	return plan, nil
}

func (m *MemStore) GetAPIConsumerPlan(_ context.Context, accountID, appID, planID string) (APIConsumerPlan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	plan, ok := m.apiConsumerPlans[planID]
	if !ok || plan.AccountID != accountID || plan.AppID != appID {
		return APIConsumerPlan{}, ErrNotFound
	}
	return plan, nil
}

func (m *MemStore) ListAPIConsumerPlans(_ context.Context, accountID, appID string) ([]APIConsumerPlan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []APIConsumerPlan{}
	for _, plan := range m.apiConsumerPlans {
		if plan.AccountID == accountID && plan.AppID == appID {
			out = append(out, plan)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (m *MemStore) AssignAPIConsumerPlan(_ context.Context, a APIConsumerPlanAssignment) (APIConsumerPlanAssignment, error) {
	if err := validateAPIConsumerPlanAssignment(a); err != nil {
		return APIConsumerPlanAssignment{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if a.PlanID != "" {
		plan, ok := m.apiConsumerPlans[a.PlanID]
		if !ok || plan.AccountID != a.AccountID || plan.AppID != a.AppID {
			return APIConsumerPlanAssignment{}, ErrNotFound
		}
	}
	for _, existing := range m.apiConsumerPlanAssignments {
		if existing.ConsumerID == a.ConsumerID && existing.EffectiveFrom.Equal(a.EffectiveFrom) {
			return APIConsumerPlanAssignment{}, ErrConflict
		}
	}
	a.ID, a.CreatedAt = uuid.NewString(), time.Now().UTC()
	m.apiConsumerPlanAssignments[a.ID] = a
	return a, nil
}

func (m *MemStore) ListAPIConsumerPlanAssignments(_ context.Context, accountID, appID, consumerID string) ([]APIConsumerPlanAssignment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.planAssignmentsLocked(accountID, appID, consumerID), nil
}

func (m *MemStore) planAssignmentsLocked(accountID, appID, consumerID string) []APIConsumerPlanAssignment {
	out := []APIConsumerPlanAssignment{}
	for _, a := range m.apiConsumerPlanAssignments {
		if a.AccountID == accountID && a.AppID == appID && a.ConsumerID == consumerID {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].EffectiveFrom.Before(out[j].EffectiveFrom) })
	return out
}

func (m *MemStore) GetAPIConsumerPlanPolicy(_ context.Context, accountID, appID, consumerID string, at time.Time) (APIConsumerPlanPolicy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	planID := ""
	for _, a := range m.planAssignmentsLocked(accountID, appID, consumerID) {
		if !a.EffectiveFrom.After(at) {
			planID = a.PlanID
		}
	}
	var policy APIConsumerPlanPolicy
	if c, ok := m.apiConsumerSpendCaps[consumerID]; ok && c.AccountID == accountID {
		policy.attachSpendCap(c, at)
	}
	if hold, ok := m.apiConsumerOverdueHold(consumerID); ok && hold.AccountID == accountID {
		policy.OverdueBlocked, policy.OverdueDueAt = true, hold.DueAt
	}
	for _, mem := range m.apiConsumerMembers {
		if mem.AccountID == accountID && mem.ConsumerID == consumerID && mem.Status == APIConsumerMemberActive {
			if policy.Members == nil {
				policy.Members = map[string]APIConsumerPolicyMember{}
			}
			policy.Members[mem.ID] = APIConsumerPolicyMember{MonthlyUnitCap: mem.MonthlyUnitCap,
				Manager: mem.Role == APIConsumerMemberOwner || mem.Role == APIConsumerMemberAdmin}
		}
	}
	plan, ok := m.apiConsumerPlans[planID]
	if planID == "" || !ok {
		return policy, nil
	}
	policy.PlanID, policy.AppID, policy.MaxRequestsPerMinute = plan.ID, plan.AppID, plan.MaxRequestsPerMinute
	policy.MaxUnitsPerMonth, policy.AlertThresholdsPercent = plan.MaxUnitsPerMonth, slices.Clone(plan.AlertThresholdsPercent)
	policy.RouteLimits = maps.Clone(plan.RouteLimits)
	var current APIConsumerRateCard
	for _, card := range m.apiConsumerRateCards {
		if card.PlanID == plan.ID && !card.EffectiveFrom.After(at) && card.EffectiveFrom.After(current.EffectiveFrom) {
			current = card
		}
	}
	policy.RouteWeights = maps.Clone(current.RouteWeights)
	return policy, nil
}

func (m *MemStore) AdmitAPIConsumerPlanRequest(_ context.Context, accountID, consumerID string, policy APIConsumerPlanPolicy, route string, units int64) (APIConsumerPlanDecision, error) {
	if !policy.Limited() {
		return APIConsumerPlanDecision{Allowed: true}, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	routeKey := consumerID + "\x00" + route
	routeLimit, routeLimited := policy.RouteLimits[route]
	var routeCounter planAdmissionCounter
	if routeLimited {
		var routeDecision APIConsumerPlanDecision
		routeCounter, routeDecision = decideRouteAdmission(m.apiConsumerPlanRouteAdmissions[routeKey], routeLimit, now)
		if !routeDecision.Allowed {
			return routeDecision, nil
		}
	}
	counter, decision, crossed := decidePlanAdmission(m.apiConsumerPlanAdmissions[consumerID], policy, units, now)
	var memberCounter planAdmissionCounter
	if decision.Allowed && policy.memberCapped() {
		var memberDecision APIConsumerPlanDecision
		memberCounter, memberDecision = decideMemberAdmission(m.apiConsumerMemberAdmissions[policy.MemberID], policy.MemberMonthlyUnitCap, units, now)
		if !memberDecision.Allowed {
			return memberDecision, nil
		}
	}
	if decision.Allowed {
		m.apiConsumerPlanAdmissions[consumerID] = counter
		if routeLimited {
			m.apiConsumerPlanRouteAdmissions[routeKey] = routeCounter
		}
		if policy.memberCapped() {
			if m.apiConsumerMemberAdmissions == nil {
				m.apiConsumerMemberAdmissions = map[string]planAdmissionCounter{}
			}
			m.apiConsumerMemberAdmissions[policy.MemberID] = memberCounter
		}
	}
	if len(crossed) > 0 {
		if err := m.recordAPIConsumerUsageAlertsLocked(accountID, consumerID, policy, counter, crossed, now); err != nil {
			return APIConsumerPlanDecision{}, err
		}
	}
	return decision, nil
}

// normalizeAPIConsumerPlanRouteLimits returns a copy, never nil, so stored
// and returned plans always carry an object.
func normalizeAPIConsumerPlanRouteLimits(limits map[string]APIConsumerPlanRouteLimit) map[string]APIConsumerPlanRouteLimit {
	out := make(map[string]APIConsumerPlanRouteLimit, len(limits))
	maps.Copy(out, limits)
	return out
}
