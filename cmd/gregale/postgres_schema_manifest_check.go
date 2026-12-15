package main

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresschema"
	"golang.org/x/sync/errgroup"
)

type postgresSchemaManifestCheck struct {
	SchemaVersion  int                           `json:"schema_version"`
	ManifestSHA256 string                        `json:"manifest_sha256,omitempty"`
	ProjectID      string                        `json:"project_id,omitempty"`
	EnvironmentID  string                        `json:"environment_id,omitempty"`
	Status         string                        `json:"status"`
	Code           string                        `json:"code"`
	Detail         string                        `json:"detail"`
	NextAction     string                        `json:"next_action"`
	Databases      []postgresSchemaManifestEntry `json:"databases"`
	Candidate      *postgresSchemaCandidate      `json:"candidate,omitempty"`
}

type postgresSchemaManifestEntry struct {
	DatabaseID string                         `json:"database_id"`
	App        string                         `json:"app,omitempty"`
	Status     string                         `json:"status"`
	Code       string                         `json:"code"`
	Detail     string                         `json:"detail"`
	NextAction string                         `json:"next_action"`
	Changes    []postgresSchemaManifestChange `json:"changes"`
	snapshot   *postgresSchemaSnapshot
}

type postgresSchemaManifestChange struct {
	postgresschema.ObjectKey
	Action string `json:"action"`
}

