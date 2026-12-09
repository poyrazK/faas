package objectnode

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	scrubRepairBundleVersion  = 1
	scrubRepairBundleManifest = "manifest.json"
	scrubRepairBundleBlob     = "object.data"
)

// ScrubRepairBundle identifies the backup and exact blob prepared for repair.
type ScrubRepairBundle struct {
	Version              int         `json:"version"`
	FindingID            string      `json:"finding_id"`
	Target               ScrubTarget `json:"target"`
	BackupID             string      `json:"backup_id"`
	BackupManifestSHA256 string      `json:"backup_manifest_sha256"`
}

type scrubRepairBundleRecord struct {
	ScrubRepairBundle
	Seal string `json:"seal"`
}

// PrepareScrubRepair verifies a trusted backup and packages one exported
// finding's exact blob. It does not access the destination node.
func PrepareScrubRepair(ctx context.Context, backupDir, findingPath, bundleDir string) (ScrubRepairBundle, error) {
	var bundle ScrubRepairBundle
	if err := ctx.Err(); err != nil {
		return bundle, err
	}
	backupDir, err := backupDirectory(backupDir)
	if err != nil {
		return bundle, err
	}
	bundleDir, err = backupDestination(bundleDir)
	if err != nil {
		return bundle, err
	}
	if !backupPathsDisjoint(backupDir, bundleDir) {
		return bundle, fmt.Errorf("object scrub repair: backup and bundle directories must be disjoint: %w", ErrInvalid)
	}
	finding, err := readExportedRepairFinding(findingPath)
	if err != nil {
		return bundle, err
	}
	if finding.Target.Kind != "object" {
		return bundle, fmt.Errorf("object scrub repair: expected one current committed object from scrub findings: %w", ErrInvalid)
	}
	payload, err := scrubRepairBackupPayload(ctx, backupDir, finding.Target)
	if err != nil {
		return bundle, err
	}
	stage, err := os.MkdirTemp(filepath.Dir(bundleDir), ".object-scrub-repair-")
	if err != nil {
		return bundle, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	stagedBlob := filepath.Join(stage, scrubRepairBundleBlob)
	buffer := make([]byte, api.ObjectNodeBackupBufferBytes)
	if err := copyVerifiedScrubRepairBlob(ctx, payload.path, stagedBlob, finding.Target, buffer); err != nil {
		return bundle, fmt.Errorf("object scrub repair: copy bundle blob: %w", err)
	}
	bundle = ScrubRepairBundle{
		Version: scrubRepairBundleVersion, FindingID: finding.ID, Target: finding.Target,
		BackupID: payload.backupID, BackupManifestSHA256: payload.backupManifestSHA256,
	}
	record := scrubRepairBundleRecord{ScrubRepairBundle: bundle}
	record.Seal = scrubSeal(record)
	if _, err := writeJSON(filepath.Join(stage, scrubRepairBundleManifest), record); err != nil {
		return ScrubRepairBundle{}, fmt.Errorf("object scrub repair: write bundle manifest: %w", err)
	}
	if err := publishBackupDirectory(ctx, stage, bundleDir, nil); err != nil {
		return ScrubRepairBundle{}, fmt.Errorf("object scrub repair: publish bundle: %w", err)
	}
	return bundle, nil
}

func readExportedRepairFinding(path string) (ScrubFindingView, error) {
	var finding ScrubFindingView
	body, err := readScrubRepairRecord(path)
	if err != nil {
		return finding, fmt.Errorf("object scrub repair: read exported finding: %w", err)
	}
	if !utf8.Valid(body) || json.Unmarshal(body, &finding) != nil ||
		!finding.CurrentKnown || !finding.Current || !validScrubFinding(finding.ScrubFinding) {
		return ScrubFindingView{}, fmt.Errorf("object scrub repair: expected one current scrub finding: %w", ErrInvalid)
	}
	return finding, nil
}

// ScrubRepairFromBundle previews or applies a prepared repair without reopening
// the backup. It validates the bundle and on-node identity before publication.
func ScrubRepairFromBundle(ctx context.Context, dataDir, bundleDir string, apply bool) (ScrubRepairReport, error) {
	return scrubRepairFromBundle(ctx, dataDir, bundleDir, apply, nil)
}

func scrubRepairFromBundle(ctx context.Context, dataDir, bundleDir string, apply bool, checkpoint func(string) error) (ScrubRepairReport, error) {
	bundleDir, err := backupDirectory(bundleDir)
	if err != nil {
		return ScrubRepairReport{}, err
	}
	bundle, err := readScrubRepairBundle(ctx, bundleDir)
	if err != nil {
		return ScrubRepairReport{}, fmt.Errorf("object scrub repair: read bundle: %w", err)
	}
	return scrubRepairUsing(ctx, dataDir, scrubRepairSource{directory: bundleDir, bundle: &bundle}, bundle.FindingID, apply, checkpoint)
}

func readScrubRepairBundle(ctx context.Context, directory string) (ScrubRepairBundle, error) {
	var bundle ScrubRepairBundle
	if err := validateSingleRepairBundleFiles(ctx, directory, scrubRepairBundleBlob); err != nil {
		return bundle, err
	}
	body, err := readScrubRepairRecord(filepath.Join(directory, scrubRepairBundleManifest))
	if err != nil {
		return bundle, err
	}
	var record scrubRepairBundleRecord
	if decodeBackupRecord(body, &record) != nil {
		return bundle, ErrCorrupt
	}
	seal := record.Seal
	record.Seal = ""
	bundle = record.ScrubRepairBundle
	if seal != scrubSeal(record) || bundle.Version != scrubRepairBundleVersion ||
		bundle.FindingID != scrubSeal(bundle.Target) || bundle.Target.Kind != "object" || !validScrubTarget(bundle.Target) ||
		!validReceiptID(bundle.BackupID) || !validScrubFindingID(bundle.BackupManifestSHA256) {
		return ScrubRepairBundle{}, ErrCorrupt
	}
	return bundle, nil
}

func validateSingleRepairBundleFiles(ctx context.Context, directory, blobName string) error {
	var entries int
	if err := walkBackupTree(ctx, directory, "", 0, func(path string, stat os.FileInfo) error {
		if !stat.Mode().IsRegular() || (path != scrubRepairBundleManifest && path != blobName) {
			return ErrCorrupt
		}
		entries++
		return nil
	}); err != nil {
		return err
	}
	if entries != 2 {
		return ErrCorrupt
	}
	return nil
}

func readScrubRepairRecord(path string) ([]byte, error) {
	f, err := openBackupFile(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	body, err := io.ReadAll(io.LimitReader(f, maxRecordBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxRecordBytes {
		return nil, ErrCorrupt
	}
	return body, nil
}
