package agentd

// Structured extraction (ADR-20261210083758 §3). An extract action's guest
// reads the page; agentd hands the page to outboundd through a
// sandbox_extractions row and keeps the action running until outboundd's
// answer is on the row, or the extraction's time is up. The answer ends the
// action; the row, page text with it, goes as it does.

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// sandboxExtractionStore is the sandbox_extractions surface agentd writes;
// *agentstore.Store implements it.
type sandboxExtractionStore interface {
	HandOffSandboxExtraction(ctx context.Context, actionID, token string, e api.SandboxBrowserExtract,
		page api.SandboxBrowserExtractPage) (bool, error)
	SandboxExtractionsToEnd(ctx context.Context, sessionIDs []string, timeout time.Duration) ([]agentstore.EndedSandboxExtraction, error)
	DeleteSandboxExtraction(ctx context.Context, actionID string) error
	SweepOrphanSandboxExtractions(ctx context.Context) (int64, error)
}

// extractTimeout is how long outboundd has for an extraction's answer.
func extractTimeout() time.Duration {
	return time.Duration(api.SandboxBrowserExtractTimeoutSec) * time.Second
}

// extractionStore is the replica's extraction store, or nil.
func (s *Sandboxes) extractionStore() sandboxExtractionStore {
	st, _ := s.store.(sandboxExtractionStore)
	return st
}

// handOffExtraction hands a read page to outboundd. It reports whether the
// action now waits on the extraction; when it does not, the action ends
// with the failure it returns.
func (s *Sandboxes) handOffExtraction(ctx context.Context, as *actionSession, id string, e *api.SandboxBrowserExtract,
	output []byte) (bool, []byte) {
	store := s.extractionStore()
	if store == nil || e == nil {
		return false, extractFailure(api.CodeSandboxExtractUnavailable, "this replica cannot run extractions")
	}
	var page api.SandboxBrowserExtractPage
	if err := json.Unmarshal(output, &page); err != nil || page.URL == "" {
		return false, extractFailure(api.CodeSandboxExtractFailed, "the session's VM did not read the page")
	}
	ok, err := store.HandOffSandboxExtraction(context.WithoutCancel(ctx), id, as.ss.claim.LeaseToken, *e, page)
	if err != nil {
		s.log.Warn("agentd: hand off sandbox extraction", "sandbox_id", as.ss.claim.ID, "action_id", id, "err", err)
		return false, extractFailure(api.CodeSandboxExtractFailed, "the page could not be handed to the model")
	}
	if !ok {
		return false, extractFailure(api.CodeSandboxExtractFailed, "the action is no longer this session's")
	}
	s.actions.mu.Lock()
	running := as.running == id
	if running {
		as.extracting = true
		as.deadline = s.now().Add(extractTimeout() + sandboxActionSlack)
	}
	s.actions.mu.Unlock()
	if !running {
		// The action ended meanwhile (it ran out of time): nobody reads an
		// answer, so the model is not asked.
		s.dropExtraction(ctx, id)
		return false, extractFailure(api.CodeSandboxExtractTimeout, "the action ended before the page reached the model")
	}
	return true, nil
}

// dropExtraction deletes an action's extraction row, if it has one, so
// outboundd never asks the model for an answer nobody reads.
func (s *Sandboxes) dropExtraction(ctx context.Context, actionID string) {
	store := s.extractionStore()
	if store == nil {
		return
	}
	if err := store.DeleteSandboxExtraction(context.WithoutCancel(ctx), actionID); err != nil {
		s.log.Warn("agentd: delete sandbox extraction", "action_id", actionID, "err", err)
	}
}

// endExtractions ends the actions of sessions whose extraction has its
// answer, or ran out of time.
func (s *Sandboxes) endExtractions(ctx context.Context, sessions []*actionSession) {
	store := s.extractionStore()
	if store == nil || len(sessions) == 0 {
		return
	}
	byID := make(map[string]*actionSession, len(sessions))
	ids := make([]string, 0, len(sessions))
	for _, as := range sessions {
		byID[as.ss.claim.ID] = as
		ids = append(ids, as.ss.claim.ID)
	}
	ended, err := store.SandboxExtractionsToEnd(ctx, ids, extractTimeout())
	if err != nil {
		s.log.Warn("agentd: list ended sandbox extractions", "err", err)
		return
	}
	for _, e := range ended {
		as := byID[e.SessionID]
		if as == nil {
			continue
		}
		code, output := extractEnd(e)
		s.endAction(ctx, as, e.ActionID, &code, output, agentstore.SandboxActionKept{})
		s.dropExtraction(ctx, e.ActionID)
	}
}

// extractEnd is an ended extraction's exit code and output: its data, or
// why it has none.
func extractEnd(e agentstore.EndedSandboxExtraction) (int, []byte) {
	o := e.Outcome
	switch {
	case !e.Done:
		return 1, extractFailure(api.CodeSandboxExtractTimeout, "the model did not answer within the extraction's time")
	case o.ErrorCode != "":
		usage := o.Usage
		b, _ := json.Marshal(api.SandboxBrowserExtractFailed{Code: o.ErrorCode, Detail: o.ErrorDetail, Usage: &usage})
		return 1, b
	}
	b, err := json.Marshal(api.SandboxBrowserExtracted{Data: o.Data, URL: e.Page.URL, Title: e.Page.Title,
		PageTruncated: e.Page.Truncated, IntegrationID: e.IntegrationID, Model: e.Model, AIRequestID: o.AIRequestID, Usage: o.Usage})
	if err != nil {
		return 1, extractFailure(api.CodeSandboxExtractInvalidOutput, "the model's answer is not JSON")
	}
	return 0, b
}

// extractGuestFailure is the output of an extract action whose guest
// failed: its own coded failure, or the guest's words under
// sandbox_extract_failed.
func extractGuestFailure(output []byte) []byte {
	var f api.SandboxBrowserExtractFailed
	if json.Unmarshal(output, &f) == nil && strings.HasPrefix(f.Code, "sandbox_extract_") && f.Detail != "" {
		return output
	}
	detail := strings.TrimSpace(string(output))
	if strings.Contains(detail, "kind must be one of") {
		detail = "the session's VM image predates extraction; start a new session"
	}
	if detail == "" {
		detail = "the page could not be read"
	}
	return extractFailure(api.CodeSandboxExtractFailed, detail)
}

func extractFailure(code, detail string) []byte {
	b, _ := json.Marshal(api.SandboxBrowserExtractFailed{Code: code, Detail: detail})
	return b
}

// sweepExtractions deletes extractions agentd never ended, as a replica
// that held them stopped.
func (s *Sandboxes) sweepExtractions(ctx context.Context) error {
	store := s.extractionStore()
	if store == nil {
		return nil
	}
	n, err := store.SweepOrphanSandboxExtractions(ctx)
	if n > 0 {
		s.log.Info("agentd: swept orphan sandbox extractions", "deleted", n)
	}
	return err
}
