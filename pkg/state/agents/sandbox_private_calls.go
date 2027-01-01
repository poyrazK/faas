package agents

// The history of sandbox sessions' private calls (ADR-20270101075000): what a
// session called, and what called it, by minute, peer and port, and each call
// that was refused. Rows are from the session's side: a call between two
// sessions has one in each history.

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SandboxPrivateParty is one session's side of a private call. PeerID is the
// app's or the other session's id. Peer is the name that was called: an app's
// slug, a session's name in its group or a service.connector. It is empty for
// a session that called in, which the reads name.
type SandboxPrivateParty struct {
	SandboxID, Direction, Kind, PeerID, Peer, Environment string
	Port                                                  int
}

// SandboxPrivateCallCounts are the totals of a group. BytesUp is what the
// session sent.
type SandboxPrivateCallCounts struct {
	Calls, Responses2xx, Responses3xx, Responses4xx, Responses5xx, BytesUp, BytesDown int64
}

// Add adds o to c.
func (c *SandboxPrivateCallCounts) Add(o SandboxPrivateCallCounts) {
	c.Calls, c.BytesUp, c.BytesDown = c.Calls+o.Calls, c.BytesUp+o.BytesUp, c.BytesDown+o.BytesDown
	c.Responses2xx, c.Responses3xx = c.Responses2xx+o.Responses2xx, c.Responses3xx+o.Responses3xx
	c.Responses4xx, c.Responses5xx = c.Responses4xx+o.Responses4xx, c.Responses5xx+o.Responses5xx
}

func (c SandboxPrivateCallCounts) nonNegative() bool {
	return min(c.Calls, c.Responses2xx, c.Responses3xx, c.Responses4xx, c.Responses5xx, c.BytesUp, c.BytesDown) >= 0
}

// SandboxPrivateCallKey is what calls of one minute are counted by.
type SandboxPrivateCallKey struct {
	Minute time.Time
	SandboxPrivateParty
	Result string
}

// SandboxPrivateCallGroup is a session's private calls of one minute with one
// peer, port and result. ID orders the groups of a minute.
type SandboxPrivateCallGroup struct {
	ID int64
	SandboxPrivateCallKey
	SandboxPrivateCallCounts
}

// SandboxPrivateRefusal is one refused private call, or Attempts equal ones
// that followed each other from At. ID orders refusals.
type SandboxPrivateRefusal struct {
	ID int64
	At time.Time
	SandboxPrivateParty
	Reason   string
	Attempts int64
}

// SandboxPrivateCallReport is what a gateway collected since its last report.
type SandboxPrivateCallReport struct {
	Groups   []SandboxPrivateCallGroup
	Refusals []SandboxPrivateRefusal
}

// SandboxPrivateCallCursor is the last group of the page before.
type SandboxPrivateCallCursor struct {
	Minute time.Time
	ID     int64
}

var (
	sandboxPrivateDirections = map[string]bool{api.SandboxPrivateOut: true, api.SandboxPrivateIn: true}
	sandboxPrivateKinds      = map[string]bool{api.SandboxPrivateKindApp: true, api.SandboxPrivateKindSandbox: true, api.SandboxPrivateKindConnector: true}
	sandboxPrivateResults    = map[string]bool{api.SandboxTrafficAllowed: true, api.SandboxTrafficFailed: true, api.SandboxTrafficRefused: true}
	sandboxPrivateReasons    = map[string]bool{api.SandboxPrivateNotGranted: true, api.SandboxPrivateAppRefuses: true, api.SandboxPrivateNotRunning: true,
		api.SandboxPrivateNotConnected: true, api.SandboxPrivatePort: true, api.SandboxPrivateRateLimit: true,
		api.SandboxPrivateConnectionLimit: true, api.SandboxPrivateUnavailable: true}
)

func privateText(s string, most int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= most && !strings.ContainsRune(s, 0)
}

func (p SandboxPrivateParty) valid() bool {
	return isUUID(p.SandboxID) && sandboxPrivateDirections[p.Direction] && sandboxPrivateKinds[p.Kind] && validPort(p.Port) &&
		privateText(p.PeerID, 64) && privateText(p.Peer, 253) && privateText(p.Environment, 253)
}

