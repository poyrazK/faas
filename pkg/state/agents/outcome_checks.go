// adr: 20261225110748
package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outcomecheck"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Outcome checks (ADR-20261225110748). A run whose version declares required
// checks moves to verifying in the transaction that stores its outputs, with
// one agent_run_outcome_checks row per check. apid claims due rows under a
// lease, runs them and records only their verdict; agentd alone moves the
// run, once none of its required checks is open.

// checkSkip is why a run being admitted skips its version's checks; "" runs
// them. A run whose effects are withheld, or that only answers a person,
// proves nothing about the agent's work.
func (s *Store) checkSkip(ctx context.Context, tx pgx.Tx, a Admission, agentID string, v Version, offer Offer) (string, error) {
	switch {
	case len(v.OutcomeChecks) == 0:
		return "", nil
	case a.member != nil:
		// Only its fan-out is checked; a follow-up of the member reads this.
		return s.skipOf(ctx, tx, a.AccountID, a.member.fanoutRunID)
	case a.Trigger == api.AgentRunTriggerDev:
		return api.AgentOutcomeSkipDevRun, nil
	case a.Trigger == api.AgentRunTriggerTest:
		return api.AgentOutcomeSkipReleaseTest, nil
	case a.Conversation:
		return api.AgentOutcomeSkipConversation, nil
	case a.FollowUp:
		return api.AgentOutcomeSkipCommentRequest, nil
	case a.ContinueFrom != "":
		// It does the same work as the run it continues.
		return s.skipOf(ctx, tx, a.AccountID, a.ContinueFrom)
	}
	released, err := s.runsRelease(ctx, tx, a, agentID, v.Version, offer)
	if err != nil || released {
		return "", err
	}
	return api.AgentOutcomeSkipNotReleased, nil
}

// skipOf is why another run skips its checks.
func (s *Store) skipOf(ctx context.Context, tx pgx.Tx, accountID, runID string) (string, error) {
	reason, err := s.q.AgentRunCheckSkip(ctx, tx, sqlc.AgentRunCheckSkipParams{RunID: runID, AccountID: accountID})
	if err != nil {
		return "", fmt.Errorf("read the checks of run %s: %w", runID, err)
	}
	return reason, nil
}

// runsRelease reports whether the run's version is one its app has released
// to production, or one the seller offers its customers.
func (s *Store) runsRelease(ctx context.Context, tx pgx.Tx, a Admission, agentID string, version int, offer Offer) (bool, error) {
	if offer.Revision != 0 && offer.Version == version {
		return true, nil
	}
	if a.Version == 0 && a.DeploymentID == "" {
		return true, nil
	}
	agent, err := s.activeAgent(ctx, tx, a.AccountID, a.Agent)
	if err != nil {
		return false, err
	}
	if agent.ID != agentID || agent.AppID == "" {
		return false, nil
	}
	if a.Version != 0 {
		released, err := s.q.AgentVersionReleased(ctx, tx, sqlc.AgentVersionReleasedParams{AppID: agent.AppID, Name: agent.Name, Version: int32(version)})
		if err != nil {
			return false, fmt.Errorf("read released versions: %w", err)
		}
		return released, nil
	}
	production, err := s.q.DeploymentIsProduction(ctx, tx, sqlc.DeploymentIsProductionParams{DeploymentID: a.DeploymentID, AppID: agent.AppID})
	if errors.Is(err, pgx.ErrNoRows) {
		// Another app's workflow runs the released version.
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the deployment's scope: %w", err)
	}
	return production, nil
}

