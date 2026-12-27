// Package meter — the ADR-098 upstream probe.
//
// Every 30 s meterd opens a TCP connection to every declared upstream and
// writes one data_upstream_probes row: whether it opened, how long that took,
// and why not. schedd reads the rows for placement (ADR-098 §D3) and for the
// egress circuit breaker (ADR-201 §3).
//
// The probe stops at the TCP connection (ADR-20261226140000). Most of the
// kinds it covers do not speak TLS first (Postgres, Redis, MongoDB, Kafka),
// and the ones that do may use a private CA only the app trusts, so a failed
// handshake says nothing about the database. An open circuit rejects TCP
// connections, so that is what the probe measures.
//
// Hostnames come from customers and meterd runs on the control plane, so the
// dialer refuses any address that is not globally reachable, checked after
// DNS on every connection. The plaintext host reaches nothing but the dial:
// rows, logs and metrics carry host_redacted_hash (§11).

package meter

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/publicdest"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// UpstreamProbeOutcome is the closed vocabulary the probe
// classifies a single dial into. Mirrors the SQL CHECK on
// data_upstream_probes.error_class and the §12 prom label
// (`meterd_data_upstream_probes_total{outcome}`).
//
// "ok" is an opened TCP connection. The SQL vocabulary also has
// tls_handshake, which older rows carry and the probe no longer writes.
type UpstreamProbeOutcome string

const (
	UpstreamProbeOutcomeOK          UpstreamProbeOutcome = "ok"
	UpstreamProbeOutcomeTimeout     UpstreamProbeOutcome = "timeout"
	UpstreamProbeOutcomeRefused     UpstreamProbeOutcome = "refused"
	UpstreamProbeOutcomeDNS         UpstreamProbeOutcome = "dns"
	UpstreamProbeOutcomeUnreachable UpstreamProbeOutcome = "unreachable"
)

// DefaultProbeTimeout is the per-dial timeout (name lookup and
// TCP connect). 3 s is short enough that the probe loop
// completes within the 30 s UpstreamProbeInterval for
// UpstreamProbeMaxConcurrent = 64 hosts in flight.
const DefaultProbeTimeout = 3 * time.Second

// DefaultUpstreamProbeInterval is the loop cadence. Matches
// the cluster outline's "30s default" and the §12 dashboard
// panel's resolution.
const DefaultUpstreamProbeInterval = 30 * time.Second

// DefaultUpstreamProbeRetentionInterval is how often samples older than
// api.UpstreamProbeRetention are deleted.
const DefaultUpstreamProbeRetentionInterval = 1 * time.Hour

// Probe is the per-(host, region) dial driver. Constructed
// once at meterd boot; Run blocks until ctx cancels.
//
// Concurrency: Probe.Run fans out one goroutine per
// (host, region) tuple, capped at api.UpstreamProbeMaxConcurrent.
// The cap is hard-coded into a semaphore; per-tick spillover
// is logged at Debug and dropped (better to drop than to
// starve the meterd sampler's minute-tick).
type Probe struct {
	// Store is the data_upstreams + data_upstream_probes
	// writer/reader. cmd/meterd wires the PgStore at boot;
	// tests inject a stub.
	Store UpstreamProbeStore

	// Region is the meterd node's compute_nodes.region. The
	// probe writes one row per (host_redacted_hash, region)
	// pair; region defaults to "default" when the operator
	// hasn't configured compute_nodes.
	Region string

	// ProbeNode is the meterd node's compute_nodes.name.
	// Empty on single-box installs; the SQL CHECK accepts
	// NULL.
	ProbeNode string

	// Now is the clock the probe stamps SampledAt with.
	// Defaults to time.Now at boot; tests inject a stub.
	Now func() time.Time

	// Log is the slog logger the probe uses. The probe
	// NEVER logs the plaintext host (only
	// host_redacted_hash + kind + region + outcome).
	Log *slog.Logger

	// Timeout is the per-dial timeout. Default DefaultProbeTimeout.
	Timeout time.Duration

	// MaxConcurrent is the in-flight cap. Defaults to
	// api.UpstreamProbeMaxConcurrent. The semaphore is
	// enforced via a buffered channel.
	MaxConcurrent int

	// Dialer overrides the dialer in tests. Production dials
	// public addresses only (pkg/publicdest).
	Dialer func(ctx context.Context, network, addr string) (net.Conn, error)

	// enabled is a runtime kill-switch. The probe object stays wired while
	// disabled so a later feature-flag enable takes effect on the next tick.
	enabled atomic.Bool
	gateSet atomic.Bool
}

