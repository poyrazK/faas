package state

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// APIChangeRecord is one deployment's API change check (ADR-20270101120000).
type APIChangeRecord struct {
	DeploymentID, BaselineDeploymentID string
	Status, Policy                     string
	Accepted                           bool
	DocumentPath                       string
	// Document is the source's OpenAPI document as JSON. Reads leave it out;
	// see DeploymentAPIDocument.
	Document []byte
	APIChangeFindings
	CreatedAt time.Time
}

// APIChangeFindings is the part stored as JSON.
type APIChangeFindings struct {
	Changes      []api.APIChange `json:"changes,omitempty"`
	Total        int             `json:"total,omitempty"`
	Unclassified int             `json:"unclassified,omitempty"`
	// BasePath is what the document's paths are relative to.
	BasePath string `json:"base_path,omitempty"`
	// Literals are, for a changed path with parameters, the paths that fit it
	// but have their own operation.
	Literals map[string][]string `json:"literals,omitempty"`
}

// APIRouteCalls is how often one customer, or nobody known, called a route.
type APIRouteCalls struct {
	Route                              string // "GET /orders/{id}"
	ConsumerID, PlatformTenantID, Name string
	Requests                           int64
	LastCalledAt                       time.Time
}

// APIChangeStore keeps the API change check and document of each deployment.
type APIChangeStore interface {
	// SaveDeploymentAPIChanges keeps the first check of a deployment.
	SaveDeploymentAPIChanges(ctx context.Context, r APIChangeRecord) error
	// CopyDeploymentAPIChanges gives a retry its original's check, if any.
	CopyDeploymentAPIChanges(ctx context.Context, originalID, deploymentID string) error
	DeploymentAPIChanges(ctx context.Context, deploymentID string) (APIChangeRecord, error)
	DeploymentAPIDocument(ctx context.Context, deploymentID string) ([]byte, error)
	// ListAPIRouteCalls lists the busiest callers of an environment's routes.
	ListAPIRouteCalls(ctx context.Context, appID, scope string, since time.Time) ([]APIRouteCalls, error)
}

var (
	_ APIChangeStore = (*PgStore)(nil)
	_ APIChangeStore = (*MemStore)(nil)
)

func (s *PgStore) SaveDeploymentAPIChanges(ctx context.Context, r APIChangeRecord) error {
	id, err := parsePgUUID(r.DeploymentID)
	if err != nil {
		return ErrNotFound
	}
	arg := sqlc.InsertDeploymentAPIChangesParams{DeploymentID: id, Status: r.Status, Policy: r.Policy, Accepted: r.Accepted, DocumentPath: r.DocumentPath}
	if r.BaselineDeploymentID != "" {
		if arg.BaselineID, err = parsePgUUID(r.BaselineDeploymentID); err != nil {
			return ErrNotFound
		}
	}
	if arg.Findings, err = json.Marshal(r.APIChangeFindings); err != nil {
		return fmt.Errorf("state: encode API changes: %w", err)
	}
	if len(r.Document) > 0 {
		sum := sha256.Sum256(r.Document)
		var packed bytes.Buffer
		w := gzip.NewWriter(&packed)
		if _, err := w.Write(r.Document); err != nil {
			return fmt.Errorf("state: pack API document: %w", err)
		}
		if err := w.Close(); err != nil {
			return fmt.Errorf("state: pack API document: %w", err)
		}
		arg.DocumentSha256, arg.DocumentBody = sum[:], packed.Bytes()
	}
	if err := sqlc.New().InsertDeploymentAPIChanges(ctx, s.pool, arg); err != nil {
		return fmt.Errorf("state: save API changes: %w", err)
	}
	return nil
}

func (s *PgStore) CopyDeploymentAPIChanges(ctx context.Context, originalID, deploymentID string) error {
	original, err := parsePgUUID(originalID)
	if err != nil {
		return ErrNotFound
	}
	id, err := parsePgUUID(deploymentID)
	if err != nil {
		return ErrNotFound
	}
	if err := sqlc.New().CopyDeploymentAPIChanges(ctx, s.pool, sqlc.CopyDeploymentAPIChangesParams{DeploymentID: id, OriginalID: original}); err != nil {
		return fmt.Errorf("state: copy API changes: %w", err)
	}
	return nil
}

