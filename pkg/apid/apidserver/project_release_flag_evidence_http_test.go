package apidserver_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectReleaseTimelineReviewsFlagPublicationsWithoutAWorkloadChange(t *testing.T) {
	ctx := t.Context()
	e := apidserver.Setup(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.CustomerFlags)
	store, acct := *e.Store(), *e.Acct()
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "timeline-flags"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.ProjectEnvironmentBySlug(ctx, acct.ID, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "api", Status: state.AppActive,
		Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "production", ImageDigest: "sha256:timeline-flags"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	activate := func() {
		t.Helper()
		if _, err := store.PublishProjectReleaseSet(ctx, acct.ID, project.ID, env.Slug, 1800,
			[]state.ProjectReleaseMember{{AppID: app.ID, DeploymentID: dep.ID}}); err != nil {
			t.Fatal(err)
		}
	}
	publish := func(expected, restore int64, basisPoints int) state.FeatureFlagVersion {
		t.Helper()
		v, err := store.UpdateFeatureFlags(ctx, state.FeatureFlagUpdate{
			Scope: state.FeatureFlagScope{AccountID: acct.ID, ProjectID: project.ID, EnvironmentID: env.ID},
			Actor: acct.ID, ExpectedVersion: expected, RestoreVersion: restore,
			Config: flags.Config{Flags: []flags.Flag{{
				Key: "checkout", Enabled: true, Default: false,
				Rules: []flags.Rule{{ID: "private-rule-identifier", Value: true, Rollout: &basisPoints}},
			}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	publish(0, 0, 1000)
	activate()
	full := publish(1, 0, 10000)
	restored := publish(2, 1, 1000)
	activate()
	publish(3, 0, 5000)

	path := "/v1/projects/" + project.Slug + "/environments/production/release-sets/activations"
	var history api.ProjectReleaseActivationPage
	if rec := guardDo(t, e, http.MethodGet, path, nil, &history); rec.Code != http.StatusOK || len(history.Items) != 2 {
		t.Fatalf("activation history = %d %s", rec.Code, rec.Body)
	}
	pair := path + "/" + history.Items[0].ID + "?against_activation=" + history.Items[1].ID
	read := func(query string) api.ProjectReleaseActivationDiff {
		t.Helper()
		var diff api.ProjectReleaseActivationDiff
		rec := guardDo(t, e, http.MethodGet, pair+query, nil, &diff)
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "private-rule-identifier") {
			t.Fatalf("review response = %d %s", rec.Code, rec.Body)
		}
		return diff
	}
	if plain := read(""); plain.FeatureFlags != nil || plain.ImpactTimeline != nil {
		t.Fatalf("plain activation diff includes opt-in fields: %+v", plain)
	}
	review := read("&impact=true")
	net := review.FeatureFlags
	if len(review.Workloads) != 0 || net == nil || net.Status != api.ReleaseDiffFeatureFlagsComplete || net.ChangeCount != 0 ||
		net.EnvironmentSettingsChanged || net.Baseline.Version == nil || *net.Baseline.Version != 1 ||
		net.Target.Version == nil || *net.Target.Version != 3 {
		t.Fatalf("net flag diff = %+v", review)
	}
	timeline := read("&impact_timeline=true").ImpactTimeline
	if timeline == nil || timeline.FlagPublications == nil || timeline.FlagPublications.Coverage != api.ProjectReleaseImpactComplete ||
		timeline.FlagPublications.NextBefore != 0 || len(timeline.FlagPublications.Items) != 2 {
		t.Fatalf("flag timeline = %+v", timeline)
	}
	check := func(item api.ProjectReleaseFlagPublication, version state.FeatureFlagVersion, before, after int) {
		t.Helper()
		if item.Version != version.Version || !item.PublishedAt.Equal(version.CreatedAt) || item.RestoredFrom != version.RestoredFrom ||
			item.Diff.Status != api.ReleaseDiffFeatureFlagsComplete || item.Diff.ChangeCount != 1 || len(item.Diff.Changes) != 1 ||
			item.Diff.Changes[0].Key != "checkout" || len(item.Diff.Changes[0].Rollouts) != 1 {
			t.Fatalf("publication = %+v", item)
		}
		rollout := item.Diff.Changes[0].Rollouts[0]
		if rollout.BaselineBasisPoints != before || rollout.TargetBasisPoints != after {
			t.Fatalf("rollout = %+v, want %d → %d", rollout, before, after)
		}
	}
	check(timeline.FlagPublications.Items[0], restored, 10000, 1000)
	check(timeline.FlagPublications.Items[1], full, 1000, 10000)
	older := read("&impact_timeline=true&flag_before=3").ImpactTimeline
	if older == nil || len(older.Items) != 0 || older.FlagPublications == nil || len(older.FlagPublications.Items) != 1 {
		t.Fatalf("flag-only continuation = %+v", older)
	}
	check(older.FlagPublications.Items[0], full, 1000, 10000)
	for _, invalid := range []string{"&flag_before=3", "&impact_timeline=true&flag_before=0", "&impact_timeline=true&flag_before=3&intervening_before=bogus"} {
		if rec := guardDo(t, e, http.MethodGet, pair+invalid, nil, nil); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid cursor %s = %d %s", invalid, rec.Code, rec.Body)
		}
	}
}