func cmdPostgresSchemaCheckManifest(args []string) int {
	fs := newFlagSet("postgres schema compare", flag.ContinueOnError)
	path := fs.String("manifest", "", "reviewed destination PostgreSQL schema manifest")
	candidateDir := fs.String("candidate-dir", "", "new private directory for a candidate baseline bundle")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if *path == "" {
		PrintUsage(os.Stderr, "usage: gregale postgres schema compare --manifest FILE SNAPSHOT... [--candidate-dir DIR] [--json]", "postgres")
		return 1
	}
	result := postgresSchemaManifestCheck{SchemaVersion: 1, Databases: []postgresSchemaManifestEntry{}}
	if flagWasSet(fs, "candidate-dir") {
		result.Candidate = &postgresSchemaCandidate{
			Status: "not_published", Code: "schema_candidate_comparison_incomplete",
			Detail:              "A complete comparison with confirmed drift is required.",
			AffectedDatabaseIDs: []string{},
		}
	}
	manifest, err := readPromotionPostgresSchemaManifest(*path)
	if err != nil {
		return result.unknown("schema_manifest_invalid", "Use a reviewed version 1 PostgreSQL schema manifest.", "review_manifest")
	}
	result.ManifestSHA256, result.ProjectID, result.EnvironmentID = manifest.Fingerprint(), manifest.ProjectID, manifest.EnvironmentID
	if result.Candidate != nil {
		result.Candidate.ApprovedManifestSHA256 = result.ManifestSHA256
		dir, err := resolvePostgresSchemaBundleDirectory(*candidateDir)
		if err != nil {
			result.Candidate.Code, result.Candidate.Detail = "schema_candidate_destination_unavailable", err.Error()
			return result.unknown(result.Candidate.Code, result.Candidate.Detail, "review_candidate_destination")
		}
		result.Candidate.Directory = dir
	}
	snapshots, problem := readManifestSchemaSnapshots(*manifest, fs.Args(), readPostgresSchemaSnapshot)
	if problem != nil {
		return result.unknown(problem.code, problem.detail, problem.nextAction)
	}
	client, err := authedClient()
	if err != nil {
		return result.unknown("schema_target_unavailable", "Sign in to Gregale with access to the destination apps and databases.", "check_access")
	}
	organization := snapshots[0].Target.Organization
	if client.ProjectOrganization() != organization {
		return result.unknown("schema_workspace_mismatch", "Select the workspace recorded by the approved snapshots.", "select_workspace")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return result.check(ctx, client, snapshots)
}

// Read all local files once so every comparison uses the verified bytes even
// if a file changes while the catalogs are being read.
func readManifestSchemaSnapshots(manifest api.ProjectPromotionPostgresSchemaManifest, paths []string, read func(string) (postgresSchemaSnapshot, error)) ([]postgresSchemaSnapshot, *postgresSchemaProblem) {
	if len(paths) > api.MaxPromotionPostgresSchemaBaselines {
		return nil, &postgresSchemaProblem{"schema_snapshot_limit", "Supply one approved snapshot file per database in the manifest.", "review_snapshots"}
	}
	expected := make(map[string]string, len(manifest.Databases))
	for _, baseline := range manifest.Databases {
		expected[baseline.DatabaseID] = baseline.SHA256
	}
	snapshots := make([]postgresSchemaSnapshot, 0, len(paths))
	seen := make(map[string]bool, len(paths))
	for _, path := range paths {
		snapshot, err := read(path)
		if err != nil {
			return nil, &postgresSchemaProblem{"schema_snapshot_invalid", fmt.Sprintf("Use a complete version 1 snapshot at %q.", path), "review_snapshots"}
		}
		target := snapshot.Target
		if target.ProjectID != manifest.ProjectID || target.EnvironmentID != manifest.EnvironmentID || !api.ValidProjectEnvironmentSlug(target.Scope) {
			return nil, &postgresSchemaProblem{"schema_snapshot_target_mismatch", fmt.Sprintf("Snapshot %q must identify the manifest's named destination environment.", path), "review_snapshots"}
		}
		if len(snapshots) > 0 && (target.Scope != snapshots[0].Target.Scope || target.Organization != snapshots[0].Target.Organization) {
			return nil, &postgresSchemaProblem{"schema_snapshot_target_mismatch", fmt.Sprintf("Snapshot %q selects a different workspace or environment scope.", path), "review_snapshots"}
		}
		digest, expectedDatabase := expected[target.DatabaseID]
		switch {
		case !expectedDatabase:
			return nil, &postgresSchemaProblem{"schema_snapshot_unexpected", fmt.Sprintf("The database in snapshot %q is absent from the reviewed manifest.", path), "review_snapshots"}
		case seen[target.DatabaseID]:
			return nil, &postgresSchemaProblem{"schema_snapshot_duplicate", fmt.Sprintf("Supply one snapshot for database %s.", target.DatabaseID), "review_snapshots"}
		case postgresschema.Digest(snapshot.Objects) != digest:
			return nil, &postgresSchemaProblem{"schema_snapshot_digest_mismatch", fmt.Sprintf("Snapshot %q has a different digest from the approved baseline for database %s.", path, target.DatabaseID), "review_snapshots"}
		}
		seen[target.DatabaseID] = true
		snapshots = append(snapshots, snapshot)
	}
	for _, baseline := range manifest.Databases {
		if !seen[baseline.DatabaseID] {
			return nil, &postgresSchemaProblem{"schema_snapshot_missing", fmt.Sprintf("Supply the approved snapshot for database %s.", baseline.DatabaseID), "review_snapshots"}
		}
	}
	slices.SortFunc(snapshots, func(a, b postgresSchemaSnapshot) int { return cmp.Compare(a.Target.DatabaseID, b.Target.DatabaseID) })
	return snapshots, nil
}

func (result postgresSchemaManifestCheck) check(ctx context.Context, client *Client, snapshots []postgresSchemaSnapshot) int {
	discoveryCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	apps, err := client.ListApps(discoveryCtx)
	cancel()
	if err != nil {
		return result.unknown("schema_target_unavailable", "Check read access to the destination workspace's apps.", "check_access")
	}
	slugs := make(map[string]string, len(apps))
	for _, app := range apps {
		if api.ValidAppSlug(app.Slug) || api.IsPreviewAppSlug(app.Slug) {
			slugs[app.ID] = app.Slug
		}
	}
	result.Databases = make([]postgresSchemaManifestEntry, len(snapshots))
	var checks errgroup.Group
	checks.SetLimit(4)
	for i, snapshot := range snapshots {
		checks.Go(func() error {
			readCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			result.Databases[i] = checkManifestSchemaDatabase(readCtx, client, slugs[snapshot.Target.AppID], snapshot, result.Candidate != nil)
			return nil
		})
	}
	_ = checks.Wait()
	return result.summarize(ctx)
}

func checkManifestSchemaDatabase(ctx context.Context, client *Client, app string, baseline postgresSchemaSnapshot, capture bool) postgresSchemaManifestEntry {
	approved := baseline.Target
	entry := postgresSchemaManifestEntry{
		DatabaseID: approved.DatabaseID, App: app, Changes: []postgresSchemaManifestChange{},
	}
	if app == "" {
		return entry.unknown("schema_target_unavailable", "The approved snapshot's app is unavailable. Verify the destination binding.", "review_bindings")
	}
	target, err := resolvePostgresSchemaTarget(ctx, client, app, approved.Scope, approved.DatabaseID)
	if err != nil {
		return entry.unknown("schema_target_unavailable", "Verify the database binding and read access for the approved app and environment.", "review_bindings")
	}
	if target != approved {
		return entry.unknown("schema_baseline_target_mismatch", "The current database binding points to a different app or environment identity.", "review_bindings")
	}
	objects, problem := readCheckedPostgresSchema(ctx, client, app, approved.DatabaseID, target)
	if problem != nil {
		return entry.unknown(problem.code, problem.detail, problem.nextAction)
	}
	if capture {
		entry.snapshot = &postgresSchemaSnapshot{
			SchemaVersion: 1, Target: target, CapturedAt: time.Now().UTC(), Objects: objects,
		}
	}
	entry.Changes = summarizePostgresSchemaChanges(baseline.Objects, objects)
	if len(entry.Changes) > 0 {
		entry.Status, entry.Code, entry.NextAction = "drift", "schema_drift_detected", "review_drift"
		entry.Detail = "Review the changed schema objects against the approved snapshot."
		return entry
	}
	entry.Status, entry.Code, entry.NextAction = "match", "schema_matches_baseline", "none"
	entry.Detail = "The live public schema matches the approved snapshot."
	return entry
}

func summarizePostgresSchemaChanges(before, after []postgresschema.Object) []postgresSchemaManifestChange {
	diff := diffPostgresSchema(before, after)
	changes := make([]postgresSchemaManifestChange, len(diff))
	for i, change := range diff {
		changes[i] = postgresSchemaManifestChange{ObjectKey: change.ObjectKey, Action: change.Action}
	}
	return changes
}

func (entry postgresSchemaManifestEntry) unknown(code, detail, nextAction string) postgresSchemaManifestEntry {
	entry.Status, entry.Code, entry.Detail, entry.NextAction = "unknown", code, detail, nextAction
	return entry
}

func (result postgresSchemaManifestCheck) summarize(ctx context.Context) int {
	var matched, drifted, unknown int
	for _, entry := range result.Databases {
		switch entry.Status {
		case "match":
			matched++
		case "drift":
			drifted++
			if result.Candidate != nil {
				result.Candidate.AffectedDatabaseIDs = append(result.Candidate.AffectedDatabaseIDs, entry.DatabaseID)
			}
		default:
			unknown++
		}
	}
	result.Detail = fmt.Sprintf("%d matched, %d drifted, %d could not be verified.", matched, drifted, unknown)
	switch {
	case unknown > 0:
		return result.unknown("schema_manifest_check_incomplete", result.Detail, "inspect_results")
	case drifted > 0:
		result.Status, result.Code, result.NextAction = "drift", "schema_manifest_drift_detected", "review_drift"
		if result.Candidate != nil {
			candidate, err := preparePostgresSchemaCandidate(ctx, result)
			if err != nil {
				result.Candidate.Code, result.Candidate.Detail = "schema_candidate_write_failed", err.Error()
				result.NextAction = "review_candidate_destination"
				return result.render(2)
			}
			result.Candidate, result.NextAction = candidate, "review_candidate"
		}
		return result.render(1)
	default:
		result.Status, result.Code, result.NextAction = "match", "schema_manifest_matches_baselines", "none"
		if result.Candidate != nil {
			result.Candidate.Status, result.Candidate.Code = "unchanged", "schema_candidate_not_needed"
			result.Candidate.Detail = "All databases match the approved baseline."
		}
		return result.render(0)
	}
}

func (result postgresSchemaManifestCheck) unknown(code, detail, nextAction string) int {
	result.Status, result.Code, result.Detail, result.NextAction = "unknown", code, detail, nextAction
	return result.render(2)
}

func (result postgresSchemaManifestCheck) render(exit int) int {
	if jsonOutput {
		if err := writeJSON(result); err != nil {
			return printErr("Could not write schema manifest result", err)
		}
		return exit
	}
	_, _ = fmt.Fprintf(osStdout, "PostgreSQL schema manifest %s (%s)\n%s\n", result.Status, result.Code, result.Detail)
	if result.ManifestSHA256 != "" {
		_, _ = fmt.Fprintf(osStdout, "Manifest fingerprint %s\n", result.ManifestSHA256)
	}
	for _, entry := range result.Databases {
		_, _ = fmt.Fprintf(osStdout, "\n%s %s (%s)\n  %s\n", entry.DatabaseID, entry.Status, entry.Code, entry.Detail)
		for _, change := range entry.Changes {
			_, _ = fmt.Fprintf(osStdout, "  %s %s %q", change.Action, change.Kind, change.Relation)
			if change.Name != "" {
				_, _ = fmt.Fprintf(osStdout, " %q", change.Name)
			}
			_, _ = fmt.Fprintln(osStdout)
		}
	}
	if candidate := result.Candidate; candidate != nil {
		_, _ = fmt.Fprintf(osStdout, "\nCandidate %s (%s)\n%s\n", candidate.Status, candidate.Code, candidate.Detail)
		if candidate.ManifestPath != "" {
			_, _ = fmt.Fprintf(osStdout, "Candidate fingerprint %s\nManifest %q\nReview %q\n",
				candidate.CandidateManifestSHA256, candidate.ManifestPath, candidate.ReviewPath)
		}
	}
	return exit
}
