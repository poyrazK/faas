package releasestart

import (
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261223170000
func TestBlockers(t *testing.T) {
	limits := api.Limits{EnvVarsMax: 2, SecretCountMax: 2, PostgresBindingsPerAppMax: 2}
	database := func(blocked string, count int) state.ProjectReleaseStart {
		app := state.ProjectReleaseStartApp{AppID: "a", Slug: "api", SourceDeploymentID: "d", RoutedDeployments: 1, RetentionSeconds: 60,
			Postgres: []state.ProjectReleaseStartPostgres{{SourceID: "b", EnvironmentKey: "DATABASE_URL", Blocked: blocked}}, PostgresBindingCount: count}
		return state.ProjectReleaseStart{Apps: []state.ProjectReleaseStartApp{app}}
	}
	ready := func(change func(*state.ProjectReleaseStartApp)) state.ProjectReleaseStart {
		app := state.ProjectReleaseStartApp{AppID: "a", Slug: "api", SourceDeploymentID: "d", RoutedDeployments: 1, RetentionSeconds: 60, VariableCount: 2, SecretCount: 2}
		change(&app)
		return state.ProjectReleaseStart{Apps: []state.ProjectReleaseStartApp{app}}
	}
	for _, tc := range []struct {
		name    string
		start   state.ProjectReleaseStart
		replace bool
		want    []string
	}{
		{name: "ready", start: ready(func(*state.ProjectReleaseStartApp) {})},
		{name: "active release", start: state.ProjectReleaseStart{ActiveReleaseID: "r"}, want: []string{"already_started"}},
		{name: "no apps", want: []string{"no_apps"}},
		{name: "too many apps", start: state.ProjectReleaseStart{Apps: slices.Repeat(ready(func(*state.ProjectReleaseStartApp) {}).Apps, api.ProjectReleaseSetMaxMembers+1)}, want: []string{"too_many_apps"}},
		{name: "production serves", start: ready(func(a *state.ProjectReleaseStartApp) { a.ProductionServing = true }), want: []string{"production_serving"}},
		{name: "not deployed", start: ready(func(a *state.ProjectReleaseStartApp) { a.SourceDeploymentID, a.RoutedDeployments = "", 0 }), want: []string{"not_deployed"}},
		{name: "split traffic", start: ready(func(a *state.ProjectReleaseStartApp) { a.SourceDeploymentID, a.RoutedDeployments = "", 2 }), want: []string{"rollout_in_progress"}},
		{name: "no pin window", start: ready(func(a *state.ProjectReleaseStartApp) { a.RetentionSeconds = 0 }), want: []string{"retention_required"}},
		{name: "managed connections", start: ready(func(a *state.ProjectReleaseStartApp) { a.Connections = []string{"object_storage", "secret_group"} }), want: []string{"connection_not_supported", "connection_not_supported"}},
		{name: "database", start: database("", 2)},
		{name: "platform database login", start: database(state.ReleaseStartBindingAccess, 2), want: []string{"connection_not_supported"}},
		{name: "database timeouts", start: database(state.ReleaseStartBindingTimeouts, 2), want: []string{"connection_not_supported"}},
		{name: "database rotating", start: database(state.ReleaseStartBindingNotReady, 2), want: []string{"database_binding_not_ready"}},
		{name: "other production database", start: database(state.ReleaseStartBindingDiffers, 2), want: []string{"production_binding_differs"}},
		{name: "no room for a database login", start: database("", 3), want: []string{"database_binding_limit"}},
		{name: "other production values", start: ready(func(a *state.ProjectReleaseStartApp) { a.ChangedSecrets = []string{"TOKEN"} }), want: []string{"production_values_differ"}},
		{name: "replaced production values", start: ready(func(a *state.ProjectReleaseStartApp) { a.ChangedSecrets = []string{"TOKEN"} }), replace: true},
		{name: "no room for copies", start: ready(func(a *state.ProjectReleaseStartApp) { a.VariableCount, a.SecretCount = 3, 3 }), want: []string{"variable_limit", "secret_limit"}},
		{name: "room after replacing", start: ready(func(a *state.ProjectReleaseStartApp) {
			a.VariableCount, a.ProductionOnlyVariables, a.ChangedVariables = 3, 1, []string{"OLD"}
		}), replace: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, b := range blockers(tc.start, limits, tc.replace) {
				got = append(got, b.Code)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("blockers = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCheckable(t *testing.T) {
	for name, tc := range map[string]struct {
		app  state.App
		want bool
	}{
		"web app":       {state.App{}, true},
		"internal":      {state.App{Visibility: api.AppVisibilityInternal}, false},
		"worker":        {state.App{Manifest: state.AppManifest{ExecutionMode: api.ExecutionModeWorker}}, false},
		"worker class":  {state.App{WorkloadClass: state.WorkloadClassWorker}, false},
		"job":           {state.App{Manifest: state.AppManifest{ExecutionMode: api.ExecutionModeJob}}, false},
		"always-on web": {state.App{Manifest: state.AppManifest{ExecutionMode: api.ExecutionModeService}}, true},
	} {
		if got := checkable(tc.app); got != tc.want {
			t.Errorf("%s: checkable = %v, want %v", name, got, tc.want)
		}
	}
}

func TestPlanHashCoversWhatThePlanShows(t *testing.T) {
	base := state.ProjectReleaseStart{Hash: "a", ProductionHash: "b"}
	for name, other := range map[string]string{
		"replace":           planHash(base, true),
		"production values": planHash(state.ProjectReleaseStart{Hash: "a", ProductionHash: "c"}, false),
		"default values":    planHash(state.ProjectReleaseStart{Hash: "c", ProductionHash: "b"}, false),
	} {
		if other == planHash(base, false) {
			t.Errorf("a change of %s keeps the plan hash", name)
		}
	}
}
