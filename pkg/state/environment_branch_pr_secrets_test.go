package state_test

import (
	"context"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMemEnvironmentBranchPRSecrets(t *testing.T) {
	environmentBranchPRSecrets(t, state.NewMemStore())
}

func TestPgEnvironmentBranchPRSecrets(t *testing.T) {
	s, _, _ := pgWithPool(t)
	environmentBranchPRSecrets(t, s)
}

const prSecretsTestKid = "age1qyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqs3290gq"

// ADR-20261113121342 amendment 2026-12-03b: a pull request's branch gets
// production's plain values, the app's pr-preview values over them and its
// pr-preview secrets, and no production secret (app or shared). A branch made
// by hand copies production's secrets as before.
func environmentBranchPRSecrets(t *testing.T, s contractTestStore) {
	t.Helper()
	ctx := context.Background()
	acct, project, app, limits := prSecretsFixture(t, s)
	sealed := func(scope, key, value string) {
		t.Helper()
		if err := s.UpsertAppSecretWithClassInScope(ctx, acct.ID, app.ID, scope, key, prSecretsTestKid, "aa", state.SecretClassPersistent, []byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	plain := func(scope, key, value string) {
		t.Helper()
		if err := s.UpsertAppEnvInScope(ctx, acct.ID, app.ID, scope, key, value); err != nil {
			t.Fatal(err)
		}
	}
	plain("production", "GREETING", "hello")
	plain("production", "API_BASE", "https://api.example.com")
	sealed("production", "STRIPE_KEY", "sk_live")
	sealed("production", "SESSION_SECRET", "prod-session")
	plain(api.PreviewEnvScope, "API_BASE", "https://sandbox.example.com")
	sealed(api.PreviewEnvScope, "STRIPE_KEY", "sk_test")
	if _, err := s.SetProjectEnvironmentSecret(ctx, state.ProjectEnvironmentSecret{AccountID: acct.ID, ProjectID: project.ID,
		EnvironmentSlug: "production", Key: "SHARED_TOKEN", Ciphertext: []byte("prod-shared"), Kid: prSecretsTestKid, ValueHash: "ab"}, 10); err != nil {
		t.Fatal(err)
	}

	create := func(slug string, pullRequest int) state.ProjectEnvironmentCloneResult {
		t.Helper()
		_, _, result, err := s.CreateProjectEnvironmentBranch(ctx, state.ProjectEnvironmentBranchCreate{
			AccountID: acct.ID, ProjectID: project.ID, ParentSlug: "production", Slug: slug, PullRequestNumber: pullRequest,
			ExpiresAt: time.Now().Add(time.Hour), EgressMode: state.EnvironmentBranchEgressLive,
			MaxDepth: api.EnvironmentBranchMaxDepth, MaxBranches: limits.EnvironmentBranches,
		}, limits)
		if err != nil {
			t.Fatalf("branch %s: %v", slug, err)
		}
		return result
	}

	result := create("pr-7", 7)
	if result.SecretsCopied != 1 || result.ProjectSecretsCopied != 0 {
		t.Fatalf("pull request branch copied %d secrets, %d shared; want 1 (pr-preview), 0", result.SecretsCopied, result.ProjectSecretsCopied)
	}
	if got := prSecretsValues(t, s, acct.ID, app.ID, "pr-7"); got != "API_BASE=https://sandbox.example.com GREETING=hello" {
		t.Fatalf("pull request branch values = %s; want production's with pr-preview's over them", got)
	}
	if got := prSecretsSecrets(t, s, acct.ID, app.ID, "pr-7"); got != "STRIPE_KEY=sk_test" {
		t.Fatalf("pull request branch secrets = %s; want only pr-preview's", got)
	}
	if got := prSecretsShared(t, s, acct.ID, project.ID, "pr-7"); got != "" {
		t.Fatalf("pull request branch shared secrets = %s; want none", got)
	}

	create("by-hand", 0)
	if got := prSecretsSecrets(t, s, acct.ID, app.ID, "by-hand"); got != "SESSION_SECRET=prod-session STRIPE_KEY=sk_live" {
		t.Fatalf("hand-made branch secrets = %s; want production's", got)
	}
	if got := prSecretsValues(t, s, acct.ID, app.ID, "by-hand"); got != "API_BASE=https://api.example.com GREETING=hello" {
		t.Fatalf("hand-made branch values = %s; want production's", got)
	}
	if got := prSecretsShared(t, s, acct.ID, project.ID, "by-hand"); got != "SHARED_TOKEN" {
		t.Fatalf("hand-made branch shared secrets = %s; want SHARED_TOKEN", got)
	}

}

// A project made before pr-preview was reserved may have an environment of
// that name: its values may be production configuration, so a pull request's
// branch gets none of them, and still no production secret. New environments
// cannot take the name, so the row is written directly.
func TestPgEnvironmentBranchPRSecretsBesideALegacyPreviewEnvironment(t *testing.T) {
	s, ctx, pool := pgWithPool(t)
	acct, project, app, limits := prSecretsFixture(t, s)
	if err := s.UpsertAppEnvInScope(ctx, acct.ID, app.ID, "production", "API_BASE", "https://api.example.com"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertAppSecretWithClassInScope(ctx, acct.ID, app.ID, "production", "STRIPE_KEY", prSecretsTestKid, "aa", state.SecretClassPersistent, []byte("sk_live")); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertAppEnvInScope(ctx, acct.ID, app.ID, api.PreviewEnvScope, "API_BASE", "https://staging.example.com"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertAppSecretWithClassInScope(ctx, acct.ID, app.ID, api.PreviewEnvScope, "STRIPE_KEY", prSecretsTestKid, "bb", state.SecretClassPersistent, []byte("sk_staging")); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into project_environments (account_id, project_id, slug) values ($1, $2, $3)`,
		acct.ID, project.ID, api.PreviewEnvScope); err != nil {
		t.Fatal(err)
	}
	_, _, result, err := s.CreateProjectEnvironmentBranch(ctx, state.ProjectEnvironmentBranchCreate{
		AccountID: acct.ID, ProjectID: project.ID, ParentSlug: "production", Slug: "pr-8", PullRequestNumber: 8,
		ExpiresAt: time.Now().Add(time.Hour), EgressMode: state.EnvironmentBranchEgressLive,
		MaxDepth: api.EnvironmentBranchMaxDepth, MaxBranches: limits.EnvironmentBranches,
	}, limits)
	if err != nil {
		t.Fatal(err)
	}
	if result.SecretsCopied != 0 {
		t.Fatalf("copied %d secrets; want 0", result.SecretsCopied)
	}
	if got := prSecretsSecrets(t, s, acct.ID, app.ID, "pr-8"); got != "" {
		t.Fatalf("branch secrets = %s; want none", got)
	}
	if got := prSecretsValues(t, s, acct.ID, app.ID, "pr-8"); got != "API_BASE=https://api.example.com" {
		t.Fatalf("branch values = %s; want production's alone", got)
	}
}

func prSecretsFixture(t *testing.T, s contractTestStore) (state.Account, state.Project, state.App, api.Limits) {
	t.Helper()
	ctx := context.Background()
	acct, err := s.CreateAccount(ctx, "branch-pr-secrets@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := s.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "branch-secrets"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "secrets-web", WorkloadName: "web",
		Status: state.AppActive, Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 2})
	if err != nil {
		t.Fatal(err)
	}
	deployment, err := s.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "production", Kind: state.DeploymentKindImage, ImageDigest: "sha256:secrets"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetDeploymentRootfs(ctx, deployment.ID, "/secrets.ext4", "layers/secrets.ext4", 4096); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkDeploymentLive(ctx, deployment.ID); err != nil {
		t.Fatal(err)
	}
	return acct, project, app, api.MustLimitsFor(acct.Plan)
}

func prSecretsValues(t *testing.T, s contractTestStore, accountID, appID, scope string) string {
	t.Helper()
	rows, err := s.ListAppEnvInScope(context.Background(), accountID, appID, scope)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Key+"="+row.Value)
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

func prSecretsSecrets(t *testing.T, s contractTestStore, accountID, appID, scope string) string {
	t.Helper()
	rows, err := s.ListAppSecretsInScope(context.Background(), accountID, appID, scope)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Key+"="+string(row.Ciphertext))
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

func prSecretsShared(t *testing.T, s contractTestStore, accountID, projectID, environment string) string {
	t.Helper()
	rows, err := s.ListProjectEnvironmentSecrets(context.Background(), accountID, projectID, environment)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Key)
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}
