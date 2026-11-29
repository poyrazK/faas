package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDataAPIPolicyRendersIdempotentOwnerTenantAndPublicPolicies(t *testing.T) {
	// Owner and tenant policies cast the claim to the column's type, read
	// when the migration runs (uuid and bigint columns; verified on
	// PostgreSQL 16 with two subjects, a tenant switch and anonymous reads).
	owner := renderDataAPIPolicy(dataAPIPolicySpec{schema: "api", table: "notes", ownerColumn: "subject", tenantClaim: "tenant"})
	for _, want := range []string{
		`ALTER TABLE "api"."notes" ENABLE ROW LEVEL SECURITY;`,
		`rel regclass := '"api"."notes"'::regclass;`,
		`claims text := 'NULLIF(current_setting(''request.jwt.claims'', true), '''')::jsonb';`,
		`WHERE attrelid = rel AND attname = 'subject' AND attnum > 0 AND NOT attisdropped;`,
		`RAISE EXCEPTION '%.% has no column %', 'api', 'notes', 'subject';`,
		`condition := format('%I = (%s ->> %L)::%s', 'subject', claims, 'sub', column_type);`,
		`EXECUTE format('DROP POLICY IF EXISTS %I ON %s', 'notes_owner', rel);`,
		`EXECUTE format('CREATE POLICY %I ON %s USING (%s) WITH CHECK (%s)', 'notes_owner', rel, condition, condition);`,
		"$gregale_policy$;\n",
	} {
		if !strings.Contains(owner, want) {
			t.Fatalf("owner policy lacks %q:\n%s", want, owner)
		}
	}
	both := renderDataAPIPolicy(dataAPIPolicySpec{schema: "api", table: "orders", ownerColumn: "buyer", tenantColumn: "org_id", tenantClaim: "org's"})
	if !strings.Contains(both, `'orders_owner_tenant'`) || !strings.Contains(both, `'org_id', claims, 'org''s', column_type`) || !strings.Contains(both, `condition := condition || ' AND ' || format(`) {
		t.Fatalf("combined policy wrong:\n%s", both)
	}
	public := renderDataAPIPolicy(dataAPIPolicySpec{schema: "api", table: "countries", publicRead: true})
	if !strings.Contains(public, `CREATE POLICY "countries_public_read" ON "api"."countries" FOR SELECT USING (true);`) || strings.Contains(public, "WITH CHECK") {
		t.Fatalf("public policy wrong:\n%s", public)
	}
}

func TestDataAPIPolicyRejectsUnsafeOrAmbiguousInput(t *testing.T) {
	for _, tc := range []struct {
		args          []string
		owner, tenant string
		claim         string
		public        bool
	}{
		{args: []string{"notes"}, owner: "subject"},
		{args: []string{"api.Notes"}, owner: "subject"},
		{args: []string{`api.notes"; DROP TABLE x; --`}, owner: "subject"},
		{args: []string{"public.notes"}, owner: "subject"},
		{args: []string{"api.notes"}},
		{args: []string{"api.notes"}, owner: "subject; --"},
		{args: []string{"api.notes"}, owner: "subject", public: true},
		{args: []string{"api.notes"}, tenant: "org_id", claim: "a'b"},
		{args: []string{"api.a", "api.b"}, owner: "subject"},
	} {
		claim := tc.claim
		if claim == "" {
			claim = "tenant"
		}
		if _, err := parseDataAPIPolicySpec(tc.args, tc.owner, tc.tenant, claim, tc.public); err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
}

func TestDataAPIPolicyAddWritesTheNextMigration(t *testing.T) {
	resetJSONOut(t)
	dir := t.TempDir()
	t.Chdir(dir)
	sqlDir := filepath.Join(dir, "migrations", "sql")
	if err := os.MkdirAll(sqlDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"0001_notes.sql", "0010_receipts.sql", "README.md"} {
		if err := os.WriteFile(filepath.Join(sqlDir, name), []byte("SELECT 1;\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if code := cmdDataAPI([]string{"policy", "add", "api.notes", "--owner-column", "subject"}); code != 0 {
		t.Fatal("policy add failed", code)
	}
	written, err := os.ReadFile(filepath.Join(sqlDir, "0011_rls_notes.sql"))
	if err != nil || !strings.Contains(string(written), `"notes_owner"`) {
		t.Fatalf("migration not written: %v\n%s", err, written)
	}
	// Writing the same name again never replaces a file.
	if _, err := os.Stat(filepath.Join(sqlDir, "0012_rls_notes.sql")); err == nil {
		t.Fatal("unexpected second file")
	}
	if code := cmdDataAPI([]string{"policy", "add", "api.notes", "--tenant-column", "org_id"}); code != 0 {
		t.Fatal("second policy add failed", code)
	}
	if _, err := os.Stat(filepath.Join(sqlDir, "0012_rls_notes.sql")); err != nil {
		t.Fatal("second migration not numbered after the first", err)
	}
	// --print writes nothing; a missing directory is an error that names it.
	before, _ := os.ReadDir(sqlDir)
	if code := cmdDataAPI([]string{"policy", "add", "api.tags", "--owner-column", "subject", "--print"}); code != 0 {
		t.Fatal("print failed", code)
	}
	if after, _ := os.ReadDir(sqlDir); len(after) != len(before) {
		t.Fatal("--print wrote a file")
	}
	if code := cmdDataAPI([]string{"policy", "add", "api.tags", "--owner-column", "subject", "--migrations", "nowhere"}); code == 0 {
		t.Fatal("missing migration directory accepted")
	}
}
