package apidserver_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectReleaseTimelineShowsRestoredEnvironmentConfig(t *testing.T) {
	ctx := t.Context()
	e := apidserver.Setup(t, api.PlanPro)
	store, acct := *e.Store(), *e.Acct()
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "timeline-config"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "checkout", Status: state.AppActive,
		Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "production", ImageDigest: "sha256:timeline-config"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	activate := func() {
		t.Helper()
		if _, err := store.PublishProjectReleaseSet(ctx, acct.ID, project.ID, "production", 1800,
			[]state.ProjectReleaseMember{{AppID: app.ID, DeploymentID: dep.ID}}); err != nil {
			t.Fatal(err)
		}
	}
	var publications []state.ProjectEnvironmentConfig
	publish := func(raw string) {
		t.Helper()
		values, hash, err := api.NormalizeProjectEnvironmentConfig([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		config, err := store.CreateProjectEnvironmentConfigVersion(ctx, state.ProjectEnvironmentConfig{
			AccountID: acct.ID, ProjectID: project.ID, EnvironmentSlug: "production", Values: values, ConfigHash: hash,
		})
		if err != nil {
			t.Fatal(err)
		}
		publications = append(publications, config)
	}

	original := `{"CHECKOUT_TIMEOUT_MS":"110005","LOG_LEVEL":"fixture-old","document_note":"fixture-original"}`
	publish(original)
	activate()
	publish(`{"CHECKOUT_TIMEOUT_MS":"520009","CHECKOUT_ENABLED":true,"document_note":"fixture-updated"}`)
	publish(original)
	activate()
	publish(`{"CHECKOUT_TIMEOUT_MS":"990003"}`)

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
		if rec.Code != http.StatusOK {
			t.Fatalf("review response = %d %s", rec.Code, rec.Body)
		}
		vars := []string{`"110005"`, `"520009"`, `"990003"`, "fixture-", "document_note"}
		for _, config := range publications {
			vars = append(vars, config.ConfigHash)
		}
		for _, value := range vars {
			if strings.Contains(rec.Body.String(), value) {
				t.Fatal("review response exposed config values, hashes, or document keys")
			}
		}
		return diff
	}

	if plain := read(""); plain.EnvironmentConfig != nil || plain.ImpactTimeline != nil {
		t.Fatalf("plain activation diff includes opt-in fields: %+v", plain)
	}
	checkNet := func(review api.ProjectReleaseActivationDiff) {
		t.Helper()
		net := review.EnvironmentConfig
		if len(review.Workloads) != 0 || net == nil || net.Coverage != api.ProjectReleaseImpactComplete || len(net.Changes) != 0 ||
			net.Baseline == nil || net.Baseline.Version != 1 || net.Target == nil || net.Target.Version != 3 {
			t.Fatalf("net config diff = %+v, workloads = %+v", net, review.Workloads)
		}
	}
	checkNet(read("&impact=true"))
	review := read("&impact_timeline=true")
	checkNet(review)
	timeline := review.ImpactTimeline
	if timeline == nil || timeline.ConfigPublications == nil ||
		timeline.ConfigPublications.Coverage != api.ProjectReleaseImpactComplete ||
		len(timeline.ConfigPublications.Items) != 2 {
		t.Fatalf("config timeline = %+v", timeline)
	}
	checkItem := func(item api.ProjectReleaseConfigPublication, version int64, want string) {
		t.Helper()
		if item.Version != version || !item.PublishedAt.Equal(publications[version-1].CreatedAt) ||
			item.Coverage != api.ProjectReleaseImpactComplete {
			t.Fatalf("config publication = %+v", item)
		}
		got, err := json.Marshal(item.Changes)
		if err != nil || string(got) != want {
			t.Fatalf("changes = %s, want %s (err %v)", got, want, err)
		}
	}
	edited := `[{"key":"CHECKOUT_ENABLED","kind":"added"},{"key":"CHECKOUT_TIMEOUT_MS","kind":"changed"},{"key":"LOG_LEVEL","kind":"removed"}]`
	checkItem(timeline.ConfigPublications.Items[0], 3, `[{"key":"CHECKOUT_ENABLED","kind":"removed"},{"key":"CHECKOUT_TIMEOUT_MS","kind":"changed"},{"key":"LOG_LEVEL","kind":"added"}]`)
	checkItem(timeline.ConfigPublications.Items[1], 2, edited)
	older := read("&impact_timeline=true&config_before=3")
	if older.EnvironmentConfig != nil || older.ImpactTimeline == nil || len(older.ImpactTimeline.Items) != 0 ||
		older.ImpactTimeline.FlagPublications != nil || older.ImpactTimeline.GatewayEdits != nil ||
		older.ImpactTimeline.ConfigPublications == nil || len(older.ImpactTimeline.ConfigPublications.Items) != 1 {
		t.Fatalf("config-only continuation = %+v, timeline = %+v", older, older.ImpactTimeline)
	}
	checkItem(older.ImpactTimeline.ConfigPublications.Items[0], 2, edited)
	for _, invalid := range []string{"&config_before=3", "&impact_timeline=true&config_before=0",
		"&impact_timeline=true&config_before=3&flag_before=3", "&impact_timeline=true&config_before=3&intervening_before=bogus"} {
		if rec := guardDo(t, e, http.MethodGet, pair+invalid, nil, nil); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid cursor %s = %d %s", invalid, rec.Code, rec.Body)
		}
	}
}
