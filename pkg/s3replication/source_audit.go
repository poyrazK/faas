package s3replication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3replication/backfilldb"
	"github.com/onebox-faas/faas/pkg/s3replication/workdb"
)

const sourceAuditWindow = 24 * time.Hour

type SourceAuditRunner struct {
	Store     Store
	Placement APIPlacement
}

// Start resumes the active source coverage audit or starts a fresh scan.
func (r SourceAuditRunner) Start(ctx context.Context, policyID string) (string, error) {
	if _, err := r.Store.readBackfill(ctx, policyID); err != nil {
		return "", err
	}
	id, err := workdb.New().StartReplicationSourceAudit(ctx, r.Store.Pool, workdb.StartReplicationSourceAuditParams{
		PolicyID: policyID, AuditID: uuid.NewString(),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrPolicyUnavailable
	}
	return id, err
}

type sourceAuditPage struct {
	next             sourceVersionCursor
	lastReviewedKey  string
	scanned, skipped int64
	candidates       []sourceVersionCandidate
	unverified       []SourceAuditFinding
}

// RunPage checks a bounded source inventory page. It persists evidence and
// the continuation together so an interruption can safely replay the page.
func (r SourceAuditRunner) RunPage(ctx context.Context, policyID, auditID string) (done bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, auditPageTimeout)
	defer cancel()
	q, pool := workdb.New(), r.Store.Pool
	scan, err := readSourceAudit(ctx, pool, policyID, auditID)
	if err != nil || scan.CompletedAt.Valid {
		return scan.CompletedAt.Valid, err
	}
	defer func() {
		if err == nil {
			return
		}
		// Publish the saved observations even if the provider fails on
		// the page that would have closed the window.
		finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), auditPageTimeout)
		defer finishCancel()
		rows, finishErr := q.FinishExpiredReplicationSourceAudit(finishCtx, pool, workdb.FinishExpiredReplicationSourceAuditParams{
			PolicyID: policyID, AuditID: auditID, ExpectedPages: scan.Pages, WindowSeconds: int32(sourceAuditWindow / time.Second),
		})
		if finishErr != nil {
			err = errors.Join(err, fmt.Errorf("finish expired source audit: %w", finishErr))
		} else if rows != 0 {
			done = true
		}
	}()
	current, err := r.Store.readBackfill(ctx, policyID)
	if err != nil {
		return false, err
	}
	policy := current.policy
	preflight, stop := context.WithTimeout(ctx, auditPreflightTimeout)
	err = r.Placement.CheckVersioning(preflight, policy)
	stop()
	if err != nil {
		return false, fmt.Errorf("check source audit placements: %w", err)
	}
	page, err := r.readPage(ctx, policy, scan)
	if err != nil {
		return false, err
	}
	if len(page.candidates) == 0 {
		return r.Store.checkpointSourceAudit(ctx, policy, scan, page, nil, nil)
	}

	payload, err := json.Marshal(page.candidates)
	if err != nil {
		return false, err
	}
	initial, err := q.ReadReplicationSourceAuditEvidence(ctx, pool, workdb.ReadReplicationSourceAuditEvidenceParams{
		PolicyID: policyID, Candidates: payload,
	})
	if err != nil {
		return false, fmt.Errorf("read initial source coverage evidence: %w", err)
	}
	seen := make(map[string]string, len(initial))
	for _, row := range initial {
		seen[row.ObjectKey] = row.CoverageState
	}
	for _, item := range page.candidates {
		if seen[item.Key] != "gap" {
			continue
		}
		probe, stop := context.WithTimeout(ctx, auditProbeTimeout)
		observed, err := r.Placement.Current(probe, policy.App, policy.SourceBucket, item.Key)
		stop()
		if err := ctx.Err(); err != nil {
			return false, err
		}
		switch {
		case err != nil:
			seen[item.Key] = "unverified"
		case observed.Deleted || observed.ID != item.Version:
			seen[item.Key] = "deferred"
		case observed.ETag != item.ETag:
			seen[item.Key] = "unverified"
		}
	}
	return r.Store.checkpointSourceAudit(ctx, policy, scan, page, payload, seen)
}

