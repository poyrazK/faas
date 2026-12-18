package apidsource

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

func TestEnqueueBuildSecretPreflight(t *testing.T) {
	t.Setenv("FAAS_STORAGE_BACKEND", "local")
	t.Setenv("FAAS_SPOOL_ROOT", t.TempDir())
	ctx := t.Context()
	store := state.NewMemStore()
	app := mustSeedApp(t, store)
	source, size := stageSource(t, t.TempDir())
	notif := &recordingNotifier{}
	p := EnqueueParams{
		AppID: app.ID, Scope: "staging", Kind: state.DeploymentKindGitHub, DeliveryID: "delivery",
		SourcePath: source, SourceBytes: size, DockerfilePath: "Dockerfile", LogSpool: t.TempDir(), Log: quietLogger(),
		DockerfileBuild: &api.DockerfileBuildOptions{
			Secrets: []api.DockerfileBuildSecret{{ID: "npm", Secret: "NPM_TOKEN"}, {ID: "npmrc", Secret: "NPM_TOKEN"}},
			SSH:     []api.DockerfileBuildSSH{{ID: "git", Secret: "GIT_KEY"}},
		},
	}
	set := func(scope, key string) {
		t.Helper()
		if err := store.UpsertAppSecretInScope(ctx, app.AccountID, app.ID, scope, key, []byte("sealed-fixture")); err != nil {
			t.Fatal(err)
		}
	}
	set(api.DefaultEnvScope, "NPM_TOKEN")
	for _, want := range []string{"NPM_TOKEN, GIT_KEY", "GIT_KEY"} {
		result, err := Enqueue(ctx, store, notif, p)
		problem := api.AsProblem(err)
		if problem == nil || problem.Status != http.StatusConflict || problem.Code != "build_secret_unavailable" ||
			!strings.Contains(problem.Detail, want) || !strings.Contains(problem.Detail, "staging") ||
			strings.Contains(problem.Detail, "sealed-fixture") || strings.Count(problem.Detail, "NPM_TOKEN") > 1 {
			t.Fatalf("unsafe or incomplete preflight error: %v", err)
		}
		if _, err := store.LatestDeployment(ctx, app.ID); !errors.Is(err, state.ErrNotFound) ||
			!result.SourceRejected || result.BuildID != "" || result.DeploymentID != "" || notif.callCount() != 0 {
			t.Fatalf("check published work: %+v, %v", result, err)
		}
		_, buildID := GitHubDeliveryIDs(p.DeliveryID, app.ID)
		if _, err := store.BuildByID(ctx, buildID); !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("unexpected build: %v", err)
		}
		set("staging", strings.Split(want, ", ")[0])
	}
	first, err := Enqueue(ctx, store, notif, p)
	if err != nil || first.BuildID == "" {
		t.Fatalf("configured retry: %+v %v", first, err)
	}
	if err := store.DeleteAppSecretInScope(ctx, app.AccountID, app.ID, "staging", "NPM_TOKEN"); err != nil {
		t.Fatal(err)
	}
	replay, err := Enqueue(ctx, store, notif, p)
	if err != nil || replay != first {
		t.Fatalf("accepted delivery was revalidated: %+v %v", replay, err)
	}
}

type interruptedDeliveryStore struct {
	MemStore       *state.MemStore
	createBuildErr error
}

func (s *interruptedDeliveryStore) CreateBuildWithID(ctx context.Context, id, deploymentID string, kind state.DeploymentKind, size int64, path string) (state.Build, error) {
	if s.createBuildErr != nil {
		return state.Build{}, s.createBuildErr
	}
	return s.MemStore.CreateBuildWithID(ctx, id, deploymentID, kind, size, path)
}

