package sandboxcalls

// Private connections of hosted agent runs (ADR-20261230130000 §3). They take
// the sandbox sessions' path. What differs is the grant, which is the agent
// version's, and the guard: a run that has read outside content only reads.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"golang.org/x/net/http/httpguts"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxprivate"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// RunStore reads and records a run's private access; *agentstore.Store
// implements it.
type RunStore interface {
	RunPrivateAccess(ctx context.Context, d agentstore.RunPrivateDial) (agentstore.RunPrivateAccess, error)
	MarkRunPrivateAccess(ctx context.Context, d agentstore.RunPrivateDial, acts bool, source string) error
	TicketRunConnectorDial(ctx context.Context, d agentstore.RunPrivateDial, ticketSHA256 []byte) error
}

var _ RunStore = (*agentstore.Store)(nil)

func runDialOf(h sandboxprivate.Header, name sandboxproto.PrivateName) agentstore.RunPrivateDial {
	return agentstore.RunPrivateDial{RunID: h.AgentRunID, AccountID: h.AccountID, NodeID: h.NodeID, Instance: h.Instance,
		App: name.App, Environment: name.Environment, Service: name.Service, Connector: name.Connector}
}

// runRefusal is why a run may not make a call.
type runRefusal string

func (r runRefusal) Error() string { return string(r) }

// admitRunCall decides one call of a run and records what it does before it
// is made. acts says the call could change something.
func (s *Server) admitRunCall(ctx context.Context, d agentstore.RunPrivateDial, host string, acts bool) (agentstore.RunPrivateAccess, error) {
	access, err := s.Runs.RunPrivateAccess(ctx, d)
	if err != nil {
		return access, err
	}
	var readOnly, trusted, named bool
	if d.Service != "" {
		grant, ok := access.Private.Service(d.Service, d.Connector)
		named, readOnly, trusted = ok, grant.ReadOnly, grant.Trusted
		// Gregale cannot see what a TCP connection does: only the version's
		// word that the service refuses changes makes it a read.
		acts = !readOnly
	} else {
		grant, ok := access.Private.App(d.App, d.Environment)
		named, readOnly, trusted = ok, grant.ReadOnly, grant.Trusted
	}
	switch {
	case !named:
		return access, runRefusal("this agent version was not given access to " + host)
	case acts && readOnly:
		return access, runRefusal(host + " is read-only for this agent version: send GET, HEAD or OPTIONS")
	case acts && access.Taint != "":
		return access, runRefusal(fmt.Sprintf("this run has read outside content (%s), so it can no longer make a call that could change something at %s; "+
			"make changes before reading outside content, or mark a source trusted if no outsider writes to it", access.Taint, host))
	}
	source := ""
	if !trusted && access.Taint == "" {
		source = host
	}
	if source != "" || acts && !access.Acted {
		if err := s.Runs.MarkRunPrivateAccess(ctx, d, acts, source); err != nil {
			return access, err
		}
	}
	return access, nil
}

// serveRunService carries conn to a connector's service for a run.
func (s *Server) serveRunService(ctx context.Context, conn net.Conn, h sandboxprivate.Header, name sandboxproto.PrivateName) {
	if s.Runs == nil || s.RunService == nil {
		return
	}
	d := runDialOf(h, name)
	access, err := s.checkedRunCall(ctx, d, h.Name, true)
	if err == nil {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		if grant, _ := access.Private.Service(d.Service, d.Connector); !grant.ReadOnly {
			go s.watchRun(ctx, cancel, d, h.Name)
		}
		err = s.RunService(ctx, conn, d)
	}
	if err != nil && !errors.Is(err, agentstore.ErrNotFound) {
		s.Log.Info("agent run private call: connector", "run_id", h.AgentRunID, "connector", name.Connector, "service", name.Service, "err", err)
	}
}

// checkedRunCall is admitRunCall within the gateway's lookup bounds.
func (s *Server) checkedRunCall(ctx context.Context, d agentstore.RunPrivateDial, host string, acts bool) (agentstore.RunPrivateAccess, error) {
	lookup, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	release, err := s.lookups.take(lookup)
	if err != nil {
		return agentstore.RunPrivateAccess{}, err
	}
	defer release()
	return s.admitRunCall(lookup, d, host, acts)
}

