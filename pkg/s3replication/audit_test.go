package s3replication

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type auditProbePlacement struct {
	AuditPlacement
	current func(context.Context, string, string, string) (Version, error)
}

func (p auditProbePlacement) Current(ctx context.Context, app, bucket, key string) (Version, error) {
	return p.current(ctx, app, bucket, key)
}

func TestReplicationAuditResumesAndReportsDestinationDrift(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	if err := store.EnableDeleteMarkers(ctx, policy.ID); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	copyWorker := Worker{Store: store, Placement: placement}
	const total = auditPageSize + 2
	key := func(i int) string { return fmt.Sprintf("docs/%03d", i) }
	var updating, deleting qualificationObject
	for i := range total {
		obj, err := seed.put(ctx, key(i), "", strings.NewReader(key(i)))
		if err != nil {
			t.Fatal(err)
		}
		if i == 2 {
			updating = obj
		}
		if i == auditPageSize {
			deleting = obj
		}
		if worked, err := copyWorker.RunOnce(ctx, policy.ID); err != nil || !worked {
			t.Fatalf("copy %s failed: %t, %v", key(i), worked, err)
		}
	}
	marker, err := f.CreateObjectDeletion(ctx, policy.App, policy.SourceBucket,
		api.ObjectDeletionRequest{ID: uuid.NewString(), Key: deleting.Key, ExpectedCurrentVersionID: deleting.ID})
	if err != nil || !marker.DeleteMarker {
		t.Fatalf("source deletion did not publish a marker: %+v, %v", marker, err)
	}
	if worked, err := copyWorker.RunOnce(ctx, policy.ID); err != nil || !worked {
		t.Fatalf("marker replication failed: %t, %v", worked, err)
	}

	// Leave the new destination version committed under a pending upload ID.
	// The audit must defer this key while the copy journal is reconciling.
	if _, err := seed.put(ctx, updating.Key, updating.ETag, strings.NewReader("overwrite still settling")); err != nil {
		t.Fatal(err)
	}
	stopped := Worker{Store: interruptedFinish{store}, Placement: placement}
	if worked, err := stopped.RunOnce(ctx, policy.ID); !worked || err == nil {
		t.Fatalf("expected a committed write and an interrupted finish: %t, %v", worked, err)
	}

	f.mu.Lock()
	target := f.buckets[policy.TargetBucket]
	removed := target[key(1)][0].version.ID
	delete(target, key(1))
	newer := Version{ID: uuid.NewString(), ETag: `"newer-target"`}
	target[key(auditPageSize)] = append(target[key(auditPageSize)], fixtureObject{version: newer, data: []byte("newer")})
	f.mu.Unlock()
	snapshot := func() map[string]map[string][]Version {
		f.mu.Lock()
		defer f.mu.Unlock()
		out := make(map[string]map[string][]Version)
		for bucket, keys := range f.buckets {
			out[bucket] = make(map[string][]Version)
			for key, history := range keys {
				for _, v := range history {
					out[bucket][key] = append(out[bucket][key], v.version)
				}
			}
		}
		return out
	}
	before := snapshot()
	runner := AuditRunner{Store: store, Placement: placement}
	auditID, err := runner.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if done, err := runner.RunPage(ctx, policy.ID, auditID); err != nil || done {
		t.Fatalf("first page yielded done=%t, %v", done, err)
	}
	partial, err := store.AuditReport(ctx, policy.ID, auditID, "")
	if err != nil || partial.Pages != 1 || partial.KeysReviewed != auditPageSize ||
		partial.Missing != 1 || partial.Deferred != 1 || partial.CompletedAt != nil {
		t.Fatalf("incorrect partial report: %+v, %v", partial, err)
	}
	if len(partial.Findings) != 2 || partial.Findings[0].Key != key(1) ||
		partial.Findings[0].ExpectedVersion != removed || partial.Findings[1].Code != "deferred" {
		t.Fatalf("unexpected partial findings: %+v", partial.Findings)
	}
	if exact, err := store.AuditReport(ctx, policy.ID, auditID, key(1)); err != nil ||
		len(exact.Findings) != 1 || exact.Findings[0].Key != key(2) {
		t.Fatalf("report cursor repeated or skipped a finding: %+v, %v", exact, err)
	}

	cancelCtx, cancel := context.WithCancel(ctx)
	interrupted := AuditRunner{Store: store, Placement: auditProbePlacement{placement, func(ctx context.Context, app, bucket, k string) (Version, error) {
		v, err := placement.Current(ctx, app, bucket, k)
		cancel()
		return v, err
	}}}
	if done, err := interrupted.RunPage(cancelCtx, policy.ID, auditID); done || !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted page returned done=%t, %v", done, err)
	}
	cancel()
	unchanged, err := store.AuditReport(ctx, policy.ID, auditID, "")
	if err != nil || !reflect.DeepEqual(partial, unchanged) {
		t.Fatalf("interruption changed the committed report: %+v, %v", unchanged, err)
	}

	var visited []string
	resumed := AuditRunner{Store: Store{Pool: pool}, Placement: auditProbePlacement{placement, func(ctx context.Context, app, bucket, k string) (Version, error) {
		visited = append(visited, k)
		if k == key(auditPageSize+1) {
			return Version{}, &api.APIError{Problem: api.Problem{Status: http.StatusServiceUnavailable}}
		}
		return placement.Current(ctx, app, bucket, k)
	}}}
	if id, err := resumed.Start(ctx, policy.ID); err != nil || id != auditID {
		t.Fatalf("replacement created another audit: %s, %v", id, err)
	}
	if done, err := resumed.RunPage(ctx, policy.ID, auditID); err != nil || !done {
		t.Fatalf("replacement failed to complete: %t, %v", done, err)
	}
	if !reflect.DeepEqual(visited, []string{key(auditPageSize), key(auditPageSize + 1)}) {
		t.Fatalf("replacement revisited the committed page or skipped keys: %v", visited)
	}
	report, err := store.AuditReport(ctx, policy.ID, auditID, "")
	if err != nil || report.CompletedAt == nil || report.Pages != 2 || report.KeysReviewed != total ||
		report.Matched != total-4 || report.Missing != 1 || report.HeadChanged != 1 || report.Unverified != 1 || report.Deferred != 1 {
		t.Fatalf("unexpected final report: %+v, %v", report, err)
	}
	if len(report.Findings) != 4 || report.Findings[2].Code != "head_changed" ||
		!report.Findings[2].ExpectedDeleteMarker || report.Findings[2].ObservedVersion != newer.ID ||
		report.Findings[3].Code != "unverified" {
		t.Fatalf("audit did not distinguish changed and unverified versions: %+v", report.Findings)
	}
	if current := snapshot(); !reflect.DeepEqual(current, before) {
		t.Fatal("the audit changed an object version")
	}
	status, err := store.Status(ctx, policy.ID)
	if err != nil || status.Audit == nil || status.Audit.ID != auditID || status.Completed != total+1 || status.Pending != 1 {
		t.Fatalf("incorrect audit status or changed copy queue: %+v, %v", status, err)
	}
	next, err := resumed.Start(ctx, policy.ID)
	if err != nil || next == auditID {
		t.Fatalf("failed to start a fresh audit after completion: %s, %v", next, err)
	}
	status, err = store.Status(ctx, policy.ID)
	if err != nil || status.Audit == nil || status.Audit.ID != next || status.Audit.CompletedAt != nil ||
		status.Audit.LastCompletedAt == nil || !status.Audit.LastCompletedAt.Equal(*report.CompletedAt) {
		t.Fatalf("active audit hid the prior completion: %+v, %v", status, err)
	}
}

