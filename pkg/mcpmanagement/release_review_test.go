package mcpmanagement

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	reviewTestActivation = "00000000-0000-4000-8000-000000000099"
	reviewTestCutoff     = "2026-12-02T11:06:00.123456Z"
	reviewTestLink       = "https://gregale.dev/dashboard/projects/shop?tab=releases&env=staging&projectReviewActivation=" + reviewTestActivation +
		"&projectReviewThrough=" + reviewTestCutoff + "&projectReviewKind=sealed&projectReviewWorkspace=org%3Aacme"
)

type releaseReviewTestTransport struct{ http.Handler }

func (tr releaseReviewTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	response := httptest.NewRecorder()
	tr.ServeHTTP(response, r)
	return response.Result(), nil
}

func TestReleaseReviewPinnedLink(t *testing.T) {
	through, err := time.Parse(time.RFC3339Nano, reviewTestCutoff)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, org, environment, prefix, link string
	}{
		{"company", "acme", "staging", "/v1/orgs/acme", reviewTestLink},
		{"personal", "", "production", "/v1", strings.ReplaceAll(strings.ReplaceAll(reviewTestLink, "org%3Aacme", "personal"), "&env=staging", "")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var advanced, changedScope, changeScopeAfterRead, wrongCutoff atomic.Bool
			var reads atomic.Int64
			projectPath := tc.prefix + "/projects/shop"
			environmentPath := projectPath + "/environments/" + tc.environment
			diffPath := environmentPath + "/release-sets/activations/" + reviewTestActivation
			backend := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected write %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				var out any
				switch r.URL.Path {
				case "/v1/account":
					out = api.AccountResponse{ID: "account-one"}
				case projectPath:
					out = api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: "project-one", Slug: "shop"},
						Workloads: []api.ProjectWorkloadResponse{{Slug: "alpha"}}}
				case "/v1/apps/alpha":
					out = api.AppResponse{ID: "app-one", Slug: "alpha"}
				case environmentPath:
					id := "environment-one"
					if changedScope.Load() {
						id = "environment-recreated"
					}
					out = api.ProjectEnvironmentResponse{ID: id, ProjectID: "project-one", Slug: tc.environment}
				case diffPath:
					reads.Add(1)
					if changeScopeAfterRead.Load() {
						changedScope.Store(true)
					}
					q := r.URL.Query()
					if q.Get("since_activation") != "true" || q.Get("change_timeline") != "true" || q.Get("change_through") != reviewTestCutoff || q.Get("change_kind") != "sealed" {
						t.Errorf("unexpected review selectors: %v", q)
					}
					rotations := int64(2)
					responseThrough := through
					if advanced.Load() && q.Get("change_through") == "" || wrongCutoff.Load() {
						rotations, responseThrough = 3, through.Add(time.Minute)
					}
					eventID, next := "rotation-two", "older-cursor"
					if q.Get("change_before") == "older-cursor" {
						eventID, next = "rotation-one", ""
					}
					eventTime := through.Add(-time.Second)
					out = api.ProjectReleaseActivationDiff{Project: "shop", Environment: tc.environment,
						Activation: api.ProjectReleaseActivation{ID: reviewTestActivation, RecordedAt: through.Add(-time.Minute)},
						ChangeTimeline: &api.ProjectReleaseChangeTimeline{Through: &responseThrough, NextBefore: next,
							Sources: []api.ProjectReleaseChangeSource{{Kind: api.ProjectReleaseChangeSealed, Coverage: api.ProjectReleaseImpactPartial, AvailableFrom: &eventTime}},
							Items: []api.ProjectReleaseChangeEvent{{ID: eventID, Kind: api.ProjectReleaseChangeSealed, RecordedAt: eventTime,
								Sealed: &api.ProjectReleaseSealedVariableChange{ID: eventID, Key: "DATABASE_PASSWORD", Operation: "rotated", RecordedAt: eventTime}}}},
						SealedVariables: &api.ProjectReleaseSealedVariableSummary{Coverage: api.ProjectReleaseImpactPartial, KeyCount: 1,
							Items: []api.ProjectReleaseSealedVariableActivity{{Key: "DATABASE_PASSWORD", Rotations: rotations, LatestRecordedAt: eventTime}}}}
				default:
					t.Errorf("unexpected endpoint %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if err := json.NewEncoder(w).Encode(out); err != nil {
					t.Error(err)
				}
			})
			client := api.NewClient("https://api.example", testToken)
			client.HTTPClient().Transport = releaseReviewTestTransport{backend}
			opts := Options{APIBase: client.BaseURL(), Org: tc.org, Toolsets: []string{ToolsetRelease}, AllowedApps: map[string]string{"alpha": "app-one"},
				Environments: &EnvironmentConsent{Named: map[string]EnvironmentGrant{
					"shop/" + tc.environment: {Project: "shop", ProjectID: "project-one", Environment: tc.environment, EnvironmentID: "environment-one", Apps: map[string]string{"alpha": "app-one"}},
				}}}
			cs, ctx := connectSelectedTestClient(t, client, opts, "2026-07-28")
			args := releaseReviewArgs{ReviewURL: tc.link}
			first := callTool(t, ctx, cs, "gregale_get_release_review", args, false)
			advanced.Store(true)
			fresh, freshCtx := connectSelectedTestClient(t, client, opts, "2026-07-28")
			second := callTool(t, freshCtx, fresh, "gregale_get_release_review", args, false)
			for _, key := range []string{"activation_id", "through", "sources", "events", "sealed_variables"} {
				if len(first[key]) == 0 || string(first[key]) != string(second[key]) {
					t.Fatalf("pinned %s changed: %s != %s", key, first[key], second[key])
				}
			}
			if string(second["through"]) != `"`+reviewTestCutoff+`"` || !strings.Contains(string(second["sealed_variables"]), `"rotations":2`) ||
				!strings.Contains(string(second["sources"]), `"coverage":"partial"`) || !strings.HasPrefix(string(second["review_url"]), `"https://gregale.dev/dashboard/projects/shop?`) {
				t.Fatalf("unexpected pinned result: %v", second)
			}
			var next releaseReviewArgs
			if err := json.Unmarshal(second["next_arguments"], &next); err != nil {
				t.Fatal(err)
			}
			older := callTool(t, freshCtx, fresh, "gregale_get_release_review", next, false)
			if !strings.Contains(string(older["events"]), `"id":"rotation-one"`) || len(older["next_arguments"]) != 0 {
				t.Fatalf("unexpected continuation: %v", older)
			}
			badLink := releaseReviewArgs{ReviewURL: tc.link + "&projectReviewWorkspace=personal"}
			callTool(t, ctx, cs, "gregale_get_release_review", badLink, true)
			otherWorkspace := strings.Replace(tc.link, "projectReviewWorkspace=org%3Aacme", "projectReviewWorkspace=personal", 1)
			if tc.org == "" {
				otherWorkspace = strings.Replace(tc.link, "projectReviewWorkspace=personal", "projectReviewWorkspace=org%3Aacme", 1)
			}
			callTool(t, ctx, cs, "gregale_get_release_review", releaseReviewArgs{ReviewURL: otherWorkspace}, true)
			if reads.Load() != 3 {
				t.Fatal("invalid or out-of-workspace input reached the diff endpoint")
			}
			wrongCutoff.Store(true)
			callTool(t, ctx, cs, "gregale_get_release_review", args, true)
			wrongCutoff.Store(false)
			changedScope.Store(true)
			callTool(t, ctx, cs, "gregale_get_release_review", args, true)
			if reads.Load() != 4 {
				t.Fatal("recreated environment reached the diff endpoint")
			}
			changedScope.Store(false)
			changeScopeAfterRead.Store(true)
			callTool(t, ctx, cs, "gregale_get_release_review", args, true)
			if reads.Load() != 5 {
				t.Fatal("the post-read identity check was not exercised")
			}
		})
	}
}

