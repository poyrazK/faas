package main

import (
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestChooseSchemaRunBinding(t *testing.T) {
	apps := []api.AppResponse{{ID: "a1", Slug: "api"}, {ID: "a2", Slug: "worker"}}
	bindings := []api.ManagedPostgresBinding{
		{AppID: "a1", EnvironmentKey: "DATABASE_URL", Access: "read_write", State: "ready"},
		{AppID: "a1", EnvironmentKey: "DATABASE_MIGRATION_URL", Access: "migration", State: "ready"},
		{AppID: "a2", EnvironmentKey: "DATABASE_MIGRATION_URL", Access: "migration", State: "ready"},
		{AppID: "a2", EnvironmentKey: "OLD_MIGRATION_URL", Access: "migration", State: "deleting"},
	}
	if _, _, err := chooseSchemaRunBinding(bindings, apps, "", ""); err == nil || !strings.Contains(err.Error(), "api/DATABASE_MIGRATION_URL") {
		t.Fatalf("two matches: err = %v, want both named", err)
	}
	binding, slug, err := chooseSchemaRunBinding(bindings, apps, "worker", "")
	if err != nil || slug != "worker" || binding.EnvironmentKey != "DATABASE_MIGRATION_URL" {
		t.Fatalf("--app worker = %+v %s %v", binding, slug, err)
	}
	if _, _, err := chooseSchemaRunBinding(bindings, apps, "api", "DATABASE_URL"); err == nil {
		t.Fatal("a read_write binding was chosen for a schema run")
	}
	if _, _, err := chooseSchemaRunBinding(bindings, apps, "worker", "OLD_MIGRATION_URL"); err == nil {
		t.Fatal("a binding that is not ready was chosen")
	}
}

func TestPostgresSchemaRunTimeoutSeconds(t *testing.T) {
	if got, err := postgresSchemaRunTimeoutSeconds(10 * time.Minute); err != nil || got != 600 {
		t.Fatalf("10m = %d, %v", got, err)
	}
	for _, bad := range []time.Duration{0, 500 * time.Millisecond, 1500 * time.Millisecond, api.PostgresSchemaRunMaxTimeoutSeconds*time.Second + time.Second} {
		if _, err := postgresSchemaRunTimeoutSeconds(bad); err == nil {
			t.Fatalf("%s accepted", bad)
		}
	}
}
