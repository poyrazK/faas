package state

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// DeploymentLayerUploadState is the state of a developer layer handed off
// before the shared store held it (ADR-20261204195146).
type DeploymentLayerUploadState string

const (
	// DeploymentLayerPending: the node's cache holds the only copy and its
	// upload is running.
	DeploymentLayerPending DeploymentLayerUploadState = "pending"
	// DeploymentLayerLost: the only copy is gone; the deployment can boot
	// nowhere and the developer syncs again.
	DeploymentLayerLost DeploymentLayerUploadState = "lost"
)

// DeploymentLayerUpload records a deployment whose app layer is not in the
// shared store yet. No record means the shared store holds the layer.
type DeploymentLayerUpload struct {
	DeploymentID string
	// NodeID is the compute_nodes.id whose cache holds the layer.
	NodeID    string
	LayerKey  string
	State     DeploymentLayerUploadState
	CreatedAt time.Time
	UpdatedAt time.Time
}

// DeploymentLayerUploadStore is implemented by stores that record developer
// layers handed off before their upload. imaged writes it; schedd reads it to
// place boots where the layer is.
type DeploymentLayerUploadStore interface {
	// MarkDeploymentLayerPending records that nodeID's cache holds the only
	// copy of the deployment's layer.
	MarkDeploymentLayerPending(ctx context.Context, deploymentID, nodeID, layerKey string) error
	// ClearDeploymentLayerUpload deletes a pending record once the shared
	// store holds layerKey. A lost record, or one for another key, stays.
	ClearDeploymentLayerUpload(ctx context.Context, deploymentID, layerKey string) error
	// MarkDeploymentLayerLost turns a pending record lost. It reports
	// whether a pending record for layerKey existed.
	MarkDeploymentLayerLost(ctx context.Context, deploymentID, layerKey string) (bool, error)
	// DeploymentLayerUpload returns the deployment's record, or ErrNotFound
	// when the shared store holds its layer.
	DeploymentLayerUpload(ctx context.Context, deploymentID string) (DeploymentLayerUpload, error)
	// PendingDeploymentLayerUploads lists the pending records on nodeID,
	// oldest first, for a restarted imaged to resume.
	PendingDeploymentLayerUploads(ctx context.Context, nodeID string) ([]DeploymentLayerUpload, error)
}

var (
	_ DeploymentLayerUploadStore = (*MemStore)(nil)
	_ DeploymentLayerUploadStore = (*PgStore)(nil)
)

func validDeploymentLayerUpload(deploymentID, layerKey string) error {
	if strings.TrimSpace(deploymentID) == "" || strings.TrimSpace(layerKey) == "" {
		return fmt.Errorf("state: deployment layer upload: %w", ErrInvalidArgument)
	}
	return nil
}

func (s *PgStore) MarkDeploymentLayerPending(ctx context.Context, deploymentID, nodeID, layerKey string) error {
	if err := validDeploymentLayerUpload(deploymentID, layerKey); err != nil {
		return err
	}
	dep, err := parsePgUUID(deploymentID)
	if err != nil {
		return fmt.Errorf("state: mark layer pending: deployment: %w", err)
	}
	node, err := parsePgUUID(nodeID)
	if err != nil {
		return fmt.Errorf("state: mark layer pending: node: %w", err)
	}
	if err := sqlc.New().MarkDeploymentLayerPending(ctx, s.pool, sqlc.MarkDeploymentLayerPendingParams{
		DeploymentID: dep, NodeID: node, LayerKey: layerKey,
	}); err != nil {
		return fmt.Errorf("state: mark layer pending %s: %w", deploymentID, err)
	}
	return nil
}

func (s *PgStore) ClearDeploymentLayerUpload(ctx context.Context, deploymentID, layerKey string) error {
	if err := validDeploymentLayerUpload(deploymentID, layerKey); err != nil {
		return err
	}
	dep, err := parsePgUUID(deploymentID)
	if err != nil {
		return fmt.Errorf("state: clear layer upload: %w", err)
	}
	if err := sqlc.New().ClearDeploymentLayerUpload(ctx, s.pool, sqlc.ClearDeploymentLayerUploadParams{
		DeploymentID: dep, LayerKey: layerKey,
	}); err != nil {
		return fmt.Errorf("state: clear layer upload %s: %w", deploymentID, err)
	}
	return nil
}

func (s *PgStore) MarkDeploymentLayerLost(ctx context.Context, deploymentID, layerKey string) (bool, error) {
	if err := validDeploymentLayerUpload(deploymentID, layerKey); err != nil {
		return false, err
	}
	dep, err := parsePgUUID(deploymentID)
	if err != nil {
		return false, fmt.Errorf("state: mark layer lost: %w", err)
	}
	n, err := sqlc.New().MarkDeploymentLayerLost(ctx, s.pool, sqlc.MarkDeploymentLayerLostParams{
		DeploymentID: dep, LayerKey: layerKey,
	})
	if err != nil {
		return false, fmt.Errorf("state: mark layer lost %s: %w", deploymentID, err)
	}
	return n > 0, nil
}

