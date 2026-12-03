package alerts

import (
	"context"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

// Per-account evaluation (ADR-20261028101615). One tick used to walk every
// account's rules in a single goroutine, so one account's slow reads or
// unresponsive webhook delayed every account's alerts. A tick now evaluates
// up to `workers` accounts at once, each account's rules in order, and gives
// each account AlertAccountTickBudget: once spent, its remaining rules wait
// for the next tick, which starts with them.

// RuleRelease decides, for one account's tick, whether meterd evaluates a rule
// and whether its notifications go to notification channels. meterd builds it
// from the account's plan and capability flags.
type RuleRelease func(ctx context.Context, rule state.AlertRule) (evaluate, channels bool)

// SetRuleRelease installs forAccount, called once per account per tick. nil,
// or a nil RuleRelease, evaluates every rule and delivers to every channel. A
// nil evaluator ignores it, as SetChannels does.
func (e *Evaluator) SetRuleRelease(forAccount func(ctx context.Context, accountID string) RuleRelease) {
	if e == nil {
		return
	}
	e.release = forAccount
}

// RuleLimit is the plan caps that apply to one rule: its owner's caps per app
// and per billing subject. Subject is the owner the per-account cap counts
// against: the organization for an app it owns, else the account
// (ADR-20261109153000), as the API counts when a rule is created.
type RuleLimit struct {
	PerApp, PerAccount int
	Subject            string
}

// RuleLimits returns the plan caps that apply to rule; ok is false when its
// owner's plan cannot be read, and the rule then evaluates.
type RuleLimits func(ctx context.Context, rule state.AlertRule) (limit RuleLimit, ok bool)

// SetRuleLimits applies the account's plan caps to the rules it evaluates
// (ADR-20261104142830): the API enforces them only when a rule is created,
// so a downgrade used to leave every rule the old plan allowed running.
func (e *Evaluator) SetRuleLimits(limits RuleLimits) {
	if e == nil {
		return
	}
	e.ruleLimits = limits
}

// overPlanLimits returns the rules past the caps: per app and per billing
// subject, the oldest enabled rules keep evaluating, so a customer chooses
// which run by disabling the others. A rule whose caps cannot be read is never
// over. One account's tick sees only its own rules, so an organization's
// subject count covers this account's share of it: the evaluator can only
// under-count, never stand down a rule the plan allows.
func overPlanLimits(ctx context.Context, rules []state.AlertRule, limitFor RuleLimits) map[string]bool {
	sorted := slices.Clone(rules)
	sort.SliceStable(sorted, func(i, j int) bool {
		if !sorted[i].CreatedAt.Equal(sorted[j].CreatedAt) {
			return sorted[i].CreatedAt.Before(sorted[j].CreatedAt)
		}
		return sorted[i].ID < sorted[j].ID
	})
	over := map[string]bool{}
	byApp := map[string]int{}
	bySubject := map[string]int{}
	for _, r := range sorted {
		limit, ok := limitFor(ctx, r)
		if !ok {
			continue
		}
		if r.AppID != "" && byApp[r.AppID] >= limit.PerApp || bySubject[limit.Subject] >= limit.PerAccount {
			over[r.ID] = true
			continue
		}
		if r.AppID != "" {
			byApp[r.AppID]++
		}
		bySubject[limit.Subject]++
	}
	return over
}

// SetRuleOutcome installs a counter of the rules a tick did not evaluate:
// reason "deferred" (the account spent its tick budget) or "not_released"
// (its plan or capability flags no longer cover the rule). nil records
// nothing; a nil evaluator ignores it.
func (e *Evaluator) SetRuleOutcome(count func(reason string, n int)) {
	if e == nil {
		return
	}
	e.ruleOutcome = count
}

// recordRuleOutcomes reports a tick's skipped rules to the installed counter.
func (e *Evaluator) recordRuleOutcomes(stats Stats) {
	if e.ruleOutcome == nil {
		return
	}
	e.ruleOutcome("deferred", stats.Deferred)
	e.ruleOutcome("not_released", stats.SkippedNotReleased)
	e.ruleOutcome("over_plan_limit", stats.SkippedOverPlanLimit)
}

type alertAccountWork struct {
	rules      []state.AlertRule
	pending    []state.AlertDeferredFire
	overLimits map[string]bool
}

// groupByAccount keeps rule order and gives each account its own resumed sends.
func groupByAccount(rules []state.AlertRule, pending []state.AlertDeferredFire) []alertAccountWork {
	var out []alertAccountWork
	index := map[string]int{}
	accountIndex := func(accountID string) int {
		i, ok := index[accountID]
		if !ok {
			i = len(out)
			index[accountID] = i
			out = append(out, alertAccountWork{})
		}
		return i
	}
	for _, rule := range rules {
		i := accountIndex(rule.AccountID)
		out[i].rules = append(out[i].rules, rule)
	}
	for _, fire := range pending {
		i := accountIndex(fire.AccountID)
		out[i].pending = append(out[i].pending, fire)
	}
	return out
}

// evalAccounts evaluates every account's rules, e.workers accounts at a time,
// and returns each account's counters.
func (e *Evaluator) evalAccounts(ctx context.Context, accounts []alertAccountWork, now time.Time) []Stats {
	results := make([]Stats, len(accounts))
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range min(max(e.workers, 1), len(accounts)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				account := &accounts[i]
				if e.ruleLimits != nil {
					account.overLimits = overPlanLimits(ctx, account.rules, e.ruleLimits)
				}
				e.deliverDeferredAlertFires(ctx, now, &results[i], account.pending, account.overLimits)
				results[i].add(e.evalAccount(ctx, account.rules, now, account.overLimits))
			}
		}()
	}
