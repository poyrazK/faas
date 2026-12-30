package state

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ADR-964 sampled edge-rule security events.

// EdgeRuleEventRetention is how long sampled events are kept.
const EdgeRuleEventRetention = 7 * 24 * time.Hour

// Outcomes of kind=waf detection events (ADR-831 amendment 5), alongside
// EdgeRuleHitMatched and EdgeRuleHitLogged.
const (
	EdgeRuleEventDetected = "detected"
	EdgeRuleEventWarned   = "warned"
	EdgeRuleEventBlocked  = "blocked"
)

// Outcomes of kind=challenge events (ADR-831 amendment 7 follow-up): the
// challenge page served, a non-browser request refused, a solution that
// earned a pass, and one that was refused.
const (
	EdgeRuleEventChallenged = "challenged"
	EdgeRuleEventRejected   = "rejected"
	EdgeRuleEventSolved     = "solved"
	EdgeRuleEventFailed     = "failed"
)

// EdgeRuleEventBoxed is a client put in a penalty box by the rule's
// rejections (ADR-20261022105846 amendment 2), recorded from the request
// that tipped it in.
const EdgeRuleEventBoxed = "boxed"

// IsEdgeRuleEventOutcome reports whether outcome is a stored event outcome.
func IsEdgeRuleEventOutcome(outcome string) bool {
	switch outcome {
	case EdgeRuleHitMatched, EdgeRuleHitLogged, EdgeRuleEventDetected, EdgeRuleEventWarned, EdgeRuleEventBlocked,
		EdgeRuleEventChallenged, EdgeRuleEventRejected, EdgeRuleEventSolved, EdgeRuleEventFailed, EdgeRuleEventBoxed:
		return true
	}
	return false
}

// EdgeRuleEvent is one sampled rule match, kind=waf detection or
// kind=challenge outcome. Outcome is EdgeRuleHitMatched, EdgeRuleHitLogged
// or one of the outcomes above; the WAF* fields are set on detections only.
// ID is assigned by the store.
type EdgeRuleEvent struct {
	ID         int64
	RuleID     string
	AppID      string
	OccurredAt time.Time
	Outcome    string
	RequestID  string
	Method     string
	Host       string
	Path       string
	ClientIP   string
	Country    string
	UserAgent  string

	WAFRuleIDs    []int
	WAFCategories []string
	WAFScore      int
	// WAFLocations name where a detection matched (ADR-831 amendment 27).
	WAFLocations []string
}

// EdgeRuleEventQuery selects an app's events newest first. RuleID, Outcome
// and RequestID filter when set; BeforeAt/BeforeID continue a page
// (exclusive).
type EdgeRuleEventQuery struct {
	AppID  string
	RuleID string
	// RuleIDs keeps only events of these rules and ExcludeRuleIDs leaves
	// these out; nil does not filter (ADR-20261202210153: the WAF review
	// reads the app's own rules apart from the emergency rules).
	RuleIDs        []string
	ExcludeRuleIDs []string
	Outcome        string
	RequestID      string
	Since          time.Time
	BeforeAt       time.Time
	BeforeID       int64
	Limit          int
}

// EdgeRuleEventStore is the ADR-964 capability; apid and gatewayd
// type-assert it.
type EdgeRuleEventStore interface {
	RecordEdgeRuleEvents(ctx context.Context, events []EdgeRuleEvent) error
	ListEdgeRuleEvents(ctx context.Context, q EdgeRuleEventQuery) ([]EdgeRuleEvent, error)
	PruneEdgeRuleEvents(ctx context.Context, before time.Time) (int64, error)
}

// EdgeRuleEventRuleLister lists the distinct rule ids of an app's events
// since a time (ADR-20261202210153: the WAF review finds the emergency
// rules, retired ones included, among them).
type EdgeRuleEventRuleLister interface {
	ListEdgeRuleEventRuleIDs(ctx context.Context, appID string, since time.Time) ([]string, error)
}

// EdgeRuleEventByRuleReader lists rules' events across the apps that served
// the requests (ADR-20261020105000 amendment 4). It reads RuleIDs, Outcome,
// Since and Limit of the query; no rule ids reads nothing.
type EdgeRuleEventByRuleReader interface {
	ListEdgeRuleEventsForRules(ctx context.Context, q EdgeRuleEventQuery) ([]EdgeRuleEvent, error)
}

var (
	_ EdgeRuleEventByRuleReader = (*PgStore)(nil)
	_ EdgeRuleEventByRuleReader = (*MemStore)(nil)

	_ EdgeRuleEventRuleLister = (*PgStore)(nil)
	_ EdgeRuleEventRuleLister = (*MemStore)(nil)
	_ EdgeRuleEventStore      = (*PgStore)(nil)
	_ EdgeRuleEventStore      = (*MemStore)(nil)
)

