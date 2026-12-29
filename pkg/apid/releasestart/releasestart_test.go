package releasestart

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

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
	// buckets has one app per binding, all on one bucket with keys active keys.
	buckets := func(keys int, bindings ...state.ProjectReleaseStartBucket) (start state.ProjectReleaseStart) {
		for _, b := range bindings {
			b.BucketID, b.BucketKeys = "bucket", keys
			start.Apps = append(start.Apps, ready(func(a *state.ProjectReleaseStartApp) { a.Buckets = []state.ProjectReleaseStartBucket{b} }).Apps...)
		}
		return start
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
		{name: "managed connections", start: ready(func(a *state.ProjectReleaseStartApp) { a.Connections = []string{"operations", "mcp_readiness"} }), want: []string{"connection_not_supported", "connection_not_supported"}},
		{name: "database", start: database("", 2)},
		{name: "platform database login", start: database(state.ReleaseStartBindingAccess, 2), want: []string{"connection_not_supported"}},
		{name: "database timeouts", start: database(state.ReleaseStartBindingTimeouts, 2), want: []string{"connection_not_supported"}},
		{name: "database rotating", start: database(state.ReleaseStartBindingNotReady, 2), want: []string{"database_binding_not_ready"}},
		{name: "other production database", start: database(state.ReleaseStartBindingDiffers, 2), want: []string{"production_binding_differs"}},
		{name: "no room for a database login", start: database("", 3), want: []string{"database_binding_limit"}},
		{name: "no new login over the limit", start: func() state.ProjectReleaseStart {
			start := database("", 3)
			start.Apps[0].Postgres[0].ProductionID = "p"
			return start
		}()},
		{name: "bucket", start: buckets(api.MaxObjectS3CredentialsPerBucket-1, state.ProjectReleaseStartBucket{SourceID: "b"})},
		{name: "bucket not ready", start: buckets(1, state.ProjectReleaseStartBucket{SourceID: "b", Blocked: state.ReleaseStartBindingNotReady}), want: []string{"bucket_not_ready"}},
		{name: "other production bucket", start: buckets(2, state.ProjectReleaseStartBucket{SourceID: "b", ProductionID: "p", Blocked: state.ReleaseStartBindingDiffers}), want: []string{"production_binding_differs"}},
		{name: "no room for two bucket keys", start: buckets(api.MaxObjectS3CredentialsPerBucket-1, state.ProjectReleaseStartBucket{SourceID: "b"}, state.ProjectReleaseStartBucket{SourceID: "c"}), want: []string{"bucket_key_limit"}},
		{name: "no new bucket key at the limit", start: buckets(api.MaxObjectS3CredentialsPerBucket, state.ProjectReleaseStartBucket{SourceID: "b", ProductionID: "p"})},
		{name: "production bucket of the same name", start: ready(func(a *state.ProjectReleaseStartApp) { a.BucketClashes = []string{"assets"} }), want: []string{"production_bucket_exists"}},
		{name: "secret sync", start: ready(func(a *state.ProjectReleaseStartApp) {
			a.Syncs = []state.ProjectReleaseStartSync{{ID: "y", Running: true}}
		})},
		{name: "production secret sync", start: ready(func(a *state.ProjectReleaseStartApp) {
			a.Syncs = []state.ProjectReleaseStartSync{{ID: "y", Production: true}}
		}), want: []string{"production_sync_exists"}},
		{name: "buckets being cloned", start: ready(func(a *state.ProjectReleaseStartApp) { a.BucketsCloning = true }), want: []string{"environment_clone_running"}},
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

// startStore is a project whose apps have only database and bucket bindings.
type startStore struct {
	state.ProjectReleaseSetReader // only the active release is read
	start                         state.ProjectReleaseStart
	discardErr                    error
	discarded                     []string
	discardedKeys                 []state.ProjectReleaseStartBucketKey
	copies, publishes             int
	publish                       func() error
	stuck                         string // a deployment that cannot be retired
}

func (s *startStore) ProjectReleaseStart(context.Context, string, string) (state.ProjectReleaseStart, error) {
	return s.start, nil
}

func (s *startStore) CopyProjectReleaseStartValues(context.Context, string, string, state.ProjectReleaseStart, bool) (state.ProjectReleaseStartCopy, error) {
	s.copies++
	return state.ProjectReleaseStartCopy{}, nil
}

func (s *startStore) PublishFirstProjectRelease(context.Context, string, string, string, int, []state.ProjectReleaseMember) (state.ProjectReleaseSet, error) {
	s.publishes++
	if s.publish != nil {
		return state.ProjectReleaseSet{ID: "release"}, s.publish()
	}
	return state.ProjectReleaseSet{}, state.ErrConflict
}

func (s *startStore) DiscardProjectReleaseStartValues(_ context.Context, _, _ string, copied state.ProjectReleaseStartCopy) error {
	s.discarded, s.discardedKeys = copied.Bindings, copied.BucketKeys
	return s.discardErr
}

func (s *startStore) ActiveProjectReleaseSet(context.Context, string, string, string) (state.ProjectReleaseSet, error) {
	return state.ProjectReleaseSet{}, state.ErrNotFound
}

func (s *startStore) AppByID(_ context.Context, id string) (state.App, error) {
	return state.App{ID: id, Slug: id}, nil
}

func (s *startStore) DeploymentByID(_ context.Context, id string) (state.Deployment, error) {
	return state.Deployment{ID: id}, nil
}

func (s *startStore) MarkDeploymentSuperseded(_ context.Context, id string) error {
	if id == s.stuck {
		return errors.New("app is busy")
	}
	return nil
}

func bindingStart(ctx context.Context, t *testing.T, store *startStore, bind func(context.Context, string) (string, *api.Problem)) (preview Preview, unbound []string, problem *api.Problem) {
	t.Helper()
	service := Service{Store: store, Starts: store, Active: store, Steps: Steps{
		Admit:         func(context.Context, state.App) *api.Problem { return nil },
		NeedsApproval: func(context.Context, state.App) (bool, error) { return false, nil },
		Bind:          func(ctx context.Context, _ state.App, source string) (string, *api.Problem) { return bind(ctx, source) },
		Unbind: func(_ context.Context, _ state.App, id string) error {
			unbound = append(unbound, id)
			return nil
		},
		BindBucket: func(_ context.Context, _ state.App, source string) (state.ProjectReleaseStartBucketKey, *api.Problem) {
			return state.ProjectReleaseStartBucketKey{BucketID: "bucket", ID: "new-" + source}, nil
		},
		BucketKeyRevoked: func(_ context.Context, _ state.App, key state.ProjectReleaseStartBucketKey) {
			unbound = append(unbound, key.ID)
		},
		Copy: func(context.Context, state.Deployment) (state.Deployment, error) {
			return state.Deployment{}, errors.New("no copy")
		},
		Warn: func(string, ...any) {},
	}}
	preview, err := service.Preview(ctx, state.Project{}, api.Limits{PostgresBindingsPerAppMax: 10}, false)
	if err != nil {
		t.Fatal(err)
	}
	_, problem = service.Apply(ctx, state.Project{}, preview)
	return preview, unbound, problem
}

func TestFailedStartBindings(t *testing.T) {
	start := state.ProjectReleaseStart{Apps: []state.ProjectReleaseStartApp{{AppID: "a", Slug: "api", Postgres: []state.ProjectReleaseStartPostgres{
		{SourceID: "one", DatabaseID: "db", EnvironmentKey: "ONE"}, {SourceID: "two", DatabaseID: "db", EnvironmentKey: "TWO"},
		{SourceID: "kept", DatabaseID: "db", EnvironmentKey: "KEPT", ProductionID: "kept-production"}}, Buckets: []state.ProjectReleaseStartBucket{
		{SourceID: "assets", BucketID: "bucket", Prefix: "ASSETS"}, {SourceID: "logs", BucketID: "bucket", Prefix: "LOGS", ProductionID: "kept-key"}}}}}
	quick := func(_ context.Context, source string) (string, *api.Problem) { return "new-" + source, nil }

	t.Run("revoked", func(t *testing.T) {
		store := &startStore{start: start}
		preview, unbound, problem := bindingStart(t.Context(), t, store, quick)
		if got := preview.Plan.Apps[0].PostgresBindings; !slices.Equal(got, []string{"ONE", "TWO"}) {
			t.Fatalf("planned logins = %v, want only the new ones", got)
		}
		if got := preview.Plan.Apps[0].BucketBindings; !slices.Equal(got, []string{"ASSETS"}) {
			t.Fatalf("planned bucket keys = %v, want only the new one", got)
		}
		slices.Sort(unbound)
		if problem == nil || !slices.Equal(store.discarded, []string{"new-one", "new-two"}) ||
			!slices.Equal(store.discardedKeys, []state.ProjectReleaseStartBucketKey{{BucketID: "bucket", ID: "new-assets"}}) ||
			!slices.Equal(unbound, []string{"new-assets", "new-one", "new-two"}) {
			t.Fatalf("problem %v, marked %v and %v, revoked %v", problem, store.discarded, store.discardedKeys, unbound)
		}
	})
	t.Run("another start won", func(t *testing.T) {
		_, unbound, problem := bindingStart(t.Context(), t, &startStore{start: start, discardErr: state.ErrConflict}, quick)
		if problem == nil || len(unbound) != 0 {
			t.Fatalf("problem %v, revoked %v from the active release", problem, unbound)
		}
	})
	t.Run("out of time", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			store := &startStore{start: start}
			_, unbound, problem := bindingStart(t.Context(), t, store, func(ctx context.Context, source string) (string, *api.Problem) {
				if source == "one" {
					return "new-one", nil
				}
				<-ctx.Done()
				return "", api.ErrCapacity("slow provider")
			})
			if problem == nil || !strings.Contains(problem.Detail, "2 were created and are kept") || len(store.discarded)+len(store.discardedKeys)+len(unbound) != 0 {
				t.Fatalf("problem %+v, marked %v, revoked %v", problem, store.discarded, unbound)
			}
		})
	})
}