feed:
	for i := range accounts {
		select {
		case jobs <- i:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	return results
}

// evalAccount evaluates one account's rules in order within its tick budget.
// A rule already started always finishes; the budget is checked between rules.
func (e *Evaluator) evalAccount(ctx context.Context, rules []state.AlertRule, now time.Time, over map[string]bool) (stats Stats) {
	if len(rules) == 0 {
		return stats
	}
	// Webhook deliveries leave the evaluation path; the account's counters
	// include them once they are recorded (ADR-20261110090000).
	pool := newWebhookPool()
	ctx = withWebhookPool(ctx, pool)
	defer func() { stats.add(pool.wait()) }()
	accountID := rules[0].AccountID
	rules = e.resumeOrder(accountID, rules)
	var release RuleRelease
	if e.release != nil {
		release = e.release(ctx, accountID)
	}
	start := time.Now()
	for k, rule := range rules {
		if ctx.Err() != nil {
			return stats
		}
		if k > 0 && time.Since(start) > e.accountBudget {
			stats.Deferred += len(rules) - k
			e.setResume(accountID, rule.ID)
			e.log.Warn("alerts: account spent its tick budget; deferring its remaining rules",
				"account_id", accountID, "deferred", len(rules)-k, "budget", e.accountBudget)
			return stats
		}
		if over[rule.ID] {
			stats.SkippedOverPlanLimit++
			e.standDown(ctx, rule, state.StandDownNotReleased, now, &stats)
			continue
		}
		rctx := ctx
		if release != nil {
			evaluate, channels := release(ctx, rule)
			if !evaluate {
				stats.SkippedNotReleased++
				// An episode it had open ends here (ADR-20261104142830).
				e.standDown(ctx, rule, state.StandDownNotReleased, now, &stats)
				continue
			}
			if !channels {
				rctx = withoutChannels(ctx)
			}
		}
		e.evalRule(rctx, rule, now, &stats)
	}
	e.setResume(accountID, "")
	return stats
}

// resumeOrder starts an account's rules with the one its last tick deferred,
// so a budget overrun never starves the same tail of rules.
func (e *Evaluator) resumeOrder(accountID string, rules []state.AlertRule) []state.AlertRule {
	e.resumeMu.Lock()
	first := e.resume[accountID]
	e.resumeMu.Unlock()
	if first == "" {
		return rules
	}
	for i, rule := range rules {
		if rule.ID == first && i > 0 {
			return append(append(make([]state.AlertRule, 0, len(rules)), rules[i:]...), rules[:i]...)
		}
	}
	return rules
}

func (e *Evaluator) setResume(accountID, ruleID string) {
	e.resumeMu.Lock()
	defer e.resumeMu.Unlock()
	if ruleID == "" {
		delete(e.resume, accountID)
		return
	}
	if e.resume == nil {
		e.resume = map[string]string{}
	}
	e.resume[accountID] = ruleID
}

type channelsOffKey struct{}

// withoutChannels marks a rule's evaluation as one whose notifications must
// not go to notification channels (the capability is off for the account).
func withoutChannels(ctx context.Context) context.Context {
	return context.WithValue(ctx, channelsOffKey{}, true)
}

func channelsOff(ctx context.Context) bool {
	off, _ := ctx.Value(channelsOffKey{}).(bool)
	return off
}
