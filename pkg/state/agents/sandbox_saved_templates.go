package agents

// Saved sandbox templates (ADR-20261129160000). A template saved from a
// running ephemeral session has no build app: it keeps the source's machine
// shape and a live capture of it (purpose 'template'), which every session
// started from it restores, as a fork restores its source's. apid records
// the template, saving, and asks the source's agentd replica for the
// capture; the template is ready once the shared store holds it. A capture
// no template holds any more is consumed and swept like any other.

import (
	"context"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Saved template states.
const (
	SandboxTemplateSaving = "saving"
	SandboxTemplateReady  = "ready"
	SandboxTemplateFailed = "failed"
)

var (
	// ErrSandboxNotSavable: the source is not a running ephemeral session
	// without a volume, is a task, or is closing.
	ErrSandboxNotSavable = errors.New("sandbox session cannot be saved as a template")
	// ErrTemplateNotReady: a session names a saved template that is still
	// saving or failed.
	ErrTemplateNotReady = errors.New("agents: sandbox template is not ready")
)

// SandboxTemplateSave asks for a template saved from a running session.
type SandboxTemplateSave struct {
	AccountID string
	SessionID string
	Name      string
	// Max is the plan's SandboxSavedTemplatesMax, checked under the
	// account's agent lock.
	Max int
}

// SaveSandboxTemplate records a saving template of s.SessionID and asks
// the session's agentd replica for its capture.
func (s *Store) SaveSandboxTemplate(ctx context.Context, a SandboxTemplateSave) (SandboxTemplate, error) {
	if !isUUID(a.SessionID) {
		return SandboxTemplate{}, ErrNotFound
	}
	err := s.locked(ctx, a.AccountID, func(tx pgx.Tx) error { return s.insertSavedTemplate(ctx, tx, a) })
	if err != nil {
		return SandboxTemplate{}, err
	}
	return s.SandboxTemplate(ctx, a.AccountID, a.Name)
}

func (s *Store) insertSavedTemplate(ctx context.Context, tx pgx.Tx, a SandboxTemplateSave) error {
	src, err := s.q.GetSandboxTemplateSaveSource(ctx, tx, sqlc.GetSandboxTemplateSaveSourceParams{SessionID: a.SessionID,
		AccountID: a.AccountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("read template source: %w", err)
	}
	if !savable(src) {
		return ErrSandboxNotSavable
	}
	n, err := s.q.CountSavedSandboxTemplates(ctx, tx, a.AccountID)
	if err != nil {
		return fmt.Errorf("count saved templates: %w", err)
	}
	if int(n) >= a.Max {
		return &LimitError{Limit: "SandboxSavedTemplatesMax", Max: a.Max, Observed: int(n)}
	}
	if _, err := s.q.InsertSavedSandboxTemplate(ctx, tx, sqlc.InsertSavedSandboxTemplateParams{Name: a.Name,
		SourceID: a.SessionID, AccountID: a.AccountID}); errors.Is(err, pgx.ErrNoRows) {
		return ErrTemplateExists
	} else if err != nil {
		return fmt.Errorf("insert saved template: %w", err)
	}
	if _, err := s.q.RequestSandboxTemplateSave(ctx, tx, sqlc.RequestSandboxTemplateSaveParams{SessionID: a.SessionID,
		AccountID: a.AccountID}); err != nil {
		return fmt.Errorf("request template capture: %w", err)
	}
	// Sent at commit: the source's replica asks for the capture at once.
	if err := s.q.NotifySandboxSessionRequest(ctx, tx, a.SessionID); err != nil {
		return fmt.Errorf("notify template request: %w", err)
	}
	return nil
}

// savable: a running ephemeral session without a volume, not a task and
// not closing. A persistent session's capture holds its volume's
// filesystem, which a template does not keep.
func savable(src sqlc.GetSandboxTemplateSaveSourceRow) bool {
	return !src.IsTask && !src.CloseRequested && src.Kind == SandboxEphemeral && src.VolumeGb == 0 &&
		(src.State == SandboxReady || src.State == SandboxFrozen)
}

// savedTemplateCapture returns the capture a session from a saved template
// restores, locking the template against a delete until the session is in.
func (s *Store) savedTemplateCapture(ctx context.Context, tx pgx.Tx, accountID, templateID string) (string, error) {
	if !isUUID(templateID) {
		return "", ErrNotFound
	}
	row, err := s.q.GetUsableSavedSandboxTemplate(ctx, tx, sqlc.GetUsableSavedSandboxTemplateParams{TemplateID: templateID,
		AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read saved template: %w", err)
	}
	if row.State != SandboxTemplateReady || row.CaptureID == "" {
		return "", ErrTemplateNotReady
	}
	return row.CaptureID, nil
}

// RecordSandboxTemplateCapture records the template capture vmmd took of a
// session agentd holds: its saving templates hold it, and the request is
// answered. It returns how many templates it serves.
func (s *Store) RecordSandboxTemplateCapture(ctx context.Context, id, token string, c SandboxCapture) (int, error) {
	n, err := s.q.RecordSandboxTemplateCapture(ctx, s.pool, sqlc.RecordSandboxTemplateCaptureParams{SessionID: id, LeaseToken: token,
		CaptureID: c.ID, NodeID: c.NodeID, StorageKey: c.StorageKey, VmstateStorageKey: c.VMStateStorageKey, FcVersion: c.FCVersion,
		MemBytes: c.MemBytes, VmstateBytes: c.VMStateBytes, HasBacking: c.HasBacking})
	if err != nil {
		return 0, fmt.Errorf("record template capture: %w", err)
	}
	return int(n), nil
}

// FailSandboxTemplateSaves fails a held session's saving templates (vmmd
// refused the capture) and answers the request.
func (s *Store) FailSandboxTemplateSaves(ctx context.Context, id, token, code, message string) (int, error) {
	n, err := s.q.FailSandboxTemplateSaves(ctx, s.pool, sqlc.FailSandboxTemplateSavesParams{SessionID: id, LeaseToken: token,
		OutcomeCode: code, OutcomeMessage: optText(truncateTemplateMessage(message))})
	if err != nil {
		return 0, fmt.Errorf("fail template saves: %w", err)
	}
	return int(n), nil
}

// MarkSandboxTemplatesReady readies saving templates whose capture the
// shared store holds.
func (s *Store) MarkSandboxTemplatesReady(ctx context.Context) (int, error) {
	n, err := s.q.MarkSandboxTemplatesReady(ctx, s.pool)
	if err != nil {
		return 0, fmt.Errorf("mark templates ready: %w", err)
	}
	return int(n), nil
}

// SweepSandboxTemplates readies saving templates whose capture the shared
// store holds, fails saves past their deadlines or whose source ended, and
// consumes template captures no template holds (the capture sweep deletes
// their objects).
func (s *Store) SweepSandboxTemplates(ctx context.Context, captureWait, uploadWait time.Duration) (ready, failed, consumed int, err error) {
	r, err := s.q.MarkSandboxTemplatesReady(ctx, s.pool)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("mark templates ready: %w", err)
	}
	f, err := s.q.FailOrphanedSandboxTemplateSaves(ctx, s.pool, sqlc.FailOrphanedSandboxTemplateSavesParams{
		CaptureSeconds: captureWait.Seconds(), UploadSeconds: uploadWait.Seconds()})
	if err != nil {
		return int(r), 0, 0, fmt.Errorf("fail orphaned template saves: %w", err)
	}
	c, err := s.q.ConsumeOrphanedSandboxTemplateCaptures(ctx, s.pool)
	if err != nil {
		return int(r), int(f), 0, fmt.Errorf("consume orphaned template captures: %w", err)
	}
	return int(r), int(f), int(c), nil
}

// truncateTemplateMessage fits an outcome message in its column (1024
// characters; bytes bound them).
func truncateTemplateMessage(m string) string {
	const limit = 1024
	if len(m) <= limit {
		return m
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(m[cut]) {
		cut--
	}
	return m[:cut]
}
