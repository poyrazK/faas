package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	defaultSnapshotListingPageSize = 50
	maxSnapshotListingPageSize     = 100
	maxSnapshotListingPages        = 1000
)

type snapshotSummary struct {
	SnapshotID         string    `json:"snapshot_id"`
	SourceBucketSHA256 string    `json:"source_bucket_sha256,omitempty"`
	SourcePrefix       string    `json:"source_prefix,omitempty"`
	AsOf               time.Time `json:"as_of,omitzero"`
	FinishedAt         time.Time `json:"finished_at"`
	Objects            int       `json:"objects"`
	Bytes              int64     `json:"bytes"`
	MetadataInManifest bool      `json:"metadata_in_manifest"`
}

type snapshotListingReport struct {
	Snapshots  []snapshotSummary `json:"snapshots"`
	Incomplete []string          `json:"incomplete,omitempty"`
	Invalid    []string          `json:"invalid,omitempty"`
	NextCursor string            `json:"next_cursor,omitempty"`
	Receipt    string            `json:"receipt,omitempty"`

	latestReceipt snapshotReceipt
}

type snapshotListingFilters struct {
	coversPrefix       *string
	requiredKeys       snapshotKeySet
	sourceBucketSHA256 string
	asOf               *time.Time
	finishedBy         *time.Time
	finishedSince      *time.Time
}

type snapshotDiscoveryOptions struct {
	source  bucket
	filters snapshotListingFilters
	maxAge  time.Duration
}

func (o *snapshotDiscoveryOptions) addFlags(fs *flag.FlagSet) {
	fs.StringVar(&o.source.endpoint, "source-endpoint", "", "source HTTPS endpoint to match in snapshot manifests")
	fs.StringVar(&o.source.region, "source-region", "us-east-1", "source signing region to match in snapshot manifests")
	fs.StringVar(&o.source.name, "source-bucket", "", "source bucket name to match in snapshot manifests")
	fs.Func("as-of", "require this exact RFC 3339 recovery cutoff in the snapshot manifest", func(value string) error {
		cutoff, err := time.Parse(time.RFC3339, value)
		if err != nil {
			return fmt.Errorf("expected an RFC 3339 timestamp with a time zone: %w", err)
		}
		if cutoff.IsZero() {
			return errors.New("--as-of requires a nonzero recovery cutoff")
		}
		o.filters.asOf = &cutoff
		return nil
	})
	fs.Func("finished-by", "list snapshots completed at or before this RFC 3339 timestamp", func(value string) error {
		cutoff, err := time.Parse(time.RFC3339, value)
		if err != nil {
			return fmt.Errorf("expected an RFC 3339 timestamp with a time zone: %w", err)
		}
		o.filters.finishedBy = &cutoff
		return nil
	})
	fs.Func("max-age", "require a snapshot within this duration before --finished-by or discovery start", func(value string) error {
		age, err := time.ParseDuration(value)
		if err != nil || age <= 0 {
			return errors.New("expected a positive duration such as 24h")
		}
		o.maxAge = age
		return nil
	})
}

func (o snapshotDiscoveryOptions) resolve(fs *flag.FlagSet, start time.Time) (snapshotListingFilters, error) {
	filters := o.filters
	var filterBySource bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "source-endpoint", "source-region", "source-bucket":
			filterBySource = true
		}
	})
	if filterBySource {
		if _, err := bucketEndpoint(o.source); err != nil {
			return snapshotListingFilters{}, fmt.Errorf("source filter: %w", err)
		}
		filters.sourceBucketSHA256 = snapshotBucketScope(o.source)
	}
	if o.maxAge > 0 {
		if filters.finishedBy == nil {
			filters.finishedBy = &start
		}
		since := filters.finishedBy.Add(-o.maxAge)
		filters.finishedSince = &since
	}
	return filters, nil
}

func (f snapshotListingFilters) noMatchError(trustedKey ed25519.PublicKey) error {
	switch {
	case f.asOf != nil:
		return fmt.Errorf("no eligible snapshot matches recovery cutoff %s", f.asOf.Format(time.RFC3339Nano))
	case f.finishedSince != nil:
		return fmt.Errorf("no eligible snapshot finished between %s and %s",
			f.finishedSince.Format(time.RFC3339Nano), f.finishedBy.Format(time.RFC3339Nano))
	case f.finishedBy != nil:
		return fmt.Errorf("no eligible snapshot finished by %s", f.finishedBy.Format(time.RFC3339Nano))
	case f.sourceBucketSHA256 != "" && f.coversPrefix != nil:
		return fmt.Errorf("no eligible snapshot covers prefix %q for the requested source bucket", *f.coversPrefix)
	case f.sourceBucketSHA256 != "":
		return errors.New("no eligible snapshot matches the requested source bucket")
	case f.coversPrefix != nil:
		return fmt.Errorf("no eligible snapshot covers prefix %q", *f.coversPrefix)
	case len(f.requiredKeys) != 0:
		return errors.New("no eligible snapshot contains all requested keys")
	case trustedKey != nil:
		return errors.New("no snapshot manifest authenticated by the trusted public key")
	default:
		return nil
	}
}

