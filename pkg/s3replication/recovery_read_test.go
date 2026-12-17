package s3replication

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type recoveryReadTestClient struct {
	*readinessTargetClient
	requests []api.ObjectRecoverySignRequest
}

func (c *recoveryReadTestClient) SignReplicaRecoveryRead(_ context.Context, _, bucket string, req api.ObjectRecoverySignRequest) (api.ObjectRecoverySignedRequest, error) {
	c.requests = append(c.requests, req)
	return api.ObjectRecoverySignedRequest{
		ObjectSignedRequest: api.ObjectSignedRequest{
			URL:    "https://replica.example.test/" + bucket + "/" + req.Key + "?" + url.Values{"versionId": {req.VersionID}}.Encode(),
			Method: http.MethodGet, ExpiresAt: time.Now().Add(time.Duration(req.ExpiresIn) * time.Second),
		},
		AuditID: uuid.NewString(),
	}, nil
}

func TestRecoveryReadRechecksReceiptSelectionsOnTargetOnly(t *testing.T) {
	ctx := t.Context()
	pool, account, app, policy := replicationTestDB(t)
	store := Store{Pool: pool}
	if err := store.Enroll(ctx, policy); err != nil {
		t.Fatal(err)
	}
	f := newQualificationFixture(t, newFixturePlacement(t, pool, policy, account, app))
	placement := APIPlacement{Client: f, ScratchDir: t.TempDir()}
	seed := qualificationRun{QualificationRunner: QualificationRunner{Store: store, Placement: placement}, policy: policy}
	const key, payload = "docs/critical", "verified read data"
	if _, err := seed.put(ctx, key, "", strings.NewReader(payload)); err != nil {
		t.Fatal(err)
	}
	runRepairTestWorker(t, Worker{Store: store, Placement: placement}, policy.ID)

	client := &recoveryReadTestClient{readinessTargetClient: &readinessTargetClient{objectClient: f, target: policy.TargetBucket}}
	runner := ReplicaReadinessRunner{Store: store, Placement: APIPlacement{Client: client}}
	receipt, err := runner.Run(ctx, ReplicaReadinessRequest{
		PolicyID: policy.ID, Keys: []string{key}, MaxBytes: DefaultScrubReadBudget, MaxAuditAge: DefaultReplicaAuditMaxAge,
	})
	if err != nil || receipt.DrillState != "passed" {
		t.Fatalf("could not run the initial target-only drill: %+v, %v", receipt, err)
	}
	req := ReplicaRecoveryReadRequest{
		PolicyID: policy.ID, Keys: []string{key}, ExpiresIn: DefaultReplicaRecoveryExpirySeconds,
		MaxReadBytes: int64(len(payload)) + 1, Receipt: receipt,
	}
	// A drill can take longer than the freshness window at the gateway's
	// supported transfer rate. Its completion is still recent.
	req.Receipt.SnapshotAt = req.Receipt.FinishedAt.Add(-18 * time.Minute)
	report, err := runner.IssueRecoveryReads(ctx, req)
	if err != nil || len(report.Downloads) != 1 || len(client.requests) != 1 || len(client.readKeys) != 2 {
		t.Fatalf("recovery command did not re-read and sign the selected replica: %+v, %v", report, err)
	}
	out, signed := report.Downloads[0], client.requests[0]
	if out.VersionID != receipt.Samples[0].TargetVersionID || out.SHA256 != receipt.Samples[0].ExpectedSHA256 ||
		!immutableID(out.AuditID) || !signed.ValidRecoveryRead() || signed.Recovery.PolicyID != policy.ID {
		t.Fatal("issued recovery capability did not preserve the selected version and its audit ID")
	}

	stale := req
	stale.Receipt.FinishedAt = time.Now().Add(-16 * time.Minute)
	if !stale.Receipt.FinishedAt.After(stale.Receipt.SnapshotAt) {
		t.Fatal("test receipt timestamps must be in order")
	}
	if _, err := runner.IssueRecoveryReads(ctx, stale); err == nil {
		t.Fatal("accepted an old readiness receipt")
	}
	wrongBucket := req
	wrongBucket.Receipt.TargetBucket = uuid.NewString()
	if _, err := runner.IssueRecoveryReads(ctx, wrongBucket); err == nil {
		t.Fatal("accepted a receipt for another bucket")
	}
	noProof := req
	noProof.Keys = []string{"docs/unselected"}
	if _, err := runner.IssueRecoveryReads(ctx, noProof); err == nil {
		t.Fatal("issued a link for an unverified key")
	}
	f.mu.Lock()
	original := f.buckets[policy.TargetBucket][key][0]
	original.data[0] ^= 1
	f.mu.Unlock()
	if _, err := runner.IssueRecoveryReads(ctx, req); err == nil {
		t.Fatal("trusted the receipt when replica bytes no longer matched")
	}
	f.mu.Lock()
	f.buckets[policy.TargetBucket][key] = append(f.buckets[policy.TargetBucket][key], fixtureObject{
		version: Version{ID: uuid.NewString(), ETag: original.version.ETag}, data: []byte(payload),
	})
	f.mu.Unlock()
	if _, err := runner.IssueRecoveryReads(ctx, req); err == nil || len(client.requests) != 1 {
		t.Fatalf("competing same-ETag version escaped the check: %v, %d signed requests", err, len(client.requests))
	}
}

