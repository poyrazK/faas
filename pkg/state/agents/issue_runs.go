// adr: 20261223090000
package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// IssueLink is the issue a run explains and the deployment whose occurrence
// it was given.
type IssueLink struct {
	AppID, IssueID, DeploymentID string
	// PerDay bounds the account's explanations per UTC day.
	PerDay int
}

// IssueRun is one explanation: its run, the evidence it was given and the
// raw result of a run that succeeded.
type IssueRun struct {
	RunID, IssueID, DeploymentID       string
	State, OutcomeCode, OutcomeMessage string
	CheckoutCommit                     string
	Inputs, Result                     json.RawMessage
	ModelSpendMillicents               int64
	QueuedAt                           time.Time
	RunningAt, FinishedAt              *time.Time
}

// ModelIntegration is a customer AI integration a run may use.
type ModelIntegration struct{ ID, Name, Provider string }

// ModelIntegrations lists the account's enabled customer OpenAI and
// Anthropic integrations by name.
func (s *Store) ModelIntegrations(ctx context.Context, accountID string, limit int) ([]ModelIntegration, error) {
	rows, err := s.q.ListCustomerModelIntegrations(ctx, s.pool, sqlc.ListCustomerModelIntegrationsParams{AccountID: accountID, MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list model integrations: %w", err)
	}
	out := make([]ModelIntegration, 0, len(rows))
	for _, r := range rows {
		out = append(out, ModelIntegration{ID: r.ID, Name: r.Name, Provider: r.AiProvider})
	}
	return out, nil
}

// checkIssueRun returns the issue's unfinished run, or enforces the day's
// limit. The account lock keeps two requests from both starting one.
func (s *Store) checkIssueRun(ctx context.Context, tx pgx.Tx, a Admission) (string, error) {
	active, err := s.q.ActiveIssueRun(ctx, tx, sqlc.ActiveIssueRunParams{AccountID: a.AccountID, IssueID: a.Issue.IssueID})
	if err == nil {
		return active, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("find active issue run: %w", err)
	}
	today, err := s.q.CountIssueRunsToday(ctx, tx, a.AccountID)
	if err != nil {
		return "", fmt.Errorf("count issue runs today: %w", err)
	}
	if int(today) >= a.Issue.PerDay {
		return "", &LimitError{Limit: "IssueExplanationsPerDay", Max: a.Issue.PerDay, Observed: int(today)}
	}
	return "", nil
}

func (s *Store) linkIssue(ctx context.Context, tx pgx.Tx, a Admission, runID string) error {
	l := a.Issue
	if l == nil {
		return nil
	}
	if err := s.q.InsertAgentRunIssue(ctx, tx, sqlc.InsertAgentRunIssueParams{RunID: runID, AccountID: a.AccountID,
		AppID: l.AppID, IssueID: l.IssueID, DeploymentID: optText(l.DeploymentID)}); err != nil {
		return fmt.Errorf("link run issue: %w", err)
	}
	return nil
}

// IssueRuns lists the explanations of issueIDs, newest first. runID, when
// set, selects one.
func (s *Store) IssueRuns(ctx context.Context, accountID, appID string, issueIDs []string, runID string, limit int) ([]IssueRun, error) {
	rows, err := s.q.ListIssueRuns(ctx, s.pool, sqlc.ListIssueRunsParams{AccountID: accountID, AppID: appID, IssueIds: issueIDs,
		RunID: optText(runID), MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list issue runs: %w", err)
	}
	out := make([]IssueRun, 0, len(rows))
	for _, r := range rows {
		out = append(out, IssueRun{RunID: r.RunID, IssueID: r.IssueID, DeploymentID: r.DeploymentID, State: r.State,
			OutcomeCode: r.OutcomeCode.String, OutcomeMessage: r.OutcomeMessage.String, CheckoutCommit: r.CheckoutCommit.String,
			Inputs: r.Inputs, Result: r.Result, ModelSpendMillicents: r.SpendMillicents, QueuedAt: r.QueuedAt.Time,
			RunningAt: optTime(r.RunningAt), FinishedAt: optTime(r.FinishedAt)})
	}
	return out, nil
}

// DropIssueSource removes the checkout of a starting run that explains an
// issue and returns its remaining inputs. ok is false for any other run.
func (s *Store) DropIssueSource(ctx context.Context, runID, token string) (json.RawMessage, bool, error) {
	inputs, err := s.q.DropAgentRunIssueSource(ctx, s.pool, sqlc.DropAgentRunIssueSourceParams{RunID: runID, LeaseToken: token})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("drop issue run source: %w", err)
	}
	return inputs, true, nil
}
