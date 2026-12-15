package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresschema"
)

const (
	postgresSchemaCandidateManifest = "postgres-schema.json"
	postgresSchemaCandidateReview   = "review.json"
	postgresSchemaCandidateSnaps    = "snapshots"
	// A report can contain one removal and one addition per catalog row,
	// with space for JSON-escaped identifiers and formatted metadata.
	maxPostgresSchemaReviewBytes = api.MaxPromotionPostgresSchemaBaselines * (2 << 20)
)

type postgresSchemaCandidate struct {
	Status                  string   `json:"status"`
	Code                    string   `json:"code"`
	Detail                  string   `json:"detail"`
	Directory               string   `json:"directory,omitempty"`
	ApprovedManifestSHA256  string   `json:"approved_manifest_sha256,omitempty"`
	CandidateManifestSHA256 string   `json:"candidate_manifest_sha256,omitempty"`
	AffectedDatabaseIDs     []string `json:"affected_database_ids"`
	ManifestPath            string   `json:"manifest_path,omitempty"`
	ReviewPath              string   `json:"review_path,omitempty"`
}

func preparePostgresSchemaCandidate(ctx context.Context, result postgresSchemaManifestCheck) (*postgresSchemaCandidate, error) {
	manifest := api.ProjectPromotionPostgresSchemaManifest{
		SchemaVersion: 1, ProjectID: result.ProjectID, EnvironmentID: result.EnvironmentID,
		Databases: make([]api.ProjectPromotionPostgresSchemaBaseline, 0, len(result.Databases)),
	}
	snapshots := make([]postgresSchemaSnapshot, 0, len(result.Databases))
	for _, entry := range result.Databases {
		if entry.snapshot == nil {
			return nil, fmt.Errorf("verified catalog evidence for database %s is unavailable", entry.DatabaseID)
		}
		manifest.Databases = append(manifest.Databases, api.ProjectPromotionPostgresSchemaBaseline{
			DatabaseID: entry.DatabaseID, SHA256: postgresschema.Digest(entry.snapshot.Objects),
		})
		snapshots = append(snapshots, *entry.snapshot)
	}
	if !manifest.Valid() {
		return nil, errors.New("the captured snapshots do not form a valid candidate manifest")
	}
	candidate := *result.Candidate
	candidate.Status, candidate.Code = "review_required", "schema_candidate_ready"
	candidate.Detail = "Review the change summary and candidate manifest before adopting this baseline."
	candidate.CandidateManifestSHA256 = manifest.Fingerprint()
	candidate.ManifestPath = filepath.Join(candidate.Directory, postgresSchemaCandidateManifest)
	candidate.ReviewPath = filepath.Join(candidate.Directory, postgresSchemaCandidateReview)
	result.Candidate, result.NextAction = &candidate, "review_candidate"
	bundle := postgresSchemaBundle{
		manifest: manifest, snapshots: snapshots, record: result,
		recordName: postgresSchemaCandidateReview, recordLimit: maxPostgresSchemaReviewBytes,
	}
	if err := bundle.publish(ctx, candidate.Directory, nil); err != nil {
		return nil, err
	}
	return &candidate, nil
}

type postgresSchemaBundle struct {
	manifest    api.ProjectPromotionPostgresSchemaManifest
	snapshots   []postgresSchemaSnapshot
	record      any
	recordName  string
	recordLimit int
}

func resolvePostgresSchemaBundleDirectory(path string) (string, error) {
	if path == "" {
		return "", errors.New("provide a new schema bundle directory")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve the schema bundle directory: %w", err)
	}
	if _, err := os.Lstat(absolute); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return "", fmt.Errorf("check the schema bundle directory: %w", err)
		}
		return "", fmt.Errorf("choose a new directory. %q already exists", path)
	}
	if info, err := os.Stat(filepath.Dir(absolute)); err != nil || !info.IsDir() {
		return "", errors.New("the schema bundle directory needs an existing parent directory")
	}
	return absolute, nil
}

