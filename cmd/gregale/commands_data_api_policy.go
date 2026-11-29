// adr: 20261129120000 — starter row-level security policies as reviewed migrations.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	dataAPIPolicyIdent     = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)
	dataAPIPolicyClaim     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.:-]{0,127}$`)
	dataAPIMigrationNumber = regexp.MustCompile(`^(\d{4})_[a-z0-9_]+\.sql$`)
)

// dataAPIPolicySpec is one starter RLS migration for one table.
type dataAPIPolicySpec struct {
	schema, table             string
	ownerColumn, tenantColumn string
	tenantClaim               string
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
	claim := fs.String("tenant-claim", "tenant", "JWT claim compared with --tenant-column")
	public := fs.Bool("public-read", false, "anyone the API admits may read every row; writes need another policy")
	migrations := fs.String("migrations", dataAPIDefaultMigrationsDir, "migration directory whose sql/ receives the file")
	printOnly := fs.Bool("print", false, "print the migration instead of writing it")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	spec, err := parseDataAPIPolicySpec(fs.Args(), *owner, *tenant, *claim, *public)
	if err != nil {
		PrintUsage(os.Stderr, "usage: gregale data-api policy add SCHEMA.TABLE (--owner-column COLUMN | --tenant-column COLUMN | --public-read) [--migrations DIR] [--print]", "data-api")
		return printErr("Invalid policy", err)
	}
	sql := renderDataAPIPolicy(spec)
	if *printOnly {
		fmt.Fprint(osStdout, sql)
		return 0
	}
	dir := filepath.Join(*migrations, "sql")
	name, err := nextDataAPIMigrationName(dir, "rls_"+spec.table)
	if err != nil {
		return printErr("Could not choose a migration file", err)
	}
	path := filepath.Join(dir, name)
	// O_EXCL: never replace a file another tool wrote meanwhile.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return printErr("Could not write the migration", err)
	}
	if _, err = f.WriteString(sql); err == nil {
		err = f.Close()
	} else {
		_ = f.Close()
	}
	if err != nil {
		_ = os.Remove(path)
		return printErr("Could not write the migration", err)
	}
	next := "review it, then ship it with `gregale data-api deploy NAME`"
	if spec.publicRead {
		next += " and allow anonymous reads with `gregale data-api configure NAME --public-read " + spec.schema + "." + spec.table + "`"
	}
	PrintOK(osStdout, "Wrote %s; %s", path, next)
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
	b.WriteString("  column_type text;\n  condition text := '';\nBEGIN\n")
	for i, p := range pairs {
		fmt.Fprintf(&b, "  SELECT format_type(atttypid, atttypmod) INTO column_type FROM pg_attribute\n    WHERE attrelid = rel AND attname = %s AND attnum > 0 AND NOT attisdropped;\n", quoteDataAPILiteral(p.column))
		fmt.Fprintf(&b, "  IF column_type IS NULL THEN RAISE EXCEPTION '%%.%% has no column %%', %s, %s, %s; END IF;\n", quoteDataAPILiteral(s.schema), quoteDataAPILiteral(s.table), quoteDataAPILiteral(p.column))
		sep := ""
		if i > 0 {
			sep = "condition || ' AND ' || "
		}
		fmt.Fprintf(&b, "  condition := %sformat('%%I = (%%s ->> %%L)::%%s', %s, claims, %s, column_type);\n", sep, quoteDataAPILiteral(p.column), quoteDataAPILiteral(p.claim))
	}
	fmt.Fprintf(&b, "  EXECUTE format('DROP POLICY IF EXISTS %%I ON %%s', %s, rel);\n", quoteDataAPILiteral(name))
	fmt.Fprintf(&b, "  EXECUTE format('CREATE POLICY %%I ON %%s USING (%%s) WITH CHECK (%%s)', %s, rel, condition, condition);\n", quoteDataAPILiteral(name))
	b.WriteString("END\n$gregale_policy$;\n")
	return b.String()
}

func quoteDataAPIIdent(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

func quoteDataAPILiteral(value string) string { return "'" + strings.ReplaceAll(value, "'", "''") + "'" }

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
