package api

import (
	"context"
	"fmt"
	"net/http"
)

// A missing limit is disabled. A PUT replaces the entire account policy.
type SandboxCachePolicy struct {
	MaxCacheMB    *int `json:"max_cache_mb,omitempty" jsonschema:"Maximum indexed dependency cache in MiB (1 to 4096)"`
	CacheIdleDays *int `json:"cache_idle_days,omitempty" jsonschema:"Remove cache entries unused for this many full days (1 to 90)"`
}

func (p SandboxCachePolicy) Validate() error {
	const maxMB = (SandboxJobCacheEntriesMax * SandboxJobCacheArchiveMaxBytes) >> 20
	if p.MaxCacheMB == nil && p.CacheIdleDays == nil {
		return fmt.Errorf("specify max_cache_mb or cache_idle_days")
	}
	if p.MaxCacheMB != nil && (*p.MaxCacheMB < 1 || *p.MaxCacheMB > maxMB) {
		return fmt.Errorf("max_cache_mb must be between 1 and %d", maxMB)
	}
	if p.CacheIdleDays != nil && (*p.CacheIdleDays < 1 || *p.CacheIdleDays > 90) {
		return fmt.Errorf("cache_idle_days must be between 1 and 90")
	}
	return nil
}

// MB values are binary MiB, including fractions. Reservations and archives
// awaiting deletion remain part of UsedMB until the normal sweep completes.
type SandboxStorageInsights struct {
	QuotaMB          float64                 `json:"quota_mb"`
	UsedMB           float64                 `json:"used_mb"`
	AvailableMB      float64                 `json:"available_mb"`
	ReclaimableMB    float64                 `json:"reclaimable_mb"`
	Breakdown        SandboxStorageBreakdown `json:"breakdown"`
	CacheEntries     int                     `json:"cache_entries"`
	ProtectedEntries int                     `json:"protected_entries"`
	ProtectedMB      float64                 `json:"protected_mb"`
	ActivePolicy     *SandboxCachePolicy     `json:"active_policy,omitempty"`
	Cleanup          *SandboxCacheCleanup    `json:"cleanup,omitempty"`
}

type SandboxStorageBreakdown struct {
	DependencyCacheMB float64 `json:"dependency_cache_mb"`
	ArtifactsMB       float64 `json:"artifacts_mb"`
	SourceSnapshotsMB float64 `json:"source_snapshots_mb"`
	OtherSnapshotsMB  float64 `json:"other_snapshots_mb"`
	BrowserProfilesMB float64 `json:"browser_profiles_mb"`
	PendingUploadsMB  float64 `json:"pending_uploads_mb"`
	AwaitingSweepMB   float64 `json:"awaiting_sweep_mb"`
}

type SandboxCacheCleanup struct {
	Policy             SandboxCachePolicy `json:"policy"`
	WouldDeleteMB      float64            `json:"would_delete_mb"`
	WouldDeleteEntries int                `json:"would_delete_entries"`
	IdleEntries        int                `json:"idle_entries"`
	OverBudgetEntries  int                `json:"over_budget_entries"`
	RemainingMB        float64            `json:"remaining_mb"`
	OverBudgetMB       float64            `json:"over_budget_mb"`
}

func (c *Client) GetSandboxStorageInsights(ctx context.Context) (SandboxStorageInsights, error) {
	var out SandboxStorageInsights
	err := c.do(ctx, http.MethodGet, "/v1/sandbox-storage/insights", nil, &out)
	return out, err
}

func (c *Client) PreviewSandboxStorageCleanup(ctx context.Context, policy SandboxCachePolicy) (SandboxStorageInsights, error) {
	var out SandboxStorageInsights
	if err := policy.Validate(); err != nil {
		return out, ErrValidation(err.Error())
	}
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, "/v1/sandbox-storage/cleanup-preview", policy, &out)
	return out, err
}

func (c *Client) PutSandboxCachePolicy(ctx context.Context, policy SandboxCachePolicy) (SandboxCachePolicy, error) {
	var out SandboxCachePolicy
	if err := policy.Validate(); err != nil {
		return out, ErrValidation(err.Error())
	}
	err := c.do(ctx, http.MethodPut, "/v1/sandbox-storage/cache-policy", policy, &out)
	return out, err
}

func (c *Client) DeleteSandboxCachePolicy(ctx context.Context) error {
	return c.do(ctx, http.MethodDelete, "/v1/sandbox-storage/cache-policy", nil, nil)
}
