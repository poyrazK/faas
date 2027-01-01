package agentproxy

// adr: 20261117185346 amendment 2026-12-29 — a hand-off (ADR-1736) moves the
// proxy to a new release without cutting agent connections. The successor
// takes the registrations from its predecessor over a unix socket in the
// unit's private runtime directory: they carry customer credentials, which
// live only in memory, so they never go through a file. The predecessor keeps
// the socket open while it drains, and the successor tells it about every
// broker that changes, so a connection the predecessor still carries does not
// go on using a removed value.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"syscall"
	"time"
)

// ErrRestarting is a registration the proxy did not take because another
// generation is taking over: the same request works again in a moment.
var ErrRestarting = errors.New("the agent proxy is handing over to its next generation")

// Restarting reports whether err is a registration call that a restarting
// proxy did not answer, so it is worth making again.
func Restarting(err error) bool {
	return errors.Is(err, ErrRestarting) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// movingError is a change refused while a hand-off is under way; until
// closes when it ends.
type movingError struct{ until <-chan struct{} }

func (*movingError) Error() string { return ErrRestarting.Error() }

func (*movingError) Unwrap() error { return ErrRestarting }

// movingLocked refuses changes during and after a hand-off. Caller holds r.mu.
func (r *Registry) movingLocked() error {
	if r.handedOff {
		return ErrRestarting
	}
	if r.frozen != nil {
		return &movingError{until: r.frozen}
	}
	return nil
}

// Freeze holds registration changes back so the successor's copy stays
// complete. thaw ends it: after a hand-off, held and later changes answer
// ErrRestarting and go to the successor; after a failed one they proceed.
func (r *Registry) Freeze() (thaw func(handedOff bool)) {
	ch := make(chan struct{})
	r.mu.Lock()
	r.frozen = ch
	r.mu.Unlock()
	return func(handedOff bool) {
		r.mu.Lock()
		r.frozen, r.handedOff = nil, handedOff
		r.mu.Unlock()
		close(ch)
	}
}

// settled runs change, waiting out a hand-off that is under way.
func settled(ctx context.Context, change func() error) error {
	for {
		err := change()
		var moving *movingError
		if !errors.As(err, &moving) {
			return err
		}
		select {
		case <-moving.until:
		case <-ctx.Done():
			return err
		}
	}
}

// handoffRegistration is one registration on its way to the successor.
type handoffRegistration struct {
	Addr      netip.Addr  `json:"addr"`
	AccountID string      `json:"account_id"`
	SandboxID string      `json:"sandbox_id"`
	Expires   time.Time   `json:"expires"`
	Upstream  *Upstream   `json:"upstream,omitempty"`
	Broker    *BrokerSpec `json:"broker,omitempty"`
	Egress    netip.Addr  `json:"egress"`
	Edge      EdgeRoute   `json:"edge,omitzero"`
	OpenWeb   bool        `json:"open_web,omitempty"`
}

// brokerChange is the body of PUT /brokers/{addr}; no broker is none.
type brokerChange struct {
	Broker *BrokerSpec `json:"broker,omitempty"`
	// OpenWeb is Registration.OpenWeb: its end cuts what fell back to IPv4.
	OpenWeb bool `json:"open_web,omitempty"`
}

func (r *Registry) handoffState() []handoffRegistration {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	out := make([]handoffRegistration, 0, len(r.regs))
	for _, reg := range r.regs {
		if now.Before(reg.Expires) {
			out = append(out, handoffRegistration{Addr: reg.Addr, AccountID: reg.AccountID, SandboxID: reg.SandboxID,
				Expires: reg.Expires, Upstream: reg.Upstream, Broker: reg.Broker.source(), Egress: reg.Egress, Edge: reg.Edge,
				OpenWeb: reg.OpenWeb})
		}
	}
	return out
}

// adopt stores a predecessor's registrations. One this release cannot take
// is left out: its VM is refused until vmmd registers it again.
func (r *Registry) adopt(state []handoffRegistration) (adopted int) {
	for _, h := range state {
		node, ok := r.slices.nodeOf(h.Addr)
		if !ok || h.Addr == node {
			continue
		}
		var broker *Broker
		if h.Broker != nil {
			var err error
			if broker, err = NewBroker(*h.Broker, r.now); err != nil {
				continue
			}
		}
		r.mu.Lock()
		r.regs[h.Addr] = Registration{Addr: h.Addr, Node: node, AccountID: h.AccountID, SandboxID: h.SandboxID, Expires: h.Expires,
			Upstream: h.Upstream, Broker: broker, Egress: h.Egress, Edge: h.Edge, OpenWeb: h.OpenWeb}
		r.mu.Unlock()
		adopted++
	}
	return adopted
}

// brokerChanged applies a change the successor registered to this
// generation's open connections. A spec it cannot read cuts them all.
func (r *Registry) brokerChanged(addr netip.Addr, change brokerChange) {
	var broker *Broker
	var err error
	if change.Broker != nil {
		broker, err = NewBroker(*change.Broker, r.now)
	}
	r.mu.Lock()
	stale := r.staleConns(addr, broker, change.OpenWeb)
	if err != nil {
		stale = stale[:0]
		for c := range r.conns[addr] {
			stale = append(stale, c)
		}
		delete(r.regs, addr)
	} else if reg, ok := r.regs[addr]; ok {
		reg.Broker, reg.OpenWeb = broker, change.OpenWeb
		r.regs[addr] = reg
	}
	r.mu.Unlock()
	for _, c := range stale {
		c.cut()
	}
}

// ServeHandoff serves reg to a successor on the unix socket path until stop.
func ServeHandoff(path string, reg *Registry) (stop func(), err error) {
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("agent proxy hand-off socket: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("agent proxy hand-off socket: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /registrations", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(reg.handoffState())
	})
	mux.HandleFunc("PUT /brokers/{addr}", func(w http.ResponseWriter, r *http.Request) {
		addr, err := netip.ParseAddr(r.PathValue("addr"))
		var body brokerChange
		if err == nil {
			err = json.NewDecoder(http.MaxBytesReader(w, r.Body, registrationBodyMax)).Decode(&body)
		}
		if err != nil {
			http.Error(w, "body must be a broker change", http.StatusBadRequest)
			return
		}
		reg.brokerChanged(addr, body)
		w.WriteHeader(http.StatusNoContent)
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	return func() { _ = srv.Close() }, nil
}

// handoffCallTimeout bounds one call to the predecessor.
const handoffCallTimeout = 5 * time.Second

// TakeHandoff loads the registrations of the predecessor serving path into
// reg, and passes on every broker that changes afterwards until the
// predecessor is gone. Call it before reg serves.
func TakeHandoff(ctx context.Context, path string, reg *Registry, log *slog.Logger) (adopted, offered int, err error) {
	hc := &http.Client{Timeout: handoffCallTimeout, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		}}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://predecessor/registrations", nil)
	if err != nil {
		return 0, 0, fmt.Errorf("agent proxy hand-off: %w", err)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, 0, fmt.Errorf("agent proxy hand-off: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var state []handoffRegistration
	if resp.StatusCode != http.StatusOK {
		return 0, 0, fmt.Errorf("agent proxy hand-off: predecessor answered %s", resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(&state); err != nil {
		return 0, 0, fmt.Errorf("agent proxy hand-off: read registrations: %w", err)
	}
	//nolint:contextcheck // later broker changes outlive the startup ctx; sendBrokerChange sets its own deadline.
	reg.onBrokerChange = func(addr netip.Addr, change brokerChange) {
		err := sendBrokerChange(hc, addr, change)
		if err != nil && !errors.Is(err, syscall.ECONNREFUSED) && !errors.Is(err, os.ErrNotExist) {
			log.Warn("agentproxyd: the draining generation did not confirm a broker change", "addr", addr.String(), "err", err)
		}
	}
	return reg.adopt(state), len(state), nil
}

func sendBrokerChange(hc *http.Client, addr netip.Addr, change brokerChange) error {
	body, err := json.Marshal(change)
	if err != nil {
		return fmt.Errorf("encode broker change: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), handoffCallTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, "http://predecessor/brokers/"+addr.String(), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("broker change: %w", err)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("broker change: %w", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("broker change: predecessor answered %s", resp.Status)
	}
	return nil
}
