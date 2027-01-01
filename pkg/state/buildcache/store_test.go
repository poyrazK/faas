//go:build !no_pg

package buildcache_test

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state/buildcache"
)

const (
	alice = "11111111-1111-1111-1111-111111111111"
	bob   = "22222222-2222-2222-2222-222222222222"
	big   = int64(1 << 30)
)

func open(t *testing.T) (*buildcache.Store, *pgxpool.Pool) {
	t.Helper()
	pool := pgtest.Open(t)
	raw, err := migrations.FS.ReadFile("20270101210534100_build_cache.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- +goose Down")
	for _, q := range []string{`CREATE TABLE accounts (id uuid PRIMARY KEY, plan text NOT NULL)`, up, up, // the second run proves replay
		`INSERT INTO accounts VALUES ('` + alice + `','pro'),('` + bob + `','hobby')`} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	return buildcache.New(pool), pool
}

func put(t *testing.T, s *buildcache.Store, account, key string, size, capBytes int64) buildcache.Entry {
	t.Helper()
	e := buildcache.Entry{ID: uuid.NewString(), AccountID: account, Tool: buildcache.ToolTurborepo, Key: key, SizeBytes: size, TaskDurationMS: 1200, Tag: "sig"}
	if err := s.Begin(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	if err := s.Publish(t.Context(), e, capBytes); err != nil {
		t.Fatal(err)
	}
	return e
}

func wantUsage(t *testing.T, s *buildcache.Store, account string, bytes, entries int64) {
	t.Helper()
	u, err := s.Usage(t.Context(), account, 30)
	if err != nil {
		t.Fatal(err)
	}
	if u.Bytes != bytes || u.Entries != entries {
		t.Fatalf("usage is %d bytes in %d entries, want %d in %d", u.Bytes, u.Entries, bytes, entries)
	}
}

func wantMissing(t *testing.T, s *buildcache.Store, account, key string) {
	t.Helper()
	if _, err := s.Find(t.Context(), account, buildcache.ToolTurborepo, key); !errors.Is(err, buildcache.ErrNotFound) {
		t.Fatalf("%s: got %v, want ErrNotFound", key, err)
	}
}

func TestEntryIsVisibleOnlyAfterPublishAndOnlyToItsAccount(t *testing.T) {
	s, _ := open(t)
	e := buildcache.Entry{ID: uuid.NewString(), AccountID: alice, Tool: buildcache.ToolTurborepo, Key: "k", SizeBytes: 10}
	if err := s.Begin(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	wantMissing(t, s, alice, "k")
	if err := s.Publish(t.Context(), e, big); err != nil {
		t.Fatal(err)
	}
	got, err := s.Find(t.Context(), alice, buildcache.ToolTurborepo, "k")
	if err != nil || got.ID != e.ID || got.SizeBytes != 10 {
		t.Fatalf("got %+v, %v", got, err)
	}
	wantMissing(t, s, bob, "k")
	// A discarded upload cannot be published later.
	late := buildcache.Entry{ID: uuid.NewString(), AccountID: alice, Tool: buildcache.ToolTurborepo, Key: "late", SizeBytes: 5}
	if err := errors.Join(s.Begin(t.Context(), late), s.Discard(t.Context(), late.ID)); err != nil {
		t.Fatal(err)
	}
	if err := s.Publish(t.Context(), late, big); !errors.Is(err, buildcache.ErrNotFound) {
		t.Fatalf("published a discarded upload: %v", err)
	}
	wantUsage(t, s, alice, 10, 1)
}

func TestReuploadReplacesTheEntry(t *testing.T) {
	s, _ := open(t)
	first := put(t, s, alice, "k", 10, big)
	second := put(t, s, alice, "k", 30, big)
	got, err := s.Find(t.Context(), alice, buildcache.ToolTurborepo, "k")
	if err != nil || got.ID != second.ID || got.Tag != "sig" || got.TaskDurationMS != 1200 {
		t.Fatalf("got %+v, %v", got, err)
	}
	wantUsage(t, s, alice, 30, 1)
	gone, err := s.Deleted(t.Context(), 0)
	if err != nil || len(gone) != 1 || gone[0] != (buildcache.Deleted{ID: first.ID, AccountID: alice}) {
		t.Fatalf("deleted %+v, %v", gone, err)
	}
	if gone, err = s.Deleted(t.Context(), time.Hour); err != nil || len(gone) != 0 {
		t.Fatalf("deleted within the grace %+v, %v", gone, err)
	}
	if err := s.Remove(t.Context(), first.ID); err != nil {
		t.Fatal(err)
	}
	if gone, err = s.Deleted(t.Context(), 0); err != nil || len(gone) != 0 {
		t.Fatalf("deleted after remove %+v, %v", gone, err)
	}
}

func TestFullCacheDropsTheLeastRecentlyUsed(t *testing.T) {
	s, pool := open(t)
	for i, key := range []string{"a", "b", "c"} {
		e := put(t, s, alice, key, 10, 30)
		if _, err := pool.Exec(t.Context(), `UPDATE build_cache_entries SET last_used_at = now() - make_interval(hours => $2) WHERE id = $1`, e.ID, 10-i); err != nil {
			t.Fatal(err)
		}
	}
	put(t, s, bob, "a", 10, 30)
	// a is the oldest, but it was just used.
	a, err := s.Find(t.Context(), alice, buildcache.ToolTurborepo, "a")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Touch(t.Context(), a.ID); err != nil {
		t.Fatal(err)
	}
	put(t, s, alice, "d", 5, 30)
	wantMissing(t, s, alice, "b")
	for _, key := range []string{"a", "c", "d"} {
		if _, err := s.Find(t.Context(), alice, buildcache.ToolTurborepo, key); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
	}
	wantUsage(t, s, alice, 25, 3)
	wantUsage(t, s, bob, 10, 1)
}

func TestParallelUploadsStayWithinTheCap(t *testing.T) {
	s, pool := open(t)
	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i := range 40 {
		wg.Go(func() {
			e := buildcache.Entry{ID: uuid.NewString(), AccountID: alice, Tool: buildcache.ToolTurborepo, Key: fmt.Sprintf("k%d", i%25), SizeBytes: 10}
			if err := s.Begin(t.Context(), e); err != nil {
				errs <- err
				return
			}
			errs <- s.Publish(t.Context(), e, 100)
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	wantUsage(t, s, alice, 100, 10)
	var bytes int64
	if err := pool.QueryRow(t.Context(), `SELECT sum(size_bytes) FROM build_cache_entries WHERE state = 'live'`).Scan(&bytes); err != nil || bytes != 100 {
		t.Fatalf("live entries hold %d bytes, %v", bytes, err)
	}
}

func TestTrimAndClear(t *testing.T) {
	s, pool := open(t)
	idle := put(t, s, alice, "idle", 10, big)
	put(t, s, alice, "x", 10, big)
	put(t, s, alice, "y", 10, big)
	if _, err := pool.Exec(t.Context(), `UPDATE build_cache_entries SET last_used_at = now() - interval '15 days' WHERE id = $1`, idle.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Trim(t.Context(), alice, big, 14*24*time.Hour); err != nil || n != 1 {
		t.Fatalf("trimmed %d, %v", n, err)
	}
	wantMissing(t, s, alice, "idle")
	if n, err := s.Trim(t.Context(), alice, 10, 14*24*time.Hour); err != nil || n != 1 {
		t.Fatalf("trimmed %d to a smaller plan, %v", n, err)
	}
	if n, err := s.Clear(t.Context(), alice); err != nil || n != 1 {
		t.Fatalf("cleared %d, %v", n, err)
	}
	wantUsage(t, s, alice, 0, 0)
}

func TestDropAndAbandon(t *testing.T) {
	s, pool := open(t)
	e := put(t, s, alice, "k", 10, big)
	for range 2 { // the second drop finds nothing
		if err := s.Drop(t.Context(), alice, e.ID); err != nil {
			t.Fatal(err)
		}
	}
	wantUsage(t, s, alice, 0, 0)
	lost := buildcache.Entry{ID: uuid.NewString(), AccountID: alice, Tool: buildcache.ToolTurborepo, Key: "lost", SizeBytes: 5}
	if err := errors.Join(s.Begin(t.Context(), lost), s.Abandon(t.Context(), time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE build_cache_entries SET created_at = now() - interval '2 hours' WHERE id = $1 AND state = 'uploading'`, lost.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Abandon(t.Context(), time.Hour); err != nil {
		t.Fatal(err)
	}
	if gone, err := s.Deleted(t.Context(), 0); err != nil || len(gone) != 2 {
		t.Fatalf("deleted %+v, %v", gone, err)
	}
}

func TestDeletedAccountIsForgottenOnceEmpty(t *testing.T) {
	s, pool := open(t)
	put(t, s, alice, "k", 10, big)
	put(t, s, bob, "k", 10, big)
	if err := errors.Join(s.Record(t.Context(), alice, buildcache.Activity{Hits: 1}), s.Record(t.Context(), bob, buildcache.Activity{Hits: 1})); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `DELETE FROM accounts WHERE id = $1`, alice); err != nil {
		t.Fatal(err)
	}
	got, err := s.Accounts(t.Context(), "")
	if err != nil || len(got) != 2 || got[0] != (buildcache.Account{ID: alice}) || got[1] != (buildcache.Account{ID: bob, Plan: "hobby"}) {
		t.Fatalf("accounts %+v, %v", got, err)
	}
	if got, err = s.Accounts(t.Context(), alice); err != nil || len(got) != 1 {
		t.Fatalf("accounts after alice %+v, %v", got, err)
	}
	// Not while it holds entries, whose files the sweep still has to delete.
	if err := s.Forget(t.Context(), alice); err != nil {
		t.Fatal(err)
	}
	wantUsage(t, s, alice, 10, 1)
	if _, err := s.Clear(t.Context(), alice); err != nil {
		t.Fatal(err)
	}
	// An account that still exists keeps its counts.
	if _, err := s.Clear(t.Context(), bob); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(s.Forget(t.Context(), alice), s.Forget(t.Context(), bob)); err != nil {
		t.Fatal(err)
	}
	if got, err = s.Accounts(t.Context(), ""); err != nil || len(got) != 1 || got[0].ID != bob {
		t.Fatalf("accounts %+v, %v", got, err)
	}
	var days int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM build_cache_daily`).Scan(&days); err != nil || days != 1 {
		t.Fatalf("%d days of counts left, %v", days, err)
	}
}

func TestActivityAddsUpAndOldDaysGo(t *testing.T) {
	s, pool := open(t)
	a := buildcache.Activity{Hits: 2, Misses: 1, Uploads: 1, DownloadedBytes: 50, UploadedBytes: 20, SavedMS: 9000}
	for range 2 {
		if err := s.Record(t.Context(), alice, a); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO build_cache_daily (account_id, day, hits) VALUES ($1, current_date - 40, 7), ($1, current_date - 100, 7)`, alice); err != nil {
		t.Fatal(err)
	}
	u, err := s.Usage(t.Context(), alice, 30)
	want := buildcache.Activity{Hits: 4, Misses: 2, Uploads: 2, DownloadedBytes: 100, UploadedBytes: 40, SavedMS: 18000}
	if err != nil || u.Activity != want {
		t.Fatalf("activity %+v, %v", u.Activity, err)
	}
	if err := s.Prune(t.Context(), 90); err != nil {
		t.Fatal(err)
	}
	if u, err = s.Usage(t.Context(), alice, 365); err != nil || u.Activity.Hits != 11 {
		t.Fatalf("hits after prune %d, %v", u.Activity.Hits, err)
	}
}

func TestToolsShareTheCapNotTheKeys(t *testing.T) {
	s, _ := open(t)
	for _, e := range []buildcache.Entry{{Tool: buildcache.ToolGo, SizeBytes: 0}, {Tool: buildcache.ToolGradle, SizeBytes: 10}, {Tool: buildcache.ToolBazel, SizeBytes: 20}} {
		e.ID, e.AccountID, e.Key = uuid.NewString(), alice, "same"
		if err := errors.Join(s.Begin(t.Context(), e), s.Publish(t.Context(), e, big)); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Find(t.Context(), alice, e.Tool, "same"); err != nil || got.ID != e.ID || got.Tool != e.Tool {
			t.Fatalf("%s: %+v, %v", e.Tool, got, err)
		}
	}
	wantMissing(t, s, alice, "same") // Turborepo has none
	wantUsage(t, s, alice, 30, 3)
	// Clearing takes the entries without a file too, also when nothing else is left.
	if n, err := s.Clear(t.Context(), alice); err != nil || n != 3 {
		t.Fatalf("cleared %d, %v", n, err)
	}
	e := buildcache.Entry{ID: uuid.NewString(), AccountID: alice, Tool: buildcache.ToolGo, Key: "empty"}
	if err := errors.Join(s.Begin(t.Context(), e), s.Publish(t.Context(), e, big)); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Clear(t.Context(), alice); err != nil || n != 1 {
		t.Fatalf("cleared %d, %v", n, err)
	}
	wantUsage(t, s, alice, 0, 0)
}