func TestReplicationAuditDefersHeadChangedDuringProviderRead(t *testing.T) {
	pool, account, app, policy := replicationTestDB(t)
	ctx := t.Context()
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	key := "docs/concurrent"
	first, err := seed.put(ctx, key, "", strings.NewReader("first"))
	if err != nil {
		t.Fatal(err)
	}
	copyWorker := Worker{Store: store, Placement: placement}
	copyOne := func() {
		t.Helper()
		if worked, err := copyWorker.RunOnce(ctx, policy.ID); err != nil || !worked {
			t.Fatalf("copy failed: %t, %v", worked, err)
		}
	}
	copyOne()
	if _, err := seed.put(ctx, key, first.ETag, strings.NewReader("second")); err != nil {
		t.Fatal(err)
	}
	runner := AuditRunner{Store: store, Placement: auditProbePlacement{placement, func(ctx context.Context, app, bucket, key string) (Version, error) {
		// The audit captured the prior recorded head before this call.
		copyOne()
		return placement.Current(ctx, app, bucket, key)
	}}}
	auditID, err := runner.Start(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if done, err := runner.RunPage(ctx, policy.ID, auditID); err != nil || !done {
		t.Fatalf("audit failed: %t, %v", done, err)
	}
	report, err := store.AuditReport(ctx, policy.ID, auditID, "")
	if err != nil || report.Deferred != 1 || report.HeadChanged != 0 || report.Missing != 0 ||
		len(report.Findings) != 1 || report.Findings[0].Code != "deferred" {
		t.Fatalf("concurrent copy produced a false finding: %+v, %v", report, err)
	}
}
