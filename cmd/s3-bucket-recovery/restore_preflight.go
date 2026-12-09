package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
)

type restorePreflightReport struct {
	Missing   int      `json:"missing"`
	Matching  int      `json:"matching"`
	Conflicts []string `json:"conflicts,omitempty"`
	Ready     bool     `json:"ready"`
}

var errRestoreVaultCheck = errors.New("check vault object")

type restorePreflightResult uint8

const (
	preflightMissing restorePreflightResult = iota + 1
	preflightMatching
	preflightConflict
)

func checkRestorePreflight(ctx context.Context, vault, target store, manifest snapshotManifest, selection restoreSelection, report *restorePreflightReport, workers int) error {
	results := make([]restorePreflightResult, len(manifest.Objects))
	err := transferSnapshotObjects(ctx, len(manifest.Objects), workers, func(i int) int64 {
		return manifest.Objects[i].Bytes
	}, func(ctx context.Context, i int) error {
		entry := manifest.Objects[i]
		destinationKey := selection.destinationKey(entry.Key)
		matches, err := inspectRestoreDestination(ctx, vault, target, manifest, entry, destinationKey)
		switch {
		case errors.Is(err, errRestoreVaultCheck):
			return fmt.Errorf("preflight object %q: %w", entry.Key, err)
		case isMissingS3Object(err):
			results[i] = preflightMissing
		case errors.Is(err, errSnapshotResponseLength) || errors.Is(err, errSnapshotBodyLength) || errors.Is(err, errSnapshotSHA256):
			results[i] = preflightConflict
		case err != nil:
			return fmt.Errorf("preflight destination object %q: %w", destinationKey, err)
		case !matches:
			results[i] = preflightConflict
		default:
			results[i] = preflightMatching
		}
		return nil
	})
	for i, result := range results {
		switch result {
		case preflightMissing:
			report.Missing++
		case preflightConflict:
			report.Conflicts = append(report.Conflicts, selection.destinationKey(manifest.Objects[i].Key))
		case preflightMatching:
			report.Matching++
		}
	}
	if err != nil {
		return err
	}
	if len(report.Conflicts) != 0 {
		return fmt.Errorf("preflight found %d destination conflict(s), starting with %q", len(report.Conflicts), report.Conflicts[0])
	}
	report.Ready = true
	return nil
}

func inspectRestoreDestination(ctx context.Context, vault, target store, manifest snapshotManifest, entry snapshotEntry, destinationKey string) (bool, error) {
	if usesSnapshotMultipart(entry.Bytes) {
		source, err := verifySnapshotRanges(ctx, vault, snapshotObjectKey(manifest.ID, entry.Key), entry, true)
		if err != nil {
			// Keep a vault error distinct from a missing or conflicting destination.
			return false, fmt.Errorf("%w: %w", errRestoreVaultCheck, err)
		}
		existing, err := verifySnapshotRanges(ctx, target, destinationKey, entry, false)
		if err != nil {
			return false, err
		}
		return sameMetadata(source.headers, existing.headers), nil
	}
	data, headers, err := readRestoreVaultObject(ctx, vault, manifest, entry)
	if err != nil {
		return false, fmt.Errorf("%w: %w", errRestoreVaultCheck, err)
	}
	existing, existingHeaders, err := readObject(ctx, target, destinationKey, "", entry.Bytes)
	if err != nil {
		return false, err
	}
	return bytes.Equal(data, existing) && sameMetadata(headers, existingHeaders), nil
}
