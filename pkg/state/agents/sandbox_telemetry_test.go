// adr: 20261226103000 — readings and lifecycle events are queued only for an
// account's enabled destinations that take them; a due destination is leased
// to one sender, whose settle removes what was delivered; rows past their
// retention are dropped and counted.
package agents_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func telemetryDestination(t *testing.T, s *agents.Store, accountID, name string, signals ...string) agents.SandboxTelemetryDestination {
	t.Helper()
	d, err := s.CreateSandboxTelemetryDestination(context.Background(), agents.NewSandboxTelemetryDestination{ID: uuid.NewString(), AccountID: accountID,
		Name: name, Endpoint: "https://otel.example.com", Signals: signals, Max: 3})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func publishSandboxEvent(t *testing.T, pool *pgxpool.Pool, accountID, typ string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `SELECT publish_sandbox_event($1, $2, '{"sandbox_id":"sb","labels":{"team":"a"}}')`, accountID, typ); err != nil {
		t.Fatal(err)
	}
}

func telemetryRows(t *testing.T, s *agents.Store, id string) (metrics []*agents.SandboxTelemetryMetric, events []string, ids []int64) {
	t.Helper()
	rows, err := s.SandboxTelemetryRows(context.Background(), id, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		ids = append(ids, r.ID)
		if r.Metric != nil {
			metrics = append(metrics, r.Metric)
		}
		if r.Event != nil {
			events = append(events, r.Event.Type)
		}
	}
	return metrics, events, ids
}

func telemetryFixture(t *testing.T) (*pgxpool.Pool, *agents.Store) {
	t.Helper()
	pool, s := agentdFixture(t)
	if _, err := pool.Exec(context.Background(), `ALTER TABLE events ADD COLUMN IF NOT EXISTS at timestamptz`); err != nil {
		t.Fatal(err)
	}
	return pool, s
}

func TestSandboxTelemetryQueue(t *testing.T) {
	pool, s := telemetryFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{IdleTimeoutSec: 120, Labels: map[string]string{"team": "a"}})
	if _, _, err := s.ClaimSandbox(ctx, "agentd", "tok-a", ttl, maxLive(5)); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkSandboxReady(ctx, sb.ID, "tok-a", "node-a", "sandbox-vm"); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Millisecond)
	reading := agents.SandboxReading{At: at, StartedAt: at.Add(-time.Minute), CPUPercent: 12.5, CPUPeakPercent: 80, VCPUs: 2, MemoryBytes: 300 << 20,
		MemoryLimitBytes: 1 << 30, DiskUsedBytes: 5, DiskTotalBytes: 50, ReceivedBytes: 7, SentBytes: 9}
	record := func(token string) int {
		t.Helper()
		n, err := s.RecordSandboxTelemetry(ctx, sb.ID, token, reading)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := record("tok-a"); n != 0 {
		t.Fatalf("an account without destinations queued %d rows", n)
	}
	both := telemetryDestination(t, s, account, "both", "metrics", "logs")
	metrics := telemetryDestination(t, s, account, "metrics", "metrics")
	logs := telemetryDestination(t, s, account, "logs", "logs")
	foreignDest := telemetryDestination(t, s, other, "both", "metrics", "logs")

	if n := record("tok-other"); n != 0 {
		t.Fatalf("another lease queued %d rows", n)
	}
	if n := record("tok-a"); n != 2 {
		t.Fatalf("a reading was queued %d times, want for the two that take metrics", n)
	}
	for _, typ := range []string{"sandbox.ready", "sandbox.action.finished", "sandbox.ended"} {
		publishSandboxEvent(t, pool, account, typ)
	}
	for _, tc := range []struct {
		d       agents.SandboxTelemetryDestination
		metrics int
		events  int
	}{{both, 1, 2}, {metrics, 1, 1}, {logs, 0, 2}, {foreignDest, 0, 0}} {
		m, e, _ := telemetryRows(t, s, tc.d.ID)
		if len(m) != tc.metrics || len(e) != tc.events {
			t.Errorf("%s queued %d readings and events %v, want %d and %d", tc.d.Name, len(m), e, tc.metrics, tc.events)
		}
	}
	m, _, _ := telemetryRows(t, s, both.ID)
	if got := m[0]; got.SandboxReading != reading || got.SandboxID != sb.ID || got.Kind != "ephemeral" || got.Preset != "codex" || got.Labels["team"] != "a" {
		t.Errorf("queued reading = %+v", got)
	}

	// Turning a destination off drops what waited, and nothing is queued.
	off := false
	if d, err := s.UpdateSandboxTelemetryDestination(ctx, account, "both", agents.SandboxTelemetryUpdate{Enabled: &off}); err != nil || d.Enabled {
		t.Fatalf("disable = %+v, %v", d, err)
	}
	publishSandboxEvent(t, pool, account, "sandbox.ended")
	if n := record("tok-a"); n != 1 {
		t.Errorf("a reading was queued %d times, want only for the enabled one", n)
	}
	if _, _, ids := telemetryRows(t, s, both.ID); len(ids) != 0 {
		t.Errorf("a disabled destination holds %d rows", len(ids))
	}
	if err := s.DeleteSandboxTelemetryDestination(ctx, account, "logs"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSandboxTelemetryDestination(ctx, account, "logs"); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("a second delete = %v", err)
	}
}

