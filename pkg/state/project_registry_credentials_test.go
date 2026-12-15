// adr: 20261205140000
package state_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

// A project's registry credentials round-trip per host, count toward its
// quota, stay invisible to another account, and serve the project's apps
// for the hosts an app holds no credential of its own for
// (ADR-20261205140000).
func TestProjectRegistryCredentials(t *testing.T) {
	for _, backend := range []string{"mem", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var s state.Store = state.NewMemStore()
			if backend == "postgres" {
				s = state.NewPgStore(pgtest.OpenMigrated(t))
			}
			testProjectRegistryCredentials(t, s, backend)
		})
	}
}

func testProjectRegistryCredentials(t *testing.T, s state.Store, backend string) {
	ctx := t.Context()
	creds, ok := s.(state.ProjectRegistryCredentialStore)
	if !ok {
		t.Fatalf("%T has no project registry credentials", s)
	}
	account, err := s.CreateAccount(ctx, "project-registry-"+backend+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := s.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "shop-api", RAMMB: 128, MaxConcurrency: 1, ProjectID: project.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := state.RegistryCredentialForApp(ctx, s, app, "ghcr.io"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("no credential anywhere = %v, want ErrNotFound", err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(creds.UpsertProjectRegistryCredential(ctx, account.ID, project.ID, "ghcr.io", "bot", []byte("sealed-1")))
	must(creds.UpsertProjectRegistryCredential(ctx, account.ID, project.ID, "ghcr.io", "bot2", []byte("sealed-2")))
	must(creds.UpsertProjectRegistryCredential(ctx, account.ID, project.ID, "registry.example.com", "ci", []byte("sealed-3")))
	if n, exists, err := creds.ProjectRegistryCredentialQuota(ctx, account.ID, project.ID, "ghcr.io"); err != nil || n != 2 || !exists {
		t.Fatalf("quota = %d %v %v, want 2 true", n, exists, err)
	}
	row, err := creds.GetProjectRegistryCredential(ctx, account.ID, project.ID, "ghcr.io")
	if err != nil || row.Username != "bot2" || string(row.PasswordEncrypted) != "sealed-2" {
		t.Fatalf("replaced credential = %+v %v", row, err)
	}

	cred, source, err := state.RegistryCredentialForApp(ctx, s, app, "ghcr.io")
	if err != nil || source != state.RegistryCredentialProject || cred.Username != "bot2" || cred.AppID != app.ID {
		t.Fatalf("project fallback = %+v %v %v", cred, source, err)
	}
	must(s.UpsertAppRegistryCredential(ctx, account.ID, app.ID, "ghcr.io", "own", []byte("sealed-app")))
	if cred, source, err = state.RegistryCredentialForApp(ctx, s, app, "ghcr.io"); err != nil || source != state.RegistryCredentialApp || cred.Username != "own" {
		t.Fatalf("app credential should win = %+v %v %v", cred, source, err)
	}
	all, err := state.RegistryCredentialsForApp(ctx, s, app)
	if err != nil || len(all) != 2 || all[0].Username != "own" || all[1].Registry != "registry.example.com" {
		t.Fatalf("merged credentials = %+v %v", all, err)
	}
	must(state.MarkRegistryCredentialUsed(ctx, s, app, "registry.example.com", state.RegistryCredentialProject))
	if row, err := creds.GetProjectRegistryCredential(ctx, account.ID, project.ID, "registry.example.com"); err != nil || row.LastUsedAt == nil {
		t.Fatalf("last used not recorded = %+v %v", row, err)
	}

	other := uuid.NewString()
	if err := creds.UpsertProjectRegistryCredential(ctx, other, project.ID, "ghcr.io", "x", []byte("y")); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("another account wrote a credential: %v", err)
	}
	if _, err := creds.GetProjectRegistryCredential(ctx, other, project.ID, "ghcr.io"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("another account read a credential: %v", err)
	}
	if rows, err := creds.ListProjectRegistryCredentials(ctx, other, project.ID); err != nil || len(rows) != 0 {
		t.Fatalf("another account listed %v %v", rows, err)
	}
	must(creds.DeleteProjectRegistryCredential(ctx, account.ID, project.ID, "ghcr.io"))
	if err := creds.DeleteProjectRegistryCredential(ctx, account.ID, project.ID, "ghcr.io"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("second delete = %v", err)
	}
}
