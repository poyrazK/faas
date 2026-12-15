package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Sandbox browser extraction hand-off (ADR-20261210083758 §3): agentd
// inserts a running extract action's page, outboundd's worker claims it and
// writes the answer, and agentd ends the action and deletes the row.

// SandboxExtraction is an extraction outboundd's worker claimed.
type SandboxExtraction struct {
	ActionID      string
	SessionID     string
	AccountID     string
	IntegrationID string
	Model         string
	Schema        json.RawMessage
	Instruction   string
	Page          api.SandboxBrowserExtractPage
	CreatedAt     time.Time
}

// SandboxExtractionOutcome is what the worker writes: the data, or a code
// and detail, with the model usage either way.
type SandboxExtractionOutcome struct {
	Data        json.RawMessage
	ErrorCode   string
	ErrorDetail string
	AIRequestID string
	Usage       api.SandboxBrowserExtractUsage
}

// EndedSandboxExtraction is an extraction agentd ends its action from: a
// done one, or one past the timeout (Done false).
type EndedSandboxExtraction struct {
	ActionID      string
	SessionID     string
	Done          bool
	IntegrationID string
	Model         string
	Page          api.SandboxBrowserExtractPage // URL, Title and Truncated; no text
	Outcome       SandboxExtractionOutcome
}

// HandOffSandboxExtraction records a running extract action's page for
// outboundd, under its session's lease, and wakes the worker. It reports
// false when the action is not a running extract or the lease is gone; a
// repeat inserts nothing and reports true.
func (s *Store) HandOffSandboxExtraction(ctx context.Context, actionID, token string, e api.SandboxBrowserExtract,
	page api.SandboxBrowserExtractPage) (bool, error) {
	n, err := s.q.InsertSandboxExtraction(ctx, s.pool, sqlc.InsertSandboxExtractionParams{IntegrationID: e.IntegrationID,
		Model: e.Model, Schema: e.Schema, Instruction: e.Instruction, PageUrl: page.URL, PageTitle: page.Title,
		PageText: page.Text, PageTruncated: page.Truncated, ActionID: actionID, LeaseToken: token})
	if err != nil {
		return false, fmt.Errorf("hand off sandbox extraction: %w", err)
	}
	if n == 1 {
		_ = s.q.NotifySandboxExtractionCreated(ctx, s.pool, actionID)
		return true, nil
	}
	// No row: a repeat, or the action is not ours to hand off.
	running, err := s.q.SandboxExtractionExists(ctx, s.pool, actionID)
	if err != nil {
		return false, fmt.Errorf("hand off sandbox extraction: %w", err)
	}
	return running, nil
}

// ClaimSandboxExtraction claims the oldest pending extraction for
// outboundd's worker; ok is false when none waits.
func (s *Store) ClaimSandboxExtraction(ctx context.Context) (SandboxExtraction, bool, error) {
	row, err := s.q.ClaimSandboxExtraction(ctx, s.pool)
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxExtraction{}, false, nil
	}
	if err != nil {
		return SandboxExtraction{}, false, fmt.Errorf("claim sandbox extraction: %w", err)
	}
	return SandboxExtraction{ActionID: row.ActionID, SessionID: row.SessionID, AccountID: row.AccountID,
		IntegrationID: row.IntegrationID, Model: row.Model, Schema: row.Schema, Instruction: row.Instruction,
		Page:      api.SandboxBrowserExtractPage{URL: row.PageUrl, Title: row.PageTitle, Text: row.PageText, Truncated: row.PageTruncated},
		CreatedAt: row.CreatedAt.Time}, true, nil
}

// CompleteSandboxExtraction writes a claimed extraction's outcome and wakes
// the agentd holding its session. An extraction agentd already ended (it
// timed out, or its session ended) is gone, and writing it does nothing.
func (s *Store) CompleteSandboxExtraction(ctx context.Context, actionID string, o SandboxExtractionOutcome) error {
	text := func(v string) pgtype.Text { return pgtype.Text{String: v, Valid: v != ""} }
	params := sqlc.CompleteSandboxExtractionParams{ErrorCode: text(o.ErrorCode), ErrorDetail: text(o.ErrorDetail),
		AiRequestID: text(o.AIRequestID), InputTokens: o.Usage.InputTokens, OutputTokens: o.Usage.OutputTokens,
		Calls: int32(o.Usage.Calls), ActionID: actionID}
	if o.ErrorCode == "" {
		params.Data = o.Data
	}
	sessionID, err := s.q.CompleteSandboxExtraction(ctx, s.pool, params)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("complete sandbox extraction: %w", err)
	}
	_ = s.q.NotifySandboxExtractionDone(ctx, s.pool, sessionID)
	return nil
}

// SandboxExtractionsToEnd lists the extractions of sessionIDs whose actions
// agentd ends: done ones, and ones older than timeout.
func (s *Store) SandboxExtractionsToEnd(ctx context.Context, sessionIDs []string, timeout time.Duration) ([]EndedSandboxExtraction, error) {
	if len(sessionIDs) == 0 {
		return nil, nil
	}
	rows, err := s.q.SandboxExtractionsToEnd(ctx, s.pool, sqlc.SandboxExtractionsToEndParams{SessionIds: sessionIDs,
		TimeoutSec: int32(timeout / time.Second)})
	if err != nil {
		return nil, fmt.Errorf("list sandbox extractions to end: %w", err)
	}
	out := make([]EndedSandboxExtraction, 0, len(rows))
	for _, r := range rows {
		out = append(out, EndedSandboxExtraction{ActionID: r.ActionID, SessionID: r.SessionID, Done: r.State == "done",
			IntegrationID: r.IntegrationID, Model: r.Model,
			Page: api.SandboxBrowserExtractPage{URL: r.PageUrl, Title: r.PageTitle, Truncated: r.PageTruncated},
			Outcome: SandboxExtractionOutcome{Data: r.Data, ErrorCode: r.ErrorCode, ErrorDetail: r.ErrorDetail, AIRequestID: r.AiRequestID,
				Usage: api.SandboxBrowserExtractUsage{InputTokens: r.InputTokens, OutputTokens: r.OutputTokens, Calls: int(r.Calls)}}})
	}
	return out, nil
}

// DeleteSandboxExtraction deletes an extraction, page text with it, once
// agentd ended its action.
func (s *Store) DeleteSandboxExtraction(ctx context.Context, actionID string) error {
	if err := s.q.DeleteSandboxExtraction(ctx, s.pool, actionID); err != nil {
		return fmt.Errorf("delete sandbox extraction: %w", err)
	}
	return nil
}

// SweepOrphanSandboxExtractions deletes extractions whose action ended
// without agentd deleting them, and any older than an hour. It returns how
// many it deleted.
func (s *Store) SweepOrphanSandboxExtractions(ctx context.Context) (int64, error) {
	n, err := s.q.SweepOrphanSandboxExtractions(ctx, s.pool)
	if err != nil {
		return 0, fmt.Errorf("sweep orphan sandbox extractions: %w", err)
	}
	return n, nil
}

// SandboxExtractIntegration reports whether integrationID is one of the
// account's enabled customer AI integrations, which an extract action names
// (ADR-20261210083758 §1). outboundd checks again as it calls.
func (s *Store) SandboxExtractIntegration(ctx context.Context, accountID, integrationID string) (bool, error) {
	rows, err := s.q.ListAgentModelIntegrations(ctx, s.pool, sqlc.ListAgentModelIntegrationsParams{AccountID: accountID,
		Ids: []string{integrationID}})
	if err != nil {
		return false, fmt.Errorf("read extract integration: %w", err)
	}
	return len(rows) == 1, nil
}