func TestSandboxTelemetryDestinationRules(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	d := telemetryDestination(t, s, account, "a", "metrics")
	if !d.Enabled || len(d.HeaderNames) != 0 || d.LastSuccessAt != nil {
		t.Errorf("new destination = %+v", d)
	}
	in := agents.NewSandboxTelemetryDestination{ID: uuid.NewString(), AccountID: account, Name: "a", Endpoint: "https://x.example", Signals: []string{"logs"}, Max: 2}
	if _, err := s.CreateSandboxTelemetryDestination(ctx, in); !errors.Is(err, agents.ErrSandboxTelemetryExists) {
		t.Errorf("a second of one name = %v", err)
	}
	in.Name = "b"
	if _, err := s.CreateSandboxTelemetryDestination(ctx, in); err != nil {
		t.Fatal(err)
	}
	in.ID, in.Name = uuid.NewString(), "c"
	var limit *agents.LimitError
	if _, err := s.CreateSandboxTelemetryDestination(ctx, in); !errors.As(err, &limit) || limit.Observed != 2 {
		t.Errorf("one past the plan = %v", err)
	}
	endpoint := "https://new.example"
	got, err := s.UpdateSandboxTelemetryDestination(ctx, account, "a", agents.SandboxTelemetryUpdate{Endpoint: &endpoint, SetHeaders: true,
		HeaderNames: []string{"Authorization"}, HeadersSealed: []byte("sealed")})
	if err != nil || got.Endpoint != endpoint || len(got.HeaderNames) != 1 || got.Signals[0] != "metrics" {
		t.Errorf("update = %+v, %v", got, err)
	}
	got, err = s.UpdateSandboxTelemetryDestination(ctx, account, "a", agents.SandboxTelemetryUpdate{SetHeaders: true})
	if err != nil || len(got.HeaderNames) != 0 || got.Endpoint != endpoint {
		t.Errorf("headers removed = %+v, %v", got, err)
	}
	if _, err := s.UpdateSandboxTelemetryDestination(ctx, other, "a", agents.SandboxTelemetryUpdate{}); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("another account's update = %v", err)
	}
	if ds, err := s.SandboxTelemetryDestinations(ctx, account); err != nil || len(ds) != 2 || ds[0].Name != "a" {
		t.Errorf("list = %+v, %v", ds, err)
	}
}