func TestReleaseReviewURLValidation(t *testing.T) {
	for _, link := range []string{
		strings.Replace(reviewTestLink, "tab=releases", "tab=overview", 1),
		strings.Replace(reviewTestLink, reviewTestCutoff, "2026-02-30T11:06:00Z", 1),
		strings.Replace(reviewTestLink, "projectReviewKind=sealed", "projectReviewKind=activation", 1),
		reviewTestLink + "&env=production",
		strings.Replace(reviewTestLink, "https://gregale.dev", "https://user@gregale.dev", 1),
	} {
		if _, _, err := parseReleaseReviewURL(link); err == nil {
			t.Errorf("accepted invalid review link %q", link)
		}
	}
	_, path, err := parseReleaseReviewURL(strings.Replace(reviewTestLink, "https://gregale.dev", "https://console.example", 1) + "&unused=discard")
	if err != nil || !strings.HasPrefix(path, "/dashboard/projects/shop?") || strings.Contains(path, "console.example") || strings.Contains(path, "unused") {
		t.Fatalf("unexpected review path %q: %v", path, err)
	}
	if _, _, err := parseReleaseReviewURL(path); err != nil {
		t.Fatalf("continuation review path was rejected: %v", err)
	}
}

func TestReleaseReviewProjectsFlagSettingsAndRestoreSource(t *testing.T) {
	args := releaseReviewArgs{ReviewURL: strings.Replace(reviewTestLink, "projectReviewKind=sealed", "projectReviewKind=flag", 1)}
	selection, path, err := parseReleaseReviewURL(args.ReviewURL)
	if err != nil {
		t.Fatal(err)
	}
	edit := func(version, restoredFrom int64, id string, at time.Time) api.ProjectReleaseChangeEvent {
		return api.ProjectReleaseChangeEvent{ID: id, Kind: api.ProjectReleaseChangeFlag, RecordedAt: at,
			Flag: &api.ProjectReleaseFlagPublication{Version: version, RestoredFrom: restoredFrom, PublishedAt: at, Diff: api.ReleaseDiffFeatureFlags{
				Status: api.ReleaseDiffFeatureFlagsComplete, EnvironmentSettingsChanged: true,
			}},
		}
	}
	diff := api.ProjectReleaseActivationDiff{Project: selection.Project, Environment: selection.Environment,
		Activation:   api.ProjectReleaseActivation{ID: selection.Activation, RecordedAt: selection.Through.Add(-time.Minute)},
		FeatureFlags: &api.ReleaseDiffFeatureFlags{Status: api.ReleaseDiffFeatureFlagsComplete},
		ChangeTimeline: &api.ProjectReleaseChangeTimeline{Through: &selection.Through,
			Items: []api.ProjectReleaseChangeEvent{edit(3, 1, "3", selection.Through), edit(2, 0, "2", selection.Through.Add(-time.Second))},
		},
	}
	page, err := (&management{}).releaseReviewPage(selection, path, args, diff)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(wire), `"settings_changed":true`) != 2 || page.FeatureFlags == nil ||
		page.FeatureFlags.ChangeCount != 0 || page.FeatureFlags.SettingsChanged {
		t.Fatalf("expected both settings-only publications and an unchanged net comparison: %s", wire)
	}
	if strings.Count(string(wire), `"restored_from"`) != 1 || page.Events[0].RestoredFrom != 1 || page.Events[1].RestoredFrom != 0 {
		t.Fatalf("expected the source version only on the restored publication: %s", wire)
	}
	for _, event := range page.Events {
		if event.ChangeCount == nil || *event.ChangeCount != 0 {
			t.Fatalf("settings-only publication should report zero flag changes: %+v", event)
		}
	}
}

