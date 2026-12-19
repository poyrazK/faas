package s3replication

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

const qualificationVersion = 2

type QualificationBackend struct {
	ID          string `json:"backend_id"`
	Fingerprint string `json:"backend_fingerprint"`
}

type QualificationSample struct {
	Operation                 string `json:"operation"`
	AdmissionToVerifiedMillis int64  `json:"admission_to_verified_ms"`
}

type QualificationRepairEvidence struct {
	SourceSizeBytes      int64  `json:"source_size_bytes"`
	AuditID              string `json:"audit_id"`
	RepairID             string `json:"repair_id"`
	CompletionUploadID   string `json:"completion_upload_id"`
	MissingVersionID     string `json:"missing_version_id"`
	ReplacementVersionID string `json:"replacement_version_id"`
	DestinationVersions  int    `json:"destination_versions"`
	RecoveredCompletion  bool   `json:"recovered_completion"`
	ConflictAuditID      string `json:"conflict_audit_id"`
	ConflictRepairID     string `json:"conflict_repair_id"`
	CompetingVersionID   string `json:"competing_version_id"`
	PreservedConflict    bool   `json:"preserved_conflict"`
}

type QualificationEvidence struct {
	SchemaVersion        int                         `json:"schema_version"`
	CandidateCommit      string                      `json:"candidate_commit"`
	PolicyID             string                      `json:"policy_id"`
	Source               QualificationBackend        `json:"source"`
	Target               QualificationBackend        `json:"target"`
	StartedAt            time.Time                   `json:"started_at"`
	CompletedAt          time.Time                   `json:"completed_at"`
	BackfillPages        int64                       `json:"backfill_pages"`
	MultipartPartsReused int                         `json:"multipart_parts_reused"`
	DestinationMarkers   int                         `json:"destination_markers"`
	StaleDeleteRejected  bool                        `json:"stale_delete_rejected"`
	Repair               QualificationRepairEvidence `json:"repair"`
	Samples              []QualificationSample       `json:"samples"`
}

var qualificationOperations = [...]string{"backfill_overwrite", "multipart_resume", "delete_marker", "recreate", "multipart_repair"}

func validQualificationHex(value string, lenBytes int) bool {
	_, err := hex.DecodeString(value)
	return len(value) == 2*lenBytes && err == nil && value == strings.ToLower(value)
}

func validQualificationBackend(backend QualificationBackend) bool {
	return backend.ID != "" && len(backend.ID) <= 128 && validQualificationHex(backend.Fingerprint, 32)
}

func (e QualificationEvidence) validate(commit string, source, target QualificationBackend) error {
	if e.SchemaVersion != qualificationVersion {
		return fmt.Errorf("qualification evidence requires schema version %d with repair results", qualificationVersion)
	}
	if !immutableID(e.PolicyID) ||
		!validQualificationHex(commit, 20) || e.CandidateCommit != commit ||
		!validQualificationBackend(source) || !validQualificationBackend(target) ||
		source.ID == target.ID || source.Fingerprint == target.Fingerprint || e.Source != source || e.Target != target {
		return errors.New("qualification evidence does not match the candidate and directed backend pair")
	}
	if e.StartedAt.IsZero() || !e.CompletedAt.After(e.StartedAt) ||
		e.BackfillPages < 2 || e.MultipartPartsReused < 1 || e.DestinationMarkers != 1 ||
		!e.StaleDeleteRejected || len(e.Samples) != len(qualificationOperations) {
		return errors.New("qualification evidence is missing required results")
	}
	if !e.Repair.valid() {
		return errors.New("qualification evidence is missing verified repair or conflict results")
	}
	for i, sample := range e.Samples {
		if sample.Operation != qualificationOperations[i] || sample.AdmissionToVerifiedMillis < 0 {
			return errors.New("qualification evidence contains an invalid latency sample")
		}
	}
	return nil
}

func (r QualificationRepairEvidence) valid() bool {
	for _, id := range []string{
		r.AuditID, r.RepairID, r.CompletionUploadID, r.MissingVersionID, r.ReplacementVersionID,
		r.ConflictAuditID, r.ConflictRepairID, r.CompetingVersionID,
	} {
		if !immutableID(id) {
			return false
		}
	}
	return r.SourceSizeBytes == qualificationMultipartSize && r.DestinationVersions == 1 &&
		r.RecoveredCompletion && r.PreservedConflict && r.MissingVersionID != r.ReplacementVersionID &&
		r.ReplacementVersionID != r.CompetingVersionID && r.MissingVersionID != r.CompetingVersionID &&
		r.AuditID != r.ConflictAuditID && r.RepairID != r.ConflictRepairID
}

// CheckQualificationEvidence validates the required outcomes for one candidate
// and directed placement pair. The evidence file is an operator artifact.
func CheckQualificationEvidence(r io.Reader, commit string, source, target QualificationBackend) error {
	const maxEvidenceBytes = 64 << 10
	data, err := io.ReadAll(io.LimitReader(r, maxEvidenceBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxEvidenceBytes {
		return errors.New("qualification evidence exceeds 64 KiB")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var evidence QualificationEvidence
	if err := decoder.Decode(&evidence); err != nil {
		return fmt.Errorf("decode qualification evidence: %w", err)
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return errors.New("qualification evidence must contain one JSON object")
	}
	return evidence.validate(commit, source, target)
}
