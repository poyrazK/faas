package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// MCPListing is a sold MCP server's public listing (ADR-20261126175800):
// the snapshot the seller published. A row exists only while published.
type MCPListing struct {
	AccountID    string
	AppID        string
	Title        string
	Summary      string
	Endpoint     string
	Tools        []MCPListingTool
	RegistryName string
	ShowUsage    bool
	// ShowStatus shows the server's status from real calls on the public
	// page (ADR-20261209184217).
	ShowStatus  bool
	Version     int
	PublishedAt time.Time
	UpdatedAt   time.Time
	// Contract is the format-2 catalog contract published with the listing
	// (ADR-20261127191645); nil for a listing published before the gate.
	Contract       json.RawMessage
	ContractSHA256 string
	// ProbeSecret names the app secret imaged sends as the bearer token
	// when it lists a candidate's tools; "" sends none.
	ProbeSecret string
	// ToolScan is the tool safety scan (mcptoolscan.Report JSON) of what was
	// published (ADR-20261128135329); nil when not scanned. ToolScanReview
	// is the seller's reason for publishing despite ToolScanHigh high
	// findings, by ToolScanReviewedBy.
	ToolScan           json.RawMessage
	ToolScanAt         *time.Time
	ToolScanHigh       int
	ToolScanReview     string
	ToolScanReviewedBy string
	// BehaviorChecks are the seller's example calls (canonical
	// mcphosting.SmokeSuite JSON) the deploy gate runs against every
	// production candidate (ADR-20261129075023); nil when none. They need a
	// contract.
	BehaviorChecks       json.RawMessage
	BehaviorChecksSHA256 string
}

// MCPListingTool is one tool of the published snapshot.
type MCPListingTool struct {
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
}

// MCPListingStore keeps listings. Optional: a store without it serves no
// listings.
type MCPListingStore interface {
	GetMCPListing(ctx context.Context, accountID, appID string) (MCPListing, error)
	// PutMCPListing publishes or republishes, bumping Version.
	PutMCPListing(ctx context.Context, l MCPListing) (MCPListing, error)
	// DeleteMCPListing unpublishes; ErrNotFound when nothing was published.
	DeleteMCPListing(ctx context.Context, accountID, appID string) error
	// CountOpenMCPListingCustomers counts the app's production consumers
	// that are not revoked, for the listing's usage badge.
	CountOpenMCPListingCustomers(ctx context.Context, accountID, appID string) (int64, error)
}

var (
	_ MCPListingStore = (*MemStore)(nil)
	_ MCPListingStore = (*PgStore)(nil)
)

func (m *MemStore) GetMCPListing(_ context.Context, accountID, appID string) (MCPListing, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.mcpListings[appID]
	if !ok || l.AccountID != accountID {
		return MCPListing{}, ErrNotFound
	}
	l.Tools = append([]MCPListingTool{}, l.Tools...)
	l.Contract, l.ToolScan, l.BehaviorChecks = slices.Clone(l.Contract), slices.Clone(l.ToolScan), slices.Clone(l.BehaviorChecks)
	return l, nil
}