func (s *PgStore) RecordEdgeRuleEvents(ctx context.Context, events []EdgeRuleEvent) error {
	if len(events) == 0 {
		return nil
	}
	n := len(events)
	rules, apps, outcomes := make([]string, n), make([]string, n), make([]string, n)
	at := make([]time.Time, n)
	reqIDs, methods, hosts, paths := make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	ips, countries, agents := make([]*string, n), make([]string, n), make([]string, n)
	// Per-row arrays cannot pass through unnest (it flattens nested arrays),
	// so each row's WAF lists travel as one comma-joined string.
	// Locations may hold commas, so they travel as a JSON array each.
	wafRules, wafCategories, wafScores := make([]string, n), make([]string, n), make([]int32, n)
	wafLocations := make([]string, n)
	for i, e := range events {
		wafRules[i] = joinInts(e.WAFRuleIDs)
		wafCategories[i] = strings.Join(e.WAFCategories, ",")
		locs, err := json.Marshal(nonNilStrings(e.WAFLocations))
		if err != nil {
			return fmt.Errorf("state: record edge-rule events: %w", err)
		}
		wafLocations[i] = string(locs)
		wafScores[i] = int32(e.WAFScore)
		rules[i], apps[i], outcomes[i], at[i] = e.RuleID, e.AppID, e.Outcome, e.OccurredAt.UTC()
		reqIDs[i], methods[i], hosts[i], paths[i] = e.RequestID, e.Method, e.Host, e.Path
		countries[i], agents[i] = e.Country, e.UserAgent
		if net.ParseIP(e.ClientIP) != nil {
			ip := e.ClientIP
			ips[i] = &ip
		}
	}
	_, err := s.pool.Exec(ctx, `
		insert into edge_rule_events (rule_id, app_id, outcome, occurred_at, request_id, method, host, path, client_ip, country, user_agent,
		                              waf_rule_ids, waf_categories, waf_score, waf_match_locations)
		select r, a, o, t, q, m, h, p, ip, cc, ua, string_to_array(wr, ',')::integer[], string_to_array(wc, ','), ws,
		       array(select jsonb_array_elements_text(wl::jsonb))
		from unnest($1::uuid[], $2::uuid[], $3::text[], $4::timestamptz[], $5::text[], $6::text[], $7::text[], $8::text[], $9::inet[], $10::text[], $11::text[],
		            $12::text[], $13::text[], $14::integer[], $15::text[]) as u(r, a, o, t, q, m, h, p, ip, cc, ua, wr, wc, ws, wl)`,
		rules, apps, outcomes, at, reqIDs, methods, hosts, paths, ips, countries, agents, wafRules, wafCategories, wafScores, wafLocations)
	if err != nil {
		return fmt.Errorf("state: record edge-rule events: %w", err)
	}
	return nil
}

func (s *PgStore) ListEdgeRuleEventRuleIDs(ctx context.Context, appID string, since time.Time) ([]string, error) {
	ids, err := sqlc.New().ListEdgeRuleEventRuleIDs(ctx, s.pool, sqlc.ListEdgeRuleEventRuleIDsParams{AppID: appID, Since: pgTimestamptzUTC(since)})
	if err != nil {
		return nil, fmt.Errorf("state: list edge-rule event rule ids: %w", err)
	}
	return ids, nil
}

func (s *PgStore) ListEdgeRuleEvents(ctx context.Context, q EdgeRuleEventQuery) ([]EdgeRuleEvent, error) {
	params := sqlc.ListEdgeRuleEventsParams{
		AppID:     q.AppID,
		Since:     pgTimestamptzUTC(q.Since),
		Outcome:   pgText(q.Outcome),
		BeforeID:  q.BeforeID,
		RequestID: pgText(q.RequestID),
		RuleIds:   q.RuleIDs, // nil: no filter; empty: no rule
		RowLimit:  int32(min(max(q.Limit, 0), math.MaxInt32)),
	}
	if q.RuleID != "" {
		rule, err := parsePgUUID(q.RuleID)
		if err != nil {
			return nil, nil //nolint:nilerr // no event has a rule id that is not a UUID
		}
		params.RuleID = rule
	}
	if len(q.ExcludeRuleIDs) > 0 {
		params.ExcludeRuleIds = q.ExcludeRuleIDs
	}
	if !q.BeforeAt.IsZero() {
		params.BeforeAt = pgTimestamptzUTC(q.BeforeAt)
	}
	rows, err := sqlc.New().ListEdgeRuleEvents(ctx, s.pool, params)
	if err != nil {
		return nil, fmt.Errorf("state: list edge-rule events: %w", err)
	}
	return edgeRuleEventsFromRows(rows), nil
}

func (s *PgStore) ListEdgeRuleEventsForRules(ctx context.Context, q EdgeRuleEventQuery) ([]EdgeRuleEvent, error) {
	if len(q.RuleIDs) == 0 {
		return nil, nil
	}
	rows, err := sqlc.New().ListEdgeRuleEventsForRules(ctx, s.pool, sqlc.ListEdgeRuleEventsForRulesParams{
		RuleIds:  q.RuleIDs,
		Since:    pgTimestamptzUTC(q.Since),
		Outcome:  pgText(q.Outcome),
		RowLimit: int32(min(max(q.Limit, 0), math.MaxInt32)),
	})
	if err != nil {
		return nil, fmt.Errorf("state: list edge-rule events for rules: %w", err)
	}
	same := make([]sqlc.ListEdgeRuleEventsRow, len(rows))
	for i, r := range rows {
		same[i] = sqlc.ListEdgeRuleEventsRow(r)
	}
	return edgeRuleEventsFromRows(same), nil
}

