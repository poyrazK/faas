//go:build !no_pg

// adr: 20261130214124
package state_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgSecretGroupLinks(t *testing.T) {
	store, _, _ := pgWithPool(t)
	testSecretGroupLinks(t, store)
}

// A link, a new group key and a value change each stamp the runtime scopes
// the group reaches, so running instances see a configuration change.
func TestPgSecretGroupLinkStampsRuntimeChange(t *testing.T) {
	store, ctx, pool := pgWithPool(t)
	f := seedRuntimeAppEnv(t, store)
	kid := newAgeRecipient(t)
	stamped := func(scope string) time.Time {
		t.Helper()
		var at time.Time
		if err := pool.QueryRow(ctx, `SELECT coalesce(max(changed_at), 'epoch') FROM app_runtime_config_scope_changes WHERE app_id=$1 AND scope=$2`,
			f.app.ID, scope).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	if _, err := store.CreateSecretGroup(ctx, state.SecretGroup{AccountID: f.account.ID, Name: "shared"}, 10); err != nil {
		t.Fatal(err)
	}
	before := stamped("stage")
	if _, _, err := store.LinkSecretGroup(ctx, "shared", state.SecretGroupLink{AccountID: f.account.ID,
		Target: state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetEnvironment, ProjectID: f.project.ID, EnvironmentSlug: "stage"}}, 10); err != nil {
		t.Fatal(err)
	}
	linked := stamped("stage")
	if !linked.After(before) {
		t.Fatalf("link stamp %v, want after %v", linked, before)
	}
	if _, err := store.SetSecretGroupValue(ctx, "shared", state.SecretGroupValue{AccountID: f.account.ID, Key: "API_TOKEN",
		Ciphertext: []byte("sealed"), Kid: kid, ValueHash: "h1"}, 10); err != nil {
		t.Fatal(err)
	}
	valued := stamped("stage")
	if !valued.After(linked) {
		t.Fatalf("value stamp %v, want after %v", valued, linked)
	}
	if got := stamped("other"); !got.Before(linked) {
		t.Fatalf("unlinked scope stamped at %v", got)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM project_environments WHERE account_id=$1 AND project_id=$2 AND slug='stage'`, f.account.ID, f.project.ID); err != nil {
		t.Fatal(err)
	}
	links, err := store.ListSecretGroupLinks(ctx, f.account.ID, "shared")
	if err != nil || len(links) != 0 {
		t.Fatalf("links after the environment left = %+v, %v; want none", links, err)
	}
}

func TestPgSecretGroupValueVersions(t *testing.T) {
	store, _, _ := pgWithPool(t)
	testSecretGroupValueVersions(t, store)
}
