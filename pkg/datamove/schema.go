package datamove

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Tools locates the PostgreSQL client programs the move runs locally.
type Tools struct {
	PgDump, PgRestore string
}

// FindTools resolves pg_dump and pg_restore from dir (if set) or PATH.
func FindTools(dir string) (Tools, error) {
	find := func(name string) (string, error) {
		if dir != "" {
			return exec.LookPath(filepath.Join(dir, name))
		}
		return exec.LookPath(name)
	}
	dump, err := find("pg_dump")
	if err != nil {
		return Tools{}, errors.New("pg_dump is not installed: install the PostgreSQL client tools (the same or a newer major version than the source), or pass --pg-bin DIR")
	}
	restore, err := find("pg_restore")
	if err != nil {
		return Tools{}, errors.New("pg_restore is not installed: install the PostgreSQL client tools, or pass --pg-bin DIR")
	}
	return Tools{PgDump: dump, PgRestore: restore}, nil
}

// Schema is the source's DDL split where the data goes in between: pre-data
// creates types, tables, views and functions; post-data adds indexes,
// constraints and triggers once rows are loaded, as pg_restore does.
type Schema struct {
	PreData, PostData string
	// Grants counts the GRANT entries left out; the Data API grants its own.
	Grants int
}

// skippedTOC are entry types the move never restores: schemas are created
// with IF NOT EXISTS beforehand (public always exists), policies are
// translated separately, grants and ownership belong to the target, and
// publications and event triggers are platform plumbing.
var skippedTOC = []string{"SCHEMA", "POLICY", "ACL", "DEFAULT ACL", "PUBLICATION", "PUBLICATION TABLE", "PUBLICATION TABLES IN SCHEMA", "EVENT TRIGGER", "SUBSCRIPTION"}