// UpstreamProbeStore is the minimal store surface the probe
// needs. *state.PgStore satisfies it; tests inject a stub.
// Methods:
//
//   - ListDistinctUpstreamHostHashes walks data_upstreams
//     and returns the deduplicated set of
//     (host_redacted_hash, kind, port) tuples — the probe
//     iterates this set on every tick.
//   - InsertDataUpstreamProbe writes one probe row per
//     (host_redacted_hash, region, kind, sampled_at).
//   - PruneDataUpstreamProbesOlderThan is the retention
//     purge (Probe.Prune).
//
// The probe uses pkg/state.DataUpstreamTarget directly so a
// type assertion in cmd/meterd is unnecessary — pgstore.go
// already returns this exact struct.
type UpstreamProbeStore interface {
	ListDistinctUpstreamHostHashes(ctx context.Context) ([]state.DataUpstreamTarget, error)
	InsertDataUpstreamProbe(ctx context.Context, arg sqlc.InsertDataUpstreamProbeParams) error
	PruneDataUpstreamProbesOlderThan(ctx context.Context, cutoff time.Time) error
}

// ProbeResult is the per-dial outcome. Probe.Run aggregates
// these into the data_upstream_probes row; the chooser bias
// (PR-D) reads the rows back via the LISTEN wake path.
type ProbeResult struct {
	HostRedactedHash string
	Kind             api.DataUpstreamKind
	Port             int
	Region           string
	ProbeNode        string
	SampledAt        time.Time
	RTTMs            *int // nil when OK=false
	OK               bool
	ErrorClass       *UpstreamProbeOutcome // nil when OK=true
}

// NewProbe builds a Probe with sane defaults. The caller
// overrides fields as needed (Region, ProbeNode, Log, etc.).
func NewProbe(store UpstreamProbeStore, region string, log *slog.Logger) *Probe {
	if log == nil {
		log = slog.Default()
	}
	p := &Probe{
		Store:         store,
		Region:        region,
		Log:           log,
		Now:           time.Now,
		Timeout:       DefaultProbeTimeout,
		MaxConcurrent: api.UpstreamProbeMaxConcurrent,
	}
	// Preserve the historical always-on behavior for callers that construct a
	// probe directly. cmd/meterd opts into the gate with SetEnabled.
	p.enabled.Store(true)
	return p
}

// SetEnabled attaches the runtime feature gate used by meterd. It is safe to
// call while Run is in progress.
func (p *Probe) SetEnabled(enabled bool) *Probe {
	if p != nil {
		p.enabled.Store(enabled)
		p.gateSet.Store(true)
	}
	return p
}

// Run probes every distinct target once, up to MaxConcurrent at a time, and
// writes one row each. It returns the rows written and the first insert error.
func (p *Probe) Run(ctx context.Context) (int, error) {
	if p != nil && p.gateSet.Load() && !p.enabled.Load() {
		return 0, nil
	}
	targets, err := p.Store.ListDistinctUpstreamHostHashes(ctx)
	if err != nil {
		return 0, fmt.Errorf("meter: upstream probe list targets: %w", err)
	}
	if len(targets) == 0 {
		return 0, nil
	}
	sem := make(chan struct{}, p.MaxConcurrent)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	var written int
	for _, tgt := range targets {
		select {
		case <-ctx.Done():
			return written, ctx.Err()
		case sem <- struct{}{}:
		}
		wg.Add(1)
		go func(t state.DataUpstreamTarget) {
			defer wg.Done()
			defer func() { <-sem }()
			result := p.ProbeOnce(ctx, t)
			if err := p.Store.InsertDataUpstreamProbe(ctx, sqlc.InsertDataUpstreamProbeParams{
				ID:               pgtype.UUID{Bytes: uuid.New(), Valid: true},
				HostRedactedHash: result.HostRedactedHash,
				Region:           result.Region,
				Kind:             string(result.Kind),
				SampledAt:        pgtype.Timestamptz{Time: result.SampledAt.UTC(), Valid: true},
				RttMs:            rttMsToPgtype(result.RTTMs),
				Ok:               result.OK,
				ErrorClass:       errorClassToPgtype(result.ErrorClass),
				ProbeNode:        pgtypeText(result.ProbeNode),
				Port:             pgtype.Int4{Int32: int32(result.Port), Valid: result.Port > 0},
			}); err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				p.Log.Debug("probe insert failed",
					"host_redacted_hash", result.HostRedactedHash[:8],
					"err", err.Error())
				return
			}
			mu.Lock()
			written++
			mu.Unlock()
		}(tgt)
	}
	wg.Wait()
	return written, firstErr
}

// Prune deletes samples past retention. Like Run it does nothing while the
// runtime gate is off.
func (p *Probe) Prune(ctx context.Context) error {
	if p.gateSet.Load() && !p.enabled.Load() {
		return nil
	}
	if err := p.Store.PruneDataUpstreamProbesOlderThan(ctx, p.Now().UTC().Add(-api.UpstreamProbeRetention)); err != nil {
		return fmt.Errorf("meter: upstream probe retention: %w", err)
	}
	return nil
}

