package main_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

// The rendered migration was run on PostgreSQL 16: members read their own
// organization's rows and cannot write, admins write only inside their
// organization, a token without org_id reads nothing, and switching between
// the single-policy and role shapes replaces the other shape's policies.
func TestDataAPIPolicyWriteRolesSplitReadAndWritePolicies(t *testing.T) {
	main.ResetJSONOut(t)
	out, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.CmdDataAPI([]string{"policy", "add", "api.orders", "--tenant-column", "org_id", "--write-roles", "owner,admin", "--print"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	sql := out.String()
	for _, want := range []string{
		`'org_id', claims, 'org_id', column_type`,
		`writer := condition || ' AND ' || format('(%s ->> %L) = ANY (%L::text[])', claims, 'org_role', '{owner,admin}');`,
		`CREATE POLICY %I ON %s FOR SELECT USING (%s)', 'orders_tenant_read', rel, condition);`,
		`FOR INSERT WITH CHECK (%s)', 'orders_tenant_insert', rel, writer);`,
		`FOR UPDATE USING (%s) WITH CHECK (%s)', 'orders_tenant_update', rel, writer, writer);`,
		`FOR DELETE USING (%s)', 'orders_tenant_delete', rel, writer);`,
		`DROP POLICY IF EXISTS %I ON %s', 'orders_tenant', rel);`,
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("migration lacks %q:\n%s", want, sql)
		}
	}
}

func TestDataAPIPolicyDefaultsTheTenantClaimToOrgID(t *testing.T) {
	main.ResetJSONOut(t)
	out, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.CmdDataAPI([]string{"policy", "add", "api.orders", "--tenant-column", "org_id", "--print"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	sql := out.String()
	if !strings.Contains(sql, `'org_id', claims, 'org_id', column_type`) || strings.Contains(sql, "writer") {
		t.Fatalf("want one org_id policy:\n%s", sql)
	}
	// Both shapes drop each other's policies so a rerun switches cleanly.
	if !strings.Contains(sql, `'orders_tenant_insert', rel);`) {
		t.Fatalf("single-policy shape keeps the role policies:\n%s", sql)
	}
}

func TestDataAPIPolicyRejectsBadWriteRoles(t *testing.T) {
	main.ResetJSONOut(t)
	_, restore := main.CaptureStdout(t)
	defer restore()
	for _, args := range [][]string{
		{"--owner-column", "subject", "--write-roles", "admin"},
		{"--public-read", "--write-roles", "admin"},
		{"--tenant-column", "org_id", "--write-roles", "Admin"},
		{"--tenant-column", "org_id", "--write-roles", "admin,admin"},
		{"--tenant-column", "org_id", "--write-roles", "admin,"},
		{"--tenant-column", "org_id", "--write-roles", "a'b"},
	} {
		if code := main.CmdDataAPI(append([]string{"policy", "add", "api.orders", "--print"}, args...)); code == 0 {
			t.Fatalf("accepted %v", args)
		}
	}
}
