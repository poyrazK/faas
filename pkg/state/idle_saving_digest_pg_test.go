//go:build !no_pg

// adr: 20261107122928 — amendment 10

package state_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

// The week is recorded once, a sent email's token turns the email off and
// finds the subject again, a failed send is forgotten, and old weeks and
// their tokens are pruned. Postgres and the in-memory store agree.
func TestIdleSavingDigestStore(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	for name, store := range map[string]state.IdleSavingDigestStore{"pg": state.NewPgStore(pool), "mem": state.NewMemStore()} {
		t.Run(name, func(t *testing.T) {
			subject, quiet := uuid.NewString(), uuid.NewString()
			// A Wednesday: the store keys it by its Monday.
			week := time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC)
			token := "tok-" + uuid.NewString()
			sent := state.IdleSavingDigest{AppCount: 2, UnsubscribeTokenSHA256: state.IdleSavingDigestTokenHash(token)}
			if err := store.RecordIdleSavingDigest(ctx, subject, week, sent); err != nil {
				t.Fatal(err)
			}
			if err := store.RecordIdleSavingDigest(ctx, quiet, week, state.IdleSavingDigest{}); err != nil {
				t.Fatal(err)
			}
			if err := store.RecordIdleSavingDigest(ctx, subject, week, state.IdleSavingDigest{AppCount: 1}); !errors.Is(err, state.ErrInvalidArgument) {
				t.Fatalf("listed apps without a token = %v, want ErrInvalidArgument", err)
			}
			monday := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
			if done, err := store.IdleSavingDigestRecorded(ctx, subject, monday); err != nil || !done {
				t.Fatalf("recorded = %v, %v", done, err)
			}
			if got, err := store.IdleSavingDigestSubjectByToken(ctx, token); err != nil || got != subject {
				t.Fatalf("subject by token = %q, %v", got, err)
			}
			if got, err := store.OptOutIdleSavingDigestByToken(ctx, token); err != nil || got != subject {
				t.Fatalf("opt out = %q, %v", got, err)
			}
			if off, _ := store.IdleSavingDigestOptedOut(ctx, subject); !off {
				t.Fatal("not opted out")
			}
			if _, err := store.OptOutIdleSavingDigestByToken(ctx, "never-sent"); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("unknown token = %v, want ErrNotFound", err)
			}
			if err := store.SetIdleSavingDigestOptOut(ctx, subject, false); err != nil {
				t.Fatal(err)
			}
			if off, _ := store.IdleSavingDigestOptedOut(ctx, subject); off {
				t.Fatal("still opted out after opting in")
			}
			if err := store.ForgetIdleSavingDigest(ctx, quiet, week); err != nil {
				t.Fatal(err)
			}
			if done, _ := store.IdleSavingDigestRecorded(ctx, quiet, week); done {
				t.Fatal("forgotten week still recorded")
			}
			if _, err := store.PruneIdleSavingDigests(ctx, week.AddDate(0, 0, 7)); err != nil {
				t.Fatal(err)
			}
			if _, err := store.IdleSavingDigestSubjectByToken(ctx, token); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("pruned token = %v, want ErrNotFound", err)
			}
		})
	}
}
