// adr: 20261205144951
package state_test

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

type secretRotationTestStore interface {
	state.SecretRotationPolicyStore
	state.SecretRotationPolicyOwnerLister
	state.SecretGroupStore
	CreateAccount(context.Context, string, api.Plan) (state.Account, error)
	CreateProject(context.Context, state.Project) (state.Project, error)
	DeleteProject(context.Context, string) error
	CreateApp(context.Context, state.App) (state.App, error)
}

func TestSecretRotationPolicies(t *testing.T) {
	for _, backend := range []string{"mem", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var s secretRotationTestStore = state.NewMemStore()
			if backend == "postgres" {
				s = state.NewPgStore(pgtest.OpenMigrated(t))
			}
			account, err := s.CreateAccount(ctx, "rotation-"+backend+"@example.test", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			other, err := s.CreateAccount(ctx, "rotation-other-"+backend+"@example.test", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			project, err := s.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "rotation"})
			if err != nil {
				t.Fatal(err)
			}
			app, err := s.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "rotation-api",
				Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 2, Status: state.AppActive})
			if err != nil {
				t.Fatal(err)
			}
			group, err := s.CreateSecretGroup(ctx, state.SecretGroup{AccountID: account.ID, Name: "stripe-live", CreatedBy: account.ID}, 5)
			if err != nil {
				t.Fatal(err)
			}

			set := func(p state.SecretRotationPolicy, max int) (state.SecretRotationPolicy, error) {
				t.Helper()
				p.AccountID = account.ID
				return s.SetSecretRotationPolicy(ctx, p, max)
			}
			appPolicy := state.SecretRotationPolicy{TargetKind: state.SecretRotationTargetApp, TargetID: app.ID, Scope: "default", Key: "STRIPE_KEY", EveryDays: 90}
			groupPolicy := state.SecretRotationPolicy{TargetKind: state.SecretRotationTargetGroup, TargetID: group.ID, Key: "STRIPE_KEY", EveryDays: 30}
			envPolicy := state.SecretRotationPolicy{TargetKind: state.SecretRotationTargetProjectEnvironment, TargetID: project.ID, Scope: "production", Key: "DB_PASSWORD", EveryDays: 60}
			defaultPolicy := state.SecretRotationPolicy{TargetKind: state.SecretRotationTargetDefault, EveryDays: 180}
			for _, p := range []state.SecretRotationPolicy{appPolicy, groupPolicy, envPolicy, defaultPolicy} {
				if _, err := set(p, 4); err != nil {
					t.Fatalf("set %s: %v", p.TargetKind, err)
				}
			}
			// Replacing one is no new policy, so the limit does not apply.
			appPolicy.EveryDays = 45
			if got, err := set(appPolicy, 4); err != nil || got.EveryDays != 45 {
				t.Fatalf("replace = %+v, %v; want every 45", got, err)
			}
			if _, err := set(state.SecretRotationPolicy{TargetKind: state.SecretRotationTargetApp, TargetID: app.ID, Scope: "default", Key: "OTHER", EveryDays: 7}, 4); !errors.Is(err, state.ErrSecretRotationPolicyLimit) {
				t.Fatalf("fifth policy err = %v, want limit", err)
			}
			for name, bad := range map[string]state.SecretRotationPolicy{
				"default with key":   {TargetKind: state.SecretRotationTargetDefault, Key: "X", EveryDays: 1},
				"group with scope":   {TargetKind: state.SecretRotationTargetGroup, TargetID: group.ID, Scope: "x", Key: "X", EveryDays: 1},
				"app without target": {TargetKind: state.SecretRotationTargetApp, Scope: "default", Key: "X", EveryDays: 1},
				"bad key":            {TargetKind: state.SecretRotationTargetApp, TargetID: app.ID, Scope: "default", Key: "1X", EveryDays: 1},
				"zero days":          {TargetKind: state.SecretRotationTargetDefault},
				"too many days":      {TargetKind: state.SecretRotationTargetDefault, EveryDays: 3651},
			} {
				if _, err := set(bad, 100); !errors.Is(err, state.ErrInvalidArgument) {
					t.Errorf("%s: err = %v, want invalid argument", name, err)
				}
			}

			list, err := s.ListSecretRotationPolicies(ctx, account.ID)
			if err != nil {
				t.Fatal(err)
			}
			kinds := []string{}
			for _, p := range list {
				kinds = append(kinds, p.TargetKind)
			}
			if want := []string{"app", "default", "group", "project_environment"}; len(kinds) != 4 || kinds[0] != want[0] || kinds[1] != want[1] || kinds[2] != want[2] || kinds[3] != want[3] {
				t.Fatalf("kinds = %v, want %v", kinds, want)
			}
			if list[0].EveryDays != 45 {
				t.Fatalf("app policy every = %d, want 45", list[0].EveryDays)
			}
			if others, err := s.ListSecretRotationPolicies(ctx, other.ID); err != nil || len(others) != 0 {
				t.Fatalf("other owner sees %v, %v", others, err)
			}
			// The digest pages owners with a policy; other has none.
			if owners, err := s.ListSecretRotationPolicyOwners(ctx, "", 10); err != nil || len(owners) != 1 || owners[0] != account.ID {
				t.Fatalf("owners = %v, %v; want only %s", owners, err, account.ID)
			}
			if owners, err := s.ListSecretRotationPolicyOwners(ctx, account.ID, 10); err != nil || len(owners) != 0 {
				t.Fatalf("owners after the last = %v, %v", owners, err)
			}

			// A deleted group or project takes its policies with it.
			if err := s.DeleteSecretGroup(ctx, account.ID, group.Name); err != nil {
				t.Fatal(err)
			}
			if err := s.DeleteProject(ctx, project.ID); err != nil {
				t.Fatal(err)
			}
			if list, err = s.ListSecretRotationPolicies(ctx, account.ID); err != nil || len(list) != 2 {
				t.Fatalf("after target deletes: %+v, %v; want app and default", list, err)
			}

			defaultPolicy.AccountID = account.ID
			if err := s.DeleteSecretRotationPolicy(ctx, defaultPolicy); err != nil {
				t.Fatal(err)
			}
			if err := s.DeleteSecretRotationPolicy(ctx, defaultPolicy); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("second delete err = %v, want not found", err)
			}
		})
	}
}
