package state_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgCacheSavedChecksEnforceLimitAndKeepLatestRun(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(ctx, "cache-saved-check@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	appRecord, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "cache-saved-check"})
	if err != nil {
		t.Fatal(err)
	}
	app := appRecord.ID
	input := api.CacheSavedCheckRequest{
		RuleID: "11111111-1111-4111-8111-111111111111",
		Inspection: api.CacheInspectRequest{
			Host: "shop.example.test", Path: "/api/pricing?filter=" + strings.Repeat("x", 3800),
		},
	}
	original, err := store.SaveCacheSavedCheckWithVersion(ctx, app, input, "pricing-42", nil)
	if err != nil || original.Inspection.Path != input.Inspection.Path || original.ExpectedContentVersion != "pricing-42" {
		t.Fatalf("save exact URL: %+v %v", original, err)
	}
	const concurrent = 12
	results := make(chan error, concurrent)
	for i := range concurrent {
		go func() {
			target := input
			target.Inspection.Path = fmt.Sprintf("/api/pricing?variant=%d", i)
			_, err := store.CreateCacheSavedCheck(ctx, app, target)
			results <- err
		}()
	}
	var saved int
	for range concurrent {
		switch err := <-results; {
		case err == nil:
			saved++
		case errors.Is(err, state.ErrCacheSavedCheckLimit):
		default:
			t.Fatalf("concurrent save: %v", err)
		}
	}
	if saved != api.CacheSavedChecksMaxPerApp-1 {
		t.Fatalf("saved %d checks after the first", saved)
	}
	configured, err := store.SetCacheSavedCheckVersion(ctx, app, original.ID, "pricing-42")
	if err != nil || configured.ExpectedContentVersion != "pricing-42" || configured.LastRun != nil {
		t.Fatalf("configure version: %+v %v", configured, err)
	}
	duplicate, err := store.CreateCacheSavedCheck(ctx, app, input)
	if err != nil || duplicate.ID != original.ID || duplicate.ExpectedContentVersion != "pricing-42" {
		t.Fatalf("duplicate save at the limit: %+v %v", duplicate, err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	newer := api.CacheSavedCheckRun{CheckedAt: now, ExpectedContentVersion: "pricing-42", Result: &api.CacheInspectResult{State: "missing", Tier: "local"}}
	if _, err := store.RecordCacheSavedCheckRun(ctx, app, original.ID, newer); err != nil {
		t.Fatal(err)
	}
	cleared, err := store.SetCacheSavedCheckVersion(ctx, app, original.ID, "")
	if err != nil || cleared.ExpectedContentVersion != "" || cleared.LastRun == nil ||
		cleared.LastRun.ExpectedContentVersion != "pricing-42" {
		t.Fatalf("clear version without rewriting the run: %+v %v", cleared, err)
	}
	older := api.CacheSavedCheckRun{CheckedAt: now.Add(-time.Second), NeedsUpdate: true}
	latest, err := store.RecordCacheSavedCheckRun(ctx, app, original.ID, older)
	if err != nil || latest.LastRun == nil || !latest.LastRun.CheckedAt.Equal(now) || latest.LastRun.NeedsUpdate || latest.LastRun.ExpectedContentVersion != "pricing-42" {
		t.Fatalf("older run overwrote newer result: %+v %v", latest.LastRun, err)
	}
	proposed, err := store.SaveCacheSavedCheckWithVersion(ctx, app, input, "pricing-43", nil)
	if err != nil || proposed.ExpectedContentVersion != "" || proposed.ID != original.ID {
		t.Fatalf("changed an existing check without confirmation: %+v %v", proposed, err)
	}
	confirm := state.CacheSavedCheckVersionConfirmation{CheckID: original.ID, ExpectedContentVersion: ""}
	if _, err := store.SetCacheSavedCheckVersion(ctx, app, original.ID, "pricing-41"); err != nil {
		t.Fatal(err)
	}
	stale, err := store.SaveCacheSavedCheckWithVersion(ctx, app, input, "pricing-43", &confirm)
	if err != nil || stale.ExpectedContentVersion != "pricing-41" {
		t.Fatalf("overwrote a concurrent edit: %+v %v", stale, err)
	}
	confirm.ExpectedContentVersion = "pricing-41"
	updated, err := store.SaveCacheSavedCheckWithVersion(ctx, app, input, "pricing-43", &confirm)
	if err != nil || updated.ID != original.ID || updated.ExpectedContentVersion != "pricing-43" ||
		updated.LastRun == nil || updated.LastRun.ExpectedContentVersion != "pricing-42" {
		t.Fatalf("confirmation lost the existing observation: %+v %v", updated, err)
	}
	if err := store.DeleteCacheSavedCheck(ctx, app, original.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordCacheSavedCheckRun(ctx, app, original.ID, newer); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("run recreated a deleted saved check: %v", err)
	}
	if _, err := store.SaveCacheSavedCheckWithVersion(ctx, app, input, "pricing-43", &confirm); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("confirmation recreated a deleted saved check: %v", err)
	}

}
