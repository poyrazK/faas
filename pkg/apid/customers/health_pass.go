package customers

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// ScoreAccountHealth scores the account's active platform tenants at now,
// stores each score and publishes the gregale.customers events it causes
// (ADR-20261220191127 §2, §3). It scores at most
// api.CustomerHealthTenantsPerPass tenants, oldest score first, and returns
// how many it stored. A failed read of usage, issues or billing stores
// nothing: a partial read would move scores and publish false events. Margin
// the pass cannot read keeps each tenant's last margin signal.
func (s *Service) ScoreAccountHealth(ctx context.Context, acct state.Account, now time.Time) (int, error) {
	health, ok := s.Host.Store().(state.PlatformTenantHealthStore)
	if !ok {
		return 0, nil
	}
	now = now.UTC()
	p := healthPass{s: s, ctx: ctx, acct: acct, now: now, store: health}
	if err := p.read(); err != nil {
		return 0, err
	}
	stored := 0
	for _, t := range p.tenants {
		saved, err := p.score(t)
		if err != nil {
			return stored, err
		}
		if saved {
			stored++
		}
	}
	return stored, nil
}

type healthPass struct {
	s     *Service
	ctx   context.Context
	acct  state.Account
	now   time.Time
	store state.PlatformTenantHealthStore

	tenants  []state.PlatformTenant
	stored   map[string]state.PlatformTenantHealth
	days     map[string][]state.PlatformTenantHealthDay
	last     map[string]int64 // requests in the last window
	prior    map[string]int64 // requests in the window before
	worse    map[string]int
	issues   map[string]state.Customer360IssueCount
	signals  state.PlatformTenantHealthSignals
	negative map[string]bool // nil: margin unread
}

func (p *healthPass) read() error {
	tenants, ok := p.s.Host.Store().(state.PlatformTenantStore)
	c360, ok2 := p.s.Host.Store().(state.Customer360Store)
	if !ok || !ok2 {
		return nil
	}
	var err error
	if p.stored, err = p.store.AccountPlatformTenantHealth(p.ctx, p.acct.ID); err != nil {
		return err
	}
	if err := p.readTenants(tenants); err != nil {
		return err
	}
	if p.days, err = p.store.AccountPlatformTenantHealthDays(p.ctx, p.acct.ID, p.now.Add(-api.CustomerHealthDropWindow)); err != nil {
		return err
	}
	if err := p.readUsage(c360); err != nil {
		return err
	}
	if err := p.readIssues(c360); err != nil {
		return err
	}
	if p.signals, err = p.store.PlatformTenantHealthSignals(p.ctx, p.acct.ID, p.now, p.now.Add(-api.CustomerHealthWindow),
		api.CustomerHealthTrialEndingAhead); err != nil {
		return err
	}
	p.readMargins()
	return nil
}

// readTenants lists the account's tenants, oldest score first (never scored
// first), at most api.CustomerHealthTenantsPerPass.
func (p *healthPass) readTenants(store state.PlatformTenantStore) error {
	const page = 500
	for offset := 0; ; offset += page {
		rows, err := store.ListPlatformTenants(p.ctx, p.acct.ID, page, offset)
		if err != nil {
			return fmt.Errorf("list platform tenants: %w", err)
		}
		p.tenants = append(p.tenants, rows...)
		if len(rows) < page {
			break
		}
	}
	slices.SortStableFunc(p.tenants, func(a, b state.PlatformTenant) int {
		return p.stored[a.ID].ComputedAt.Compare(p.stored[b.ID].ComputedAt)
	})
	if len(p.tenants) > api.CustomerHealthTenantsPerPass {
		p.tenants = p.tenants[:api.CustomerHealthTenantsPerPass]
	}
	return nil
}

func (p *healthPass) readUsage(store state.Customer360Store) error {
	mid, from := p.now.Add(-api.CustomerHealthWindow), p.now.Add(-2*api.CustomerHealthWindow)
	last, err := store.Customer360AccountUsage(p.ctx, p.acct.ID, mid, p.now)
	if err != nil {
		return fmt.Errorf("customer usage: %w", err)
	}
	prior, err := store.Customer360AccountUsage(p.ctx, p.acct.ID, from, mid)
	if err != nil {
		return fmt.Errorf("customer usage: %w", err)
	}
	apps := []string{}
	for _, u := range last {
		if !slices.Contains(apps, u.AppID) {
			apps = append(apps, u.AppID)
		}
	}
	traffic, err := store.Customer360AppTraffic(p.ctx, p.acct.ID, apps, mid, p.now)
	if err != nil {
		return fmt.Errorf("app traffic: %w", err)
	}
	p.last, p.prior, p.worse = map[string]int64{}, map[string]int64{}, map[string]int{}
	for _, u := range last {
		p.last[u.TenantID] += u.Requests
		if Health(u.Customer360AppUsage, traffic[u.AppID]).Verdict == api.Customer360HealthWorse {
			p.worse[u.TenantID]++
		}
	}
	for _, u := range prior {
		p.prior[u.TenantID] += u.Requests
	}
	return nil
}

func (p *healthPass) readIssues(store state.Customer360Store) error {
	apps, err := p.s.Host.Store().ListApps(p.ctx, p.acct.ID)
	if err != nil {
		return fmt.Errorf("list apps: %w", err)
	}
	ids := make([]string, 0, len(apps))
	for _, a := range apps {
		ids = append(ids, a.ID)
	}
	if p.issues, err = store.Customer360AccountIssueCounts(p.ctx, p.acct.ID, ids, p.now.Add(-api.CustomerHealthActiveWindow), p.now); err != nil {
		return fmt.Errorf("customer issues: %w", err)
	}
	return nil
}