// DumpSchema runs pg_dump against the exported snapshot, so the DDL matches
// the rows COPY reads, and splits it into restorable sections without the
// entries inv.Skip and skippedTOC name.
func (t Tools) DumpSchema(ctx context.Context, sourceURL, snapshot string, inv *Inventory) (Schema, error) {
	dir, err := os.MkdirTemp("", "gregale-move-")
	if err != nil {
		return Schema{}, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	archive := filepath.Join(dir, "schema.dump")
	dsn, password, err := splitPassword(sourceURL)
	if err != nil {
		return Schema{}, err
	}
	args := []string{"--schema-only", "--format=custom", "--no-owner", "--no-publications", "--no-subscriptions", "--snapshot=" + snapshot, "--file=" + archive, "--dbname=" + dsn}
	for _, s := range inv.Schemas {
		// A quoted pattern matches the name exactly: unquoted, pg_dump would
		// lower-case it and read * ? . as wildcards.
		args = append(args, "--schema=\""+strings.ReplaceAll(s, "\"", "\"\"")+"\"")
	}
	if _, err := run(ctx, t.PgDump, password, args...); err != nil {
		return Schema{}, fmt.Errorf("pg_dump: %w", err)
	}
	list, err := run(ctx, t.PgRestore, "", "--list", archive)
	if err != nil {
		return Schema{}, fmt.Errorf("pg_restore --list: %w", err)
	}
	kept, grants := FilterTOC(list, inv.Skip)
	listFile := filepath.Join(dir, "schema.list")
	if err := os.WriteFile(listFile, kept, 0o600); err != nil {
		return Schema{}, err
	}
	var out Schema
	out.Grants = grants
	for _, section := range []struct {
		name string
		into *string
	}{{"pre-data", &out.PreData}, {"post-data", &out.PostData}} {
		sql, err := run(ctx, t.PgRestore, "", "--no-owner", "--no-privileges", "--section="+section.name, "--use-list="+listFile, "--file=-", archive)
		if err != nil {
			return Schema{}, fmt.Errorf("pg_restore --section=%s: %w", section.name, err)
		}
		*section.into = StripMeta(string(sql))
	}
	return out, nil
}

// FilterTOC comments out list entries the move must not restore. A list
// line reads "ID; CATALOG-OID OBJECT-OID TYPE SCHEMA NAME OWNER".
func FilterTOC(list []byte, skip map[uint32]Problem) ([]byte, int) {
	var lines []string
	sc := bufio.NewScanner(bytes.NewReader(list))
	sc.Buffer(make([]byte, 0, 64<<10), 16<<20)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	// A comment on a skipped object or a policy would fail to restore. Its
	// entry names the object, not its OID, so each object skipped by OID is
	// keyed by its own name (the field before the owner) with the fields
	// that hold its schema.
	skipped := map[string][]string{}
	grants := 0
	keep := make([]bool, len(lines))
	for i, line := range lines {
		fields := tocFields(line)
		keep[i] = fields == nil || keepTOC(fields, skip, &grants)
		if !keep[i] && len(fields) >= 5 && skippedByOID(fields, skip) {
			skipped[fields[len(fields)-2]] = fields[3 : len(fields)-2]
		}
	}
	var out bytes.Buffer
	for i, line := range lines {
		if fields := tocFields(line); keep[i] && len(fields) >= 6 && fields[2] == "COMMENT" {
			// Extension comments belong to the extension's owner.
			keep[i] = fields[4] != "POLICY" && fields[4] != "EXTENSION" && (fields[4] != "SCHEMA" || fields[5] != "public") && !commentsOnSkipped(fields, skipped)
		}
		if !keep[i] {
			out.WriteString(";")
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}
	return out.Bytes(), grants
}

// commentsOnSkipped reports whether a COMMENT entry ("COMMENT SCHEMA KIND
// NAME… OWNER") names a skipped object in the same schema.
func commentsOnSkipped(fields []string, skipped map[string][]string) bool {
	for _, name := range fields[5 : len(fields)-1] {
		// A column comment names "relation.column".
		relation, _, _ := strings.Cut(name, ".")
		if where, ok := skipped[relation]; ok && slices.Contains(where, fields[3]) {
			return true
		}
	}
	return false
}

// tocFields splits an entry after "ID; ", or returns nil for a comment line.
func tocFields(line string) []string {
	if strings.HasPrefix(line, ";") {
		return nil
	}
	_, rest, ok := strings.Cut(line, "; ")
	if !ok {
		return nil
	}
	if fields := strings.Fields(rest); len(fields) >= 3 {
		return fields
	}
	return nil
}

func skippedByOID(fields []string, skip map[uint32]Problem) bool {
	oid, err := strconv.ParseUint(fields[1], 10, 32)
	_, ok := skip[uint32(oid)]
	return err == nil && ok
}

func keepTOC(fields []string, skip map[uint32]Problem, grants *int) bool {
	if skippedByOID(fields, skip) {
		return false
	}
	kind := strings.Join(fields[2:], " ")
	for _, t := range skippedTOC {
		if strings.HasPrefix(kind, t+" ") {
			if t == "ACL" || t == "DEFAULT ACL" {
				*grants++
			}
			return false
		}
	}
	return true
}

// StripMeta removes psql meta-commands (\restrict, \unrestrict) that newer
// pg_restore writes into plain SQL; the server would reject them.
func StripMeta(sql string) string {
	var b strings.Builder
	for _, line := range strings.SplitAfter(sql, "\n") {
		// Only these two: a function body or string may hold a line that
		// starts with a backslash, and that line is SQL.
		if strings.HasPrefix(line, `\restrict `) || strings.HasPrefix(line, `\unrestrict `) {
			continue
		}
		b.WriteString(line)
	}
	return b.String()
}

// DropUnknownSettings removes the dump's `SET name = value;` lines for
// settings the target server lacks: pg_dump 17 writes SET
// transaction_timeout, which PostgreSQL 16 rejects, and one failed
// statement would roll the whole move back.
// Only the header pg_restore writes before the first statement is touched:
// a "SET" line inside a function body (UPDATE ... SET n = n + 1) is SQL.
func DropUnknownSettings(sql string, known map[string]bool) string {
	var b strings.Builder
	header := true
	for _, line := range strings.SplitAfter(sql, "\n") {
		trimmed := strings.TrimSpace(line)
		if header && trimmed != "" && !strings.HasPrefix(trimmed, "--") && !strings.HasPrefix(line, "SET ") && !strings.HasPrefix(line, "SELECT pg_catalog.set_config(") {
			header = false
		}
		if rest, ok := strings.CutPrefix(line, "SET "); ok && header {
			name, _, _ := strings.Cut(rest, " ")
			if !known[strings.ToLower(name)] {
				continue
			}
		}
		b.WriteString(line)
	}
	return b.String()
}

// splitPassword keeps the password out of the command line: it travels in
// PGPASSWORD instead.
func splitPassword(raw string) (string, string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return "", "", errors.New("the source must be a postgres:// URL")
	}
	password := ""
	if u.User != nil {
		password, _ = u.User.Password()
		u.User = url.User(u.User.Username())
	}
	return u.String(), password, nil
}

func run(ctx context.Context, program, password string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Env = os.Environ()
	if password != "" {
		cmd.Env = append(cmd.Env, "PGPASSWORD="+password)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, errors.New(msg)
	}
	return out, nil
}
