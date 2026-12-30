package state_test

// adr: 20261223170000 — secret syncs and secret groups in a project's first
// production release.

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestMemProjectReleaseStartSyncs(t *testing.T) {
	projectReleaseStartSyncs(t, state.NewMemStore())
}

func projectReleaseStartSyncs(t *testing.T, store state.Store) {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	f := newReleaseStartFixture(t, store)
	syncs := store.(state.SecretSyncStore)
	create := func(source, scope string) state.SecretSync {
		t.Helper()
		sync, err := syncs.CreateSecretSync(ctx, state.SecretSync{AccountID: f.acct.ID, Provider: state.SecretSyncProviderDoppler, SourceRef: source,
			TargetKind: state.SecretSyncTargetApp, AppID: f.app.ID, Scope: scope, TokenSealed: []byte("sealed"), IntervalSeconds: 300}, 10)
		must(err)
		return sync
	}
	owners := func(scope string) (keys []string) {
		t.Helper()
		rows, err := syncs.SecretSyncKeyOwners(ctx, state.SecretSyncAppTarget(f.app.ID, scope))
		must(err)
		for _, row := range rows {
			keys = append(keys, row.Key+"/"+row.SyncID)
		}
		return keys
	}
	// A linked group reaches both production scopes and does not stop a start.
	groups := store.(state.SecretGroupStore)
	_, err := groups.CreateSecretGroup(ctx, state.SecretGroup{AccountID: f.acct.ID, Name: "shared"}, 10)
	must(err)
	_, _, err = store.(state.SecretGroupLinkStore).LinkSecretGroup(ctx, "shared", state.SecretGroupLink{AccountID: f.acct.ID,
		Target: state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetApp, AppID: f.app.ID, Scope: "default"}}, 10)
	must(err)
	withoutSync := f.plan(t)
	served, staging := create("doppler:shop/prd", "default"), create("doppler:shop/stg", "staging")
	must(syncs.ClaimSecretSyncKeys(ctx, served.ID, served.Target(), []string{"TOKEN"}))
	must(syncs.ClaimSecretSyncKeys(ctx, staging.ID, staging.Target(), []string{"TOKEN"}))

	plan := f.plan(t)
	app := plan.Apps[0]
	if want := []state.ProjectReleaseStartSync{{ID: served.ID, Source: "doppler:shop/prd"}}; !slices.Equal(app.Syncs, want) || len(app.Connections) != 0 {
		t.Fatalf("planned syncs = %+v, connections %v; want %+v", app.Syncs, app.Connections, want)
	}
	if plan.Hash == withoutSync.Hash {
		t.Fatal("a new sync left the plan's hash unchanged")
	}
	_, err = f.starts.CopyProjectReleaseStartValues(ctx, f.acct.ID, f.project.ID, plan, false)
	must(err)
	candidate := f.deploy(t, "production", true)
	publish := func() error {
		_, err := f.starts.PublishFirstProjectRelease(ctx, f.acct.ID, f.project.ID, plan.Hash, 3600, []state.ProjectReleaseMember{{AppID: f.app.ID, DeploymentID: candidate.ID}})
		return err
	}

	// A sync that writes production already would compete with the moved one.
	other := create("doppler:shop/other", "production")
	if err := publish(); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("publish beside a production sync = %v, want ErrConflict", err)
	}
	must(syncs.DeleteSecretSync(ctx, f.acct.ID, other.ID))
	// A run in progress could still write the old scope.
	now := time.Now().UTC()
	leased, err := syncs.ClaimSecretSync(ctx, f.acct.ID, served.ID, "runner", now, time.Hour)
	must(err)
	if err := publish(); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("publish during a run = %v, want ErrConflict", err)
	}
	if got := owners("production"); len(got) != 0 {
		t.Fatalf("production owners after a refused start = %v", got)
	}
	must(syncs.RecordSecretSyncRun(ctx, state.SecretSyncRun{SyncID: leased.ID, LeaseOwner: "runner", Status: state.SecretSyncActive, Succeeded: true, At: now, NextRunAt: now.Add(time.Hour)}))

	// A run that outlived its lease does not stop the start and records nothing.
	_, err = syncs.ClaimSecretSync(ctx, f.acct.ID, served.ID, "lost", now.Add(-time.Hour), time.Minute)
	must(err)
	if err := publish(); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if err := syncs.RecordSecretSyncRun(ctx, state.SecretSyncRun{SyncID: served.ID, LeaseOwner: "lost", Status: state.SecretSyncActive, At: now, NextRunAt: now.Add(time.Hour)}); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("record of a run that lost its lease = %v, want ErrNotFound", err)
	}
	for id, want := range map[string]string{served.ID: "production", staging.ID: "staging"} {
		got, err := syncs.GetSecretSync(ctx, f.acct.ID, id)
		must(err)
		if got.Scope != want {
			t.Errorf("sync %s writes %s after the start, want %s", got.SourceRef, got.Scope, want)
		}
	}
	if got := owners("production"); !slices.Equal(got, []string{"TOKEN/" + served.ID}) || len(owners("default")) != 0 || len(owners("staging")) != 1 {
		t.Fatalf("key owners after the start: production %v, default %v, staging %v", got, owners("default"), owners("staging"))
	}
}
