package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/forwardstream"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/gateway/drain"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxcalls"
	"github.com/onebox-faas/faas/pkg/sandboxbucket"
	"github.com/onebox-faas/faas/pkg/sandboxconnector"
	"github.com/onebox-faas/faas/pkg/sandboxprivate"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/wire"
)

// sandboxCallsSocketMode keeps the socket to this service's user and group.
// vmmd is root; the server also checks the peer's uid.
const sandboxCallsSocketMode = 0o600

// sandboxTicketTimeout bounds the access check of a connection to a connector.
const sandboxTicketTimeout = 5 * time.Second

// startSandboxCalls serves sandbox sessions' private connections until ctx
// ends (ADR-20261223130000 §3). It returns drain, which stops accepting and
// waits, within its ctx, for the open ones. A node that cannot open the socket
// still serves everything else: only private calls fail there.
func startSandboxCalls(ctx context.Context, deps runDeps, services *gateway.ServiceProxy, errc chan<- error, log *slog.Logger) func(context.Context) error {
	srv := &sandboxcalls.Server{
		Resolve: agentstore.New(deps.pool).ResolveSandboxPrivate,
		App:     newSandboxCallApp(deps.pgStore),
		Call: func(w http.ResponseWriter, r *http.Request, caller gateway.SandboxServiceCaller, call sandboxcalls.AppCall) {
			services.ServeSandboxCall(w, r, caller, call.Target, call.DeploymentID)
		},
		Peer:       deps.sandboxForwarder.ServeConn,
		Service:    newSandboxServiceCall(agentstore.New(deps.pool), apidBase(deps.apidLoopback)),
		Runs:       agentstore.New(deps.pool),
		RunService: newRunServiceCall(agentstore.New(deps.pool), apidBase(deps.apidLoopback)),
		PeerUID:    connPeerUID,
		Grace:      drain.DrainGrace,
		Log:        log,
		Calls:      deps.sandboxCallLog,
	}
	if buckets, err := newSandboxBuckets(deps, log); err != nil {
		log.Error("sandbox bucket folders are unavailable on this node", "err", err)
	} else {
		srv.Bucket = buckets.ServeBucket
	}
	ln, err := listenSandboxCalls(sandboxprivate.DefaultSocket)
	if err != nil {
		log.Error("sandbox private calls are unavailable on this node", "err", err)
		return func(context.Context) error { return nil }
	}
	var draining atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := srv.Serve(ctx, ln); err != nil && ctx.Err() == nil && !draining.Load() {
			errc <- err
		}
	}()
	return func(drainCtx context.Context) error {
		draining.Store(true)
		_ = ln.Close()
		select {
		case <-done:
			return nil
		case <-drainCtx.Done():
			return drainCtx.Err()
		}
	}
}

// newSandboxBuckets reads sessions' bucket folders through the node's storage
// gateway, the one the environment branch relay uses (ADR-20261231182920 §3).
func newSandboxBuckets(deps runDeps, log *slog.Logger) (*sandboxbucket.Gateway, error) {
	storage, err := objectRelayUpstream(os.Getenv(environmentBranchObjectRelayUpstreamEnv))
	if err != nil {
		return nil, err
	}
	var reg prometheus.Registerer
	if deps.opsMetrics != nil {
		reg = deps.opsMetrics.Registry()
	}
	return sandboxbucket.New(agentstore.New(deps.pool), apidBase(deps.apidLoopback), "http://"+storage, sandboxbucket.NewMetrics(reg), log), nil
}

// sandboxConnectorTickets writes a ticket for one connection of a session.
type sandboxConnectorTickets interface {
	AuthorizeSandboxConnectorDial(ctx context.Context, d agentstore.SandboxPrivateDial, ticketSHA256 []byte) error
}

