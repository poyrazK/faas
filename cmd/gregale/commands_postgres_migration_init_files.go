package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
	pgq "github.com/pganalyze/pg_query_go/v6"
	pgquery "github.com/wasilibs/go-pgquery"
	"google.golang.org/protobuf/reflect/protopath"
	"google.golang.org/protobuf/reflect/protorange"
	"google.golang.org/protobuf/reflect/protoreflect"
)

type postgresMigrationInitInput struct {
	name, source, flag, action string
	contents                   []byte
}

func openPostgresMigrationInitRoot(sourceDir string) (*os.Root, error) {
	if !validPostgresMigrationRoot(sourceDir) {
		return nil, errors.New("invalid app source directory")
	}
	repo, err := gitRootFromCwd("")
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(repo)
	if err != nil || sourceDir == "." {
		return root, err
	}
	for _, component := range strings.Split(sourceDir, "/") {
		child, err := openArtifactTaskDirectory(root, component)
		_ = root.Close()
		if err != nil {
			return nil, err
		}
		root = child
	}
	return root, nil
}

func readPostgresMigrationInitFile(root *os.Root, name string) ([]byte, error) {
	return readCustomerOperationSourceFile(root, filepath.FromSlash(name), postgresrehearsal.MaxPlanSQLBytes)
}

func readPostgresMigrationInitInput(name string) ([]byte, error) {
	absolute, err := filepath.Abs(name)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(filepath.Dir(absolute))
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return readPostgresMigrationInitFile(root, filepath.Base(absolute))
}

func (f *postgresMigrationInitInput) inspect(root *os.Root, report *postgresMigrationInitReport) {
	existing, err := readPostgresMigrationInitFile(root, f.name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		f.action = "conflict"
		report.addIssue("blocked", "rehearsal_file_unreadable", f.name, "Use a readable regular SQL file inside the app directory.")
		return
	}
	if err == nil {
		f.action, f.contents = "reuse", existing
	} else if f.source == "" {
		f.action = "provide"
		report.addIssue("needs_input", "rehearsal_sql_required", f.name, "Add app-specific SQL at this path or supply it with "+f.flag+".")
		return
	}
	if f.source != "" {
		supplied, err := readPostgresMigrationInitInput(f.source)
		if err != nil {
			f.action = "conflict"
			report.addIssue("blocked", "rehearsal_input_unreadable", f.name, "Pass a readable regular SQL file of at most 256 KiB to "+f.flag+".")
			return
		}
		if f.action == "reuse" && !bytes.Equal(existing, supplied) {
			f.action = "conflict"
			report.addIssue("blocked", "rehearsal_file_conflict", f.name, "Keep the existing file or review and edit it before running init again.")
			return
		}
		if f.action != "reuse" {
			f.action, f.contents = "create", supplied
		}
	}
	if len(bytes.TrimSpace(f.contents)) == 0 || bytes.IndexByte(f.contents, 0) >= 0 {
		f.action = "conflict"
		report.addIssue("blocked", "invalid_rehearsal_sql", f.name, "Supply nonempty SQL without NUL bytes.")
		return
	}
	if f.name == postgresrehearsal.PRSmokePath && !isPostgresMigrationSmokeAssertion(f.contents) {
		f.action = "conflict"
		report.addIssue("blocked", "invalid_smoke_assertion", f.name, "Supply one SELECT that checks application data or schema and returns one boolean.")
	}
}

// Exclude constant-only placeholders. The hosted rehearsal evaluates the
// assertion against the real schema and checks the result's type and shape.
func isPostgresMigrationSmokeAssertion(sql []byte) bool {
	tree, err := pgquery.Parse(string(sql))
	if err != nil || len(tree.GetStmts()) != 1 {
		return false
	}
	query := tree.Stmts[0].GetStmt().GetSelectStmt()
	if query == nil || query.GetIntoClause() != nil {
		return false
	}
	constantOnly := true
	_ = protorange.Range(query.ProtoReflect(), func(values protopath.Values) error {
		if message, ok := values.Index(-1).Value.Interface().(protoreflect.Message); ok {
			switch message.Interface().(type) {
			case *pgq.RangeVar, *pgq.FuncCall, *pgq.ColumnRef:
				constantOnly = false
				return protorange.Terminate
			}
		}
		return nil
	})
	return !constantOnly
}

func applyPostgresMigrationInit(ctx context.Context, root *os.Root, files []postgresMigrationInitInput, report *postgresMigrationInitReport) {
	for i := range files {
		file := &files[i]
		if file.action == "reuse" && !matchesPostgresMigrationInitFile(root, file.name, file.contents) {
			file.action = "conflict"
			report.addIssue("blocked", "rehearsal_file_changed", file.name, "Review the changed file and rerun the preview.")
			return
		}
	}
	// Publish the configuration last so a failed write cannot opt in an
	// app whose newly requested fixture or assertion is still missing.
	for i := range files {
		file := &files[i]
		if file.action == "reuse" {
			continue
		}
		action, err := publishPostgresMigrationInitFile(ctx, root, *file)
		if err != nil {
			file.action = "conflict"
			report.addIssue("blocked", "rehearsal_file_not_created", file.name, "Check the destination and permissions, then rerun the preview. Completed files can be reused.")
			return
		}
		file.action = action
	}
	report.Status = "applied"
	report.NextAction = "Review and merge the rehearsal files into the linked production branch, then run preflight for the first migration PR."
}

func matchesPostgresMigrationInitFile(root *os.Root, name string, expected []byte) bool {
	current, err := readPostgresMigrationInitFile(root, name)
	return err == nil && bytes.Equal(current, expected)
}

func publishPostgresMigrationInitFile(ctx context.Context, root *os.Root, input postgresMigrationInitInput) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	name := filepath.FromSlash(input.name)
	parent := filepath.Dir(name)
	if err := root.Mkdir(parent, 0755); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	dir, err := openArtifactTaskDirectory(root, parent)
	if err != nil {
		return "", err
	}
	defer func() { _ = dir.Close() }()
	temporary := ".postgres-rehearsal-" + uuid.NewString() + ".tmp"
	f, err := dir.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return "", err
	}
	defer func() { _ = dir.Remove(temporary) }()
	_, writeErr := f.Write(input.contents)
	syncErr := f.Sync()
	if err := errors.Join(writeErr, syncErr, f.Close()); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	target := filepath.Base(name)
	if err := dir.Link(temporary, target); err != nil {
		if errors.Is(err, os.ErrExist) && matchesPostgresMigrationInitFile(dir, target, input.contents) {
			return "reuse", nil
		}
		return "", err
	}
	return "created", nil
}
