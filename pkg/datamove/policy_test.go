package datamove

import (
	"slices"
	"strings"
	"testing"
)

func TestTranslatePolicy(t *testing.T) {
	expr := func(s string) *string { return &s }
	cases := []struct {
		name    string
		policy  Policy
		want    string
		problem string
	}{
		{"public keeps its expressions",
			Policy{Schema: "public", Table: "notes", Name: "all_read", Command: "SELECT", Permissive: true, Roles: []string{"public"}, Using: expr("true")},
			`CREATE POLICY "all_read" ON "public"."notes" FOR SELECT USING (true);`, ""},
		{"authenticated gains a role condition",
			Policy{Schema: "public", Table: "notes", Name: "own", Command: "ALL", Permissive: true, Roles: []string{"authenticated"}, Using: expr("owner = auth.uid()"), Check: expr("owner = auth.uid()")},
			`CREATE POLICY "own" ON "public"."notes" FOR ALL USING (auth.role() = 'authenticated' AND (owner = auth.uid())) WITH CHECK (auth.role() = 'authenticated' AND (owner = auth.uid()));`, ""},
		{"several roles",
			Policy{Schema: "public", Table: "notes", Name: "read", Command: "SELECT", Permissive: true, Roles: []string{"anon", "authenticated"}, Using: expr("published")},
			`USING (auth.role() IN ('anon', 'authenticated') AND (published))`, ""},
		{"insert without a check still checks the role",
			Policy{Schema: "public", Table: "notes", Name: "add", Command: "INSERT", Permissive: true, Roles: []string{"authenticated"}},
			`FOR INSERT WITH CHECK (auth.role() = 'authenticated');`, ""},
		{"select without an expression gets the role condition",
			Policy{Schema: "public", Table: "notes", Name: "see", Command: "SELECT", Permissive: true, Roles: []string{"service_role"}},
			`FOR SELECT USING (auth.role() = 'service_role');`, ""},
		{"restrictive stays restrictive",
			Policy{Schema: "public", Table: "notes", Name: "limit", Command: "UPDATE", Roles: []string{"public"}, Using: expr("not locked")},
			`AS RESTRICTIVE FOR UPDATE USING (not locked)`, ""},
		{"other roles are reported",
			Policy{Schema: "public", Table: "notes", Name: "admins", Command: "ALL", Permissive: true, Roles: []string{"authenticated", "dashboard_user"}, Using: expr("true")},
			"", "dashboard_user"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sql, problem := TranslatePolicy(c.policy, Postgres)
			if c.problem != "" {
				if problem == nil || !strings.Contains(problem.Reason, c.problem) || sql != "" {
					t.Fatalf("got %q, %+v; want a problem naming %s", sql, problem, c.problem)
				}
				return
			}
			if problem != nil || !strings.Contains(sql, c.want) {
				t.Fatalf("got %q, %+v; want it to contain %s", sql, problem, c.want)
			}
		})
	}
}

// A restrictive policy only restricts the roles it named, and never
// service_role on Supabase, which bypasses RLS there.
func TestTranslateRestrictivePolicy(t *testing.T) {
	using := "org_id = 1"
	sql, problem := TranslatePolicy(Policy{Schema: "public", Table: "notes", Name: "org", Command: "SELECT", Roles: []string{"authenticated"}, Using: &using}, Supabase)
	want := `AS RESTRICTIVE FOR SELECT USING (auth.role() IS NOT DISTINCT FROM 'service_role' OR auth.role() IS NULL OR NOT (auth.role() = 'authenticated') OR (org_id = 1));`
	if problem != nil || !strings.Contains(sql, want) {
		t.Fatalf("got %q", sql)
	}
	sql, _ = TranslatePolicy(Policy{Schema: "public", Table: "notes", Name: "all", Command: "SELECT", Roles: []string{"public"}, Using: &using}, Supabase)
	if !strings.Contains(sql, `USING (auth.role() IS NOT DISTINCT FROM 'service_role' OR (org_id = 1))`) {
		t.Fatalf("got %q", sql)
	}
	sql, _ = TranslatePolicy(Policy{Schema: "public", Table: "notes", Name: "all", Command: "SELECT", Roles: []string{"public"}, Using: &using}, Postgres)
	if !strings.Contains(sql, `AS RESTRICTIVE FOR SELECT USING (org_id = 1);`) {
		t.Fatalf("got %q", sql)
	}
}

func TestFilterTOC(t *testing.T) {
	list := `;
; Archive created at 2026-12-08
;
5; 2615 2200 SCHEMA - public pg_database_owner
3401; 0 0 COMMENT - SCHEMA public pg_database_owner
220; 1259 16400 TABLE public notes postgres
221; 1259 16410 VIEW public user_ids postgres
3402; 0 0 COMMENT public VIEW user_ids postgres
3403; 0 0 COMMENT public TABLE notes postgres
3300; 2606 16420 FK CONSTRAINT public profiles profiles_id_fkey postgres
3301; 2606 16421 FK CONSTRAINT public notes notes_owner_fkey postgres
3350; 3256 16430 POLICY public notes own_notes postgres
3404; 0 0 COMMENT public POLICY notes custom_only postgres
3450; 0 0 ACL public TABLE notes postgres
3451; 826 16440 DEFAULT ACL public DEFAULT PRIVILEGES FOR TABLES postgres
3460; 1259 16450 ROW SECURITY public notes postgres
3405; 0 0 COMMENT public TABLE profiles postgres
3406; 0 0 COMMENT public CONSTRAINT profiles_id_fkey ON profiles postgres
3407; 0 0 COMMENT - EXTENSION pgcrypto
`
	out, grants := FilterTOC([]byte(list), map[uint32]Problem{16410: {}, 16420: {}})
	if grants != 2 {
		t.Errorf("grants = %d, want 2", grants)
	}
	kept := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		if line != "" && !strings.HasPrefix(line, ";") {
			kept[strings.SplitN(line, ";", 2)[0]] = true
		}
	}
	for _, id := range []string{"220", "3403", "3301", "3460", "3405"} {
		if !kept[id] {
			t.Errorf("entry %s was dropped", id)
		}
	}
	for _, id := range []string{"5", "3401", "221", "3402", "3300", "3350", "3404", "3450", "3451", "3406", "3407"} {
		if kept[id] {
			t.Errorf("entry %s was kept", id)
		}
	}
}

