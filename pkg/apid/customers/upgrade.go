package customers

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// UpgradeSignal applies the signal rule (ADR-20261223120000 §3) to one
// tenant's refusals in the window. It suggests no plan.
func UpgradeSignal(rows []state.PlatformTenantRefusal) api.CustomerUpgradeSignal {
	out := api.CustomerUpgradeSignal{Reasons: []api.CustomerUpgradeReason{}}
	perDay := map[time.Time]int64{}
	type limit struct{ kind, feature string }
	at := map[limit]int{}
	var reasonDays []map[time.Time]bool // by index in Reasons
	for _, r := range rows {
		out.Refusals += r.Refusals
		perDay[r.Day] += r.Refusals
		if out.LastRefusedAt == nil || r.LastRefusedAt.After(*out.LastRefusedAt) {
			last := r.LastRefusedAt
			out.LastRefusedAt = &last
		}
		features := r.Features
		if len(features) == 0 {
			features = []string{""}
		}
		for _, feature := range features {
			key := limit{r.Kind, feature}
			i, ok := at[key]
			if !ok {
				i = len(out.Reasons)
				at[key] = i
				out.Reasons = append(out.Reasons, api.CustomerUpgradeReason{Kind: r.Kind, Feature: feature,
					PlanLimit: r.PlanLimit, DefaultLimit: r.DefaultLimit})
				reasonDays = append(reasonDays, map[time.Time]bool{})
			}
			reason := &out.Reasons[i]
			reason.Refusals += r.Refusals
			reasonDays[i][r.Day] = true
			reason.Days = len(reasonDays[i])
			reason.PlanLimit = reason.PlanLimit && r.PlanLimit
			if r.DefaultLimit > 0 && (reason.DefaultLimit == 0 || r.DefaultLimit < reason.DefaultLimit) {
				reason.DefaultLimit = r.DefaultLimit
			}
		}
	}
	out.Days = len(perDay)
	out.Signal = out.Days >= api.UpgradeSignalMinDays
	for _, n := range perDay {
		out.Signal = out.Signal || n >= api.UpgradeSignalDayRefusals
	}
	slices.SortFunc(out.Reasons, func(a, b api.CustomerUpgradeReason) int {
		return cmp.Or(cmp.Compare(b.Refusals, a.Refusals), strings.Compare(a.Kind, b.Kind), strings.Compare(a.Feature, b.Feature))
	})
	return out
}

// upgradeSince is the first UTC day of the signal window.
func upgradeSince(now time.Time) time.Time {
	return now.UTC().AddDate(0, 0, 1-api.UpgradeSignalWindowDays)
}

// upgradeDue reports whether a signal publishes at now: at most once per UTC
// day, and only after a refusal the last one did not count (§5).
func upgradeDue(s api.CustomerUpgradeSignal, last state.PlatformTenantUpgradeMark, now time.Time) bool {
	if !s.Signal || s.LastRefusedAt == nil {
		return false
	}
	return last.PublishedAt.IsZero() ||
		last.PublishedAt.UTC().Format(time.DateOnly) < now.UTC().Format(time.DateOnly) && s.LastRefusedAt.After(last.RefusedThrough)
}

func upgradeEvent(tenantID string, s api.CustomerUpgradeSignal) api.CustomerUpgradeSignalEvent {
	out := api.CustomerUpgradeSignalEvent{TenantID: tenantID, Refusals: s.Refusals, Days: s.Days, Kinds: []string{}, Features: []string{}}
	for _, r := range s.Reasons {
		if !slices.Contains(out.Kinds, r.Kind) {
			out.Kinds = append(out.Kinds, r.Kind)
		}
		if r.Feature != "" {
			out.Features = append(out.Features, r.Feature)
		}
	}
	if s.SuggestedPlan != nil {
		out.SuggestedPlanID = s.SuggestedPlan.PlanID
	}
	return out
}