// outcomeCheckRows are the rows of a succeeded run's checks. verify reports
// whether a required one is among them that the run must wait for.
func outcomeCheckRows(accountID, runID string, plan sqlc.GetAgentRunDeliveryPlanRow, f Finish) (rows []sqlc.InsertAgentRunOutcomeCheckParams, verify bool, err error) {
	if len(plan.OutcomeChecks) == 0 {
		return nil, false, nil
	}
	var checks []api.AgentOutcomeCheck
	if err := json.Unmarshal(plan.OutcomeChecks, &checks); err != nil {
		return nil, false, fmt.Errorf("decode outcome checks: %w", err)
	}
	skip := plan.OutcomeChecksSkip.String
	if skip == "" && !f.OutcomeChecks {
		skip = api.AgentOutcomeSkipChecksOff
	}
	values := outcomecheck.Values{RunID: plan.CheckedRunID, StartedAt: plan.StartedAt.Time, Inputs: plan.Inputs, Result: f.Result}
	for i, c := range checks {
		row := sqlc.InsertAgentRunOutcomeCheckParams{AccountID: accountID, RunID: runID, Ordinal: int16(i), Name: c.Name,
			Kind: c.Kind(), Target: target(c), Advisory: c.Advisory, AppID: optText(plan.AppID), State: api.AgentOutcomeCheckPending,
			WithinSeconds: float64(c.WithinSec), UnavailableSeconds: api.AgentOutcomeCheckUnavailableSec}
		if skip != "" {
			row.State, row.Code = api.AgentOutcomeCheckSkipped, optText(skip)
			rows = append(rows, row)
			continue
		}
		params, err := outcomecheck.Params(c, values)
		if err != nil {
			row.State, row.Code, row.Message = api.AgentOutcomeCheckFailed, optText(api.AgentOutcomeCodeValueInvalid), optText(truncateMessage(err.Error()))
		} else if row.Params, err = json.Marshal(params); err != nil {
			return nil, false, fmt.Errorf("encode check params: %w", err)
		}
		verify = verify || !c.Advisory
		rows = append(rows, row)
	}
	return rows, verify, nil
}

// target names what a check reads, for the row: a database takes one query at
// a time.
func target(c api.AgentOutcomeCheck) string {
	switch {
	case c.SQL != nil:
		return c.SQL.Database
	case c.Object != nil:
		return c.Object.Bucket
	}
	return ""
}

// beginVerifying moves a run that succeeded into verifying when it must wait
// for a required check, writing its outputs and checks. It reports false when
// it has none; the run then goes on, and any checks were only recorded.
func (s *Store) beginVerifying(ctx context.Context, tx pgx.Tx, accountID, runID string, plan sqlc.GetAgentRunDeliveryPlanRow, f Finish, outputs sqlc.InsertAgentRunOutputsParams, enter func() (int64, error)) (bool, error) {
	rows, verify, err := outcomeCheckRows(accountID, runID, plan, f)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if err := s.q.InsertAgentRunOutcomeCheck(ctx, tx, row); err != nil {
			return false, fmt.Errorf("insert outcome check: %w", err)
		}
	}
	if !verify {
		return false, nil
	}
	n, err := enter()
	if err := fenced(n, err, "enter verifying"); err != nil {
		return false, err
	}
	if err := s.saveReply(ctx, tx, runID, f.Reply); err != nil {
		return false, err
	}
	if err := s.q.InsertAgentRunOutputs(ctx, tx, outputs); err != nil {
		return false, fmt.Errorf("store outputs: %w", err)
	}
	// Every required check may have failed already, for want of a value.
	_, err = s.leaveVerifying(ctx, tx, runID, f.DeliveriesOff)
	return true, err
}

// VerifiedRun is a run that left verifying.
type VerifiedRun struct {
	ID          string
	State       string
	OutcomeCode string
}

// SettleVerifyingRuns ends checks nobody could run in time, and moves up to
// limit verifying runs whose required checks have ended, or that were
// cancelled. deliveriesOff is Finish.DeliveriesOff. It returns the runs it
// moved.
func (s *Store) SettleVerifyingRuns(ctx context.Context, limit int, deliveriesOff bool) ([]VerifiedRun, error) {
	if _, err := s.q.GiveUpAgentRunOutcomeChecks(ctx, s.pool); err != nil {
		return nil, fmt.Errorf("give up outcome checks: %w", err)
	}
	runs, err := s.q.ListSettleableVerifyingAgentRuns(ctx, s.pool, int32(limit))
	if err != nil {
		return nil, fmt.Errorf("list verified runs: %w", err)
	}
	var moved []VerifiedRun
	for _, id := range runs {
		run := VerifiedRun{ID: id}
		if txErr := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) (err error) {
			run, err = s.leaveVerifying(ctx, tx, id, deliveriesOff)
			return err
		}); txErr != nil {
			// One run that cannot move must not hold up the others.
			err = errors.Join(err, fmt.Errorf("run %s: %w", id, txErr))
			continue
		}
		if run.State != "" {
			moved = append(moved, run)
		}
	}
	return moved, err
}