func TestStripMeta(t *testing.T) {
	// A function body line that starts with a backslash is SQL and stays.
	got := StripMeta("\\restrict abc\nSET x = 1;\nCREATE FUNCTION f() RETURNS text LANGUAGE sql AS $$ SELECT 'a\n\\d+' $$;\n\\unrestrict abc\n")
	if got != "SET x = 1;\nCREATE FUNCTION f() RETURNS text LANGUAGE sql AS $$ SELECT 'a\n\\d+' $$;\n" {
		t.Fatalf("got %q", got)
	}
}

func TestDropUnknownSettings(t *testing.T) {
	body := "CREATE FUNCTION bump() RETURNS void LANGUAGE sql AS $$\nUPDATE counters\nSET n = n + 1;\n$$;\n"
	dump := "--\n-- PostgreSQL database dump\n--\n\nSET statement_timeout = 0;\nSET transaction_timeout = 0;\nSELECT pg_catalog.set_config('search_path', '', false);\n\n" + body
	got := DropUnknownSettings(dump, map[string]bool{"statement_timeout": true})
	// The function body's SET line is SQL, not a setting: it stays.
	if got != "--\n-- PostgreSQL database dump\n--\n\nSET statement_timeout = 0;\nSELECT pg_catalog.set_config('search_path', '', false);\n\n"+body {
		t.Fatalf("got %q", got)
	}
}

func TestCopiedAndTargetSchema(t *testing.T) {
	for _, c := range []struct {
		kind   Kind
		schema string
		want   bool
	}{{Supabase, "public", true}, {Supabase, "auth", false}, {Supabase, "storage", false}, {Supabase, "billing", true}, {Postgres, "auth", true}, {Postgres, "pg_catalog", false}, {Postgres, "information_schema", false}} {
		if got := Copied(c.kind, c.schema); got != c.want {
			t.Errorf("Copied(%s, %s) = %v", c.kind, c.schema, got)
		}
	}
	if TargetSchema("public") != "api" || TargetSchema("billing") != "billing" {
		t.Error("TargetSchema")
	}
}

func TestOwnAuthSchema(t *testing.T) {
	for _, c := range []struct {
		kind    Kind
		schemas []string
		want    bool
	}{
		{Postgres, []string{"public", "auth"}, true},
		{Postgres, []string{"public"}, false},
		{Supabase, []string{"public", "auth"}, false},
	} {
		if got := ownAuthSchema(&Inventory{Kind: c.kind, Schemas: c.schemas}); got != c.want {
			t.Errorf("ownAuthSchema(%s, %v) = %v, want %v", c.kind, c.schemas, got, c.want)
		}
	}
}

func TestAnonymousReadTables(t *testing.T) {
	tables := []Table{
		{Schema: "public", Name: "items", RLS: true},
		{Schema: "public", Name: "notes", RLS: true},
		{Schema: "public", Name: "open", RLS: false},
		{Schema: "public", Name: "orders", RLS: true},
		{Schema: "public", Name: "drafts", RLS: true},
		{Schema: "private", Name: "keys", RLS: true},
	}
	policies := []Policy{
		{Schema: "public", Table: "items", Name: "anon_reads", Command: "SELECT", Permissive: true, Roles: []string{"anon"}},
		{Schema: "public", Table: "items", Name: "anon_reads_too", Command: "SELECT", Permissive: true, Roles: []string{"anon"}},
		{Schema: "public", Table: "notes", Name: "everyone", Command: "ALL", Permissive: true, Roles: []string{"public"}},
		// No row-level security: the Data API refuses it on the allowlist.
		{Schema: "public", Table: "open", Name: "anon_reads", Command: "SELECT", Permissive: true, Roles: []string{"anon"}},
		{Schema: "public", Table: "orders", Name: "users_read", Command: "SELECT", Permissive: true, Roles: []string{"authenticated"}},
		{Schema: "public", Table: "orders", Name: "anon_inserts", Command: "INSERT", Permissive: true, Roles: []string{"anon"}},
		{Schema: "public", Table: "drafts", Name: "anon_limit", Command: "SELECT", Permissive: false, Roles: []string{"anon"}},
		{Schema: "private", Table: "keys", Name: "anon_reads", Command: "SELECT", Permissive: true, Roles: []string{"anon"}},
	}
	got := AnonymousReadTables(policies, tables)
	if want := []string{"api.items", "api.notes"}; !slices.Equal(got, want) {
		t.Fatalf("AnonymousReadTables = %v, want %v", got, want)
	}
	if got := AnonymousReadTables(nil, tables); len(got) != 0 {
		t.Fatalf("no policies: %v", got)
	}
}