// Together is p for calls counted without their details. It keeps a peer whose
// access was checked: a session has few of those, and an app finds its calls by
// its id. Other names are the session's own.
func (p SandboxPrivateParty) Together() SandboxPrivateParty {
	p.Port = 0
	if p.PeerID == "" {
		p.Peer, p.Environment = "", ""
	}
	return p
}

// privateCallGroups holds one group for each key.
type privateCallGroups map[SandboxPrivateCallKey]*SandboxPrivateCallCounts

func (g privateCallGroups) add(k SandboxPrivateCallKey, c SandboxPrivateCallCounts) {
	k.Minute = k.Minute.UTC().Truncate(time.Minute)
	if g[k] == nil {
		g[k] = &SandboxPrivateCallCounts{}
	}
	g[k].Add(c)
}

// RecordSandboxPrivateCalls adds a report to the histories of its sessions. It
// drops malformed entries and sessions that are gone. A session lists its
// newest SandboxTrafficRefusalsMax refusals; older ones are counted in their
// minute instead.
func (s *Store) RecordSandboxPrivateCalls(ctx context.Context, r SandboxPrivateCallReport, now time.Time) error {
	oldest := now.AddDate(0, 0, -api.SandboxTrafficRetentionDays[api.PlanScale.PlanIndex()])
	inRange := func(at time.Time) bool { return at.After(oldest) && at.Before(now.Add(10*time.Minute)) }
	groups := privateCallGroups{}
	for _, g := range r.Groups {
		if g.valid() && sandboxPrivateResults[g.Result] && g.nonNegative() && inRange(g.Minute) {
			groups.add(g.SandboxPrivateCallKey, g.SandboxPrivateCallCounts)
		}
	}
	refusals := make([]SandboxPrivateRefusal, 0, len(r.Refusals))
	for _, e := range r.Refusals {
		if e.valid() && sandboxPrivateReasons[e.Reason] && e.Attempts > 0 && inRange(e.At) {
			refusals = append(refusals, e)
		}
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.addPrivateRefusals(ctx, tx, refusals, groups); err != nil {
			return fmt.Errorf("record refused private calls: %w", err)
		}
		if err := s.addPrivateCalls(ctx, tx, groups); err != nil {
			return fmt.Errorf("record private calls: %w", err)
		}
		return nil
	})
}

func (s *Store) addPrivateCalls(ctx context.Context, tx pgx.Tx, groups privateCallGroups) error {
	if len(groups) == 0 {
		return nil
	}
	p := sqlc.AddSandboxPrivateCallsParams{}
	p.Plans, p.RetentionDays = sandboxTrafficRetention()
	for k, c := range groups {
		p.SandboxIds, p.Minutes = append(p.SandboxIds, k.SandboxID), append(p.Minutes, pgtype.Timestamptz{Time: k.Minute, Valid: true})
		p.Directions, p.Kinds = append(p.Directions, k.Direction), append(p.Kinds, k.Kind)
		p.PeerIds, p.Peers, p.Environments = append(p.PeerIds, k.PeerID), append(p.Peers, k.Peer), append(p.Environments, k.Environment)
		p.Ports = append(p.Ports, int32(k.Port)) //nolint:gosec // G115: checked by valid.
		p.Results, p.Calls = append(p.Results, k.Result), append(p.Calls, c.Calls)
		p.Responses2xx, p.Responses3xx = append(p.Responses2xx, c.Responses2xx), append(p.Responses3xx, c.Responses3xx)
		p.Responses4xx, p.Responses5xx = append(p.Responses4xx, c.Responses4xx), append(p.Responses5xx, c.Responses5xx)
		p.BytesUp, p.BytesDown = append(p.BytesUp, c.BytesUp), append(p.BytesDown, c.BytesDown)
	}
	_, err := s.q.AddSandboxPrivateCalls(ctx, tx, p)
	return err
}