func TestRecoveryReadRejectsOpenChecksumFindingBeforeReading(t *testing.T) {
	store, f, placement, finding, damaged := prepareCorruptionRepair(t)
	ctx := t.Context()
	f.mu.Lock()
	f.buckets[f.policy.TargetBucket][finding.Key][0].data = []byte(corruptionRepairPayload)
	f.mu.Unlock()
	client := &recoveryReadTestClient{readinessTargetClient: &readinessTargetClient{objectClient: f, target: f.policy.TargetBucket}}
	placement.Client = client
	runner := ReplicaReadinessRunner{Store: store, Placement: placement}
	readiness := ReplicaReadinessRequest{
		PolicyID: finding.PolicyID, Keys: []string{finding.Key},
		MaxBytes: DefaultScrubReadBudget, MaxAuditAge: DefaultReplicaAuditMaxAge,
	}
	// Model a passing receipt generated before the mismatch was recorded.
	mustExec(t, store.Pool, "UPDATE object_replication_scrub_findings SET code='unverified' WHERE scrub_id=$1", finding.ScrubID)
	earlier, err := runner.Run(ctx, readiness)
	if err != nil || earlier.DrillState != "passed" || len(client.readKeys) != 1 {
		t.Fatalf("expected a passing drill before the checksum finding: %+v, %v", earlier, err)
	}
	mustExec(t, store.Pool, "UPDATE object_replication_scrub_findings SET code='checksum_mismatch' WHERE scrub_id=$1", finding.ScrubID)

	blocked, err := runner.Run(ctx, readiness)
	if err != nil || blocked.DrillState != "failed" || len(blocked.Samples) != 1 ||
		blocked.Samples[0].Outcome != replicaOpenChecksumFinding || blocked.Samples[0].TargetVersionID != damaged.ID ||
		blocked.Samples[0].BytesRead != 0 || len(client.readKeys) != 1 {
		t.Fatalf("readiness should identify the blocked version without reading it: %+v, %v", blocked, err)
	}
	_, err = runner.IssueRecoveryReads(ctx, ReplicaRecoveryReadRequest{
		PolicyID: finding.PolicyID, Keys: readiness.Keys, MaxReadBytes: readiness.MaxBytes,
		ExpiresIn: DefaultReplicaRecoveryExpirySeconds, Receipt: earlier,
	})
	if err == nil || !strings.Contains(err.Error(), "open checksum finding") ||
		len(client.readKeys) != 1 || len(client.requests) != 0 {
		t.Fatalf("the prior passing receipt should fail before another read or any signing: %v", err)
	}
}
