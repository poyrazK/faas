package agents

// A sandbox session's traffic log (ADR-20261228185458 §4): its connections
// by minute, host and port, and each connection or lookup it was refused.

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SandboxTrafficGroup is a session's connections of one minute to one host
// and port with one result. Host is empty for what is counted without a name.
type SandboxTrafficGroup struct {
	Minute                          time.Time
	Host                            string
	Port                            int
	Protocol                        string
	Result                          string
	Connections, BytesUp, BytesDown int64
	// Addresses are some of the named host's addresses the session reached.
	Addresses []string
	// notAllowed are the refusals among Connections that alerts count.
	notAllowed int64
}

// SandboxTrafficRefusal is one refused connection or lookup. Port is 0 for a
// lookup. ID orders a session's refusals.
type SandboxTrafficRefusal struct {
	ID     int64
	At     time.Time
	Host   string
	Port   int
	Reason string
	// Protocol is tcp or udp, or empty for a lookup.
	Protocol string
}

// SandboxTrafficReport is what a node collected since its last report.
type SandboxTrafficReport struct {
	Groups   []SandboxTrafficGroup
	Refusals []SandboxTrafficRefusal
	// RefusalsDropped counts refusals the node left out of Refusals.
	RefusalsDropped int64
}

// SandboxTrafficCursor is the last row of the page before.
type SandboxTrafficCursor struct {
	Minute   time.Time
	Host     string
	Port     int
	Protocol string
	Result   string
}

var (
	sandboxTrafficResults = map[string]bool{api.SandboxTrafficAllowed: true, api.SandboxTrafficFailed: true}
	sandboxTrafficReasons = map[string]bool{"policy": true, "budget": true, "platform": true, "no_hostname": true,
		"connection_limit": true, "request_rule": true}
	sandboxRefusalProtocols = map[string]bool{"": true, "tcp": true, "udp": true}
)

type trafficKey struct {
	minute                 int64
	host, protocol, result string
	port                   int
}

// RecordSandboxTraffic adds a report to a session's log while this replica
// holds its lease. It drops malformed entries. Groups past a minute's
// SandboxTrafficHostsPerMinute join one without a host or port. Refusals past the session's
// SandboxTrafficRefusalsMax are counted in their minute instead of listed.
func (s *Store) RecordSandboxTraffic(ctx context.Context, id, token string, plan api.Plan, r SandboxTrafficReport, now time.Time) (err error) {
	if !plan.Valid() {
		return nil
	}
	days := int32(api.SandboxTrafficRetentionDays[plan.PlanIndex()]) //nolint:gosec // G115: a small table value.
	oldest := now.Add(-time.Duration(days) * 24 * time.Hour)
	inRange := func(at time.Time) bool { return at.After(oldest) && at.Before(now.Add(10*time.Minute)) }

	refusals := sqlc.AddSandboxTrafficRefusalsParams{SessionID: id, LeaseToken: token, RetentionDays: days}
	refused := map[time.Time]SandboxTrafficGroup{}
	overflow := func(at time.Time, n, notAllowed int64) {
		minute := at.UTC().Truncate(time.Minute)
		g := refused[minute]
		g.Connections, g.notAllowed = g.Connections+n, g.notAllowed+notAllowed
		refused[minute] = g
	}
	if len(r.Refusals) > 0 {
		have, err := s.q.CountSandboxTrafficRefusals(ctx, s.pool, id)
		if err != nil {
			return fmt.Errorf("record session traffic: %w", err)
		}
		for _, e := range r.Refusals {
			if !validPort(e.Port) || !sandboxTrafficReasons[e.Reason] || !sandboxRefusalProtocols[e.Protocol] || !inRange(e.At) {
				continue
			}
			if int(have)+len(refusals.Hosts) >= api.SandboxTrafficRefusalsMax {
				var notAllowed int64
				if slices.Contains(api.SandboxRefusalAlertReasons, e.Reason) {
					notAllowed = 1
				}
				overflow(e.At, 1, notAllowed)
				continue
			}
			refusals.RefusedAt = append(refusals.RefusedAt, pgtype.Timestamptz{Time: e.At, Valid: true})
			refusals.Hosts, refusals.Reasons = append(refusals.Hosts, api.SandboxTrafficHost(e.Host)), append(refusals.Reasons, e.Reason)
			refusals.Protocols = append(refusals.Protocols, e.Protocol)
			refusals.Ports = append(refusals.Ports, int32(e.Port)) //nolint:gosec // G115: checked above.
		}
	}
	if r.RefusalsDropped > 0 {
		// The node does not say why, so alerts leave them out.
		overflow(now, r.RefusalsDropped, 0)
	}

	if len(refusals.Hosts) > 0 || len(refused) > 0 {
		// After the rows below are in, so the count holds this report's.
		defer func() {
			if err == nil {
				err = s.alertRefusals(ctx, id, token, now)
			}
		}()
	}

	groups := make(trafficGroups, len(r.Groups))
	for _, g := range r.Groups {
		g.Minute = g.Minute.UTC().Truncate(time.Minute)
		if !validPort(g.Port) || (g.Protocol != "tcp" && g.Protocol != "udp") || !sandboxTrafficResults[g.Result] ||
			g.Connections < 0 || g.BytesUp < 0 || g.BytesDown < 0 || !inRange(g.Minute) {
			continue
		}
		if g.Host = api.SandboxTrafficHost(g.Host); g.Host == "" {
			g.Port, g.Addresses = 0, nil
		}
		g.Addresses = validAddresses(g.Addresses)
		groups.add(g)
	}
	groups, err = s.capTraffic(ctx, id, groups)
	if err != nil {
		return fmt.Errorf("record session traffic: %w", err)
	}
	for minute, g := range refused {
		g.Minute, g.Protocol, g.Result = minute, "tcp", api.SandboxTrafficRefused
		groups.add(g)
	}
	if len(refusals.Hosts) > 0 {
		if _, err := s.q.AddSandboxTrafficRefusals(ctx, s.pool, refusals); err != nil {
			return fmt.Errorf("record session refusals: %w", err)
		}
	}
	if len(groups) == 0 {
		return nil
	}
	p := sqlc.AddSandboxTrafficParams{SessionID: id, LeaseToken: token, RetentionDays: days,
		MaxAddresses: int32(api.SandboxTrafficAddressesMax)} //nolint:gosec // G115: a small limit.
	for _, g := range groups {
		p.Minutes = append(p.Minutes, pgtype.Timestamptz{Time: g.Minute, Valid: true})
		p.Hosts, p.Protocols, p.Results = append(p.Hosts, g.Host), append(p.Protocols, g.Protocol), append(p.Results, g.Result)
		p.Ports = append(p.Ports, int32(g.Port)) //nolint:gosec // G115: checked above.
		p.Connections, p.NotAllowed = append(p.Connections, g.Connections), append(p.NotAllowed, g.notAllowed)
		p.BytesUp, p.BytesDown = append(p.BytesUp, g.BytesUp), append(p.BytesDown, g.BytesDown)
		p.Addresses = append(p.Addresses, strings.Join(g.Addresses, ","))
	}
	if _, err := s.q.AddSandboxTraffic(ctx, s.pool, p); err != nil {
		return fmt.Errorf("record session traffic: %w", err)
	}
	return nil
}

