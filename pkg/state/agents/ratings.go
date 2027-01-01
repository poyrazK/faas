package agents

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// A customer's rating of a run is a score of the run (ADR-20261228160000):
// 1 or 0, rated by its tenant.

// ErrRunNotFinished means a customer rated a run that is not over.
var ErrRunNotFinished = errors.New("agents: the run has not finished")

// Rating is a customer's opinion of a run.
type Rating struct {
	Positive bool
	Comment  string
	At       time.Time
}

// RateRun sets the tenant's rating of its run, in place of its earlier one.
func (s *Store) RateRun(ctx context.Context, accountID, tenantID, runID string, in Rating) (Rating, error) {
	if !isUUID(runID) {
		return Rating{}, ErrNotFound
	}
	value := 0.0
	if in.Positive {
		value = 1
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		finished, err := s.q.LockCustomerRunForRating(ctx, tx, sqlc.LockCustomerRunForRatingParams{RunID: runID, TenantID: tenantID, AccountID: accountID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("lock rated run: %w", err)
		}
		if !finished {
			return ErrRunNotFinished
		}
		row, err := s.q.PutAgentRunScore(ctx, tx, sqlc.PutAgentRunScoreParams{RunID: runID, AccountID: accountID, Name: api.AgentRatingScoreName,
			Source: api.AgentRunScoreSourceCustomer, Rater: tenantID, Value: value, Comment: in.Comment})
		if err != nil {
			return fmt.Errorf("write the rating: %w", err)
		}
		in.At = row.UpdatedAt.Time
		return nil
	})
	return in, err
}

// RunRating is the tenant's rating of a run, nil without one.
func (s *Store) RunRating(ctx context.Context, accountID, tenantID, runID string) (*Rating, error) {
	row, err := s.q.GetCustomerRating(ctx, s.pool, sqlc.GetCustomerRatingParams{RunID: runID, TenantID: tenantID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the rating: %w", err)
	}
	return &Rating{Positive: row.Positive, Comment: row.Comment, At: row.UpdatedAt.Time}, nil
}

// RemoveRating takes the tenant's rating of a run back.
func (s *Store) RemoveRating(ctx context.Context, accountID, tenantID, runID string) error {
	if !isUUID(runID) {
		return ErrNotFound
	}
	if err := s.q.DeleteCustomerRating(ctx, s.pool, sqlc.DeleteCustomerRatingParams{RunID: runID, TenantID: tenantID, AccountID: accountID}); err != nil {
		return fmt.Errorf("remove the rating: %w", err)
	}
	return nil
}

// RatingSummary counts the customers who rated an agent.
type RatingSummary struct {
	Customers, Positive int
}

// RatingSummaries counts, for each agent, the charged customers who rated it
// in the last year, each by its newest rating. agent narrows to one.
func (s *Store) RatingSummaries(ctx context.Context, accountID, agent string) (map[string]RatingSummary, error) {
	rows, err := s.q.SummarizeCustomerRatings(ctx, s.pool, sqlc.SummarizeCustomerRatingsParams{AccountID: accountID, WindowDays: api.AgentRatingWindowDays, Agent: optText(agent)})
	if err != nil {
		return nil, fmt.Errorf("summarize ratings: %w", err)
	}
	out := make(map[string]RatingSummary, len(rows))
	for _, r := range rows {
		out[r.AgentName] = RatingSummary{Customers: int(r.Customers), Positive: int(r.Positive)}
	}
	return out, nil
}

// AgentRating is a rating as the seller sees it.
type AgentRating struct {
	Rating
	RunID, TenantID, TenantName string
	AgentVersion                int
}

// AgentRatings lists an agent's newest ratings.
func (s *Store) AgentRatings(ctx context.Context, accountID, agent string, limit int) ([]AgentRating, error) {
	rows, err := s.q.ListCustomerRatings(ctx, s.pool, sqlc.ListCustomerRatingsParams{AccountID: accountID, Agent: agent, MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list ratings: %w", err)
	}
	out := make([]AgentRating, 0, len(rows))
	for _, r := range rows {
		out = append(out, AgentRating{Rating: Rating{Positive: r.Positive, Comment: r.Comment, At: r.UpdatedAt.Time},
			RunID: r.RunID, TenantID: r.TenantID, TenantName: r.TenantName, AgentVersion: int(r.AgentVersion)})
	}
	return out, nil
}
