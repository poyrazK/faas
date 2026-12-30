package outreach

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/customers"
	"github.com/onebox-faas/faas/pkg/state"
)

// signals are what the triggers read about an account's tenants, by tenant
// ID.
type signals struct {
	billing  state.PlatformTenantHealthSignals
	health   map[string]state.PlatformTenantHealth
	refusals map[string][]state.PlatformTenantRefusal
}

// DraftAccount creates a message for each of the account's customers a
// trigger fires for at now, and returns how many (§1, §3). A customer whose
// Auth app has no key is skipped: it cannot be mailed. The store refuses one
// that would be too many (§4). A customer that fails is reported and tried
// again on the next pass.
func (s *Service) DraftAccount(ctx context.Context, acct state.Account, now time.Time) (int, error) {
	store, ok := s.Host.Store().(state.CustomerOutreachStore)
	if !ok {
		return 0, nil
	}
	settings, err := store.CustomerOutreachSettings(ctx, acct.ID)
	if err != nil {
		return 0, err
	}
	on := map[string]bool{}
	for _, setting := range settings {
		if setting.Mode != state.CustomerOutreachOff {
			on[setting.Trigger] = true
		}
	}
	for trigger := range on {
		on[trigger] = s.triggerAvailable(acct, trigger)
	}
	if !slices.Contains(slices.Collect(maps.Values(on)), true) {
		return 0, nil
	}
	targets, err := store.CustomerOutreachTargets(ctx, acct.ID, "", "")
	if err != nil {
		return 0, err
	}
	maps.DeleteFunc(targets, func(_ string, t state.CustomerOutreachTarget) bool { return len(t.KeySealed) == 0 })
	if len(targets) == 0 {
		return 0, nil
	}
	sig, err := s.readSignals(ctx, acct, on, now)
	if err != nil {
		return 0, err
	}
	created := 0
	var failed error
	for _, id := range slices.Sorted(maps.Keys(targets)) {
		made, err := s.draftTenant(ctx, store, acct, id, targets[id], sig, on, now)
		if made {
			created++
		}
		if err != nil && !errors.Is(err, state.ErrNotFound) { // deleted meanwhile
			failed = errors.Join(failed, fmt.Errorf("tenant %s: %w", id, err))
		}
	}
	return created, failed
}

// triggerAvailable: the account has the capability the trigger reads (§1).
func (s *Service) triggerAvailable(acct state.Account, trigger string) bool {
	switch trigger {
	case state.CustomerOutreachUpgrade:
		return s.Host.UpgradeSignalsEnabled(acct)
	case state.CustomerOutreachHealthDrop:
		return s.Host.HealthEnabled(acct)
	}
	return true
}

func (s *Service) draftTenant(ctx context.Context, store state.CustomerOutreachStore, acct state.Account, tenantID string,
	target state.CustomerOutreachTarget, sig signals, on map[string]bool, now time.Time) (bool, error) {
	c, err := s.firstCause(ctx, acct, tenantID, target.Suspended, sig, on, now)
	if err != nil || c == nil {
		return false, err
	}
	_, block, err := store.CreateCustomerOutreach(ctx, c.draft, now)
	return err == nil && block == "", err
}

// readSignals reads what the triggers that are on need.
func (s *Service) readSignals(ctx context.Context, acct state.Account, on map[string]bool, now time.Time) (signals, error) {
	var out signals
	var err error
	health, ok := s.Host.Store().(state.PlatformTenantHealthStore)
	if ok && (on[state.CustomerOutreachTrialEnding] || on[state.CustomerOutreachStatementOverdue]) {
		if out.billing, err = health.PlatformTenantHealthSignals(ctx, acct.ID, now, now.Add(-api.CustomerHealthWindow),
			api.CustomerHealthTrialEndingAhead); err != nil {
			return out, err
		}
	}
	if ok && on[state.CustomerOutreachHealthDrop] {
		if out.health, err = health.AccountPlatformTenantHealth(ctx, acct.ID); err != nil {
			return out, err
		}
	}
	if refusals, ok := s.Host.Store().(state.PlatformTenantRefusalStore); ok && on[state.CustomerOutreachUpgrade] {
		if out.refusals, err = refusals.PlatformTenantUpgradeRefusals(ctx, acct.ID, "", customers.UpgradeSince(now), now); err != nil {
			return out, err
		}
	}
	return out, nil
}

// cause is why a customer is mailed: the message to create and, for an
// upgrade, the name of its plan.
type cause struct {
	draft    state.CustomerOutreachDraftMessage
	planName string
}

// firstCause is the message for the first trigger that is on and fires for
// the tenant, in the order of state.CustomerOutreachTriggers; nil when none
// does. A suspended tenant is told only of an overdue statement: it cannot
// use what the others are about.
func (s *Service) firstCause(ctx context.Context, acct state.Account, tenantID string, suspended bool, sig signals,
	on map[string]bool, now time.Time) (*cause, error) {
	c := cause{draft: state.CustomerOutreachDraftMessage{AccountID: acct.ID, TenantID: tenantID, ExpiresAt: now.Add(api.CustomerOutreachDraftTTL)}}
	draft := &c.draft
	for _, trigger := range state.CustomerOutreachTriggers {
		if !on[trigger] || suspended && trigger != state.CustomerOutreachStatementOverdue {
			continue
		}
		draft.Trigger = trigger
		switch trigger {
		case state.CustomerOutreachTrialEnding:
			trial, ok := sig.billing.TrialsEnding[tenantID]
			if !ok || trial.PlanAfter || !trial.EndsAt.After(now) {
				continue
			}
			draft.CauseAt = &trial.EndsAt
			if trial.EndsAt.Before(draft.ExpiresAt) {
				draft.ExpiresAt = trial.EndsAt
			}
			return &c, nil
		case state.CustomerOutreachStatementOverdue:
			if sig.billing.OverdueStatements[tenantID] > 0 {
				return &c, nil
			}
		case state.CustomerOutreachUpgrade:
			signal := customers.UpgradeSignal(sig.refusals[tenantID])
			if !signal.Signal {
				continue
			}
			plan, err := s.Host.SuggestPlan(ctx, acct, tenantID, signal.Reasons)
			if err != nil {
				return nil, err
			}
			if plan != nil { // a link would not help without one
				draft.PlanID, c.planName = plan.PlanID, plan.Name
				return &c, nil
			}
		case state.CustomerOutreachHealthDrop:
			if droppedLately(sig.health[tenantID], now) {
				return &c, nil
			}
		}
	}
	return nil, nil
}

// droppedLately: customer.health_dropped was published today or yesterday,
// UTC.
func droppedLately(h state.PlatformTenantHealth, now time.Time) bool {
	yesterday := now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -1)
	return h.DropEventDay != nil && !h.DropEventDay.Before(yesterday)
}