// watchRun ends an open connection that could change something once the run
// may not: it read outside content since, or it ended. A check that fails for
// another reason is made again.
func (s *Server) watchRun(ctx context.Context, end context.CancelFunc, d agentstore.RunPrivateDial, host string) {
	every := s.Recheck
	if every <= 0 {
		every = api.AgentPrivateRecheckSec * time.Second
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		_, err := s.checkedRunCall(ctx, d, host, true)
		var refusal runRefusal
		if errors.As(err, &refusal) || errors.Is(err, agentstore.ErrNotFound) {
			s.Log.Info("agent run private call: ended an open connection", "run_id", d.RunID, "host", host, "reason", err)
			end()
			return
		}
	}
}

// admitRunApp checks both sides' access for one request of a run, or answers
// the refusal.
func (s *Server) admitRunApp(w http.ResponseWriter, r *http.Request, h sandboxprivate.Header, name sandboxproto.PrivateName) (AppCall, bool) {
	if s.Runs == nil {
		refuseRun(w, http.StatusForbidden, "private access of agent runs is not on")
		return AppCall{}, false
	}
	d := runDialOf(h, name)
	access, err := s.runAppAccess(r.Context(), d, h.Name)
	if err != nil {
		s.refuseRunCall(w, h, err)
		return AppCall{}, false
	}
	lookup, cancel := context.WithTimeout(r.Context(), lookupTimeout)
	defer cancel()
	call, err := s.App(lookup, AppQuery{AppID: access.AppID, AgentRunID: h.AgentRunID, AccountID: h.AccountID, Environment: name.Environment})
	if err != nil {
		s.refuseApp(w, h, name, agentCallersSetting, access.AppID, err)
		return AppCall{}, false
	}
	// Recorded last, so a call the app does not take changes nothing for the
	// run.
	if access, err = s.checkedRunCall(r.Context(), d, h.Name, !readsOnly(r)); err != nil {
		s.refuseRunCall(w, h, err)
		return AppCall{}, false
	}
	call.agentName = access.AgentName
	return call, true
}

// runAppAccess checks that the version names the app and that it exists.
func (s *Server) runAppAccess(ctx context.Context, d agentstore.RunPrivateDial, host string) (agentstore.RunPrivateAccess, error) {
	lookup, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	release, err := s.lookups.take(lookup)
	if err != nil {
		return agentstore.RunPrivateAccess{}, err
	}
	defer release()
	access, err := s.Runs.RunPrivateAccess(lookup, d)
	if err != nil {
		return access, err
	}
	if _, named := access.Private.App(d.App, d.Environment); !named {
		return access, runRefusal("this agent version was not given access to " + host)
	}
	if access.AppID == "" {
		return access, runRefusal("this account has no app " + d.App)
	}
	return access, nil
}

func (s *Server) refuseRunCall(w http.ResponseWriter, h sandboxprivate.Header, err error) {
	var refusal runRefusal
	switch {
	case errors.As(err, &refusal):
		refuseRun(w, http.StatusForbidden, refusal.Error())
	case errors.Is(err, agentstore.ErrNotFound):
		refuseRun(w, http.StatusForbidden, "the calling agent run is not running, or its kind has no private access")
	default:
		s.Log.Warn("agent run private call: check access", "run_id", h.AgentRunID, "err", err)
		refuseRun(w, http.StatusServiceUnavailable, "the run's access could not be checked; retry shortly")
	}
}

func refuseRun(w http.ResponseWriter, status int, detail string) {
	api.WriteProblem(w, api.NewProblem(status, api.CodeAgentPrivateDenied, http.StatusText(status), detail))
}

// readsOnly reports whether the request cannot ask the app to change anything
// by HTTP's own rules. An upgrade opens a two-way stream, so it can.
func readsOnly(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return !upgrades(r)
	}
	return false
}

func upgrades(r *http.Request) bool {
	return httpguts.HeaderValuesContainsToken(r.Header["Connection"], "Upgrade") || r.Header.Get("Upgrade") != "" || r.Method == http.MethodConnect
}

// watchedRequest is r for a run's call to an app. A request the run can still
// be sending, an upgrade or one with a body, ends once the run may no longer
// change anything: else a call opened early could carry what was read later.
// done stops the watch.
func (s *Server) watchedRequest(r *http.Request, h sandboxprivate.Header, name sandboxproto.PrivateName) (_ *http.Request, done func()) {
	if readsOnly(r) || !upgrades(r) && r.ContentLength == 0 {
		return r, func() {}
	}
	ctx, cancel := context.WithCancel(r.Context())
	var watch sync.WaitGroup
	watch.Go(func() { s.watchRun(ctx, cancel, runDialOf(h, name), h.Name) })
	return r.WithContext(ctx), func() { cancel(); watch.Wait() }
}