// leaveVerifying moves a verifying run on once none of its required checks
// is open: to its deliveries or success when all hold, and to failed when one
// does not. It locks the run first, so a run leaves verifying once; no State
// means it stays, or has left.
func (s *Store) leaveVerifying(ctx context.Context, tx pgx.Tx, runID string, deliveriesOff bool) (VerifiedRun, error) {
	run, err := s.q.LockVerifyingAgentRun(ctx, tx, runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return VerifiedRun{}, nil
	}
	if err != nil {
		return VerifiedRun{}, fmt.Errorf("lock verifying run: %w", err)
	}
	left, message, err := s.verdict(ctx, tx, runID, run.CancelRequested)
	if err != nil || left.State == "" {
		return VerifiedRun{}, err
	}
	var plan sqlc.GetAgentRunDeliveryPlanRow
	var declared []Delivery
	if left.State == StateSucceeded {
		if plan, declared, err = s.deliveryPlan(ctx, tx, run.AccountID, runID); err != nil {
			return VerifiedRun{}, err
		}
	}
	if len(declared) > 0 {
		left.State = StateDelivering
	}
	n, err := s.q.LeaveVerifyingAgentRun(ctx, tx, sqlc.LeaveVerifyingAgentRunParams{RunID: runID, State: left.State,
		OutcomeCode: optText(left.OutcomeCode), OutcomeMessage: optText(truncateMessage(message))})
	if err := fenced(n, err, "leave verifying"); err != nil {
		return VerifiedRun{}, err
	}
	if len(declared) == 0 {
		return left, s.notifyFinished(ctx, tx, run.AccountID, runID)
	}
	out, err := s.outputs(ctx, tx, run.AccountID, runID)
	if err != nil {
		return VerifiedRun{}, fmt.Errorf("read verified outputs: %w", err)
	}
	return left, s.insertDeliveries(ctx, tx, run.AccountID, runID, plan, declared,
		Finish{Result: out.Result, Files: out.Files, DeliveriesOff: deliveriesOff})
}

// verdict is the state a locked verifying run moves to: succeeded when every
// required check holds, and none while one is open.
func (s *Store) verdict(ctx context.Context, tx pgx.Tx, runID string, cancelled bool) (VerifiedRun, string, error) {
	if cancelled {
		if err := s.q.CancelAgentRunOutcomeChecks(ctx, tx, runID); err != nil {
			return VerifiedRun{}, "", fmt.Errorf("cancel outcome checks: %w", err)
		}
		return VerifiedRun{ID: runID, State: StateCancelled, OutcomeCode: "cancelled"}, "", nil
	}
	sum, err := s.q.SummarizeAgentRunOutcomeChecks(ctx, tx, runID)
	switch {
	case err != nil:
		return VerifiedRun{}, "", fmt.Errorf("summarize outcome checks: %w", err)
	case sum.Open > 0:
		return VerifiedRun{}, "", nil
	case sum.Failed > 0:
		// The agent's failure, also when another check could not run.
		return VerifiedRun{ID: runID, State: StateFailed, OutcomeCode: api.AgentOutcomeCheckFailedCode}, sum.Failure, nil
	case sum.Unavailable > 0:
		return VerifiedRun{ID: runID, State: StateFailed, OutcomeCode: api.AgentOutcomeCheckUnavailableCode}, sum.Fault, nil
	}
	return VerifiedRun{ID: runID, State: StateSucceeded}, "", nil
}

// RunOutcomeChecks lists a run's checks in the order its version declares
// them.
func (s *Store) RunOutcomeChecks(ctx context.Context, accountID, runID string) ([]api.AgentRunOutcomeCheck, error) {
	if !isUUID(runID) {
		return nil, ErrNotFound
	}
	return s.runOutcomeChecks(ctx, s.pool, accountID, runID)
}

