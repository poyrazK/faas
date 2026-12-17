package s3replication

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const MaxReplicaRecoveryReceiptAge = 15 * time.Minute
const DefaultReplicaRecoveryExpirySeconds = 60

type ReplicaRecoveryReadRequest struct {
	PolicyID     string
	Keys         []string
	MaxReadBytes int64
	ExpiresIn    int64
	Receipt      ReplicaReadinessReceipt
}

func (r ReplicaRecoveryReadRequest) Validate() error {
	if err := (ReplicaReadinessRequest{PolicyID: r.PolicyID, Keys: r.Keys, MaxAuditAge: MaxReplicaRecoveryReceiptAge, MaxBytes: r.MaxReadBytes}).Validate(); err != nil {
		return err
	}
	if len(r.Keys) == 0 || r.ExpiresIn < 1 || r.ExpiresIn > api.MaxObjectRecoveryReadExpirySeconds {
		return errors.New("provide at least one exact recovery key and a URL lifetime of 1 to 300 seconds")
	}
	return nil
}

type ReplicaRecoveryDownload struct {
	Key       string `json:"key"`
	VersionID string `json:"version_id"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
	api.ObjectRecoverySignedRequest
}

type ReplicaRecoveryReadReport struct {
	PolicyID     string                    `json:"policy_id"`
	TargetBucket string                    `json:"target_bucket_id"`
	Downloads    []ReplicaRecoveryDownload `json:"downloads"`
}

type replicaRecoverySigner interface {
	SignReplicaRecoveryRead(context.Context, string, string, api.ObjectRecoverySignRequest) (api.ObjectRecoverySignedRequest, error)
}

// IssueRecoveryReads uses the receipt to select keys and freshly verifies all
// of them before asking the control plane to issue an auditable capability.
func (r ReplicaReadinessRunner) IssueRecoveryReads(ctx context.Context, req ReplicaRecoveryReadRequest) (ReplicaRecoveryReadReport, error) {
	if err := req.Validate(); err != nil {
		return ReplicaRecoveryReadReport{}, err
	}
	if err := validateRecoveryReceipt(req.Receipt, req.PolicyID, time.Now()); err != nil {
		return ReplicaRecoveryReadReport{}, err
	}
	signer, ok := r.Placement.Client.(replicaRecoverySigner)
	if !ok {
		return ReplicaRecoveryReadReport{}, errors.New("replica recovery signing is unavailable")
	}
	snapshotCtx, stop := context.WithTimeout(ctx, 30*time.Second)
	snapshot, target, heads, err := r.Store.replicaReadinessSnapshot(snapshotCtx, ReplicaReadinessRequest{
		PolicyID: req.PolicyID, Keys: req.Keys,
	})
	stop()
	if err != nil {
		return ReplicaRecoveryReadReport{}, err
	}
	if snapshot.TargetBucket != req.Receipt.TargetBucket || snapshot.SourceBucket != req.Receipt.SourceBucket ||
		snapshot.Prefix != req.Receipt.Prefix || !snapshot.TargetConfigured {
		return ReplicaRecoveryReadReport{}, errors.New("drill receipt does not match the current replica placement")
	}
	if snapshot.Integrity == nil {
		return ReplicaRecoveryReadReport{}, errors.New("recovery requires SELECT access to object_replication_integrity_findings")
	}
	if err := validateRecoverySelection(req, snapshot.Prefix, heads); err != nil {
		return ReplicaRecoveryReadReport{}, err
	}

	preflight, stop := context.WithTimeout(ctx, auditPreflightTimeout)
	err = r.Placement.CheckAuditTarget(preflight, target)
	stop()
	if err != nil {
		return ReplicaRecoveryReadReport{}, fmt.Errorf("check recovery placement: %w", err)
	}
	remaining := req.MaxReadBytes
	for _, key := range req.Keys {
		sample := r.verifyReplicaRead(ctx, target, heads[key].ListReplicationScrubHeadsRow, true, &remaining)
		if sample.Outcome != "verified" {
			return ReplicaRecoveryReadReport{}, fmt.Errorf("recovery verification for %q failed: %s", key, sample.Outcome)
		}
	}

	report := ReplicaRecoveryReadReport{
		PolicyID: req.PolicyID, TargetBucket: target.TargetBucket,
		Downloads: make([]ReplicaRecoveryDownload, 0, len(req.Keys)),
	}
	// Freshness is checked at admission. The full reads above and the
	// current-version checks below can outlast the original receipt.
	for _, key := range req.Keys {
		head := heads[key]
		current, err := r.Placement.Current(ctx, target.App, target.TargetBucket, key)
		if err != nil || current.Deleted || current.ID != head.TargetVersionID || current.ETag != head.TargetEtag {
			return report, fmt.Errorf("the verified replica is no longer current for %q", key)
		}
		signed, err := signer.SignReplicaRecoveryRead(ctx, target.App, target.TargetBucket, api.ObjectRecoverySignRequest{
			ObjectSignRequest: api.ObjectSignRequest{Method: http.MethodGet, Key: key, VersionID: head.TargetVersionID, ExpiresIn: req.ExpiresIn},
			Recovery: &api.ObjectRecoveryReadProof{PolicyID: req.PolicyID, SourceVersionID: head.SourceVersionID,
				ETag: head.TargetEtag, SHA256: head.Sha256, SizeBytes: head.SizeBytes},
		})
		if err != nil {
			// The capability response and transport errors can contain bearer URLs.
			return report, fmt.Errorf("could not issue an audited recovery read for %q", key)
		}
		if !validRecoveryCapability(signed, head.TargetVersionID, req.ExpiresIn) {
			return report, fmt.Errorf("received an invalid audited recovery read for %q", key)
		}
		report.Downloads = append(report.Downloads, ReplicaRecoveryDownload{
			Key: key, VersionID: head.TargetVersionID, SizeBytes: head.SizeBytes, SHA256: head.Sha256,
			ObjectRecoverySignedRequest: signed,
		})
	}
	return report, nil
}

func validateRecoverySelection(req ReplicaRecoveryReadRequest, prefix string, heads map[string]replicaReadinessHead) error {
	samples := make(map[string]ReplicaReadinessSample, len(req.Receipt.Samples))
	for _, sample := range req.Receipt.Samples {
		if _, present := samples[sample.Key]; present || !validKey(sample.Key) {
			return errors.New("drill receipt contains invalid or repeated keys")
		}
		samples[sample.Key] = sample
	}
	reserved := int64(0)
	for _, key := range req.Keys {
		head, found := heads[key]
		if head.openChecksumFinding {
			return fmt.Errorf("recovery for %q is blocked by an open checksum finding", key)
		}
		sample := samples[key]
		if !found || !strings.HasPrefix(key, prefix) || !hasScrubProof(head.ListReplicationScrubHeadsRow) ||
			sample.Outcome != "verified" || sample.SourceVersionID != head.SourceVersionID ||
			sample.TargetVersionID != head.TargetVersionID || sample.CurrentTargetVersion != head.TargetVersionID ||
			sample.SizeBytes != head.SizeBytes || sample.BytesRead != head.SizeBytes ||
			sample.ExpectedSHA256 != head.Sha256 || sample.ObservedSHA256 != head.Sha256 {
			return fmt.Errorf("a fresh passing drill is required for %q", key)
		}
		reserved += head.SizeBytes + 1
	}
	if reserved > req.MaxReadBytes {
		return fmt.Errorf("selected versions require a read budget of %d bytes", reserved)
	}
	return nil
}

func validateRecoveryReceipt(receipt ReplicaReadinessReceipt, policyID string, now time.Time) error {
	if receipt.ReceiptVersion != 1 || receipt.PolicyID != policyID || receipt.SnapshotAt.IsZero() ||
		receipt.FinishedAt.Before(receipt.SnapshotAt) || receipt.FinishedAt.After(now.Add(time.Minute)) ||
		now.Sub(receipt.FinishedAt) > MaxReplicaRecoveryReceiptAge || len(receipt.Samples) > MaxReplicaReadinessKeys {
		return errors.New("use a matching version 1 drill receipt completed within the last 15 minutes")
	}
	return nil
}

func validRecoveryCapability(signed api.ObjectRecoverySignedRequest, version string, expiresIn int64) bool {
	if _, err := capabilityHeaders(signed.ObjectSignedRequest, http.MethodGet); err != nil ||
		!immutableID(signed.AuditID) || signed.ExpiresAt.After(time.Now().Add(time.Duration(expiresIn)*time.Second+time.Second)) {
		return false
	}
	u, err := url.Parse(signed.URL)
	if err != nil {
		return false
	}
	query, err := url.ParseQuery(u.RawQuery)
	versions := query["versionId"]
	return err == nil && len(versions) == 1 && versions[0] == version
}
