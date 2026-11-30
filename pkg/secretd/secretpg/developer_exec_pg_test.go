//go:build !no_pg

// adr: 20261128195037
package secretpg_test

import (
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/secretd/secretpg"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261128195037 §3: the hourly env exec limit holds under concurrent
// opens by one person: the count and the audit append are atomic.
func TestRecordDeveloperOpenLimitIsAtomic(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	store := secretpg.New(pool, state.NewPgStore(pool))
	ctx := t.Context()
	account, app, user := uuid.NewString(), uuid.NewString(), uuid.NewString()
	since := time.Now().Add(-time.Hour)
	const limit, tries = 3, 12

	var wg sync.WaitGroup
	var mu sync.Mutex
	recorded := 0
	for range tries {
		wg.Go(func() {
			ok, err := store.RecordDeveloperOpen(ctx, account, app, "staging", user, 2, since, limit)
			if err != nil {
				t.Error(err)
				return
			}
			if ok {
				mu.Lock()
				recorded++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if recorded != limit {
		t.Fatalf("recorded = %d of %d concurrent opens, want exactly %d", recorded, tries, limit)
	}
	n, err := store.DeveloperOpensSince(ctx, user, since)
	if err != nil || n != limit {
		t.Fatalf("opens since = %d, %v; want %d", n, err, limit)
	}
	// Another person's budget is separate.
	if ok, err := store.RecordDeveloperOpen(ctx, account, app, "staging", uuid.NewString(), 1, since, limit); err != nil || !ok {
		t.Fatalf("other person = %v, %v; want recorded", ok, err)
	}
}