// ProbeOnce opens and closes one TCP connection to the target. The result is
// the row data_upstream_probes gets; RTTMs is the time until it opened.
func (p *Probe) ProbeOnce(ctx context.Context, tgt state.DataUpstreamTarget) ProbeResult {
	res := ProbeResult{
		HostRedactedHash: tgt.HostRedactedHash,
		Kind:             api.DataUpstreamKind(tgt.Kind),
		Port:             tgt.Port,
		Region:           p.Region,
		ProbeNode:        p.ProbeNode,
		SampledAt:        p.Now().UTC(),
	}
	dialCtx, cancel := context.WithTimeout(ctx, p.Timeout)
	defer cancel()
	// tgt.Host is the plaintext host. It goes to the dialer and nowhere
	// else; a dial error can carry it, so only its class is kept.
	started := time.Now()
	conn, err := p.dialerOrDefault()(dialCtx, "tcp", net.JoinHostPort(tgt.Host, strconv.Itoa(tgt.Port)))
	if err != nil {
		res.ErrorClass = classifyDialError(err)
		return res
	}
	rttMs := int(time.Since(started) / time.Millisecond)
	_ = conn.Close()
	res.OK = true
	res.RTTMs = &rttMs
	return res
}

// dialerOrDefault returns the dialer the probe uses.
func (p *Probe) dialerOrDefault() func(ctx context.Context, network, addr string) (net.Conn, error) {
	if p.Dialer != nil {
		return p.Dialer
	}
	return publicdest.NewDialer().DialContext
}

// classifyDialError maps the dial / handshake error to the
// closed-vocabulary outcome. The mapping is deliberately
// conservative — anything we can't classify becomes
// "unreachable" rather than silently swallowed.
func classifyDialError(err error) *UpstreamProbeOutcome {
	if err == nil {
		return nil
	}
	msg := err.Error()
	switch {
	case isDNSError(err):
		s := UpstreamProbeOutcomeDNS
		return &s
	case isTimeoutErr(err):
		s := UpstreamProbeOutcomeTimeout
		return &s
	case isRefusedErr(err):
		s := UpstreamProbeOutcomeRefused
		return &s
	case isUnreachableErr(err, msg):
		s := UpstreamProbeOutcomeUnreachable
		return &s
	default:
		s := UpstreamProbeOutcomeUnreachable
		return &s
	}
}

// isDNSError, isTimeoutErr, etc. — minimal net.Error
// classifiers. The Go stdlib has no first-class error sentinels
// for "refused" vs "unreachable" — both surface as
// *net.OpError with a syscall.Errno, which we inspect.
func isDNSError(err error) bool {
	var dns *net.DNSError
	if errors.As(err, &dns) && !dns.IsTimeout {
		// dns.Err is the underlying error from the resolver
		// (string-typed); dns.Name is the lookup name. A
		// lookup failure has either Err set OR an empty
		// Name — both are signals.
		return dns.Err != "" || dns.Name == ""
	}
	return false
}

func isTimeoutErr(err error) bool {
	var t interface{ Timeout() bool }
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &t) && t.Timeout())
}

func isRefusedErr(err error) bool {
	var op *net.OpError
	if errors.As(err, &op) {
		var sys *net.OpError
		_ = errors.As(op.Err, &sys)
	}
	return err != nil && containsErrno(err, "refused")
}

func isUnreachableErr(err error, msg string) bool {
	return containsErrno(err, "unreachable") || containsErrno(err, "no route") || containsErrno(err, "network is unreachable") ||
		contains(msg, "unreachable")
}

func containsErrno(err error, want string) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	for {
		if s == "" {
			return false
		}
		if contains(s, want) {
			return true
		}
		// Unwrap one level if possible.
		if u, ok := err.(interface{ Unwrap() error }); ok && u != nil {
			err = u.Unwrap()
			s = err.Error()
			continue
		}
		return false
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || (len(sub) > 0 && indexOf(s, sub) >= 0))
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// rttMsToPgtype converts *int to pgtype.Int4 (NULL when nil).
func rttMsToPgtype(v *int) pgtype.Int4 {
	if v == nil {
		return pgtype.Int4{}
	}
	return pgtype.Int4{Int32: int32(*v), Valid: true}
}

// errorClassToPgtype converts *UpstreamProbeOutcome to
// pgtype.Text (NULL when nil).
func errorClassToPgtype(v *UpstreamProbeOutcome) pgtype.Text {
	if v == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: string(*v), Valid: true}
}

// pgtypeText wraps a Go string into pgtype.Text. Empty →
// NULL (matches the SQL CHECK that allows NULL when probe
// succeeded).
func pgtypeText(s string) pgtype.Text {
	if s == "" {
		return pgtype.Text{}
	}
	return pgtype.Text{String: s, Valid: true}
}
