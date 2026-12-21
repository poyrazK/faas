package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectreadprobe"
)

const (
	restoreVerificationReceiptVersion = 1
	maxRestoreVerificationReceiptSize = maxRestorePlanSize + maxSnapshotReceiptSize
)

type restoreVerificationReceipt struct {
	Version                int                  `json:"version"`
	SnapshotID             string               `json:"snapshot_id"`
	VaultScopeSHA256       string               `json:"vault_scope_sha256"`
	DestinationScopeSHA256 string               `json:"destination_scope_sha256"`
	ManifestSHA256         string               `json:"manifest_sha256"`
	SelectionSHA256        string               `json:"selection_sha256"`
	Prefix                 string               `json:"prefix"`
	DestinationPrefix      string               `json:"destination_prefix"`
	Objects                int                  `json:"objects"`
	Bytes                  int64                `json:"bytes"`
	MetadataInManifest     bool                 `json:"metadata_in_manifest"`
	ExtraKeysChecked       bool                 `json:"extra_keys_checked"`
	VerifiedAt             time.Time            `json:"verified_at"`
	Probe                  *restoreReceiptProbe `json:"probe,omitempty"`
}

type restoreReceiptProbe struct {
	OriginalKey    string `json:"original_key"`
	DestinationKey string `json:"destination_key"`
	SHA256         string `json:"sha256"`
	Bytes          int64  `json:"bytes"`
}

func selectRestoreReceiptProbe(manifest snapshotManifest, selection restoreSelection, key string) (*restoreReceiptProbe, error) {
	for _, entry := range manifest.Objects {
		if entry.Key == key {
			if entry.Bytes > objectreadprobe.MaxBytes {
				return nil, fmt.Errorf("probe key %q exceeds the 64 KiB live read limit", key)
			}
			return &restoreReceiptProbe{
				OriginalKey: key, DestinationKey: selection.destinationKey(key), SHA256: entry.SHA256, Bytes: entry.Bytes,
			}, nil
		}
	}
	return nil, fmt.Errorf("probe key %q is outside the selected snapshot objects", key)
}

func readRestoreVerificationReceipt(path string) (restoreVerificationReceipt, error) {
	var receipt restoreVerificationReceipt
	body, err := readSnapshotFile(path, "restore verification receipt", maxRestoreVerificationReceiptSize)
	if err != nil {
		return receipt, err
	}
	if !utf8.Valid(body) {
		return receipt, errors.New("restore verification receipt must contain valid UTF-8")
	}
	if err := json.Unmarshal(body, &receipt); err != nil {
		return receipt, fmt.Errorf("decode restore verification receipt: %w", err)
	}
	if receipt.Version != restoreVerificationReceiptVersion || !validSnapshotID(receipt.SnapshotID) || receipt.VerifiedAt.IsZero() {
		return receipt, errors.New("invalid restore verification receipt version, identity, or check time")
	}
	for _, checksum := range []string{receipt.VaultScopeSHA256, receipt.DestinationScopeSHA256, receipt.ManifestSHA256, receipt.SelectionSHA256} {
		if !objectchecksum.ValidPart("SHA256", checksum) {
			return receipt, errors.New("invalid SHA-256 value in restore verification receipt")
		}
	}
	if receipt.Objects < 0 || receipt.Objects > maxSnapshotObjects ||
		receipt.Bytes < 0 || receipt.Bytes > int64(receipt.Objects)*maxSnapshotObjectBytes {
		return receipt, errors.New("invalid object or byte count in restore verification receipt")
	}
	if probe := receipt.Probe; probe != nil && (receipt.Objects == 0 || !validKey(probe.OriginalKey) ||
		!validKey(probe.DestinationKey) || !objectchecksum.ValidPart("SHA256", probe.SHA256) ||
		probe.Bytes < 0 || probe.Bytes > objectreadprobe.MaxBytes || probe.Bytes > receipt.Bytes) {
		return receipt, errors.New("invalid object in restore verification receipt probe")
	}
	// A valid empty selection uses zero counts and can have empty prefixes.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return receipt, err
	}
	for _, field := range []string{"prefix", "destination_prefix", "objects", "bytes", "metadata_in_manifest", "extra_keys_checked"} {
		if value := fields[field]; len(value) == 0 || string(value) == "null" {
			return receipt, fmt.Errorf("missing %q in restore verification receipt", field)
		}
	}
	return receipt, nil
}

func restoreSelectionSHA256(prefix, destinationPrefix string, sortedKeys []string) (string, error) {
	if sortedKeys == nil {
		sortedKeys = []string{}
	}
	selection, err := json.Marshal(struct {
		Prefix            string   `json:"prefix"`
		DestinationPrefix string   `json:"destination_prefix"`
		Keys              []string `json:"keys"`
	}{Prefix: prefix, DestinationPrefix: destinationPrefix, Keys: sortedKeys})
	if err != nil {
		return "", fmt.Errorf("encode restore selection: %w", err)
	}
	return digest(selection), nil
}

func writeRestoreVerificationReceipt(path, vaultScope, destinationScope string, manifest snapshotManifest, report snapshotVerificationReport, extraKeysChecked bool) error {
	if !report.Verified {
		return errors.New("restore verification must pass before saving a receipt")
	}
	selectionSHA256, err := restoreSelectionSHA256(report.Prefix, report.DestinationPrefix, sortedRestoreManifestKeys(manifest))
	if err != nil {
		return err
	}
	receipt := restoreVerificationReceipt{
		Version: restoreVerificationReceiptVersion, SnapshotID: manifest.ID,
		VaultScopeSHA256: vaultScope, DestinationScopeSHA256: destinationScope,
		ManifestSHA256: manifest.manifestSHA256, SelectionSHA256: selectionSHA256,
		Prefix: report.Prefix, DestinationPrefix: report.DestinationPrefix,
		Objects: report.Objects, Bytes: report.Bytes, MetadataInManifest: report.MetadataInManifest,
		ExtraKeysChecked: extraKeysChecked, VerifiedAt: report.CompletedAt, Probe: report.probe,
	}
	body, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	err = publishSnapshotFile(path, append(body, '\n'))
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("restore verification receipt path already exists: %w", err)
	}
	return err
}