// The scheduler is told of every copy a failed start ended, so its instances
// free their slots for the next start; a busy app does not stop the others.
func TestFailedStartRetiresCopies(t *testing.T) {
	store := &startStore{stuck: "copy-b", start: state.ProjectReleaseStart{Apps: []state.ProjectReleaseStartApp{
		{AppID: "a", SourceDeploymentID: "a"}, {AppID: "b", SourceDeploymentID: "b"}, {AppID: "c", SourceDeploymentID: "c"}}}}
	var mu sync.Mutex
	var retired []string
	service := Service{Store: store, Starts: store, Active: store, Steps: Steps{
		Admit:         func(context.Context, state.App) *api.Problem { return nil },
		NeedsApproval: func(context.Context, state.App) (bool, error) { return false, nil },
		Copy: func(_ context.Context, source state.Deployment) (state.Deployment, error) {
			return state.Deployment{ID: "copy-" + source.ID}, nil
		},
		Guard: func(context.Context, []state.ProjectReleaseMember) *api.Problem { return api.ErrCapacity("refused") },
		Retired: func(_ context.Context, member state.ProjectReleaseMember) {
			mu.Lock()
			defer mu.Unlock()
			retired = append(retired, member.AppID+" "+member.DeploymentID)
		},
		Warn: func(string, ...any) {},
	}}
	preview, err := service.Preview(t.Context(), state.Project{}, api.Limits{}, false)
	if err != nil {
		t.Fatal(err)
	}
	_, problem := service.Apply(t.Context(), state.Project{}, preview)
	slices.Sort(retired)
	if problem == nil || problem.Detail != "refused" || !slices.Equal(retired, []string{"a copy-a", "c copy-c"}) {
		t.Fatalf("problem %+v, retired %v", problem, retired)
	}
}

