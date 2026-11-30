package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

type postgresMigrationPreflightReport struct {
	App            string                        `json:"app,omitempty"`
	Root           string                        `json:"root"`
	BaseSHA        string                        `json:"base_sha,omitempty"`
	HeadSHA        string                        `json:"head_sha,omitempty"`
	Status         string                        `json:"status"`
	BaseMigrations int                           `json:"base_migrations"`
	NewMigrations  int                           `json:"new_migrations"`
	Findings       []postgresrehearsal.PRFinding `json:"findings"`
}

func cmdPostgresMigrationPreflight(args []string) int {
	fs := newFlagSet("postgres migration preflight", flag.ContinueOnError)
	app := fs.String("app", "", "app slug to include in the report")
	root := fs.String("root", ".", "app source directory relative to the Git repository root")
	base := fs.String("base-ref", "", "local Git ref for the deployed base commit")
	head := fs.String("head-ref", "HEAD", "local Git ref for the candidate commit")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if *base == "" || *head == "" || *root == "" || *app != "" && !api.ValidAppSlug(*app) || fs.NArg() != 0 {
		PrintUsage(osStderr, "usage: gregale postgres migration preflight --base-ref REF [--head-ref REF] [--app SLUG] [--root DIR]", "postgres")
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, gitMetadataTimeout)
	defer cancel()
	report := inspectPostgresMigrationPreflight(ctx, *app, path.Clean(*root), *base, *head)
	if jsonOutput {
		if exit := jsonOut(json.NewEncoder(osStdout).Encode(report)); exit != 0 {
			return exit
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "PostgreSQL rehearsal preflight: %s\nSource directory: %q\n", report.Status, report.Root)
		if report.BaseSHA != "" {
			_, _ = fmt.Fprintf(osStdout, "Base: %s\n", report.BaseSHA)
		}
		if report.HeadSHA != "" {
			_, _ = fmt.Fprintf(osStdout, "Candidate: %s\n", report.HeadSHA)
		}
		if report.Status == "ready" {
			_, _ = fmt.Fprintf(osStdout, "Migrations: %d base, %d new\n", report.BaseMigrations, report.NewMigrations)
		}
		for _, finding := range report.Findings {
			_, _ = fmt.Fprintln(osStdout, finding.Code)
			if finding.Path != "" {
				_, _ = fmt.Fprintf(osStdout, "  File: %q\n", finding.Path)
			}
			if finding.Revision != "" {
				_, _ = fmt.Fprintf(osStdout, "  Revision: %s\n", finding.Revision)
			}
			_, _ = fmt.Fprintf(osStdout, "  %s\n", finding.NextAction)
		}
	}
	if report.Status == "blocked" {
		return 1
	}
	return 0
}