func (s *Store) runOutcomeChecks(ctx context.Context, db sqlc.DBTX, accountID, runID string) ([]api.AgentRunOutcomeCheck, error) {
	rows, err := s.q.ListAgentRunOutcomeChecks(ctx, db, sqlc.ListAgentRunOutcomeChecksParams{RunID: runID, AccountID: accountID})
	if err != nil {
		return nil, fmt.Errorf("list outcome checks: %w", err)
	}
	var out []api.AgentRunOutcomeCheck
	for _, row := range rows {
		c := api.AgentRunOutcomeCheck{Name: row.Name, State: row.State, Advisory: row.Advisory, Attempts: int(row.Attempts), FinishedAt: optTime(row.FinishedAt)}
		if row.Code.Valid {
			c.Outcome = &api.AgentRunOutcome{Code: row.Code.String, Message: row.Message.String}
		}
		out = append(out, c)
	}
	return out, nil
}

// OutcomeCheckClaim is one try of a check that a worker holds.
type OutcomeCheckClaim struct {
	ID        string
	AccountID string
	RunID     string
	// AppID is the app that manages the agent; the check reads only what is
	// bound to it.
	AppID string
	Check api.AgentOutcomeCheck
	// Params are outcomecheck.Params of the check.
	Params []string
	// Attempt counts this try. LastTry: the check's time is up, so a try that
	// does not hold ends it.
	Attempt int
	LastTry bool
	// Open is how long the check had been open when it was claimed.
	Open       time.Duration
	LeaseToken string
}

// ClaimOutcomeChecks claims up to limit due checks of kinds, the ones the
// caller can run, under token for ttl: at most perAccount of one account at
// once over all workers, and one of each database. It claims none while
// another worker does.
func (s *Store) ClaimOutcomeChecks(ctx context.Context, token string, ttl time.Duration, kinds []string, limit, perAccount int) ([]OutcomeCheckClaim, error) {
	var claims []OutcomeCheckClaim
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if mine, err := s.q.TryLockAgentOutcomeCheckClaims(ctx, tx); err != nil || !mine {
			return err
		}
		rows, err := s.q.ClaimAgentRunOutcomeChecks(ctx, tx, sqlc.ClaimAgentRunOutcomeChecksParams{LeaseToken: token,
			TtlSeconds: ttl.Seconds(), Kinds: kinds, PerAccount: int32(perAccount), MaxRows: int32(limit)})
		if err != nil {
			return err
		}
		claims = make([]OutcomeCheckClaim, 0, len(rows))
		for _, row := range rows {
			c := OutcomeCheckClaim{ID: row.ID, AccountID: row.AccountID, RunID: row.RunID, AppID: row.AppID, Attempt: int(row.Attempts),
				LastTry: row.LastTry, Open: time.Duration(row.OpenSeconds * float64(time.Second)), LeaseToken: token}
			if err := json.Unmarshal(row.Definition, &c.Check); err != nil {
				return fmt.Errorf("decode check: %w", err)
			}
			if err := json.Unmarshal(row.Params, &c.Params); err != nil {
				return fmt.Errorf("decode check params: %w", err)
			}
			claims = append(claims, c)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("claim outcome checks: %w", err)
	}
	return claims, nil
}

// OutcomeCheckVerdict is how a try of a check ended. State pending tries it
// again after Retry. Message quotes numbers, booleans and status codes of what
// the check read, and nothing else.
type OutcomeCheckVerdict struct {
	State   string
	Code    string
	Message string
	Retry   time.Duration
}

// EndOutcomeCheckTry records a verdict, fenced on the claim's lease.
func (s *Store) EndOutcomeCheckTry(ctx context.Context, c OutcomeCheckClaim, v OutcomeCheckVerdict) error {
	_, err := s.q.EndAgentRunOutcomeCheckTry(ctx, s.pool, sqlc.EndAgentRunOutcomeCheckTryParams{CheckID: c.ID, LeaseToken: c.LeaseToken,
		State: v.State, Code: optText(v.Code), Message: optText(truncateMessage(v.Message)), RetrySeconds: v.Retry.Seconds()})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrLeaseLost
	}
	if err != nil {
		return fmt.Errorf("record outcome check: %w", err)
	}
	return nil
}