func (m *MemStore) PutMCPListing(_ context.Context, l MCPListing) (MCPListing, error) {
	if l.AccountID == "" || l.AppID == "" {
		return MCPListing{}, ErrNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.mcpListings == nil {
		m.mcpListings = map[string]MCPListing{}
	}
	prev, ok := m.mcpListings[l.AppID]
	if ok && prev.AccountID != l.AccountID {
		return MCPListing{}, ErrNotFound
	}
	now := time.Now().UTC()
	l.Version, l.PublishedAt, l.UpdatedAt = prev.Version+1, now, now
	l.Tools = append([]MCPListingTool{}, l.Tools...)
	l.Contract, l.ToolScan, l.ToolScanAt = slices.Clone(l.Contract), slices.Clone(l.ToolScan), nil
	l.BehaviorChecks = slices.Clone(l.BehaviorChecks)
	if l.ToolScan != nil {
		l.ToolScanAt = &now
	}
	m.mcpListings[l.AppID] = l
	return l, nil
}

func (m *MemStore) DeleteMCPListing(_ context.Context, accountID, appID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.mcpListings[appID]
	if !ok || l.AccountID != accountID {
		return ErrNotFound
	}
	delete(m.mcpListings, appID)
	return nil
}

func (m *MemStore) CountOpenMCPListingCustomers(_ context.Context, accountID, appID string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for _, c := range m.apiConsumers {
		if c.AccountID == accountID && c.AppID == appID && c.EnvironmentID == "" && c.RevokedAt == nil {
			n++
		}
	}
	return n, nil
}

func fromMCPListing(row sqlc.McpListing) (MCPListing, error) {
	l := MCPListing{AccountID: pgUUIDString(row.AccountID), AppID: pgUUIDString(row.AppID), Title: row.Title, Summary: row.Summary,
		Endpoint: row.Endpoint, RegistryName: row.RegistryName, ShowUsage: row.ShowUsage, ShowStatus: row.ShowStatus, Version: int(row.Version),
		PublishedAt: row.PublishedAt.Time.UTC(), UpdatedAt: row.UpdatedAt.Time.UTC(),
		ContractSHA256: row.ContractSha256.String, ProbeSecret: row.ProbeSecret, ToolScanHigh: int(row.ToolScanHigh),
		ToolScanReview: row.ToolScanReview, ToolScanReviewedBy: row.ToolScanReviewedBy, BehaviorChecksSHA256: row.BehaviorChecksSha256}
	if row.BehaviorChecks != nil {
		l.BehaviorChecks = json.RawMessage(row.BehaviorChecks)
	}
	if row.Contract != nil {
		l.Contract = json.RawMessage(row.Contract)
	}
	if row.ToolScan != nil {
		l.ToolScan = json.RawMessage(row.ToolScan)
	}
	if row.ToolScanAt.Valid {
		t := row.ToolScanAt.Time.UTC()
		l.ToolScanAt = &t
	}
	if err := json.Unmarshal(row.Tools, &l.Tools); err != nil {
		return MCPListing{}, fmt.Errorf("decode MCP listing tools: %w", err)
	}
	if l.Tools == nil {
		l.Tools = []MCPListingTool{}
	}
	return l, nil
}

func (s *PgStore) GetMCPListing(ctx context.Context, accountID, appID string) (MCPListing, error) {
	row, err := sqlc.New().GetMCPListing(ctx, s.pool, sqlc.GetMCPListingParams{AccountID: uuidToPgtype(accountID), AppID: uuidToPgtype(appID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return MCPListing{}, ErrNotFound
	}
	if err != nil {
		return MCPListing{}, fmt.Errorf("read MCP listing: %w", err)
	}
	return fromMCPListing(row)
}

func (s *PgStore) PutMCPListing(ctx context.Context, l MCPListing) (MCPListing, error) {
	if l.Tools == nil {
		l.Tools = []MCPListingTool{}
	}
	tools, err := json.Marshal(l.Tools)
	if err != nil {
		return MCPListing{}, fmt.Errorf("encode MCP listing tools: %w", err)
	}
	row, err := sqlc.New().PutMCPListing(ctx, s.pool, sqlc.PutMCPListingParams{AppID: uuidToPgtype(l.AppID), AccountID: uuidToPgtype(l.AccountID),
		Title: l.Title, Summary: l.Summary, Endpoint: l.Endpoint, Tools: tools, RegistryName: l.RegistryName, ShowUsage: l.ShowUsage,
		Contract: []byte(l.Contract), ContractSha256: pgText(l.ContractSHA256), ProbeSecret: l.ProbeSecret,
		ToolScan: []byte(l.ToolScan), ToolScanHigh: int32(l.ToolScanHigh), ToolScanReview: l.ToolScanReview,
		ToolScanReviewedBy: l.ToolScanReviewedBy, BehaviorChecks: []byte(l.BehaviorChecks), BehaviorChecksSha256: l.BehaviorChecksSHA256, ShowStatus: l.ShowStatus})
	if errors.Is(err, pgx.ErrNoRows) {
		// The app's row belongs to another account.
		return MCPListing{}, ErrNotFound
	}
	if err != nil {
		return MCPListing{}, fmt.Errorf("publish MCP listing: %w", err)
	}
	return fromMCPListing(row)
}

func (s *PgStore) DeleteMCPListing(ctx context.Context, accountID, appID string) error {
	n, err := sqlc.New().DeleteMCPListing(ctx, s.pool, sqlc.DeleteMCPListingParams{AccountID: uuidToPgtype(accountID), AppID: uuidToPgtype(appID)})
	if err != nil {
		return fmt.Errorf("unpublish MCP listing: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) CountOpenMCPListingCustomers(ctx context.Context, accountID, appID string) (int64, error) {
	n, err := sqlc.New().CountOpenMCPListingCustomers(ctx, s.pool, sqlc.CountOpenMCPListingCustomersParams{
		AccountID: uuidToPgtype(accountID), AppID: uuidToPgtype(appID)})
	if err != nil {
		return 0, fmt.Errorf("count MCP listing customers: %w", err)
	}
	return n, nil
}
