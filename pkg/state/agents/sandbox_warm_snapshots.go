package agents

import (
	"context"
	"fmt"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SandboxWarmSnapshot is one warm session snapshot slot schedd captured on a
// node (ADR-20261027090013 §12). schedd writes the rows.
type SandboxWarmSnapshot struct {
	NodeID    string
	CaptureID string
	// AccountID is the account whose template the snapshot holds, empty for
	// a platform preset's.
	AccountID string
	BaseKey   string
	// DriveID names the slot's drive1 (a template's build app) and DriveKey
	// the exact drive captured.
	DriveID           string
	DriveKey          string
	VCPU              int
	RAMMB             int
	CPUMillicores     int
	Network           string
	Browser           bool
	StorageKey        string
	VMStateStorageKey string
	FCVersion         string
	MemBytes          int64
}

// SandboxWarmSnapshots returns the most recently captured slots.
func (s *Store) SandboxWarmSnapshots(ctx context.Context, limit int) ([]SandboxWarmSnapshot, error) {
	rows, err := s.q.ListSandboxWarmSnapshots(ctx, s.pool, int32(limit)) //nolint:gosec // G115: api.SandboxWarmSnapshotsMax.
	if err != nil {
		return nil, fmt.Errorf("agents: list sandbox warm snapshots: %w", err)
	}
	out := make([]SandboxWarmSnapshot, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxWarmSnapshot{NodeID: r.NodeID, CaptureID: r.CaptureID, AccountID: r.AccountID, BaseKey: r.BaseKey,
			DriveID: r.DriveID, DriveKey: r.DriveKey, VCPU: int(r.Vcpu), RAMMB: int(r.RamMb), CPUMillicores: int(r.CpuMillicores),
			Network: r.Network, Browser: r.Browser, StorageKey: r.StorageKey, VMStateStorageKey: r.VmstateStorageKey,
			FCVersion: r.FcVersion, MemBytes: r.MemBytes})
	}
	return out, nil
}

// SaveSandboxWarmSnapshot records a captured slot, replacing its last capture.
func (s *Store) SaveSandboxWarmSnapshot(ctx context.Context, w SandboxWarmSnapshot) error {
	if err := s.q.UpsertSandboxWarmSnapshot(ctx, s.pool, sqlc.UpsertSandboxWarmSnapshotParams{
		NodeID: w.NodeID, CaptureID: w.CaptureID, AccountID: w.AccountID, BaseKey: w.BaseKey, DriveID: w.DriveID, DriveKey: w.DriveKey,
		Vcpu: int32(w.VCPU), RamMb: int32(w.RAMMB), CpuMillicores: int32(w.CPUMillicores), //nolint:gosec // G115: a session's machine shape.
		Network: w.Network, Browser: w.Browser, StorageKey: w.StorageKey, VmstateStorageKey: w.VMStateStorageKey,
		FcVersion: w.FCVersion, MemBytes: w.MemBytes,
	}); err != nil {
		return fmt.Errorf("agents: save sandbox warm snapshot: %w", err)
	}
	return nil
}

// DeleteSandboxWarmSnapshot forgets a slot. A missing one is no error.
func (s *Store) DeleteSandboxWarmSnapshot(ctx context.Context, nodeID, captureID string) error {
	if err := s.q.DeleteSandboxWarmSnapshot(ctx, s.pool, sqlc.DeleteSandboxWarmSnapshotParams{NodeID: nodeID, CaptureID: captureID}); err != nil {
		return fmt.Errorf("agents: delete sandbox warm snapshot: %w", err)
	}
	return nil
}