func TestReleaseReviewWorkloadConfigProjection(t *testing.T) {
	args := releaseReviewArgs{ReviewURL: strings.Replace(reviewTestLink, "projectReviewKind=sealed", "projectReviewKind=workload_config", 1)}
	selection, path, err := parseReleaseReviewURL(args.ReviewURL)
	if err != nil || selection.Kind != api.ProjectReleaseChangeWorkloadConfig {
		t.Fatalf("workload review link = %+v %v", selection, err)
	}
	edit := api.ProjectReleaseWorkloadConfigDiff{AppID: "worker-one", AppSlug: "worker", Scope: "staging", Coverage: api.ProjectReleaseImpactComplete,
		FromRevision: 2, ToRevision: 3, ChangeCount: 1, Changes: []api.ProjectReleaseEnvironmentConfigChange{{Key: "QUEUE_BATCH_SIZE", Kind: "changed"}}}
	net := edit
	net.ChangeCount, net.Changes = 0, []api.ProjectReleaseEnvironmentConfigChange{}
	diff := api.ProjectReleaseActivationDiff{Project: "shop", Environment: "staging",
		Activation: api.ProjectReleaseActivation{ID: reviewTestActivation, RecordedAt: selection.Through.Add(-time.Minute)},
		ChangeTimeline: &api.ProjectReleaseChangeTimeline{Through: &selection.Through,
			Sources:        []api.ProjectReleaseChangeSource{{Kind: selection.Kind, Coverage: api.ProjectReleaseImpactComplete}},
			Items:          []api.ProjectReleaseChangeEvent{{ID: "revision-3", Kind: selection.Kind, RecordedAt: selection.Through, WorkloadConfig: &edit}},
			WorkloadConfig: &api.ProjectReleaseWorkloadConfigSummary{Coverage: api.ProjectReleaseImpactComplete, Workloads: []api.ProjectReleaseWorkloadConfigDiff{net}},
			EffectiveConfig: &api.ProjectReleaseEffectiveConfigSummary{Coverage: api.ProjectReleaseImpactComplete,
				Workloads: []api.ProjectReleaseEffectiveConfigDiff{{AppID: edit.AppID, AppSlug: edit.AppSlug,
					Coverage: api.ProjectReleaseImpactComplete, MaskedCount: 1, Keys: []api.ProjectReleaseEffectiveConfigKey{{Key: "REQUEST_TIMEOUT_MS",
						Kind: api.ProjectEffectiveConfigMasked, FromOrigin: api.ReleaseDiffAppConfig, ToOrigin: api.ReleaseDiffAppConfig}}}}},
			WorkloadConfigAdoption: &api.ProjectReleaseWorkloadConfigAdoption{Status: api.ProjectReleaseConfigAdoptionObserved,
				ObservedAt: &selection.Through, Workloads: []api.ProjectReleaseWorkloadConfigAdoptionCounts{{AppID: edit.AppID, AppSlug: edit.AppSlug,
					Keys: []string{"QUEUE_BATCH_SIZE"}, KeyCount: 1, CheckedKeyCount: 1, Running: 2, Matching: 1, Different: 1}}},
		},
	}
	m := &management{opts: Options{AllowedApps: map[string]string{"worker": edit.AppID}}}
	page, err := m.releaseReviewPage(selection, path, args, diff)
	if err != nil || len(page.Events) != 1 || page.Events[0].WorkloadConfig == nil ||
		len(page.Events[0].WorkloadConfig.Changes) != 1 || page.Events[0].WorkloadConfig.Changes[0].Key != "QUEUE_BATCH_SIZE" ||
		page.WorkloadConfig == nil || len(page.WorkloadConfig.Workloads) != 1 || page.WorkloadConfig.Workloads[0].ChangeCount != 0 ||
		page.WorkloadConfigAdoption == nil || len(page.WorkloadConfigAdoption.Workloads) != 1 || page.WorkloadConfigAdoption.Workloads[0].Different != 1 ||
		page.EffectiveConfig == nil || len(page.EffectiveConfig.Workloads) != 1 || page.EffectiveConfig.Workloads[0].MaskedCount != 1 {
		t.Fatalf("workload projection = %+v %v", page, err)
	}
	m.opts.AllowedApps["worker"] = "worker-recreated"
	if _, err := m.releaseReviewPage(selection, path, args, diff); err == nil {
		t.Fatal("exposed configuration from an app outside the connection's consent")
	}
}

