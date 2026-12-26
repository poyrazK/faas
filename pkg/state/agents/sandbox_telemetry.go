package agents

// OpenTelemetry export of sandbox metrics and lifecycle events
// (ADR-20261226103000). apid writes an account's destinations, agentd queues
// each session's readings and publish_sandbox_event its events, and meterd
// claims a due destination, sends its rows and settles it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrSandboxTelemetryExists refuses a second destination of the same name.
var ErrSandboxTelemetryExists = errors.New("agents: a sandbox telemetry destination of that name exists")

// SandboxTelemetryDestination is a destination as its owner sees it,
// without its header values.
type SandboxTelemetryDestination struct {
	ID, Name, Endpoint   string
	HeaderNames, Signals []string
	Enabled              bool
	DroppedTotal         int64
	LastSuccessAt        *time.Time
	LastError            string
	CreatedAt, UpdatedAt time.Time
}

// NewSandboxTelemetryDestination is a destination to add, its headers
// already sealed and bound to ID.
type NewSandboxTelemetryDestination struct {
	ID, AccountID, Name, Endpoint string
	HeaderNames, Signals          []string
	HeadersSealed                 []byte
	// Max is the plan's SandboxTelemetryDestinationsMax.
	Max int
}

// SandboxTelemetryUpdate changes what is set. SetHeaders replaces every
// header; without HeadersSealed it removes them.
type SandboxTelemetryUpdate struct {
	Endpoint      *string
	Signals       []string
	Enabled       *bool
	SetHeaders    bool
	HeaderNames   []string
	HeadersSealed []byte
}

func telemetryTime(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	at := t.Time.UTC()
	return &at
}

// CreateSandboxTelemetryDestination adds a destination within the plan's
// count.
func (s *Store) CreateSandboxTelemetryDestination(ctx context.Context, d NewSandboxTelemetryDestination) (SandboxTelemetryDestination, error) {
	var out SandboxTelemetryDestination
	err := s.locked(ctx, d.AccountID, func(tx pgx.Tx) error {
		n, err := s.q.CountSandboxTelemetryDestinations(ctx, tx, d.AccountID)
		if err != nil {
			return fmt.Errorf("count sandbox telemetry destinations: %w", err)
		}
		if int(n) >= d.Max {
			return &LimitError{Limit: "SandboxTelemetryDestinationsMax", Max: d.Max, Observed: int(n)}
		}
		row, err := s.q.CreateSandboxTelemetryDestination(ctx, tx, sqlc.CreateSandboxTelemetryDestinationParams{ID: d.ID, AccountID: d.AccountID,
			Name: d.Name, Endpoint: d.Endpoint, HeaderNames: nonNil(d.HeaderNames), HeadersSealed: d.HeadersSealed, Signals: d.Signals})
		if isUniqueViolation(err) {
			return ErrSandboxTelemetryExists
		}
		if err != nil {
			return fmt.Errorf("create sandbox telemetry destination: %w", err)
		}
		out = sandboxTelemetryDestination(sqlc.ListSandboxTelemetryDestinationsRow(row))
		return nil
	})
	return out, err
}

// SandboxTelemetryDestinations lists an account's destinations by name.
func (s *Store) SandboxTelemetryDestinations(ctx context.Context, accountID string) ([]SandboxTelemetryDestination, error) {
	rows, err := s.q.ListSandboxTelemetryDestinations(ctx, s.pool, accountID)
	if err != nil {
		return nil, fmt.Errorf("list sandbox telemetry destinations: %w", err)
	}
	out := make([]SandboxTelemetryDestination, 0, len(rows))
	for _, r := range rows {
		out = append(out, sandboxTelemetryDestination(r))
	}
	return out, nil
}

