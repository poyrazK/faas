package state

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// MigrationCheckRecord is one deployment's migration check (ADR-20261227090000).
type MigrationCheckRecord struct {
	DeploymentID, BaselineDeploymentID string
	Status, Policy                     string
	Accepted                           bool
	// Hashes identify every migration of the source.
	Hashes     []string
	Migrations int
	MigrationCheckFindings
	CreatedAt time.Time
}

// MigrationCheckFindings is the part stored as JSON.
type MigrationCheckFindings struct {
	NewMigrations []string            `json:"new,omitempty"`
	Unread        []string            `json:"unread,omitempty"`
	Risks         []api.MigrationRisk `json:"risks,omitempty"`
	Truncated     bool                `json:"truncated,omitempty"`
}

// MigrationCheckStore keeps the migration check of each deployment.
type MigrationCheckStore interface {
	// SaveDeploymentMigrationCheck keeps the first check of a deployment.
	SaveDeploymentMigrationCheck(ctx context.Context, r MigrationCheckRecord) error
	// CopyDeploymentMigrationCheck gives a retry its original's check, if any.
	CopyDeploymentMigrationCheck(ctx context.Context, originalID, deploymentID string) error
	DeploymentMigrationCheck(ctx context.Context, deploymentID string) (MigrationCheckRecord, error)
}

var (
	_ MigrationCheckStore = (*PgStore)(nil)
	_ MigrationCheckStore = (*MemStore)(nil)
)

func (s *PgStore) SaveDeploymentMigrationCheck(ctx context.Context, r MigrationCheckRecord) error {
	id, err := parsePgUUID(r.DeploymentID)
	if err != nil {
		return ErrNotFound
	}
	var baseline pgtype.UUID
	if r.BaselineDeploymentID != "" {
		if baseline, err = parsePgUUID(r.BaselineDeploymentID); err != nil {
			return ErrNotFound
		}
	}
	findings, err := json.Marshal(r.MigrationCheckFindings)
	if err != nil {
		return fmt.Errorf("state: encode migration check: %w", err)
	}
	hashes := r.Hashes
	if hashes == nil {
		hashes = []string{}
	}
	if err := sqlc.New().InsertDeploymentMigrationCheck(ctx, s.pool, sqlc.InsertDeploymentMigrationCheckParams{DeploymentID: id, BaselineID: baseline,
		Status: r.Status, Policy: r.Policy, Accepted: r.Accepted, FileHashes: hashes, Findings: findings}); err != nil {
		return fmt.Errorf("state: save migration check: %w", err)
	}
	return nil
}

func (s *PgStore) CopyDeploymentMigrationCheck(ctx context.Context, originalID, deploymentID string) error {
	original, err := parsePgUUID(originalID)
	if err != nil {
		return ErrNotFound
	}
	id, err := parsePgUUID(deploymentID)
	if err != nil {
		return ErrNotFound
	}
	if err := sqlc.New().CopyDeploymentMigrationCheck(ctx, s.pool, sqlc.CopyDeploymentMigrationCheckParams{DeploymentID: id, OriginalID: original}); err != nil {
		return fmt.Errorf("state: copy migration check: %w", err)
	}
	return nil
}

func (s *PgStore) DeploymentMigrationCheck(ctx context.Context, deploymentID string) (MigrationCheckRecord, error) {
	id, err := parsePgUUID(deploymentID)
	if err != nil {
		return MigrationCheckRecord{}, ErrNotFound
	}
	row, err := sqlc.New().GetDeploymentMigrationCheck(ctx, s.pool, id)
	if err != nil {
		return MigrationCheckRecord{}, mapErr(err)
	}
	out := MigrationCheckRecord{DeploymentID: pgUUIDString(row.DeploymentID), BaselineDeploymentID: pgUUIDString(row.BaselineID),
		Status: row.Status, Policy: row.Policy, Accepted: row.Accepted, Hashes: row.FileHashes, Migrations: len(row.FileHashes),
		CreatedAt: row.CreatedAt.Time.UTC()}
	if err := json.Unmarshal(row.Findings, &out.MigrationCheckFindings); err != nil {
		return MigrationCheckRecord{}, fmt.Errorf("state: decode migration check: %w", err)
	}
	return out, nil
}

func (m *MemStore) SaveDeploymentMigrationCheck(_ context.Context, r MigrationCheckRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.deployments[r.DeploymentID]; !ok {
		return ErrNotFound
	}
	if _, saved := m.migrationChecks[r.DeploymentID]; saved {
		return nil
	}
	r.Hashes, r.Migrations, r.CreatedAt = slices.Clone(r.Hashes), len(r.Hashes), time.Now().UTC()
	if m.migrationChecks == nil {
		m.migrationChecks = map[string]MigrationCheckRecord{}
	}
	m.migrationChecks[r.DeploymentID] = r
	return nil
}

func (m *MemStore) CopyDeploymentMigrationCheck(ctx context.Context, originalID, deploymentID string) error {
	r, err := m.DeploymentMigrationCheck(ctx, originalID)
	if err != nil {
		return nil //nolint:nilerr // The original was not checked.
	}
	r.DeploymentID = deploymentID
	return m.SaveDeploymentMigrationCheck(ctx, r)
}

func (m *MemStore) DeploymentMigrationCheck(_ context.Context, deploymentID string) (MigrationCheckRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.migrationChecks[deploymentID]; ok {
		return r, nil
	}
	return MigrationCheckRecord{}, ErrNotFound
}
