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

// Scores of a run (ADR-20261222121500 amendment 7).

// ErrScoreTokenInvalid means no live token matches.
var ErrScoreTokenInvalid = errors.New("agents: score token is unknown or expired")

// Score is one rater's score of a run. Source and Rater tell raters apart.
type Score struct {
	Name, Source, Rater string
	Value               float64
	Comment             string
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// NewScoreToken is a visitor's token to store.
type NewScoreToken struct {
	Hash        []byte // SHA-256 of the token
	Name, Rater string
	Origins     []string
	TTL         time.Duration
}

// ScoreToken is what a live token allows: one score of one run.
type ScoreToken struct {
	AccountID, RunID, Name, Rater string
	Origins                       []string
	ExpiresAt                     time.Time
}

// PutScore sets a score of a run, in place of the same rater's earlier one.
func (s *Store) PutScore(ctx context.Context, accountID, runID string, in Score) (Score, error) {
	var out Score
	err := s.scoring(ctx, accountID, runID, func(tx pgx.Tx) error {
		n, err := s.q.CountOtherAgentRunScores(ctx, tx, sqlc.CountOtherAgentRunScoresParams{RunID: runID, Name: in.Name, Source: in.Source, Rater: in.Rater})
		if err != nil {
			return fmt.Errorf("count run scores: %w", err)
		}
		if n >= api.AgentRunScoresMax {
			return &LimitError{Limit: "AgentRunScoresMax", Max: api.AgentRunScoresMax, Observed: int(n)}
		}
		row, err := s.q.PutAgentRunScore(ctx, tx, sqlc.PutAgentRunScoreParams{RunID: runID, AccountID: accountID, Name: in.Name, Source: in.Source,
			Rater: in.Rater, Value: in.Value, Comment: in.Comment})
		if err != nil {
			return fmt.Errorf("write run score: %w", err)
		}
		out = scoreFrom(sqlc.ListAgentRunScoresRow(row))
		return nil
	})
	return out, err
}

// scoring runs fn while no other rater of the run writes.
func (s *Store) scoring(ctx context.Context, accountID, runID string, fn func(pgx.Tx) error) error {
	if !isUUID(runID) {
		return ErrNotFound
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		_, err := s.q.LockAgentRunForScore(ctx, tx, sqlc.LockAgentRunForScoreParams{RunID: runID, AccountID: accountID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("lock scored run: %w", err)
		}
		return fn(tx)
	})
}

func scoreFrom(row sqlc.ListAgentRunScoresRow) Score {
	return Score{Name: row.Name, Source: row.Source, Rater: row.Rater, Value: row.Value, Comment: row.Comment,
		CreatedAt: row.CreatedAt.Time, UpdatedAt: row.UpdatedAt.Time}
}

// Scores lists a run's scores by name.
func (s *Store) Scores(ctx context.Context, accountID, runID string) ([]Score, error) {
	if _, err := s.Run(ctx, accountID, runID); err != nil {
		return nil, err
	}
	rows, err := s.q.ListAgentRunScores(ctx, s.pool, sqlc.ListAgentRunScoresParams{RunID: runID, AccountID: accountID})
	if err != nil {
		return nil, fmt.Errorf("list run scores: %w", err)
	}
	out := make([]Score, 0, len(rows))
	for _, row := range rows {
		out = append(out, scoreFrom(row))
	}
	return out, nil
}

// DeleteScore deletes one rater's score of a name, or every rater's when
// rater is nil. ErrNotFound: there was none.
func (s *Store) DeleteScore(ctx context.Context, accountID, runID, name string, rater *string) error {
	if !isUUID(runID) {
		return ErrNotFound
	}
	params := sqlc.DeleteAgentRunScoreParams{RunID: runID, AccountID: accountID, Name: name}
	if rater != nil {
		params.Rater.String, params.Rater.Valid = *rater, true
	}
	n, err := s.q.DeleteAgentRunScore(ctx, s.pool, params)
	if err != nil {
		return fmt.Errorf("delete run score: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// CreateScoreToken stores a token for a run and returns when it ends.
func (s *Store) CreateScoreToken(ctx context.Context, accountID, runID string, n NewScoreToken) (time.Time, error) {
	var expires time.Time
	err := s.scoring(ctx, accountID, runID, func(tx pgx.Tx) error {
		live, err := s.q.CountAgentRunScoreTokens(ctx, tx, runID)
		if err != nil {
			return fmt.Errorf("count score tokens: %w", err)
		}
		if live >= api.AgentRunScoreTokensMax {
			return &LimitError{Limit: "AgentRunScoreTokensMax", Max: api.AgentRunScoreTokensMax, Observed: int(live)}
		}
		at, err := s.q.InsertAgentRunScoreToken(ctx, tx, sqlc.InsertAgentRunScoreTokenParams{TokenHash: n.Hash, RunID: runID, Name: n.Name, Rater: n.Rater,
			AllowedOrigins: n.Origins, TtlSeconds: n.TTL.Seconds()})
		if err != nil {
			return fmt.Errorf("insert score token: %w", err)
		}
		expires = at.Time
		return nil
	})
	return expires, err
}

// ScoreTokenByHash finds a live token.
func (s *Store) ScoreTokenByHash(ctx context.Context, hash []byte) (ScoreToken, error) {
	row, err := s.q.GetAgentRunScoreToken(ctx, s.pool, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return ScoreToken{}, ErrScoreTokenInvalid
	}
	if err != nil {
		return ScoreToken{}, fmt.Errorf("read score token: %w", err)
	}
	return ScoreToken{AccountID: row.AccountID, RunID: row.RunID, Name: row.Name, Rater: row.Rater, Origins: row.AllowedOrigins,
		ExpiresAt: row.ExpiresAt.Time}, nil
}

// RevokeScoreTokens ends every token of a run. Scores already given stay.
func (s *Store) RevokeScoreTokens(ctx context.Context, accountID, runID string) error {
	return s.scoring(ctx, accountID, runID, func(tx pgx.Tx) error {
		if err := s.q.DeleteAgentRunScoreTokens(ctx, tx, runID); err != nil {
			return fmt.Errorf("revoke score tokens: %w", err)
		}
		return nil
	})
}
