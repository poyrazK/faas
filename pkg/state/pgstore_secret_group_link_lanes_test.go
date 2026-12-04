//go:build !no_pg

// adr: 20261130214124
package state_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgSecretGroupLinkLanes(t *testing.T) {
	store, _, _ := pgWithPool(t)
	testSecretGroupLinkLanes(t, store)
}

func TestPgSecretGroupReachStaleInstances(t *testing.T) {
	store, _, _ := pgWithPool(t)
	testSecretGroupReachStaleInstances(t, store)
}

func TestPgSecretGroupCloneLinks(t *testing.T) {
	store, _, _ := pgWithPool(t)
	testSecretGroupCloneLinks(t, store)
}

func TestPgSecretGroupRotateMustExist(t *testing.T) {
	store, _, _ := pgWithPool(t)
	testSecretGroupRotateMustExist(t, store)
}

// Purging an app removes its row, which cascades to its secret group links;
// the link trigger must not stamp a change for the removed app.
func TestPgSecretGroupLinkSurvivesAppPurge(t *testing.T) {
	store, ctx, pool := pgWithPool(t)
	f := seedRuntimeAppEnv(t, store)
	if _, err := store.CreateSecretGroup(ctx, state.SecretGroup{AccountID: f.account.ID, Name: "purged"}, 10); err != nil {
		t.Fatal(err)
	}
	for _, target := range []state.SecretGroupLinkTarget{
		{Kind: state.SecretGroupTargetApp, AppID: f.app.ID, Scope: "default"},
		{Kind: state.SecretGroupTargetEnvironment, ProjectID: f.project.ID, EnvironmentSlug: "stage"},
	} {
		if _, _, err := store.LinkSecretGroup(ctx, "purged", state.SecretGroupLink{AccountID: f.account.ID, Target: target}, 10); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.DeleteApp(ctx, f.app.ID); err != nil {
		t.Fatal(err)
	}
	// The purge removes the app's deployments before its row.
	if _, err := pool.Exec(ctx, `DELETE FROM deployments WHERE app_id=$1`, f.app.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM apps WHERE id=$1`, f.app.ID); err != nil {
		t.Fatalf("purging an app with a secret group link: %v", err)
	}
	var links int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM secret_group_links l JOIN secret_groups g ON g.id=l.group_id
		WHERE g.name='purged' AND g.account_id=$1`, f.account.ID).Scan(&links); err != nil || links != 1 {
		t.Fatalf("links = %d, %v; want the environment link only", links, err)
	}
}