func runSnapshotListing(ctx context.Context, args []string, output io.Writer) error {
	fs := flag.NewFlagSet("list-snapshots", flag.ContinueOnError)
	var vault bucket
	addVaultFlags(fs, &vault)
	var trustedKey ed25519.PublicKey
	addTrustedPublicKeyFlag(fs, &trustedKey)
	var discovery snapshotDiscoveryOptions
	discovery.addFlags(fs)
	fs.Func("contains-key", "require this exact original key in each returned snapshot (repeatable)", discovery.filters.requiredKeys.add)
	fs.Func("keys-from", "require all exact keys from a nonempty JSON array file", discovery.filters.requiredKeys.addFromFile)
	fs.Func("covers-prefix", "list snapshots that cover this source prefix (empty selects whole-bucket snapshots)", func(prefix string) error {
		if !validSnapshotSourcePrefix(prefix) {
			return errors.New("invalid snapshot coverage prefix")
		}
		discovery.filters.coversPrefix = &prefix
		return nil
	})
	pageSize := fs.Int("page-size", defaultSnapshotListingPageSize, "maximum vault listing entries per page")
	cursor := fs.String("cursor", "", "continuation cursor returned by list-snapshots")
	latest := fs.Bool("latest", false, "return the newest completed snapshot across all pages")
	var receiptPath string
	fs.Func("save-receipt", "save a receipt for the snapshot selected by --latest", func(path string) error {
		if path == "" {
			return errors.New("receipt path is required")
		}
		receiptPath = path
		return nil
	})
	timeout := fs.Duration("timeout", 30*time.Minute, "whole-run timeout")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *pageSize < 1 || *pageSize > maxSnapshotListingPageSize || *timeout <= 0 ||
		len(*cursor) > api.MaxObjectS3ListCursorBytes || *latest && *cursor != "" {
		return errors.New("invalid snapshot listing arguments or bounds")
	}
	if receiptPath != "" && !*latest {
		return errors.New("--save-receipt requires --latest")
	}
	if discovery.maxAge > 0 && !*latest {
		return errors.New("--max-age requires --latest")
	}
	filters, err := discovery.resolve(fs, time.Now().UTC())
	if err != nil {
		return err
	}
	v, err := openStore(vault, "GREGALE_S3_VAULT_")
	if err != nil {
		return fmt.Errorf("vault: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	report, err := listSnapshots(ctx, v, int32(*pageSize), *cursor, *latest, filters, trustedKey)
	if err != nil {
		return err
	}
	if *latest && len(report.Snapshots) == 0 {
		err = filters.noMatchError(trustedKey)
		if err == nil && receiptPath != "" {
			err = errors.New("no eligible snapshot for a receipt")
		}
	}
	if err == nil && receiptPath != "" {
		err = ctx.Err()
		if err == nil {
			err = writeSnapshotReceipt(receiptPath, report.latestReceipt)
		}
		if err != nil {
			err = fmt.Errorf("save latest snapshot receipt: %w", err)
		} else {
			report.Receipt = receiptPath
		}
	}
	return errors.Join(err, json.NewEncoder(output).Encode(report))
}

func listSnapshots(ctx context.Context, vault store, pageSize int32, cursor string, latest bool, filters snapshotListingFilters, trustedKey ed25519.PublicKey) (snapshotListingReport, error) {
	report := snapshotListingReport{Snapshots: []snapshotSummary{}}
	var newest snapshotSummary
	scan, err := walkSnapshotManifests(ctx, vault, pageSize, cursor, latest, trustedKey, func(manifest snapshotManifest, total int64) {
		if !filters.matches(manifest) {
			return
		}
		summary := snapshotSummary{
			SnapshotID: manifest.ID, FinishedAt: manifest.FinishedAt.UTC(), Objects: len(manifest.Objects), Bytes: total,
			SourceBucketSHA256: manifest.SourceBucketSHA256, SourcePrefix: manifest.SourcePrefix, AsOf: manifest.AsOf,
			MetadataInManifest: manifest.hasMetadata(),
		}
		if !latest {
			report.Snapshots = append(report.Snapshots, summary)
		} else if newest.SnapshotID == "" || summary.FinishedAt.After(newest.FinishedAt) ||
			summary.FinishedAt.Equal(newest.FinishedAt) && summary.SnapshotID < newest.SnapshotID {
			newest = summary
			report.latestReceipt = snapshotReceiptForManifest(manifest, vault.scopeSHA256)
		}
	})
	report.Incomplete, report.Invalid, report.NextCursor = scan.incomplete, scan.invalid, scan.nextCursor
	if err == nil && newest.SnapshotID != "" {
		report.Snapshots = append(report.Snapshots, newest)
	}
	return report, err
}

func (f snapshotListingFilters) matches(manifest snapshotManifest) bool {
	return (f.sourceBucketSHA256 == "" || manifest.SourceBucketSHA256 == f.sourceBucketSHA256) &&
		(f.coversPrefix == nil || strings.HasPrefix(*f.coversPrefix, manifest.SourcePrefix)) &&
		(f.asOf == nil || manifest.AsOf.Equal(*f.asOf)) &&
		(f.finishedBy == nil || !manifest.FinishedAt.After(*f.finishedBy)) &&
		(f.finishedSince == nil || !manifest.FinishedAt.Before(*f.finishedSince)) &&
		manifest.containsKeys(f.requiredKeys)
}

type snapshotManifestScan struct {
	incomplete []string
	invalid    []string
	nextCursor string
}

func walkSnapshotManifests(ctx context.Context, vault store, pageSize int32, cursor string, allPages bool, trustedKey ed25519.PublicKey, visit func(snapshotManifest, int64)) (snapshotManifestScan, error) {
	var report snapshotManifestScan
	bound := limits{objects: maxSnapshotObjects, bytes: math.MaxInt64}
	seenIDs := make(map[string]bool)
	seenCursors := map[string]bool{cursor: true}
	checks := snapshotManifestChecks{trustedKey: trustedKey}
	for range maxSnapshotListingPages {
		ids, next, err := readSnapshotListPage(ctx, vault, pageSize, cursor)
		if err != nil {
			return report, err
		}
		if next != "" && seenCursors[next] {
			return report, errors.New("vault returned a repeated snapshot listing cursor")
		}
		for _, id := range ids {
			if seenIDs[id] {
				return report, errors.New("vault listed a duplicate snapshot prefix")
			}
			seenIDs[id] = true
			manifest, total, err := loadSnapshotManifest(ctx, vault, id, bound, checks)
			switch {
			case isMissingS3Object(err):
				report.incomplete = append(report.incomplete, id)
				continue
			case errors.Is(err, errInvalidSnapshotManifest):
				report.invalid = append(report.invalid, id)
				continue
			case err != nil:
				return report, fmt.Errorf("read snapshot %s: %w", id, err)
			}
			visit(manifest, total)
		}
		if !allPages || next == "" {
			report.nextCursor = next
			return report, nil
		}
		seenCursors[next], cursor = true, next
	}
	return report, fmt.Errorf("snapshot listing exceeded %d pages", maxSnapshotListingPages)
}

func readSnapshotListPage(ctx context.Context, vault store, pageSize int32, cursor string) ([]string, string, error) {
	input := &s3.ListObjectsV2Input{
		Bucket: aws.String(vault.bucket), Prefix: aws.String(snapshotPrefix), Delimiter: aws.String("/"),
		EncodingType: types.EncodingTypeUrl, MaxKeys: aws.Int32(pageSize),
	}
	if cursor != "" {
		input.ContinuationToken = aws.String(cursor)
	}
	page, err := vault.ListObjectsV2(ctx, input)
	if err != nil {
		return nil, "", fmt.Errorf("list vault snapshot prefixes: %w", err)
	}
	if page == nil || page.IsTruncated == nil || page.EncodingType != types.EncodingTypeUrl {
		return nil, "", errors.New("vault returned an invalid snapshot listing page")
	}
	count := len(page.Contents) + len(page.CommonPrefixes)
	if count > int(pageSize) {
		return nil, "", errors.New("vault snapshot listing exceeds the requested page size")
	}
	next := aws.ToString(page.NextContinuationToken)
	if aws.ToBool(page.IsTruncated) != (next != "") || len(next) > api.MaxObjectS3ListCursorBytes || next != "" && count == 0 {
		return nil, "", errors.New("vault returned an invalid snapshot listing cursor")
	}
	for _, entry := range page.Contents {
		key, err := url.PathUnescape(aws.ToString(entry.Key))
		relative, within := strings.CutPrefix(key, snapshotPrefix)
		if err != nil || !within || strings.Contains(relative, "/") {
			return nil, "", errors.New("vault returned an object outside the snapshot listing scope")
		}
	}
	ids := make([]string, 0, len(page.CommonPrefixes))
	for _, entry := range page.CommonPrefixes {
		prefix, err := url.PathUnescape(aws.ToString(entry.Prefix))
		relative, within := strings.CutPrefix(prefix, snapshotPrefix)
		id, hasDelimiter := strings.CutSuffix(relative, "/")
		if err != nil || !within || !hasDelimiter || strings.Contains(id, "/") {
			return nil, "", errors.New("vault returned an invalid snapshot prefix")
		}
		if validSnapshotID(id) {
			ids = append(ids, id)
		}
	}
	return ids, next, nil
}