func TestSandboxTelemetryClaim(t *testing.T) {
	pool, s := telemetryFixture(t)
	ctx := context.Background()
	d := telemetryDestination(t, s, account, "a", "metrics", "logs")
	publishSandboxEvent(t, pool, account, "sandbox.ready")
	publishSandboxEvent(t, pool, account, "sandbox.ended")
	claim := func() []agents.SandboxTelemetryClaim {
		t.Helper()
		got, err := s.ClaimSandboxTelemetryDestinations(ctx, time.Minute, 10)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	first := claim()
	if len(first) != 1 || first[0].ID != d.ID || first[0].Plan != "pro" || first[0].Running != 0 {
		t.Fatalf("claim = %+v", first)
	}
	if again := claim(); len(again) != 0 {
		t.Fatalf("a leased destination was claimed twice: %+v", again)
	}
	_, _, ids := telemetryRows(t, s, d.ID)
	settled, err := s.SettleSandboxTelemetryDestination(ctx, first[0], agents.SandboxTelemetrySettle{Done: ids[:1], Started: 1, Succeeded: true})
	if err != nil || !settled {
		t.Fatalf("settle = %v, %v", settled, err)
	}
	if _, events, _ := telemetryRows(t, s, d.ID); len(events) != 1 || events[0] != "sandbox.ended" {
		t.Errorf("left in the queue: %v", events)
	}
	// A settle without the lease changes nothing.
	if settled, err := s.SettleSandboxTelemetryDestination(ctx, first[0], agents.SandboxTelemetrySettle{Done: ids[1:], Started: 5}); err != nil || settled {
		t.Errorf("a stale settle = %v, %v", settled, err)
	}
	second := claim()
	if len(second) != 1 || second[0].StartedTotal != 1 {
		t.Fatalf("second claim = %+v", second)
	}
	if _, err := s.SettleSandboxTelemetryDestination(ctx, second[0], agents.SandboxTelemetrySettle{Dropped: 3, LastError: "503", RetryAfter: time.Hour}); err != nil {
		t.Fatal(err)
	}
	if got := claim(); len(got) != 0 {
		t.Errorf("a failed destination is due before its retry: %+v", got)
	}
	ds, _ := s.SandboxTelemetryDestinations(ctx, account)
	if ds[0].DroppedTotal != 3 || ds[0].LastError != "503" || ds[0].LastSuccessAt == nil {
		t.Errorf("after a failure: %+v", ds[0])
	}
	// An edit makes it due at once with a clean error.
	if got, err := s.UpdateSandboxTelemetryDestination(ctx, account, "a", agents.SandboxTelemetryUpdate{Signals: []string{"logs"}}); err != nil || got.LastError != "" {
		t.Fatalf("edit = %+v, %v", got, err)
	}
	third := claim()
	if len(third) != 1 || third[0].FailingSince != nil {
		t.Fatalf("claim after an edit = %+v", third)
	}
	// An edit during a delivery is tried at once, whatever the delivery says.
	if _, err := s.UpdateSandboxTelemetryDestination(ctx, account, "a", agents.SandboxTelemetryUpdate{Signals: []string{"logs"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SettleSandboxTelemetryDestination(ctx, third[0], agents.SandboxTelemetrySettle{LastError: "old", RetryAfter: time.Hour}); err != nil {
		t.Fatal(err)
	}
	if ds, _ := s.SandboxTelemetryDestinations(ctx, account); ds[0].LastError != "" {
		t.Errorf("the edited destination shows the old delivery's error %q", ds[0].LastError)
	}
	if got := claim(); len(got) != 1 {
		t.Errorf("the edited destination is not due: %+v", got)
	}

	// Expiry drops and counts, leased or not.
	if err := s.ExpireSandboxTelemetry(ctx, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, events, _ := telemetryRows(t, s, d.ID); len(events) != 1 {
		t.Error("a row within its retention was dropped")
	}
	if err := s.ExpireSandboxTelemetry(ctx, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if ds, _ := s.SandboxTelemetryDestinations(ctx, account); ds[0].DroppedTotal != 4 {
		t.Errorf("dropped total = %d, want 4", ds[0].DroppedTotal)
	}

	// An account that may not run sandboxes is not sent to either.
	telemetryDestination(t, s, other, "a", "metrics")
	if _, err := pool.Exec(ctx, `UPDATE accounts SET status='suspended' WHERE id=$1`, other); err != nil {
		t.Fatal(err)
	}
	if got := claim(); len(got) != 0 {
		t.Errorf("a suspended account's destination was claimed: %+v", got)
	}
}
