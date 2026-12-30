// adr: 20261224162000
package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// A person may choose another winner once a fan-out has ended (amendment 3).

var (
	// ErrNotFanout means the run did not fan out.
	ErrNotFanout = errors.New("agents: the run did not fan out")
	// ErrFanoutOpen means the fan-out has not ended, or was cancelled.
	ErrFanoutOpen = errors.New("agents: the fan-out has not ended")
	// ErrNotCandidate means the chosen run is no candidate of the fan-out
	// that ran to its end.
	ErrNotCandidate = errors.New("agents: not a finished candidate of the fan-out")
	// ErrNoDeliveries means the run's agent version delivers nothing.
	ErrNoDeliveries = errors.New("agents: the agent version has no deliveries")
	// ErrDelivering means a candidate's result is being delivered right now.
	ErrDelivering = errors.New("agents: a candidate is being delivered")
)

// ChooseFanoutWinner makes a candidate the winner of a fan-out that ended:
// the run gets its outputs, and a follow-up continues its files. How the run
// ended does not change, and its end is not announced again. deliver sends the
// candidate's result to where the agent version delivers.
func (s *Store) ChooseFanoutWinner(ctx context.Context, accountID, runID, candidateID string, deliver bool) (Run, error) {
	if !isUUID(runID) {
		return Run{}, ErrNotFound
	}
	// The lock agentd decides fan-outs under.
	err := s.locked(ctx, accountID, func(tx pgx.Tx) error { return s.chooseWinner(ctx, tx, accountID, runID, candidateID, deliver) })
	if err != nil {
		return Run{}, err
	}
	return s.Run(ctx, accountID, runID)
}

func (s *Store) chooseWinner(ctx context.Context, tx pgx.Tx, accountID, runID, candidateID string, deliver bool) error {
	row, err := s.q.GetAgentRun(ctx, tx, sqlc.GetAgentRunParams{RunID: runID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("read agent run: %w", err)
	}
	f, err := s.readFanout(ctx, tx, accountID, runID)
	switch run := runFrom(row); {
	case err != nil:
		return err
	case f == nil:
		return ErrNotFanout
	case !run.Terminal() || run.State == StateCancelled:
		return ErrFanoutOpen
	}
	if !slices.ContainsFunc(f.Members, func(m FanoutMember) bool {
		return m.RunID == candidateID && m.Role == api.AgentFanoutCandidate && m.State == StateSucceeded
	}) {
		return ErrNotCandidate
	}
	if err := s.stopReplaced(ctx, tx, runID, candidateID); err != nil {
		return err
	}
	n, err := s.q.CopyAgentRunOutputs(ctx, tx, sqlc.CopyAgentRunOutputsParams{RunID: runID, FromRunID: candidateID})
	if err != nil {
		return fmt.Errorf("take over the outputs: %w", err)
	}
	if n == 0 {
		return ErrNotCandidate
	}
	if err := s.q.ChooseAgentRunFanoutWinner(ctx, tx, sqlc.ChooseAgentRunFanoutWinnerParams{RunID: runID, ChosenRunID: candidateID}); err != nil {
		return fmt.Errorf("choose the winner: %w", err)
	}
	if err := s.keepChosenWorkspace(ctx, tx, accountID, runID, candidateID); err != nil || !deliver {
		return err
	}
	return s.deliverChosen(ctx, tx, accountID, runID, candidateID)
}

// stopReplaced ends the deliveries that still wait for the candidates an
// earlier choice made the winner. One being sent cannot be stopped.
func (s *Store) stopReplaced(ctx context.Context, tx pgx.Tx, runID, candidateID string) error {
	if err := s.q.SupersedeReplacedFanoutDeliveries(ctx, tx, sqlc.SupersedeReplacedFanoutDeliveriesParams{FanoutRunID: runID, ChosenRunID: candidateID}); err != nil {
		return fmt.Errorf("supersede the replaced winner's deliveries: %w", err)
	}
	sending, err := s.q.ReplacedFanoutDeliverySending(ctx, tx, sqlc.ReplacedFanoutDeliverySendingParams{FanoutRunID: runID, ChosenRunID: candidateID})
	if err != nil {
		return fmt.Errorf("read the replaced winner's deliveries: %w", err)
	}
	if sending {
		return ErrDelivering
	}
	return nil
}

// keepChosenWorkspace gives the chosen candidate's files the winner's time,
// if they are still there, and the others' that of a loser.
func (s *Store) keepChosenWorkspace(ctx context.Context, tx pgx.Tx, accountID, runID, candidateID string) error {
	if err := s.q.KeepChosenFanoutWorkspace(ctx, tx, sqlc.KeepChosenFanoutWorkspaceParams{FanoutRunID: runID, ChosenRunID: candidateID,
		RetentionDays: api.AgentRunWorkspaceRetentionDays, LoserHours: int32(api.AgentFanoutLoserWorkspaceHours)}); err != nil {
		return fmt.Errorf("keep the chosen workspace: %w", err)
	}
	kept, err := s.workspacesKept(ctx, tx, accountID)
	if err != nil {
		return err
	}
	if err := s.q.ExpireExtraAgentRunWorkspaces(ctx, tx, sqlc.ExpireExtraAgentRunWorkspacesParams{AccountID: accountID, Kept: kept}); err != nil {
		return fmt.Errorf("expire older workspaces: %w", err)
	}
	return nil
}

// deliverChosen queues the deliveries of the run's version with the
// candidate's outputs. They are the candidate's own: the run that fanned out
// has ended with its deliveries, and a pull request needs a branch of its own.
// A comment or check is found by its target, so it is updated in place.
func (s *Store) deliverChosen(ctx context.Context, tx pgx.Tx, accountID, runID, candidateID string) error {
	plan, declared, err := s.deliveryPlan(ctx, tx, accountID, runID)
	if err != nil {
		return err
	}
	if len(declared) == 0 {
		return ErrNoDeliveries
	}
	sum, err := s.q.SummarizeAgentRunDeliveries(ctx, tx, candidateID)
	if err != nil {
		return fmt.Errorf("summarize deliveries: %w", err)
	}
	if sum.Open > 0 {
		return ErrDelivering
	}
	if err := s.q.ClearAgentRunCancel(ctx, tx, candidateID); err != nil {
		return fmt.Errorf("clear the cancel request: %w", err)
	}
	if err := s.q.DeleteAgentRunDeliveries(ctx, tx, candidateID); err != nil {
		return fmt.Errorf("forget earlier deliveries: %w", err)
	}
	out, err := s.outputs(ctx, tx, accountID, candidateID)
	if err != nil {
		return err
	}
	for i, d := range declared {
		if err := s.q.InsertAgentDelivery(ctx, tx, deliveryRow(accountID, candidateID, i, d, plan, Finish{Result: out.Result, Files: out.Files})); err != nil {
			return fmt.Errorf("insert delivery: %w", err)
		}
	}
	return nil
}
