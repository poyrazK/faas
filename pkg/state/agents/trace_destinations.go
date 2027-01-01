package agents

// OpenTelemetry export of finished runs (ADR-20261222121500 amendment 4). A
// trigger queues a run for its account's destinations when it ends; apid
// claims a due destination, sends its runs and settles it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrTraceDestinationExists refuses a second destination of the same name.
var ErrTraceDestinationExists = errors.New("agents: a telemetry destination of that name exists")

// TraceTarget is where and how a destination's runs are sent. SecretGroup and
// SecretKey name its credential; both are empty when it has none.
type TraceTarget struct {
	Endpoint, Auth, AuthHeader string
	SecretGroup, SecretKey     string
	Headers                    map[string]string
	IncludeContent             bool
}

// TraceDestination is a destination as its owner sees it.
type TraceDestination struct {
	TraceTarget
	ID, Name, Preset        string
	Enabled                 bool
	SentTotal, DroppedTotal int64
	LastSuccessAt           *time.Time
	LastError               string
	CreatedAt, UpdatedAt    time.Time
}

// NewTraceDestination is a destination to add. Max is the plan's
// AgentTelemetryDestinationsMax.
type NewTraceDestination struct {
	TraceTarget
	ID, AccountID, Name, Preset string
	Max                         int
}

// TraceDestinationUpdate changes what is set.
type TraceDestinationUpdate struct {
	SecretGroup, SecretKey  *string
	IncludeContent, Enabled *bool
}

func optTextPtr(s *string) pgtype.Text {
	if s == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *s, Valid: true}
}

func optBoolPtr(b *bool) pgtype.Bool {
	if b == nil {
		return pgtype.Bool{}
	}
	return pgtype.Bool{Bool: *b, Valid: true}
}

func optTimePtr(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	at := t.Time.UTC()
	return &at
}

func traceHeaders(raw []byte) (map[string]string, error) {
	headers := map[string]string{}
	if err := json.Unmarshal(raw, &headers); err != nil {
		return nil, fmt.Errorf("decode telemetry headers: %w", err)
	}
	return headers, nil
}

// CreateTraceDestination adds a destination within the plan's count.
func (s *Store) CreateTraceDestination(ctx context.Context, d NewTraceDestination) (TraceDestination, error) {
	if d.Headers == nil {
		d.Headers = map[string]string{}
	}
	headers, err := json.Marshal(d.Headers)
	if err != nil {
		return TraceDestination{}, fmt.Errorf("encode telemetry headers: %w", err)
	}
	var out TraceDestination
	err = s.locked(ctx, d.AccountID, func(tx pgx.Tx) error {
		n, err := s.q.CountAgentTraceDestinations(ctx, tx, d.AccountID)
		if err != nil {
			return fmt.Errorf("count telemetry destinations: %w", err)
		}
		if int(n) >= d.Max {
			return &LimitError{Limit: "AgentTelemetryDestinationsMax", Max: d.Max, Observed: int(n)}
		}
		row, err := s.q.CreateAgentTraceDestination(ctx, tx, sqlc.CreateAgentTraceDestinationParams{ID: d.ID, AccountID: d.AccountID, Name: d.Name,
			Preset: d.Preset, Endpoint: d.Endpoint, Auth: d.Auth, AuthHeader: d.AuthHeader, SecretGroup: d.SecretGroup, SecretKey: d.SecretKey,
			Headers: headers, IncludeContent: d.IncludeContent})
		if isUniqueViolation(err) {
			return ErrTraceDestinationExists
		}
		if err != nil {
			return fmt.Errorf("create telemetry destination: %w", err)
		}
		out, err = traceDestination(sqlc.ListAgentTraceDestinationsRow(row))
		return err
	})
	return out, err
}

// TraceDestinations lists an account's destinations by name.
func (s *Store) TraceDestinations(ctx context.Context, accountID string) ([]TraceDestination, error) {
	rows, err := s.q.ListAgentTraceDestinations(ctx, s.pool, accountID)
	if err != nil {
		return nil, fmt.Errorf("list telemetry destinations: %w", err)
	}
	out := make([]TraceDestination, 0, len(rows))
	for _, r := range rows {
		d, err := traceDestination(r)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}

// UpdateTraceDestination changes a destination and has it tried at once.
// Turning it off drops the runs that waited for it.
func (s *Store) UpdateTraceDestination(ctx context.Context, accountID, name string, u TraceDestinationUpdate) (TraceDestination, error) {
	var out TraceDestination
	err := s.locked(ctx, accountID, func(tx pgx.Tx) error {
		row, err := s.q.UpdateAgentTraceDestination(ctx, tx, sqlc.UpdateAgentTraceDestinationParams{AccountID: accountID, Name: name,
			SecretGroup: optTextPtr(u.SecretGroup), SecretKey: optTextPtr(u.SecretKey), IncludeContent: optBoolPtr(u.IncludeContent), Enabled: optBoolPtr(u.Enabled)})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("update telemetry destination: %w", err)
		}
		if out, err = traceDestination(sqlc.ListAgentTraceDestinationsRow(row)); err != nil {
			return err
		}
		if err := s.q.ClearDisabledAgentTraceExports(ctx, tx, out.ID); err != nil {
			return fmt.Errorf("clear disabled telemetry: %w", err)
		}
		return nil
	})
	return out, err
}

