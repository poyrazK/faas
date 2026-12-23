package main

import (
	"context"
	"fmt"
	"strconv"
	"testing"

	"github.com/onebox-faas/faas/pkg/s3backup"
)

type retentionScaleStore struct{ largeBackupStore }

func (s retentionScaleStore) List(_ context.Context, prefix, _, cursor string) (s3backup.ListPage, error) {
	start, _ := strconv.Atoi(cursor)
	end := min(start+250, bucketBackupPolicyMaxObjects)
	var page s3backup.ListPage
	for i := start; i < end; i++ {
		page.Objects = append(page.Objects, s3backup.ListedObject{Key: fmt.Sprintf("%s%064x", prefix, i), SizeBytes: 1})
	}
	if end < bucketBackupPolicyMaxObjects {
		page.NextCursor = strconv.Itoa(end)
	}
	return page, nil
}

func (s retentionScaleStore) ListVersions(ctx context.Context, prefix, delimiter string, cursor s3backup.VersionCursor) (s3backup.VersionPage, error) {
	list, err := s.List(ctx, prefix+"objects/", delimiter, cursor.VersionID)
	if err != nil {
		return s3backup.VersionPage{}, err
	}
	var page s3backup.VersionPage
	for _, object := range list.Objects {
		page.Objects = append(page.Objects, s3backup.ListedObjectVersion{
			Key: object.Key, VersionID: "pinned-payload", SizeBytes: object.SizeBytes, Latest: true,
		})
	}
	if list.NextCursor != "" {
		page.Next = s3backup.VersionCursor{Key: list.Objects[len(list.Objects)-1].Key, VersionID: list.NextCursor}
	}
	return page, nil
}

func TestBucketBackupRetentionScansEveryPageOfFullRun(t *testing.T) {
	store := retentionScaleStore{}
	run := &observedBucketBackupRun{bucketBackupRetentionRun: bucketBackupRetentionRun{BackupID: "backup", State: "outside_retention"}}
	unversioned := make(map[string]bucketBackupPayloadProof)
	versions := bucketBackupVersionEvidence{owned: make(map[bucketBackupPayloadVersion]bucketBackupPayloadProof)}
	prefix := bucketBackupNamespace + run.BackupID + "/objects/"
	for i := range bucketBackupPolicyMaxObjects {
		key := fmt.Sprintf("%s%064x", prefix, i)
		proof := bucketBackupPayloadProof{size: 1}
		unversioned[key] = proof
		versions.owned[bucketBackupPayloadVersion{key, "pinned-payload"}] = proof
	}
	report := bucketBackupRetentionReport{Complete: true}
	collectBucketBackupRetentionPayloads(t.Context(), store, run, unversioned, nil, &report, nil)
	if !report.Complete || len(report.Payloads) != bucketBackupPolicyMaxObjects {
		t.Fatalf("full unversioned run returned %d payloads and issues %v", len(report.Payloads), report.Issues)
	}
	report = bucketBackupRetentionReport{Complete: true, Versioned: true}
	if err := versions.collectRun(t.Context(), store, run, &report, nil); err != nil {
		t.Fatal(err)
	}
	if !report.Complete || len(report.Payloads) != bucketBackupPolicyMaxObjects {
		t.Fatalf("full versioned run returned %d payloads and issues %v", len(report.Payloads), report.Issues)
	}
}

func TestBucketBackupRetentionSharesProofsAcrossLiveRuns(t *testing.T) {
	const objects = 7500
	evidence := make(bucketBackupRetentionEvidence)
	source := make([]bucketBackupRetentionReference, objects)
	for i := range source {
		source[i] = bucketBackupRetentionReference{
			Key: fmt.Sprintf("objects/%d", i), OwnerID: "base", VersionID: "version", SizeBytes: 1,
		}
	}
	for range 70 {
		manifest := &bucketBackupRetentionManifest{Objects: make([]*bucketBackupRetentionReference, 0, objects)}
		for _, ref := range source {
			manifest.Objects = append(manifest.Objects, &ref)
		}
		if err := evidence.intern(manifest); err != nil {
			t.Fatal(err)
		}
		if manifest.Objects[0] != evidence[source[0]] {
			t.Fatal("a live run retained a duplicate copy of shared ownership evidence")
		}
	}
	if len(evidence) != objects {
		t.Fatalf("expected %d distinct proofs, found %d", objects, len(evidence))
	}

	// Selected cleanup keeps all live references to reviewed keys, even
	// conflicting proofs, but drops unrelated evidence from large policies.
	wrong := source[0]
	wrong.SizeBytes = 2
	manifest := &bucketBackupRetentionManifest{Objects: []*bucketBackupRetentionReference{&wrong, &source[1]}}
	scope := bucketBackupCleanupScope{keys: map[string]bool{wrong.Key: true}}
	scope.filter(manifest)
	if err := evidence.intern(manifest); err != nil || len(manifest.Objects) != 1 || manifest.Objects[0] != &wrong ||
		len(evidence) != objects+1 {
		t.Fatalf("scoped evidence lost the conflicting proof: %+v (%v)", manifest, err)
	}
}
