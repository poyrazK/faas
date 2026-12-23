// adr: 20261128195037
package state_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

// A per-key purge of a shared project secret destroys that key's retained
// earlier values only, keeps its live value, and reaches a key already unset
// (ADR-20261128195037, amendment 2026-12-15).
func TestProjectEnvironmentSecretVersionPurge(t *testing.T) {
	type store interface {
		projectSecretTestStore
		state.ProjectEnvironmentSecretVersionStore
	}
	for _, backend := range []string{"mem", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var s store = state.NewMemStore()
			if backend == "postgres" {
				s = state.NewPgStore(pgtest.OpenMigrated(t))
			}
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			account, err := s.CreateAccount(ctx, "secret-purge-"+backend+"@example.test", api.PlanPro)
			check(err)
			other, err := s.CreateAccount(ctx, "secret-purge-other-"+backend+"@example.test", api.PlanPro)
			check(err)
			project, err := s.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "secret-purge"})
			check(err)
			_, err = s.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: "staging"})
			check(err)
			kid := newAgeRecipient(t)
			set := func(key, hash string) {
				t.Helper()
				_, err := s.SetProjectEnvironmentSecret(ctx, state.ProjectEnvironmentSecret{AccountID: account.ID, ProjectID: project.ID,
					EnvironmentSlug: "staging", Key: key, Ciphertext: []byte("sealed-" + hash), Kid: kid, ValueHash: hash}, 10)
				check(err)
			}
			purge := func(accountID, key string) int64 {
				t.Helper()
				n, err := s.PurgeProjectEnvironmentSecretVersions(ctx, accountID, project.ID, "staging", key)
				if accountID == account.ID {
					check(err)
				}
				return n
			}

			set("LEAKED", "aa01")
			set("LEAKED", "aa02")
			set("LEAKED", "aa03")
			set("OTHER", "bb01")
			set("OTHER", "bb02")

			if n := purge(other.ID, "LEAKED"); n != 0 {
				t.Fatalf("another account purged %d versions", n)
			}
			if n := purge(account.ID, "LEAKED"); n != 2 {
				t.Fatalf("purge LEAKED = %d, want 2", n)
			}
			if n := purge(account.ID, "LEAKED"); n != 0 {
				t.Fatalf("second purge = %d, want 0", n)
			}
			if n := purge(account.ID, "OTHER"); n != 1 {
				t.Fatalf("purge OTHER = %d, want 1 (the LEAKED purge must not reach it)", n)
			}
			live, err := s.ListProjectEnvironmentSecrets(ctx, account.ID, project.ID, "staging")
			check(err)
			if len(live) != 2 || live[0].Key != "LEAKED" || live[0].ValueHash != "aa03" {
				t.Fatalf("live values after purge = %+v", live)
			}

			check(s.DeleteProjectEnvironmentSecret(ctx, account.ID, project.ID, "staging", "LEAKED"))
			if n := purge(account.ID, "LEAKED"); n != 1 {
				t.Fatalf("purge after unset = %d, want 1", n)
			}
		})
	}
}
