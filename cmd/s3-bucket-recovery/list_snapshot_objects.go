package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

const (
	snapshotObjectCursorVersion = 1
	maxSnapshotObjectCursorSize = 256
)

type snapshotObjectListingReport struct {
	SnapshotID         string          `json:"snapshot_id"`
	Prefix             string          `json:"prefix,omitempty"`
	SourcePrefix       string          `json:"source_prefix,omitempty"`
	AsOf               time.Time       `json:"as_of,omitzero"`
	MetadataInManifest bool            `json:"metadata_in_manifest"`
	Objects            []snapshotEntry `json:"objects"`
	NextCursor         string          `json:"next_cursor,omitempty"`
}

type snapshotObjectCursor struct {
	Version     int    `json:"version"`
	ScopeSHA256 string `json:"scope_sha256"`
	Offset      int    `json:"offset"`
}

func runSnapshotObjectListing(ctx context.Context, args []string, output io.Writer) error {
	const command = "list-snapshot-objects"
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	var vault bucket
	addVaultFlags(fs, &vault)
	var receipt snapshotReceipt
	var checks snapshotManifestChecks
	addSnapshotManifestFlags(fs, &receipt, &checks)
	snapshot := fs.String("snapshot", "", "snapshot ID from a successful backup")
	prefix := fs.String("prefix", "", "literal, case-sensitive snapshot key prefix to list")
	pageSize := fs.Int("page-size", 50, "maximum objects returned per page")
	cursorFlag := fs.String("cursor", "", "continuation cursor returned by "+command)
	timeout := fs.Duration("timeout", 30*time.Minute, "whole-run timeout")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *pageSize < 1 || *pageSize > maxSnapshotListingPageSize || *timeout <= 0 {
		return errors.New("invalid snapshot object listing arguments or bounds")
	}
	cursor, err := parseSnapshotObjectCursor(*cursorFlag)
	if err != nil {
		return err
	}
	vaultScope := snapshotBucketScope(vault)
	id, err := resolveSnapshotID(command, "snapshot", "from-receipt", *snapshot, vaultScope, receipt, &checks)
	if err != nil {
		return err
	}
	v, err := openStore(vault, "GREGALE_S3_VAULT_")
	if err != nil {
		return fmt.Errorf("vault: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	manifest, _, err := loadSnapshotManifest(ctx, v, id, limits{objects: maxSnapshotObjects, bytes: math.MaxInt64}, checks)
	if err != nil {
		return fmt.Errorf("list objects in snapshot %s: %w", id, err)
	}
	report, err := snapshotObjectPage(manifest, vaultScope, *prefix, *pageSize, cursor)
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(report)
}

func parseSnapshotObjectCursor(value string) (snapshotObjectCursor, error) {
	var cursor snapshotObjectCursor
	if value == "" {
		return cursor, nil
	}
	if len(value) > maxSnapshotObjectCursorSize {
		return cursor, errors.New("invalid snapshot object listing cursor")
	}
	body, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if err != nil || json.Unmarshal(body, &cursor) != nil || cursor.Version != snapshotObjectCursorVersion ||
		!objectchecksum.ValidPart("SHA256", cursor.ScopeSHA256) || cursor.Offset < 1 || cursor.Offset >= maxSnapshotObjects {
		return snapshotObjectCursor{}, errors.New("invalid snapshot object listing cursor")
	}
	return cursor, nil
}

func snapshotObjectPage(manifest snapshotManifest, vaultScope, prefix string, pageSize int, cursor snapshotObjectCursor) (snapshotObjectListingReport, error) {
	report := snapshotObjectListingReport{
		SnapshotID: manifest.ID, Prefix: prefix, SourcePrefix: manifest.SourcePrefix, AsOf: manifest.AsOf,
		MetadataInManifest: manifest.hasMetadata(),
		Objects:            make([]snapshotEntry, 0, min(pageSize, len(manifest.Objects))),
	}
	scope := digest([]byte(vaultScope + "\x00" + manifest.manifestSHA256 + "\x00" + prefix))
	if cursor.Offset != 0 && cursor.ScopeSHA256 != scope {
		return report, errors.New("snapshot object listing cursor does not match this vault, manifest, or prefix")
	}
	// Keep manifest order so the cursor can resume at a stable matching offset.
	skip := cursor.Offset
	for _, entry := range manifest.Objects {
		if !strings.HasPrefix(entry.Key, prefix) {
			continue
		}
		if skip > 0 {
			skip--
			continue
		}
		if len(report.Objects) == pageSize {
			next := snapshotObjectCursor{Version: snapshotObjectCursorVersion, ScopeSHA256: scope, Offset: cursor.Offset + pageSize}
			body, err := json.Marshal(next)
			if err != nil {
				return report, err
			}
			report.NextCursor = base64.RawURLEncoding.EncodeToString(body)
			break
		}
		report.Objects = append(report.Objects, entry)
	}
	if cursor.Offset != 0 && len(report.Objects) == 0 {
		return report, errors.New("snapshot object listing cursor is beyond the matching objects")
	}
	return report, nil
}
