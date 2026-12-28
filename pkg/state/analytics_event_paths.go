package state

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type AnalyticsEventPathsQuery struct {
	EnvironmentID, Event string
	From, Until          time.Time
	Window               time.Duration
	AnchorLimit, Steps   int
	Accounts             bool
	Prefix               []string
	Terminal             bool
	After                string
	PageLimit            int
}

type AnalyticsEventPathGroup struct {
	Events   []string
	Accounts int64
}

type AnalyticsEventPathAccount struct {
	CustomerID string
	StartedAt  time.Time
	Events     []string
}

type AnalyticsEventPathsResult struct {
	Anchors, OpenWindows, Matched int64
	Groups                        []AnalyticsEventPathGroup
	Accounts                      []AnalyticsEventPathAccount
}

type AnalyticsEventPathStore interface {
	AnalyticsEventPaths(context.Context, AnalyticsEventPathsQuery) (AnalyticsEventPathsResult, error)
}

func (s *PgStore) AnalyticsEventPaths(ctx context.Context, q AnalyticsEventPathsQuery) (AnalyticsEventPathsResult, error) {
	prefix := q.Prefix
	if prefix == nil {
		prefix = []string{}
	}
	rows, err := sqlc.New().AnalyticsEventPaths(ctx, s.pool, sqlc.AnalyticsEventPathsParams{
		EnvironmentID: uuidToPgtype(q.EnvironmentID), Event: q.Event, RangeFrom: pgTimestamptzUTC(q.From),
		RangeUntil: pgTimestamptzUTC(q.Until), WindowSeconds: q.Window.Seconds(), AnchorLimit: int32(q.AnchorLimit),
		StepLimit: int32(q.Steps), AccountPage: q.Accounts, Prefix: prefix, Terminal: q.Terminal,
		AfterID: uuidToPgtype(q.After), PageLimit: int32(q.PageLimit),
	})
	if err != nil {
		return AnalyticsEventPathsResult{}, fmt.Errorf("analytics event paths: %w", err)
	}
	out := AnalyticsEventPathsResult{}
	for _, row := range rows {
		out.Anchors, out.OpenWindows, out.Matched = row.Anchors, row.OpenWindows, row.MatchedAccounts
		if row.CustomerID.Valid {
			out.Accounts = append(out.Accounts, AnalyticsEventPathAccount{
				CustomerID: pgUUIDString(row.CustomerID), StartedAt: row.StartedAt.Time.UTC(), Events: row.Events,
			})
		} else if row.Accounts > 0 {
			out.Groups = append(out.Groups, AnalyticsEventPathGroup{Events: row.Events, Accounts: row.Accounts})
		}
	}
	return out, nil
}

func compareMemPathEvents(a, b memAnalyticsEvent) int {
	if c := a.at.Compare(b.at); c != 0 {
		return c
	}
	return cmp.Compare(a.id, b.id)
}

func (m *MemStore) AnalyticsEventPaths(_ context.Context, q AnalyticsEventPathsQuery) (AnalyticsEventPathsResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	events := m.flagEventsLocked().analytics
	anchors := make(map[string]memAnalyticsEvent)
	match := AnalyticsMatch{EnvironmentID: q.EnvironmentID, Name: q.Event, From: q.From, Until: q.Until}
	for _, event := range events {
		if event.customerID == "" || !event.matches(match, false) {
			continue
		}
		anchor, found := anchors[event.customerID]
		if !found || compareMemPathEvents(event, anchor) < 0 {
			anchors[event.customerID] = event
		}
	}
	out := AnalyticsEventPathsResult{Anchors: int64(len(anchors))}
	if len(anchors) >= q.AnchorLimit {
		return out, nil
	}
	for id, anchor := range anchors {
		if anchor.at.Add(q.Window).After(q.Until) {
			delete(anchors, id)
			out.OpenWindows++
		}
	}
	following := make(map[string][]memAnalyticsEvent)
	for _, event := range events {
		anchor, ok := anchors[event.customerID]
		if !ok || event.environmentID != q.EnvironmentID || compareMemPathEvents(event, anchor) <= 0 || !event.at.Before(anchor.at.Add(q.Window)) {
			continue
		}
		sequence := following[event.customerID]
		index, _ := slices.BinarySearchFunc(sequence, event, compareMemPathEvents)
		if index < q.Steps {
			if len(sequence) == q.Steps {
				sequence = sequence[:q.Steps-1]
			}
			following[event.customerID] = slices.Insert(sequence, index, event)
		}
	}
	groups := make(map[string]AnalyticsEventPathGroup)
	for _, id := range slices.Sorted(maps.Keys(anchors)) {
		names := make([]string, 0, len(following[id]))
		for _, event := range following[id] {
			names = append(names, event.name)
		}
		if q.Accounts {
			if !slices.Equal(names[:min(len(names), len(q.Prefix))], q.Prefix) || q.Terminal && len(names) != len(q.Prefix) {
				continue
			}
			out.Matched++
			if id > q.After && len(out.Accounts) < q.PageLimit {
				out.Accounts = append(out.Accounts, AnalyticsEventPathAccount{CustomerID: id, StartedAt: anchors[id].at.UTC(), Events: names})
			}
		} else {
			key := strings.Join(names, "\x00")
			group := groups[key]
			group.Events = names
			group.Accounts++
			groups[key] = group
		}
	}
	out.Groups = slices.Collect(maps.Values(groups))
	return out, nil
}
