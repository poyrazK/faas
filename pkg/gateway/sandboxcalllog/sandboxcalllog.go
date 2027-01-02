// Package sandboxcalllog counts sandbox sessions' private calls on a node and
// reports them to their histories (ADR-20270101075000). A lost report loses
// history, never a call.
package sandboxcalllog

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxstream"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxtcp"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	// settled is how long a TCP connection that answered nothing may still be
	// connecting: its node's dial and the guest port's.
	settled = 15 * time.Second
	// writeTimeout bounds a report, lastWriteTimeout the one at shutdown.
	writeTimeout     = 10 * time.Second
	lastWriteTimeout = 2 * time.Second
	// reportRows is the most rows one write adds to a table.
	reportRows = 1000
)

// Party is one session's side of a call.
type Party = agentstore.SandboxPrivateParty

// Recorder counts calls until its next report. A nil Recorder counts nothing.
type Recorder struct {
	// Write is agentstore.Store.RecordSandboxPrivateCalls.
	Write func(ctx context.Context, r agentstore.SandboxPrivateCallReport, now time.Time) error
	Log   *slog.Logger
	// Now is time.Now unless set.
	Now func() time.Time

	mu       sync.Mutex
	sessions map[string]*session
	open     map[*Conn]struct{}
}

// session is what one session did since the last report.
type session struct {
	groups   map[agentstore.SandboxPrivateCallKey]*agentstore.SandboxPrivateCallCounts
	refusals map[refusalKey]*agentstore.SandboxPrivateRefusal
}

type refusalKey struct {
	Party
	reason string
}

func (r *Recorder) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Recorder) session(id string) *session {
	if r.sessions == nil {
		r.sessions = map[string]*session{}
	}
	s := r.sessions[id]
	if s == nil {
		s = &session{groups: map[agentstore.SandboxPrivateCallKey]*agentstore.SandboxPrivateCallCounts{}, refusals: map[refusalKey]*agentstore.SandboxPrivateRefusal{}}
		r.sessions[id] = s
	}
	return s
}

// add counts c for p in the minute of at. A session's groups past the cap are
// counted without their port: it is the one part its own code chooses freely.
func (r *Recorder) add(p Party, result string, c agentstore.SandboxPrivateCallCounts, at time.Time) {
	if p.SandboxID == "" {
		return
	}
	s := r.session(p.SandboxID)
	k := agentstore.SandboxPrivateCallKey{Minute: at.UTC().Truncate(time.Minute), SandboxPrivateParty: p, Result: result}
	if s.groups[k] == nil && len(s.groups) >= api.SandboxPrivateCallGroupsPerReport {
		k.Port = 0
	}
	if s.groups[k] == nil {
		s.groups[k] = &agentstore.SandboxPrivateCallCounts{}
	}
	s.groups[k].Add(c)
}

// Refuse records a call that was refused for reason, for every party.
func (r *Recorder) Refuse(reason string, parties ...Party) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range parties {
		if p.SandboxID == "" {
			continue
		}
		s := r.session(p.SandboxID)
		k := refusalKey{Party: p, reason: reason}
		if e := s.refusals[k]; e != nil {
			e.Attempts++
			continue
		}
		if len(s.refusals) >= api.SandboxPrivateRefusalsPerReport {
			r.add(p.Together(), api.SandboxTrafficRefused, agentstore.SandboxPrivateCallCounts{Calls: 1}, r.now())
			continue
		}
		s.refusals[k] = &agentstore.SandboxPrivateRefusal{At: r.now(), SandboxPrivateParty: p, Reason: reason, Attempts: 1}
	}
}