func TestDeliveryResumesAcceptedSourceAfterSecretRotation(t *testing.T) {
	t.Setenv("FAAS_STORAGE_BACKEND", "local")
	ctx := t.Context()
	mem := state.NewMemStore()
	app := mustSeedApp(t, mem)
	interrupted := errors.New("interrupted queue handoff")
	handoff := &interruptedDeliveryStore{MemStore: mem, createBuildErr: interrupted}
	store := statetest.NewMem(handoff)
	path, size := stageSource(t, t.TempDir())
	notify := &recordingNotifier{}
	admissions := 0
	p := EnqueueParams{
		AppID: app.ID, Scope: "staging", Kind: state.DeploymentKindGitHub, DeliveryID: "delivery",
		CommitSHA: strings.Repeat("a", 40), SourcePath: path, SourceBytes: size,
		DockerfilePath: "Dockerfile", LogSpool: t.TempDir(), Log: quietLogger(),
		DockerfileBuild: &api.DockerfileBuildOptions{Secrets: []api.DockerfileBuildSecret{{ID: "npm", Secret: "TOKEN"}}},
		AdmitDelivery: func(ctx context.Context, _ *EnqueueParams) (context.Context, error) {
			admissions++
			return ctx, nil
		},
	}
	if err := mem.UpsertAppSecretInScope(ctx, app.AccountID, app.ID, p.Scope, "TOKEN", []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	id, buildID := GitHubDeliveryIDs(p.DeliveryID, p.AppID)
	first, err := Enqueue(ctx, store, notify, p)
	if !errors.Is(err, interrupted) || first.DeploymentID != id || first.SourceRejected {
		t.Fatalf("partial enqueue = %+v, %v", first, err)
	}
	if err := mem.DeleteAppSecretInScope(ctx, app.AccountID, app.ID, p.Scope, "TOKEN"); err != nil {
		t.Fatal(err)
	}
	handoff.createBuildErr = nil
	p.SourcePath, p.SourceBytes = path+".missing", size+1
	changed := p
	changed.Scope = "other"
	if _, err := Enqueue(ctx, store, notify, changed); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("different scope resumed the build: %v", err)
	}
	for range 2 {
		res, err := Enqueue(ctx, store, notify, p)
		if err != nil || res.BuildID != buildID || res.DeploymentID != id {
			t.Fatalf("redelivery = %+v, %v", res, err)
		}
	}
	d, err := mem.DeploymentByID(ctx, id)
	if err != nil || d.Status != state.DeployBuilding || d.SourcePath != path || d.BuildID != buildID {
		t.Fatalf("accepted deployment = %+v, %v", d, err)
	}
	b, err := mem.BuildByID(ctx, buildID)
	if err != nil || b.SourceBytes != size || admissions != 1 || notify.callCount() != 1 {
		t.Fatalf("build = %+v, %v, admissions = %d, notifications = %d", b, err, admissions, notify.callCount())
	}
}

func TestEnqueueBuildSecretsUseEffectiveDockerfile(t *testing.T) {
	t.Setenv("FAAS_STORAGE_BACKEND", "local")
	t.Setenv("FAAS_SPOOL_ROOT", t.TempDir())
	docker := map[string]string{"Dockerfile": "FROM node:24\nCMD [\"node\", \"--version\"]\n"}
	secret := &api.DockerfileBuildOptions{Secrets: []api.DockerfileBuildSecret{{ID: "npm", Secret: "NPM_TOKEN"}}}
	for _, tc := range []struct {
		name            string
		files           map[string]string
		path            string
		saved, supplied *api.DockerfileBuildOptions
		blocked         bool
	}{
		{"inferred OCI profile", docker, "", nil, secret, true},
		{"app fallback", docker, "Dockerfile", secret, nil, true},
		{"inferred with app fallback", docker, "", secret, nil, true},
		{"explicit target replaces app options", docker, "", secret, &api.DockerfileBuildOptions{Target: "release"}, false},
		{"non-Docker source", map[string]string{"package.json": "{\"scripts\":{\"start\":\"node app.js\"}}"}, "", secret, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			store := state.NewMemStore()
			acct, err := store.CreateAccount(ctx, "docker-preflight@example.com", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			app, err := store.CreateApp(ctx, state.App{
				AccountID: acct.ID, Slug: "docker-preflight", RootDir: ".", Type: state.AppTypeApp, Status: state.AppActive,
				Manifest: state.AppManifest{DockerfileBuild: tc.saved},
			})
			if err != nil {
				t.Fatal(err)
			}
			source := writeScopeArchive(t, tc.files)
			info, err := os.Stat(source)
			if err != nil {
				t.Fatal(err)
			}
			notif := &recordingNotifier{}
			result, err := Enqueue(ctx, store, notif, EnqueueParams{
				AppID: app.ID, Scope: api.DefaultEnvScope, Kind: state.DeploymentKindTarball, SourceRoot: ".",
				SourcePath: source, SourceBytes: info.Size(), DockerfilePath: tc.path, DockerfileBuild: tc.supplied,
				LogSpool: t.TempDir(), Log: quietLogger(),
			})
			if !tc.blocked {
				if err != nil || result.BuildID == "" {
					t.Fatalf("expected accepted build: %+v, %v", result, err)
				}
				return
			}
			problem := api.AsProblem(err)
			if problem == nil || problem.Status != http.StatusConflict || problem.Code != "build_secret_unavailable" || !strings.Contains(problem.Detail, "NPM_TOKEN") {
				t.Fatalf("expected missing build secret, got %+v, %v", result, err)
			}
			if _, err := store.LatestDeployment(ctx, app.ID); !errors.Is(err, state.ErrNotFound) || notif.callCount() != 0 {
				t.Fatalf("missing secret published work: %v, %d notifications", err, notif.callCount())
			}
		})
	}
}