// PublishUpgradeSignals publishes customer.upgrade_signal for each of the
// account's tenants that is one and is due at now, and returns how many. A
// tenant that fails is logged and tried again on the next pass.
func (s *Service) PublishUpgradeSignals(ctx context.Context, acct state.Account, now time.Time) (int, error) {
	store, ok := s.Host.Store().(state.PlatformTenantRefusalStore)
	if !ok {
		return 0, nil
	}
	refusals, err := store.PlatformTenantUpgradeRefusals(ctx, acct.ID, "", upgradeSince(now), now)
	if err != nil || len(refusals) == 0 {
		return 0, err
	}
	published, err := store.PlatformTenantUpgradeSignals(ctx, acct.ID)
	if err != nil {
		return 0, err
	}
	sent := 0
	var failed error
	for id, rows := range refusals {
		signal := UpgradeSignal(rows)
		if !upgradeDue(signal, published[id], now) {
			continue
		}
		if signal.SuggestedPlan, err = s.Host.SuggestPlan(ctx, acct, id, signal.Reasons); err == nil {
			err = store.PublishPlatformTenantUpgradeSignal(ctx, acct.ID,
				state.PlatformTenantUpgradeMark{PublishedAt: now, RefusedThrough: *signal.LastRefusedAt}, upgradeEvent(id, signal))
		}
		switch {
		case err == nil:
			sent++
		case !errors.Is(err, state.ErrNotFound):
			failed = errors.Join(failed, fmt.Errorf("tenant %s: %w", id, err))
		}
	}
	return sent, failed
}

// upgradeSignal reads what the customer was refused when the capability is
// on; a customer refused nothing has an empty part.
func (g *gather) upgradeSignal() {
	store, ok := g.s.Host.Store().(state.PlatformTenantRefusalStore)
	if !ok || !g.s.Host.UpgradeSignalsEnabled(g.r, g.acct) {
		return
	}
	refusals, err := store.PlatformTenantUpgradeRefusals(g.ctx, g.acct.ID, g.in.Tenant.ID, upgradeSince(g.in.Now), g.in.Now)
	if err != nil {
		g.missing(PartUpgradeSignal, err)
		return
	}
	out := UpgradeSignal(refusals[g.in.Tenant.ID])
	if len(out.Reasons) > 0 {
		if out.SuggestedPlan, err = g.s.Host.SuggestPlan(g.ctx, g.acct, g.in.Tenant.ID, out.Reasons); err != nil {
			// Without the plan the part would read as "no plan helps".
			g.missing(PartUpgradeSignal, err)
			return
		}
	}
	g.in.UpgradeSignal = &out
}

// upgrades sums every tenant's refusals when the capability is on.
func (l *lister) upgrades() {
	store, ok := l.s.Host.Store().(state.PlatformTenantRefusalStore)
	if !ok || !l.in.UpgradeOn {
		return
	}
	refusals, err := store.PlatformTenantUpgradeRefusals(l.ctx, l.acct.ID, "", upgradeSince(l.out.AsOf), l.out.AsOf)
	if err != nil {
		l.missing(PartUpgradeSignal, err)
		return
	}
	l.in.Upgrades = make(map[string]api.CustomerUpgradeSummary, len(refusals))
	for id, rows := range refusals {
		l.in.Upgrades[id] = UpgradeSignal(rows).CustomerUpgradeSummary
	}
}

// compareUpgrade ranks signals first, then the most refusals.
func compareUpgrade(a, b *api.CustomerUpgradeSummary) int {
	rank := func(s *api.CustomerUpgradeSummary) (int, int64) {
		switch {
		case s == nil:
			return 0, 0
		case s.Signal:
			return 2, s.Refusals
		}
		return 1, s.Refusals
	}
	ar, an := rank(a)
	br, bn := rank(b)
	return cmp.Or(cmp.Compare(br, ar), cmp.Compare(bn, an))
}