// UpdateSandboxTelemetryDestination changes a destination and has it tried
// at once. Turning it off drops what waited for it.
func (s *Store) UpdateSandboxTelemetryDestination(ctx context.Context, accountID, name string, u SandboxTelemetryUpdate) (SandboxTelemetryDestination, error) {
	p := sqlc.UpdateSandboxTelemetryDestinationParams{AccountID: accountID, Name: name, SetHeaders: u.SetHeaders,
		HeaderNames: nonNil(u.HeaderNames), HeadersSealed: u.HeadersSealed, Signals: u.Signals}
	if u.Endpoint != nil {
		p.Endpoint = optText(*u.Endpoint)
	}
	if u.Enabled != nil {
		p.Enabled = pgtype.Bool{Bool: *u.Enabled, Valid: true}
	}
	var out SandboxTelemetryDestination
	err := s.locked(ctx, accountID, func(tx pgx.Tx) error {
		row, err := s.q.UpdateSandboxTelemetryDestination(ctx, tx, p)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("update sandbox telemetry destination: %w", err)
		}
		out = sandboxTelemetryDestination(sqlc.ListSandboxTelemetryDestinationsRow(row))
		if err := s.q.ClearDisabledSandboxTelemetry(ctx, tx, out.ID); err != nil {
			return fmt.Errorf("clear disabled sandbox telemetry: %w", err)
		}
		return nil
	})
	return out, err
}

