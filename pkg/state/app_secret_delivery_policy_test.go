// adr: 462 — release-only managed migration credential delivery.
// adr: 1190 — auth bindings reach serving processes and release tasks.

package state_test

import (
	"github.com/onebox-faas/faas/pkg/state"
	"testing"
)

func TestManagedPostgresSecretDeliveryPolicy(t *testing.T) {
	for _, access := range []string{"read_write", "data_api", "auth", "session"} {
		t.Run(access, func(t *testing.T) { testManagedPostgresSecretDeliveryPolicy(t, access) })
	}
}

func testManagedPostgresSecretDeliveryPolicy(t *testing.T, access string) {
	rows := []state.AppSecret{
		{Key: "TOKEN"},
		{Key: "DATABASE_URL", ManagedPostgresBindingID: "runtime", ManagedPostgresAccess: access},
		// Use an arbitrary key: access comes from the binding, not its name.
		{Key: "SCHEMA_DSN", ManagedPostgresBindingID: "ddl", ManagedPostgresAccess: "migration"},
	}
	for _, tc := range []struct {
		name      string
		requested map[string]string
		release   bool
		want      int
		denied    bool
	}{
		{name: "serving defaults", want: 2},
		{name: "release defaults", release: true, want: 3},
		{name: "serving allowlist", requested: map[string]string{"DATABASE_URL": "secret:DATABASE_URL"}, want: 1},
		{name: "release supplements serving allowlist", requested: map[string]string{"DATABASE_URL": "secret:DATABASE_URL"}, release: true, want: 2},
		{name: "explicit serving DDL grant", requested: map[string]string{"SCHEMA_DSN": "secret:SCHEMA_DSN"}, denied: true},
		{name: "missing release secret", requested: map[string]string{"MISSING": "secret:MISSING"}, release: true, denied: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := state.SelectAppSecretsForDelivery(rows, tc.requested, tc.release)
			if (err != nil) != tc.denied {
				t.Fatalf("delivery error = %v", err)
			}
			if tc.denied {
				return
			}
			if len(got) != tc.want {
				t.Fatalf("selected %d secrets, want %d", len(got), tc.want)
			}
			for _, row := range got {
				if row.ManagedPostgresAccess == "migration" && !tc.release {
					t.Fatal("serving received DDL")
				}
			}
		})
	}
	for _, access := range []string{"", "administrator"} {
		corrupt := []state.AppSecret{{Key: "SCHEMA_DSN", ManagedPostgresBindingID: "ddl", ManagedPostgresAccess: access}}
		if _, err := state.SelectAppSecretsForDelivery(corrupt, nil, true); err == nil {
			t.Fatal("missing/unknown binding metadata admitted")
		}
	}
}

// adr: 20261209114649 — build-only secrets reach no workload.
func TestBuildOnlySecretDeliveryPolicy(t *testing.T) {
	rows := []state.AppSecret{
		{Key: "TOKEN"},
		{Key: "NPM_TOKEN", SecretClass: state.SecretClassBuild},
	}
	for _, tc := range []struct {
		name      string
		requested map[string]string
		release   bool
	}{
		{name: "serving defaults"},
		{name: "release defaults", release: true},
		// An explicit reference is withheld, not refused: flagging a granted
		// secret build-only must not fail the app's next start.
		{name: "explicit grant", requested: map[string]string{"NPM_TOKEN": "secret:NPM_TOKEN", "TOKEN": "secret:TOKEN"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := state.SelectAppSecretsForDelivery(rows, tc.requested, tc.release)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0].Key != "TOKEN" {
				t.Fatalf("delivered %+v; want only TOKEN", got)
			}
		})
	}
	if err := state.CheckBuildSecretSource(rows[1], "NPM_TOKEN", "secret:NPM_TOKEN"); err != nil {
		t.Fatalf("build source refused: %v", err)
	}
	migration := state.AppSecret{Key: "DDL", ManagedPostgresBindingID: "b", ManagedPostgresAccess: "migration"}
	if err := state.CheckBuildSecretSource(migration, "DDL", "secret:DDL"); err == nil {
		t.Fatal("a build read a release-only credential")
	}
	if got := state.BuildOnlySecretKeys(rows); len(got) != 1 || !got["NPM_TOKEN"] {
		t.Fatalf("BuildOnlySecretKeys = %v", got)
	}
}
