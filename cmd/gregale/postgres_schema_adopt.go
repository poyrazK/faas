package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/onebox-faas/faas/pkg/safetext"
)

const postgresSchemaAdoptionRecord = "adoption.json"

var errPostgresSchemaApprovedBaselineChanged = errors.New("the approved manifest changed during adoption")

type postgresSchemaAdoption struct {
	SchemaVersion                  int      `json:"schema_version"`
	Status                         string   `json:"status"`
	Code                           string   `json:"code"`
	Detail                         string   `json:"detail"`
	ProjectID                      string   `json:"project_id,omitempty"`
	EnvironmentID                  string   `json:"environment_id,omitempty"`
	ApprovedManifestSHA256         string   `json:"approved_manifest_sha256,omitempty"`
	ReviewedApprovedManifestSHA256 string   `json:"reviewed_approved_manifest_sha256,omitempty"`
	CandidateManifestSHA256        string   `json:"candidate_manifest_sha256,omitempty"`
	AffectedDatabaseIDs            []string `json:"affected_database_ids"`
	ManifestPath                   string   `json:"manifest_path,omitempty"`
	ReceiptPath                    string   `json:"receipt_path,omitempty"`
	PreflightArgs                  []string `json:"preflight_args,omitempty"`
}

func cmdPostgresSchemaAdopt(args []string) int {
	fs := newFlagSet("postgres schema adopt", flag.ContinueOnError)
	approvedPath := fs.String("manifest", "", "current approved PostgreSQL schema manifest")
	expected := fs.String("expected-candidate-sha256", "", "candidate manifest fingerprint confirmed during review")
	output := fs.String("out", "", "new directory for the adopted baseline")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if *approvedPath == "" || *output == "" || !flagWasSet(fs, "expected-candidate-sha256") || fs.NArg() < 2 {
		PrintUsage(os.Stderr, "usage: gregale postgres schema adopt CANDIDATE_DIR --manifest FILE APPROVED_SNAPSHOT... --expected-candidate-sha256 SHA256 --out DIR [--json]", "postgres")
		return 1
	}
	verified := verifyPostgresSchemaCandidate(fs.Arg(0), *approvedPath, fs.Args()[1:], expected)
	receipt := postgresSchemaAdoption{
		SchemaVersion: 1, Status: verified.Status, Code: verified.Code, Detail: verified.Detail,
		ProjectID: verified.ProjectID, EnvironmentID: verified.EnvironmentID,
		ApprovedManifestSHA256: verified.ApprovedManifestSHA256, ReviewedApprovedManifestSHA256: verified.ReviewedApprovedManifestSHA256,
		CandidateManifestSHA256: verified.CandidateManifestSHA256, AffectedDatabaseIDs: verified.AffectedDatabaseIDs,
	}
	if verified.Status == "blocked" {
		return receipt.render(2)
	}
	directory, err := resolvePostgresSchemaBundleDirectory(*output)
	if err != nil {
		return receipt.blocked("adoption_directory_unavailable", err.Error())
	}
	return receipt.publish(directory, *approvedPath, verified)
}

func (receipt postgresSchemaAdoption) publish(directory, approvedPath string, verified postgresSchemaVerification) int {
	published := receipt
	published.Status, published.Code = "adopted", "schema_baseline_adopted"
	published.Detail = "Saved the approved baseline and private snapshots. Run live preflight with the adopted manifest."
	published.ManifestPath = filepath.Join(directory, postgresSchemaCandidateManifest)
	published.ReceiptPath = filepath.Join(directory, postgresSchemaAdoptionRecord)
	target := verified.snapshots[0].Target
	published.PreflightArgs = []string{"gregale"}
	if target.Organization != "" {
		published.PreflightArgs = append(published.PreflightArgs, "--org", target.Organization)
	}
	published.PreflightArgs = append(published.PreflightArgs, "environment", "preview", "PROJECT", "--from", "SOURCE", "--to", target.Scope,
		"--postgres-schema-baselines", published.ManifestPath, "--json")
	bundle := postgresSchemaBundle{
		manifest: *verified.manifest, snapshots: verified.snapshots,
		record: published, recordName: postgresSchemaAdoptionRecord,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := bundle.publish(ctx, directory, func() error {
		current, err := readPromotionPostgresSchemaManifest(approvedPath)
		if err != nil {
			return errPostgresSchemaApprovedBaselineChanged
		}
		receipt.ApprovedManifestSHA256 = current.Fingerprint()
		if receipt.ApprovedManifestSHA256 != verified.ApprovedManifestSHA256 {
			return errPostgresSchemaApprovedBaselineChanged
		}
		return nil
	})
	switch {
	case errors.Is(err, errPostgresSchemaApprovedBaselineChanged):
		return receipt.blocked("approved_baseline_changed", "The current approved manifest changed during adoption. Generate a candidate from the current baseline and review it again.")
	case errors.Is(err, os.ErrExist):
		return receipt.blocked("adoption_directory_unavailable", "Choose a new directory for the adopted baseline.")
	case err != nil:
		return receipt.blocked("schema_adoption_write_failed", fmt.Sprintf("Could not save the adopted baseline: %v", err))
	default:
		return published.render(0)
	}
}

func (receipt postgresSchemaAdoption) blocked(code, detail string) int {
	receipt.Status, receipt.Code, receipt.Detail = "blocked", code, detail
	return receipt.render(2)
}

func (receipt postgresSchemaAdoption) render(exit int) int {
	if jsonOutput {
		if err := writeJSON(receipt); err != nil {
			return printErr("Could not write schema adoption receipt", err)
		}
		return exit
	}
	_, _ = fmt.Fprintf(osStdout, "PostgreSQL schema adoption %s (%s)\n%s\n", receipt.Status, receipt.Code, receipt.Detail)
	if exit == 0 {
		_, _ = fmt.Fprintf(osStdout, "Previous manifest fingerprint %s\nAdopted manifest fingerprint %s\nReceipt %q\n",
			receipt.ApprovedManifestSHA256, receipt.CandidateManifestSHA256, receipt.ReceiptPath)
		args := make([]string, len(receipt.PreflightArgs))
		for i, arg := range receipt.PreflightArgs {
			args[i] = safetext.ShellSingleQuote(arg)
		}
		_, _ = fmt.Fprintf(osStdout, "Replace PROJECT and SOURCE with the project and source environment slugs.\n  %s\n", strings.Join(args, " "))
	}
	return exit
}
