package previewconfig_test

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/previewconfig"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261113121342 amendment 2026-12-03b: a pull request's branch scope
// gets the app's pr-preview values and secrets on each build, so a change
// made after the branch reaches it; it removes nothing and never copies a
// production value.
func TestSyncBranchGivesAPullRequestBranchThePreviewScope(t *testing.T) {
	f := newPreviewFixture(t)
	ctx := t.Context()
	app := f.parent
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(f.store.UpsertAppEnvInScope(ctx, app.AccountID, app.ID, api.DefaultEnvScope, "API_BASE", "https://api.example.com"))
	must(f.store.UpsertAppSecretWithClassInScope(ctx, app.AccountID, app.ID, api.DefaultEnvScope, "STRIPE_KEY", "kid", "aa", state.SecretClassPersistent, []byte("sk_live")))
	must(f.store.UpsertAppEnvInScope(ctx, app.AccountID, app.ID, api.PreviewEnvScope, "API_BASE", "https://sandbox.example.com"))
	must(f.store.UpsertAppSecretWithClassInScope(ctx, app.AccountID, app.ID, api.PreviewEnvScope, "STRIPE_KEY", "kid", "bb", state.SecretClassPersistent, []byte("sk_test")))
	must(f.store.UpsertAppEnvInScope(ctx, app.AccountID, app.ID, "pr-7", "KEPT", "yes"))

	result, err := previewconfig.SyncBranch(ctx, f.store, app, "pr-7")
	if err != nil || result.Values != 1 || result.Secrets != 1 || result.Skipped {
		t.Fatalf("sync = %+v, %v; want 1 value and 1 secret", result, err)
	}
	values, err := f.store.ListAppEnvInScope(ctx, app.AccountID, app.ID, "pr-7")
	must(err)
	got := map[string]string{}
	for _, row := range values {
		got[row.Key] = row.Value
	}
	if len(got) != 2 || got["API_BASE"] != "https://sandbox.example.com" || got["KEPT"] != "yes" {
		t.Fatalf("branch values = %v; want pr-preview's API_BASE and the kept value", got)
	}
	secrets, err := f.store.ListAppSecretsInScope(ctx, app.AccountID, app.ID, "pr-7")
	must(err)
	if len(secrets) != 1 || string(secrets[0].Ciphertext) != "sk_test" {
		t.Fatalf("branch secrets = %+v; want only pr-preview's STRIPE_KEY", secrets)
	}
	// An unchanged scope writes nothing on the next build.
	if again, err := previewconfig.SyncBranch(ctx, f.store, app, "pr-7"); err != nil || again.Changed() {
		t.Fatalf("second sync = %+v, %v; want no change", again, err)
	}
	for _, scope := range []string{"", api.DefaultEnvScope, api.PreviewEnvScope, "production"} {
		if _, err := previewconfig.SyncBranch(ctx, f.store, app, scope); !errors.Is(err, previewconfig.ErrNotPreview) {
			t.Fatalf("sync into %q = %v; want ErrNotPreview", scope, err)
		}
	}
	if _, err := previewconfig.SyncBranch(ctx, f.store, f.preview, "pr-7"); !errors.Is(err, previewconfig.ErrNotPreview) {
		t.Fatalf("sync of a preview app = %v; want ErrNotPreview", err)
	}
}