func inspectPostgresMigrationPreflight(ctx context.Context, app, root, baseRef, headRef string) postgresMigrationPreflightReport {
	report := postgresMigrationPreflightReport{App: app, Root: root, Status: "blocked", Findings: []postgresrehearsal.PRFinding{}}
	addFinding := func(finding postgresrehearsal.PRFinding) postgresMigrationPreflightReport {
		if finding.Path != "" {
			finding.Path = path.Join(root, finding.Path)
		}
		report.Findings = append(report.Findings, finding)
		return report
	}
	if !validPostgresMigrationRoot(root) {
		return addFinding(postgresrehearsal.PRFinding{Code: "invalid_app_root",
			NextAction: "Use the app's repository-relative source directory, or '.' for the repository root."})
	}
	repo, err := gitRootFromCwd("")
	if err != nil {
		return addFinding(postgresrehearsal.PRFinding{Code: "local_repository_unavailable",
			NextAction: "Run preflight from a local Git checkout that contains both commits."})
	}
	revisions := []struct {
		role, ref string
		sha       *string
	}{
		{"base", baseRef, &report.BaseSHA},
		{"head", headRef, &report.HeadSHA},
	}
	for _, rev := range revisions {
		resolved, err := resolveTestRehearsalRevision(ctx, repo, rev.ref)
		if err != nil {
			return addFinding(postgresrehearsal.PRFinding{Code: "local_ref_unavailable", Revision: rev.role,
				NextAction: "Make the referenced commit available in this checkout or pass an existing local ref."})
		}
		if len(resolved.Commit) != 40 {
			return addFinding(postgresrehearsal.PRFinding{Code: "unsupported_commit_sha", Revision: rev.role,
				NextAction: "Use a checkout with full SHA-1 commit IDs for the GitHub rehearsal."})
		}
		*rev.sha = resolved.Commit
	}

	var base, head postgresrehearsal.PRSource
	for i, rev := range revisions {
		source, finding := readLocalPostgresRehearsalSource(ctx, repo, *rev.sha, root, rev.role)
		if finding != nil {
			return addFinding(*finding)
		}
		if i == 0 {
			base = source
			if base.Config == nil {
				break
			}
		} else {
			head = source
		}
	}
	plan, err := postgresrehearsal.BuildPRPlan(base, head, uuid.NewString(), report.BaseSHA, report.HeadSHA)
	if err != nil {
		if errors.Is(err, postgresrehearsal.ErrPRNoMigration) || errors.Is(err, postgresrehearsal.ErrPRNotOptedIn) {
			report.Status = "skipped"
		}
		var problem *postgresrehearsal.PRInputError
		if errors.As(err, &problem) {
			return addFinding(problem.PRFinding)
		}
		return addFinding(postgresrehearsal.PRFinding{Code: "invalid_rehearsal_plan",
			NextAction: "Review the migration, seed, and smoke inputs for these commits."})
	}
	report.Status = "ready"
	report.BaseMigrations, report.NewMigrations = len(plan.BaseMigrations), len(plan.HeadMigrations)
	return report
}

func validPostgresMigrationRoot(root string) bool {
	return root != "" && root != ".." && !path.IsAbs(root) && !strings.HasPrefix(root, "../") && !strings.ContainsAny(root, "\\\x00\r\n")
}

func readLocalPostgresRehearsalSource(ctx context.Context, repo, sha, root, revision string) (postgresrehearsal.PRSource, *postgresrehearsal.PRFinding) {
	source := postgresrehearsal.PRSource{}
	// Force Git's built-in compressor so a configured archive command cannot
	// run during this read-only check.
	cmd := rehearsalGitCommand(ctx, repo, "-c", "tar.tar.gz.command=git archive gzip", "archive", "--format=tar.gz", "--prefix=source/", sha)
	pipe, err := cmd.StdoutPipe()
	unavailable := &postgresrehearsal.PRFinding{Code: "local_archive_unavailable", Revision: revision,
		NextAction: "Check that all Git objects for this revision are available locally, then retry."}
	if err != nil {
		return source, unavailable
	}
	defer func() { _ = pipe.Close() }()
	if err := cmd.Start(); err != nil {
		return source, unavailable
	}
	packed, readErr := io.ReadAll(io.LimitReader(pipe, postgresrehearsal.PRMaxArchiveBytes+1))
	if readErr != nil || len(packed) > postgresrehearsal.PRMaxArchiveBytes {
		_ = pipe.Close()
	}
	waitErr := cmd.Wait()
	if len(packed) > postgresrehearsal.PRMaxArchiveBytes {
		return source, &postgresrehearsal.PRFinding{Code: "compressed_archive_too_large", Revision: revision,
			NextAction: "Keep the compressed repository archive within 16 MiB."}
	}
	if readErr != nil || waitErr != nil {
		return source, unavailable
	}
	source, err = postgresrehearsal.ReadPRSource(bytes.NewReader(packed), root, revision == "base")
	if err != nil {
		var problem *postgresrehearsal.PRInputError
		if errors.As(err, &problem) {
			return source, &problem.PRFinding
		}
		return source, &postgresrehearsal.PRFinding{Code: "invalid_rehearsal_archive", Revision: revision,
			NextAction: "Check that the repository can be archived and the expanded archive fits within 64 MiB."}
	}
	if !source.AppDirectoryFound {
		return source, &postgresrehearsal.PRFinding{Code: "app_root_missing", Revision: revision, Path: ".",
			NextAction: "Pass the app's repository-relative source directory as --root. The directory must exist in this commit."}
	}
	return source, nil
}
