// adr: 20261205144951
package state_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

type secretValueTimeTestStore interface {
	state.ProjectEnvironmentSecretStore
	state.SecretGroupStore
	CreateAccount(context.Context, string, api.Plan) (state.Account, error)
	CreateProject(context.Context, state.Project) (state.Project, error)
	CreateProjectEnvironment(context.Context, state.ProjectEnvironment) (state.ProjectEnvironment, error)
	CreateApp(context.Context, state.App) (state.App, error)
	UpsertAppSecretWithClassInScope(ctx context.Context, accountID, appID, scope, key, kid, valueHash, secretClass string, ciphertext []byte) error
	ResealAppSecretWithKidAndValueHashInScope(ctx context.Context, accountID, appID, scope, key, kid, valueHash string, ciphertext []byte) error
	ListAppSecretsInScope(ctx context.Context, accountID, appID, scope string) ([]state.AppSecret, error)
	ListAppSecretsForAccount(ctx context.Context, accountID string, limit int, before string) ([]state.AccountAppSecret, error)
}

// A value's time moves when its value changes: not when the same value is
// set again and not when a reseal swaps the key id (ADR-20261205144951).
func TestSecretValueChangedAt(t *testing.T) {
	for _, backend := range []string{"mem", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var s secretValueTimeTestStore = state.NewMemStore()
			if backend == "postgres" {
				s = state.NewPgStore(pgtest.OpenMigrated(t))
			}
			account, err := s.CreateAccount(ctx, "value-time-"+backend+"@example.test", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			project, err := s.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "value-time"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: "staging"}); err != nil {
				t.Fatal(err)
			}
			app, err := s.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: "value-time-api",
				Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 2, Status: state.AppActive})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.CreateSecretGroup(ctx, state.SecretGroup{AccountID: account.ID, Name: "stripe-live", CreatedBy: account.ID}, 2); err != nil {
				t.Fatal(err)
			}
			kid, otherKid := newAgeRecipient(t), newAgeRecipient(t)

			kinds := []struct {
				name string
				set  func(t *testing.T, hash string)
				read func(t *testing.T) time.Time
			}{
				{"app", func(t *testing.T, hash string) {
					if err := s.UpsertAppSecretWithClassInScope(ctx, account.ID, app.ID, "default", "API_KEY", kid, hash, "", []byte("sealed-"+hash)); err != nil {
						t.Fatal(err)
					}
				}, func(t *testing.T) time.Time {
					rows, err := s.ListAppSecretsInScope(ctx, account.ID, app.ID, "default")
					if err != nil || len(rows) != 1 {
						t.Fatalf("list = %d rows, %v", len(rows), err)
					}
					page, err := s.ListAppSecretsForAccount(ctx, account.ID, 25, "")
					if err != nil || len(page) != 1 || !page[0].ValueChangedAt.Equal(rows[0].ValueChangedAt) || page[0].Managed {
						t.Fatalf("account page = %+v, %v; app list time %v", page, err, rows[0].ValueChangedAt)
					}
					return rows[0].ValueChangedAt
				}},
				{"group", func(t *testing.T, hash string) {
					v := state.SecretGroupValue{AccountID: account.ID, Key: "STRIPE_KEY", Ciphertext: []byte("sealed-" + hash), Kid: kid, ValueHash: hash}
					if _, err := s.SetSecretGroupValue(ctx, "stripe-live", v, 2); err != nil {
						t.Fatal(err)
					}
				}, func(t *testing.T) time.Time {
					rows, err := s.ListSecretGroupValues(ctx, account.ID, "stripe-live")
					if err != nil || len(rows) != 1 {
						t.Fatalf("list = %d rows, %v", len(rows), err)
					}
					return rows[0].ValueChangedAt
				}},
				{"project", func(t *testing.T, hash string) {
					v := state.ProjectEnvironmentSecret{AccountID: account.ID, ProjectID: project.ID, EnvironmentSlug: "staging",
						Key: "DATABASE_PASSWORD", Ciphertext: []byte("sealed-" + hash), Kid: kid, ValueHash: hash}
					if _, err := s.SetProjectEnvironmentSecret(ctx, v, 2); err != nil {
						t.Fatal(err)
					}
				}, func(t *testing.T) time.Time {
					rows, err := s.ListProjectEnvironmentSecrets(ctx, account.ID, project.ID, "staging")
					if err != nil || len(rows) != 1 {
						t.Fatalf("list = %d rows, %v", len(rows), err)
					}
					return rows[0].ValueChangedAt
				}},
			}
			for _, k := range kinds {
				t.Run(k.name, func(t *testing.T) {
					k.set(t, "aa01")
					first := k.read(t)
					if first.IsZero() {
						t.Fatal("a new value has no value time")
					}
					time.Sleep(20 * time.Millisecond)
					k.set(t, "aa01")
					if got := k.read(t); !got.Equal(first) {
						t.Fatalf("setting the same value moved the time %v -> %v", first, got)
					}
					time.Sleep(20 * time.Millisecond)
					k.set(t, "aa02")
					if got := k.read(t); !got.After(first) {
						t.Fatalf("a new value kept the time %v (first %v)", got, first)
					}
				})
			}

			t.Run("reseal", func(t *testing.T) {
				before := kinds[0].read(t)
				time.Sleep(20 * time.Millisecond)
				if err := s.ResealAppSecretWithKidAndValueHashInScope(ctx, account.ID, app.ID, "default", "API_KEY", otherKid, "aa02", []byte("resealed")); err != nil {
					t.Fatal(err)
				}
				if got := kinds[0].read(t); !got.Equal(before) {
					t.Fatalf("a reseal moved the time %v -> %v", before, got)
				}
			})
		})
	}
}
