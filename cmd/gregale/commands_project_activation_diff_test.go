package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestProjectActivationDiffCLI(t *testing.T) {
	const event = "00000000-0000-4000-8000-000000000022"
	const baseline = "00000000-0000-4000-8000-000000000020"
	const workload = "00000000-0000-4000-8000-000000000039"
	const previous = "00000000-0000-4000-8000-000000000042"
	base := "/v1/orgs/acme/projects/shop/environments/production/release-sets/activations"
	activation := api.ProjectReleaseActivation{ID: event, ReleaseID: event, RecordedAt: time.Now().UTC()}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case base:
			if r.URL.Query().Get("before") != "older" || r.URL.Query().Get("limit") != "1" {
				t.Errorf("unexpected activation history query: %s", r.URL)
			}
			_ = json.NewEncoder(w).Encode(api.ProjectReleaseActivationPage{Items: []api.ProjectReleaseActivation{activation}})
		case base + "/" + event:
			diff := api.ProjectReleaseActivationDiff{
				Project: "shop", Environment: "production", Activation: activation, Membership: api.ProjectActivationMembershipPartial,
				Workloads: []api.ProjectReleaseActivationChange{
					{AppID: workload, AppSlug: "api", Change: api.ReleaseDiffChanged, From: &api.ReleaseDiffActivationSide{DeploymentID: previous, Revision: 42},
						To: &api.ReleaseDiffActivationSide{DeploymentID: workload, Revision: 39}, DiffAvailable: true},
				},
			}
			if selected := r.URL.Query().Get("against_activation"); selected != "" && r.URL.Query().Get("intervening_before") != "stale-response" {
				if selected != baseline || r.URL.Query().Get("flag_before") != "3" && r.URL.Query().Get("gateway_before") != "gateway-page" && r.URL.Query().Get("config_before") != "3" && r.URL.Query().Get("sealed_before") != "sealed-page" && r.URL.Query().Get("change_before") != "changes-page" && r.URL.Query().Get("change_kind") != "config" && r.URL.Query().Get("intervening_before") != "older-span" {
					t.Errorf("unexpected activation pair: %s", r.URL)
				}
				diff.AgainstActivation = &api.ProjectReleaseActivation{ID: baseline}
				diff.Intervening = &api.ProjectReleaseActivationPage{Items: []api.ProjectReleaseActivation{}, NextBefore: "next-page"}
				diff.RestoredWorkloads = []api.ProjectReleaseActivationRestoredWorkload{{AppSlug: "worker", Release: api.ReleaseDiffActivationSide{Revision: 8}}}
			}
			if r.URL.Query().Get("impact") == "true" && diff.AgainstActivation != nil {
				diff.Impact = &api.ProjectReleaseActivationImpact{
					Coverage: api.ProjectReleaseImpactPartial, FindingCount: 2,
					Workloads: []api.ProjectReleaseImpactWorkload{{
						AppID: workload, APIBreakingCount: 1,
						APIBreaking:       []api.ProjectReleaseImpactBreakingChange{{Method: "GET", Path: "/legacy", Kind: "operation_removed"}},
						ReleaseTaskStatus: api.ReleaseDiffRunTimedOut,
						Coverage: api.ProjectReleaseImpactCoverage{
							APIContract: api.ProjectReleaseImpactComplete, RuntimePostgres: api.ProjectReleaseImpactUnavailable,
							MigrationPostgres: api.ProjectReleaseImpactUnavailable, ReleaseTask: api.ProjectReleaseImpactComplete,
						},
					}},
				}
			}
			if r.URL.Query().Get("impact_timeline") == "true" && diff.AgainstActivation != nil {
				diff.ImpactTimeline = &api.ProjectReleaseImpactTimeline{
					BaselineMembership: api.ProjectReleaseImpactComplete, NextBefore: "next-page",
					Items: []api.ProjectReleaseImpactTimelineTransition{{
						Activation: activation, Membership: api.ProjectReleaseImpactComplete, Workloads: diff.Workloads,
						RestoredWorkloads: []api.ProjectReleaseActivationRestoredWorkload{{
							AppID: workload, AppSlug: "api", Release: api.ReleaseDiffActivationSide{DeploymentID: workload, Revision: 39},
						}},
						Impact: &api.ProjectReleaseActivationImpact{Coverage: api.ProjectReleaseImpactPartial, Workloads: []api.ProjectReleaseImpactWorkload{}},
					}},
				}
			}
			if diff.ImpactTimeline != nil && r.URL.Query().Get("flag_before") == "3" {
				diff.ImpactTimeline.Items = []api.ProjectReleaseImpactTimelineTransition{}
				diff.ImpactTimeline.FlagPublications = &api.ProjectReleaseFlagPublicationPage{
					Coverage: api.ProjectReleaseImpactComplete,
					Items: []api.ProjectReleaseFlagPublication{{
						Version: 2, PublishedAt: activation.RecordedAt,
						Diff: api.ReleaseDiffFeatureFlags{
							Status: api.ReleaseDiffFeatureFlagsComplete, ChangeCount: 1,
							Changes: []api.ReleaseDiffFeatureFlagChange{{
								Key: "checkout", Change: api.ReleaseDiffChanged,
								Rollouts: []api.ReleaseDiffFlagRollout{{
									BaselineRule: 1, TargetRule: 1, BaselineBasisPoints: 1000, TargetBasisPoints: 10000,
								}},
							}},
						},
					}},
				}
			}
			if diff.ImpactTimeline != nil && r.URL.Query().Get("gateway_before") == "gateway-page" {
				diff.ImpactTimeline.Items = []api.ProjectReleaseImpactTimelineTransition{}
				beforeRate, afterRate := 100.0, 20.0
				diff.ImpactTimeline.GatewayEdits = &api.ProjectReleaseGatewayEditPage{
					Coverage: api.ProjectReleaseImpactPartial, NextBefore: "more-gateway",
					PolicyBatches: []api.ProjectReleaseGatewayEditBatch{{
						ID: "9007199254740993", AppID: workload, BeforeVersion: 1, AfterVersion: 2,
						Diff: api.ReleaseDiffRoutePolicy{
							Status: api.ReleaseDiffRoutePolicyComplete, ChangeCount: 1,
							Changes: []api.ReleaseDiffRoutePolicyChange{{
								RuleID: previous, Change: api.ReleaseDiffChanged,
								Before: &api.ReleaseDiffRouteRule{Kind: "throttle", RequestsPerSecond: &beforeRate},
								After:  &api.ReleaseDiffRouteRule{Kind: "throttle", RequestsPerSecond: &afterRate},
							}},
						},
					}},
					Items: []api.ProjectReleaseGatewayEdit{{
						ID: "9007199254740993", AppID: workload, AppSlug: "api", RuleID: previous,
						Operation: "updated", RecordedAt: activation.RecordedAt,
						PolicyBatchID: "9007199254740993",
						Rollout: &api.ProjectReleaseGatewayRollout{
							Status: api.ProjectReleaseGatewayRolloutObserved, ObservedAt: &activation.RecordedAt,
							Serving: 4, CaughtUp: 2, Behind: 1, Unknown: 1,
						},
					}},
				}
			}
			if diff.ImpactTimeline != nil && r.URL.Query().Get("config_before") == "3" {
				diff.ImpactTimeline.Items = []api.ProjectReleaseImpactTimelineTransition{}
				diff.ImpactTimeline.ConfigPublications = &api.ProjectReleaseConfigPublicationPage{
					Coverage: api.ProjectReleaseImpactComplete, NextBefore: 2,
					Items: []api.ProjectReleaseConfigPublication{{
						Version: 2, PublishedAt: activation.RecordedAt, Coverage: api.ProjectReleaseImpactComplete,
						Changes: []api.ProjectReleaseEnvironmentConfigChange{{Key: "CHECKOUT_TIMEOUT_MS", Kind: "changed"}},
					}},
				}
			}
			if diff.ImpactTimeline != nil && r.URL.Query().Get("sealed_before") == "sealed-page" {
				diff.ImpactTimeline.Items = []api.ProjectReleaseImpactTimelineTransition{}
				diff.ImpactTimeline.SealedVariableChanges = &api.ProjectReleaseSealedVariableChangePage{
					Coverage: api.ProjectReleaseImpactPartial, NextBefore: "older-sealed",
					Items: []api.ProjectReleaseSealedVariableChange{{
						ID: previous, Key: "CHECKOUT_CREDENTIAL", Operation: "rotated", RecordedAt: activation.RecordedAt,
					}},
				}
			}
			if r.URL.Query().Get("change_timeline") == "true" && r.URL.Query().Get("change_kind") == "sealed" && r.URL.Query().Get("change_before") == "changes-page" {
				diff.Intervening = nil
				diff.ChangeTimeline = &api.ProjectReleaseChangeTimeline{
					Sources:    []api.ProjectReleaseChangeSource{{Kind: api.ProjectReleaseChangeSealed, Coverage: api.ProjectReleaseImpactComplete}},
					NextBefore: "next-change-page",
					Items: []api.ProjectReleaseChangeEvent{{
						ID: previous, Kind: api.ProjectReleaseChangeSealed, RecordedAt: activation.RecordedAt,
						Sealed: &api.ProjectReleaseSealedVariableChange{ID: previous, Key: "CHECKOUT_CREDENTIAL", Operation: "rotated", RecordedAt: activation.RecordedAt},
					}},
				}
			}
			if r.URL.Query().Get("change_timeline") == "true" && r.URL.Query().Get("change_kind") == "config" {
				diff.Intervening = nil
				diff.ChangeTimeline = &api.ProjectReleaseChangeTimeline{
					Items: []api.ProjectReleaseChangeEvent{{
						ID: "2", Kind: api.ProjectReleaseChangeConfig, RecordedAt: activation.RecordedAt,
						Config: &api.ProjectReleaseConfigPublication{Version: 2, PublishedAt: activation.RecordedAt, Coverage: api.ProjectReleaseImpactComplete},
					}},
					RuntimeConfigAdoption: &api.ProjectReleaseConfigAdoption{
						Status:        api.ProjectReleaseConfigAdoptionObserved,
						ObservedAt:    &activation.RecordedAt,
						LatestVersion: new(int64(2)),
						Workloads: []api.ProjectReleaseConfigAdoptionWorkload{{
							AppID: workload, AppSlug: "api", DeploymentID: workload, Running: 3, Current: 1, Behind: 1, Unknown: 1,
							Versions: []api.ProjectReleaseConfigAdoptionVersion{{Version: 2, Instances: 1}, {Version: 1, Instances: 1}},
						}},
						VersionDiffs: []api.ProjectReleaseConfigAdoptionDiff{{
							FromVersion: 1, Coverage: api.ProjectReleaseImpactComplete,
							Changes: []api.ProjectReleaseEnvironmentConfigChange{{Key: "CHECKOUT_TIMEOUT_MS", Kind: "changed"}},
						}},
					},
				}
			}
			_ = json.NewEncoder(w).Encode(diff)
		default:
			t.Errorf("unexpected activation request: %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "fp_live_test")
	stdout, stderr, restore := main.SwapIO(t)
	defer restore()
	args := []string{"environment", "release-sets", "diff", "shop", "production", "--org", "acme"}
	if code := main.Run(append(args, "--json", "--limit", "1", "--before", "older")); code != 0 {
		t.Fatalf("activation history exit %d: %s", code, stderr())
	}
	var page api.ProjectReleaseActivationPage
	if err := json.Unmarshal(stdout.Bytes(), &page); err != nil || len(page.Items) != 1 || page.Items[0].ID != event {
		t.Fatalf("activation history = %s (%v)", stdout, err)
	}
	stdout.Reset()
	if code := main.Run(append(args, "--activation", event)); code != 0 ||
		!strings.Contains(stdout.String(), "v42 → v39") || !strings.Contains(stdout.String(), "Membership coverage is partial") ||
		!strings.Contains(stdout.String(), "gregale release diff "+workload+" --activation "+event) {
		t.Fatalf("activation diff exit %d: %s %s", code, stdout, stderr())
	}
	stdout.Reset()
	if code := main.Run(append(args, "--activation", event, "--json")); code != 0 {
		t.Fatalf("activation diff JSON exit %d: %s", code, stderr())
	}
	var diff api.ProjectReleaseActivationDiff
	if err := json.Unmarshal(stdout.Bytes(), &diff); err != nil || diff.Activation.ID != event ||
		len(diff.Workloads) != 1 || diff.Workloads[0].To.Revision != 39 {
		t.Fatalf("activation diff = %s (%v)", stdout, err)
	}
	pair := append(args, "--activation", event, "--against-activation", baseline, "--before", "older-span")
	stdout.Reset()
	if code := main.Run(pair); code != 0 ||
		!strings.Contains(stdout.String(), "gregale release diff "+workload+" --against "+previous) ||
		!strings.Contains(stdout.String(), "worker · Back at baseline · v8") ||
		!strings.Contains(stdout.String(), "Older intervening activations --before next-page") {
		t.Fatalf("activation pair exit %d: %s %s", code, stdout, stderr())
	}
	stdout.Reset()
	if code := main.Run(append(pair, "--json")); code != 0 {
		t.Fatalf("activation pair JSON exit %d: %s", code, stderr())
	}
	if err := json.Unmarshal(stdout.Bytes(), &diff); err != nil || diff.AgainstActivation == nil || diff.AgainstActivation.ID != baseline ||
		diff.Intervening == nil || diff.Intervening.NextBefore != "next-page" || len(diff.RestoredWorkloads) != 1 {
		t.Fatalf("activation pair = %s (%v)", stdout, err)
	}
	stdout.Reset()
	if code := main.Run(append(pair, "--impact")); code != 0 ||
		!strings.Contains(stdout.String(), "Changes to review") || !strings.Contains(stdout.String(), "GET /legacy") ||
		!strings.Contains(stdout.String(), "Release task timed out") || !strings.Contains(stdout.String(), "Runtime PostgreSQL unavailable") {
		t.Fatalf("activation impact exit %d: %s %s", code, stdout, stderr())
	}
	stdout.Reset()
	if code := main.Run(append(pair, "--impact", "--json")); code != 0 {
		t.Fatalf("activation impact JSON exit %d: %s", code, stderr())
	}
	if err := json.Unmarshal(stdout.Bytes(), &diff); err != nil || diff.Impact == nil ||
		diff.Impact.Coverage != api.ProjectReleaseImpactPartial || diff.Impact.FindingCount != 2 {
		t.Fatalf("activation impact = %s (%v)", stdout, err)
	}
	if code := main.Run(append(args, "--activation", event, "--impact")); code == 0 {
		t.Fatal("accepted a response that omitted the requested impact")
	}
	stdout.Reset()
	if code := main.Run(append(pair, "--impact-timeline")); code != 0 ||
		!strings.Contains(stdout.String(), "Activation timeline review") ||
		!strings.Contains(stdout.String(), "Back at selected baseline") ||
		!strings.Contains(stdout.String(), "Older reviewed activations --before next-page") {
		t.Fatalf("activation timeline text exit %d: %s %s", code, stdout, stderr())
	}
	stdout.Reset()
	if code := main.Run(append(pair, "--impact-timeline", "--json")); code != 0 {
		t.Fatalf("activation timeline JSON exit %d: %s", code, stderr())
	}
	diff = api.ProjectReleaseActivationDiff{}
	if err := json.Unmarshal(stdout.Bytes(), &diff); err != nil || diff.Impact != nil || diff.ImpactTimeline == nil ||
		len(diff.ImpactTimeline.Items) != 1 || diff.ImpactTimeline.Items[0].Workloads[0].To.DeploymentID != workload {
		t.Fatalf("activation timeline = %s (%v)", stdout, err)
	}
	flagPage := append(args, "--activation", event, "--against-activation", baseline, "--impact-timeline", "--flag-before", "3")
	stdout.Reset()
	if code := main.Run(flagPage); code != 0 || !strings.Contains(stdout.String(), "Feature flag publications") ||
		!strings.Contains(stdout.String(), "10% → 100%") {
		t.Fatalf("flag continuation exit %d: %s %s", code, stdout, stderr())
	}
	stdout.Reset()
	if code := main.Run(append(flagPage, "--json")); code != 0 {
		t.Fatalf("flag continuation JSON exit %d: %s", code, stderr())
	}
	diff = api.ProjectReleaseActivationDiff{}
	if err := json.Unmarshal(stdout.Bytes(), &diff); err != nil || diff.ImpactTimeline == nil ||
		diff.ImpactTimeline.FlagPublications == nil || len(diff.ImpactTimeline.FlagPublications.Items) != 1 {
		t.Fatalf("flag continuation JSON = %s (%v)", stdout, err)
	}
	if code := main.Run(append(pair, "--impact-timeline", "--flag-before", "3")); code == 0 {
		t.Fatal("accepted flag cursor and activation cursor together")
	}
	gatewayPage := append(args, "--activation", event, "--against-activation", baseline, "--impact-timeline", "--gateway-before", "gateway-page")
	stdout.Reset()
	if code := main.Run(gatewayPage); code != 0 || !strings.Contains(stdout.String(), "Gateway policy edits · Evidence partial") ||
		!strings.Contains(stdout.String(), "api · updated rule "+previous) ||
		!strings.Contains(stdout.String(), "Policy version 1 → 2") ||
		!strings.Contains(stdout.String(), "100 → 20 requests/sec") ||
		!strings.Contains(stdout.String(), "2 caught up · 1 behind · 1 unknown · Observed at") ||
		!strings.Contains(stdout.String(), "Older gateway policy edits --gateway-before more-gateway") {
		t.Fatalf("gateway continuation exit %d: %s %s", code, stdout, stderr())
	}
	stdout.Reset()
	if code := main.Run(append(gatewayPage, "--json")); code != 0 {
		t.Fatalf("gateway continuation JSON exit %d: %s", code, stderr())
	}
	diff = api.ProjectReleaseActivationDiff{}
	if err := json.Unmarshal(stdout.Bytes(), &diff); err != nil || diff.ImpactTimeline == nil ||
		diff.ImpactTimeline.GatewayEdits == nil || len(diff.ImpactTimeline.GatewayEdits.Items) != 1 ||
		diff.ImpactTimeline.GatewayEdits.Items[0].ID != "9007199254740993" ||
		diff.ImpactTimeline.GatewayEdits.Items[0].Rollout == nil || diff.ImpactTimeline.GatewayEdits.Items[0].Rollout.Behind != 1 ||
		len(diff.ImpactTimeline.GatewayEdits.PolicyBatches) != 1 || diff.ImpactTimeline.GatewayEdits.PolicyBatches[0].AfterVersion != 2 {
		t.Fatalf("gateway continuation JSON = %s (%v)", stdout, err)
	}
	if code := main.Run(append(flagPage, "--gateway-before", "gateway-page")); code == 0 {
		t.Fatal("accepted a flag cursor and a gateway cursor together")
	}
	configPage := append(args, "--activation", event, "--against-activation", baseline, "--impact-timeline", "--config-before", "3")
	stdout.Reset()
	if code := main.Run(configPage); code != 0 || !strings.Contains(stdout.String(), "CHECKOUT_TIMEOUT_MS · changed") ||
		!strings.Contains(stdout.String(), "Older configuration publications --config-before 2") ||
		strings.Contains(stdout.String(), "Activation timeline review") {
		t.Fatalf("config continuation exit %d: %s %s", code, stdout, stderr())
	}
	stdout.Reset()
	if code := main.Run(append(configPage, "--json")); code != 0 {
		t.Fatalf("config continuation JSON exit %d: %s", code, stderr())
	}
	diff = api.ProjectReleaseActivationDiff{}
	if err := json.Unmarshal(stdout.Bytes(), &diff); err != nil || diff.ImpactTimeline == nil ||
		diff.ImpactTimeline.ConfigPublications == nil || len(diff.ImpactTimeline.ConfigPublications.Items) != 1 ||
		diff.ImpactTimeline.ConfigPublications.NextBefore != 2 {
		t.Fatalf("config continuation JSON = %s (%v)", stdout, err)
	}
	if code := main.Run(append(configPage, "--flag-before", "3")); code == 0 {
		t.Fatal("accepted a configuration cursor and a flag cursor together")
	}
	sealedPage := append(args, "--activation", event, "--against-activation", baseline, "--impact-timeline", "--sealed-before", "sealed-page")
	stdout.Reset()
	if code := main.Run(sealedPage); code != 0 || !strings.Contains(stdout.String(), "Sealed variable changes · Evidence partial") ||
		!strings.Contains(stdout.String(), "CHECKOUT_CREDENTIAL · rotated") ||
		!strings.Contains(stdout.String(), "Older sealed variable changes --sealed-before older-sealed") ||
		strings.Contains(stdout.String(), "Activation timeline review") {
		t.Fatalf("sealed history continuation exit %d: %s %s", code, stdout, stderr())
	}
	stdout.Reset()
	if code := main.Run(append(sealedPage, "--json")); code != 0 {
		t.Fatalf("sealed history continuation JSON exit %d: %s", code, stderr())
	}
	diff = api.ProjectReleaseActivationDiff{}
	if err := json.Unmarshal(stdout.Bytes(), &diff); err != nil || diff.ImpactTimeline == nil ||
		diff.ImpactTimeline.SealedVariableChanges == nil || len(diff.ImpactTimeline.SealedVariableChanges.Items) != 1 ||
		diff.ImpactTimeline.SealedVariableChanges.NextBefore != "older-sealed" {
		t.Fatalf("sealed history continuation JSON = %s (%v)", stdout, err)
	}
	if code := main.Run(append(sealedPage, "--config-before", "3")); code == 0 {
		t.Fatal("accepted a sealed cursor and a configuration cursor together")
	}
	changePage := append(args, "--activation", event, "--against-activation", baseline, "--change-timeline", "--change-kind", "sealed", "--change-before", "changes-page")
	stdout.Reset()
	if code := main.Run(changePage); code != 0 || !strings.Contains(stdout.String(), "Sealed variable CHECKOUT_CREDENTIAL · rotated") ||
		!strings.Contains(stdout.String(), "Older changes --change-before next-change-page") {
		t.Fatalf("change timeline exit %d: %s %s", code, stdout, stderr())
	}
	stdout.Reset()
	if code := main.Run(append(changePage, "--json")); code != 0 {
		t.Fatalf("change timeline JSON exit %d: %s", code, stderr())
	}
	diff = api.ProjectReleaseActivationDiff{}
	if err := json.Unmarshal(stdout.Bytes(), &diff); err != nil || diff.ChangeTimeline == nil ||
		len(diff.ChangeTimeline.Items) != 1 || diff.ChangeTimeline.Items[0].Kind != api.ProjectReleaseChangeSealed ||
		diff.ChangeTimeline.NextBefore != "next-change-page" {
		t.Fatalf("change timeline JSON = %s (%v)", stdout, err)
	}
	if code := main.Run(append(changePage, "--sealed-before", "sealed-page")); code == 0 {
		t.Fatal("accepted a unified cursor and a source cursor together")
	}
	configAdoption := append(args, "--activation", event, "--against-activation", baseline, "--change-timeline", "--change-kind", "config")
	stdout.Reset()
	if code := main.Run(configAdoption); code != 0 || !strings.Contains(stdout.String(), "api · 1 of 3 current · 1 behind · 1 on v1 · 1 unknown") ||
		!strings.Contains(stdout.String(), "Latest published version v2") || !strings.Contains(stdout.String(), "Configuration v1 → v2") ||
		!strings.Contains(stdout.String(), "CHECKOUT_TIMEOUT_MS") {
		t.Fatalf("config adoption exit %d: %s %s", code, stdout, stderr())
	}
	stdout.Reset()
	if code := main.Run(append(configAdoption, "--json")); code != 0 {
		t.Fatalf("config adoption JSON exit %d: %s", code, stderr())
	}
	diff = api.ProjectReleaseActivationDiff{}
	if err := json.Unmarshal(stdout.Bytes(), &diff); err != nil || diff.ChangeTimeline == nil ||
		diff.ChangeTimeline.RuntimeConfigAdoption == nil || len(diff.ChangeTimeline.RuntimeConfigAdoption.Workloads) != 1 ||
		diff.ChangeTimeline.RuntimeConfigAdoption.LatestVersion == nil || *diff.ChangeTimeline.RuntimeConfigAdoption.LatestVersion != 2 ||
		len(diff.ChangeTimeline.RuntimeConfigAdoption.VersionDiffs) != 1 || diff.ChangeTimeline.RuntimeConfigAdoption.Workloads[0].Current != 1 ||
		diff.ChangeTimeline.RuntimeConfigAdoption.Workloads[0].Behind != 1 || diff.ChangeTimeline.RuntimeConfigAdoption.Workloads[0].Unknown != 1 {
		t.Fatalf("config adoption JSON = %s (%v)", stdout, err)
	}
	if code := main.Run(append(args, "--activation", event, "--impact-timeline")); code == 0 {
		t.Fatal("accepted --impact-timeline without a baseline")
	}
	if code := main.Run(append(args, "--impact")); code == 0 {
		t.Fatal("accepted --impact without a target activation")
	}
	if code := main.Run(append(args, "--activation", event, "--against-activation", baseline, "--before", "stale-response")); code == 0 {
		t.Fatal("accepted a response that omitted the selected baseline")
	}
}

func TestProjectReleaseChangesSinceActivationCLI(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000022"
	const cursor = "pinned-next-page"
	const projectPath = "/v1/orgs/acme/projects/shop/environments/production/release-sets/activations"
	activation := api.ProjectReleaseActivation{ID: id, ReleaseID: id, RecordedAt: time.Unix(1800000000, 0).UTC()}
	cutoff := activation.RecordedAt.Add(time.Minute)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		query := r.URL.Query()
		switch r.URL.Path {
		case projectPath:
			if query.Get("limit") != "1" {
				t.Errorf("latest activation query = %s", r.URL)
			}
			_ = json.NewEncoder(w).Encode(api.ProjectReleaseActivationPage{Items: []api.ProjectReleaseActivation{activation}})
		case projectPath + "/" + id:
			kind := api.ProjectReleaseChangeKind(query.Get("change_kind"))
			if query.Get("since_activation") != "true" || query.Get("change_timeline") != "true" || query.Has("against_activation") ||
				kind != api.ProjectReleaseChangeFlag && kind != api.ProjectReleaseChangeSealed && kind != api.ProjectReleaseChangeWorkloadConfig ||
				query.Get("change_before") != "" && query.Get("change_before") != cursor ||
				query.Get("change_before") != "" && query.Get("change_through") != cutoff.Format(time.RFC3339Nano) {
				t.Errorf("change window query = %s", r.URL)
			}
			event := api.ProjectReleaseChangeEvent{RecordedAt: cutoff, Kind: kind}
			var net *api.ProjectReleaseWorkloadConfigSummary
			var adoption *api.ProjectReleaseWorkloadConfigAdoption
			var effective *api.ProjectReleaseEffectiveConfigSummary
			switch kind {
			case api.ProjectReleaseChangeSealed:
				event.Sealed = &api.ProjectReleaseSealedVariableChange{Key: "CHECKOUT_CREDENTIAL", Operation: "rotated", RecordedAt: cutoff}
			case api.ProjectReleaseChangeWorkloadConfig:
				event.WorkloadConfig = &api.ProjectReleaseWorkloadConfigDiff{AppSlug: "worker", Coverage: api.ProjectReleaseImpactComplete,
					ToRevision: 3, ChangeCount: 1, Changes: []api.ProjectReleaseEnvironmentConfigChange{{Key: "QUEUE_BATCH_SIZE", Kind: "changed"}}}
				net = &api.ProjectReleaseWorkloadConfigSummary{Coverage: api.ProjectReleaseImpactComplete,
					Workloads: []api.ProjectReleaseWorkloadConfigDiff{{AppSlug: "worker", Coverage: api.ProjectReleaseImpactComplete, Changes: []api.ProjectReleaseEnvironmentConfigChange{}}}}
				adoption = &api.ProjectReleaseWorkloadConfigAdoption{Status: api.ProjectReleaseConfigAdoptionObserved, ObservedAt: &cutoff,
					Workloads: []api.ProjectReleaseWorkloadConfigAdoptionCounts{{AppSlug: "worker", Running: 3, Matching: 1, Different: 1, Unknown: 1,
						Keys: []string{"QUEUE_BATCH_SIZE"}, KeyCount: 1, CheckedKeyCount: 1}}}
				effective = &api.ProjectReleaseEffectiveConfigSummary{Coverage: api.ProjectReleaseImpactComplete,
					Workloads: []api.ProjectReleaseEffectiveConfigDiff{{AppSlug: "worker", Coverage: api.ProjectReleaseImpactComplete,
						MaskedCount: 1, Keys: []api.ProjectReleaseEffectiveConfigKey{{Key: "REQUEST_TIMEOUT_MS", Kind: api.ProjectEffectiveConfigMasked,
							FromOrigin: api.ReleaseDiffAppConfig, ToOrigin: api.ReleaseDiffAppConfig}}}}}
			case api.ProjectReleaseChangeFlag:
				event.Flag = &api.ProjectReleaseFlagPublication{
					Version: 3, RestoredFrom: 1, PublishedAt: cutoff,
					Diff: api.ReleaseDiffFeatureFlags{
						Status: api.ReleaseDiffFeatureFlagsComplete, ChangeCount: 1,
						Changes: []api.ReleaseDiffFeatureFlagChange{{Key: "checkout", Change: "changed",
							Rollouts: []api.ReleaseDiffFlagRollout{{BaselineRule: 1, TargetRule: 1, BaselineBasisPoints: 2500, TargetBasisPoints: 1000}},
						}},
					},
				}
			}
			_ = json.NewEncoder(w).Encode(api.ProjectReleaseActivationDiff{
				Project: "shop", Environment: "production", Activation: activation, Membership: api.ProjectActivationMembershipComplete,
				ChangeTimeline: &api.ProjectReleaseChangeTimeline{Through: &cutoff, NextBefore: cursor, Items: []api.ProjectReleaseChangeEvent{event}, WorkloadConfig: net, WorkloadConfigAdoption: adoption, EffectiveConfig: effective},
				EnvironmentConfig: &api.ProjectReleaseEnvironmentConfigDiff{
					Coverage: api.ProjectReleaseImpactComplete,
					Changes:  []api.ProjectReleaseEnvironmentConfigChange{{Key: "CHECKOUT_TIMEOUT_MS", Kind: "added"}},
				},
				FeatureFlags: &api.ReleaseDiffFeatureFlags{
					Status:  api.ReleaseDiffFeatureFlagsComplete,
					Changes: []api.ReleaseDiffFeatureFlagChange{},
				},
				GatewayPolicy: &api.ProjectReleaseGatewayPolicyDiff{
					Coverage: api.ProjectReleaseImpactComplete,
					Workloads: []api.ProjectReleaseGatewayPolicyWorkload{{
						AppSlug: "checkout", BaselineVersion: 1, TargetVersion: 3,
						Diff: api.ReleaseDiffRoutePolicy{Status: api.ReleaseDiffRoutePolicyComplete},
					}},
				},
				SealedVariables: &api.ProjectReleaseSealedVariableSummary{
					Coverage: api.ProjectReleaseImpactComplete,
					KeyCount: 1,
					Items: []api.ProjectReleaseSealedVariableActivity{{
						Key: "CHECKOUT_CREDENTIAL", Rotations: 2, LatestOperation: "rotated", LatestRecordedAt: cutoff,
					}},
				},
			})
		default:
			t.Errorf("unexpected request = %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "fp_live_test")
	stdout, stderr, restore := main.SwapIO(t)
	defer restore()
	args := []string{"environment", "release-sets", "diff", "shop", "production", "--org", "acme", "--since-activation"}
	flagArgs := append(args, "--change-kind", "flag")
	if code := main.Run(flagArgs); code != 0 || !strings.Contains(stdout.String(), "Changes since activation "+id+" · Through") ||
		!strings.Contains(stdout.String(), "Feature flag version 3 · Restored from version 1") ||
		!strings.Contains(stdout.String(), "rule 1 rollout 25% → 10%") ||
		!strings.Contains(stdout.String(), "--since-activation --activation "+id+" --change-kind flag --change-before "+cursor) {
		t.Fatalf("active window = %d %s %s", code, stdout, stderr())
	}
	stdout.Reset()
	if code := main.Run(append(flagArgs, "--activation", id, "--change-before", cursor, "--change-through", cutoff.Format(time.RFC3339Nano), "--json")); code != 0 {
		t.Fatalf("pinned window = %d %s", code, stderr())
	}
	var diff api.ProjectReleaseActivationDiff
	if err := json.Unmarshal(stdout.Bytes(), &diff); err != nil || diff.ChangeTimeline == nil ||
		diff.ChangeTimeline.Through == nil || !diff.ChangeTimeline.Through.Equal(cutoff) ||
		diff.EnvironmentConfig == nil || len(diff.EnvironmentConfig.Changes) != 1 ||
		diff.EnvironmentConfig.Changes[0].Key != "CHECKOUT_TIMEOUT_MS" ||
		diff.FeatureFlags == nil || diff.FeatureFlags.Status != api.ReleaseDiffFeatureFlagsComplete ||
		diff.GatewayPolicy == nil || len(diff.GatewayPolicy.Workloads) != 1 ||
		diff.GatewayPolicy.Workloads[0].TargetVersion != 3 ||
		diff.SealedVariables == nil || diff.SealedVariables.KeyCount != 1 || len(diff.SealedVariables.Items) != 1 ||
		diff.SealedVariables.Items[0].Key != "CHECKOUT_CREDENTIAL" || diff.SealedVariables.Items[0].Rotations != 2 ||
		diff.FeatureFlags.ChangeCount != 0 || len(diff.ChangeTimeline.Items) != 1 ||
		diff.ChangeTimeline.Items[0].Flag == nil || diff.ChangeTimeline.Items[0].Flag.RestoredFrom != 1 {
		t.Fatalf("window JSON = %s (%v)", stdout, err)
	}
	stdout.Reset()
	if code := main.Run(append(args, "--change-kind", "sealed", "--activation", id)); code != 0 ||
		!strings.Contains(stdout.String(), "Sealed variable CHECKOUT_CREDENTIAL · rotated") {
		t.Fatalf("sealed changes = %d %s %s", code, stdout, stderr())
	}
	stdout.Reset()
	workloadArgs := append(args, "--change-kind", "workload_config", "--activation", id)
	if code := main.Run(workloadArgs); code != 0 || !strings.Contains(stdout.String(), "Workload configuration net changes") ||
		!strings.Contains(stdout.String(), "worker workload configuration revision 3") || !strings.Contains(stdout.String(), "QUEUE_BATCH_SIZE · changed") {
		t.Fatalf("workload configuration = %d %s %s", code, stdout, stderr())
	}
	if !strings.Contains(stdout.String(), "worker · 1 matching · 1 different · 1 unknown") {
		t.Fatalf("workload adoption = %s", stdout)
	}
	if !strings.Contains(stdout.String(), "REQUEST_TIMEOUT_MS · masked · workload override → workload override") {
		t.Fatalf("effective plain configuration = %s", stdout)
	}
	stdout.Reset()
	if code := main.Run(append(workloadArgs, "--json")); code != 0 {
		t.Fatalf("workload configuration JSON = %d %s", code, stderr())
	}
	diff = api.ProjectReleaseActivationDiff{}
	if err := json.Unmarshal(stdout.Bytes(), &diff); err != nil || diff.ChangeTimeline == nil || diff.ChangeTimeline.WorkloadConfig == nil ||
		len(diff.ChangeTimeline.WorkloadConfig.Workloads) != 1 || diff.ChangeTimeline.WorkloadConfig.Workloads[0].ChangeCount != 0 ||
		len(diff.ChangeTimeline.Items) != 1 || diff.ChangeTimeline.Items[0].WorkloadConfig == nil || diff.ChangeTimeline.Items[0].WorkloadConfig.ChangeCount != 1 ||
		diff.ChangeTimeline.WorkloadConfigAdoption == nil || len(diff.ChangeTimeline.WorkloadConfigAdoption.Workloads) != 1 ||
		diff.ChangeTimeline.WorkloadConfigAdoption.Workloads[0].Different != 1 || diff.ChangeTimeline.EffectiveConfig == nil ||
		len(diff.ChangeTimeline.EffectiveConfig.Workloads) != 1 || diff.ChangeTimeline.EffectiveConfig.Workloads[0].MaskedCount != 1 {
		t.Fatalf("workload configuration JSON = %s (%v)", stdout, err)
	}
	if code := main.Run(append(flagArgs, "--change-before", cursor)); code == 0 {
		t.Fatal("continued a window without its activation")
	}
}
