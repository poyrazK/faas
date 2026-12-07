package objectnode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// A preflight report selects work. Findings still come from ScrubStep's
// observations of bytes and catalog identities on the locked follower.
func (s *Store) preflightScrubTargets(ctx context.Context, path string) ([]ScrubTarget, error) {
	body, err := readScrubRepairRecord(path)
	if err != nil {
		return nil, fmt.Errorf("object replica scrub: read preflight report: %w", err)
	}
	var report ReplicaPreflightReport
	if json.Unmarshal(body, &report) != nil || report.Version != 1 || report.Local == nil ||
		report.Local.Role != "follower" || report.Local.Version < 2 || !validReplicationStatus(*report.Local) ||
		report.Local.ReceivedSequence != report.Local.AppliedSequence || report.PendingSequence != nil {
		return nil, fmt.Errorf("object replica scrub: expected a preflight report for a settled follower: %w", ErrInvalid)
	}
	if verificationPosition(*report.Local) != verificationPosition(s.replication.ReplicationStatus) {
		return nil, fmt.Errorf("object replica scrub: preflight report does not match this follower's current journal position: %w", ErrPrecondition)
	}
	check := report.Verification
	if check == nil || report.Reason != "data_verification_"+check.State {
		return nil, fmt.Errorf("object replica scrub: expected a failed or canceled data verification in the preflight report: %w", ErrInvalid)
	}
	return s.verificationScrubTargets(ctx, check)
}

func (s *Store) repairReportScrubTargets(ctx context.Context, path string) ([]ScrubTarget, error) {
	body, err := readScrubRepairRecord(path)
	if err != nil {
		return nil, fmt.Errorf("object replica scrub: read repair report: %w", err)
	}
	var report ScrubRepairPlanApplicationReport
	if json.Unmarshal(body, &report) != nil || report.Version != 1 || !report.Destination.valid() ||
		!validScrubFindingID(report.VerificationPositionSHA256) || report.Verification == nil {
		return nil, fmt.Errorf("object replica scrub: expected a repair report with a follower verification position: %w", ErrInvalid)
	}
	if report.Destination != replicaScrubPosition(s.replication) ||
		report.VerificationPositionSHA256 != scrubSeal(verificationPosition(s.replication.ReplicationStatus)) {
		return nil, fmt.Errorf("object replica scrub: repair report does not match this follower's current journal position and floor: %w", ErrPrecondition)
	}
	return s.verificationScrubTargets(ctx, report.Verification)
}

func (s *Store) verificationScrubTargets(ctx context.Context, check *ReplicaDataVerification) ([]ScrubTarget, error) {
	issues := verificationScrubIssues(check)
	if len(issues) == 0 || len(issues) > maxReplicaVerificationIssues {
		return nil, fmt.Errorf("object replica scrub: verification report must list between 1 and %d payload failures: %w", maxReplicaVerificationIssues, ErrInvalid)
	}
	targets := make([]ScrubTarget, 0, len(issues))
	seen := make(map[string]bool, len(issues))
	for _, issue := range issues {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if seen[issue.Path] {
			return nil, fmt.Errorf("object replica scrub: duplicate verification payload path %q: %w", issue.Path, ErrInvalid)
		}
		seen[issue.Path] = true
		target, err := s.verificationIssueTarget(issue)
		if err != nil {
			return nil, err
		}
		targets = append(targets, target)
	}
	return targets, nil
}

func (s *Store) verificationIssueTarget(issue ReplicaVerificationIssue) (ScrubTarget, error) {
	path := issue.Path
	switch issue.Reason {
	case replicaVerificationChecksumMismatch, replicaVerificationMissingBlob, replicaVerificationSizeMismatch:
	default:
		return ScrubTarget{}, fmt.Errorf("object replica scrub: invalid verification issue reason for %q: %w", path, ErrInvalid)
	}
	if !strings.HasSuffix(path, ".data") || !validBackupPath(path, false) {
		return ScrubTarget{}, fmt.Errorf("object replica scrub: invalid verification payload path %q: %w", path, ErrInvalid)
	}
	target, err := s.verificationScrubTarget(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrNoObject) || errors.Is(err, ErrNoUpload) || errors.Is(err, ErrInvalidPart) {
			err = fmt.Errorf("%w: %w", ErrPrecondition, err)
		}
		return ScrubTarget{}, fmt.Errorf("object replica scrub: resolve verification path %q: %w", path, err)
	}
	return target, nil
}

