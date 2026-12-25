package sched

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// EgressAbuseReason names the ADR-361 egress abuse signal an instance was
// recycled for.
type EgressAbuseReason string

const (
	// EgressAbuseFanout: too many new destination addresses per minute
	// (decision 6).
	EgressAbuseFanout EgressAbuseReason = "fanout"
	// EgressAbuseFlood: too many new flows dropped against single
	// destinations per minute (decision 9).
	EgressAbuseFlood EgressAbuseReason = "flood"
)

// holdReason is the account abuse hold reason a recycle escalates to.
func (r EgressAbuseReason) holdReason() string {
	if r == EgressAbuseFlood {
		return state.AccountAbuseHoldEgressFlood
	}
	return state.AccountAbuseHoldEgressFanout
}

// escalateEgressAbuse records an egress abuse recycle against the app's
// account and places the ADR-361 account abuse hold on the
// api.EgressFanoutHoldRecycles-th recycle (any reason) within the window.
func (e *Engine) escalateEgressAbuse(ctx context.Context, appID string, reason EgressAbuseReason, observed, limit int64) error {
	app, err := e.store.AppByID(ctx, appID)
	if err != nil {
		return fmt.Errorf("sched: egress abuse: load app %s: %w", appID, err)
	}
	owner, err := state.AppResourceAccount(ctx, e.store, app)
	if err != nil {
		return fmt.Errorf("sched: egress abuse: resource owner: %w", err)
	}
	reached, err := e.noteAbuseStrike(ctx, owner.ResourceOwnerID(), reason.holdReason(), appID)
	if err != nil || !reached {
		return err
	}
	detail := map[string]any{"app": appID, "signal": string(reason), "observed_per_min": observed, "limit": limit,
		"recycles": api.EgressFanoutHoldRecycles, "window_seconds": api.EgressFanoutHoldWindowSeconds}
	return e.HoldAccountForAbuse(ctx, owner.ResourceOwnerID(), reason.holdReason(), detail)
}

// abuseHoldWindow is the escalation window strikes are counted in.
func abuseHoldWindow() time.Duration {
	return time.Duration(api.EgressFanoutHoldWindowSeconds) * time.Second
}

// noteAbuseStrike records an abuse recycle against the resource owner and
// reports whether the owner has reached api.EgressFanoutHoldRecycles strikes
// within the window. The strikes live in the store, so every schedd and every
// restart count toward the same hold (ADR-20261113133500); a store without
// strike support (test fakes) falls back to this schedd's memory.
func (e *Engine) noteAbuseStrike(ctx context.Context, accountID, reason, appID string) (bool, error) {
	now := e.clock()
	strikes, ok := e.store.(state.AccountAbuseStrikeStore)
	if !ok {
		return e.noteEgressAbuseRecycle(accountID, now), nil
	}
	n, err := strikes.RecordAccountAbuseStrike(ctx, accountID, reason, appID, now, abuseHoldWindow())
	if err != nil {
		return false, fmt.Errorf("sched: abuse strike for %s: %w", accountID, err)
	}
	return n >= api.EgressFanoutHoldRecycles, nil
}

// noteEgressAbuseRecycle is noteAbuseStrike's in-memory fallback: it appends a
// recycle at now and reports whether the account has reached the hold
// threshold within the window.
func (e *Engine) noteEgressAbuseRecycle(accountID string, now time.Time) bool {
	e.egressAbuseMu.Lock()
	defer e.egressAbuseMu.Unlock()
	if e.egressAbuseRecycles == nil {
		e.egressAbuseRecycles = make(map[string][]time.Time)
	}
	cutoff := now.Add(-abuseHoldWindow())
	kept := e.egressAbuseRecycles[accountID][:0]
	for _, at := range e.egressAbuseRecycles[accountID] {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	kept = append(kept, now)
	e.egressAbuseRecycles[accountID] = kept
	return len(kept) >= api.EgressFanoutHoldRecycles
}

// HoldAccountForAbuse places the ADR-361 account abuse hold and drains the
// account's apps this schedd owns; other owners drain theirs on the next
// reaper pass, and every boot path refuses the account from the moment the
// row commits. A hold that is already in place is left untouched.
func (e *Engine) HoldAccountForAbuse(ctx context.Context, accountID, reason string, detail map[string]any) error {
	holder, ok := e.store.(state.AccountAbuseHoldStore)
	if !ok {
		return fmt.Errorf("sched: abuse hold: store %T cannot hold accounts", e.store)
	}
	now := e.clock()
	placed, err := holder.SetAccountAbuseHold(ctx, accountID, reason, now)
	if err != nil {
		return fmt.Errorf("sched: abuse hold: %w", err)
	}
	if !placed {
		return nil
	}
	return e.accountHeld(ctx, accountID, reason, now, detail)
}

// accountHeld reports a hold just placed at now and drains the account's
// apps this schedd owns.
func (e *Engine) accountHeld(ctx context.Context, accountID, reason string, now time.Time, detail map[string]any) error {
	e.log.Error("abuse hold: account held for operator review", "account", accountID, "reason", reason, "detail", detail)
	if e.ops != nil {
		e.ops.AccountAbuseHold(reason).Inc()
	}
	payload := map[string]any{"account": accountID, "reason": reason, "held_at": now.Format(time.RFC3339Nano)}
	for k, v := range detail {
		payload[k] = v
	}
	if data, marshalErr := json.Marshal(payload); marshalErr == nil {
		subject := accountID
		if auditErr := e.store.AppendEvent(ctx, "schedd", "accounts.abuse_hold", &subject, data); auditErr != nil {
			e.log.Warn("abuse hold: audit write failed", "account", accountID, "err", auditErr)
		}
	}
	apps, err := e.store.ListApps(ctx, accountID)
	if err != nil {
		return fmt.Errorf("sched: abuse hold: list apps for %s: %w", accountID, err)
	}
	var errs []error
	for _, app := range apps {
		owner, readErr := state.AppResourceAccount(ctx, e.store, app)
		if readErr != nil {
			errs = append(errs, readErr)
			continue
		}
		if owner.ResourceOwnerID() != accountID {
			continue
		}
		if _, parkErr := e.ParkApp(context.WithoutCancel(ctx), app.ID); parkErr != nil {
			errs = append(errs, fmt.Errorf("park %s: %w", app.ID, parkErr))
		}
	}
	if len(errs) > 0 {
		// The hold is durable; the reaper retries the drain.
		e.log.Warn("abuse hold: drain incomplete", "account", accountID, "err", fmt.Sprint(errs))
	}
	return nil
}

func (e *Engine) clock() time.Time {
	if e.now != nil {
		return e.now()
	}
	return time.Now()
}
