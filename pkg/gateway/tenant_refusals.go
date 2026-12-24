package gateway

import (
	"context"
	"log/slog"
	"strings"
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
// minute, kind, missing features and limit: plans start on the minute, so no
// count spans a plan or limit change. Counting never waits for the store. The counts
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
	accountID, tenantID, kind string
	features                  string // comma-joined
	limit                     int64
	minute                    time.Time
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

// record counts one refusal by limit; for a feature refusal limit is 0 and
// features is every key the request lacked. A nil receiver counts nothing.
func (t *TenantRefusals) record(accountID, tenantID, kind string, limit int64, features ...string) {
	if t == nil || accountID == "" || tenantID == "" {
		return
	}
	now := t.now().UTC()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.addLocked(tenantRefusalKey{accountID: accountID, tenantID: tenantID, kind: kind, limit: limit,
		features: strings.Join(features, ","), minute: now.Truncate(time.Minute)}, tenantRefusalCount{refusals: 1, last: now})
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
		row := state.PlatformTenantRefusal{AccountID: key.accountID, TenantID: key.tenantID, Day: key.minute.Truncate(24 * time.Hour),
			Kind: key.kind, Limit: key.limit, Refusals: c.refusals, LastRefusedAt: c.last}
		if key.features != "" {
			row.Features = strings.Split(key.features, ",")
		}
		rows = append(rows, row)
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