func TestBuildSecretProjectInheritance(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	account := mustSeedApp(t, store).AccountID
	project, err := store.CreateProject(ctx, state.Project{AccountID: account, Slug: "secret-project", ScanSource: state.ProjectScanSourceCompose})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{ProjectID: project.ID, AccountID: account, Slug: "staging"}); err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account, ProjectID: project.ID, Slug: "secret-service", WorkloadName: "api", Type: state.AppTypeApp, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetProjectEnvironmentSecret(ctx, state.ProjectEnvironmentSecret{AccountID: account, ProjectID: project.ID, EnvironmentSlug: "staging", Key: "TOKEN", Kid: "k", ValueHash: "h", Ciphertext: []byte("sealed")}, 10); err != nil {
		t.Fatal(err)
	}
	options := &api.DockerfileBuildOptions{Secrets: []api.DockerfileBuildSecret{{ID: "npm", Secret: "TOKEN"}}}
	check := func(target state.App, scope, want string) {
		t.Helper()
		got := BuildSecretChecks(ctx, store, target, scope, options)
		if len(got) != 1 || got[0].Status != want {
			t.Fatalf("want %s, got %+v", want, got)
		}
	}
	check(app, "staging", "present")
	check(app, "", "missing")
	preview := app
	preview.PreviewOfSlug = "parent"
	check(preview, "staging", "missing")
	group, err := store.CreateSecretGroup(ctx, state.SecretGroup{AccountID: account, Name: "registry"}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetSecretGroupValue(ctx, group.Name, state.SecretGroupValue{
		AccountID: account, Key: "TOKEN", Kid: "k", ValueHash: "h", Ciphertext: []byte("sealed"),
	}, 2); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.LinkSecretGroup(ctx, group.Name, state.SecretGroupLink{
		AccountID: account, Target: state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetApp, AppID: app.ID, Scope: api.DefaultEnvScope},
	}, 2); err != nil {
		t.Fatal(err)
	}
	check(app, "", "present")
	check(app, "testing", "missing")
	if err := store.UpsertAppEnvInScope(ctx, account, app.ID, "staging", "TOKEN", "plain"); err != nil {
		t.Fatal(err)
	}
	check(app, "staging", "missing")
}

type buildSecretFixture struct {
	buildSecretReader
	err error
}

func (s buildSecretFixture) ListAppSecretsInScope(context.Context, string, string, string) ([]state.AppSecret, error) {
	return []state.AppSecret{
		{Key: "PROTECTED_ALIAS_SOURCE", Ciphertext: []byte("sealed-fixture")},
		{Key: "MIGRATION", Ciphertext: []byte("sealed-fixture"), ManagedPostgresBindingID: "binding", ManagedPostgresAccess: "migration"},
		{Key: "BUILD_ONLY", Ciphertext: []byte("sealed-fixture"), SecretClass: state.SecretClassBuild},
		{Key: "SUPPRESSED", Ciphertext: []byte("sealed-fixture")},
	}, s.err
}

func (s buildSecretFixture) AppEnvironmentSecretIntent(context.Context, string, string, string) (state.AppEnvironmentSecretIntent, error) {
	return state.AppEnvironmentSecretIntent{References: map[string]string{"ALIAS": "secret:PROTECTED_ALIAS_SOURCE"}, SuppressedKeys: []string{"SUPPRESSED"}}, nil
}

func TestBuildSecretChecksRespectDeliveryAndRedactErrors(t *testing.T) {
	mem := state.NewMemStore()
	store := buildSecretFixture{buildSecretReader: mem}
	app := mustSeedApp(t, mem)
	options := &api.DockerfileBuildOptions{}
	for _, key := range []string{"ALIAS", "MIGRATION", "BUILD_ONLY", "SUPPRESSED"} {
		options.Secrets = append(options.Secrets, api.DockerfileBuildSecret{ID: strings.ToLower(key), Secret: key})
	}
	for _, fail := range []bool{false, true} {
		want := []string{"present", "not_ready", "present", "missing"}
		if fail {
			store.err = errors.New("private-database-error")
			want = []string{"unknown", "unknown", "unknown", "unknown"}
		}
		got := buildSecretChecks(t.Context(), store, app, "", options.SecretNames())
		if len(got) != len(want) {
			t.Fatalf("checks: %+v", got)
		}
		for i, status := range want {
			if got[i].Status != status || got[i].Key != options.Secrets[i].Secret {
				t.Fatalf("check %d: %+v", i, got[i])
			}
		}
		raw, err := json.Marshal(got)
		if err != nil || strings.Contains(string(raw), "sealed-fixture") || strings.Contains(string(raw), "PROTECTED_ALIAS_SOURCE") || strings.Contains(string(raw), "private-database-error") {
			t.Fatalf("unsafe checks: %s %v", raw, err)
		}
	}
}
