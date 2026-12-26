// adr: 20261226140000
package state_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type upstreamFixture struct {
	t         *testing.T
	s         *state.PgStore
	pool      *pgxpool.Pool
	appID     string
	accountID string
}

func newUpstreamFixture(t *testing.T, slug string) upstreamFixture {
	t.Helper()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	s := state.NewPgStore(pool)
	appID := seedAppForAllowlist(t, t.Context(), s, slug)
	app, err := s.AppByID(t.Context(), appID)
	if err != nil {
		t.Fatal(err)
	}
	return upstreamFixture{t: t, s: s, pool: pool, appID: appID, accountID: app.AccountID}
}

func upstreamUUID(id string) pgtype.UUID { return pgtype.UUID{Bytes: uuid.MustParse(id), Valid: true} }

func (f upstreamFixture) params(scope, host, hash string, port int32) sqlc.InsertDataUpstreamParams {
	return sqlc.InsertDataUpstreamParams{
		ID: upstreamUUID(uuid.NewString()), AppID: upstreamUUID(f.appID), AccountID: upstreamUUID(f.accountID),
		Source: "explicit", Scope: scope, DeploymentScope: "default", Kind: "postgres",
		Host: host, Port: port, HostRedactedHash: strings.Repeat(hash, 64),
	}
}

func (f upstreamFixture) probe(hash string, port int32, at time.Time, ok bool) {
	f.t.Helper()
	p := sqlc.InsertDataUpstreamProbeParams{
		ID: upstreamUUID(uuid.NewString()), HostRedactedHash: strings.Repeat(hash, 64), Region: "r", Kind: "postgres",
		SampledAt: pgtype.Timestamptz{Time: at, Valid: true}, Ok: ok, Port: pgtype.Int4{Int32: port, Valid: true},
	}
	if ok {
		p.RttMs = pgtype.Int4{Int32: 7, Valid: true}
	} else {
		p.ErrorClass = pgtype.Text{String: "refused", Valid: true}
	}
	if err := f.s.InsertDataUpstreamProbe(f.t.Context(), p); err != nil {
		f.t.Fatal(err)
	}
}

func (f upstreamFixture) breaker(id uuid.UUID, limit int) error {
	on := true
	return f.s.UpdateDataUpstreamCircuitBreaker(f.t.Context(), state.UpdateDataUpstreamCircuitBreakerParams{
		ID: id, AppID: uuid.MustParse(f.appID), AccountID: uuid.MustParse(f.accountID), Enabled: &on, EnabledLimit: limit,
	})
}

func TestPgStoreDataUpstreamLimitHoldsForParallelCreates(t *testing.T) {
	f := newUpstreamFixture(t, "upstream-limit")
	const limit = 3
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		created int
	)
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.s.InsertDataUpstreamWithinLimit(context.Background(), f.params("default", fmt.Sprintf("db%d.example.com", i), "a", 5432), limit)
			var full *state.DataUpstreamQuotaError
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				created++
			case !errors.As(err, &full):
				t.Errorf("create: %v", err)
			}
		}()
	}
	wg.Wait()
	if created != limit {
		t.Fatalf("created %d upstreams, want %d", created, limit)
	}
	rows, err := f.s.ListAllAppDataUpstreams(t.Context(), f.accountID, f.appID)
	if err != nil || len(rows) != limit {
		t.Fatalf("rows = %d, %v", len(rows), err)
	}
	// Naming one that is already there is not a new upstream.
	if _, err := f.s.InsertDataUpstreamWithinLimit(t.Context(), f.params("default", rows[0].Host, "a", 5432), limit); err != nil {
		t.Fatalf("repeating an upstream of a full app: %v", err)
	}
	for i, want := range []bool{true, true, false} {
		err := f.breaker(rows[i].ID, 2)
		var full *state.DataUpstreamQuotaError
		if (err == nil) != want || (err != nil && !errors.As(err, &full)) {
			t.Fatalf("breaker %d: %v", i, err)
		}
	}
	if err := f.breaker(rows[0].ID, 2); err != nil {
		t.Fatalf("a breaker that is already on counted against itself: %v", err)
	}
	// After a downgrade the app is over both caps. What it has keeps working.
	if err := f.breaker(rows[0].ID, 1); err != nil {
		t.Fatalf("tuning a breaker over the cap: %v", err)
	}
	if _, err := f.s.InsertDataUpstreamWithinLimit(t.Context(), f.params("default", rows[0].Host, "a", 5432), 1); err != nil {
		t.Fatalf("repeating an upstream over the cap: %v", err)
	}
}