// addPrivateRefusals lists refusals and moves those that no longer fit to
// groups.
func (s *Store) addPrivateRefusals(ctx context.Context, tx pgx.Tx, refusals []SandboxPrivateRefusal, groups privateCallGroups) error {
	if len(refusals) == 0 {
		return nil
	}
	p := sqlc.AddSandboxPrivateRefusalsParams{}
	p.Plans, p.RetentionDays = sandboxTrafficRetention()
	for _, e := range refusals {
		p.SandboxIds, p.RefusedAt = append(p.SandboxIds, e.SandboxID), append(p.RefusedAt, pgtype.Timestamptz{Time: e.At, Valid: true})
		p.Directions, p.Kinds = append(p.Directions, e.Direction), append(p.Kinds, e.Kind)
		p.PeerIds, p.Peers, p.Environments = append(p.PeerIds, e.PeerID), append(p.Peers, e.Peer), append(p.Environments, e.Environment)
		p.Ports = append(p.Ports, int32(e.Port)) //nolint:gosec // G115: checked by valid.
		p.Reasons, p.Attempts = append(p.Reasons, e.Reason), append(p.Attempts, e.Attempts)
	}
	if _, err := s.q.AddSandboxPrivateRefusals(ctx, tx, p); err != nil {
		return err
	}
	gone, err := s.q.TrimSandboxPrivateRefusals(ctx, tx, sqlc.TrimSandboxPrivateRefusalsParams{SandboxIds: p.SandboxIds, Kept: int32(api.SandboxTrafficRefusalsMax)})
	if err != nil {
		return err
	}
	for _, e := range gone {
		party := SandboxPrivateParty{SandboxID: e.SandboxID, Direction: e.Direction, Kind: e.Kind, PeerID: e.PeerID, Peer: e.Peer, Environment: e.Environment}
		groups.add(SandboxPrivateCallKey{Minute: e.RefusedAt.Time, SandboxPrivateParty: party.Together(), Result: api.SandboxTrafficRefused}, SandboxPrivateCallCounts{Calls: e.Attempts})
	}
	return nil
}

// sandboxTrafficRetention is SandboxTrafficRetentionDays by plan name.
func sandboxTrafficRetention() (plans []string, days []int32) {
	for _, p := range []api.Plan{api.PlanFree, api.PlanHobby, api.PlanPro, api.PlanScale} {
		plans = append(plans, string(p))
		days = append(days, int32(api.SandboxTrafficRetentionDays[p.PlanIndex()])) //nolint:gosec // G115: a small table value.
	}
	return plans, days
}

// SandboxPrivateCalls returns a page of a session's private calls for its
// account, newest minute first.
func (s *Store) SandboxPrivateCalls(ctx context.Context, accountID, id string, after *SandboxPrivateCallCursor, limit int) ([]SandboxPrivateCallGroup, error) {
	p := sqlc.ListSandboxPrivateCallsParams{SessionID: id, AccountID: accountID, MaxRows: int32(limit)} //nolint:gosec // G115: a page size.
	if after != nil {
		p.BeforeMinute, p.BeforeID = pgtype.Timestamptz{Time: after.Minute, Valid: true}, after.ID
	}
	rows, err := s.q.ListSandboxPrivateCalls(ctx, s.pool, p)
	if err != nil {
		return nil, fmt.Errorf("list private calls: %w", err)
	}
	out := make([]SandboxPrivateCallGroup, 0, len(rows))
	for _, r := range rows {
		out = append(out, privateCallGroup(r))
	}
	return out, nil
}

// AppSandboxCalls returns a page of the private calls between an app and
// sandbox sessions, newest minute first. The caller checks who may read the
// app.
func (s *Store) AppSandboxCalls(ctx context.Context, appID string, after *SandboxPrivateCallCursor, limit int) ([]SandboxPrivateCallGroup, error) {
	p := sqlc.ListAppSandboxCallsParams{AppID: appID, MaxRows: int32(limit)} //nolint:gosec // G115: a page size.
	if after != nil {
		p.BeforeMinute, p.BeforeID = pgtype.Timestamptz{Time: after.Minute, Valid: true}, after.ID
	}
	rows, err := s.q.ListAppSandboxCalls(ctx, s.pool, p)
	if err != nil {
		return nil, fmt.Errorf("list an app's sandbox calls: %w", err)
	}
	out := make([]SandboxPrivateCallGroup, 0, len(rows))
	for _, r := range rows {
		out = append(out, privateCallGroup(sqlc.ListSandboxPrivateCallsRow(r)))
	}
	return out, nil
}

