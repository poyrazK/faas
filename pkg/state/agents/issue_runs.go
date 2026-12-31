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

// What a run does with its issue: explain it, or fix it (ADR-20261226173000).
const (
	IssueRunExplanation = "explanation"
	IssueRunFix         = "fix"
)

// IssueLink is the issue a run explains or fixes and the deployment whose
// occurrence it was given.
type IssueLink struct {
	AppID, IssueID, DeploymentID string
	// ExplanationRunID is the explanation a fix starts from; with it the run
	// is a fix.
	ExplanationRunID string
	// PerDay bounds the account's runs of this kind per UTC day.
	PerDay int
}

func (l IssueLink) kind() string {
	if l.ExplanationRunID != "" {
		return IssueRunFix
	}
	return IssueRunExplanation
}

func (l IssueLink) limit() string {
	if l.ExplanationRunID != "" {
		return "IssueFixesPerDay"
	}
	return "IssueExplanationsPerDay"
}

// IssueRun is one explanation or fix: its run, the evidence it was given and
// the raw result of a run that succeeded.
type IssueRun struct {
	RunID, IssueID, DeploymentID       string
	State, OutcomeCode, OutcomeMessage string
	CheckoutCommit                     string
	Inputs, Result                     json.RawMessage
	ModelSpendMillicents               int64
	// ModelFailed: the run called a model and every call failed.
	ModelFailed           bool
	QueuedAt              time.Time
	RunningAt, FinishedAt *time.Time
	// The rest is what a fix's diff and pull request need.
	ExplanationRunID   string
	CheckoutRepository string
	InstallationID     int64
	Files              []OutputFile
	PullRequestNumber  int64
	PullRequestURL     string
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
	active, err := s.q.ActiveIssueRun(ctx, tx, sqlc.ActiveIssueRunParams{AccountID: a.AccountID, IssueID: a.Issue.IssueID, Kind: a.Issue.kind()})
	if err == nil {
		return active, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("find active issue run: %w", err)
	}
	today, err := s.q.CountIssueRunsToday(ctx, tx, sqlc.CountIssueRunsTodayParams{AccountID: a.AccountID, Kind: a.Issue.kind()})
	if err != nil {
		return "", fmt.Errorf("count issue runs today: %w", err)
	}
	if int(today) >= a.Issue.PerDay {
		return "", &LimitError{Limit: a.Issue.limit(), Max: a.Issue.PerDay, Observed: int(today)}
	}
	return "", nil
}

func (s *Store) linkIssue(ctx context.Context, tx pgx.Tx, a Admission, runID string) error {
	l := a.Issue
	if l == nil {
		return nil
	}
	if err := s.q.InsertAgentRunIssue(ctx, tx, sqlc.InsertAgentRunIssueParams{RunID: runID, AccountID: a.AccountID,
		AppID: l.AppID, IssueID: l.IssueID, DeploymentID: optText(l.DeploymentID), Kind: l.kind(), ExplanationRunID: optText(l.ExplanationRunID)}); err != nil {
		return fmt.Errorf("link run issue: %w", err)
	}
	return nil
}

// IssueRuns lists the explanations of issueIDs, newest first. runID, when
// set, selects one.
func (s *Store) IssueRuns(ctx context.Context, accountID, appID string, issueIDs []string, runID string, limit int) ([]IssueRun, error) {
	return s.issueRuns(ctx, accountID, appID, issueIDs, IssueRunExplanation, runID, limit)
}

// IssueFixes is IssueRuns for the fixes of issueIDs.
func (s *Store) IssueFixes(ctx context.Context, accountID, appID string, issueIDs []string, runID string, limit int) ([]IssueRun, error) {
	return s.issueRuns(ctx, accountID, appID, issueIDs, IssueRunFix, runID, limit)
}

// SetIssueFixPullRequest records the pull request that holds a fix. A fix
// that has another one already, or whose issue was erased, is ErrNotFound.
func (s *Store) SetIssueFixPullRequest(ctx context.Context, accountID, runID string, number int64, url string) error {
	n, err := s.q.SetIssueFixPullRequest(ctx, s.pool, sqlc.SetIssueFixPullRequestParams{AccountID: accountID, RunID: runID, Number: number, Url: url})
	if err != nil {
		return fmt.Errorf("record issue fix pull request: %w", err)
	}
	if n != 1 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) issueRuns(ctx context.Context, accountID, appID string, issueIDs []string, kind, runID string, limit int) ([]IssueRun, error) {
	rows, err := s.q.ListIssueRuns(ctx, s.pool, sqlc.ListIssueRunsParams{AccountID: accountID, AppID: appID, IssueIds: issueIDs,
		Kind: kind, RunID: optText(runID), MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list issue runs: %w", err)
	}
	out := make([]IssueRun, 0, len(rows))
	for _, r := range rows {
		var files []OutputFile
		if len(r.Files) > 0 {
			if err := json.Unmarshal(r.Files, &files); err != nil {
				return nil, fmt.Errorf("decode issue run files: %w", err)
			}
		}
		out = append(out, IssueRun{RunID: r.RunID, IssueID: r.IssueID, DeploymentID: r.DeploymentID, State: r.State,
			OutcomeCode: r.OutcomeCode.String, OutcomeMessage: r.OutcomeMessage.String, CheckoutCommit: r.CheckoutCommit.String,
			Inputs: r.Inputs, Result: r.Result, ModelSpendMillicents: r.SpendMillicents, ModelFailed: r.ModelFailed, QueuedAt: r.QueuedAt.Time,
			RunningAt: optTime(r.RunningAt), FinishedAt: optTime(r.FinishedAt),
			ExplanationRunID: r.ExplanationRunID, CheckoutRepository: r.CheckoutRepository.String, InstallationID: r.CheckoutInstallationID.Int64,
			Files: files, PullRequestNumber: r.PullRequestNumber.Int64, PullRequestURL: r.PullRequestUrl.String})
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
