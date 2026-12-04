//go:build !no_pg

package state_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestReleaseDiffPredecessorPG(t *testing.T) {
	store, ctx := pgStore(t)
	accountID := createAccount(t, store, ctx, "release-diff-history@example.com")
	appID := createApp(t, store, ctx, accountID, "release-diff-history")
	start := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	deploy := func(scope string, offset time.Duration, live bool) state.Deployment {
		t.Helper()
		d, err := store.CreateDeployment(ctx, state.Deployment{
			AppID: appID, Scope: scope, Kind: state.DeploymentKindImage, ImageDigest: "sha256:image", CreatedAt: start.Add(offset),
		})
		if err != nil {
			t.Fatal(err)
		}
		if live {
			if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
				t.Fatal(err)
			}
		}
		return d
	}
	stable := deploy(api.DefaultEnvScope, 0, true)
	staging := deploy("staging", time.Second, true)
	failed := deploy(api.DefaultEnvScope, 2*time.Second, false)
	if err := store.UpdateDeploymentStatus(ctx, failed.ID, state.DeployFailed, "build failed"); err != nil {
		t.Fatal(err)
	}
	newer := deploy(api.DefaultEnvScope, 3*time.Second, true)
	for _, tc := range []struct {
		scope string
		want  string
	}{
		{scope: "", want: stable.ID},
		{scope: "staging", want: staging.ID},
	} {
		got, err := store.ReleaseDiffPredecessorID(ctx, appID, tc.scope, newer.CreatedAt)
		if err != nil || got != tc.want {
			t.Fatalf("predecessor for scope %q = %q, %v, want %q", tc.scope, got, err, tc.want)
		}
	}
	if _, err := store.ReleaseDiffPredecessorID(ctx, appID, api.DefaultEnvScope, stable.CreatedAt); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("first release predecessor = %v, want ErrNotFound", err)
	}
}

func TestNamedReleaseDiffPredecessorPG(t *testing.T) {
	store, ctx := pgStore(t)
	accountID := createAccount(t, store, ctx, "named-diff-history@example.com")
	project, err := store.CreateProject(ctx, state.Project{AccountID: accountID, Slug: "diff-history"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{
		AccountID: accountID, ProjectID: project.ID, Slug: "diff-history-api", Status: state.AppActive,
		Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600},
	})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	deploy := func(offset time.Duration, dark bool) state.Deployment {
		t.Helper()
		d, err := store.CreateDeployment(ctx, state.Deployment{
			AppID: app.ID, Scope: "production", Kind: state.DeploymentKindImage, ImageDigest: "sha256:image",
			TrafficPercentExplicit: dark, CreatedAt: start.Add(offset),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		return d
	}
	stable := deploy(0, false)
	graph := deploy(time.Second, true)
	deploy(2*time.Second, true)
	if _, err := store.PublishProjectReleaseSet(ctx, accountID, project.ID, "production", 1800,
		[]state.ProjectReleaseMember{{AppID: app.ID, DeploymentID: graph.ID}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		before time.Time
		want   string
	}{
		{before: start.Add(3 * time.Second), want: stable.ID},
		{before: time.Now().Add(time.Minute), want: graph.ID},
	} {
		got, err := store.ReleaseDiffPredecessorID(ctx, app.ID, "production", tc.before)
		if err != nil || got != tc.want {
			t.Fatalf("predecessor before %s = %q, %v, want %q", tc.before, got, err, tc.want)
		}
	}
}

func TestDeploymentFirstTrafficPG(t *testing.T) {
	store, ctx := pgStore(t)
	accountID := createAccount(t, store, ctx, "first-traffic@example.com")
	appID := createApp(t, store, ctx, accountID, "first-traffic")
	deploy := func(stage bool) state.Deployment {
		t.Helper()
		d, err := store.CreateDeployment(ctx, state.Deployment{
			AppID: appID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:image", TrafficPercentExplicit: stage,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		return d
	}
	update := func(d state.Deployment, percent int) {
		t.Helper()
		if _, err := store.UpdateDeploymentTraffic(ctx, d.ID, percent); err != nil {
			t.Fatal(err)
		}
	}
	stable, staged, newer := deploy(false), deploy(true), deploy(true)
	if _, err := store.DeploymentFirstTraffic(ctx, staged.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("zero-traffic deployment receipt = %v", err)
	}
	update(newer, 100)
	newerBaseline, err := store.DeploymentFirstTraffic(ctx, newer.ID)
	if err != nil || len(newerBaseline.ServingBefore) != 1 || newerBaseline.ServingBefore[0].DeploymentID != stable.ID || newerBaseline.ServingBefore[0].TrafficPercent != 100 {
		t.Fatalf("full promotion baseline = %+v, %v", newerBaseline, err)
	}
	update(staged, 10)
	baseline, err := store.DeploymentFirstTraffic(ctx, staged.ID)
	if err != nil || baseline.RecordedAt == "" || len(baseline.ServingBefore) != 1 || baseline.ServingBefore[0].DeploymentID != newer.ID || baseline.ServingBefore[0].TrafficPercent != 100 {
		t.Fatalf("staged release first traffic baseline = %+v, %v", baseline, err)
	}
	split := deploy(true)
	update(split, 100)
	splitBaseline, err := store.DeploymentFirstTraffic(ctx, split.ID)
	if err != nil || len(splitBaseline.ServingBefore) != 2 {
		t.Fatalf("split traffic baseline = %+v, %v", splitBaseline, err)
	}
	got := splitBaseline.ServingBefore
	if got[0].DeploymentID != newer.ID || got[0].TrafficPercent != 90 || got[1].DeploymentID != staged.ID || got[1].TrafficPercent != 10 {
		t.Fatalf("split traffic before cutover = %+v", got)
	}
	update(staged, 100)
	if saved, err := store.DeploymentFirstTraffic(ctx, staged.ID); err != nil || !reflect.DeepEqual(saved, baseline) {
		t.Fatalf("second activation changed receipt: %+v, %v", saved, err)
	}
}
