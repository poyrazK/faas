package agents

// Exposed sandbox ports (ADR-20261027090013 §11). apid adds and removes a
// live session's ports; gatewayd-internal reads a session's route, its
// placement and ports, into a short-lived cache when it serves a preview
// host.

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Port visibilities.
const (
	SandboxPortPrivate = "private"
	SandboxPortPublic  = "public"
)

// ErrSandboxNotLive is a session that has ended or is closing.
var ErrSandboxNotLive = errors.New("agents: sandbox session is not live")

// SandboxPort is one exposed port of a session. TCPPublicPort is its public
// TCP port (ADR-20261027090013 item 17), 0 when it has none.
type SandboxPort struct {
	Port          int
	Visibility    string
	CreatedAt     time.Time
	TCPPublicPort int
	// AllowedIPs are the only client addresses the port answers, in the form
	// api.ParseSandboxAllowedIPs returns; empty is no restriction.
	AllowedIPs []string
	// Hostname is the port's chosen name on one of the account's preview
	// domains (ADR-20261225220552 §6), "" without one.
	Hostname string
}

// PortOption is a further change to a port made with its exposure.
type PortOption func(*portOptions)

type portOptions struct{ hostname *string }

// WithPortHostname gives the port a chosen name on one of the account's
// verified preview domains, replacing one it has; "" releases its name and nil
// keeps it. ErrPreviewDomainUnverified: the account holds no such verified
// domain; a *PreviewNameTakenError: another live port has the name.
func WithPortHostname(host *string) PortOption { return func(o *portOptions) { o.hostname = host } }

// PortHostname is the name opts ask for, nil to keep the port's.
func PortHostname(opts ...PortOption) *string {
	var o portOptions
	for _, set := range opts {
		set(&o)
	}
	return o.hostname
}

// ExposeSandboxPort exposes port on a live session of the account, or
// changes its visibility. max is the plan's SandboxExposedPortsMax: a
// session at it is a *LimitError. ErrNotFound: no such session;
// ErrSandboxNotLive: it has ended or is closing.
//
// A public TCP port the port holds is kept unless releaseTCP: exposing a
// port again to change its visibility (as the SDKs' expose helpers do on
// every call) must not hand its TCP address to another session. For the same
// reason a nil allowedIPs keeps the port's list; an empty one clears it
// (ADR-20261224140700 §2).
func (s *Store) ExposeSandboxPort(ctx context.Context, accountID, sandboxID string, port int, visibility string, allowedIPs *[]string, max int, releaseTCP bool, opts ...PortOption) (SandboxPort, error) {
	return s.exposePort(ctx, accountID, sandboxID, port, visibility, allowedIPs, max, 0, tcpKeep(!releaseTCP), opts)
}

// ExposeSandboxTCPPort exposes port as ExposeSandboxPort does and gives it a
// public TCP port from 50000-59999 unless it has one (ADR-20261027090013
// item 17); the TCP port is open to anyone whatever the preview's
// visibility. tcpMax is the plan's SandboxTCPPublicPortsMax: an account at
// it is a *LimitError, as is a range with no free port. Allocations from ended
// sessions and private control ports are reclaimed first. ExposeSandboxPort with releaseTCP on the
// port gives its TCP port up.
func (s *Store) ExposeSandboxTCPPort(ctx context.Context, accountID, sandboxID string, port int, visibility string, allowedIPs *[]string, max, tcpMax int, opts ...PortOption) (SandboxPort, error) {
	return s.exposePort(ctx, accountID, sandboxID, port, visibility, allowedIPs, max, tcpMax, tcpAllocate, opts)
}

// tcpIntent is what exposing a port does to its public TCP port.
type tcpIntent int

const (
	tcpRelease  tcpIntent = iota // give it up
	tcpKept                      // keep one it holds, take none
	tcpAllocate                  // keep one it holds, or take one
)

func tcpKeep(keep bool) tcpIntent {
	if keep {
		return tcpKept
	}
	return tcpRelease
}

