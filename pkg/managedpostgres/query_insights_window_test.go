//go:build !no_pg

package managedpostgres

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
)

func TestFixedQueryInsightsWindowReadsCompletedIntervals(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.Open(t)
	store, err := NewPostgresStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	from := time.Date(2026, time.November, 26, 10, 0, 0, 0, time.UTC)
	to := from.Add(10 * time.Minute)
	boot := from.Add(-time.Hour)
	secondBoot := from.Add(4 * time.Minute)
	if _, err = pool.Exec(ctx, `
		create table native_postgres_query_settings (
			database_id uuid primary key, enabled boolean not null, sampled_at timestamptz
		);
		create table native_postgres_query_intervals (
			database_id uuid, started_at timestamptz, ended_at timestamptz, boot_at timestamptz, counters jsonb
		);
	`); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, "insert into native_postgres_query_settings values ($1, true, $2)", id, to); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `
		insert into native_postgres_query_intervals values
		($1, $2::timestamptz - interval '1 minute', $2::timestamptz + interval '1 minute', $4, '[{"query_id":"42","calls":999,"execution_ms":999}]'),
		($1, $2::timestamptz + interval '1 minute', $2::timestamptz + interval '3 minutes', $4, '[{"query_id":"42","calls":20,"execution_ms":200}]'),
		($1, $5::timestamptz, $3::timestamptz, $5, '[]'),
		($1, $3::timestamptz - interval '1 minute', $3::timestamptz + interval '1 minute', $5, '[{"query_id":"42","calls":999,"execution_ms":999}]')
	`, id, from, to, boot, secondBoot); err != nil {
		t.Fatal(err)
	}
	s := &Service{}
	db := Database{ID: uuid.NewString(), ProviderResourceID: id}
	got, err := s.readQueryInsights(ctx, store, db, from, to, true)
	if err != nil || !got.Enabled || got.Until == nil || !got.Until.Equal(to) ||
		got.ObservedBoots == nil || *got.ObservedBoots != 2 || got.ObservedSeconds != 480 ||
		len(got.Queries) != 1 || got.Queries[0].Calls != 20 || got.Queries[0].MeanExecutionMS != 10 {
		t.Fatalf("fixed query report = %+v (%v)", got, err)
	}
	relative, err := s.readQueryInsights(ctx, store, db, from, to, false)
	if err != nil || relative.Until != nil || relative.ObservedBoots != nil ||
		len(relative.Queries) != 1 || relative.Queries[0].Calls != 20 {
		t.Fatalf("relative query report = %+v (%v)", relative, err)
	}
}