// readMargins marks the tenants whose margin is below zero this UTC month or
// last; it leaves negative nil when either month cannot be read in full.
func (p *healthPass) readMargins() {
	start := time.Date(p.now.Year(), p.now.Month(), 1, 0, 0, 0, 0, time.UTC)
	negative := map[string]bool{}
	for _, month := range []time.Time{start, start.AddDate(0, -1, 0)} {
		entries, ok := p.s.monthNegatives(p.ctx, p.acct, month, p.now)
		if !ok {
			return
		}
		for _, e := range entries {
			negative[e.Customer.ID] = true
		}
	}
	p.negative = negative
}

func (p *healthPass) inputs(t state.PlatformTenant) HealthInputs {
	in := HealthInputs{RequestsLast: p.last[t.ID], RequestsPrior: p.prior[t.ID], WorseApps: p.worse[t.ID],
		OpenIssues: int(p.issues[t.ID].OpenIssues), LimitRefusals: p.signals.AILimitRefusals[t.ID],
		OverdueStatements: p.signals.OverdueStatements[t.ID], Suspended: t.Status == state.PlatformTenantSuspended}
	if trial, ok := p.signals.TrialsEnding[t.ID]; ok {
		in.TrialEndsAt, in.PlanAfterTrial = &trial.EndsAt, trial.PlanAfter
	}
	if p.negative != nil {
		in.NegativeMargin = p.negative[t.ID]
	} else if prev, ok := p.stored[t.ID]; ok {
		in.NegativeMargin = slices.ContainsFunc(prev.Owner.Reasons, func(r api.CustomerHealthReason) bool {
			return r.Code == api.CustomerHealthReasonNegativeMargin
		})
	}
	return in
}

// score scores one tenant. A tenant that was never scored and is not active
// stays without a row (unknown).
func (p *healthPass) score(t state.PlatformTenant) (bool, error) {
	in := p.inputs(t)
	prev, scored := p.stored[t.ID]
	if !scored && !healthActive(in) {
		return false, nil
	}
	owner, tenant := ScoreHealth(in, p.now)
	h := state.PlatformTenantHealth{AccountID: p.acct.ID, TenantID: t.ID, Owner: owner, Tenant: tenant, ComputedAt: p.now}
	if scored {
		h.Events, h.BandEventDay, h.DropEventDay = HealthEvents(t.ID, prev, p.days[t.ID], owner, p.now)
	}
	if err := p.store.SavePlatformTenantHealth(p.ctx, h); err != nil {
		return false, fmt.Errorf("save customer health: %w", err)
	}
	return true, nil
}

// healthActive: requests in the last api.CustomerHealthActiveWindow or a
// billing signal (§2).
func healthActive(in HealthInputs) bool {
	return in.RequestsLast > 0 || in.RequestsPrior > 0 || in.Suspended || in.OverdueStatements > 0 || in.TrialEndsAt != nil
}

// HealthEvents decides the events a new owner score publishes against the
// tenant's stored score and daily points (§3), and the event days to store:
// nil keeps the stored day. Each kind publishes at most once per UTC day; a
// band change to or from unknown publishes nothing.
func HealthEvents(tenantID string, prev state.PlatformTenantHealth, days []state.PlatformTenantHealthDay, owner api.CustomerHealth,
	now time.Time) (events []state.PlatformTenantHealthEvent, bandDay, dropDay *time.Time) {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	reasons := api.CustomerHealthReasonCodes(owner)
	if prev.Owner.Band != owner.Band && prev.Owner.Band != api.CustomerHealthUnknown && owner.Band != api.CustomerHealthUnknown &&
		!sameDay(prev.BandEventDay, today) {
		events = append(events, state.PlatformTenantHealthEvent{Type: api.CustomerEventHealthBandChanged,
			Data: api.CustomerHealthBandChangedEvent{TenantID: tenantID, Band: owner.Band, PreviousBand: prev.Owner.Band,
				Score: owner.Score, Reasons: reasons}})
		bandDay = &today
	}
	if owner.Band == api.CustomerHealthUnknown || sameDay(prev.DropEventDay, today) {
		return events, bandDay, dropDay
	}
	high, ok := highestPoint(days, today.Add(-api.CustomerHealthDropWindow))
	if prev.Owner.Band != api.CustomerHealthUnknown {
		high, ok = max(high, prev.Owner.Score), true
	}
	if ok && high-owner.Score >= api.CustomerHealthDropPoints {
		events = append(events, state.PlatformTenantHealthEvent{Type: api.CustomerEventHealthDropped,
			Data: api.CustomerHealthDroppedEvent{TenantID: tenantID, Score: owner.Score, FromScore: high, Reasons: reasons}})
		dropDay = &today
	}
	return events, bandDay, dropDay
}

// highestPoint is the highest known daily score from since.
func highestPoint(days []state.PlatformTenantHealthDay, since time.Time) (int, bool) {
	high, ok := 0, false
	for _, d := range days {
		if d.Day.Before(since) || d.Band == api.CustomerHealthUnknown {
			continue
		}
		high, ok = max(high, d.Score), true
	}
	return high, ok
}

func sameDay(day *time.Time, today time.Time) bool {
	return day != nil && day.Equal(today)
}