func (bundle postgresSchemaBundle) publish(ctx context.Context, path string, beforeManifest func() error) error {
	return publishPostgresSchemaBundle(ctx, path, func(dir *os.Root) ([]string, error) {
		return bundle.write(ctx, dir, beforeManifest)
	})
}

func publishPostgresSchemaBundle(ctx context.Context, path string, write func(*os.Root) ([]string, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	parent, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return fmt.Errorf("open the schema bundle parent directory: %w", err)
	}
	defer func() { _ = parent.Close() }()
	name := filepath.Base(path)
	if err := parent.Mkdir(name, 0700); err != nil {
		return fmt.Errorf("create a new schema bundle directory: %w", err)
	}
	info, err := parent.Lstat(name)
	if err != nil || !info.IsDir() || checkPrivateStateDir(path, info) != nil {
		return errors.New("could not verify the private schema bundle directory")
	}
	sameDestination := func() bool {
		current, err := parent.Lstat(name)
		return err == nil && os.SameFile(info, current)
	}
	removeDestination := func() {
		if sameDestination() {
			_ = parent.Remove(name)
		}
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		removeDestination()
		return fmt.Errorf("open the schema bundle directory: %w", err)
	}
	opened, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, opened) || checkPrivateStateDir(path, opened) != nil {
		_ = dir.Close()
		removeDestination()
		return errors.New("the schema bundle directory changed during publication")
	}
	created, err := write(dir)
	if err == nil {
		if sameDestination() {
			err = syncPrivateReceiptDirectory(parent)
		} else {
			err = errors.New("the schema bundle directory changed during publication")
		}
	}
	if err != nil {
		for i := len(created) - 1; i >= 0; i-- {
			_ = dir.Remove(created[i])
		}
	}
	_ = dir.Close()
	if err != nil {
		removeDestination()
		return fmt.Errorf("write the schema bundle: %w", err)
	}
	return nil
}

func (bundle postgresSchemaBundle) write(ctx context.Context, dir *os.Root, beforeManifest func() error) ([]string, error) {
	created := make([]string, 0, len(bundle.snapshots)+3)
	if err := dir.Mkdir(postgresSchemaCandidateSnaps, 0700); err != nil {
		return created, err
	}
	created = append(created, postgresSchemaCandidateSnaps)
	write := func(name string, value any, maxBytes int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		body, err := marshalPostgresSchemaBundleFile(name, value, maxBytes)
		if err != nil {
			return err
		}
		if err := linkPrivateReceiptAt(dir, name, body); err != nil {
			return err
		}
		created = append(created, name)
		return nil
	}
	for _, snapshot := range bundle.snapshots {
		name := filepath.Join(postgresSchemaCandidateSnaps, snapshot.Target.DatabaseID+".json")
		if err := write(name, snapshot, maxPostgresSchemaBaselineBytes); err != nil {
			return created, err
		}
	}
	snapshots, err := dir.OpenRoot(postgresSchemaCandidateSnaps)
	if err != nil {
		return created, err
	}
	err = syncPrivateReceiptDirectory(snapshots)
	_ = snapshots.Close()
	if err != nil {
		return created, err
	}
	if err := write(bundle.recordName, bundle.record, bundle.recordLimit); err != nil {
		return created, err
	}
	if err := syncPrivateReceiptDirectory(dir); err != nil {
		return created, err
	}
	if beforeManifest != nil {
		if err := beforeManifest(); err != nil {
			return created, err
		}
	}
	// The manifest appears only after the record and all private snapshots are complete.
	if err := write(postgresSchemaCandidateManifest, bundle.manifest, api.MaxPromotionPostgresSchemaManifestBytes); err != nil {
		return created, err
	}
	return created, syncPrivateReceiptDirectory(dir)
}

func marshalPostgresSchemaBundleFile(name string, value any, maxBytes int) ([]byte, error) {
	body, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	body = append(body, '\n')
	if maxBytes > 0 && len(body) > maxBytes {
		return nil, fmt.Errorf("schema bundle file %q exceeds the supported size", name)
	}
	return body, nil
}
