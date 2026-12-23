// adr: 20261205144951
package state_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type secretValueAgeStore interface {
	state.SecretRotationPolicyStore
	state.SecretGroupStore
	state.ProjectEnvironmentSecretStore
	CreateAccount(context.Context, string, api.Plan) (state.Account, error)
	CreateProject(context.Context, state.Project) (state.Project, error)
	CreateProjectEnvironment(context.Context, state.ProjectEnvironment) (state.ProjectEnvironment, error)
	DeleteProjectEnvironment(context.Context, string, string, string) error
	CreateApp(context.Context, state.App) (state.App, error)
	UpsertAppSecretWithClassInScope(context.Context, string, string, string, string, string, string, string, []byte) error
	ListAllAppSecrets(context.Context, string, string) ([]state.AppSecret, error)
}

func secretValueAgeBackends(t *testing.T, run func(t *testing.T, s secretValueAgeStore, pg bool)) {
	for _, backend := range []string{"mem", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			if backend == "mem" {
				run(t, state.NewMemStore(), false)
				return
			}
			run(t, state.NewPgStore(pgtest.OpenMigrated(t)), true)
		})
	}
}

// A value that comes back (an undo, a rollback, re-entering an old value)
// keeps the time it was first set, so restoring an old credential never
// reads as a rotation.
func TestSecretValueAgeSurvivesRestore(t *testing.T) {
	secretValueAgeBackends(t, func(t *testing.T, s secretValueAgeStore, pg bool) {
		ctx := t.Context()
		account, err := s.CreateAccount(ctx, "value-age@example.test", api.PlanPro)
		if err != nil {
			t.Fatal(err)
		}
		identity, err := agekey.GenerateClassicIdentity()
		if err != nil {
			t.Fatal(err)
		}
		kid := identity.Recipient().String()

		app, err := s.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "value-age", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1, Status: state.AppActive})
		if err != nil {
			t.Fatal(err)
		}
		appAge := func() time.Time {
			t.Helper()
			rows, err := s.ListAllAppSecrets(ctx, account.ID, app.ID)
			if err != nil || len(rows) != 1 {
				t.Fatalf("app secrets = %v, %v", rows, err)
			}
			return rows[0].ValueChangedAt
		}
		setApp := func(hash, ciphertext string) {
			t.Helper()
			if err := s.UpsertAppSecretWithClassInScope(ctx, account.ID, app.ID, "default", "STRIPE_KEY", kid, hash, "", []byte(ciphertext)); err != nil {
				t.Fatal(err)
			}
		}
		setApp("aaaaaaaaaaaaaaaa", "sealed-old")
		first := appAge()
		time.Sleep(5 * time.Millisecond)
		setApp("bbbbbbbbbbbbbbbb", "sealed-new")
		if rotated := appAge(); !rotated.After(first) {
			t.Fatalf("a new value kept its age: %v, first %v", rotated, first)
		}
		setApp("aaaaaaaaaaaaaaaa", "sealed-old")
		if restored := appAge(); !restored.Equal(first) {
			t.Fatalf("restored app value age = %v, want the original %v", restored, first)
		}

		group, err := s.CreateSecretGroup(ctx, state.SecretGroup{AccountID: account.ID, Name: "value-age", CreatedBy: account.ID}, 5)
		if err != nil {
			t.Fatal(err)
		}
		setGroup := func(hash, ciphertext string) time.Time {
			t.Helper()
			if _, err := s.SetSecretGroupValue(ctx, group.Name, state.SecretGroupValue{AccountID: account.ID, Key: "WEBHOOK",
				Ciphertext: []byte(ciphertext), Kid: kid, ValueHash: hash}, 10); err != nil {
				t.Fatal(err)
			}
			values, err := s.ListSecretGroupValues(ctx, account.ID, group.Name)
			if err != nil || len(values) != 1 {
				t.Fatalf("group values = %v, %v", values, err)
			}
			return values[0].ValueChangedAt
		}
		groupFirst := setGroup("cccccccccccccccc", "sealed-a")
		time.Sleep(5 * time.Millisecond)
		if rotated := setGroup("dddddddddddddddd", "sealed-b"); !rotated.After(groupFirst) {
			t.Fatalf("a new group value kept its age: %v, first %v", rotated, groupFirst)
		}
		if restored := setGroup("cccccccccccccccc", "sealed-a"); !restored.Equal(groupFirst) {
			t.Fatalf("restored group value age = %v, want the original %v", restored, groupFirst)
		}

		project, err := s.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "value-age"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: "production"}); err != nil && !errors.Is(err, state.ErrConflict) {
			t.Fatal(err)
		}
		setShared := func(hash, ciphertext string) time.Time {
			t.Helper()
			if _, err := s.SetProjectEnvironmentSecret(ctx, state.ProjectEnvironmentSecret{AccountID: account.ID, ProjectID: project.ID,
				EnvironmentSlug: "production", Key: "DB_PASSWORD", Ciphertext: []byte(ciphertext), Kid: kid, ValueHash: hash}, 10); err != nil {
				t.Fatal(err)
			}
			rows, err := s.ListProjectEnvironmentSecrets(ctx, account.ID, project.ID, "production")
			if err != nil || len(rows) != 1 {
				t.Fatalf("shared secrets = %v, %v", rows, err)
			}
			return rows[0].ValueChangedAt
		}
		sharedFirst := setShared("ffffffffffffffff", "sealed-x")
		time.Sleep(5 * time.Millisecond)
		if rotated := setShared("1111111111111111", "sealed-y"); !rotated.After(sharedFirst) {
			t.Fatalf("a new shared value kept its age: %v, first %v", rotated, sharedFirst)
		}
		if restored := setShared("ffffffffffffffff", "sealed-x"); !restored.Equal(sharedFirst) {
			t.Fatalf("restored shared value age = %v, want the original %v", restored, sharedFirst)
		}
	})
}

