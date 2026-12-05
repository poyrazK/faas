// adr: 20261205144951
package secretrotation_test

import (
	"errors"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/secretrotation"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestEvaluateAndForApp(t *testing.T) {
	ctx, s := t.Context(), state.NewMemStore()
	account, err := s.CreateAccount(ctx, "rotation-report@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := s.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	for _, env := range []string{"production", "staging"} {
		if _, err := s.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: env}); err != nil && !errors.Is(err, state.ErrConflict) {
			t.Fatal(err)
		}
	}
	app, err := s.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: "api",
		Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 2, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	kid := identity.Recipient().String()
	for _, key := range []string{"STRIPE_KEY", "SENTRY_DSN"} {
		if err := s.UpsertAppSecretWithClassInScope(ctx, account.ID, app.ID, "default", key, kid, "h-"+key, "", []byte("sealed")); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.UpsertAppSecretWithClassInScope(ctx, account.ID, app.ID, "staging", "STAGING_ONLY", kid, "h-staging", "", []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	if err := s.PutManagedPostgresSecret(ctx, state.AppSecret{AccountID: account.ID, AppID: app.ID, Scope: "default", Key: "DATABASE_URL",
		Ciphertext: []byte("sealed"), ManagedPostgresBindingID: "binding", ManagedPostgresAccess: "read_write",
		ManagedCredentialRef: "credential", ManagedCredentialGeneration: 1}); err != nil {
		t.Fatal(err)
	}
	group, err := s.CreateSecretGroup(ctx, state.SecretGroup{AccountID: account.ID, Name: "stripe-live", CreatedBy: account.ID}, 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetSecretGroupValue(ctx, group.Name, state.SecretGroupValue{AccountID: account.ID, Key: "WEBHOOK_SECRET",
		Ciphertext: []byte("sealed"), Kid: kid, ValueHash: "h-webhook"}, 10); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.LinkSecretGroup(ctx, group.Name, state.SecretGroupLink{AccountID: account.ID, CreatedBy: account.ID,
		Target: state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetApp, AppID: app.ID, Scope: "default"}}, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetProjectEnvironmentSecret(ctx, state.ProjectEnvironmentSecret{AccountID: account.ID, ProjectID: project.ID,
		EnvironmentSlug: "production", Key: "DB_PASSWORD", Ciphertext: []byte("sealed"), Kid: kid, ValueHash: "h-db"}, 10); err != nil {
		t.Fatal(err)
	}

	start := time.Now().UTC()
	if items, err := secretrotation.Evaluate(ctx, s, account.ID, start, nil); err != nil || len(items) != 0 {
		t.Fatalf("no policies: %+v, %v", items, err)
	}
	for _, p := range []state.SecretRotationPolicy{
		{TargetKind: state.SecretRotationTargetApp, TargetID: app.ID, Scope: "default", Key: "STRIPE_KEY", EveryDays: 30},
		{TargetKind: state.SecretRotationTargetGroup, TargetID: group.ID, Key: "WEBHOOK_SECRET", EveryDays: 90},
	} {
		p.AccountID = account.ID
		if _, err := s.SetSecretRotationPolicy(ctx, p, 10); err != nil {
			t.Fatal(err)
		}
	}
	// Key policies only: keys without one are not reported.
	items, err := secretrotation.Evaluate(ctx, s, account.ID, start.Add(40*24*time.Hour), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := summarize(items); got != "app api/default STRIPE_KEY overdue 10 key; group stripe-live WEBHOOK_SECRET ok 0 key" {
		t.Fatalf("key policies at day 40 = %s", got)
	}

	if _, err := s.SetSecretRotationPolicy(ctx, state.SecretRotationPolicy{AccountID: account.ID, TargetKind: state.SecretRotationTargetDefault, EveryDays: 200}, 10); err != nil {
		t.Fatal(err)
	}
	items, err = secretrotation.Evaluate(ctx, s, account.ID, start.Add(85*24*time.Hour), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "app api/default STRIPE_KEY overdue 55 key; group stripe-live WEBHOOK_SECRET due_soon 0 key; " +
		"app api/default SENTRY_DSN ok 0 default; app api/staging STAGING_ONLY ok 0 default; project_environment shop/production DB_PASSWORD ok 0 default"
	if got := summarize(items); got != want {
		t.Fatalf("with default at day 85 =\n%s\nwant\n%s", got, want)
	}

	// The app in production reads its default-scope keys, the group linked to
	// that scope and the production environment's keys.
	forApp, err := secretrotation.ForApp(ctx, s, app, "production", items)
	if err != nil {
		t.Fatal(err)
	}
	want = "app api/default STRIPE_KEY overdue 55 key; group stripe-live WEBHOOK_SECRET due_soon 0 key; " +
		"app api/default SENTRY_DSN ok 0 default; project_environment shop/production DB_PASSWORD ok 0 default"
	if got := summarize(forApp); got != want {
		t.Fatalf("for app in production =\n%s\nwant\n%s", got, want)
	}
	forStaging, err := secretrotation.ForApp(ctx, s, app, "staging", items)
	if err != nil {
		t.Fatal(err)
	}
	if got := summarize(forStaging); got != "app api/staging STAGING_ONLY ok 0 default" {
		t.Fatalf("for app in staging = %s", got)
	}

	// EvaluateApp reads only what the app reads and agrees with ForApp.
	for _, scope := range []string{"production", "staging"} {
		at := start.Add(85 * 24 * time.Hour)
		all, err := secretrotation.Evaluate(ctx, s, account.ID, at, nil)
		if err != nil {
			t.Fatal(err)
		}
		want, err := secretrotation.ForApp(ctx, s, app, scope, all)
		if err != nil {
			t.Fatal(err)
		}
		got, err := secretrotation.EvaluateApp(ctx, s, app, scope, at)
		if err != nil {
			t.Fatal(err)
		}
		if summarize(got) != summarize(want) {
			t.Fatalf("EvaluateApp(%s) =\n%s\nwant\n%s", scope, summarize(got), summarize(want))
		}
	}
}

// Every app secret is reported however many pages it spans, and secrets of a
// deleted app are not.
func TestEvaluatePagesAndSkipsDeletedApps(t *testing.T) {
	ctx, s := t.Context(), state.NewMemStore()
	account, err := s.CreateAccount(ctx, "rotation-pages@example.test", api.PlanScale)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	kid := identity.Recipient().String()
	app, err := s.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "big", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	// Two scopes of 70 keys each: the first page ends inside the
	// lexically smaller scope.
	for _, scope := range []string{"default", "staging"} {
		for i := range 70 {
			key := "KEY_" + strconv.Itoa(100+i)
			if err := s.UpsertAppSecretWithClassInScope(ctx, account.ID, app.ID, scope, key, kid, "", "", []byte("sealed-"+scope+key)); err != nil {
				t.Fatal(err)
			}
		}
	}
	gone, err := s.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "gone", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertAppSecretWithClassInScope(ctx, account.ID, gone.ID, "default", "OLD_KEY", kid, "", "", []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetSecretRotationPolicy(ctx, state.SecretRotationPolicy{AccountID: account.ID, TargetKind: state.SecretRotationTargetDefault, EveryDays: 30}, 10); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteApp(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}
	items, err := secretrotation.Evaluate(ctx, s, account.ID, time.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 140 {
		t.Fatalf("reported %d keys, want 140", len(items))
	}
	for _, item := range items {
		if item.App != "big" {
			t.Fatalf("reported a key of a deleted app: %+v", item)
		}
	}
}

// summarize renders items in report order, ties broken by target for a
// stable comparison.
func summarize(items []api.SecretRotationItem) string {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].DueAt[:10] != items[j].DueAt[:10] {
			return items[i].DueAt < items[j].DueAt
		}
		return target(items[i]) < target(items[j])
	})
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, strings.Join([]string{item.Kind, target(item), item.Key, item.Status, strconv.Itoa(item.OverdueDays), item.PolicySource}, " "))
	}
	return strings.Join(out, "; ")
}

func target(item api.SecretRotationItem) string {
	switch {
	case item.Group != "":
		return item.Group
	case item.Project != "":
		return item.Project + "/" + item.Environment
	}
	return item.App + "/" + item.Scope
}