func (r SourceAuditRunner) readPage(ctx context.Context, policy Policy, scan workdb.ObjectReplicationSourceAudit) (sourceAuditPage, error) {
	cursor := sourceVersionCursor{scan.KeyMarker, scan.VersionMarker}
	listing, err := r.Placement.Client.ListObjectBucketVersions(ctx, policy.App, policy.SourceBucket,
		api.ObjectVersionListRequest{Prefix: policy.Prefix, Limit: auditPageSize, KeyMarker: cursor.key, VersionIDMarker: cursor.version})
	if err != nil {
		return sourceAuditPage{}, fmt.Errorf("list source audit versions: %w", err)
	}
	batch, err := validateSourceVersionPage(policy.Prefix, cursor, listing, auditPageSize)
	if err != nil {
		return sourceAuditPage{}, fmt.Errorf("validate source audit listing: %w", err)
	}
	// The provider can group data versions and delete markers separately
	// within a page. Visit keys in order without changing its continuation.
	slices.SortFunc(batch.items, func(a, b sourceVersionCandidate) int { return strings.Compare(a.Key, b.Key) })
	page := sourceAuditPage{
		next: batch.next, lastReviewedKey: scan.LastReviewedKey,
		scanned: int64(batch.scanned), skipped: int64(batch.markers + batch.nulls),
		candidates: make([]sourceVersionCandidate, 0, len(batch.items)),
	}
	for _, item := range batch.items {
		// A page can start inside the history of the previous key. Count
		// that key once even when the listing shifts during pagination.
		if item.Key <= page.lastReviewedKey {
			continue
		}
		page.lastReviewedKey = item.Key
		if item.Size > MaxPilotObjectBytes || !validKey(item.Key) {
			page.skipped++
			continue
		}
		page.candidates = append(page.candidates, item)
	}
	for _, item := range listing.Items {
		if item.IsLatest && (item.DeleteMarker || item.VersionID == "null") {
			page.lastReviewedKey = max(page.lastReviewedKey, item.Key)
		}
	}
	err = r.checkSourceAuditHistory(ctx, policy, listing.Items, cursor, scan.LastReviewedKey, &page)
	return page, err
}

// A page containing only history for a key does not establish its current
// state. Check it, including a continuation key the previous page omitted.
func (r SourceAuditRunner) checkSourceAuditHistory(ctx context.Context, policy Policy, items []api.ObjectVersion,
	cursor sourceVersionCursor, after string, page *sourceAuditPage,
) error {
	versions := make(map[string]api.ObjectVersion)
	if cursor.key > after {
		versions[cursor.key] = api.ObjectVersion{Key: cursor.key, VersionID: cursor.version}
	}
	for _, item := range items {
		if item.Key <= after {
			continue
		}
		previous := versions[item.Key]
		if item.IsLatest || !previous.IsLatest && !immutableID(previous.VersionID) {
			versions[item.Key] = item
		}
	}
	for _, key := range slices.Sorted(maps.Keys(versions)) {
		version := versions[key]
		if version.IsLatest {
			continue
		}
		probe, stop := context.WithTimeout(ctx, auditProbeTimeout)
		head, found, err := r.Placement.head(probe, policy.App, policy.SourceBucket, key, "", "")
		var current api.ObjectVersion
		if err == nil && found {
			current, _ = r.Placement.currentVersion(probe, policy.App, policy.SourceBucket, key)
		}
		stop()
		if err := ctx.Err(); err != nil {
			return err
		}
		page.lastReviewedKey = max(page.lastReviewedKey, key)
		if err == nil && !found {
			continue
		}
		if found && !current.DeleteMarker && current.ETag == head.ETag && current.SizeBytes == *head.SizeBytes {
			if current.VersionID == "null" || current.SizeBytes > MaxPilotObjectBytes || !validKey(key) {
				page.skipped++
			} else {
				page.candidates = append(page.candidates, sourceVersionCandidate{
					Key: key, Version: current.VersionID, ETag: current.ETag, Size: current.SizeBytes,
				})
			}
			continue
		}
		if immutableID(current.VersionID) {
			version.VersionID = current.VersionID
		}
		if !immutableID(version.VersionID) {
			return fmt.Errorf("source audit cannot verify the current version of %q from the listed history", key)
		}
		page.unverified = append(page.unverified, SourceAuditFinding{Key: key, SourceVersionID: version.VersionID, Code: "unverified"})
	}
	return nil
}