// newSandboxServiceCall carries a session's connection to a connector's
// service (ADR-20261226073706 §3): it checks access and writes a ticket in one
// statement, then redeems the ticket at the relay behind apid.
func newSandboxServiceCall(store sandboxConnectorTickets, apid string) func(context.Context, net.Conn, agentstore.SandboxPrivateDial, func()) error {
	return func(ctx context.Context, conn net.Conn, d agentstore.SandboxPrivateDial, checked func()) error {
		base, err := url.Parse(apid)
		if err != nil || base.Host == "" {
			return errors.New("the API address of the connector relay is not valid")
		}
		ticket, err := sandboxconnector.NewTicket()
		if err != nil {
			return err
		}
		lookup, cancel := context.WithTimeout(ctx, sandboxTicketTimeout)
		err = store.AuthorizeSandboxConnectorDial(lookup, d, sandboxconnector.Hash(ticket))
		cancel()
		checked()
		if err != nil {
			return err
		}
		return sandboxconnector.Connect(ctx, base, ticket, conn)
	}
}

// newRunServiceCall carries a hosted agent run's connection, whose access the
// server checked, to a connector's service (ADR-20261230130000 §3).
func newRunServiceCall(store sandboxcalls.RunStore, apid string) func(context.Context, net.Conn, agentstore.RunPrivateDial) error {
	return func(ctx context.Context, conn net.Conn, d agentstore.RunPrivateDial) error {
		base, err := url.Parse(apid)
		if err != nil || base.Host == "" {
			return errors.New("the API address of the connector relay is not valid")
		}
		ticket, err := sandboxconnector.NewTicket()
		if err != nil {
			return err
		}
		lookup, cancel := context.WithTimeout(ctx, sandboxTicketTimeout)
		err = store.TicketRunConnectorDial(lookup, d, sandboxconnector.Hash(ticket))
		cancel()
		if err != nil {
			return err
		}
		return sandboxconnector.Connect(ctx, base, ticket, conn)
	}
}

// apidBase is the control plane's API address as this node reaches it.
func apidBase(configured string) string {
	for _, v := range []string{configured, os.Getenv("FAAS_APID_LOOPBACK")} {
		if v != "" {
			return v
		}
	}
	return "http://127.0.0.1:8081"
}

// listenSandboxCalls opens the socket, or takes the one the previous
// generation serves (ADR-1736).
func listenSandboxCalls(path string) (net.Listener, error) {
	if ln, ok, err := wire.InheritedListener("unix", path); err != nil {
		return nil, fmt.Errorf("gatewayd: sandbox private socket: %w", err)
	} else if ok {
		return ln, nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("gatewayd: remove stale sandbox private socket: %w", err)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("gatewayd: sandbox private socket: %w", err)
	}
	if err := chmodSocket(path, sandboxCallsSocketMode); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("gatewayd: sandbox private socket: %w", err)
	}
	wire.Share(ln)
	return ln, nil
}

func connPeerUID(c net.Conn) (int, error) {
	sc, ok := c.(syscall.Conn)
	if !ok {
		return 0, errors.New("connection has no peer credentials")
	}
	return forwardstream.PeerUID(sc)
}

// sandboxCallStore is what admitting a sandbox's call to an app reads.
type sandboxCallStore interface {
	appaccess.Store
	LiveDeployments(ctx context.Context, appID string) ([]state.Deployment, error)
}