func (s *PgStore) DeploymentAPIChanges(ctx context.Context, deploymentID string) (APIChangeRecord, error) {
	id, err := parsePgUUID(deploymentID)
	if err != nil {
		return APIChangeRecord{}, ErrNotFound
	}
	row, err := sqlc.New().GetDeploymentAPIChanges(ctx, s.pool, id)
	if err != nil {
		return APIChangeRecord{}, mapErr(err)
	}
	out := APIChangeRecord{DeploymentID: pgUUIDString(row.DeploymentID), BaselineDeploymentID: pgUUIDString(row.BaselineID), Status: row.Status,
		Policy: row.Policy, Accepted: row.Accepted, DocumentPath: row.DocumentPath, CreatedAt: row.CreatedAt.Time.UTC()}
	if err := json.Unmarshal(row.Findings, &out.APIChangeFindings); err != nil {
		return APIChangeRecord{}, fmt.Errorf("state: decode API changes: %w", err)
	}
	return out, nil
}

func (s *PgStore) DeploymentAPIDocument(ctx context.Context, deploymentID string) ([]byte, error) {
	id, err := parsePgUUID(deploymentID)
	if err != nil {
		return nil, ErrNotFound
	}
	packed, err := sqlc.New().GetDeploymentAPIDocument(ctx, s.pool, id)
	if err != nil {
		return nil, mapErr(err)
	}
	r, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		return nil, fmt.Errorf("state: unpack API document: %w", err)
	}
	out, err := io.ReadAll(io.LimitReader(r, api.APIChangeMaxDocumentBytes))
	if err != nil {
		return nil, fmt.Errorf("state: unpack API document: %w", err)
	}
	return out, nil
}

func (s *PgStore) ListAPIRouteCalls(ctx context.Context, appID, scope string, since time.Time) ([]APIRouteCalls, error) {
	id, err := parsePgUUID(appID)
	if err != nil {
		return nil, ErrNotFound
	}
	rows, err := routeAnalyticsRead(ctx, s, func(db sqlc.DBTX) ([]sqlc.ListAPIRouteCallsRow, error) {
		return s.appErrorsQueries().ListAPIRouteCalls(ctx, db, sqlc.ListAPIRouteCallsParams{AppID: id, Scope: scope,
			SinceAt: pgtype.Timestamptz{Time: since, Valid: true}, RowLimit: api.APIChangeMaxCallRows})
	})
	if err != nil {
		return nil, fmt.Errorf("state: list API route calls: %w", err)
	}
	out := make([]APIRouteCalls, len(rows))
	for i, row := range rows {
		out[i] = APIRouteCalls{Route: row.Route, ConsumerID: row.ConsumerID, PlatformTenantID: row.PlatformTenantID, Name: row.Name,
			Requests: row.Requests, LastCalledAt: row.LastCalledAt.Time.UTC()}
	}
	return out, nil
}

func (m *MemStore) SaveDeploymentAPIChanges(_ context.Context, r APIChangeRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.deployments[r.DeploymentID]; !ok {
		return ErrNotFound
	}
	if _, saved := m.apiChanges[r.DeploymentID]; saved {
		return nil
	}
	if m.apiChanges == nil {
		m.apiChanges = map[string]APIChangeRecord{}
	}
	r.Document, r.Changes, r.CreatedAt = bytes.Clone(r.Document), slices.Clone(r.Changes), time.Now().UTC()
	m.apiChanges[r.DeploymentID] = r
	return nil
}

func (m *MemStore) CopyDeploymentAPIChanges(ctx context.Context, originalID, deploymentID string) error {
	m.mu.Lock()
	r, ok := m.apiChanges[originalID]
	m.mu.Unlock()
	if !ok {
		return nil // The original was not checked.
	}
	r.DeploymentID = deploymentID
	return m.SaveDeploymentAPIChanges(ctx, r)
}

func (m *MemStore) DeploymentAPIChanges(_ context.Context, deploymentID string) (APIChangeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.apiChanges[deploymentID]
	if !ok {
		return APIChangeRecord{}, ErrNotFound
	}
	r.Document = nil
	return r, nil
}

func (m *MemStore) DeploymentAPIDocument(_ context.Context, deploymentID string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r := m.apiChanges[deploymentID]; len(r.Document) > 0 {
		return bytes.Clone(r.Document), nil
	}
	return nil, ErrNotFound
}

func (m *MemStore) ListAPIRouteCalls(context.Context, string, string, time.Time) ([]APIRouteCalls, error) {
	return nil, errMemStoreRequestTelemetry
}