func verificationScrubIssues(check *ReplicaDataVerification) []ReplicaVerificationIssue {
	if check == nil || check.Phase != "payloads" || check.State != "failed" && check.State != "canceled" {
		return nil
	}
	if len(check.Issues) != 0 {
		return check.Issues
	}
	// The fail-fast report identifies a single checksum mismatch in Error.
	expected := &os.PathError{Op: "verify data", Path: check.FailedPath, Err: ErrDigest}
	if check.State == "failed" && check.FailedPath != "" && check.Error == expected.Error() {
		return []ReplicaVerificationIssue{{Path: check.FailedPath, Reason: replicaVerificationChecksumMismatch}}
	}
	return nil
}

func (s *Store) verificationScrubTarget(path string) (ScrubTarget, error) {
	// The caller has validated the canonical payload path and .data suffix.
	parts := strings.Split(path, "/")
	var target ScrubTarget
	var err error
	switch parts[0] {
	case "buckets":
		target, err = s.verificationScrubObject(parts[1], parts[3])
	case "multipart":
		number, _ := strconv.ParseInt(parts[3], 10, 32) // Checked by validBackupPath.
		target, err = s.verificationScrubPart(parts[1], int32(number))
	case "replication":
		digest := strings.TrimSuffix(parts[2], ".data")
		index, indexErr := s.scrubJournalIndex()
		if indexErr != nil {
			return target, indexErr
		}
		ref := index.refs[digest]
		target = ScrubTarget{Kind: scrubJournalBlob, StreamID: s.replication.StreamID, BlobID: digest, SHA256: digest, Size: ref.size}
	default:
		return target, ErrInvalid
	}
	if err != nil {
		return target, err
	}
	if !validScrubTarget(target) {
		return target, ErrCorrupt
	}
	if parts[len(parts)-1] != target.BlobID+".data" {
		return target, ErrPrecondition
	}
	current, err := s.checkScrubTargetCurrent(target, false, time.Time{})
	if err == nil && !current {
		err = ErrPrecondition
	}
	return target, err
}

func (s *Store) verificationScrubObject(bucketHash, keyHash string) (ScrubTarget, error) {
	var target ScrubTarget
	root := filepath.Join(s.root, "buckets")
	bucketDir := filepath.Join(root, bucketHash)
	objects := filepath.Join(bucketDir, "objects")
	objectDir := filepath.Join(objects, keyHash)
	if err := checkScrubRepairDirectories(root, bucketDir, objects, objectDir); err != nil {
		return target, err
	}
	bucketFile, objectFile := filepath.Join(bucketDir, "bucket.json"), filepath.Join(objectDir, "current.json")
	for _, file := range []string{bucketFile, objectFile} {
		if err := requireScrubRepairRecord(file); err != nil {
			return target, err
		}
	}
	var bucket bucketRecord
	if err := readJSON(bucketFile, &bucket); err != nil {
		return target, err
	}
	object, err := readObject(objectDir)
	if err != nil {
		return target, err
	}
	if nameHash(bucket.Name) != bucketHash || nameHash(object.Key) != keyHash {
		return target, ErrCorrupt
	}
	return ScrubTarget{Kind: "object", Bucket: bucket.Name, Generation: bucket.Generation, Key: object.Key,
		BlobID: object.ID, Size: object.Size, SHA256: object.SHA256}, nil
}

func (s *Store) verificationScrubPart(uploadID string, number int32) (ScrubTarget, error) {
	var target ScrubTarget
	present, err := scrubMultipartRecordPresent(s.multipartPath(uploadID), "session.json")
	if err != nil {
		return target, err
	}
	if !present {
		return target, ErrPrecondition
	}
	upload, err := s.readMultipart(uploadID)
	if err != nil {
		return target, err
	}
	if upload.Status != multipartActive {
		return target, ErrPrecondition
	}
	present, err = scrubMultipartRecordPresent(s.partPath(uploadID, number), "current.json")
	if err != nil {
		return target, err
	}
	if !present {
		return target, ErrPrecondition
	}
	part, err := s.readPart(uploadID, number)
	if err != nil {
		return target, err
	}
	if part.Object.Key != upload.Key {
		return target, ErrCorrupt
	}
	return ScrubTarget{Kind: "part", Bucket: upload.Bucket, Generation: upload.Generation, Key: upload.Key,
		UploadID: uploadID, PartNumber: number, BlobID: part.Object.ID, Size: part.Object.Size, SHA256: part.Object.SHA256}, nil
}
