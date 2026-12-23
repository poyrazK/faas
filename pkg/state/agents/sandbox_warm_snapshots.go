package agents

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SandboxWarmSnapshot is one capture of a warm session snapshot slot
// (ADR-20261128180407 amendment 3). schedd writes the rows.
type SandboxWarmSnapshot struct {
	CaptureID string
	// SlotID names the node, drives, machine shape and network mode. A slot
	// has at most one capture that is running or ready.
	SlotID string
	NodeID string
	// AccountID is the account whose template the snapshot holds, empty for
	// a platform preset's.
	AccountID string
	BaseKey   string
	// DriveID names the slot's drive1 (a template's build app) and DriveKey
	// the exact drive captured.
	DriveID       string
	DriveKey      string
	VCPU          int
	RAMMB         int
	CPUMillicores int
	Network       string
	Browser       bool
	Docker        bool
	// CPUPlatform is state.SnapshotCPUPlatform of the capturing node.
	CPUPlatform       string
	StorageKey        string
	VMStateStorageKey string
	FCVersion         string
	MemBytes          int64
	LastUsedAt        time.Time
}

// SandboxWarmSnapshots returns the captures ready to restore, last used
// first.
func (s *Store) SandboxWarmSnapshots(ctx context.Context, limit int) ([]SandboxWarmSnapshot, error) {
	rows, err := s.q.ListSandboxWarmSnapshots(ctx, s.pool, int32(limit)) //nolint:gosec // G115: api.SandboxWarmSnapshotsMax.
	if err != nil {
		return nil, fmt.Errorf("agents: list sandbox warm snapshots: %w", err)
	}
	out := make([]SandboxWarmSnapshot, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxWarmSnapshot{CaptureID: r.CaptureID, SlotID: r.SlotID, NodeID: r.NodeID, AccountID: r.AccountID,
			BaseKey: r.BaseKey, DriveID: r.DriveID, DriveKey: r.DriveKey, VCPU: int(r.Vcpu), RAMMB: int(r.RamMb),
			CPUMillicores: int(r.CpuMillicores), Network: r.Network, Browser: r.Browser, Docker: r.Docker, CPUPlatform: r.CpuPlatform,
			StorageKey: r.StorageKey, VMStateStorageKey: r.VmstateStorageKey, FCVersion: r.FcVersion, MemBytes: r.MemBytes,
			LastUsedAt: r.LastUsedAt.Time})
	}
	return out, nil
}

// BeginSandboxWarmSnapshot claims w's slot for its capture and retires the
// slot's capture of another drive (a template's last build). It reports false
// when the slot has a running or ready capture of this drive, or another
// schedd is capturing it.
func (s *Store) BeginSandboxWarmSnapshot(ctx context.Context, w SandboxWarmSnapshot) (bool, error) {
	var began int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.q.RetireOldSandboxWarmSnapshotBuilds(ctx, tx, sqlc.RetireOldSandboxWarmSnapshotBuildsParams{
			SlotID: w.SlotID, DriveKey: w.DriveKey}); err != nil {
			return err
		}
		var err error
		began, err = s.q.BeginSandboxWarmSnapshot(ctx, tx, sqlc.BeginSandboxWarmSnapshotParams{
			CaptureID: w.CaptureID, SlotID: w.SlotID, NodeID: w.NodeID, AccountID: w.AccountID, BaseKey: w.BaseKey, DriveID: w.DriveID,
			DriveKey: w.DriveKey, Vcpu: int32(w.VCPU), RamMb: int32(w.RAMMB), CpuMillicores: int32(w.CPUMillicores), //nolint:gosec // G115: a session's machine shape.
			Network: w.Network, Browser: w.Browser, Docker: w.Docker, CpuPlatform: w.CPUPlatform, StorageKey: w.StorageKey, VmstateStorageKey: w.VMStateStorageKey,
		})
		return err
	})
	if err != nil {
		return false, fmt.Errorf("agents: begin sandbox warm snapshot: %w", err)
	}
	return began == 1, nil
}

// FinishSandboxWarmSnapshot makes a running capture ready. It reports false
// when the capture was retired meanwhile.
func (s *Store) FinishSandboxWarmSnapshot(ctx context.Context, captureID, fcVersion string, memBytes int64) (bool, error) {
	n, err := s.q.FinishSandboxWarmSnapshot(ctx, s.pool, sqlc.FinishSandboxWarmSnapshotParams{CaptureID: captureID, FcVersion: fcVersion, MemBytes: memBytes})
	if err != nil {
		return false, fmt.Errorf("agents: finish sandbox warm snapshot: %w", err)
	}
	return n == 1, nil
}

// RetireSandboxWarmSnapshot frees the capture's slot and leaves its objects
// to be deleted.
func (s *Store) RetireSandboxWarmSnapshot(ctx context.Context, captureID string) error {
	if err := s.q.RetireSandboxWarmSnapshot(ctx, s.pool, captureID); err != nil {
		return fmt.Errorf("agents: retire sandbox warm snapshot: %w", err)
	}
	return nil
}

// TouchSandboxWarmSnapshot records that a session used the capture.
func (s *Store) TouchSandboxWarmSnapshot(ctx context.Context, captureID string) error {
	if err := s.q.TouchSandboxWarmSnapshot(ctx, s.pool, captureID); err != nil {
		return fmt.Errorf("agents: touch sandbox warm snapshot: %w", err)
	}
	return nil
}

// RetiredSandboxWarmSnapshots retires captures still running after abandoned,
// and returns up to limit captures retired at least grace ago.
func (s *Store) RetiredSandboxWarmSnapshots(ctx context.Context, abandoned, grace time.Duration, limit int) ([]SandboxWarmSnapshot, error) {
	if err := s.q.RetireAbandonedSandboxWarmSnapshots(ctx, s.pool, int32(abandoned.Seconds())); err != nil { //nolint:gosec // G115: minutes.
		return nil, fmt.Errorf("agents: retire abandoned sandbox warm snapshots: %w", err)
	}
	rows, err := s.q.ListRetiredSandboxWarmSnapshots(ctx, s.pool, sqlc.ListRetiredSandboxWarmSnapshotsParams{
		GraceSec: int32(grace.Seconds()), MaxRows: int32(limit)}) //nolint:gosec // G115: minutes, and a small batch.
	if err != nil {
		return nil, fmt.Errorf("agents: list retired sandbox warm snapshots: %w", err)
	}
	out := make([]SandboxWarmSnapshot, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxWarmSnapshot{CaptureID: r.CaptureID, NodeID: r.NodeID, StorageKey: r.StorageKey, VMStateStorageKey: r.VmstateStorageKey})
	}
	return out, nil
}

// DeleteSandboxWarmSnapshot forgets a retired capture whose objects are gone.
func (s *Store) DeleteSandboxWarmSnapshot(ctx context.Context, captureID string) error {
	if err := s.q.DeleteSandboxWarmSnapshot(ctx, s.pool, captureID); err != nil {
		return fmt.Errorf("agents: delete sandbox warm snapshot: %w", err)
	}
	return nil
}