func TestReleaseReviewRecoversTruncatedConfigurationDetails(t *testing.T) {
	args := releaseReviewArgs{ReviewURL: strings.Replace(reviewTestLink, "projectReviewKind=sealed", "projectReviewKind=workload_config", 1)}
	selection, path, err := parseReleaseReviewURL(args.ReviewURL)
	if err != nil {
		t.Fatal(err)
	}
	timeline := &api.ProjectReleaseChangeTimeline{
		Through: &selection.Through, NextBefore: "timeline-next",
		EffectiveConfig:        &api.ProjectReleaseEffectiveConfigSummary{Coverage: api.ProjectReleaseImpactComplete},
		WorkloadConfig:         &api.ProjectReleaseWorkloadConfigSummary{Coverage: api.ProjectReleaseImpactComplete},
		WorkloadConfigAdoption: &api.ProjectReleaseWorkloadConfigAdoption{Status: api.ProjectReleaseConfigAdoptionObserved},
	}
	const workloads = 6
	const keysPerWorkload = 20
	for i := range workloads {
		appID, slug := fmt.Sprintf("app-%d", i), fmt.Sprintf("worker-%d", i)
		effective := api.ProjectReleaseEffectiveConfigDiff{AppID: appID, AppSlug: slug, Coverage: api.ProjectReleaseImpactComplete, ChangedCount: keysPerWorkload}
		saved := api.ProjectReleaseWorkloadConfigDiff{AppID: appID, AppSlug: slug, Coverage: api.ProjectReleaseImpactComplete, ChangeCount: keysPerWorkload}
		adoption := api.ProjectReleaseWorkloadConfigAdoptionCounts{AppID: appID, AppSlug: slug, KeyCount: keysPerWorkload, CheckedKeyCount: keysPerWorkload}
		for j := range keysPerWorkload {
			key := fmt.Sprintf("KEY_%d", j)
			effective.Keys = append(effective.Keys, api.ProjectReleaseEffectiveConfigKey{Key: key, Kind: api.ProjectEffectiveConfigChanged})
			saved.Changes = append(saved.Changes, api.ProjectReleaseEnvironmentConfigChange{Key: key})
			adoption.Keys = append(adoption.Keys, key)
		}
		timeline.EffectiveConfig.Workloads = append(timeline.EffectiveConfig.Workloads, effective)
		timeline.WorkloadConfig.Workloads = append(timeline.WorkloadConfig.Workloads, saved)
		timeline.WorkloadConfigAdoption.Workloads = append(timeline.WorkloadConfigAdoption.Workloads, adoption)
	}
	diff := api.ProjectReleaseActivationDiff{Project: selection.Project, Environment: selection.Environment,
		Activation: api.ProjectReleaseActivation{ID: selection.Activation, RecordedAt: selection.Through.Add(-time.Minute)}, ChangeTimeline: timeline}
	m := &management{}
	page, err := m.releaseReviewPage(selection, path, args, diff)
	if err != nil {
		t.Fatal(err)
	}
	last := workloads - 1
	if !page.ConfigDetailsTruncated || len(page.EffectiveConfig.Workloads[last].Keys) != 0 ||
		page.EffectiveConfig.Workloads[last].ChangedCount != keysPerWorkload || page.NextArguments == nil || page.NextArguments.Before != timeline.NextBefore {
		t.Fatalf("expected reported truncation with project-wide counts and event pagination: %+v", page)
	}
	args.Workload = timeline.EffectiveConfig.Workloads[last].AppSlug
	page, err = m.releaseReviewPage(selection, path, args, diff)
	if err != nil {
		t.Fatal(err)
	}
	if page.Workload != args.Workload || page.ConfigDetailsTruncated || page.NextArguments == nil || page.NextArguments.Workload != args.Workload ||
		len(page.EffectiveConfig.Workloads[last].Keys) != keysPerWorkload || len(page.WorkloadConfig.Workloads[last].Changes) != keysPerWorkload ||
		len(page.WorkloadConfigAdoption.Workloads[last].Keys) != keysPerWorkload || len(page.EffectiveConfig.Workloads[0].Keys) != 0 ||
		page.EffectiveConfig.Workloads[0].ChangedCount != keysPerWorkload {
		t.Fatalf("expected selected workload details and project-wide counts: %+v", page)
	}
	args.Workload = "missing"
	if _, err := m.releaseReviewPage(selection, path, args, diff); err == nil {
		t.Fatal("expected an error for an unknown workload")
	}
}
