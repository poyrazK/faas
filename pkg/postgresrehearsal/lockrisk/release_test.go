package lockrisk

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261227090000
func TestReleaseRisks(t *testing.T) {
	for _, tc := range []struct{ name, sql, want string }{
		{"drop table", "DROP TABLE users;", "table_dropped users"},
		{"drop two tables", "DROP TABLE a, app.b CASCADE;", "table_dropped a|table_dropped app.b"},
		{"drop index", "DROP INDEX users_idx;", ""},
		{"view defined again", "DROP VIEW v; CREATE VIEW v AS SELECT 1;", ""},
		{"drop view", "DROP VIEW v;", "table_dropped v"},
		{"table defined again", "DROP TABLE t; CREATE TABLE t (id int);", "table_dropped t"},
		{"rename table", "ALTER TABLE users RENAME TO people;", "table_renamed users"},
		{"rename column", "ALTER TABLE users RENAME COLUMN name TO full_name;", "column_renamed users.name"},
		{"rename constraint", "ALTER TABLE users RENAME CONSTRAINT a TO b;", ""},
		{"drop column", "ALTER TABLE users DROP COLUMN email, ADD COLUMN mail text;", "column_dropped users.email"},
		{"set not null", "ALTER TABLE users ALTER COLUMN email SET NOT NULL;", "column_made_required users.email"},
		{"required column", "ALTER TABLE users ADD COLUMN a text NOT NULL;", "required_column_added users.a"},
		{"required column with null default", "ALTER TABLE users ADD COLUMN a text NOT NULL DEFAULT NULL::text;", "required_column_added users.a"},
		{"required column with default", "ALTER TABLE users ADD COLUMN a text NOT NULL DEFAULT '';", ""},
		{"stable default", "ALTER TABLE users ADD COLUMN a timestamptz NOT NULL DEFAULT now();", ""},
		{"volatile default", "ALTER TABLE users ADD COLUMN a text DEFAULT gen_random_uuid()::text;", "table_rewritten users.a"},
		{"serial", "ALTER TABLE users ADD COLUMN n bigserial;", "table_rewritten users.n"},
		{"identity", "ALTER TABLE users ADD COLUMN n int GENERATED ALWAYS AS IDENTITY;", "table_rewritten users.n"},
		{"unique column", "ALTER TABLE users ADD COLUMN n int UNIQUE;", "index_build_blocks_writes users.n"},
		{"type change", "ALTER TABLE users ALTER COLUMN id TYPE bigint;", "column_type_change_may_rewrite users.id"},
		{"foreign key", "ALTER TABLE users ADD CONSTRAINT fk FOREIGN KEY (org) REFERENCES orgs (id);", "constraint_checks_table users"},
		{"foreign key not valid", "ALTER TABLE users ADD CONSTRAINT fk FOREIGN KEY (org) REFERENCES orgs (id) NOT VALID; ALTER TABLE users VALIDATE CONSTRAINT fk;", ""},
		{"unique constraint", "ALTER TABLE users ADD CONSTRAINT u UNIQUE (email);", "index_build_blocks_writes users"},
		{"unique constraint on an index", "ALTER TABLE users ADD CONSTRAINT u UNIQUE USING INDEX users_u;", ""},
		{"index", "CREATE INDEX i ON users (id);", "index_build_blocks_writes users"},
		{"concurrent index", "CREATE INDEX CONCURRENTLY i ON users (id);", ""},
		{"new table", "CREATE TABLE t (id int); SELECT 1; CREATE INDEX i ON public.t (id); ALTER TABLE t DROP COLUMN id; ALTER TABLE t RENAME TO u; DROP TABLE u;", ""},
		{"table that may exist", "CREATE TABLE IF NOT EXISTS users (id int); CREATE INDEX i ON users (id); DROP TABLE users;", "index_build_blocks_writes users|table_dropped users"},
		{"table no older migration names", "CREATE TABLE IF NOT EXISTS fresh (id int); CREATE INDEX i ON fresh (id); DROP TABLE fresh;", "table_dropped fresh"},
		{"view that may exist", "CREATE OR REPLACE VIEW v AS SELECT 1; ALTER VIEW v RENAME TO w;", "table_renamed v"},
		{"column added before", "ALTER TABLE users ADD COLUMN a text; ALTER TABLE users RENAME COLUMN a TO b; ALTER TABLE users DROP COLUMN b; ALTER TABLE users DROP COLUMN a;", "column_dropped users.a"},
		{"column that may exist", "ALTER TABLE users ADD COLUMN IF NOT EXISTS a text; ALTER TABLE users DROP COLUMN a;", "column_dropped users.a"},
		{"allowed at the end of the line", "DROP TABLE a; -- gregale:allow-risk\nDROP TABLE b;\nDROP TABLE c /* gregale:allow-risk */;", "table_dropped b"},
		{"allowed on the line of another statement", "DROP TABLE a; /* gregale:allow-risk */ DROP TABLE b;", "table_dropped a"},
		{"allowed last statement", "DROP TABLE a;\nDROP TABLE b; -- é gregale:allow-risk", "table_dropped a"},
		{"temporary table", "CREATE TEMP TABLE t (id int); DROP TABLE t;", ""},
		{"allowed", "SELECT 1;\n-- gregale:allow-risk: unused since v41\nALTER TABLE users DROP COLUMN email;\nDROP TABLE old;", "table_dropped old"},
		{"allowed first statement", "/* gregale:allow-risk */ DROP TABLE old;", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Release{Exists: func(table string) bool { return table != "fresh" }}
			risks, err := r.Analyze("m.sql", tc.sql)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, risk := range risks {
				name := risk.Table
				if risk.Schema != "" {
					name = risk.Schema + "." + name
				}
				if risk.Column != "" {
					name += "." + risk.Column
				}
				got = append(got, risk.Code+" "+name)
				if risk.NextAction == "" || risk.Effect == "" || strings.HasPrefix(risk.Summary(), risk.Code) {
					t.Errorf("%s has no advice: %+v", risk.Code, risk)
				}
			}
			if strings.Join(got, "|") != tc.want {
				t.Fatalf("risks = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReleaseRisksAcrossFiles(t *testing.T) {
	var r Release
	if risks, err := r.Analyze("1.sql", "CREATE TABLE t (id int);"); err != nil || len(risks) != 0 {
		t.Fatalf("first file = %+v, %v", risks, err)
	}
	risks, err := r.Analyze("2.sql", "-- é\nCREATE INDEX i ON t (id);\n\n-- why\nALTER TABLE users\n  DROP COLUMN a;\n")
	if err != nil || len(risks) != 1 || risks[0].Line != 5 || risks[0].Path != "2.sql" {
		t.Fatalf("second file = %+v, %v; want the column dropped on line 5", risks, err)
	}
	if _, err := r.Analyze("3.sql", "ALTER TABLE `users` ENGINE=InnoDB;"); err == nil {
		t.Fatal("MySQL was accepted")
	}
	if risks[0].Effect != api.MigrationRiskBreaksServing {
		t.Fatalf("effect = %q", risks[0].Effect)
	}
}