// Request records an HTTP request an app was sent at began, and the status it
// answered, or 0 for none.
func (r *Recorder) Request(p Party, began time.Time, status int) {
	if r == nil {
		return
	}
	c := agentstore.SandboxPrivateCallCounts{Calls: 1}
	switch status / 100 {
	case 1, 2:
		c.Responses2xx = 1
	case 3:
		c.Responses3xx = 1
	case 4:
		c.Responses4xx = 1
	case 5:
		c.Responses5xx = 1
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.add(p, api.SandboxTrafficAllowed, c, began)
}

// Conn is a caller's connection whose bytes are counted: what is read from it
// is what the caller sent.
type Conn struct {
	net.Conn
	r             *Recorder
	read, written atomic.Int64

	// Recorder.mu guards the rest.
	parties                  []Party
	call, counted, ended     bool
	opened                   time.Time
	countedRead, countedSent int64
}

// Conn counts the bytes of conn, for nobody until Serve or Carry.
func (r *Recorder) Conn(conn net.Conn) *Conn { return &Conn{Conn: conn, r: r} }

func (c *Conn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.read.Add(int64(n))
	return n, err
}

func (c *Conn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.written.Add(int64(n))
	return n, err
}

// CloseWrite half-closes the connection, or closes one that cannot.
func (c *Conn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return c.Close()
}

// Serve counts the connection as one call of every party.
func (c *Conn) Serve(parties ...Party) { c.track(true, parties) }

// Carry counts only the connection's bytes, for p: its calls are requests.
func (c *Conn) Carry(p Party) { c.track(false, []Party{p}) }

func (c *Conn) track(call bool, parties []Party) {
	if c.r == nil {
		return
	}
	c.r.mu.Lock()
	defer c.r.mu.Unlock()
	if c.ended || slices.Equal(c.parties, parties) {
		return
	}
	c.r.collect(c, api.SandboxTrafficAllowed)
	c.parties, c.call, c.opened = parties, call, c.r.now()
	if c.r.open == nil {
		c.r.open = map[*Conn]struct{}{}
	}
	c.r.open[c] = struct{}{}
}

// End counts what is left of the connection. failed says that it did not
// reach its target.
func (c *Conn) End(failed bool) {
	if c.r == nil {
		return
	}
	c.r.mu.Lock()
	defer c.r.mu.Unlock()
	if c.ended {
		return
	}
	c.ended = true
	result := api.SandboxTrafficAllowed
	if failed && !c.counted && c.written.Load() == 0 {
		result = api.SandboxTrafficFailed
	}
	c.r.collect(c, result)
	delete(c.r.open, c)
}

// Refuse records that the connection was refused for reason, instead of
// counting it. One already counted ends as End does.
func (c *Conn) Refuse(reason string) {
	if c.r == nil {
		return
	}
	c.r.mu.Lock()
	refused := !c.counted && !c.ended
	parties := c.parties
	if refused {
		c.ended = true
		delete(c.r.open, c)
	}
	c.r.mu.Unlock()
	if !refused {
		c.End(true)
		return
	}
	c.r.Refuse(reason, parties...)
}

// Serve serves conn as one call of every party until serve, which carries it
// to a session, returns.
func (r *Recorder) Serve(conn net.Conn, serve func(net.Conn) error, parties ...Party) error {
	c := r.Conn(conn)
	c.Serve(parties...)
	err := serve(c)
	switch {
	case errors.Is(err, sandboxtcp.ErrSessionConns):
		c.Refuse(api.SandboxPrivateConnectionLimit)
	case errors.Is(err, sandboxstream.ErrNoSession): // it paused or moved since it was looked up
		c.Refuse(api.SandboxPrivateNotRunning)
	default:
		c.End(err != nil)
	}
	return err
}

// collect counts c in the minute it opened, and what it carried since the last
// time in this one.
func (r *Recorder) collect(c *Conn, result string) {
	if len(c.parties) == 0 {
		return
	}
	read, sent := c.read.Load(), c.written.Load()
	up, down := read-c.countedRead, sent-c.countedSent
	began := c.call && !c.counted
	c.countedRead, c.countedSent, c.counted = read, sent, true
	for _, p := range c.parties {
		if began {
			r.add(p, result, agentstore.SandboxPrivateCallCounts{Calls: 1}, c.opened)
		}
		if up == 0 && down == 0 {
			continue
		}
		side := agentstore.SandboxPrivateCallCounts{BytesUp: up, BytesDown: down}
		if p.Direction == api.SandboxPrivateIn {
			side.BytesUp, side.BytesDown = down, up
		}
		r.add(p, result, side, r.now())
	}
}

// take is everything counted since the last report.
func (r *Recorder) take() agentstore.SandboxPrivateCallReport {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	for c := range r.open {
		// One that may still fail to connect waits for the next report.
		if c.call && !c.counted && c.written.Load() == 0 && now.Sub(c.opened) < settled {
			continue
		}
		r.collect(c, api.SandboxTrafficAllowed)
	}
	var out agentstore.SandboxPrivateCallReport
	for _, s := range r.sessions {
		for k, c := range s.groups {
			out.Groups = append(out.Groups, agentstore.SandboxPrivateCallGroup{SandboxPrivateCallKey: k, SandboxPrivateCallCounts: *c})
		}
		for _, e := range s.refusals {
			out.Refusals = append(out.Refusals, *e)
		}
	}
	r.sessions = nil
	// Their ids order refusals, so they go in by time.
	slices.SortFunc(out.Refusals, func(a, b agentstore.SandboxPrivateRefusal) int { return a.At.Compare(b.At) })
	return out
}

// Run reports until ctx ends. Flush sends what is left.
func (r *Recorder) Run(ctx context.Context) {
	tick := time.NewTicker(api.SandboxPrivateCallsReportSec * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			r.flush(context.WithoutCancel(ctx), writeTimeout)
		}
	}
}

// Flush sends the last report of a gateway that stops. It outlives ctx.
func (r *Recorder) Flush(ctx context.Context) {
	if r != nil {
		r.flush(context.WithoutCancel(ctx), lastWriteTimeout)
	}
}

func (r *Recorder) flush(ctx context.Context, timeout time.Duration) {
	report := r.take()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for len(report.Groups)+len(report.Refusals) > 0 {
		groups, refusals := min(len(report.Groups), reportRows), min(len(report.Refusals), reportRows)
		part := agentstore.SandboxPrivateCallReport{Groups: report.Groups[:groups], Refusals: report.Refusals[:refusals]}
		if err := r.Write(ctx, part, r.now()); err != nil {
			r.Log.Warn("sandbox private calls: a report was lost", "groups", len(report.Groups), "refusals", len(report.Refusals), "err", err)
			return
		}
		report.Groups, report.Refusals = report.Groups[groups:], report.Refusals[refusals:]
	}
}
