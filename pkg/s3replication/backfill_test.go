package s3replication

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type backfillListing struct {
	*fixturePlacement
	list func(api.ObjectVersionListRequest) (api.ObjectVersionList, error)
}

func (f backfillListing) ListObjectBucketVersions(
	ctx context.Context, app, bucket string, req api.ObjectVersionListRequest,
) (api.ObjectVersionList, error) {
	if req.Limit != backfillPageSize {
		if req.Limit == 1 && req.Prefix != "docs/file" {
			return api.ObjectVersionList{}, nil
		}
		return f.fixturePlacement.ListObjectBucketVersions(ctx, app, bucket, req)
	}
	if app != f.policy.App || bucket != f.policy.SourceBucket || req.Prefix != f.policy.Prefix || req.Delimiter != "" {
		return api.ObjectVersionList{}, errors.New("scan did not use its enrolled source and prefix")
	}
	return f.list(req)
}

func listedFixture(o fixtureObject) api.ObjectVersion {
	return api.ObjectVersion{Key: "docs/file", IsLatest: true, VersionID: o.version.ID,
		ETag: o.version.ETag, SizeBytes: int64(len(o.data))}
}

func TestBackfillResumesAndKeepsNewerVerifiedReplica(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	store := Store{Pool: pool}
	ctx := t.Context()
	f := newFixturePlacement(t, pool, policy, account, app)
	baseline := f.publish(ctx, t, "before-enrollment", true)
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	if status, err := store.Status(ctx, policy.ID); err != nil || status.Backfill != nil || status.Pending != 0 {
		t.Fatalf("expected an unenqueued baseline and no scan: %+v, %v", status, err)
	}
	firstMarker := uuid.NewString()
	runner := BackfillRunner{Store: store, Placement: APIPlacement{Client: backfillListing{f,
		func(req api.ObjectVersionListRequest) (api.ObjectVersionList, error) {
			if req.KeyMarker != "" || req.VersionIDMarker != "" {
				t.Fatalf("first page started at a saved marker: %+v", req)
			}
			return api.ObjectVersionList{
				Items: []api.ObjectVersion{
					{Key: "docs/deleted", IsLatest: true, DeleteMarker: true, VersionID: firstMarker},
				},
				NextKeyMarker: "docs/deleted", NextVersionIDMarker: firstMarker,
			}, nil
		},
	}}}
	if done, err := runner.RunPage(ctx, policy.ID); done || err != nil {
		t.Fatalf("checkpoint first page: done=%t, %v", done, err)
	}
	if status, err := store.backfillStatus(ctx, policy.ID); err != nil || status == nil ||
		status.Pages != 1 || status.EnumerationCompletedAt != nil || status.CurrentDeleteMarkersSkipped != 1 {
		t.Fatalf("expected first checkpoint and one skipped marker: %+v, %v", status, err)
	}

	beforeRestart, cancel := context.WithCancel(ctx)
	cancel()
	if done, err := runner.RunPage(beforeRestart, policy.ID); done || !errors.Is(err, context.Canceled) {
		t.Fatalf("abandoned scan should stop: done=%t, %v", done, err)
	}

	worker := Worker{Store: store, Placement: APIPlacement{Client: f, ScratchDir: t.TempDir()}}
	var newer fixtureObject
	calls := 0
	resumed := BackfillRunner{Store: Store{Pool: pool}, Placement: APIPlacement{Client: backfillListing{f,
		func(req api.ObjectVersionListRequest) (api.ObjectVersionList, error) {
			calls++
			switch calls {
			case 1:
				if req.KeyMarker != "docs/deleted" || req.VersionIDMarker != firstMarker {
					t.Fatalf("restart lost the first cursor: %+v", req)
				}
				// The inventory observes this baseline just before an overwrite.
				page := api.ObjectVersionList{Items: []api.ObjectVersion{listedFixture(baseline)},
					NextKeyMarker: "docs/file", NextVersionIDMarker: baseline.version.ID}
				newer = f.publish(ctx, t, "after-enrollment", true)
				if worked, err := worker.RunOnce(ctx, policy.ID); !worked || err != nil {
					t.Fatalf("live worker could not verify the overwrite during inventory: %t, %v", worked, err)
				}
				return page, nil
			case 2:
				if req.KeyMarker != "docs/file" || req.VersionIDMarker != baseline.version.ID {
					t.Fatalf("lost the same-key history marker: %+v", req)
				}
				return api.ObjectVersionList{Items: []api.ObjectVersion{
					{Key: "docs/file", VersionID: uuid.NewString(), ETag: `"old"`},
					{Key: "docs/null\u0085", VersionID: "null", ETag: `"null"`, IsLatest: true},
				}}, nil
			default:
				t.Fatal("completed inventory called the source again")
				return api.ObjectVersionList{}, nil
			}
		},
	}}}
	if done, err := resumed.RunPage(ctx, policy.ID); done || err != nil {
		t.Fatalf("commit stale page after the live copy: done=%t, %v", done, err)
	}
	if done, err := resumed.RunPage(ctx, policy.ID); !done || err != nil {
		t.Fatalf("complete enumeration: done=%t, %v", done, err)
	}
	status, err := store.Status(ctx, policy.ID)
	b := status.Backfill
	if err != nil || b == nil || b.EnumerationCompletedAt == nil || b.Pages != 3 || b.VersionsScanned != 4 ||
		b.CurrentNullSkipped != 1 || b.CurrentDeleteMarkersSkipped != 1 || b.Pending != 1 || b.Completed != 0 ||
		status.Completed != 1 || status.Pending != 1 {
		t.Fatalf("expected inventory complete with stale work still pending: %+v, backfill=%+v, %v", status, b, err)
	}
	if worked, err := worker.RunOnce(ctx, policy.ID); !worked || err != nil {
		t.Fatalf("could not settle stale work: %t, %v", worked, err)
	}
	if done, err := resumed.RunPage(ctx, policy.ID); !done || err != nil {
		t.Fatalf("rerunning a complete backfill changed progress: done=%t, %v", done, err)
	}
	status, err = store.Status(ctx, policy.ID)
	b = status.Backfill
	if err != nil || b == nil || b.Pending != 0 || b.Completed != 0 || b.Superseded != 1 ||
		status.Completed != 1 || status.Superseded != 1 {
		t.Fatalf("stale backfill did not settle as superseded: %+v, backfill=%+v, %v", status, b, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.puts != 1 || !bytes.Equal(f.dst[f.dstHead].data, newer.data) {
		t.Fatal("backfill replaced the newer replica or wrote an extra destination version")
	}
}

func TestBackfillReusesLiveWorkAndRollsBackInvalidPage(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	store := Store{Pool: pool}
	ctx := t.Context()
	f := newFixturePlacement(t, pool, policy, account, app)
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	live := f.publish(ctx, t, "live", true)
	scan, err := store.readBackfill(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	observation := listedFixture(live)
	stale := observation
	stale.ETag = `"incorrect-etag"`
	page := api.ObjectVersionList{Items: []api.ObjectVersion{
		{Key: "docs/another", IsLatest: true, VersionID: uuid.NewString(), ETag: `"baseline"`}, stale,
	}, NextKeyMarker: stale.Key, NextVersionIDMarker: stale.VersionID}
	list := backfillListing{f, func(api.ObjectVersionListRequest) (api.ObjectVersionList, error) { return page, nil }}
	runner := BackfillRunner{Store: store, Placement: APIPlacement{Client: list}}
	if done, err := runner.RunPage(ctx, policy.ID); done || err == nil {
		t.Fatalf("expected mismatched immutable metadata to roll back: done=%t, %v", done, err)
	}
	status, err := store.Status(ctx, policy.ID)
	if err != nil || status.Backfill != nil || status.Pending != 1 {
		t.Fatalf("failed page left partial work or a checkpoint: %+v, %v", status, err)
	}

	page.Items = []api.ObjectVersion{observation}
	if done, err := runner.RunPage(ctx, policy.ID); done || err != nil {
		t.Fatalf("same boundary should succeed after rollback: done=%t, %v", done, err)
	}
	batch, err := validateSourceVersionPage(scan.policy.Prefix, scan.cursor, page, backfillPageSize)
	if err != nil {
		t.Fatal(err)
	}
	if saved, err := store.commitBackfillPage(ctx, scan, batch); saved || err != nil {
		t.Fatalf("a second enumerator advanced the same checkpoint: saved=%t, %v", saved, err)
	}
	var eventOrigin string
	if err := pool.QueryRow(ctx, `
SELECT split_part(event_id,':',1) FROM object_replication_work WHERE policy_id=$1::uuid`, policy.ID).
		Scan(&eventOrigin); err != nil || eventOrigin != "write" {
		t.Fatalf("backfill did not preserve the original event: %s, %v", eventOrigin, err)
	}
	status, err = store.Status(ctx, policy.ID)
	if b := status.Backfill; err != nil || b == nil || b.Pages != 1 || b.Pending != 1 || status.Pending != 1 {
		t.Fatalf("expected one queued version shared with live capture: %+v, backfill=%+v, %v", status, b, err)
	}

	// Two different version markers on the same key are valid. Revisiting
	// the first marker after the second would otherwise loop after restart.
	secondMarker := uuid.NewString()
	page.Items = []api.ObjectVersion{{Key: observation.Key, VersionID: secondMarker}}
	page.NextVersionIDMarker = secondMarker
	if done, err := runner.RunPage(ctx, policy.ID); done || err != nil {
		t.Fatalf("valid same-key boundary: done=%t, %v", done, err)
	}
	page.NextVersionIDMarker = observation.VersionID
	page.Items[0].VersionID = observation.VersionID
	if done, err := runner.RunPage(ctx, policy.ID); done || err == nil {
		t.Fatalf("expected a repeated boundary to be rejected: done=%t, %v", done, err)
	}
	checkpoint, err := store.readBackfill(ctx, policy.ID)
	if err != nil || checkpoint.pages != 2 || checkpoint.cursor.version != secondMarker {
		t.Fatalf("repeated boundary changed the durable cursor: %+v, %v", checkpoint, err)
	}

	page = api.ObjectVersionList{}
	if done, err := runner.RunPage(ctx, policy.ID); !done || err != nil {
		t.Fatalf("valid empty terminal page: done=%t, %v", done, err)
	}
	worker := Worker{Store: store, Placement: APIPlacement{Client: f, ScratchDir: t.TempDir()}}
	if worked, err := worker.RunOnce(ctx, policy.ID); !worked || err != nil {
		t.Fatalf("worker could not copy the shared work item: %t, %v", worked, err)
	}
	status, err = store.Status(ctx, policy.ID)
	if b := status.Backfill; err != nil || b == nil || b.Completed != 1 || b.Pending != 0 ||
		b.EnumerationCompletedAt == nil || status.Completed != 1 {
		t.Fatalf("expected one verified shared work item: %+v, backfill=%+v, %v", status, b, err)
	}
}

func TestBackfillCopiesPreEnrollmentObject(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	store := Store{Pool: pool}
	ctx := t.Context()
	f := newFixturePlacement(t, pool, policy, account, app)
	baseline := f.publish(ctx, t, "existing-object", true)
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	if err := store.SetEnabled(ctx, policy.ID, false); err != nil {
		t.Fatal(err)
	}
	list := backfillListing{f, func(api.ObjectVersionListRequest) (api.ObjectVersionList, error) {
		return api.ObjectVersionList{Items: []api.ObjectVersion{listedFixture(baseline)}}, nil
	}}
	runner := BackfillRunner{Store: store, Placement: APIPlacement{Client: list}}
	if done, err := runner.RunPage(ctx, policy.ID); !done || err != nil {
		t.Fatalf("backfill could not seed an existing object while copy was paused: done=%t, %v", done, err)
	}
	worker := Worker{Store: store, Placement: APIPlacement{Client: f, ScratchDir: t.TempDir()}}
	if worked, err := worker.RunOnce(ctx, policy.ID); worked || err != nil {
		t.Fatalf("paused worker processed a new work item: %t, %v", worked, err)
	}
	if err := store.SetEnabled(ctx, policy.ID, true); err != nil {
		t.Fatal(err)
	}
	if worked, err := worker.RunOnce(ctx, policy.ID); !worked || err != nil {
		t.Fatalf("worker did not process the seeded version after resume: %t, %v", worked, err)
	}
	status, err := store.Status(ctx, policy.ID)
	if b := status.Backfill; err != nil || b == nil || b.Completed != 1 || b.Pending != 0 ||
		b.EnumerationCompletedAt == nil || status.Completed != 1 {
		t.Fatalf("expected one verified copy of the baseline: %+v, backfill=%+v, %v", status, b, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.puts != 1 || !bytes.Equal(f.dst[f.dstHead].data, baseline.data) {
		t.Fatal("the destination did not receive the existing source bytes")
	}
}

func TestBackfillQueuesCurrentVersionOmittedAtContinuation(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	f := newFixturePlacement(t, pool, policy, account, app)
	baseline := f.publish(ctx, t, "before-enrollment-at-boundary", true)
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}

	client := backfillListing{f, func(req api.ObjectVersionListRequest) (api.ObjectVersionList, error) {
		switch {
		case req.KeyMarker == "":
			return api.ObjectVersionList{
				Items:         []api.ObjectVersion{{Key: "docs/earlier", IsLatest: true, DeleteMarker: true, VersionID: uuid.NewString()}},
				NextKeyMarker: "docs/file", NextVersionIDMarker: baseline.version.ID,
			}, nil
		case req.KeyMarker == "docs/file" && req.VersionIDMarker == baseline.version.ID:
			return api.ObjectVersionList{Items: []api.ObjectVersion{
				{Key: "docs/file", VersionID: uuid.NewString(), ETag: `"previous"`, SizeBytes: 8},
			}}, nil
		default:
			return api.ObjectVersionList{}, errors.New("unexpected backfill cursor")
		}
	}}
	runner := BackfillRunner{Store: store, Placement: APIPlacement{Client: client}}
	for i := range 2 {
		if done, err := runner.RunPage(ctx, policy.ID); err != nil || done != (i == 1) {
			t.Fatalf("backfill page %d: done=%t, %v", i, done, err)
		}
	}
	var queued int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM object_replication_work WHERE policy_id=$1 AND source_version_id=$2",
		policy.ID, baseline.version.ID).Scan(&queued); err != nil || queued != 1 {
		t.Fatalf("backfill queued %d copies of the current continuation version: %v", queued, err)
	}
	status, err := store.backfillStatus(ctx, policy.ID)
	if err != nil || status == nil || status.EnumerationCompletedAt == nil || status.Pages != 2 || status.Pending != 1 {
		t.Fatalf("continuation work was not tracked in the completed backfill: %+v, %v", status, err)
	}
}
