package state_test

// adr: 20261223170000 — a project's first production release.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMemProjectReleaseStart(t *testing.T) { projectReleaseStart(t, state.NewMemStore()) }

type releaseStartFixture struct {
	store   state.Store
	starts  state.ProjectReleaseStartStore
	acct    state.Account
	project state.Project
	app     state.App
	source  state.Deployment
}

func (f releaseStartFixture) deploy(t *testing.T, scope string, dark bool) state.Deployment {
	t.Helper()
	in := state.Deployment{AppID: f.app.ID, Scope: scope, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("c", 64)}
	if dark {
		in.TrafficPercentExplicit = true
	}
	d, err := f.store.CreateDeployment(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.MarkDeploymentLive(t.Context(), d.ID); err != nil {
		t.Fatal(err)
	}
	return d
}

func (f releaseStartFixture) variable(t *testing.T, scope, key, value string) {
	t.Helper()
	if err := f.store.UpsertAppEnvInScope(t.Context(), f.acct.ID, f.app.ID, scope, key, value); err != nil {
		t.Fatal(err)
	}
}

func (f releaseStartFixture) secret(t *testing.T, scope, key, hash, sealed string) {
	t.Helper()
	if err := f.store.UpsertAppSecretWithKidAndValueHashInScope(t.Context(), f.acct.ID, f.app.ID, scope, key, "kid", hash, []byte(sealed)); err != nil {
		t.Fatal(err)
	}
}

func (f releaseStartFixture) plan(t *testing.T) state.ProjectReleaseStart {
	t.Helper()
	plan, err := f.starts.ProjectReleaseStart(t.Context(), f.acct.ID, f.project.ID)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// values returns production's variables and sealed secrets as KEY=value.
func (f releaseStartFixture) values(t *testing.T, scope string) []string {
	t.Helper()
	envs, err := f.store.ListAppEnvInScope(t.Context(), f.acct.ID, f.app.ID, scope)
	if err != nil {
		t.Fatal(err)
	}
	secrets, err := f.store.ListAppSecretsInScope(t.Context(), f.acct.ID, f.app.ID, scope)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range envs {
		out = append(out, e.Key+"="+e.Value)
	}
	for _, s := range secrets {
		out = append(out, s.Key+"="+string(s.Ciphertext))
	}
	slices.Sort(out)
	return out
}

func newReleaseStartFixture(t *testing.T, store state.Store) releaseStartFixture {
	t.Helper()
	ctx := t.Context()
	owner, err := store.CreateAccountWithPersonalOrg(ctx, state.CreateAccountWithPersonalOrgParams{Email: "release-start@example.com", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	f := releaseStartFixture{store: store, starts: store.(state.ProjectReleaseStartStore), acct: owner.Account}
	if f.project, err = store.CreateProject(ctx, state.Project{AccountID: f.acct.ID, OrgID: owner.PersonalOrg.ID, Slug: "start-shop"}); err != nil {
		t.Fatal(err)
	}
	if f.app, err = store.CreateApp(ctx, state.App{AccountID: f.acct.ID, OrgID: owner.PersonalOrg.ID, ProjectID: f.project.ID, Slug: "start-api", WorkloadName: "start-api",
		RAMMB: 256, Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}}); err != nil {
		t.Fatal(err)
	}
	f.source = f.deploy(t, "default", false)
	f.variable(t, "default", "MODE", "live")
	f.variable(t, "staging", "MODE", "test")
	f.secret(t, "default", "TOKEN", "hash-1", "sealed-1")
	return f
}

func projectReleaseStart(t *testing.T, store state.Store) {
	t.Helper()
	ctx := t.Context()
	f := newReleaseStartFixture(t, store)

	plan := f.plan(t)
	if len(plan.Apps) != 1 || plan.ActiveReleaseID != "" {
		t.Fatalf("plan = %+v", plan)
	}
	app := plan.Apps[0]
	// Plan limits count every scope: MODE twice plus its copy.
	if app.SourceDeploymentID != f.source.ID || app.ProductionServing || app.RetentionSeconds != 3600 || len(app.Connections) != 0 ||
		!slices.Equal(app.Variables, []string{"MODE"}) || !slices.Equal(app.Secrets, []string{"TOKEN"}) || app.VariableCount != 3 || app.SecretCount != 2 {
		t.Fatalf("planned app = %+v", app)
	}
	if _, err := f.starts.ProjectReleaseStart(ctx, f.project.ID, f.project.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("plan of another account's project = %v, want ErrNotFound", err)
	}

	// Production values that differ stop the copy unless replacing is asked for.
	f.variable(t, "production", "MODE", "old")
	f.variable(t, "production", "ONLY_PRODUCTION", "x")
	f.secret(t, "production", "TOKEN", "hash-0", "sealed-0")
	stale := f.plan(t)
	if stale.Hash != plan.Hash || !slices.Equal(stale.Apps[0].ChangedVariables, []string{"MODE", "ONLY_PRODUCTION"}) || !slices.Equal(stale.Apps[0].ChangedSecrets, []string{"TOKEN"}) {
		t.Fatalf("plan with other production values = %+v", stale)
	}
	if _, err := f.starts.CopyProjectReleaseStartValues(ctx, f.acct.ID, f.project.ID, stale, false); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("copy over other values = %v, want ErrConflict", err)
	}
	if got := f.values(t, "production"); !slices.Equal(got, []string{"MODE=old", "ONLY_PRODUCTION=x", "TOKEN=sealed-0"}) {
		t.Fatalf("a refused copy changed production values: %v", got)
	}
	// Replacing removes only what the confirmed plan showed.
	if _, err := f.starts.CopyProjectReleaseStartValues(ctx, f.acct.ID, f.project.ID, plan, true); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("replace values the plan did not show = %v, want ErrConflict", err)
	}
	if got := stale.Apps[0]; got.ProductionOnlyVariables != 1 || got.ProductionOnlySecrets != 0 || got.MissingValues != 0 {
		t.Fatalf("stale app = %+v", got)
	}
	want := []string{"MODE=live", "TOKEN=sealed-1"}
	copied, err := f.starts.CopyProjectReleaseStartValues(ctx, f.acct.ID, f.project.ID, stale, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.values(t, "production"); !slices.Equal(got, want) {
		t.Fatalf("production values = %v, want %v", got, want)
	}

	// A failed start removes what it copied and nothing else.
	if err := f.starts.DiscardProjectReleaseStartValues(ctx, f.acct.ID, f.project.ID, copied); err != nil {
		t.Fatal(err)
	}
	if got := f.values(t, "production"); len(got) != 0 {
		t.Fatalf("values left after a discard: %v", got)
	}
	if got := f.values(t, "default"); !slices.Equal(got, want) {
		t.Fatalf("discard changed default values: %v", got)
	}
	candidate := f.deploy(t, "production", true)
	members := []state.ProjectReleaseMember{{AppID: f.app.ID, DeploymentID: candidate.ID}}
	publish := func(hash string) (state.ProjectReleaseSet, error) {
		return f.starts.PublishFirstProjectRelease(ctx, f.acct.ID, f.project.ID, hash, 3600, members)
	}
	// Another start's cleanup removed the copied values.
	if _, err := publish(plan.Hash); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("publish without the values = %v, want ErrConflict", err)
	}
	if copied, err = f.starts.CopyProjectReleaseStartValues(ctx, f.acct.ID, f.project.ID, plan, false); err != nil {
		t.Fatal(err)
	}
	// A default value saved after the plan makes it stale.
	f.variable(t, "default", "MODE", "newer")
	for _, hash := range []string{plan.Hash, f.plan(t).Hash} {
		if _, err := publish(hash); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("publish with a missed value = %v, want ErrConflict", err)
		}
	}
	f.variable(t, "default", "MODE", "live")
	if got := f.plan(t).Hash; got != plan.Hash {
		t.Fatalf("hash = %s, want the first plan's %s", got, plan.Hash)
	}

	release, err := publish(plan.Hash)
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if len(release.Members) != 1 || release.Members[0] != members[0] {
		t.Fatalf("release members = %+v", release.Members)
	}
	if _, serving, err := store.(state.ProjectReleaseSetStore).ResolveProjectRelease(ctx, f.app.ID, "production", ""); err != nil || serving != candidate.ID {
		t.Fatalf("production serves %q %v, want %s", serving, err, candidate.ID)
	}
	// The replaced deployment serves nothing, so its workers stop, and stays
	// reachable by revision for the pin window.
	if old, err := store.DeploymentByID(ctx, f.source.ID); err != nil || old.TrafficPercent != 0 || old.Status != state.DeployLive {
		t.Fatalf("replaced deployment = %s at %d%% %v, want live at 0%%", old.Status, old.TrafficPercent, err)
	}
	if f.plan(t).ActiveReleaseID != release.ID {
		t.Fatalf("plan does not report release %s", release.ID)
	}
	for name, run := range map[string]func(context.Context) error{
		"publish": func(context.Context) error { _, err := publish(plan.Hash); return err },
		"copy": func(ctx context.Context) error {
			_, err := f.starts.CopyProjectReleaseStartValues(ctx, f.acct.ID, f.project.ID, plan, true)
			return err
		},
		"discard": func(ctx context.Context) error {
			return f.starts.DiscardProjectReleaseStartValues(ctx, f.acct.ID, f.project.ID, copied)
		},
	} {
		if err := run(ctx); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("%s after the first release = %v, want ErrConflict", name, err)
		}
	}
	if got := f.values(t, "production"); !slices.Equal(got, want) {
		t.Fatalf("release values = %v, want %v", got, want)
	}
}
