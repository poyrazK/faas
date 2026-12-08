package apidserver

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/issues"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) ingestIssueOTLP(w http.ResponseWriter, r *http.Request) {
	st, ok := s.store.(state.IssueStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("issues persistence is unavailable"))
		return
	}
	credential, acct, ok := s.authenticateIssueIngest(w, r, st)
	if !ok {
		return
	}
	batchStore, ok := st.(state.IssueBatchStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("atomic issue batch persistence is unavailable"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, api.IssueOTLPExportMaxBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("OTLP export exceeds the %d MiB body limit; lower the exporter's batch size", api.IssueOTLPExportMaxBytes>>20)))
		return
	}
	signal := r.PathValue("signal")
	binary := issues.IsOTLPBinary(r.Header.Get("Content-Type"))
	groups, err := issues.ExtractOTLPGroupsEncoded(raw, signal, binary)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	var rejected issues.OTLPRejections
	prepared := s.prepareIssueOTLPGroups(groups, credential, acct, &rejected)
	if err = s.deliverIssueOTLP(r, batchStore, prepared, &rejected); err != nil {
		s.observeIssueEvent(api.IssueEventResponse{}, err)
		writeIssueError(w, err)
		return
	}
	body, contentType, err := issues.OTLPExportResponse(signal, binary, &rejected)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not encode the OTLP response"))
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// prepareIssueOTLPGroups normalizes each log record or span, recording why
// any of them cannot be accepted.
func (s *server) prepareIssueOTLPGroups(groups []issues.OTLPGroup, credential state.IssueCredential, acct state.Account, rejected *issues.OTLPRejections) [][]state.RecordIssueParams {
	now := time.Now().UTC()
	var prepared [][]state.RecordIssueParams
	for _, group := range groups {
		if group.Err != nil {
			rejected.Add(group.Err)
			s.ops.ObserveIssueEvent("invalid")
			continue
		}
		items, err := prepareIssueOTLP(group.Events, credential, acct, now)
		if err != nil {
			rejected.Add(err)
			s.ops.ObserveIssueEvent("invalid")
			continue
		}
		prepared = append(prepared, items)
	}
	return prepared
}

// deliverIssueOTLP commits the export in atomic chunks the store accepts.
// A transient error stops delivery and is returned so the exporter retries
// the export; committed chunks then come back as duplicates.
func (s *server) deliverIssueOTLP(r *http.Request, store state.IssueBatchStore, prepared [][]state.RecordIssueParams, rejected *issues.OTLPRejections) error {
	for _, chunk := range issues.ChunkOTLPGroups(prepared, api.IssueMaxBatchEvents) {
		results, _, err := issues.DeliverOTLPGroups(r.Context(), chunk, store.RecordIssueBatch, permanentIssueOTLPError, splittableIssueOTLPError, func(err error) {
			rejected.Add(issueOTLPRejectReason(err))
			if errors.Is(err, state.ErrInvalidArgument) || errors.Is(err, state.ErrNotFound) {
				s.ops.ObserveIssueEvent("invalid")
			} else {
				s.observeIssueEvent(api.IssueEventResponse{}, err)
			}
		})
		for _, out := range results {
			s.observeIssueEvent(out, nil)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// issueOTLPRejectReason names a store rejection without exposing event data.
func issueOTLPRejectReason(err error) error {
	var limit *state.IssueLimitError
	switch {
	case errors.As(err, &limit):
		return fmt.Errorf("%s limit %d reached", limit.Resource, limit.Limit)
	case errors.Is(err, state.ErrIssueEventConflict):
		return errors.New("event ID reused with different content")
	case errors.Is(err, state.ErrNotFound):
		return errors.New("referenced request, invocation or deployment not found for this app")
	default:
		return errors.New("invalid exception evidence")
	}
}

func splittableIssueOTLPError(err error) bool {
	var limit *state.IssueLimitError
	return errors.Is(err, state.ErrIssueSourceMapsUnavailable) || errors.As(err, &limit) && (limit.Rate || limit.Resource == "events")
}

func permanentIssueOTLPError(err error) bool {
	var limit *state.IssueLimitError
	if errors.As(err, &limit) {
		return !limit.Rate && limit.Resource != "events"
	}
	return errors.Is(err, state.ErrIssueEventConflict) || errors.Is(err, state.ErrInvalidArgument) || errors.Is(err, state.ErrNotFound)
}

func prepareIssueOTLP(batch []api.IssueEvent, credential state.IssueCredential, acct state.Account, now time.Time) ([]state.RecordIssueParams, error) {
	// Validate the whole batch before the store commits it atomically.
	inputs := make([]state.RecordIssueParams, 0, len(batch))
	for _, event := range batch {
		normalized, fp, title, err := issues.Normalize(event, now, acct.Plan.IssueLimits())
		if err != nil {
			return nil, err
		}
		inputs = append(inputs, state.RecordIssueParams{Credential: credential, Event: normalized, Fingerprint: fp, Title: title, PayloadHash: issues.PayloadDigest(event), GroupingVersion: issues.GroupingVersionFor(normalized), Limits: acct.Plan.IssueLimits(), Now: now, EnforceResourcePolicy: true})
	}
	return inputs, nil
}