// DeleteTraceDestination removes a destination and the runs that waited for
// it.
func (s *Store) DeleteTraceDestination(ctx context.Context, accountID, name string) error {
	n, err := s.q.DeleteAgentTraceDestination(ctx, s.pool, sqlc.DeleteAgentTraceDestinationParams{AccountID: accountID, Name: name})
	if err != nil {
		return fmt.Errorf("delete telemetry destination: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func traceDestination(r sqlc.ListAgentTraceDestinationsRow) (TraceDestination, error) {
	headers, err := traceHeaders(r.Headers)
	return TraceDestination{ID: r.ID, Name: r.Name, Preset: r.Preset, Enabled: r.Enabled, SentTotal: r.SentTotal, DroppedTotal: r.DroppedTotal,
		LastSuccessAt: optTimePtr(r.LastSuccessAt), LastError: r.LastError, CreatedAt: r.CreatedAt.Time.UTC(), UpdatedAt: r.UpdatedAt.Time.UTC(),
		TraceTarget: TraceTarget{Endpoint: r.Endpoint, Auth: r.Auth, AuthHeader: r.AuthHeader, SecretGroup: r.SecretGroup, SecretKey: r.SecretKey,
			Headers: headers, IncludeContent: r.IncludeContent}}, err
}

// TraceClaim is a due destination leased to the caller.
type TraceClaim struct {
	TraceTarget
	ID, AccountID, Plan   string
	ClaimedAt, LeaseUntil time.Time
	FailingSince          *time.Time
}

// ClaimTraceDestinations leases up to limit destinations that have runs to
// send.
func (s *Store) ClaimTraceDestinations(ctx context.Context, lease time.Duration, limit int) ([]TraceClaim, error) {
	rows, err := s.q.ClaimAgentTraceDestinations(ctx, s.pool, sqlc.ClaimAgentTraceDestinationsParams{LeaseSeconds: lease.Seconds(), MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("claim telemetry destinations: %w", err)
	}
	out := make([]TraceClaim, 0, len(rows))
	for _, r := range rows {
		headers, err := traceHeaders(r.Headers)
		if err != nil {
			return nil, err
		}
		out = append(out, TraceClaim{ID: r.ID, AccountID: r.AccountID, Plan: r.Plan, ClaimedAt: r.ClaimedAt.Time, LeaseUntil: r.LeaseUntil.Time,
			FailingSince: optTimePtr(r.FailingSince), TraceTarget: TraceTarget{Endpoint: r.Endpoint, Auth: r.Auth, AuthHeader: r.AuthHeader,
				SecretGroup: r.SecretGroup, SecretKey: r.SecretKey, Headers: headers, IncludeContent: r.IncludeContent}})
	}
	return out, nil
}

// TraceExports lists the oldest runs that are ready for a destination.
func (s *Store) TraceExports(ctx context.Context, destinationID string, limit int) ([]string, error) {
	ids, err := s.q.AgentTraceExports(ctx, s.pool, sqlc.AgentTraceExportsParams{DestinationID: destinationID, MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list telemetry runs: %w", err)
	}
	return ids, nil
}

// TraceSettle ends a claim. Done runs were delivered or never can be, and
// Later ones could not be sent this time. LastError is empty when every
// delivery worked.
type TraceSettle struct {
	Done, Later   []string
	Sent, Dropped int64
	LastError     string
	RetryAfter    time.Duration
}

// SettleTraceDestination records a delivery and releases the lease. It
// reports false, changing nothing, when the lease is no longer the caller's.
func (s *Store) SettleTraceDestination(ctx context.Context, c TraceClaim, in TraceSettle) (bool, error) {
	settled := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		n, err := s.q.SettleAgentTraceDestination(ctx, tx, sqlc.SettleAgentTraceDestinationParams{ID: c.ID, LeaseUntil: pgTime(c.LeaseUntil),
			ClaimedAt: pgTime(c.ClaimedAt), RetrySeconds: in.RetryAfter.Seconds(), Sent: in.Sent, Dropped: in.Dropped, LastError: in.LastError})
		if err != nil || n == 0 {
			return err
		}
		settled = true
		if len(in.Done) > 0 {
			if err := s.q.DeleteAgentTraceExports(ctx, tx, sqlc.DeleteAgentTraceExportsParams{DestinationID: c.ID, RunIds: in.Done}); err != nil {
				return err
			}
		}
		if len(in.Later) == 0 {
			return nil
		}
		return s.q.DeferAgentTraceExports(ctx, tx, sqlc.DeferAgentTraceExportsParams{DestinationID: c.ID, RunIds: in.Later, RetrySeconds: in.RetryAfter.Seconds()})
	})
	if err != nil {
		return false, fmt.Errorf("settle telemetry destination: %w", err)
	}
	return settled, nil
}

// ExpireTraceExports drops runs queued before the cut and counts them on
// their destinations.
func (s *Store) ExpireTraceExports(ctx context.Context, before time.Time) error {
	if _, err := s.q.ExpireAgentTraceExports(ctx, s.pool, pgTime(before)); err != nil {
		return fmt.Errorf("expire telemetry runs: %w", err)
	}
	return nil
}

// RunContents reads the recorded content of a run's events up to maxSeq, by
// event.
func (s *Store) RunContents(ctx context.Context, accountID, runID string, maxSeq int64) (map[int64]RunEventContent, error) {
	rows, err := s.q.AgentRunEventContents(ctx, s.pool, sqlc.AgentRunEventContentsParams{RunID: runID, AccountID: accountID, MaxSeq: maxSeq,
		RetentionDays: api.AgentRunContentRetentionDays})
	if err != nil {
		return nil, fmt.Errorf("read run contents: %w", err)
	}
	out := make(map[int64]RunEventContent, len(rows))
	for _, r := range rows {
		var c RunEventContent
		if r.Input.Valid {
			c.Input = &r.Input.String
		}
		if r.Output.Valid {
			c.Output = &r.Output.String
		}
		out[r.Seq] = c
	}
	return out, nil
}
