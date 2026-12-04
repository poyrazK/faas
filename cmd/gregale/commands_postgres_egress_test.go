package main_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// Prod hunt r95: binding commands opened outbound 5432 toward every host by
// adding it to the app's extra egress ports. The binding already opens the
// port toward its own database (ADR-20261026150000), so they only say so.
func TestAnnouncePostgresEgressLeavesPortsAlone(t *testing.T) {
	for name, tc := range map[string]struct {
		existing []int
		wantOut  string
	}{
		"closed port":       {wantOut: "reaches this database on outbound TCP 5432 through the binding"},
		"already open port": {existing: []int{5432}},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			previous := (*main.OsStderr)
			(*main.OsStderr) = &out
			t.Cleanup(func() { (*main.OsStderr) = previous })
			main.AnnouncePostgresEgress(api.AppResponse{Slug: "api", EgressPorts: tc.existing})
			if tc.wantOut == "" && out.Len() != 0 || !strings.Contains(out.String(), tc.wantOut) {
				t.Fatalf("stderr = %q, want %q", out.String(), tc.wantOut)
			}
		})
	}
}

func TestDeployManifestPostgresBindingsLeavesEgressPortsAlone(t *testing.T) {
	dir := t.TempDir()
	main.WriteManifest(t, dir, `databases:
  - database: orders
`)
	fake := &fakeManifestPostgresClient{
		app:       api.AppResponse{ID: "app-id", Slug: "api"},
		databases: api.ManagedPostgresDatabaseList{Items: []api.ManagedPostgresDatabase{{ID: "db-id", Name: "orders", State: "ready"}}},
		binding:   api.ManagedPostgresBinding{ID: "binding-id", State: "ready", EnvironmentKey: "DATABASE_URL"},
	}
	previous := (*main.OsStderr)
	(*main.OsStderr) = &bytes.Buffer{}
	t.Cleanup(func() { (*main.OsStderr) = previous })
	if err := main.DeployManifestPostgresBindings(context.Background(), fake, "api", dir); err != nil {
		t.Fatal(err)
	}
	if len(fake.updates) != 0 {
		t.Fatalf("egress updates = %+v, want none", fake.updates)
	}
}

type fakePostgresBindingLister struct {
	list api.ManagedPostgresBindingList
	err  error
}

func (f fakePostgresBindingLister) ListManagedPostgresBindings(context.Context, string) (api.ManagedPostgresBindingList, error) {
	return f.list, f.err
}

// TestPostgresBindingDeliveryGuidance pins H9-P111: a new binding stayed
// absent from the running instance until `app restart`, and a migration
// binding never reached serving instances, with nothing saying either.
func TestPostgresBindingDeliveryGuidance(t *testing.T) {
	existing := fakePostgresBindingLister{list: api.ManagedPostgresBindingList{Items: []api.ManagedPostgresBinding{
		{AppID: "app-1", Scope: "default", EnvironmentKey: "DATABASE_URL", State: "ready"},
		{AppID: "app-1", Scope: "default", EnvironmentKey: "OLD_URL", State: "deleted"},
	}}}
	for name, tc := range map[string]struct {
		client main.PostgresBindingLister
		key    string
		want   bool
	}{
		"existing key":       {existing, "DATABASE_URL", false},
		"new key":            {existing, "READ_DATABASE_URL", true},
		"deleted key reused": {existing, "OLD_URL", true},
		"list unavailable":   {fakePostgresBindingLister{err: errors.New("down")}, "DATABASE_URL", true},
	} {
		if got := main.PostgresBindingIsNew(context.Background(), tc.client, "db-1", "app-1", "default", tc.key); got != tc.want {
			t.Errorf("%s: new = %v, want %v", name, got, tc.want)
		}
	}
	var runtime, migration bytes.Buffer
	main.PrintPostgresBindingDelivery(&runtime, "api", "DATABASE_URL", "read_write")
	main.PrintPostgresBindingDelivery(&migration, "api", "MIGRATION_DATABASE_URL", "migration")
	if !strings.Contains(runtime.String(), "gregale app restart api") {
		t.Errorf("runtime guidance = %q", runtime.String())
	}
	if !strings.Contains(migration.String(), "release task") || strings.Contains(migration.String(), "restart") {
		t.Errorf("migration guidance = %q", migration.String())
	}
}