// newSandboxCallApp checks the app's side of a sandbox's or an agent run's call and picks the
// deployment by traffic weight in the environment. The session's id keeps it
// on one deployment of a split.
func newSandboxCallApp(store state.Store) func(ctx context.Context, q sandboxcalls.AppQuery) (sandboxcalls.AppCall, error) {
	return func(ctx context.Context, q sandboxcalls.AppQuery) (sandboxcalls.AppCall, error) {
		app, deployment, err := sandboxCallTarget(ctx, store, q)
		if err != nil {
			return sandboxcalls.AppCall{}, err
		}
		resolved, routable, err := (pgRouter{store: store}).toAppWithDeployment(ctx, app, &deployment)
		if err != nil {
			return sandboxcalls.AppCall{}, fmt.Errorf("sandbox call: project app: %w", err)
		}
		// The public edge's lifecycle gate: past_due still serves.
		if !routable || resolved.MaintenanceMode || resolved.SecurityQuarantined || resolved.EnvironmentNotReady || resolved.AccountAbuseHeld ||
			resolved.AccountStatus == string(state.AccountSuspended) || resolved.AccountStatus == string(state.AccountDeletedPending) {
			return sandboxcalls.AppCall{}, sandboxcalls.ErrAppUnavailable
		}
		return sandboxcalls.AppCall{Target: sandboxCallServiceTarget(app, resolved, deployment.Scope), DeploymentID: deployment.ID, AppAccountID: app.AccountID}, nil
	}
}

// sandboxCallServiceTarget is app in one environment. resolved holds that
// environment's own workload settings, which the app row does not.
func sandboxCallServiceTarget(app state.App, resolved gateway.App, scope string) gateway.ServiceTarget {
	target := serviceTargetFromApp(app, false)
	target.Scope = scope
	target.AppProtocol, target.WebSocketEnabled = resolved.AppProtocol, resolved.WebSocketEnabled
	return target
}

func sandboxCallTarget(ctx context.Context, store sandboxCallStore, q sandboxcalls.AppQuery) (state.App, state.Deployment, error) {
	app, err := store.AppByID(ctx, q.AppID)
	if errors.Is(err, state.ErrNotFound) {
		return state.App{}, state.Deployment{}, sandboxcalls.ErrAppUnavailable
	}
	if err != nil {
		return state.App{}, state.Deployment{}, fmt.Errorf("sandbox call: load app: %w", err)
	}
	if app.Status == state.AppDeleted || routeOnlyApp(app) || state.IsAPISandbox(app) {
		return state.App{}, state.Deployment{}, sandboxcalls.ErrAppUnavailable
	}
	// The session's owner may have left the app's organization, or lost the
	// role that reads its apps, since the session was made.
	standing, err := appaccess.Standing(ctx, store, q.AccountID, app, authz.OrgActionReadApp)
	if err != nil {
		return state.App{}, state.Deployment{}, fmt.Errorf("sandbox call: check the session's access to the app: %w", err)
	}
	if !standing || q.TenantID != "" && app.AccountID != q.AccountID {
		return state.App{}, state.Deployment{}, sandboxcalls.ErrAppUnavailable
	}
	accepts := app.Manifest.SandboxCallerEnvironments
	if q.TenantID != "" {
		accepts = app.Manifest.TenantSandboxCallerEnvironments
	}
	if q.AgentRunID != "" {
		accepts = app.Manifest.AgentCallerEnvironments
	}
	if !slices.Contains(accepts, q.Environment) {
		return state.App{}, state.Deployment{}, sandboxcalls.ErrAppRefuses
	}
	live, err := store.LiveDeployments(ctx, app.ID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return state.App{}, state.Deployment{}, fmt.Errorf("sandbox call: live deployments: %w", err)
	}
	if state.IsProductionRoutingScope(q.Environment) {
		live = state.ProductionRoutingDeployments(live)
	} else {
		live = slices.DeleteFunc(slices.Clone(live), func(d state.Deployment) bool { return d.Scope != q.Environment })
	}
	weights := make([]gateway.DeploymentWeightsRow, 0, len(live))
	for _, d := range live {
		weights = append(weights, gateway.DeploymentWeightsRow{ID: d.ID, TrafficPercent: d.TrafficPercent})
	}
	id, ok := gateway.AffinityDeploymentFromWeights(app.ID, q.SandboxID+q.AgentRunID, weights)
	i := slices.IndexFunc(live, func(d state.Deployment) bool { return d.ID == id })
	if !ok || i < 0 {
		return state.App{}, state.Deployment{}, sandboxcalls.ErrAppUnavailable
	}
	return app, live[i], nil
}
