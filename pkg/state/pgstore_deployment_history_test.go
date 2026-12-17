//go:build !no_pg

package state_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgDeploymentHistoryTies(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	exerciseDeploymentHistoryTies(t, s, func(id string, at time.Time) {
		if _, err := pool.Exec(ctx, "update deployments set created_at=$1 where id=$2", at, id); err != nil {
			t.Fatal(err)
		}
	})
}

func TestPgDeploymentHistorySnapshot(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	acct, app := snapshotOwner(t, s)
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	const insert = `insert into deployments(app_id,image_digest,status,created_at,revision)
		values ($1,'sha256:test','building',$2,$3) returning id::text`
	create := func(stamp time.Time, revision int) string {
		var id string
		if err := pool.QueryRow(ctx, insert, app, stamp, revision).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	first, last := create(at, 1), create(at.Add(-time.Hour), 2)
	// A pre-migration row must remain eligible alongside new rows.
	if _, err := pool.Exec(ctx, "update deployments set history_insert_xid=null where id=$1", first); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var pending string
	if err := tx.QueryRow(ctx, insert, app, at.Add(-time.Minute), 3).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	// Force a higher committed xid before capture. A high-water mark alone
	// would leak this in-flight row into the resumed history.
	if _, err := pool.Exec(ctx, "select pg_current_xact_id()"); err != nil {
		t.Fatal(err)
	}
	exerciseHistorySnapshot(t, s, acct, app, first, last, func() {
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		create(at.Add(-2*time.Hour), 4)
		create(at.Add(time.Hour), 5)
	})
}

func TestPgDeploymentCommitHistory(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	exerciseDeploymentCommitHistory(t, s, func(id string, at time.Time) {
		if _, err := pool.Exec(ctx, "update deployments set created_at=$1 where id=$2", at, id); err != nil {
			t.Fatal(err)
		}
	})
}

func TestPgDeploymentHistoryFilters(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	exerciseDeploymentHistoryFilters(t, s, func(id string, status state.DeploymentStatus) {
		if _, err := pool.Exec(ctx, "update deployments set status=$1 where id=$2", string(status), id); err != nil {
			t.Fatal(err)
		}
	})
}