func (s *Store) exposePort(ctx context.Context, accountID, sandboxID string, port int, visibility string, allowedIPs *[]string, max, tcpMax int, tcp tcpIntent, opts []PortOption) (SandboxPort, error) {
	if !isUUID(sandboxID) {
		return SandboxPort{}, ErrNotFound
	}
	if port < 1 || port > 65535 || (visibility != SandboxPortPrivate && visibility != SandboxPortPublic) {
		return SandboxPort{}, fmt.Errorf("expose sandbox port: invalid port %d or visibility %q", port, visibility)
	}
	var out SandboxPort
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.lockLiveSandbox(ctx, tx, accountID, sandboxID); err != nil {
			return err
		}
		others, err := s.q.CountSandboxPorts(ctx, tx, sqlc.CountSandboxPortsParams{SandboxID: sandboxID, Port: int32(port),
			LivePort: api.SandboxBrowserLivePort})
		if err != nil {
			return fmt.Errorf("count sandbox ports: %w", err)
		}
		if int(others) >= max {
			return &LimitError{Limit: "SandboxExposedPortsMax", Max: max, Observed: int(others)}
		}
		row, err := s.q.UpsertSandboxPort(ctx, tx, sqlc.UpsertSandboxPortParams{SandboxID: sandboxID, AccountID: accountID,
			Port: int32(port), Visibility: visibility, KeepTcp: tcp != tcpRelease, AllowedIps: allowedIPsParam(allowedIPs)})
		if err != nil {
			return fmt.Errorf("upsert sandbox port: %w", err)
		}
		out = SandboxPort{Port: int(row.Port), Visibility: row.Visibility, CreatedAt: row.CreatedAt.Time.UTC(), TCPPublicPort: int(row.TcpPublicPort),
			AllowedIPs: row.AllowedIps}
		if out.Hostname, err = s.setPortHostname(ctx, tx, accountID, sandboxID, port, PortHostname(opts...)); err != nil {
			return err
		}
		if tcp != tcpAllocate || out.TCPPublicPort != 0 {
			return nil
		}
		public, err := s.allocateTCPPort(ctx, tx, accountID, sandboxID, port, tcpMax)
		if err != nil {
			return err
		}
		out.TCPPublicPort = public
		return nil
	})
	return out, err
}

// allowedIPsParam is NULL, which keeps a port's list, for nil.
func allowedIPsParam(list *[]string) []string {
	if list == nil {
		return nil
	}
	return append([]string{}, *list...)
}

// allocateTCPPort gives a session's port a free public TCP port, within the
// account's tcpMax, under the allocation lock.
func (s *Store) allocateTCPPort(ctx context.Context, tx pgx.Tx, accountID, sandboxID string, port, tcpMax int) (int, error) {
	if err := s.q.LockSandboxTCPPublicPorts(ctx, tx); err != nil {
		return 0, fmt.Errorf("lock sandbox TCP ports: %w", err)
	}
	if _, err := s.q.ReclaimSandboxTCPPublicPorts(ctx, tx, sqlc.ReclaimSandboxTCPPublicPortsParams{
		DesktopPorts: api.SandboxDesktopControlPorts(), BrowserPorts: api.SandboxBrowserControlPorts(),
	}); err != nil {
		return 0, fmt.Errorf("reclaim sandbox TCP ports: %w", err)
	}
	held, err := s.q.CountAccountSandboxTCPPublicPorts(ctx, tx, sqlc.CountAccountSandboxTCPPublicPortsParams{AccountID: accountID,
		SandboxID: sandboxID, Port: int32(port)})
	if err != nil {
		return 0, fmt.Errorf("count sandbox TCP ports: %w", err)
	}
	if int(held) >= tcpMax {
		return 0, &LimitError{Limit: "SandboxTCPPublicPortsMax", Max: tcpMax, Observed: int(held)}
	}
	public, err := s.q.PickSandboxTCPPublicPort(ctx, tx)
	if errors.Is(err, pgx.ErrNoRows) {
		size := SandboxTCPPublicPortMax - SandboxTCPPublicPortMin + 1
		return 0, &LimitError{Limit: "SandboxTCPPublicPortRange", Max: size, Observed: size}
	}
	if err != nil {
		return 0, fmt.Errorf("pick sandbox TCP port: %w", err)
	}
	set, err := s.q.SetSandboxTCPPublicPort(ctx, tx, sqlc.SetSandboxTCPPublicPortParams{TcpPublicPort: public, SandboxID: sandboxID,
		Port: int32(port)})
	if err != nil {
		return 0, fmt.Errorf("set sandbox TCP port: %w", err)
	}
	return int(set.TcpPublicPort), nil
}

