package gateway

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// TenantRefusalStore adds a gateway's refusal counts to the stored ones.
type TenantRefusalStore interface {
	AddPlatformTenantRefusals(context.Context, []state.PlatformTenantRefusal) error
}

// TenantRefusals counts the requests this gateway refused because a
// customer reached what it bought (ADR-20261223120000 §2), per customer,
// UTC day, kind and feature. Counting never waits for the store. The counts
// inform the owner and are not billing: a crash loses up to one interval,
// and a write whose answer was lost counts twice.
type TenantRefusals struct {
	store TenantRefusalStore
	log   *slog.Logger
	now   func() time.Time
	max   int

	mu      sync.Mutex
	counts  map[tenantRefusalKey]tenantRefusalCount
	dropped int64

	// flushMu keeps one write at a time.
	flushMu sync.Mutex
}

type tenantRefusalKey struct {
	accountID, tenantID, kind, feature string
	day                                time.Time
}

type tenantRefusalCount struct {
	refusals int64
	last     time.Time
}

// NewTenantRefusals counts into store.
func NewTenantRefusals(store TenantRefusalStore, log *slog.Logger) *TenantRefusals {
	if log == nil {
		log = slog.Default()
	}
	return &TenantRefusals{store: store, log: log, now: time.Now, max: api.PlatformTenantRefusalBufferMax,
		counts: map[tenantRefusalKey]tenantRefusalCount{}}
}

// record counts one refusal; feature is empty unless kind is a feature
// refusal. A nil receiver counts nothing.
func (t *TenantRefusals) record(accountID, tenantID, kind, feature string) {
	if t == nil || accountID == "" || tenantID == "" {
		return
	}
	now := t.now().UTC()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.addLocked(tenantRefusalKey{accountID: accountID, tenantID: tenantID, kind: kind, feature: feature,
		day: now.Truncate(24 * time.Hour)}, tenantRefusalCount{refusals: 1, last: now})
}

func (t *TenantRefusals) addLocked(key tenantRefusalKey, add tenantRefusalCount) {
	cur, ok := t.counts[key]
	if !ok && len(t.counts) >= t.max {
		t.dropped += add.refusals
		return
	}
	cur.refusals += add.refusals
	if add.last.After(cur.last) {
		cur.last = add.last
	}
	t.counts[key] = cur
}

// Flush writes what was counted since the last one. A failed write goes
// back into the buffer.
func (t *TenantRefusals) Flush(ctx context.Context) error {
	t.flushMu.Lock()
	defer t.flushMu.Unlock()
	t.mu.Lock()
	batch, dropped := t.counts, t.dropped
	t.counts, t.dropped = map[tenantRefusalKey]tenantRefusalCount{}, 0
	t.mu.Unlock()
	if dropped > 0 {
		t.log.Warn("customer refusals not counted: buffer full", "refusals", dropped)
	}
	if len(batch) == 0 {
		return nil
	}
	rows := make([]state.PlatformTenantRefusal, 0, len(batch))
	for key, c := range batch {
		rows = append(rows, state.PlatformTenantRefusal{AccountID: key.accountID, TenantID: key.tenantID, Day: key.day,
			Kind: key.kind, Feature: key.feature, Refusals: c.refusals, LastRefusedAt: c.last})
	}
	writeCtx, cancel := context.WithTimeout(ctx, api.PlatformTenantRefusalFlushTimeout)
	defer cancel()
	err := t.store.AddPlatformTenantRefusals(writeCtx, rows)
	if err != nil {
		t.mu.Lock()
		for key, c := range batch {
			t.addLocked(key, c)
		}
		t.mu.Unlock()
	}
	return err
}

// Run flushes every api.PlatformTenantRefusalFlushInterval until ctx ends.
// The caller flushes once more after the last request.
func (t *TenantRefusals) Run(ctx context.Context) {
	ticker := time.NewTicker(api.PlatformTenantRefusalFlushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := t.Flush(ctx); err != nil && ctx.Err() == nil {
				t.log.Warn("customer refusals not written; retrying", "err", err)
			}
		}
	}
}

// WithTenantRefusals counts refusals of platform tenants into t.
func (h *Handler) WithTenantRefusals(t *TenantRefusals) *Handler {
	h.tenantRefusals = t
	return h
}