func (s Store) checkpointSourceAudit(ctx context.Context, policy Policy, scan workdb.ObjectReplicationSourceAudit,
	page sourceAuditPage, candidates []byte, seen map[string]string,
) (bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := backfilldb.New().LockBackfillPolicy(ctx, tx, policy.ID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = ErrPolicyUnavailable
		}
		return false, err
	}
	current, err := readBackfill(ctx, tx, policy.ID)
	if err != nil {
		return false, err
	}
	if current.policy != policy {
		return false, ErrPolicyUnavailable
	}
	q := workdb.New()
	id := scan.ID.String()
	_, err = q.LockReplicationSourceAuditPage(ctx, tx, workdb.LockReplicationSourceAuditPageParams{
		PolicyID: policy.ID, AuditID: id, ExpectedPages: scan.Pages,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if page.next.key != "" {
		saved, err := q.RecordReplicationSourceAuditBoundary(ctx, tx, workdb.RecordReplicationSourceAuditBoundaryParams{
			AuditID: id, KeyMarker: page.next.key, VersionMarker: page.next.version,
		})
		if err != nil {
			return false, err
		}
		if saved == 0 {
			return false, errors.New("source audit pagination repeated a committed boundary")
		}
	}

	findings := page.unverified
	checkpoint := workdb.CheckpointReplicationSourceAuditParams{
		AuditID: id, KeyMarker: page.next.key, VersionMarker: page.next.version, LastReviewedKey: page.lastReviewedKey,
		Scanned: page.scanned, Skipped: page.skipped, WindowSeconds: int32(sourceAuditWindow / time.Second),
		Unverified: int64(len(findings)),
	}
	if len(page.candidates) > 0 {
		// Read exact-version evidence again after locking the checkpoint.
		// Capture or copy may have advanced while we checked the source.
		rows, err := q.ReadReplicationSourceAuditEvidence(ctx, tx, workdb.ReadReplicationSourceAuditEvidenceParams{
			PolicyID: policy.ID, Candidates: candidates,
		})
		if err != nil {
			return false, err
		}
		latest := make(map[string]string, len(rows))
		for _, row := range rows {
			latest[row.ObjectKey] = row.CoverageState
		}
		findings = append(findings, classifySourceAuditPage(&checkpoint, page.candidates, seen, latest)...)
	}
	if len(findings) != 0 {
		payload, err := json.Marshal(findings)
		if err != nil {
			return false, err
		}
		if err := q.RecordReplicationSourceAuditFindings(ctx, tx, workdb.RecordReplicationSourceAuditFindingsParams{
			AuditID: id, Findings: payload,
		}); err != nil {
			return false, err
		}
	}
	done, err := q.CheckpointReplicationSourceAudit(ctx, tx, checkpoint)
	if err != nil {
		return false, err
	}
	return done, tx.Commit(ctx)
}

func classifySourceAuditPage(checkpoint *workdb.CheckpointReplicationSourceAuditParams,
	candidates []sourceVersionCandidate, seen, latest map[string]string,
) []SourceAuditFinding {
	var findings []SourceAuditFinding
	for _, item := range candidates {
		state := latest[item.Key]
		switch observation := seen[item.Key]; {
		case observation == "deferred" || observation == "unverified":
			state = observation
		case state == "gap" && observation != "gap":
			// Coverage vanished after the initial check. Revisit this key
			// in a later scan because we did not recheck its source identity.
			state = "deferred"
		}
		switch state {
		case "replicated":
			checkpoint.Replicated++
		case "queued":
			checkpoint.Queued++
		case "blocked":
			checkpoint.Blocked++
		default:
			switch state {
			case "gap":
				checkpoint.Gaps++
			case "deferred":
				checkpoint.Deferred++
			default:
				state = "unverified"
				checkpoint.Unverified++
			}
			findings = append(findings, SourceAuditFinding{Key: item.Key, SourceVersionID: item.Version, Code: state})
		}
	}
	return findings
}