// A running secret sync stops a start before it changes anything; one that
// starts meanwhile is waited for, but only for a while.
func TestStartDuringASecretSyncRun(t *testing.T) {
	start := func(running bool) state.ProjectReleaseStart {
		return state.ProjectReleaseStart{Hash: "h", Apps: []state.ProjectReleaseStartApp{{AppID: "a", Slug: "api",
			Syncs: []state.ProjectReleaseStartSync{{ID: "sync-1", Source: "doppler:shop/prd", Running: running}}}}}
	}
	t.Run("before", func(t *testing.T) {
		store := &startStore{start: start(true)}
		if _, _, problem := bindingStart(t.Context(), t, store, nil); problem == nil || !strings.Contains(problem.Detail, "sync-1") || store.copies != 0 {
			t.Fatalf("problem %+v after %d copies, want a refusal that names the sync and no copy", problem, store.copies)
		}
	})
	for _, tc := range []struct {
		name          string
		runs, publish int // publications the run refuses, and how many are made
		changed, ok   bool
	}{
		{name: "ends", runs: 3, publish: 4, ok: true},
		{name: "keeps running", runs: 1000, publish: 11},
		{name: "plan changed", runs: 1000, publish: 1, changed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				store := &startStore{start: start(true)}
				if tc.changed {
					store.start.Hash = "other"
				}
				store.publish = func() error {
					if store.publishes <= tc.runs {
						return state.ErrConflict
					}
					return nil
				}
				_, err := Service{Starts: store}.publish(t.Context(), state.Project{}, Preview{Start: start(false)}, nil)
				if (err == nil) != tc.ok || store.publishes != tc.publish {
					t.Fatalf("publish = %v after %d tries, want ok %v after %d", err, store.publishes, tc.ok, tc.publish)
				}
			})
		})
	}
}