func TestPgStoreListsUpstreamsByScopeWithTheirBreaker(t *testing.T) {
	f := newUpstreamFixture(t, "upstream-scope")
	id, err := f.s.InsertDataUpstream(t.Context(), f.params("default", "a.example.com", "a", 5432))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.InsertDataUpstream(t.Context(), f.params("staging", "b.example.com", "b", 5432)); err != nil {
		t.Fatal(err)
	}
	if err := f.breaker(id, 1); err != nil {
		t.Fatal(err)
	}
	for scope, want := range map[string]int{"": 2, "default": 1, "staging": 1, "other": 0} {
		rows, err := f.s.ListDataUpstreamsByApp(t.Context(), sqlc.ListDataUpstreamsByAppParams{AppID: upstreamUUID(f.appID), CursorScope: scope, PageLimit: 50})
		if err != nil || len(rows) != want {
			t.Fatalf("scope %q: %d rows, %v; want %d", scope, len(rows), err, want)
		}
		for _, r := range rows {
			if r.CircuitBreakerEnabled != (r.ID == id) {
				t.Fatalf("scope %q: %s breaker = %v", scope, r.Host, r.CircuitBreakerEnabled)
			}
		}
	}
	one, err := f.s.GetDataUpstreamByID(t.Context(), id)
	if err != nil || !one.CircuitBreakerEnabled {
		t.Fatalf("read back = %+v, %v", one, err)
	}
	all, err := f.s.ListAllAppDataUpstreams(t.Context(), f.accountID, f.appID)
	if err != nil || len(all) != 2 || all[0].CircuitBreakerEnabled == all[1].CircuitBreakerEnabled {
		t.Fatalf("all = %+v, %v", all, err)
	}
}

func TestPgStoreCircuitCandidatesUseTheirOwnPortAndAReachedUpstream(t *testing.T) {
	f := newUpstreamFixture(t, "upstream-port")
	now := time.Now().UTC().Truncate(time.Second)
	add := func(host, hash string, port int32) uuid.UUID {
		id, err := f.s.InsertDataUpstream(t.Context(), f.params("default", host, hash, port))
		if err != nil {
			t.Fatal(err)
		}
		if err := f.breaker(id, 9); err != nil {
			t.Fatal(err)
		}
		return id
	}
	healthy := add("db.example.com", "a", 5432)
	add("private.example.com", "b", 5432)
	f.probe("a", 5432, now.Add(-time.Minute), true)
	f.probe("a", 6379, now.Add(-30*time.Second), false) // another account's dead port
	f.probe("b", 5432, now.Add(-30*time.Second), false) // never reached
	rows, err := f.s.ListEgressCircuitCandidates(t.Context(), now.Add(-5*time.Minute))
	if err != nil || len(rows) != 2 {
		t.Fatalf("candidates = %+v, %v", rows, err)
	}
	for _, r := range rows {
		if r.Host == "db.example.com" && !r.OK {
			t.Fatal("a failure on another port counted against a healthy upstream")
		}
		if r.Host == "private.example.com" && !r.Sampled.IsZero() {
			t.Fatal("an upstream the prober never reached has failure samples")
		}
	}
	// An upstream without a sample does not hide the others' placement scores.
	if _, err := f.pool.Exec(t.Context(), `UPDATE data_upstreams SET declared_region='r'`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.InsertDataUpstream(t.Context(), f.params("default", "new.example.com", "c", 5432)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(t.Context(), `UPDATE data_upstreams SET declared_region='r' WHERE host='new.example.com'`); err != nil {
		t.Fatal(err)
	}
	scores, err := f.s.ListAppUpstreamProbeScores(t.Context(), f.accountID, f.appID, "default")
	if err != nil || len(scores) != 2 {
		t.Fatalf("placement scores = %+v, %v", scores, err)
	}
	// The success is stamped, and naming the upstream again keeps it.
	if _, err := f.s.InsertDataUpstream(t.Context(), f.params("default", "db.example.com", "a", 5432)); err != nil {
		t.Fatal(err)
	}
	got, err := f.s.GetDataUpstreamByID(t.Context(), healthy)
	if err != nil || got.LastRTTMs == nil || *got.LastRTTMs != 7 || got.LastProbedAt == nil || !got.LastProbedAt.Equal(now.Add(-time.Minute)) {
		t.Fatalf("last success = %+v, %v", got, err)
	}
	if err := f.s.PruneDataUpstreamProbesOlderThan(t.Context(), now.Add(-45*time.Second)); err != nil {
		t.Fatal(err)
	}
	left, err := f.s.ListDataUpstreamProbesByHostRegion(t.Context(), sqlc.ListDataUpstreamProbesByHostRegionParams{
		HostRedactedHash: strings.Repeat("a", 64), Region: "r", SampledAt: pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true}, Limit: 10,
	})
	if err != nil || len(left) != 1 {
		t.Fatalf("samples after the purge = %d, %v; want 1", len(left), err)
	}
}
