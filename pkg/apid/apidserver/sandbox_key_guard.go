package apidserver

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// ADR-20261209153953: a sandbox session remembers the API key that created
// it. Revoking or expiring that key closes its sessions, and an agent key's
// measured sandbox use counts against its monthly budget: at the budget its
// new sessions are refused and its running ones closed.

const (
	// sandboxKeyGuardInterval is how often apid charges measured sandbox
	// use and closes the sessions of dead or over-budget keys.
	sandboxKeyGuardInterval = 30 * time.Second
	// sandboxKeyGuardBatch bounds the dead keys one pass closes.
	sandboxKeyGuardBatch = 100
	// sandboxRunningBillingBatch bounds the sessions one pass meters.
	sandboxRunningBillingBatch = 1000

	sandboxKeyRevokedMessage = "the API key that created this sandbox was revoked or expired"
	sandboxBudgetMessage     = "the agent key that created this sandbox reached its monthly budget"
	// sandboxAllowanceMessage is the reason on a session stopped because
	// its account used up its Free allowance.
	sandboxAllowanceMessage = "the account used up its Free plan's included compute for this month; sandboxes start again next month or on a paid plan"
)

// sandboxSpendCapMessage is the reason on a session stopped because its
// account reached its monthly spend cap (ADR-20261214155209 amendment 4).
const sandboxSpendCapMessage = "the account reached its monthly spend cap; raise the cap to start sandboxes again, or wait for next month"

// sandboxBudgetHeldMessage is the reason on a session stopped because a
// pause_and_ask budget reached its limit (ADR-20270101150000 slice 2).
const sandboxBudgetHeldMessage = "a budget of the account reached its limit; raise or change the budget to start sandboxes again"

// sandboxBlockedMessages is the reason on a session stopped because its
// account may run nothing (ADR-20261224160500).
var sandboxBlockedMessages = map[string]string{
	agentstore.SandboxOutcomeAccountSuspended: "the account is suspended",
	agentstore.SandboxOutcomeAccountHeld:      "the account is on hold for review; contact support",
	agentstore.SandboxOutcomeAccountDeleted:   "the account is being deleted",
}

// sandboxKeyGuardStore is the sandbox store's part this file uses.
type sandboxKeyGuardStore interface {
	CloseSandboxesCreatedByKey(ctx context.Context, keyID, code, message string) ([]agentstore.SandboxRef, error)
	CloseAccountSandboxes(ctx context.Context, accountID, code, message string) ([]agentstore.SandboxRef, error)
	DeadKeysWithOpenSandboxes(ctx context.Context, limit int) ([]string, error)
	FreeQuotaSuspendedAccountsWithRunningSandboxes(ctx context.Context, limit int) ([]string, error)
	StopAccountSandboxesForAllowance(ctx context.Context, accountID, message string) ([]agentstore.SandboxRef, error)
	BlockedAccountsWithRunningSandboxes(ctx context.Context, limit int) ([]agentstore.BlockedSandboxAccount, error)
	StopAccountSandboxes(ctx context.Context, accountID, code, message string) ([]agentstore.SandboxRef, error)
	SpendCapReachedAccountsWithRunningSandboxes(ctx context.Context, limit int) ([]agentstore.SpendCap, error)
	BudgetHeldAccountsWithRunningWork(ctx context.Context, limit int) ([]string, error)
	CancelAccountRuns(ctx context.Context, accountID string, limit int) ([]string, error)
	AccountSpendCapReached(ctx context.Context, accountID string) (agentstore.SpendCap, bool, error)
	ChargeSandboxBudgets(ctx context.Context, rateMillicents int64, agentScope, loginLabel string) ([]agentstore.SandboxBudgetCharge, error)
	MeterAgentRunUse(ctx context.Context, mode api.SandboxRunningBillingMode, batch int) (agentstore.SandboxRunningMetered, error)
	MeterSandboxRunningUse(ctx context.Context, mode api.SandboxRunningBillingMode, batch int) (agentstore.SandboxRunningMetered, error)
	MeterSandboxEgress(ctx context.Context, mode api.SandboxRunningBillingMode, batch int) (agentstore.SandboxEgressMetered, error)
}

func (s *server) sandboxKeyGuard() sandboxKeyGuardStore { return s.sandboxKeys }