// The public TCP port range of sandbox ports, apart from app TCP listeners'
// 40000-49999; the migration's check repeats it.
const (
	SandboxTCPPublicPortMin = 50000
	SandboxTCPPublicPortMax = 59999
)

// SandboxTCPListener is one public TCP port gatewayd-public binds.
type SandboxTCPListener struct {
	SandboxID  string
	AccountID  string
	Port       int
	PublicPort int
}

// SandboxTCPListeners lists the public TCP ports of sessions that have not
// ended, by public port.
func (s *Store) SandboxTCPListeners(ctx context.Context) ([]SandboxTCPListener, error) {
	rows, err := s.q.ListSandboxTCPListeners(ctx, s.pool, sqlc.ListSandboxTCPListenersParams{
		DesktopPorts: api.SandboxDesktopControlPorts(), BrowserPorts: api.SandboxBrowserControlPorts(),
	})
	if err != nil {
		return nil, fmt.Errorf("list sandbox TCP listeners: %w", err)
	}
	out := make([]SandboxTCPListener, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxTCPListener{SandboxID: r.SandboxID, AccountID: r.AccountID, Port: int(r.Port), PublicPort: int(r.TcpPublicPort)})
	}
	return out, nil
}

// lockLiveSandbox holds a live session's row for the transaction.
func (s *Store) lockLiveSandbox(ctx context.Context, tx pgx.Tx, accountID, sandboxID string) error {
	_, err := s.q.LockLiveSandboxSession(ctx, tx, sqlc.LockLiveSandboxSessionParams{SessionID: sandboxID, AccountID: accountID})
	if !errors.Is(err, pgx.ErrNoRows) {
		if err != nil {
			return fmt.Errorf("lock sandbox session: %w", err)
		}
		return nil
	}
	if _, err := s.Sandbox(ctx, accountID, sandboxID); err != nil {
		return err
	}
	return ErrSandboxNotLive
}

// SandboxPorts lists a session's exposed ports. A session the account does
// not have lists none.
func (s *Store) SandboxPorts(ctx context.Context, accountID, sandboxID string) ([]SandboxPort, error) {
	if !isUUID(sandboxID) {
		return nil, nil
	}
	rows, err := s.q.ListSandboxPorts(ctx, s.pool, sqlc.ListSandboxPortsParams{SandboxID: sandboxID, AccountID: accountID,
		DesktopPorts: api.SandboxDesktopControlPorts(), BrowserPorts: api.SandboxBrowserControlPorts()})
	if err != nil {
		return nil, fmt.Errorf("list sandbox ports: %w", err)
	}
	out := make([]SandboxPort, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxPort{Port: int(r.Port), Visibility: r.Visibility, CreatedAt: r.CreatedAt.Time.UTC(), TCPPublicPort: int(r.TcpPublicPort),
			AllowedIPs: r.AllowedIps, Hostname: r.Hostname})
	}
	return out, nil
}

