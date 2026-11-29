package state

import (
	"context"
	"fmt"
	"sort"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// AppBlockedEgressStore summarises one app's blocked egress attempts by
// destination (GET /v1/apps/{slug}/egress/blocked). PgStore and MemStore
// implement it; callers type-assert.
type AppBlockedEgressStore interface {
	// SummarizeAppBlockedEgress groups the app's blocked rows in
	// [Since, Until) by address, port and protocol, most recently blocked
	// first, at most RowLimit groups. Every row carries the number of
	// groups before the limit.
	SummarizeAppBlockedEgress(ctx context.Context, arg sqlc.SummarizeAppBlockedEgressParams) ([]sqlc.SummarizeAppBlockedEgressRow, error)
}

var (
	_ AppBlockedEgressStore = (*PgStore)(nil)
	_ AppBlockedEgressStore = (*MemStore)(nil)
)

// SummarizeAppBlockedEgress implements AppBlockedEgressStore.
func (s *PgStore) SummarizeAppBlockedEgress(ctx context.Context, arg sqlc.SummarizeAppBlockedEgressParams) ([]sqlc.SummarizeAppBlockedEgressRow, error) {
	rows, err := sqlc.New().SummarizeAppBlockedEgress(ctx, s.pool, arg)
	if err != nil {
		return nil, fmt.Errorf("state: summarize app blocked egress: %w", mapErr(err))
	}
	return rows, nil
}

// SummarizeAppBlockedEgress implements AppBlockedEgressStore.
func (m *MemStore) SummarizeAppBlockedEgress(_ context.Context, arg sqlc.SummarizeAppBlockedEgressParams) ([]sqlc.SummarizeAppBlockedEgressRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	type key struct {
		ip    string
		port  uint16
		proto string
	}
	groups := map[key]*sqlc.SummarizeAppBlockedEgressRow{}
	for _, r := range m.egressFlows {
		if !r.Blocked || r.AccountID != arg.AccountID || r.AppID != arg.AppID ||
			r.ObservedAt.Before(arg.Since.Time) || !r.ObservedAt.Before(arg.Until.Time) {
			continue
		}
		k := key{r.RemoteIP.String(), r.RemotePort, r.protocolOrTCP()}
		g := groups[k]
		if g == nil {
			g = &sqlc.SummarizeAppBlockedEgressRow{RemoteIp: k.ip, RemotePort: int32(k.port), Protocol: k.proto,
				FirstSeen: pgtype.Timestamptz{Time: r.ObservedAt, Valid: true}, LastSeen: pgtype.Timestamptz{Time: r.ObservedAt, Valid: true}}
			groups[k] = g
		}
		g.Attempts++
		if r.ObservedAt.Before(g.FirstSeen.Time) {
			g.FirstSeen.Time = r.ObservedAt
		}
		if r.ObservedAt.After(g.LastSeen.Time) {
			g.LastSeen.Time = r.ObservedAt
		}
	}
	out := make([]sqlc.SummarizeAppBlockedEgressRow, 0, len(groups))
	for _, g := range groups {
		g.TotalDestinations = int64(len(groups))
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if !a.LastSeen.Time.Equal(b.LastSeen.Time) {
			return a.LastSeen.Time.After(b.LastSeen.Time)
		}
		if a.RemoteIp != b.RemoteIp {
			return a.RemoteIp < b.RemoteIp
		}
		return a.RemotePort < b.RemotePort
	})
	if arg.RowLimit > 0 && len(out) > int(arg.RowLimit) {
		out = out[:arg.RowLimit]
	}
	return out, nil
}