func edgeRuleEventsFromRows(rows []sqlc.ListEdgeRuleEventsRow) []EdgeRuleEvent {
	var out []EdgeRuleEvent
	for _, r := range rows {
		e := EdgeRuleEvent{ID: r.ID, RuleID: r.RuleID, AppID: r.AppID, OccurredAt: r.OccurredAt.Time, Outcome: r.Outcome,
			RequestID: r.RequestID, Method: r.Method, Host: r.Host, Path: r.Path, ClientIP: r.ClientIp, Country: r.Country,
			UserAgent: r.UserAgent, WAFCategories: r.WafCategories, WAFScore: int(r.WafScore)}
		if len(r.WafMatchLocations) > 0 {
			e.WAFLocations = r.WafMatchLocations
		}
		for _, id := range r.WafRuleIds {
			e.WAFRuleIDs = append(e.WAFRuleIDs, int(id))
		}
		if len(e.WAFCategories) == 0 {
			e.WAFCategories = nil
		}
		out = append(out, e)
	}
	return out
}

func (s *PgStore) PruneEdgeRuleEvents(ctx context.Context, before time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx, `delete from edge_rule_events where occurred_at < $1`, before.UTC())
	if err != nil {
		return 0, fmt.Errorf("state: prune edge-rule events: %w", err)
	}
	return tag.RowsAffected(), nil
}

func (m *MemStore) RecordEdgeRuleEvents(_ context.Context, events []EdgeRuleEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range events {
		m.edgeRuleEventSeq++
		e.ID = m.edgeRuleEventSeq
		e.OccurredAt = e.OccurredAt.UTC()
		if net.ParseIP(e.ClientIP) == nil {
			e.ClientIP = ""
		}
		e.WAFRuleIDs, e.WAFCategories = slices.Clone(e.WAFRuleIDs), slices.Clone(e.WAFCategories)
		e.WAFLocations = slices.Clone(e.WAFLocations)
		m.edgeRuleEvents = append(m.edgeRuleEvents, e)
	}
	return nil
}

func edgeRuleEventBefore(e EdgeRuleEvent, at time.Time, id int64) bool {
	return e.OccurredAt.Before(at) || (e.OccurredAt.Equal(at) && e.ID < id)
}

func (m *MemStore) ListEdgeRuleEvents(_ context.Context, q EdgeRuleEventQuery) ([]EdgeRuleEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []EdgeRuleEvent
	for _, e := range m.edgeRuleEvents {
		switch {
		case e.AppID != q.AppID, e.OccurredAt.Before(q.Since),
			q.RuleID != "" && e.RuleID != q.RuleID,
			q.RuleIDs != nil && !slices.Contains(q.RuleIDs, e.RuleID),
			slices.Contains(q.ExcludeRuleIDs, e.RuleID),
			q.Outcome != "" && e.Outcome != q.Outcome,
			q.RequestID != "" && e.RequestID != q.RequestID,
			!q.BeforeAt.IsZero() && !edgeRuleEventBefore(e, q.BeforeAt.UTC(), q.BeforeID):
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return edgeRuleEventBefore(out[j], out[i].OccurredAt, out[i].ID) })
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out, nil
}

func (m *MemStore) ListEdgeRuleEventsForRules(_ context.Context, q EdgeRuleEventQuery) ([]EdgeRuleEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []EdgeRuleEvent
	for _, e := range m.edgeRuleEvents {
		if slices.Contains(q.RuleIDs, e.RuleID) && !e.OccurredAt.Before(q.Since) && (q.Outcome == "" || e.Outcome == q.Outcome) {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return edgeRuleEventBefore(out[j], out[i].OccurredAt, out[i].ID) })
	return out[:min(len(out), max(q.Limit, 0))], nil
}

func (m *MemStore) ListEdgeRuleEventRuleIDs(_ context.Context, appID string, since time.Time) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, e := range m.edgeRuleEvents {
		if e.AppID == appID && !e.OccurredAt.Before(since) && !slices.Contains(out, e.RuleID) {
			out = append(out, e.RuleID)
		}
	}
	sort.Strings(out)
	return out, nil
}

func (m *MemStore) PruneEdgeRuleEvents(_ context.Context, before time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.edgeRuleEvents[:0]
	var n int64
	for _, e := range m.edgeRuleEvents {
		if e.OccurredAt.Before(before) {
			n++
			continue
		}
		kept = append(kept, e)
	}
	m.edgeRuleEvents = kept
	return n, nil
}

// joinInts renders ids as "1,2,3" for string_to_array on the server.
func joinInts(ids []int) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.Itoa(id)
	}
	return strings.Join(parts, ",")
}
