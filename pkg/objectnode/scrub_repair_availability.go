package objectnode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const ReplicationRepairAvailability = "repair-availability"

// ScrubRepairSourceStatus describes the source metadata and file availability.
type ScrubRepairSourceStatus string

const (
	scrubRepairSourceAvailable    ScrubRepairSourceStatus = "available"
	scrubRepairSourceSuperseded   ScrubRepairSourceStatus = "superseded"
	scrubRepairSourceUploadClosed ScrubRepairSourceStatus = "upload_closed"
	scrubRepairSourceMissing      ScrubRepairSourceStatus = "missing_payload"
	scrubRepairSourceWrongSize    ScrubRepairSourceStatus = "wrong_size"
	scrubRepairSourceNoReference  ScrubRepairSourceStatus = "no_retained_reference"
)

func (status ScrubRepairSourceStatus) validFor(target ScrubTarget) bool {
	switch status {
	case scrubRepairSourceAvailable, scrubRepairSourceMissing, scrubRepairSourceWrongSize:
		return true
	case scrubRepairSourceSuperseded:
		return target.Kind != scrubJournalBlob
	case scrubRepairSourceUploadClosed:
		return target.Kind == "part"
	case scrubRepairSourceNoReference:
		return target.Kind == scrubJournalBlob
	default:
		return false
	}
}

type ReplicationRepairAvailabilityRequest struct {
	Primary ScrubRepairPrimarySource `json:"primary"`
	Entries []ScrubRepairBatchEntry  `json:"entries"`
}

type ReplicationRepairAvailabilityResult struct {
	FindingID string                  `json:"finding_id"`
	Status    ScrubRepairSourceStatus `json:"status"`
}

func (r ReplicationRepairAvailabilityRequest) valid() bool {
	if !r.Primary.valid() || len(r.Entries) == 0 || len(r.Entries) > maxScrubRepairBatchObjects {
		return false
	}
	if _, err := validateScrubRepairBatchEntries(r.Entries, maxScrubRepairBatchBytes); err != nil {
		return false
	}
	for _, entry := range r.Entries {
		ref := entry.JournalReference
		if entry.Target.Kind == scrubJournalBlob {
			if entry.Target.StreamID != r.Primary.StreamID || ref == nil || ref.Sequence < 1 ||
				ref.Sequence > r.Primary.AppliedSequence || !validScrubFindingID(ref.Hash) ||
				ref.Sequence == r.Primary.AppliedSequence && ref.Hash != r.Primary.AppliedHash {
				return false
			}
		} else if ref != nil {
			return false
		}
	}
	return true
}

// ReplicationRepairAvailability verifies the exact source identities under the
// catalog lock and stats the payload files without opening them for transfer.
func (s *Store) ReplicationRepairAvailability(ctx context.Context, request ReplicationRepairAvailabilityRequest) ([]ReplicationRepairAvailabilityResult, error) {
	if !request.valid() {
		return nil, ErrInvalid
	}
	s.life.RLock()
	defer s.life.RUnlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.checkReplicationRepairPrimary(request.Primary); err != nil {
		return nil, err
	}
	if s.pending != nil {
		return nil, ErrCorrupt
	}
	results := make([]ReplicationRepairAvailabilityResult, 0, len(request.Entries))
	at := time.Now()
	for _, entry := range request.Entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		status, err := s.repairSourceAvailability(entry, at)
		if err != nil {
			return nil, fmt.Errorf("check repair finding %s: %w", entry.FindingID, err)
		}
		results = append(results, ReplicationRepairAvailabilityResult{FindingID: entry.FindingID, Status: status})
	}
	return results, nil
}

func (s *Store) repairSourceAvailability(entry ScrubRepairBatchEntry, at time.Time) (ScrubRepairSourceStatus, error) {
	target := entry.Target
	if target.Kind == scrubJournalBlob {
		ref := entry.JournalReference
		if ref.Sequence <= s.replication.BaseSequence {
			return scrubRepairSourceNoReference, nil
		}
		if err := checkScrubRepairDirectories(s.replicationPath(""), s.replicationPath("log"), s.replicationPath("blobs")); err != nil {
			return "", err
		}
		record, err := s.readJournal(ref.Sequence)
		if err != nil {
			return "", err
		}
		if record.Hash != ref.Hash || record.Blob == nil || record.Blob.SHA256 != target.SHA256 || record.Blob.Size != target.Size {
			return "", ErrReplicationFork
		}
		return repairSourcePayloadStatus(s.replicationPath("blobs/"+target.SHA256+".data"), target.Size)
	}
	return s.repairCatalogAvailability(target, at)
}

func (s *Store) repairCatalogAvailability(target ScrubTarget, at time.Time) (ScrubRepairSourceStatus, error) {
	path, err := s.scrubRepairCatalogPath(target)
	if errors.Is(err, os.ErrNotExist) {
		return scrubRepairSourceSuperseded, nil
	}
	if err != nil {
		return "", err
	}
	status, err := s.scrubTargetCatalogStatus(target, false, at)
	if err != nil || status != scrubRepairSourceAvailable {
		return status, err
	}
	return repairSourcePayloadStatus(path, target.Size)
}

func repairSourcePayloadStatus(path string, size int64) (ScrubRepairSourceStatus, error) {
	file, err := openBackupFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return scrubRepairSourceMissing, nil
	}
	if err != nil {
		return "", err
	}
	info, err := file.Stat()
	if err := errors.Join(err, file.Close()); err != nil {
		return "", err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 1 {
		return "", ErrCorrupt
	}
	if info.Size() != size {
		return scrubRepairSourceWrongSize, nil
	}
	return scrubRepairSourceAvailable, nil
}

func (c *HTTPReplicationSource) repairAvailability(ctx context.Context, request ReplicationRepairAvailabilityRequest) ([]ReplicationRepairAvailabilityResult, error) {
	if len(request.Entries) == 0 {
		return nil, nil
	}
	if !request.valid() {
		return nil, ErrInvalid
	}
	body, err := json.Marshal(request)
	if err != nil || len(body) > api.ObjectNodeReplicationRecordMaxBytes {
		return nil, ErrInvalid
	}
	var results []ReplicationRepairAvailabilityResult
	if err := c.jsonBody(ctx, http.MethodPost, url.Values{ReplicationQuery: {ReplicationRepairAvailability}}, body, &results); err != nil {
		return nil, err
	}
	if len(results) != len(request.Entries) {
		return nil, ErrCorrupt
	}
	for i, result := range results {
		entry := request.Entries[i]
		if result.FindingID != entry.FindingID || !result.Status.validFor(entry.Target) {
			return nil, ErrCorrupt
		}
	}
	return results, nil
}