// runSandboxKeyGuard charges sandbox budgets and closes dead keys' sessions
// every sandboxKeyGuardInterval until ctx ends. Several apids may run it:
// charging takes a lock, and closing is idempotent.
func (s *server) runSandboxKeyGuard(ctx context.Context) {
	t := time.NewTicker(sandboxKeyGuardInterval)
	defer t.Stop()
	for {
		s.guardSandboxKeys(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *server) guardSandboxKeys(ctx context.Context) {
	st := s.sandboxKeyGuard()
	if st == nil {
		return
	}
	dead, err := st.DeadKeysWithOpenSandboxes(ctx, sandboxKeyGuardBatch)
	if err != nil {
		s.log.Warn("sandbox_key_guard.dead_keys", "err", err)
	}
	for _, keyID := range dead {
		s.closeKeySandboxes(ctx, st, keyID, agentstore.SandboxOutcomeKeyRevoked, sandboxKeyRevokedMessage)
	}
	s.meterSandboxRunningUse(ctx, st)
	s.meterSandboxEgress(ctx, st)
	s.stopSandboxesPastAllowance(ctx, st)
	s.stopSandboxesOfBlockedAccounts(ctx, st)
	s.stopSandboxesAtSpendCap(ctx, st)
	s.pauseWorkAtBudget(ctx, st)
	s.mailSandboxRunningBillingNotices(ctx)
	charges, err := st.ChargeSandboxBudgets(ctx, api.OverageMillicentsPerGBHour, api.ScopeAgent, api.MCPLoginKeyLabel)
	if err != nil {
		s.log.Warn("sandbox_key_guard.charge", "err", err)
		return
	}
	for _, c := range charges {
		s.enforceSandboxBudget(ctx, st, c)
	}
}

// stopSandboxesPastAllowance stops the sessions of accounts meterd suspended
// for a used-up Free allowance (ADR-20261214155209 amendment 1, decision 2):
// meterd parks a suspended account's apps, and a sandbox session is not one.
// Sessions that keep nothing close with allowance_exhausted; persistent ones
// pause.
func (s *server) stopSandboxesPastAllowance(ctx context.Context, st sandboxKeyGuardStore) {
	accounts, err := st.FreeQuotaSuspendedAccountsWithRunningSandboxes(ctx, sandboxKeyGuardBatch)
	if err != nil {
		s.log.Warn("sandbox_key_guard.allowance_accounts", "err", err)
		return
	}
	for _, accountID := range accounts {
		refs, err := st.StopAccountSandboxesForAllowance(ctx, accountID, sandboxAllowanceMessage)
		if err != nil {
			s.log.Warn("sandbox_key_guard.allowance_stop", "account_id", accountID, "err", err)
			continue
		}
		for _, ref := range refs {
			s.audit.Emit(ctx, "sandbox.allowance_stopped", &ref.AccountID, map[string]any{
				"sandbox_id": ref.ID, "reason": agentstore.SandboxOutcomeAllowanceExhausted,
			})
		}
		if len(refs) > 0 {
			s.log.Info("sandbox_key_guard.allowance_stopped", "account_id", accountID, "sessions", len(refs))
		}
	}
}

// stopSandboxesOfBlockedAccounts stops the sessions of accounts that are
// suspended, held for abuse or waiting for deletion (ADR-20261224160500). The
// paths that block an account park its apps, and a sandbox session is not
// one. Persistent sessions pause and paused ones stay, because an operator
// can lift a suspension or a hold, and the owner can take back a deletion.
func (s *server) stopSandboxesOfBlockedAccounts(ctx context.Context, st sandboxKeyGuardStore) {
	accounts, err := st.BlockedAccountsWithRunningSandboxes(ctx, sandboxKeyGuardBatch)
	if err != nil {
		s.log.Warn("sandbox_key_guard.blocked_accounts", "err", err)
		return
	}
	for _, a := range accounts {
		refs, err := st.StopAccountSandboxes(ctx, a.AccountID, a.Reason, sandboxBlockedMessages[a.Reason])
		if err != nil {
			s.log.Warn("sandbox_key_guard.blocked_stop", "account_id", a.AccountID, "reason", a.Reason, "err", err)
			continue
		}
		for _, ref := range refs {
			s.audit.Emit(ctx, "sandbox.account_stopped", &ref.AccountID, map[string]any{
				"sandbox_id": ref.ID, "reason": a.Reason,
			})
		}
		if len(refs) > 0 {
			s.log.Info("sandbox_key_guard.blocked_stopped", "account_id", a.AccountID, "reason", a.Reason, "sessions", len(refs))
		}
	}
}

// stopSandboxesAtSpendCap stops the sessions of accounts whose month reached
// their spend cap (ADR-20261214155209 amendment 4). schedd refuses an app's
// wake at the cap, and a sandbox session is not an app: it would run, and
// bill, until its own limit. Sessions that keep nothing close with
// spend_cap_reached; persistent ones pause.
func (s *server) stopSandboxesAtSpendCap(ctx context.Context, st sandboxKeyGuardStore) {
	accounts, err := st.SpendCapReachedAccountsWithRunningSandboxes(ctx, sandboxKeyGuardBatch)
	if err != nil {
		s.log.Warn("sandbox_key_guard.spend_cap_accounts", "err", err)
		return
	}
	for _, a := range accounts {
		refs, err := st.StopAccountSandboxes(ctx, a.AccountID, agentstore.SandboxOutcomeSpendCapReached, sandboxSpendCapMessage)
		if err != nil {
			s.log.Warn("sandbox_key_guard.spend_cap_stop", "account_id", a.AccountID, "err", err)
			continue
		}
		for _, ref := range refs {
			s.audit.Emit(ctx, "sandbox.spend_cap_stopped", &ref.AccountID, map[string]any{
				"sandbox_id": ref.ID, "reason": agentstore.SandboxOutcomeSpendCapReached,
				"cap_cents": a.CapCents, "observed_cents": a.ObservedCents,
			})
		}
		if len(refs) > 0 {
			s.log.Info("sandbox_key_guard.spend_cap_stopped", "account_id", a.AccountID, "sessions", len(refs),
				"cap_cents", a.CapCents, "observed_cents", a.ObservedCents)
		}
	}
}

// pauseWorkAtBudget pauses the sandboxes and cancels the agent runs of accounts
// held by a pause_and_ask budget. A backlog of runs drains over later passes.
func (s *server) pauseWorkAtBudget(ctx context.Context, st sandboxKeyGuardStore) {
	accounts, err := st.BudgetHeldAccountsWithRunningWork(ctx, sandboxKeyGuardBatch)
	if err != nil {
		s.log.Warn("sandbox_key_guard.budget_held_accounts", "err", err)
		return
	}
	for _, accountID := range accounts {
		refs, err := st.StopAccountSandboxes(ctx, accountID, agentstore.SandboxOutcomeBudgetHeld, sandboxBudgetHeldMessage)
		if err != nil {
			s.log.Warn("sandbox_key_guard.budget_held_stop", "account_id", accountID, "err", err)
		}
		for _, ref := range refs {
			s.audit.Emit(ctx, "sandbox.budget_held", &ref.AccountID, map[string]any{"sandbox_id": ref.ID, "reason": agentstore.SandboxOutcomeBudgetHeld})
		}
		runs, err := st.CancelAccountRuns(ctx, accountID, sandboxKeyGuardBatch)
		if err != nil {
			s.log.Warn("sandbox_key_guard.budget_held_runs", "account_id", accountID, "err", err)
		}
		for _, run := range runs {
			s.audit.Emit(ctx, "agent.run.budget_held", &accountID, map[string]any{"run_id": run, "reason": agentstore.SandboxOutcomeBudgetHeld})
		}
		s.log.Info("sandbox_key_guard.budget_held", "account_id", accountID, "sessions", len(refs), "runs", len(runs))
	}
}

// sandboxSpendCapReached refuses a new or resumed session for an account
// whose month reached its spend cap (ADR-20261214155209 amendment 4).
func (s *server) sandboxSpendCapReached(ctx context.Context, acct state.Account) *api.Problem {
	st := s.sandboxKeyGuard()
	if st == nil {
		return nil
	}
	reached, ok, err := st.AccountSpendCapReached(ctx, acct.ID)
	if err != nil {
		s.log.Warn("sandbox_key_guard.spend_cap", "account_id", acct.ID, "err", err)
		return api.ErrCapacity("could not load the account's spend cap; retry shortly").WithHeader("Retry-After", "1")
	}
	if !ok {
		return nil
	}
	if reached.Budget != "" {
		return api.ErrBudgetHeld(reached.Budget, reached.ObservedCents, reached.CapCents)
	}
	return api.ErrSandboxSpendCapReached(reached.ObservedCents, reached.CapCents)
}

// meterSandboxRunningUse meters running sessions' and agent runs' use under the
// sandbox_running_billing_mode in effect (ADR-20261214155209 amendment 1),
// a batch per pass; a backlog drains over later passes.
func (s *server) meterSandboxRunningUse(ctx context.Context, st sandboxKeyGuardStore) {
	mode := api.SandboxRunningBillingOff
	if s.runtimeConfig != nil {
		mode = s.runtimeConfig.sandboxRunningBillingMode()
	}
	if _, err := st.MeterSandboxRunningUse(ctx, mode, sandboxRunningBillingBatch); err != nil {
		s.log.Warn("sandbox_key_guard.meter_running", "mode", mode, "err", err)
	}
	// Hosted agent runs bill into the same meter under the same mode
	// (amendment 3): one record per run, when its VM ends.
	if _, err := st.MeterAgentRunUse(ctx, mode, sandboxRunningBillingBatch); err != nil {
		s.log.Warn("sandbox_key_guard.meter_agent_runs", "mode", mode, "err", err)
	}
}

// meterSandboxEgress meters the bytes sandbox VMs transmitted, as schedd
// recorded them, under the same mode as their running time
// (ADR-20261214155209 amendment 5): live counts them as the account's egress.
func (s *server) meterSandboxEgress(ctx context.Context, st sandboxKeyGuardStore) {
	mode := api.SandboxRunningBillingOff
	if s.runtimeConfig != nil {
		mode = s.runtimeConfig.sandboxRunningBillingMode()
	}
	if _, err := st.MeterSandboxEgress(ctx, mode, sandboxRunningBillingBatch); err != nil {
		s.log.Warn("sandbox_key_guard.meter_egress", "mode", mode, "err", err)
	}
}

// enforceSandboxBudget closes a charged key's sessions once its spend has
// reached its monthly budget.
func (s *server) enforceSandboxBudget(ctx context.Context, st sandboxKeyGuardStore, c agentstore.SandboxBudgetCharge) {
	over, err := s.agentKeyAtBudget(ctx, c.AccountID, c.KeyID)
	if err != nil {
		s.log.Warn("sandbox_key_guard.budget", "key_id", c.KeyID, "err", err)
		return
	}
	if over {
		s.closeKeySandboxes(ctx, st, c.KeyID, agentstore.SandboxOutcomeBudgetExceeded, sandboxBudgetMessage)
	}
}

// agentKeyAtBudget reports whether an agent key's spend this month has
// reached a limited budget.
func (s *server) agentKeyAtBudget(ctx context.Context, keyAccountID, keyID string) (bool, error) {
	key, err := s.store.GetAPIKey(ctx, keyAccountID, keyID)
	if err != nil {
		return false, err
	}
	view, spent, err := s.agentBudgetState(ctx, key)
	if err != nil || !view.Limited {
		return false, err
	}
	return spent >= view.Cents*api.MillicentsPerCent, nil
}

// agentBudgetState is an agent key's budget and its spend this month.
// The budget is priced at the plan of the account the key acts for, as
// `gregale mcp connection budget` shows it.
func (s *server) agentBudgetState(ctx context.Context, key state.APIKey) (state.AgentBudgetView, int64, error) {
	owner, err := state.AppResourceAccount(ctx, s.store, state.App{AccountID: key.AccountID, OrgID: key.OrgID})
	if err != nil {
		return state.AgentBudgetView{}, 0, err
	}
	view, err := state.AgentBudgetFor(ctx, s.store, owner.Plan, key)
	if err != nil || !view.Limited {
		return view, 0, err
	}
	budgets, ok := s.store.(state.AgentBudgetStore)
	if !ok {
		return state.AgentBudgetView{}, 0, nil
	}
	spent, err := budgets.AgentBudgetSpent(ctx, key.ID, time.Now())
	return view, spent, err
}

// closeKeySandboxes closes the sessions keyID created and records each.
func (s *server) closeKeySandboxes(ctx context.Context, st sandboxKeyGuardStore, keyID, code, message string) {
	refs, err := st.CloseSandboxesCreatedByKey(ctx, keyID, code, message)
	if err != nil {
		s.log.Warn("sandbox_key_guard.close", "key_id", keyID, "reason", code, "err", err)
		return
	}
	for _, ref := range refs {
		s.audit.Emit(ctx, "sandbox.closed", &ref.AccountID, map[string]any{
			"sandbox_id": ref.ID, "key_id": keyID, "reason": code,
		})
	}
	if len(refs) > 0 {
		s.log.Info("sandbox_key_guard.closed", "key_id", keyID, "reason", code, "count", len(refs))
	}
}

// sandboxBudgetExhausted refuses a new session for an account at its spend
// cap, and for a calling agent key whose spend this month has reached its
// budget (ADR-20261209153953 §4).
func (s *server) sandboxBudgetExhausted(ctx context.Context, acct state.Account) *api.Problem {
	if prob := s.sandboxSpendCapReached(ctx, acct); prob != nil {
		return prob
	}
	_, key, ok := authmw.AccountFromCtx(ctx)
	if !ok || key == nil || !authmw.ProjectLimitable(*key) {
		return nil
	}
	view, spent, err := s.agentBudgetState(ctx, *key)
	if err != nil {
		s.log.Warn("sandbox_key_guard.budget", "key_id", key.ID, "err", err)
		return api.ErrCapacity("could not load the agent's budget; retry shortly").WithHeader("Retry-After", "1")
	}
	if !view.Limited || spent < view.Cents*api.MillicentsPerCent {
		return nil
	}
	return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Over the agent's budget",
		fmt.Sprintf("this agent has used %s of its %s monthly budget, so it cannot start a sandbox; ask a person to raise it",
			usdCents(api.CentsCeil(spent)), usdCents(view.Cents))).
		WithLimit(view.Cents, api.CentsCeil(spent))
}

// usdCents formats cents as dollars.
func usdCents(cents int64) string {
	return fmt.Sprintf("$%d.%02d", cents/100, cents%100)
}