// Copying an environment's shared secrets keeps each value's age.
func TestProjectEnvironmentSecretCopyKeepsAge(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	s := state.NewPgStore(pool)
	ctx := t.Context()
	account, err := s.CreateAccount(ctx, "copy-age@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := s.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "copy-age"})
	if err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"production", "staging"} {
		if _, err := s.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: slug}); err != nil && !errors.Is(err, state.ErrConflict) {
			t.Fatal(err)
		}
	}
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetProjectEnvironmentSecret(ctx, state.ProjectEnvironmentSecret{AccountID: account.ID, ProjectID: project.ID,
		EnvironmentSlug: "production", Key: "DB_PASSWORD", Ciphertext: []byte("sealed"), Kid: identity.Recipient().String(), ValueHash: "eeeeeeeeeeeeeeee"}, 10); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-200 * 24 * time.Hour).UTC().Truncate(time.Microsecond)
	if _, err := pool.Exec(ctx, "UPDATE project_environment_secrets SET value_changed_at=$1 WHERE project_id=$2", old, project.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlc.New().CopyProjectEnvironmentSecrets(ctx, pool, sqlc.CopyProjectEnvironmentSecretsParams{
		AccountID: pgtype.UUID{Bytes: uuid.MustParse(account.ID), Valid: true}, ProjectID: pgtype.UUID{Bytes: uuid.MustParse(project.ID), Valid: true}, SourceSlug: "production", TargetSlug: "staging"}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListProjectEnvironmentSecrets(ctx, account.ID, project.ID, "staging")
	if err != nil || len(rows) != 1 {
		t.Fatalf("staging secrets = %v, %v", rows, err)
	}
	if !rows[0].ValueChangedAt.Equal(old) {
		t.Fatalf("copied value age = %v, want the source's %v", rows[0].ValueChangedAt, old)
	}
}

// A deleted environment takes the policies of its shared keys and of its
// project's app keys in its scope; a later environment of the same slug
// starts without them.
func TestSecretRotationPoliciesFollowEnvironmentDeletion(t *testing.T) {
	secretValueAgeBackends(t, func(t *testing.T, s secretValueAgeStore, _ bool) {
		ctx := t.Context()
		account, err := s.CreateAccount(ctx, "env-delete@example.test", api.PlanPro)
		if err != nil {
			t.Fatal(err)
		}
		project, err := s.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "env-delete"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: "staging"}); err != nil {
			t.Fatal(err)
		}
		app, err := s.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: "env-delete-api", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1, Status: state.AppActive})
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range []state.SecretRotationPolicy{
			{TargetKind: state.SecretRotationTargetProjectEnvironment, TargetID: project.ID, Scope: "staging", Key: "DB_PASSWORD", EveryDays: 30},
			{TargetKind: state.SecretRotationTargetApp, TargetID: app.ID, Scope: "staging", Key: "STRIPE_KEY", EveryDays: 30},
			{TargetKind: state.SecretRotationTargetApp, TargetID: app.ID, Scope: "default", Key: "STRIPE_KEY", EveryDays: 30},
		} {
			p.AccountID = account.ID
			if _, err := s.SetSecretRotationPolicy(ctx, p, 10); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.DeleteProjectEnvironment(ctx, account.ID, project.ID, "staging"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: "staging"}); err != nil {
			t.Fatal(err)
		}
		list, err := s.ListSecretRotationPolicies(ctx, account.ID)
		if err != nil || len(list) != 1 || list[0].Scope != "default" {
			t.Fatalf("policies after the environment's deletion = %+v, %v; want only the default-scope app policy", list, err)
		}
	})
}