// trafficGroups holds one group for each key.
type trafficGroups map[trafficKey]*SandboxTrafficGroup

func (t trafficGroups) add(g SandboxTrafficGroup) {
	k := trafficKey{minute: g.Minute.Unix(), host: g.Host, port: g.Port, protocol: g.Protocol, result: g.Result}
	have := t[k]
	if have == nil {
		t[k] = &g
		return
	}
	have.Connections, have.BytesUp, have.BytesDown = have.Connections+g.Connections, have.BytesUp+g.BytesUp, have.BytesDown+g.BytesDown
	have.notAllowed += g.notAllowed
	have.Addresses = validAddresses(slices.Concat(have.Addresses, g.Addresses))
}

// capTraffic joins the groups past each minute's cap, counting those the
// session already has. The gateway and the node's firewall count apart, and
// reports of one minute can overlap, so only here is the cap a total.
func (s *Store) capTraffic(ctx context.Context, id string, groups trafficGroups) (trafficGroups, error) {
	var minutes []pgtype.Timestamptz
	seen := map[int64]bool{}
	for k, g := range groups {
		if k.host != "" && !seen[k.minute] {
			seen[k.minute] = true
			minutes = append(minutes, pgtype.Timestamptz{Time: g.Minute, Valid: true})
		}
	}
	if len(minutes) == 0 {
		return groups, nil
	}
	rows, err := s.q.SandboxTrafficKeys(ctx, s.pool, sqlc.SandboxTrafficKeysParams{SessionID: id, Minutes: minutes})
	if err != nil {
		return nil, err
	}
	kept, perMinute := map[trafficKey]bool{}, map[int64]int{}
	for _, r := range rows {
		minute := r.Minute.Time.Unix()
		kept[trafficKey{minute: minute, host: r.Host, port: int(r.Port), protocol: r.Protocol, result: r.Result}] = true
		perMinute[minute]++
	}
	keys := slices.SortedFunc(maps.Keys(groups), func(a, b trafficKey) int {
		return cmp.Or(cmp.Compare(a.minute, b.minute), cmp.Compare(a.host, b.host), cmp.Compare(a.port, b.port),
			cmp.Compare(a.protocol, b.protocol), cmp.Compare(a.result, b.result))
	})
	out := make(trafficGroups, len(groups))
	for _, k := range keys {
		g := *groups[k]
		if k.host != "" && !kept[k] {
			if perMinute[k.minute] >= api.SandboxTrafficHostsPerMinute {
				g.Host, g.Port, g.Addresses = "", 0, nil
			} else {
				perMinute[k.minute]++
			}
		}
		out.add(g)
	}
	return out, nil
}