// DeleteSandboxTelemetryDestination removes a destination and what waited
// for it.
func (s *Store) DeleteSandboxTelemetryDestination(ctx context.Context, accountID, name string) error {
	n, err := s.q.DeleteSandboxTelemetryDestination(ctx, s.pool, sqlc.DeleteSandboxTelemetryDestinationParams{AccountID: accountID, Name: name})
	if err != nil {
		return fmt.Errorf("delete sandbox telemetry destination: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func sandboxTelemetryDestination(r sqlc.ListSandboxTelemetryDestinationsRow) SandboxTelemetryDestination {
	return SandboxTelemetryDestination{ID: r.ID, Name: r.Name, Endpoint: r.Endpoint, HeaderNames: r.HeaderNames, Signals: r.Signals,
		Enabled: r.Enabled, DroppedTotal: r.DroppedTotal, LastSuccessAt: telemetryTime(r.LastSuccessAt), LastError: r.LastError,
		CreatedAt: r.CreatedAt.Time.UTC(), UpdatedAt: r.UpdatedAt.Time.UTC()}
}

// SandboxReading is one session's stats over a usage interval, as queued.
// The network counters run since StartedAt.
type SandboxReading struct {
	At               time.Time `json:"at"`
	StartedAt        time.Time `json:"started_at"`
	CPUPercent       float64   `json:"cpu_percent"`
	CPUPeakPercent   float64   `json:"cpu_peak_percent"`
	VCPUs            int       `json:"vcpus"`
	MemoryBytes      int64     `json:"memory_bytes"`
	MemoryLimitBytes int64     `json:"memory_limit_bytes"`
	DiskUsedBytes    int64     `json:"disk_used_bytes"`
	DiskTotalBytes   int64     `json:"disk_total_bytes"`
	ReceivedBytes    int64     `json:"received_bytes"`
	SentBytes        int64     `json:"sent_bytes"`
}

// SandboxTelemetryMetric is a queued reading with its session.
type SandboxTelemetryMetric struct {
	SandboxReading
	SandboxID string            `json:"sandbox_id"`
	Kind      string            `json:"kind"`
	Preset    string            `json:"preset"`
	Labels    map[string]string `json:"labels"`
}

// SandboxTelemetryEvent is a queued lifecycle event, as
// publish_sandbox_event wrote it.
type SandboxTelemetryEvent struct {
	Type    string         `json:"type"`
	EventID string         `json:"event_id"`
	Data    map[string]any `json:"data"`
}

// RecordSandboxTelemetry queues a reading for each of the session account's
// destinations that take metrics, and returns how many took it.
func (s *Store) RecordSandboxTelemetry(ctx context.Context, id, token string, r SandboxReading) (int, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return 0, fmt.Errorf("encode sandbox reading: %w", err)
	}
	n, err := s.q.RecordSandboxTelemetryReading(ctx, s.pool, sqlc.RecordSandboxTelemetryReadingParams{Reading: raw, ObservedAt: pgTime(r.At),
		SessionID: id, LeaseToken: token})
	if err != nil {
		return 0, fmt.Errorf("record sandbox telemetry: %w", err)
	}
	return int(n), nil
}

// SandboxTelemetryClaim is a due destination leased to the caller. Running
// is how many sandboxes its account runs now, and StartedTotal how many
// started since CreatedAt, as of the last settled delivery.
type SandboxTelemetryClaim struct {
	ID, Plan, Endpoint    string
	HeadersSealed         []byte
	Signals               []string
	StartedTotal, Running int64
	CreatedAt, ClaimedAt  time.Time
	LeaseUntil            time.Time
	FailingSince          *time.Time
}

// ClaimSandboxTelemetryDestinations leases up to limit due destinations.
func (s *Store) ClaimSandboxTelemetryDestinations(ctx context.Context, lease time.Duration, limit int) ([]SandboxTelemetryClaim, error) {
	rows, err := s.q.ClaimSandboxTelemetryDestinations(ctx, s.pool, sqlc.ClaimSandboxTelemetryDestinationsParams{
		LeaseSeconds: lease.Seconds(), MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("claim sandbox telemetry destinations: %w", err)
	}
	out := make([]SandboxTelemetryClaim, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxTelemetryClaim{ID: r.ID, Plan: r.Plan, Endpoint: r.Endpoint, HeadersSealed: r.HeadersSealed, Signals: r.Signals,
			StartedTotal: r.StartedTotal, Running: r.Running, CreatedAt: r.CreatedAt.Time.UTC(), ClaimedAt: r.ClaimedAt.Time,
			LeaseUntil: r.LeaseUntil.Time, FailingSince: telemetryTime(r.FailingSince)})
	}
	return out, nil
}

// SandboxTelemetryRow is one queued row: exactly one of Metric and Event is
// set, or neither when its payload does not decode.
type SandboxTelemetryRow struct {
	ID         int64
	ObservedAt time.Time
	Metric     *SandboxTelemetryMetric
	Event      *SandboxTelemetryEvent
}

// SandboxTelemetryRows reads a destination's oldest queued rows.
func (s *Store) SandboxTelemetryRows(ctx context.Context, destinationID string, limit int) ([]SandboxTelemetryRow, error) {
	rows, err := s.q.SandboxTelemetryRows(ctx, s.pool, sqlc.SandboxTelemetryRowsParams{DestinationID: destinationID, MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("read sandbox telemetry rows: %w", err)
	}
	out := make([]SandboxTelemetryRow, 0, len(rows))
	for _, r := range rows {
		row := SandboxTelemetryRow{ID: r.ID, ObservedAt: r.ObservedAt.Time.UTC()}
		switch r.Kind {
		case "metric":
			var m SandboxTelemetryMetric
			if json.Unmarshal(r.Payload, &m) == nil {
				row.Metric = &m
			}
		case "event":
			var e SandboxTelemetryEvent
			if json.Unmarshal(r.Payload, &e) == nil {
				row.Event = &e
			}
		}
		out = append(out, row)
	}
	return out, nil
}

// SandboxTelemetrySettle ends a claim. Done rows were delivered or can never
// be; the rest wait for the next pass.
type SandboxTelemetrySettle struct {
	Done             []int64
	Started, Dropped int64
	Succeeded        bool
	LastError        string
	RetryAfter       time.Duration
}

// SettleSandboxTelemetryDestination records a delivery and releases the
// lease. It reports false, changing nothing, when the lease is no longer
// the caller's.
func (s *Store) SettleSandboxTelemetryDestination(ctx context.Context, c SandboxTelemetryClaim, in SandboxTelemetrySettle) (bool, error) {
	settled := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		n, err := s.q.SettleSandboxTelemetryDestination(ctx, tx, sqlc.SettleSandboxTelemetryDestinationParams{ID: c.ID, LeaseUntil: pgTime(c.LeaseUntil),
			ClaimedAt: pgTime(c.ClaimedAt), RetrySeconds: in.RetryAfter.Seconds(), Started: in.Started, Dropped: in.Dropped, Succeeded: in.Succeeded,
			LastError: in.LastError})
		if err != nil || n == 0 {
			return err
		}
		settled = true
		if len(in.Done) == 0 {
			return nil
		}
		return s.q.DeleteSandboxTelemetryRows(ctx, tx, sqlc.DeleteSandboxTelemetryRowsParams{DestinationID: c.ID, Ids: in.Done})
	})
	if err != nil {
		return false, fmt.Errorf("settle sandbox telemetry destination: %w", err)
	}
	return settled, nil
}

// ExpireSandboxTelemetry drops rows queued before the cut and counts them on
// their destinations.
func (s *Store) ExpireSandboxTelemetry(ctx context.Context, before time.Time) error {
	if _, err := s.q.ExpireSandboxTelemetry(ctx, s.pool, pgTime(before)); err != nil {
		return fmt.Errorf("expire sandbox telemetry: %w", err)
	}
	return nil
}
