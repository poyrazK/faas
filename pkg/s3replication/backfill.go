package s3replication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3replication/backfilldb"
)

const backfillPageSize = 100

type BackfillRunner struct {
	Store     Store
	Placement APIPlacement
}

type backfillScan struct {
	policy          Policy
	cursor          sourceVersionCursor
	pages           int64
	done            bool
	boundaryTracked bool
}

// RunPage enumerates and checkpoints at most one page. It returns true once
// enumeration is complete. A worker drains the shared copy queue separately.
func (r BackfillRunner) RunPage(ctx context.Context, policyID string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	scan, err := r.Store.readBackfill(ctx, policyID)
	if err != nil || scan.done {
		return scan.done, err
	}
	if err := r.Placement.CheckVersioning(ctx, scan.policy); err != nil {
		return false, fmt.Errorf("check backfill placements: %w", err)
	}
	page, err := r.Placement.Client.ListObjectBucketVersions(ctx, scan.policy.App, scan.policy.SourceBucket,
		api.ObjectVersionListRequest{Prefix: scan.policy.Prefix, Limit: backfillPageSize,
			KeyMarker: scan.cursor.key, VersionIDMarker: scan.cursor.version})
	if err != nil {
		return false, fmt.Errorf("list backfill versions: %w", err)
	}
	batch, err := validateSourceVersionPage(scan.policy.Prefix, scan.cursor, page, backfillPageSize)
	if err != nil {
		return false, err
	}
	// A provider may return the continuation version separately from its
	// entries. Resolve that key before advancing past its remaining history.
	if scan.cursor.key != "" && !scan.boundaryTracked && !slices.ContainsFunc(page.Items, func(item api.ObjectVersion) bool {
		return item.Key == scan.cursor.key && item.IsLatest
	}) {
		item, err := r.Placement.currentVersion(ctx, scan.policy.App, scan.policy.SourceBucket, scan.cursor.key)
		if err != nil {
			return false, fmt.Errorf("check backfill continuation key %q: %w", scan.cursor.key, err)
		}
		if immutableID(item.VersionID) && !item.DeleteMarker {
			if item.SizeBytes < 0 || item.SizeBytes > api.MaxObjectUploadBytes {
				return false, errors.New("invalid current size at the backfill continuation key")
			}
			batch.items = append(batch.items, sourceVersionCandidate{
				Key: item.Key, Version: item.VersionID, ETag: item.ETag, Size: item.SizeBytes,
			})
		}
	}
	saved, err := r.Store.commitBackfillPage(ctx, scan, batch)
	return saved && batch.next.key == "", err
}

func readBackfill(ctx context.Context, db backfilldb.DBTX, policyID string) (backfillScan, error) {
	row, err := backfilldb.New().ReadBackfill(ctx, db, policyID)
	if errors.Is(err, pgx.ErrNoRows) {
		return backfillScan{}, ErrPolicyUnavailable
	}
	if err != nil {
		return backfillScan{}, err
	}
	return backfillScan{
		policy: Policy{ID: policyID, APIBase: row.ApiBase, App: row.Slug, Prefix: row.Prefix,
			SourceBucket: row.SourceBucket, TargetBucket: row.TargetBucket},
		cursor: sourceVersionCursor{row.KeyMarker, row.VersionMarker}, pages: row.Pages, done: row.Done,
		boundaryTracked: row.BoundaryTracked,
	}, nil
}

func (s Store) readBackfill(ctx context.Context, policyID string) (backfillScan, error) {
	return readBackfill(ctx, s.Pool, policyID)
}

func (s Store) commitBackfillPage(ctx context.Context, scan backfillScan, batch sourceVersionPage) (bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	id := scan.policy.ID
	queries := backfilldb.New()
	// Protect the policy from deletion without taking the replication worker
	// lease or excluding the live-write trigger's key-share lock.
	if _, err := queries.LockBackfillPolicy(ctx, tx, id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = ErrPolicyUnavailable
		}
		return false, err
	}
	current, err := readBackfill(ctx, tx, id)
	if err != nil {
		return false, err
	}
	if current.policy != scan.policy {
		return false, ErrPolicyUnavailable
	}
	if current.done || current.pages != scan.pages || current.cursor != scan.cursor {
		return false, nil
	}
	if scan.pages == 0 {
		if err := queries.StartBackfill(ctx, tx, id); err != nil {
			return false, err
		}
	}

	// A competing enumerator may have committed since the read above. Only
	// the winner for this cursor can add work and counts in this transaction.
	updated, err := queries.CheckpointBackfill(ctx, tx, backfilldb.CheckpointBackfillParams{
		PolicyID: id, ExpectedPages: scan.pages, KeyMarker: batch.next.key, VersionMarker: batch.next.version,
		Scanned: int64(batch.scanned), NullsSkipped: int64(batch.nulls), MarkersSkipped: int64(batch.markers),
	})
	if err != nil || updated == 0 {
		return false, err
	}
	if batch.next.key != "" {
		saved, err := queries.RecordBackfillBoundary(ctx, tx, backfilldb.RecordBackfillBoundaryParams{
			PolicyID: id, KeyMarker: batch.next.key, VersionMarker: batch.next.version,
		})
		if err != nil {
			return false, err
		}
		if saved == 0 {
			return false, errors.New("backfill pagination repeated a committed boundary")
		}
	}
	if len(batch.items) != 0 {
		if err := admitBackfillItems(ctx, tx, id, batch.items); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

func admitBackfillItems(ctx context.Context, tx pgx.Tx, policyID string, items []sourceVersionCandidate) error {
	payload, err := json.Marshal(items)
	if err != nil {
		return err
	}
	queries := backfilldb.New()
	if err := queries.AdmitBackfillItems(ctx, tx, backfilldb.AdmitBackfillItemsParams{
		PolicyID: policyID, Candidates: payload,
	}); err != nil {
		return err
	}
	// Use a separate statement to see versions inserted above and versions
	// whose concurrent live-write insert won. Check their immutable metadata
	// before counting those rows toward this backfill.
	matched, err := queries.TrackBackfillItems(ctx, tx, backfilldb.TrackBackfillItemsParams{
		PolicyID: policyID, Candidates: payload,
	})
	if err == nil && matched != int64(len(items)) {
		return errors.New("backfill version metadata differs from queued work")
	}
	return err
}
