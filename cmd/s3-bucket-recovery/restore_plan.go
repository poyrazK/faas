package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

const (
	restorePlanVersion = 1
	maxRestorePlanSize = maxManifestBytes + (16 << 10)
)

type restorePlan struct {
	Version           int      `json:"version"`
	SnapshotID        string   `json:"snapshot_id"`
	BucketScopeSHA256 string   `json:"bucket_scope_sha256"`
	ManifestSHA256    string   `json:"manifest_sha256"`
	Prefix            *string  `json:"prefix"`
	DestinationPrefix *string  `json:"destination_prefix"`
	Keys              []string `json:"keys"`
}

func readRestorePlan(path string) (*restorePlan, error) {
	body, err := readSnapshotFile(path, "restore plan", maxRestorePlanSize)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(body) {
		return nil, errors.New("restore plan must contain valid UTF-8")
	}
	var plan restorePlan
	if err := json.Unmarshal(body, &plan); err != nil {
		return nil, fmt.Errorf("decode restore plan: %w", err)
	}
	if plan.Version != restorePlanVersion || !validSnapshotID(plan.SnapshotID) ||
		!objectchecksum.ValidPart("SHA256", plan.BucketScopeSHA256) ||
		!objectchecksum.ValidPart("SHA256", plan.ManifestSHA256) {
		return nil, errors.New("invalid restore plan version, identity, or checksum")
	}
	if plan.Keys == nil || len(plan.Keys) > maxSnapshotObjects {
		return nil, errors.New("invalid restore plan key list")
	}
	if plan.Prefix == nil || plan.DestinationPrefix == nil {
		return nil, errors.New("missing prefix mapping in restore plan")
	}
	return &plan, nil
}

func (p restorePlan) selection() (restoreSelection, error) {
	selection := restoreSelection{
		prefix: *p.Prefix, destinationPrefix: *p.DestinationPrefix,
		keys: make(snapshotKeySet, len(p.Keys)),
	}
	for _, key := range p.Keys {
		if err := selection.keys.add(key); err != nil {
			return restoreSelection{}, fmt.Errorf("restore plan: %w", err)
		}
	}
	if len(selection.keys) != len(p.Keys) {
		return restoreSelection{}, errors.New("restore plan contains duplicate keys")
	}
	if err := validateSelectionPrefix(p.Keys, selection.prefix); err != nil {
		return restoreSelection{}, err
	}
	for _, key := range p.Keys {
		if !validKey(selection.destinationKey(key)) {
			return restoreSelection{}, fmt.Errorf("invalid mapped destination key for snapshot object %q", key)
		}
	}
	return selection, nil
}

func sortedRestoreManifestKeys(manifest snapshotManifest) []string {
	keys := make([]string, 0, len(manifest.Objects))
	for _, entry := range manifest.Objects {
		keys = append(keys, entry.Key)
	}
	slices.Sort(keys)
	return keys
}

func saveRestorePlan(path, scope string, manifest snapshotManifest, selection restoreSelection) error {
	plan := restorePlan{
		Version: restorePlanVersion, SnapshotID: manifest.ID, BucketScopeSHA256: scope,
		ManifestSHA256: manifest.manifestSHA256, Prefix: &selection.prefix,
		DestinationPrefix: &selection.destinationPrefix, Keys: sortedRestoreManifestKeys(manifest),
	}
	body, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	body = append(body, '\n')
	if len(body) > maxRestorePlanSize {
		return errors.New("restore plan exceeds the file size limit")
	}
	if err := publishSnapshotFile(path, body); !errors.Is(err, os.ErrExist) {
		return err
	}
	existing, err := readSnapshotFile(path, "restore plan", maxRestorePlanSize)
	if err != nil {
		return err
	}
	if !bytes.Equal(existing, body) {
		return errors.New("plan path already contains a different record")
	}
	return syncSnapshotDirectory(filepath.Dir(path))
}

func saveMissingRestorePlan(ctx context.Context, path, scope string, manifest snapshotManifest, selection restoreSelection, report *snapshotVerificationReport) error {
	missing := make(map[string]bool)
	for _, issue := range report.Issues {
		if issue.Reason == missingSnapshotObject {
			missing[issue.Key] = true
		}
	}
	if len(missing) == 0 {
		return nil
	}
	entries := make([]snapshotEntry, 0, len(missing))
	for _, entry := range manifest.Objects {
		if missing[selection.destinationKey(entry.Key)] {
			entries = append(entries, entry)
		}
	}
	manifest.Objects = entries
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := saveRestorePlan(path, scope, manifest, selection); err != nil {
		return fmt.Errorf("save repair plan: %w", err)
	}
	report.RepairPlan = path
	return nil
}
