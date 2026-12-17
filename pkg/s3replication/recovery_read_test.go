package s3replication

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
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
	store, f, placement, finding, damaged := prepareReplicaBeforeChecksumFinding(t)
	ctx := t.Context()
	client := &recoveryReadTestClient{readinessTargetClient: &readinessTargetClient{objectClient: f, target: f.policy.TargetBucket}}
	placement.Client = client
	runner := ReplicaReadinessRunner{Store: store, Placement: placement}
	readiness := ReplicaReadinessRequest{
		PolicyID: finding.PolicyID, Keys: []string{finding.Key},
		MaxBytes: DefaultScrubReadBudget, MaxAuditAge: DefaultReplicaAuditMaxAge,
	}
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

func prepareReplicaBeforeChecksumFinding(t *testing.T) (Store, *qualificationFixture, APIPlacement, CorruptionRepairRequest, Version) {
	t.Helper()
	store, f, placement, finding, damaged := prepareCorruptionRepair(t)
	f.mu.Lock()
	f.buckets[f.policy.TargetBucket][finding.Key][0].data = []byte(corruptionRepairPayload)
	f.mu.Unlock()
	// The fixture can model when a checksum mismatch becomes known.
	mustExec(t, store.Pool, "UPDATE object_replication_scrub_findings SET code='unverified' WHERE scrub_id=$1", finding.ScrubID)
	return store, f, placement, finding, damaged
}

func TestReplicaReadinessRechecksChecksumFindingsAfterReading(t *testing.T) {
	store, f, placement, finding, damaged := prepareReplicaBeforeChecksumFinding(t)
	ctx := t.Context()
	target := &readinessTargetClient{objectClient: f, target: f.policy.TargetBucket}
	placement.Client = target
	runner := ReplicaReadinessRunner{Store: store, Placement: placement}
	req := ReplicaReadinessRequest{
		PolicyID: finding.PolicyID, Keys: []string{finding.Key},
		MaxBytes: DefaultScrubReadBudget, MaxAuditAge: DefaultReplicaAuditMaxAge,
	}
	// A scrub can publish a mismatch from an earlier read while the drill
	// verifies healthy bytes. Only a finding for the sampled version blocks it.
	target.afterSign = func(api.ObjectSignRequest) {
		mustExec(t, store.Pool, "UPDATE object_replication_scrub_findings SET code='checksum_mismatch',target_version_id=$2 WHERE scrub_id=$1",
			finding.ScrubID, uuid.NewString())
	}
	unrelated, err := runner.Run(ctx, req)
	if err != nil || unrelated.DrillState != "passed" || len(unrelated.Samples) != 1 ||
		unrelated.Samples[0].Outcome != "verified" {
		t.Fatalf("a finding for a different version should not block the drill: %+v, %v", unrelated, err)
	}

	target.afterSign = func(api.ObjectSignRequest) {
		mustExec(t, store.Pool, "UPDATE object_replication_scrub_findings SET target_version_id=$2 WHERE scrub_id=$1",
			finding.ScrubID, damaged.ID)
	}
	blocked, err := runner.Run(ctx, req)
	if err != nil || blocked.DrillState != "failed" || len(blocked.Samples) != 1 ||
		blocked.Samples[0].Outcome != replicaOpenChecksumFinding || blocked.Samples[0].TargetVersionID != damaged.ID ||
		blocked.Samples[0].BytesRead != int64(len(corruptionRepairPayload)) || len(target.readKeys) != 2 {
		t.Fatalf("a finding for the verified version must block a passing receipt: %+v, %v", blocked, err)
	}
}

func TestRecoveryReadUsesIntegrityViewOnSearchPath(t *testing.T) {
	store, f, placement, finding, _ := prepareReplicaBeforeChecksumFinding(t)
	ctx := t.Context()
	mustExec(t, store.Pool, "CREATE SCHEMA replication_reporting")
	mustExec(t, store.Pool, "ALTER VIEW object_replication_integrity_findings SET SCHEMA replication_reporting")
	config := store.Pool.Config()
	config.ConnConfig.RuntimeParams["search_path"] = "replication_reporting,public"
	scoped, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(scoped.Close)

	client := &recoveryReadTestClient{readinessTargetClient: &readinessTargetClient{objectClient: f, target: f.policy.TargetBucket}}
	placement.Client = client
	runner := ReplicaReadinessRunner{Store: Store{Pool: scoped}, Placement: placement}
	req := ReplicaReadinessRequest{
		PolicyID: finding.PolicyID, Keys: []string{finding.Key},
		MaxBytes: DefaultScrubReadBudget, MaxAuditAge: DefaultReplicaAuditMaxAge,
	}
	receipt, err := runner.Run(ctx, req)
	if err != nil || receipt.Integrity == nil || receipt.DrillState != "passed" {
		t.Fatalf("the drill should use the readable integrity view outside public: %+v, %v", receipt, err)
	}
	result, err := runner.IssueRecoveryReads(ctx, ReplicaRecoveryReadRequest{
		PolicyID: finding.PolicyID, Keys: req.Keys, MaxReadBytes: req.MaxBytes,
		ExpiresIn: DefaultReplicaRecoveryExpirySeconds, Receipt: receipt,
	})
	if err != nil || len(result.Downloads) != 1 || len(client.requests) != 1 {
		t.Fatalf("recovery should use the same integrity view as readiness: %+v, %v", result, err)
	}
}