func privateCallGroup(r sqlc.ListSandboxPrivateCallsRow) SandboxPrivateCallGroup {
	peer := r.Peer
	if peer == "" {
		peer = r.Member
	}
	return SandboxPrivateCallGroup{ID: r.ID,
		SandboxPrivateCallKey: SandboxPrivateCallKey{Minute: r.Minute.Time, Result: r.Result, SandboxPrivateParty: SandboxPrivateParty{SandboxID: r.SandboxID,
			Direction: r.Direction, Kind: r.Kind, PeerID: r.PeerID, Peer: peer, Environment: r.Environment, Port: int(r.Port)}},
		SandboxPrivateCallCounts: SandboxPrivateCallCounts{Calls: r.Calls, Responses2xx: r.Responses2xx, Responses3xx: r.Responses3xx,
			Responses4xx: r.Responses4xx, Responses5xx: r.Responses5xx, BytesUp: r.BytesUp, BytesDown: r.BytesDown}}
}

// SandboxPrivateRefusals returns a page of a session's refused private calls
// for its account, newest first; before is the last ID of the page before, or
// 0.
func (s *Store) SandboxPrivateRefusals(ctx context.Context, accountID, id string, before int64, limit int) ([]SandboxPrivateRefusal, error) {
	rows, err := s.q.ListSandboxPrivateRefusals(ctx, s.pool, sqlc.ListSandboxPrivateRefusalsParams{SessionID: id, AccountID: accountID,
		BeforeID: before, MaxRows: int32(limit)}) //nolint:gosec // G115: a page size.
	if err != nil {
		return nil, fmt.Errorf("list refused private calls: %w", err)
	}
	out := make([]SandboxPrivateRefusal, 0, len(rows))
	for _, r := range rows {
		out = append(out, privateRefusal(r))
	}
	return out, nil
}

// AppSandboxRefusals returns a page of the refused private calls between an
// app and sandbox sessions, newest first. The caller checks who may read the
// app.
func (s *Store) AppSandboxRefusals(ctx context.Context, appID string, before int64, limit int) ([]SandboxPrivateRefusal, error) {
	rows, err := s.q.ListAppSandboxRefusals(ctx, s.pool, sqlc.ListAppSandboxRefusalsParams{AppID: appID, BeforeID: before, MaxRows: int32(limit)}) //nolint:gosec // G115: a page size.
	if err != nil {
		return nil, fmt.Errorf("list an app's refused sandbox calls: %w", err)
	}
	out := make([]SandboxPrivateRefusal, 0, len(rows))
	for _, r := range rows {
		out = append(out, privateRefusal(sqlc.ListSandboxPrivateRefusalsRow(r)))
	}
	return out, nil
}

func privateRefusal(r sqlc.ListSandboxPrivateRefusalsRow) SandboxPrivateRefusal {
	if r.Peer == "" {
		r.Peer = r.Member
	}
	return SandboxPrivateRefusal{ID: r.ID, At: r.RefusedAt.Time, Reason: r.Reason, Attempts: r.Attempts,
		SandboxPrivateParty: SandboxPrivateParty{SandboxID: r.SandboxID, Direction: r.Direction, Kind: r.Kind, PeerID: r.PeerID, Peer: r.Peer,
			Environment: r.Environment, Port: int(r.Port)}}
}

func (s *Store) pruneSandboxPrivateCalls(ctx context.Context, limit int32) (int64, error) {
	n, err := s.q.PruneSandboxPrivateCalls(ctx, s.pool, limit)
	if err != nil {
		return 0, fmt.Errorf("prune private calls: %w", err)
	}
	m, err := s.q.PruneSandboxPrivateRefusals(ctx, s.pool, limit)
	if err != nil {
		return n, fmt.Errorf("prune refused private calls: %w", err)
	}
	return n + m, nil
}