// validAddresses are the distinct addresses among a, up to the cap.
func validAddresses(a []string) []string {
	var out []string
	for _, s := range a {
		if _, err := netip.ParseAddr(s); err == nil && !strings.ContainsAny(s, "%,") && len(out) < api.SandboxTrafficAddressesMax && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func validPort(p int) bool { return p >= 0 && p <= 65535 }

// SandboxTraffic returns a page of a session's traffic for its account,
// newest minute first.
func (s *Store) SandboxTraffic(ctx context.Context, accountID, id string, after *SandboxTrafficCursor, limit int) ([]SandboxTrafficGroup, error) {
	p := sqlc.ListSandboxTrafficParams{SessionID: id, AccountID: accountID, MaxRows: int32(limit)} //nolint:gosec // G115: a page size.
	if after != nil {
		p.BeforeMinute = pgtype.Timestamptz{Time: after.Minute, Valid: true}
		p.AfterHost, p.AfterProtocol, p.AfterResult = after.Host, after.Protocol, after.Result
		p.AfterPort = int32(after.Port) //nolint:gosec // G115: a port.
	}
	rows, err := s.q.ListSandboxTraffic(ctx, s.pool, p)
	if err != nil {
		return nil, fmt.Errorf("list session traffic: %w", err)
	}
	out := make([]SandboxTrafficGroup, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxTrafficGroup{Minute: r.Minute.Time, Host: r.Host, Port: int(r.Port), Protocol: r.Protocol, Result: r.Result,
			Connections: r.Connections, BytesUp: r.BytesUp, BytesDown: r.BytesDown, Addresses: r.Addresses})
	}
	return out, nil
}

// SandboxDestination is a host and port a session reached, with its totals.
type SandboxDestination struct {
	Host                            string
	Port                            int
	Protocol                        string
	Connections, BytesUp, BytesDown int64
	// Addresses are some of the named host's addresses the session reached.
	Addresses []string
}

// SandboxDestinations returns up to limit destinations a session reached,
// busiest first, for its account.
func (s *Store) SandboxDestinations(ctx context.Context, accountID, id string, limit int) ([]SandboxDestination, error) {
	rows, err := s.q.ListSandboxDestinations(ctx, s.pool, sqlc.ListSandboxDestinationsParams{SessionID: id, AccountID: accountID,
		MaxAddresses: int32(api.SandboxDestinationAddressesMax), MaxRows: int32(limit)}) //nolint:gosec // G115: a limit and a page size.
	if err != nil {
		return nil, fmt.Errorf("list session destinations: %w", err)
	}
	out := make([]SandboxDestination, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxDestination{Host: r.Host, Port: int(r.Port), Protocol: r.Protocol, Connections: r.Connections, BytesUp: r.BytesUp, BytesDown: r.BytesDown,
			Addresses: r.Addresses})
	}
	return out, nil
}

// SandboxTrafficRefusals returns a page of a session's refusals for its
// account, newest first; before is the last ID of the page before, or 0.
func (s *Store) SandboxTrafficRefusals(ctx context.Context, accountID, id string, before int64, limit int) ([]SandboxTrafficRefusal, error) {
	rows, err := s.q.ListSandboxTrafficRefusals(ctx, s.pool, sqlc.ListSandboxTrafficRefusalsParams{SessionID: id, AccountID: accountID,
		BeforeID: before, MaxRows: int32(limit)}) //nolint:gosec // G115: a page size.
	if err != nil {
		return nil, fmt.Errorf("list session refusals: %w", err)
	}
	out := make([]SandboxTrafficRefusal, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxTrafficRefusal{ID: r.ID, At: r.RefusedAt.Time, Host: r.Host, Port: int(r.Port), Protocol: r.Protocol, Reason: r.Reason})
	}
	return out, nil
}

// PruneSandboxTraffic deletes up to limit expired rows of each table of the
// traffic log and of the history of private calls, and returns how many it
// deleted.
func (s *Store) PruneSandboxTraffic(ctx context.Context, limit int) (int64, error) {
	n, err := s.q.PruneSandboxTraffic(ctx, s.pool, int32(limit)) //nolint:gosec // G115: a batch size.
	if err != nil {
		return 0, fmt.Errorf("prune session traffic: %w", err)
	}
	m, err := s.q.PruneSandboxTrafficRefusals(ctx, s.pool, int32(limit)) //nolint:gosec // G115: a batch size.
	if err != nil {
		return n, fmt.Errorf("prune session refusals: %w", err)
	}
	private, err := s.pruneSandboxPrivateCalls(ctx, int32(limit)) //nolint:gosec // G115: a batch size.
	return n + m + private, err
}
