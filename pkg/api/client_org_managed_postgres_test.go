// adr: 202610171906

package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestOrgPostgresClientKeepsTenantInPath(t *testing.T) {
	paths := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.EscapedPath())
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	c := NewClient(server.URL, "token")
	ctx := context.Background()
	calls := []struct {
		path string
		call func() error
	}{
		{"/v1/orgs/my%20company/postgres/databases", func() error { _, err := c.ListOrgManagedPostgresDatabases(ctx, "my company"); return err }},
		{"/v1/orgs/my%20company/postgres/databases/database%2Fid/bindings", func() error {
			_, err := c.CreateOrgManagedPostgresBinding(ctx, "my company", "database/id", CreateManagedPostgresBindingRequest{})
			return err
		}},
		{"/v1/orgs/my%20company/postgres/usage", func() error { _, err := c.GetOrgManagedPostgresUsage(ctx, "my company"); return err }},
	}
	for i, tc := range calls {
		if err := tc.call(); err != nil {
			t.Fatal(err)
		}
		if paths[i] != tc.path {
			t.Fatalf("request escaped organization path: %s; want %s", paths[i], tc.path)
		}
	}
}

func TestManagedPostgresRestoreDrillVerificationOrganization(t *testing.T) {
	point := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)
	plan := ManagedPostgresRestoreDrillPlan{
		SourceDatabaseID: "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10",
		Status:           "unknown", Code: "restore_history_bounds_unverified", NextAction: "verify_restore_point",
		PointInTime: &point, ExpectTable: "public.orders",
	}
	const runID = "110d6f54-ef70-4d77-b7de-28c084ab46ce"
	plan.VerificationCommandArgs = plan.StartCommandArgs("tag-orders", runID)
	if !plan.validVerificationCommand("") || !plan.validVerificationCommand("Tag-Orders") {
		t.Fatal("verification rejected a valid resolved organization")
	}
	if plan.validVerificationCommand("another-org") {
		t.Fatal("verification accepted a different organization")
	}
	plan.VerificationCommandArgs = plan.StartCommandArgs("", runID)
	if !plan.validVerificationCommand("") || plan.validVerificationCommand("tag-orders") {
		t.Fatal("personal verification crossed the organization boundary")
	}
}
