// adr: 20261129120000 — starter row-level security policies as reviewed migrations.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	dataAPIPolicyIdent     = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)
	dataAPIPolicyClaim     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.:-]{0,127}$`)
	dataAPIMigrationNumber = regexp.MustCompile(`^(\d{4})_[a-z0-9_]+\.sql$`)
	dataAPIPolicyRole      = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
)

// dataAPIOrgClaim and dataAPIOrgRoleClaim are the claims a Gregale Auth app
// puts in access tokens with org claims on (gregale auth config NAME
// --org-claims on): the session's active organization and the member's role.
const (
	dataAPIOrgClaim     = "org_id"
	dataAPIOrgRoleClaim = "org_role"
)

// dataAPIPolicySpec is one starter RLS migration for one table.
type dataAPIPolicySpec struct {
	schema, table             string
	ownerColumn, tenantColumn string
	tenantClaim               string
	writeRoles                []string
	publicRead                bool
}

func cmdDataAPIPolicy(args []string) int {
	if len(args) == 0 || args[0] != "add" {
		PrintUsage(os.Stderr, "usage: gregale data-api policy add SCHEMA.TABLE (--owner-column COLUMN | --tenant-column COLUMN | --public-read) [--migrations DIR] [--print]", "data-api")
		return 1
	}
	return cmdDataAPIPolicyAdd(args[1:])
}

func cmdDataAPIPolicyAdd(args []string) int {
	fs := newFlagSet("data-api policy add", flag.ContinueOnError)
	owner := fs.String("owner-column", "", "column holding the owning user's JWT sub; users read and write only their rows")
	tenant := fs.String("tenant-column", "", "column holding the tenant; users read and write only their tenant's rows")
	claim := fs.String("tenant-claim", dataAPIOrgClaim, "JWT claim compared with --tenant-column (default org_id, a Gregale Auth app's organization)")
	writeRoles := fs.String("write-roles", "", "comma-separated org_role values that may insert, update and delete; other members only read")
	public := fs.Bool("public-read", false, "anyone the API admits may read every row; writes need another policy")
	migrations := fs.String("migrations", dataAPIDefaultMigrationsDir, "migration directory whose sql/ receives the file")
	printOnly := fs.Bool("print", false, "print the migration instead of writing it")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	spec, err := parseDataAPIPolicySpec(fs.Args(), *owner, *tenant, *claim, *public)
	if err == nil {
		spec.writeRoles, err = parseDataAPIPolicyRoles(*writeRoles, spec)
	}
	if err != nil {
		PrintUsage(os.Stderr, "usage: gregale data-api policy add SCHEMA.TABLE (--owner-column COLUMN | --tenant-column COLUMN [--tenant-claim CLAIM] [--write-roles ROLES] | --public-read) [--migrations DIR] [--print]", "data-api")
		return printErr("Invalid policy", err)
	}
	sql := renderDataAPIPolicy(spec)
	if *printOnly {
		_, _ = fmt.Fprint(osStdout, sql)
		return 0
	}
	path, err := writeDataAPIMigration(*migrations, "rls_"+spec.table, sql)
	if err != nil {
		return printErr("Could not write the migration", err)
	}
	next := "review it, then ship it with `gregale data-api deploy NAME`"
	if spec.publicRead {
		next += " and allow anonymous reads with `gregale data-api configure NAME --public-read " + spec.schema + "." + spec.table + "`"
	}
	PrintOK(osStdout, "Wrote %s; %s", path, next)
	if spec.tenantColumn != "" && spec.tenantClaim == dataAPIOrgClaim {
		_, _ = fmt.Fprintln(osStdout, "Tokens carry org_id and org_role once the Auth app puts organizations in them: gregale auth config AUTH --org-claims on.")
	}
	return 0
}

func parseDataAPIPolicySpec(args []string, owner, tenant, claim string, public bool) (dataAPIPolicySpec, error) {
	if len(args) != 1 {
		return dataAPIPolicySpec{}, errors.New("name exactly one SCHEMA.TABLE")
	}
	schema, table, ok := strings.Cut(args[0], ".")
	if !ok || !dataAPIPolicyIdent.MatchString(schema) || !dataAPIPolicyIdent.MatchString(table) {
		return dataAPIPolicySpec{}, errors.New("use a lower-case SCHEMA.TABLE such as api.notes")
	}
	if schema == "public" {
		return dataAPIPolicySpec{}, errors.New("the Data API serves the api schema; tables in public are not exposed")
	}
	for flagName, column := range map[string]string{"--owner-column": owner, "--tenant-column": tenant} {
		if column != "" && !dataAPIPolicyIdent.MatchString(column) {
			return dataAPIPolicySpec{}, fmt.Errorf("%s must be a lower-case column name", flagName)
		}
	}
	if owner == "" && tenant == "" && !public {
		return dataAPIPolicySpec{}, errors.New("choose --owner-column, --tenant-column or --public-read")
	}
	if public && (owner != "" || tenant != "") {
		return dataAPIPolicySpec{}, errors.New("--public-read is a separate read policy; add owner or tenant writes in another migration")
	}
	if !dataAPIPolicyClaim.MatchString(claim) {
		return dataAPIPolicySpec{}, errors.New("--tenant-claim must be a plain claim name")
	}
	return dataAPIPolicySpec{schema: schema, table: table, ownerColumn: owner, tenantColumn: tenant, tenantClaim: claim, publicRead: public}, nil
}

// parseDataAPIPolicyRoles reads --write-roles: org_role values that may
// write rows of their own tenant. It needs --tenant-column, since a role
// belongs to the token's organization.
func parseDataAPIPolicyRoles(value string, spec dataAPIPolicySpec) ([]string, error) {
	if value == "" {
		return nil, nil
	}
	if spec.tenantColumn == "" {
		return nil, errors.New("--write-roles needs --tenant-column: a role belongs to the token's organization")
	}
	roles := strings.Split(value, ",")
	seen := map[string]bool{}
	for _, role := range roles {
		if !dataAPIPolicyRole.MatchString(role) || seen[role] {
			return nil, errors.New("--write-roles takes distinct lower-case role names such as owner,admin")
		}
		seen[role] = true
	}
	return roles, nil
}

// renderDataAPIPolicy writes an idempotent migration: rerunning it replaces
// the policies it owns and leaves other policies alone. Claims come from
// request.jwt.claims, the verified JWT the runtime sets for every request;
// an anonymous request has no claims and matches no owner or tenant row.
func renderDataAPIPolicy(s dataAPIPolicySpec) string {
	rel := quoteDataAPIIdent(s.schema) + "." + quoteDataAPIIdent(s.table)
	claims := "NULLIF(current_setting('request.jwt.claims', true), '')::jsonb"
	var b strings.Builder
	fmt.Fprintf(&b, "-- Generated by `gregale data-api policy add %s.%s`. Review before deploying.\n", s.schema, s.table)
	fmt.Fprintf(&b, "ALTER TABLE %s ENABLE ROW LEVEL SECURITY;\n", rel)
	if s.publicRead {
		name := quoteDataAPIIdent(s.table + "_public_read")
		fmt.Fprintf(&b, "DROP POLICY IF EXISTS %s ON %s;\n", name, rel)
		fmt.Fprintf(&b, "CREATE POLICY %s ON %s FOR SELECT USING (true);\n", name, rel)
		return b.String()
	}
	// A claim is text; the column may be uuid, bigint or text. The block
	// reads each column's type when the migration runs and casts the claim
	// to it, so the comparison stays typed (and indexable) and a missing
	// column fails the migration with its name.
	type columnClaim struct{ column, claim string }
	var pairs []columnClaim
	var nameParts []string
	if s.ownerColumn != "" {
		pairs = append(pairs, columnClaim{s.ownerColumn, "sub"})
		nameParts = append(nameParts, "owner")
	}
	if s.tenantColumn != "" {
		pairs = append(pairs, columnClaim{s.tenantColumn, s.tenantClaim})
		nameParts = append(nameParts, "tenant")
	}
	name := s.table + "_" + strings.Join(nameParts, "_")
	b.WriteString("DO $gregale_policy$\nDECLARE\n")
	fmt.Fprintf(&b, "  rel regclass := %s::regclass;\n", quoteDataAPILiteral(rel))
	fmt.Fprintf(&b, "  claims text := %s;\n", quoteDataAPILiteral(claims))
	b.WriteString("  column_type text;\n  condition text := '';\n")
	if len(s.writeRoles) > 0 {
		b.WriteString("  writer text;\n")
	}
	b.WriteString("BEGIN\n")
	for i, p := range pairs {
		fmt.Fprintf(&b, "  SELECT format_type(atttypid, atttypmod) INTO column_type FROM pg_attribute\n    WHERE attrelid = rel AND attname = %s AND attnum > 0 AND NOT attisdropped;\n", quoteDataAPILiteral(p.column))
		fmt.Fprintf(&b, "  IF column_type IS NULL THEN RAISE EXCEPTION '%%.%% has no column %%', %s, %s, %s; END IF;\n", quoteDataAPILiteral(s.schema), quoteDataAPILiteral(s.table), quoteDataAPILiteral(p.column))
		sep := ""
		if i > 0 {
			sep = "condition || ' AND ' || "
		}
		fmt.Fprintf(&b, "  condition := %sformat('%%I = (%%s ->> %%L)::%%s', %s, claims, %s, column_type);\n", sep, quoteDataAPILiteral(p.column), quoteDataAPILiteral(p.claim))
	}
	// Rerunning with or without --write-roles replaces the other shape too.
	for _, suffix := range []string{"", "_read", "_insert", "_update", "_delete"} {
		fmt.Fprintf(&b, "  EXECUTE format('DROP POLICY IF EXISTS %%I ON %%s', %s, rel);\n", quoteDataAPILiteral(name+suffix))
	}
	if len(s.writeRoles) == 0 {
		fmt.Fprintf(&b, "  EXECUTE format('CREATE POLICY %%I ON %%s USING (%%s) WITH CHECK (%%s)', %s, rel, condition, condition);\n", quoteDataAPILiteral(name))
		b.WriteString("END\n$gregale_policy$;\n")
		return b.String()
	}
	// Every member of the tenant reads; only the listed org_role values write.
	fmt.Fprintf(&b, "  writer := condition || ' AND ' || format('(%%s ->> %%L) = ANY (%%L::text[])', claims, %s, %s);\n", quoteDataAPILiteral(dataAPIOrgRoleClaim), quoteDataAPILiteral("{"+strings.Join(s.writeRoles, ",")+"}"))
	fmt.Fprintf(&b, "  EXECUTE format('CREATE POLICY %%I ON %%s FOR SELECT USING (%%s)', %s, rel, condition);\n", quoteDataAPILiteral(name+"_read"))
	fmt.Fprintf(&b, "  EXECUTE format('CREATE POLICY %%I ON %%s FOR INSERT WITH CHECK (%%s)', %s, rel, writer);\n", quoteDataAPILiteral(name+"_insert"))
	fmt.Fprintf(&b, "  EXECUTE format('CREATE POLICY %%I ON %%s FOR UPDATE USING (%%s) WITH CHECK (%%s)', %s, rel, writer, writer);\n", quoteDataAPILiteral(name+"_update"))
	fmt.Fprintf(&b, "  EXECUTE format('CREATE POLICY %%I ON %%s FOR DELETE USING (%%s)', %s, rel, writer);\n", quoteDataAPILiteral(name+"_delete"))
	b.WriteString("END\n$gregale_policy$;\n")
	return b.String()
}

func quoteDataAPIIdent(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

func quoteDataAPILiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

// nextDataAPIMigrationName returns NNNN_<suffix>.sql after the highest
// numbered migration in dir, matching migrate.mjs's naming rule.
func nextDataAPIMigrationName(dir, suffix string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("%s is not readable; run from the project root or pass --migrations DIR", dir)
	}
	var numbers []int
	for _, e := range entries {
		if m := dataAPIMigrationNumber.FindStringSubmatch(e.Name()); m != nil {
			n, _ := strconv.Atoi(m[1])
			numbers = append(numbers, n)
		}
	}
	sort.Ints(numbers)
	next := 1
	if len(numbers) > 0 {
		next = numbers[len(numbers)-1] + 1
	}
	if next > 9999 {
		return "", errors.New("migration numbers are exhausted")
	}
	return fmt.Sprintf("%04d_%s.sql", next, suffix), nil
}
