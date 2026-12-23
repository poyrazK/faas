package agents

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ADR-20261218143724 slice 5b-3: push notifications for inbound A2A tasks.

// A2APushConfig is a webhook a task's caller registered. Credentials are
// opened only for delivery; reads leave them out.
type A2APushConfig struct {
	TaskID, ID, Consumer string
	URL, Token, Scheme   string
	Credentials          []byte
}

// A2APush is a claimed delivery: the config, the last (state, turn)
// delivered to it, and failed attempts at the current one.
type A2APush struct {
	A2APushConfig
	DeliveredKey string
	Attempts     int
	lease        pgtype.Timestamptz
}

func pushConfig(r sqlc.AgentA2aPushConfig) A2APushConfig {
	return A2APushConfig{TaskID: r.HandoffID.String(), ID: r.ConfigID, Consumer: r.ConsumerID.String(), URL: r.Url, Token: r.Token, Scheme: r.AuthScheme}
}

// SetA2APush adds or replaces a push config on one of the consumer's
// tasks; the task's current state is delivered to it next.
func (s *Store) SetA2APush(ctx context.Context, c A2APushConfig, now time.Time) (A2APushConfig, error) {
	if _, err := s.A2ATask(ctx, c.Consumer, c.TaskID, now); err != nil {
		return A2APushConfig{}, err
	}
	n, err := s.q.CountAgentA2APushConfigs(ctx, s.pool, sqlc.CountAgentA2APushConfigsParams{HandoffID: eventID(c.TaskID), ConfigID: c.ID})
	if err != nil {
		return A2APushConfig{}, err
	}
	if int(n) >= api.AgentA2APushConfigsPerTask {
		return A2APushConfig{}, &LimitError{Limit: "AgentA2APushConfigsPerTask", Max: api.AgentA2APushConfigsPerTask, Observed: int(n) + 1}
	}
	var sealed []byte
	if c.Scheme != "" {
		if sealed, err = s.payloads.Seal("a2a-push-credentials", c.Credentials, 1024, c.TaskID, c.ID); err != nil {
			return A2APushConfig{}, err
		}
	}
	r, err := s.q.UpsertAgentA2APushConfig(ctx, s.pool, sqlc.UpsertAgentA2APushConfigParams{HandoffID: eventID(c.TaskID), ConfigID: c.ID,
		ConsumerID: eventID(c.Consumer), Url: c.URL, Token: c.Token, AuthScheme: c.Scheme, Credentials: sealed, AsOf: eventTime(now)})
	if errors.Is(err, pgx.ErrNoRows) {
		return A2APushConfig{}, ErrNotFound
	}
	if err != nil {
		return A2APushConfig{}, err
	}
	return pushConfig(r), nil
}

// A2APushConfigs lists the push configs of one of the consumer's tasks.
func (s *Store) A2APushConfigs(ctx context.Context, consumer, taskID string, now time.Time) ([]A2APushConfig, error) {
	if _, err := s.A2ATask(ctx, consumer, taskID, now); err != nil {
		return nil, err
	}
	rows, err := s.q.ListAgentA2APushConfigs(ctx, s.pool, eventID(taskID))
	if err != nil {
		return nil, err
	}
	out := make([]A2APushConfig, 0, len(rows))
	for _, r := range rows {
		out = append(out, pushConfig(r))
	}
	return out, nil
}

// DeleteA2APush removes a push config from one of the consumer's tasks.
func (s *Store) DeleteA2APush(ctx context.Context, consumer, taskID, id string, now time.Time) error {
	if _, err := s.A2ATask(ctx, consumer, taskID, now); err != nil {
		return err
	}
	n, err := s.q.DeleteAgentA2APushConfig(ctx, s.pool, sqlc.DeleteAgentA2APushConfigParams{HandoffID: eventID(taskID), ConfigID: id})
	if err == nil && n == 0 {
		err = ErrNotFound
	}
	return err
}

// ClaimA2APushes leases due push configs for one delivery attempt each. A
// row that cannot be read is in the error; the others are returned with it.
func (s *Store) ClaimA2APushes(ctx context.Context, now time.Time, batch int32) ([]A2APush, error) {
	rows, err := s.q.ClaimAgentA2APushes(ctx, s.pool, sqlc.ClaimAgentA2APushesParams{AsOf: eventTime(now), Batch: batch})
	if err != nil {
		return nil, err
	}
	out := make([]A2APush, 0, len(rows))
	var failures []error
	for _, r := range rows {
		p := A2APush{A2APushConfig: pushConfig(r), DeliveredKey: r.DeliveredKey, Attempts: int(r.Attempts), lease: r.NextAttemptAt}
		if r.Credentials != nil {
			if p.Credentials, err = s.payloads.Open(ctx, "a2a-push-credentials", r.Credentials, p.TaskID, p.ID); err != nil {
				failures = append(failures, fmt.Errorf("push config %s of task %s: %w", p.ID, p.TaskID, err))
				continue
			}
		}
		out = append(out, p)
	}
	return out, errors.Join(failures...)
}

// FinishA2APush records an attempt. A zero next ends deliveries until the
// config changes. A config replaced since the claim is due again and stays so.
func (s *Store) FinishA2APush(ctx context.Context, claimed A2APush, delivered string, attempts, status int, next time.Time) error {
	p := sqlc.FinishAgentA2APushParams{DeliveredKey: delivered, Attempts: int32(attempts), LastStatus: int32(status),
		HandoffID: eventID(claimed.TaskID), ConfigID: claimed.ID, Lease: claimed.lease}
	if !next.IsZero() {
		p.NextAttemptAt = eventTime(next)
	}
	return s.q.FinishAgentA2APush(ctx, s.pool, p)
}
