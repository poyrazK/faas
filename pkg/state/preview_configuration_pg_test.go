//go:build !no_pg

package state_test

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPRPreviewConfigurationRetryDeduplicatesCurrentHead(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(ctx, "preview-retry-"+uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "retry-api", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "pr-42-retry-api", Type: state.AppTypeApp,
		RAMMB: 256, MaxConcurrency: 1, Status: state.AppActive, PreviewOfSlug: parent.Slug, PreviewPrNumber: 42,
		PreviewPrState: state.PreviewPrStateOpen, RootDir: "services/api"})
	if err != nil {
		t.Fatal(err)
	}
	head := strings.Repeat("a", 40)
	set := state.PRPreviewSet{InstallationID: 77, RepoFullName: "octo/api", PRNumber: 42, CommitSHA: head, RootAppID: app.ID, MemberAppIDs: []string{app.ID}}
	if err := store.PutPRPreviewSet(ctx, set); err != nil {
		t.Fatal(err)
	}
	original := uuid.NewString()
	event := []byte(`{"action":"synchronize","number":42}`)
	if _, err := pool.Exec(ctx, `insert into github_webhook_deliveries
		(delivery_id,event_type,payload,installation_id,repo_full_name,commit_sha,status)
		values ($1,'pull_request',$2,$3,$4,$5,'succeeded')`, original, event, set.InstallationID, set.RepoFullName, head); err != nil {
		t.Fatal(err)
	}
	report := state.PRPreviewConfiguration{ParentAppID: parent.ID, DeliveryID: original,
		Report: api.PreviewConfigurationReport{CommitSHA: head, Scope: api.PreviewEnvScope, Status: api.SourceConfigurationBlocked,
			Checks: []api.SourceConfigurationCheck{{Kind: "sealed_secret", Key: "API_TOKEN", Status: "missing"}}}}
	if err := store.RecordPRPreviewConfiguration(ctx, account.ID, set, report, "API_TOKEN missing."); err != nil {
		t.Fatal(err)
	}
	var workers sync.WaitGroup
	requests := make(chan error, 6)
	for range cap(requests) {
		workers.Go(func() { requests <- store.RequestPRPreviewConfigurationRetry(ctx, account.ID, parent.ID, set) })
	}
	workers.Wait()
	close(requests)
	for err := range requests {
		if err != nil {
			t.Fatal(err)
		}
	}
	if env, err := store.PRPreviewEnvironmentByRoot(ctx, app.ID); err != nil || env.Set.SetupError != "" ||
		env.Set.Configuration.Report.CommitSHA != head || env.RootSourceDir != "services/api" {
		t.Fatalf("retry did not return the same head to waiting: %+v, %v", env.Set, err)
	}
	var count int
	var payload []byte
	if err := pool.QueryRow(ctx, `select count(*) from github_webhook_deliveries where event_type=$1`, api.PreviewConfigurationRetryEvent).Scan(&count); err != nil || count != 1 {
		t.Fatalf("retry deliveries = %d, %v", count, err)
	}
	var retry state.PRPreviewConfigurationRetry
	if err := pool.QueryRow(ctx, `update github_webhook_deliveries set status='processing', attempts=1 where event_type=$1 returning payload`,
		api.PreviewConfigurationRetryEvent).Scan(&payload); err != nil || json.Unmarshal(payload, &retry) != nil ||
		retry.AccountID != account.ID || retry.RootAppID != app.ID || retry.ParentAppID != parent.ID || retry.CommitSHA != head || len(retry.Event) == 0 {
		t.Fatalf("retry payload = %+v, %v", retry, err)
	}
	if err := store.RequestPRPreviewConfigurationRetry(ctx, account.ID, parent.ID, set); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := pool.QueryRow(ctx, `select status from github_webhook_deliveries where event_type=$1`, api.PreviewConfigurationRetryEvent).Scan(&status); err != nil || status != "processing" {
		t.Fatalf("duplicate reopened the active lease: %s, %v", status, err)
	}
	next := set
	next.CommitSHA = strings.Repeat("b", 40)
	if err := store.PutPRPreviewSet(ctx, next); err != nil {
		t.Fatal(err)
	}
	if err := store.RequestPRPreviewConfigurationRetry(ctx, account.ID, parent.ID, set); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("stale retry = %v", err)
	}
	if err := store.RecordPRPreviewConfiguration(ctx, account.ID, set, report, "old failure"); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("stale configuration update = %v", err)
	}
}