// UnexposeSandboxPort removes an exposed port. ErrNotFound: it is not exposed.
func (s *Store) UnexposeSandboxPort(ctx context.Context, accountID, sandboxID string, port int) error {
	if !isUUID(sandboxID) {
		return ErrNotFound
	}
	n, err := s.q.DeleteSandboxPort(ctx, s.pool, sqlc.DeleteSandboxPortParams{SandboxID: sandboxID, AccountID: accountID, Port: int32(port)})
	if err != nil {
		return fmt.Errorf("delete sandbox port: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SandboxPreviewRoute is what a gateway needs to serve a session's preview
// hosts.
type SandboxPreviewRoute struct {
	AccountID  string
	Plan       string
	State      string
	NodeID     string
	InstanceID string
	// Ports maps each exposed port to its visibility.
	Ports map[int]string
	// TCPPorts maps each port that holds a public TCP port to it.
	TCPPorts map[int]int
	// AllowedIPs are the account's and the ports' IP allowlists.
	AllowedIPs api.SandboxAllowlists
	// Domains are the account's verified preview domains.
	Domains []string
}

// PreviewRoute reads a session's route. ErrNotFound: no such session.
func (s *Store) PreviewRoute(ctx context.Context, sandboxID string) (SandboxPreviewRoute, error) {
	if !isUUID(sandboxID) {
		return SandboxPreviewRoute{}, ErrNotFound
	}
	row, err := s.q.GetSandboxPreviewRoute(ctx, s.pool, sqlc.GetSandboxPreviewRouteParams{SessionID: sandboxID,
		DesktopPorts: api.SandboxDesktopControlPorts(), BrowserPorts: api.SandboxBrowserControlPorts()})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxPreviewRoute{}, ErrNotFound
	}
	if err != nil {
		return SandboxPreviewRoute{}, fmt.Errorf("read sandbox preview route: %w", err)
	}
	r := SandboxPreviewRoute{AccountID: row.AccountID, Plan: row.Plan, State: row.State, NodeID: row.NodeID,
		InstanceID: row.InstanceID, Ports: map[int]string{}, TCPPorts: map[int]int{},
		AllowedIPs: api.SandboxAllowlists{Ports: parsePortAllowedIPs(row.PortAllowedIps)}, Domains: row.PreviewDomains}
	if len(row.AccountAllowedIps) > 0 {
		r.AllowedIPs.Account = parsePrefixes(row.AccountAllowedIps)
	}
	for _, pair := range strings.Split(row.Ports, ",") {
		p, vis, ok := strings.Cut(pair, ":")
		if n, err := strconv.Atoi(p); ok && err == nil {
			r.Ports[n] = vis
		}
	}
	for _, pair := range strings.Split(row.TcpPorts, ",") {
		p, public, ok := strings.Cut(pair, ":")
		n, err := strconv.Atoi(p)
		pub, perr := strconv.Atoi(public)
		if ok && err == nil && perr == nil {
			r.TCPPorts[n] = pub
		}
	}
	return r, nil
}

// parsePortAllowedIPs reads GetSandboxPreviewRoute's port=range range… pairs.
func parsePortAllowedIPs(pairs string) map[int][]netip.Prefix {
	out := map[int][]netip.Prefix{}
	for _, pair := range strings.Split(pairs, ",") {
		p, ranges, _ := strings.Cut(pair, "=")
		port, err := strconv.Atoi(p)
		if err != nil {
			continue
		}
		out[port] = parsePrefixes(strings.Fields(ranges))
	}
	return out
}

// parsePrefixes reads a stored allowlist; never nil. A range it cannot read
// is left out, which only narrows the list.
func parsePrefixes(ranges []string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(ranges))
	for _, r := range ranges {
		if prefix, err := netip.ParsePrefix(r); err == nil {
			out = append(out, prefix)
		}
	}
	return out
}

// SandboxPreviewPolicy reads the account's default IP allowlist of sandbox
// ports (ADR-20261224140700 §2), empty when it has none.
func (s *Store) SandboxPreviewPolicy(ctx context.Context, accountID string) ([]string, error) {
	row, err := s.q.GetSandboxPreviewPolicy(ctx, s.pool, accountID)
	if errors.Is(err, pgx.ErrNoRows) {
		return []string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read sandbox preview policy: %w", err)
	}
	return row.AllowedIps, nil
}

// PutSandboxPreviewPolicy replaces the account's default IP allowlist, in the
// form api.ParseSandboxAllowedIPs returns. The gateways check it on live
// sessions too.
func (s *Store) PutSandboxPreviewPolicy(ctx context.Context, accountID string, allowedIPs []string) ([]string, error) {
	row, err := s.q.PutSandboxPreviewPolicy(ctx, s.pool, sqlc.PutSandboxPreviewPolicyParams{AccountID: accountID,
		AllowedIps: append([]string{}, allowedIPs...)})
	if err != nil {
		return nil, fmt.Errorf("put sandbox preview policy: %w", err)
	}
	return row.AllowedIps, nil
}