func (s *PgStore) DeploymentLayerUpload(ctx context.Context, deploymentID string) (DeploymentLayerUpload, error) {
	dep, err := parsePgUUID(deploymentID)
	if err != nil {
		return DeploymentLayerUpload{}, ErrNotFound
	}
	row, err := sqlc.New().DeploymentLayerUploadByDeployment(ctx, s.pool, dep)
	if errors.Is(err, pgx.ErrNoRows) {
		return DeploymentLayerUpload{}, ErrNotFound
	}
	if err != nil {
		return DeploymentLayerUpload{}, fmt.Errorf("state: deployment layer upload %s: %w", deploymentID, err)
	}
	return deploymentLayerUploadFromRow(row), nil
}

func (s *PgStore) PendingDeploymentLayerUploads(ctx context.Context, nodeID string) ([]DeploymentLayerUpload, error) {
	node, err := parsePgUUID(nodeID)
	if err != nil {
		return nil, fmt.Errorf("state: pending layer uploads: %w", err)
	}
	rows, err := sqlc.New().PendingDeploymentLayerUploadsOnNode(ctx, s.pool, node)
	if err != nil {
		return nil, fmt.Errorf("state: pending layer uploads on %s: %w", nodeID, err)
	}
	out := make([]DeploymentLayerUpload, 0, len(rows))
	for _, row := range rows {
		out = append(out, deploymentLayerUploadFromRow(row))
	}
	return out, nil
}

func deploymentLayerUploadFromRow(row sqlc.DeploymentLayerUpload) DeploymentLayerUpload {
	return DeploymentLayerUpload{
		DeploymentID: pgUUIDString(row.DeploymentID),
		NodeID:       pgUUIDString(row.NodeID),
		LayerKey:     row.LayerKey,
		State:        DeploymentLayerUploadState(row.State),
		CreatedAt:    row.CreatedAt.Time,
		UpdatedAt:    row.UpdatedAt.Time,
	}
}

func (m *MemStore) MarkDeploymentLayerPending(_ context.Context, deploymentID, nodeID, layerKey string) error {
	if err := validDeploymentLayerUpload(deploymentID, layerKey); err != nil {
		return err
	}
	if strings.TrimSpace(nodeID) == "" {
		return fmt.Errorf("state: mark layer pending: node: %w", ErrInvalidArgument)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.deployments[deploymentID]; !ok {
		return fmt.Errorf("state: mark layer pending %s: %w", deploymentID, ErrNotFound)
	}
	if m.deploymentLayerUploads == nil {
		m.deploymentLayerUploads = map[string]DeploymentLayerUpload{}
	}
	now := time.Now()
	rec, ok := m.deploymentLayerUploads[deploymentID]
	if !ok {
		rec.CreatedAt = now
	}
	rec.DeploymentID, rec.NodeID, rec.LayerKey, rec.State, rec.UpdatedAt = deploymentID, nodeID, layerKey, DeploymentLayerPending, now
	m.deploymentLayerUploads[deploymentID] = rec
	return nil
}

func (m *MemStore) ClearDeploymentLayerUpload(_ context.Context, deploymentID, layerKey string) error {
	if err := validDeploymentLayerUpload(deploymentID, layerKey); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if rec, ok := m.deploymentLayerUploads[deploymentID]; ok && rec.LayerKey == layerKey && rec.State == DeploymentLayerPending {
		delete(m.deploymentLayerUploads, deploymentID)
	}
	return nil
}

func (m *MemStore) MarkDeploymentLayerLost(_ context.Context, deploymentID, layerKey string) (bool, error) {
	if err := validDeploymentLayerUpload(deploymentID, layerKey); err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.deploymentLayerUploads[deploymentID]
	if !ok || rec.LayerKey != layerKey || rec.State != DeploymentLayerPending {
		return false, nil
	}
	rec.State, rec.UpdatedAt = DeploymentLayerLost, time.Now()
	m.deploymentLayerUploads[deploymentID] = rec
	return true, nil
}

func (m *MemStore) DeploymentLayerUpload(_ context.Context, deploymentID string) (DeploymentLayerUpload, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.deploymentLayerUploads[deploymentID]
	if !ok {
		return DeploymentLayerUpload{}, ErrNotFound
	}
	return rec, nil
}

func (m *MemStore) PendingDeploymentLayerUploads(_ context.Context, nodeID string) ([]DeploymentLayerUpload, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []DeploymentLayerUpload
	for _, rec := range m.deploymentLayerUploads {
		if rec.NodeID == nodeID && rec.State == DeploymentLayerPending {
			out = append(out, rec)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].DeploymentID < out[j].DeploymentID
	})
	return out, nil
}
