package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"time"
)

type snapshotDiffReport struct {
	FromSnapshotID         string                 `json:"from_snapshot_id"`
	ToSnapshotID           string                 `json:"to_snapshot_id"`
	FromSourceBucketSHA256 string                 `json:"from_source_bucket_sha256,omitempty"`
	ToSourceBucketSHA256   string                 `json:"to_source_bucket_sha256,omitempty"`
	Prefix                 string                 `json:"prefix,omitempty"`
	MetadataCompared       bool                   `json:"metadata_compared"`
	Added                  []string               `json:"added"`
	Removed                []string               `json:"removed"`
	Changed                []snapshotObjectChange `json:"changed"`
}

type snapshotObjectChange struct {
	Key             string `json:"key"`
	DataChanged     bool   `json:"data_changed"`
	MetadataChanged bool   `json:"metadata_changed"`
}

func runSnapshotDiff(ctx context.Context, args []string, output io.Writer) error {
	const command = "diff-snapshots"
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	var vault bucket
	addVaultFlags(fs, &vault)
	var trustedKey ed25519.PublicKey
	addTrustedPublicKeyFlag(fs, &trustedKey)
	fromSnapshot := fs.String("from-snapshot", "", "snapshot ID on the baseline side")
	toSnapshot := fs.String("to-snapshot", "", "snapshot ID on the comparison side")
	var fromReceipt, toReceipt snapshotReceipt
	addSnapshotReceiptFlag(fs, "from-receipt", &fromReceipt)
	addSnapshotReceiptFlag(fs, "to-receipt", &toReceipt)
	prefix := fs.String("prefix", "", "literal, case-sensitive key prefix to compare")
	allowCrossSource := fs.Bool("allow-cross-source", false, "compare snapshots from different recorded source buckets")
	format := fs.String("format", "json", "output format (json or restore-keys)")
	timeout := fs.Duration("timeout", 30*time.Minute, "whole-run timeout")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *timeout <= 0 {
		return errors.New("invalid snapshot diff arguments or bounds")
	}
	if *format != "json" && *format != "restore-keys" {
		return fmt.Errorf("invalid --format %q: expected json or restore-keys", *format)
	}
	vaultScope := snapshotBucketScope(vault)
	fromChecks := snapshotManifestChecks{trustedKey: trustedKey}
	toChecks := snapshotManifestChecks{trustedKey: trustedKey}
	fromID, err := resolveSnapshotID(command, "from-snapshot", "from-receipt", *fromSnapshot, vaultScope, fromReceipt, &fromChecks)
	if err != nil {
		return fmt.Errorf("resolve baseline snapshot: %w", err)
	}
	toID, err := resolveSnapshotID(command, "to-snapshot", "to-receipt", *toSnapshot, vaultScope, toReceipt, &toChecks)
	if err != nil {
		return fmt.Errorf("resolve comparison snapshot: %w", err)
	}
	v, err := openStore(vault, "GREGALE_S3_VAULT_")
	if err != nil {
		return fmt.Errorf("vault: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	bound := limits{objects: maxSnapshotObjects, bytes: math.MaxInt64}
	from, _, err := loadSnapshotManifest(ctx, v, fromID, bound, fromChecks)
	if err != nil {
		return fmt.Errorf("load baseline snapshot %s: %w", fromID, err)
	}
	to, _, err := loadSnapshotManifest(ctx, v, toID, bound, toChecks)
	if err != nil {
		return fmt.Errorf("load comparison snapshot %s: %w", toID, err)
	}
	if !*allowCrossSource && from.SourceBucketSHA256 != "" && to.SourceBucketSHA256 != "" &&
		from.SourceBucketSHA256 != to.SourceBucketSHA256 {
		return errors.New("snapshots have different source bucket identities; use --allow-cross-source to compare them")
	}
	comparisonPrefix := *prefix
	if comparisonPrefix == "" {
		if from.SourcePrefix != to.SourcePrefix {
			return fmt.Errorf("snapshot source prefixes differ (%q and %q); specify --prefix covered by both", from.SourcePrefix, to.SourcePrefix)
		}
		comparisonPrefix = from.SourcePrefix
	} else if !strings.HasPrefix(comparisonPrefix, from.SourcePrefix) || !strings.HasPrefix(comparisonPrefix, to.SourcePrefix) {
		return fmt.Errorf("requested diff prefix %q is outside the coverage of one or both snapshots (%q and %q)",
			comparisonPrefix, from.SourcePrefix, to.SourcePrefix)
	}
	report := diffSnapshotManifests(from, to, comparisonPrefix)
	encoder := json.NewEncoder(output)
	if *format == "restore-keys" {
		keys := make([]string, 0, len(report.Removed)+len(report.Changed))
		keys = append(keys, report.Removed...)
		for _, entry := range report.Changed {
			keys = append(keys, entry.Key)
		}
		slices.Sort(keys)
		return encoder.Encode(keys)
	}
	return encoder.Encode(report)
}

func diffSnapshotManifests(from, to snapshotManifest, prefix string) snapshotDiffReport {
	report := snapshotDiffReport{
		FromSnapshotID: from.ID, ToSnapshotID: to.ID, Prefix: prefix,
		FromSourceBucketSHA256: from.SourceBucketSHA256, ToSourceBucketSHA256: to.SourceBucketSHA256,
		MetadataCompared: from.hasMetadata() && to.hasMetadata(),
		Added:            []string{}, Removed: []string{}, Changed: []snapshotObjectChange{},
	}
	remaining := make(map[string]snapshotEntry, len(from.Objects))
	for _, entry := range from.Objects {
		if strings.HasPrefix(entry.Key, prefix) {
			remaining[entry.Key] = entry
		}
	}
	for _, entry := range to.Objects {
		if !strings.HasPrefix(entry.Key, prefix) {
			continue
		}
		previous, exists := remaining[entry.Key]
		if !exists {
			report.Added = append(report.Added, entry.Key)
			continue
		}
		delete(remaining, entry.Key)
		dataChanged := previous.Bytes != entry.Bytes
		if !dataChanged && previous.SHA256 != entry.SHA256 {
			// Both manifests have already validated these SHA-256 values.
			beforeHash, _ := base64.StdEncoding.DecodeString(previous.SHA256)
			afterHash, _ := base64.StdEncoding.DecodeString(entry.SHA256)
			dataChanged = !bytes.Equal(beforeHash, afterHash)
		}
		metadataChanged := report.MetadataCompared && previous.MetadataSHA256 != entry.MetadataSHA256
		if dataChanged || metadataChanged {
			report.Changed = append(report.Changed, snapshotObjectChange{
				Key: entry.Key, DataChanged: dataChanged, MetadataChanged: metadataChanged,
			})
		}
	}
	for key := range remaining {
		report.Removed = append(report.Removed, key)
	}
	slices.Sort(report.Added)
	slices.Sort(report.Removed)
	slices.SortFunc(report.Changed, func(a, b snapshotObjectChange) int { return strings.Compare(a.Key, b.Key) })
	return report
}
