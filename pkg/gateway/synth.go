package gateway

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/exclusivework"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/trafficrevocation"
	"github.com/onebox-faas/faas/pkg/wire"
)

// batchDispatchStatus values are the per-record terminal states the
// batch dispatch handler writes back to trigger_records. They are
// package-level constants so goconst doesn't flag the literal three
// times across handleInvocationDispatchBatch and its sibling
// response-parsing helpers.
const (
	batchDispatchStatusSucceeded = "succeeded"
	batchDispatchStatusRetry     = "retry"

	// The synth listener is a trusted unix-socket hop, but its request
	// envelopes still need finite bounds so a compromised peer cannot pin
	// gateway memory. Single invocation payloads are capped by the largest
	// customer invocation (1 MiB) plus base64/envelope overhead; trigger
	// batches carry at most the 16 MiB plan payload budget plus overhead.
	synthRequestBodyMaxBytes         int64 = 64 << 10
	synthInvocationBodyMaxBytes      int64 = 4 << 20
	synthBatchInvocationBodyMaxBytes int64 = 32 << 20
)

func decodeSynthJSON(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) error {
	if r.Body == nil {
		return io.EOF
	}
	if r.ContentLength > maxBytes {
		return &http.MaxBytesError{Limit: maxBytes}
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBytes))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("request body must contain a single JSON value")
		}
		return err
	}
	return nil
}

func writeSynthDecodeError(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		status = http.StatusRequestEntityTooLarge
	}
	http.Error(w, err.Error(), status)
}

// SynthDispatcher is the slice of the gateway the internal schedd
// RPC needs. Going through Wake/Invoke (rather than reimplementing
// routing + proxying) ensures capacity + plan-quota admission apply
// identically to cron / async / queue-pull / delayed-task traffic,
// and the per-minute sampler picks up the live instance for metering.
//
// Wake is the no-payload path (legacy cron wake-only; back-pressure
// probe). Invoke carries a payload through the wake gate so the
// synthetic HTTP envelope (method + path + body + headers) reaches
// the runner envelope unchanged — the cron rewriting bug fixed by
// Move 1 was the Wake-only path never reaching the runner at all.
type SynthDispatcher interface {
	Wake(ctx context.Context, appID string) error
	Invoke(ctx context.Context, appID string, inv state.Invocation) (state.Invocation, error)
}

// StatusAwareSynthDispatcher is an optional extension used by durable
// workflow steps. It preserves the downstream HTTP status so the scheduler
// can distinguish success from retryable 5xx responses.
type StatusAwareSynthDispatcher interface {
	InvokeWithStatus(ctx context.Context, appID string, inv state.Invocation) (state.Invocation, int, error)
}

// TargetAwareSynthDispatcher is the optimized dispatch seam used by schedd
// when it already completed admission. The target is carried across the
// synth socket so gatewayd-internal can forward the invocation without
// performing a second app lookup and Wake RPC.
//
// SynthDispatcher remains the compatibility surface for legacy callers and
// trigger batches. The single-record drain uses this optional interface when
// the dispatcher implements it.
type TargetAwareSynthDispatcher interface {
	InvokeWithTarget(ctx context.Context, appID string, inv state.Invocation, target Target) (state.Invocation, error)
}

// TargetAwareStatusSynthDispatcher preserves the downstream status on the
// pre-woken path. Durable invocations use the status to distinguish an
// explicit terminal handler error from retryable 5xx/infrastructure failures.
type TargetAwareStatusSynthDispatcher interface {
	InvokeWithTargetStatus(ctx context.Context, appID string, inv state.Invocation, target Target) (state.Invocation, int, error)
}

// SynthServer is the unix-socket HTTP listener that exposes
// /v1/synthesize (legacy no-payload path) and /v1/invocations:dispatch
// (Move 1 event-shaped path). Both routes share the unix-socket DAC
// auth (ADR-015) — only schedd is in the `faas` group, so the socket
// IS the auth.
//
// Issue #675: in the Tier A7 production shape (`FAAS_GATEWAY_LISTEN=off`)
// the customer publicHandler also rides this socket — gatewayd-public
// forwards every inbound request here, and the mux routes synth paths
// to the synth handlers and everything else to publicHandler. The
// unified mux is built by the caller after SetHandler is invoked
// (the publicHandler depends on apid + handler wiring that isn't
// ready when synth is constructed at boot).
//
// The Move 1 follow-up split /v1/synthesize and /v1/invocations:dispatch
// into two routes (rather than one body-discriminated POST) so the
// dispatcher-surface widening above stays load-bearing: a future Move
// 2 surface can extend SynthDispatcher without rewriting the wire.
type SynthServer struct {
	workerJobEvidence func(context.Context, state.Invocation, string) error
	socketPath        string
	dispatcher        SynthDispatcher
	log               *slog.Logger
	srv               *http.Server
	// drain lets connections accepted before Stop deliver their requests.
	drain *wire.HTTPDrain
	mux   *http.ServeMux
	// hopPath, when set, is a second socket serving the same handler in
	// binary HTTP to this node's compute edge (ADR-20261110081523).
	hopPath string
	hop     *BinaryHopServer
	calls   atomic.Int64
	// internalSvcVerifier (ADR-119) is the per-service
	// public-key allowlist consulted by the synth-side gate
	// (synth_internal_only.go). nil = gate disabled; an
	// internal_only cron request with no verifier wired 500s
	// (operator_error). Wired by
	// SynthServer.WithInternalSvcVerifier (cmd/gatewayd-internal/
	// run.go) — same bridge as the HTTP-side gate.
	internalSvcVerifier InternalSvcVerifier
	// metrics (ADR-119) is the gateway-wide Metrics instance.
	// The synth-side gate increments
	// gateway_internal_auth_match_total{outcome} via the
	// same ObserveInternalAuthMatch the HTTP-side gate uses
	// — single counter, both gates write to it. nil = silent
	// (unit tests). Wired by SynthServer.WithMetrics.
	metrics *Metrics
	// synthAuditEmit (ADR-119) emits the
	// instances.public_auth_internal_* audit rows for cron-
	// fired wake attempts. nil = audit-disabled (unit tests);
	// the gate still increments the metric and writes the
	// 403 problem. Production wires the same auditor the
	// Handler uses (cmd/gatewayd-internal/edge_rules.go
	// constructs the gatewaydAuditor and passes it to both
	// Handler.WithEdgeRules and SynthServer.WithAudit).
	synthAuditEmit func(ctx context.Context, kind string, subject *string, data map[string]any)
	// appPublicAuthMode reads fresh ingress policy before synthetic dispatch.
	// Production wires its actual startup store through WithVerifiedAppModeLookup.
	// nil preserves legacy in-process fixtures; failed/unknown reads refuse.
	appPublicAuthMode func(ctx context.Context, appID string) (string, error)
	// invocationTimeout returns how long one invocation of an app may run
	// (ADR-1180). nil keeps every batch record at the 30 s default.
	invocationTimeout func(ctx context.Context, appID string) time.Duration
	// workflowAdmission authenticates and replay-checks workflow invocations
	// before they reach the customer instance. Production wires this to the
	// gatewayd-internal Postgres store; nil is fail-closed for workflow traffic.
	workflowAdmission                WorkflowAdmissionFunc
	managedWorkflowOperationIdentity ManagedWorkflowOperationIdentityFunc
}

// NewSynthServer wires the unix-socket listener on socketPath with the
// synth dispatcher. The internal http.ServeMux is constructed here with
// the three synth routes registered; callers that want to also serve
// customer traffic on the same socket call SetHandler with a wrapping
// mux that includes the customer publicHandler (issue #675).
//
// Envelope (ADR-122 / post-merge audit, issue #995 closure): the
// listener installs the canonical metrics variant — RHT=5s (pre-existing
// H2C negotiation guard) + RT=10s + WT=10s + IT=60s + MHB=1 MiB. The
// RHT=5s is one knob tighter than the 10s canonical metrics variant
// because the unix socket is DAC-gated (ADR-015) and the only
// legitimate clients (schedd + the unified-mux Tier A7 caller) finish
// their headers in milliseconds. The remaining four knobs are the
// canonical metrics shape from pkg/api/limits.go::Metrics*SecondsDefault.
//
// The unix socket is DAC-gated (ADR-015), but we set the timeouts
// anyway — defense in depth + uniform config so a future caller of
// synth.New() standalone (outside the unified Tier A7 mux) inherits
// the same envelope.
//
// Issue #675 / H2C: the server enables unencrypted HTTP/2 (H2C) on the
// listener via srv.Protocols.SetUnencryptedHTTP2(true). This is the
// Go 1.24+ replacement for the deprecated golang.org/x/net/http2/h2c
// package — the stdlib now negotiates H2C + HTTP/1.1 on the same
// listener with no wrapper. The customer publicHandler still speaks
// HTTP/1.1 downstream; H2C is contained to the public→internal hop.
func NewSynthServer(socketPath string, dispatcher SynthDispatcher, log *slog.Logger) *SynthServer {
	if log == nil {
		log = slog.Default()
	}
	s := &SynthServer{socketPath: socketPath, dispatcher: dispatcher, log: log}
	s.mux = http.NewServeMux()
	s.mux.HandleFunc("/v1/synthesize", s.handleSynthesize)
	// Move 1: schedd's drain posts here for event-shaped invocations
	// (async_invoke / queue / delayed_task / cron). The response is
	// the post-dispatch Invocation row (state + result envelope),
	// which schedd's drain stores via Store.CompleteInvocation.
	s.mux.HandleFunc("/v1/invocations:dispatch", s.handleInvocationDispatch)
	// Commit #13 (issue #757 / ADR-0NN): schedd's dispatch tick
	// posts the trigger batch envelope here. The gateway calls
	// Invoke() per record (the VM lifecycle is one-wake-per-batch,
	// matching AWS Lambda ESM semantics), aggregates the
	// ReportBatchItemFailures response, and returns a per-record
	// status array so the schedd can drive trigger_records state
	// transitions. Same DAC-group auth as the single-record
	// dispatch — the unix socket IS the auth.
	s.mux.HandleFunc("/v1/invocations:dispatch_batch", s.handleInvocationDispatchBatch)
	s.mux.HandleFunc("/healthz", s.handleHealthz)
	s.srv = &http.Server{
		Handler:           s.mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       time.Duration(api.MetricsReadTimeoutSecondsDefault) * time.Second,
		WriteTimeout:      time.Duration(api.MetricsWriteTimeoutSecondsDefault) * time.Second,
		IdleTimeout:       time.Duration(api.MetricsIdleTimeoutSecondsDefault) * time.Second,
		MaxHeaderBytes:    int(api.DefaultMaxHeaderBytes),
	}
	// Enable H2C + HTTP/1.1 on this listener (issue #675). SetHTTP1
	// is true by default but we set it explicitly so the intent is
	// unambiguous for future readers. SetUnencryptedHTTP2 opts in to
	// the in-process H2 prior-knowledge negotiation; the deprecated
	// x/net/http2/h2c wrapper is no longer needed.
	s.srv.Protocols = new(http.Protocols)
	s.srv.Protocols.SetHTTP1(true)
	s.srv.Protocols.SetUnencryptedHTTP2(true)
	return s
}

// SetHandler replaces the http.Server's handler with `h`. Used by the
// Tier A7 unified mux path (issue #675) — runWithDeps builds the
// unified mux (synth routes mounted as a sub-mux + customer
// publicHandler at the catch-all) and hands it here before Start.
// Must be called before Start; calling after Start has no effect on
// the already-serving server.
func (s *SynthServer) SetHandler(h http.Handler) {
	s.srv.Handler = h
	// SetHandler installs the unified production mux, whose catch-all serves
	// customer traffic. Widen the listener's outer safety net so the largest
	// advertised upload can reach the handler-level admission policy; the
	// synth endpoints retain their own operation deadlines.
	s.srv.ReadTimeout = api.CustomerRequestEnvelopeTimeout
	s.srv.WriteTimeout = api.CustomerRequestEnvelopeTimeout
}

// Mux returns the synth-only http.ServeMux registered in NewSynthServer.
// Used by the Tier A7 unified-mux builder (issue #675) to mount the
// three synth routes (`/v1/synthesize`, `/v1/invocations:dispatch`,
// `/healthz`) as sub-handlers on the unified mux. Returns nil if the
// server was constructed via the legacy fallback path.
func (s *SynthServer) Mux() *http.ServeMux {
	return s.mux
}

// Start binds the unix socket and starts serving. Returns when the
// listener is ready; subsequent Serve blocks until the server stops.
// Caller is responsible for the goroutine.
//
// Issue #675: the http.Server.Handler is whatever was passed to
// NewSynthServer (or the synth-only fallback mux if nil was passed).
// The unified mux carrying both the synth routes AND the customer
// publicHandler is built by runWithDeps after both deps exist; the
// caller hands the fully-built mux to NewSynthServer before Start.
func (s *SynthServer) Start() error {
	if s.srv == nil {
		return fmt.Errorf("gateway synth: server not configured (call NewSynthServer first)")
	}
	// Production inherits the socket from faas-gatewayd-internal.socket, which
	// keeps it open across restarts so gatewayd-public's connections queue
	// for the replacement instead of failing. The unit sets mode 0660.
	inherited, ok, err := inheritedSynthListener("unix", s.socketPath)
	if err != nil {
		return fmt.Errorf("gateway synth: %w", err)
	}
	if ok {
		s.serve(inherited)
		s.startBinaryHop()
		return nil
	}
	lis, err := listenSynthSocket(s.socketPath)
	if err != nil {
		return err
	}
	s.serve(lis)
	s.startBinaryHop()
	return nil
}

// listenSynthSocket listens on path for this process. Any stale socket from
// a previous run (server crashed, etc.) is removed first: the platform treats
// the socket as owned by this process, and recreating it is safer than
// failing on EADDRINUSE. Mode 0660, group `faas`: only that group's daemons
// can dial, whoever ran cmd/gatewayd-internal. A hand-off successor serves
// the same socket (ADR-1736).
func listenSynthSocket(path string) (net.Listener, error) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("gateway synth: remove stale socket: %w", err)
	}
	lis, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("gateway synth: listen %s: %w", path, err)
	}
	if err := os.Chmod(path, 0o660); err != nil {
		_ = lis.Close()
		return nil, fmt.Errorf("gateway synth: chmod: %w", err)
	}
	wire.Share(lis)
	return lis, nil
}

// WithBinaryHop also serves the handler in binary HTTP on path, for this
// node's compute edge (ADR-20261110081523). Call before Start.
func (s *SynthServer) WithBinaryHop(path string) *SynthServer {
	s.hopPath = path
	return s
}

// startBinaryHop serves the binary hop with the HTTP/1.1 listener's handler
// and limits. A failure only logs: the edge then uses HTTP/1.1. No systemd
// socket unit holds this socket, so while gatewayd-internal restarts the
// edge's dials fail and it uses the HTTP/1.1 socket, which one does hold.
func (s *SynthServer) startBinaryHop() {
	if s.hopPath == "" {
		return
	}
	lis, ok, err := inheritedSynthListener("unix", s.hopPath)
	if err == nil && !ok {
		lis, err = listenSynthSocket(s.hopPath)
	}
	if err != nil {
		s.log.Warn("gateway synth: binary hop not served; the edge uses HTTP/1.1", "socket", s.hopPath, "err", err)
		return
	}
	s.hop = &BinaryHopServer{
		Handler:           func() http.Handler { return s.srv.Handler },
		ReadHeaderTimeout: s.srv.ReadHeaderTimeout,
		ReadTimeout:       s.srv.ReadTimeout,
		WriteTimeout:      s.srv.WriteTimeout,
		IdleTimeout:       s.srv.IdleTimeout,
		MaxHeaderBytes:    s.srv.MaxHeaderBytes,
		Log:               s.log,
	}
	s.log.Info("gateway synth: binary hop listening", "socket", s.hopPath)
	go func() {
		if err := s.hop.Serve(lis); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.log.Warn("gateway synth: binary hop serve", "err", err)
		}
	}()
}

func (s *SynthServer) serve(lis net.Listener) {
	s.log.Info("gateway synth: listening", "socket", s.socketPath)
	s.drain = wire.NewHTTPDrain(s.srv)
	lis = s.drain.Listener(lis)
	go func() {
		if err := s.drain.ServeErr(s.srv.Serve(lis)); err != nil {
			s.log.Warn("gateway synth: serve", "err", err)
		}
	}()
}

// inheritedSynthListener is wire.InheritedListener; tests substitute a
// socket they hold open across a simulated restart.
var inheritedSynthListener = wire.InheritedListener

// Stop tears down the listener. Idempotent.
func (s *SynthServer) Stop(ctx context.Context) error {
	if s.srv == nil {
		return nil
	}
	if s.hop != nil {
		hopDone := make(chan struct{})
		go func() {
			defer close(hopDone)
			_ = s.hop.Shutdown(ctx)
		}()
		defer func() { <-hopDone }()
	}
	if s.drain != nil {
		return s.drain.Shutdown(ctx, s.srv)
	}
	return s.srv.Shutdown(ctx)
}

// SocketPath returns the bound socket. Wired in cmd/gatewayd-internal/so
// schedd knows where to dial.
func (s *SynthServer) SocketPath() string { return s.socketPath }

// WithMetrics (ADR-119) arms the synth-side gate's metric
// increments. Same Metrics instance the Handler uses (single
// gateway_internal_auth_match_total counter, two writers).
func (s *SynthServer) WithMetrics(m *Metrics) *SynthServer {
	s.metrics = m
	return s
}

// WithAudit (ADR-119) arms the synth-side gate's audit emit.
// Closure signature matches RequireAuthnAuditor.Emit so
// production can wire the same auditor the Handler uses.
func (s *SynthServer) WithAudit(emit func(ctx context.Context, kind string, subject *string, data map[string]any)) *SynthServer {
	s.synthAuditEmit = emit
	return s
}

// WithAppModeLookup preserves the legacy string callback. Empty and unknown
// results refuse; nil is only for in-process fixtures without a policy store.
// Production uses WithVerifiedAppModeLookup to preserve lookup errors.
func (s *SynthServer) WithAppModeLookup(lookup func(ctx context.Context, appID string) string) *SynthServer {
	if lookup == nil {
		return s.WithVerifiedAppModeLookup(nil)
	}
	return s.WithVerifiedAppModeLookup(func(ctx context.Context, appID string) (string, error) {
		return lookup(ctx, appID), nil
	})
}

// WithInvocationTimeout wires the per-app async invocation timeout
// (ADR-1180) that sizes trigger batch records.
func (s *SynthServer) WithInvocationTimeout(lookup func(ctx context.Context, appID string) time.Duration) *SynthServer {
	s.invocationTimeout = lookup
	return s
}

// batchRecordTimeout bounds one trigger batch record, wake included. An app
// whose invocations may run past the 30 s default gets its own timeout plus
// the wake allowance (ADR-1180); every other app keeps the 30 s default.
func (s *SynthServer) batchRecordTimeout(ctx context.Context, appID string) time.Duration {
	if s.invocationTimeout == nil {
		return batchDispatchPerRecordTimeout
	}
	timeout := s.invocationTimeout(ctx, appID)
	if timeout <= api.AsyncInvocationTimeoutFloor {
		return batchDispatchPerRecordTimeout
	}
	return api.AsyncInvocationDispatchTimeout(timeout)
}

// Calls returns the number of synthesize requests served. Metric-only;
// tests assert on it to confirm a fake-clock advance produced exactly
// one cron fire.
func (s *SynthServer) Calls() int64 { return s.calls.Load() }

func (s *SynthServer) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
}

// synthesizeRequest is the JSON body schedd posts.
type synthesizeRequest struct {
	AppID  string `json:"app_id"`
	Method string `json:"method"`
	Path   string `json:"path"`
}

func (s *SynthServer) handleSynthesize(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req synthesizeRequest
	if err := decodeSynthJSON(w, r, &req, synthRequestBodyMaxBytes); err != nil {
		writeSynthDecodeError(w, err)
		return
	}
	if req.AppID == "" || req.Path == "" {
		http.Error(w, "app_id + path required", http.StatusBadRequest)
		return
	}
	if s.requireSchedulerToken(w, r, req.AppID, "synth") {
		return
	}
	method := req.Method
	if method == "" {
		method = http.MethodPost
	}
	// method is recorded in the synth call log so the dashboard can
	// distinguish cron-fired POSTs from GETs once the proxy-side
	// follow-up routes a real request through gatewayd-internal.
	//
	// The values flow from the JSON request body — CodeQL's
	// go/log-injection (CWE-117) flags them as attacker-controlled
	// regardless of the unix-socket DAC check (ADR-015). Even though
	// slog's JSON encoder escapes \n / \r, defense-in-depth is to
	// strip the control characters before logging so a compromised
	// schedd (or anything else in the `faas` group) cannot forge
	// lines or hide activity in the log stream.
	logAppID := logsanitize.Field(req.AppID)
	logMethod := logsanitize.Field(method)
	logPath := logsanitize.Field(req.Path)
	// ADR-119 — per-app 'internal_only' gate runs BEFORE
	// dispatcher.Wake so a forged schedd (or anything else in
	// the faas group) cannot wake an internal_only app. Same
	// verifier + same metric + same audit vocabulary as the
	// HTTP-front-door side; the only difference is the
	// "from" field is "synth" instead of a from_host string.
	if s.applySynthIngressPolicy(w, r, req.AppID, "synth") {
		return
	}
	s.log.Debug("gateway synth: dispatched", "app_id", logAppID, "method", logMethod, "path", logPath)
	if err := s.dispatcher.Wake(r.Context(), req.AppID); err != nil {
		s.log.Warn("gateway synth: wake", "app_id", logAppID, "path", logPath, "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.calls.Add(1)
	w.WriteHeader(http.StatusOK)
}

// invocationDispatchRequest is the body schedd's drain posts.
// InvocationID / Source carry through to the runner envelope as
// x-faas-invocation-id + x-faas-invocation-source so the user's
// function can branch on shape without re-parsing the dispatch
// response.
type invocationDispatchRequest struct {
	InvocationAttempt          int    `json:"invocation_attempt,omitempty"`
	InvocationReplayGeneration int64  `json:"invocation_replay_generation,omitempty"`
	InvocationReplayedFrom     string `json:"invocation_replayed_from,omitempty"`
	InvocationReplayRoot       string `json:"invocation_replay_root,omitempty"`
	// CronID marks a replay of a cron run (ADR-20261026201726 amendment
	// 2026-12-10); only scheduler-authored, only on source replay.
	CronID           string            `json:"cron_id,omitempty"`
	PlatformTenantID string            `json:"platform_tenant_id,omitempty"`
	InvocationID     string            `json:"invocation_id"`
	AppID            string            `json:"app_id"`
	AccountID        string            `json:"account_id,omitempty"`
	SecuritySnapshot string            `json:"security_snapshot,omitempty"`
	Source           string            `json:"source"` // async_invoke|queue|delayed_task|cron
	Method           string            `json:"method"`
	Path             string            `json:"path"`
	Headers          map[string]string `json:"headers,omitempty"`
	// BodyB64 is base64-encoded so JSON encoding stays trivial and
	// the cron path (no body) ships an empty string by default.
	BodyB64 string `json:"body_b64,omitempty"`
	// Target is populated by the schedd drain after it has already
	// admitted/woken the instance. Empty values preserve the legacy
	// wake-inside-gateway path for older callers.
	InstanceID                         string               `json:"instance_id,omitempty"`
	NodeID                             string               `json:"node_id,omitempty"`
	DeploymentID                       string               `json:"deployment_id,omitempty"`
	WakeID                             string               `json:"wake_id,omitempty"`
	Port                               int                  `json:"port,omitempty"`
	ExclusiveClaim                     *exclusivework.Claim `json:"exclusive_claim,omitempty"`
	OperationResultVersion             int                  `json:"operation_result_version,omitempty"`
	ManagedWorkflowOperationID         string               `json:"managed_workflow_operation_id,omitempty"`
	ManagedWorkflowOperationGeneration int64                `json:"managed_workflow_operation_generation,omitempty"`
}

func (s *SynthServer) handleInvocationDispatch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req invocationDispatchRequest
	if err := decodeSynthJSON(w, r, &req, synthInvocationBodyMaxBytes); err != nil {
		writeSynthDecodeError(w, err)
		return
	}
	if req.AppID == "" || req.InvocationID == "" {
		http.Error(w, "app_id + invocation_id required", http.StatusBadRequest)
		return
	}
	if err := validateInvocationAttemptMetadata(req); err != nil {
		http.Error(w, "invocation attempt metadata invalid", http.StatusBadRequest)
		return
	}
	if s.requireSchedulerToken(w, r, req.AppID, "synth_dispatch") {
		return
	}
	if req.SecuritySnapshot != "" {
		ctx, err := trafficrevocation.WithHandoffSnapshot(r.Context(), req.SecuritySnapshot)
		if err != nil {
			writeTrafficRevocationError(w, r, err)
			return
		}
		r = r.WithContext(ctx)
	}
	workflowOperationAccount := ""
	if req.Source == "workflow" {
		if s.applyWorkflowAdmission(w, r, req.AppID, req.PlatformTenantID, req.Headers) {
			return
		}
		if req.OperationResultVersion == api.ManagedOperationResultVersion {
			var err error
			workflowOperationAccount, err = s.managedWorkflowOperationAccount(r.Context(), req.AppID, req.Headers, req.ManagedWorkflowOperationID, req.ManagedWorkflowOperationGeneration)
			if err != nil {
				http.Error(w, "managed workflow operation is not authorized", http.StatusConflict)
				return
			}
		} else if req.OperationResultVersion != 0 || req.ManagedWorkflowOperationID != "" || req.ManagedWorkflowOperationGeneration != 0 {
			http.Error(w, "managed workflow operation protocol is unsupported", http.StatusBadRequest)
			return
		}
	}
	if req.Source == "exclusive_operation" {
		if req.ManagedWorkflowOperationID != "" || req.ManagedWorkflowOperationGeneration != 0 {
			http.Error(w, "workflow operation metadata is not valid for exclusive operations", http.StatusBadRequest)
			return
		}
		if req.OperationResultVersion != 0 && req.OperationResultVersion != api.ManagedOperationResultVersion {
			http.Error(w, "managed operation result protocol is unsupported", http.StatusBadRequest)
			return
		}
		if req.ExclusiveClaim == nil || s.applyExclusiveServiceAuth(w, r, *req.ExclusiveClaim) {
			return
		}
	} else if req.Source != "workflow" && (req.OperationResultVersion != 0 || req.ManagedWorkflowOperationID != "" || req.ManagedWorkflowOperationGeneration != 0) {
		http.Error(w, "managed operation result protocol is not available for this invocation", http.StatusBadRequest)
		return
	}
	// ADR-119 — per-app 'internal_only' gate runs BEFORE
	// dispatcher.Invoke so a forged schedd (or anything else in
	// the faas group) cannot invoke an internal_only app via
	// /v1/invocations:dispatch. The same gate lives on
	// handleSynthesize (the legacy wake-only path) and on
	// handleInvocationDispatchBatch (the trigger batch path);
	// closing one surface without the others leaves the gate
	// bypassable. Unverified mode reads refuse with 503; internal_only
	// token failures return the existing problem + audit + metric.
	if s.applySynthIngressPolicy(w, r, req.AppID, "synth_dispatch") {
		return
	}
	method := req.Method
	if method == "" {
		method = http.MethodPost
	}
	path := req.Path
	if path == "" {
		path = "/"
	}
	// body is decoded base64-ish (we accept the literal bytes); keep
	// the field small so the drain's per-tick JSON stays bounded.
	var payload []byte
	if req.BodyB64 != "" {
		// base64.StdEncoding is the default the platform uses for
		// every other envelope (e.g. gateway request bodies, secret
		// ciphertext). Match.
		dec, err := base64Decode(req.BodyB64)
		if err != nil {
			http.Error(w, "body_b64 invalid", http.StatusBadRequest)
			return
		}
		payload = dec
	}
	inv := state.Invocation{
		Attempts:                   req.InvocationAttempt,
		ReplayGeneration:           req.InvocationReplayGeneration,
		ReplayedFromInvocationID:   req.InvocationReplayedFrom,
		ReplayRootInvocationID:     req.InvocationReplayRoot,
		CronID:                     optionalString(req.CronID),
		PlatformTenantID:           req.PlatformTenantID,
		ID:                         req.InvocationID,
		AppID:                      req.AppID,
		InstanceID:                 req.InstanceID,
		Source:                     state.InvocationSource(req.Source),
		Method:                     method,
		Path:                       path,
		Payload:                    payload,
		Headers:                    jsonOrEmpty(req.Headers),
		ExclusiveClaim:             req.ExclusiveClaim,
		OperationResultVersion:     req.OperationResultVersion,
		ManagedOperationID:         req.ManagedWorkflowOperationID,
		ManagedOperationGeneration: req.ManagedWorkflowOperationGeneration,
		ManagedOperationAccountID:  workflowOperationAccount,
		AccountID:                  req.AccountID,
	}
	if req.Source == "workflow" {
		inv.WorkflowRunID = strings.TrimSpace(req.Headers["X-Faas-Workflow-Run-Id"])
	}
	// Pre-flush logsanitised fields so a malicious /invocations:dispatch
	// caller cannot forge lines.
	s.log.Debug("gateway synth: invocation dispatched",
		"inv", logsanitize.Field(req.InvocationID),
		"app_id", logsanitize.Field(req.AppID),
		"source", logsanitize.Field(req.Source),
		"method", logsanitize.Field(method),
		"path", logsanitize.Field(path))
	var out state.Invocation
	var statusCode int
	var err error
	if targetDispatcher, ok := s.dispatcher.(TargetAwareStatusSynthDispatcher); ok && req.InstanceID != "" && req.NodeID != "" {
		out, statusCode, err = targetDispatcher.InvokeWithTargetStatus(r.Context(), req.AppID, inv, Target{
			InstanceID:   req.InstanceID,
			NodeID:       req.NodeID,
			DeploymentID: req.DeploymentID,
			WakeID:       req.WakeID,
			Port:         req.Port,
		})
	} else if targetDispatcher, ok := s.dispatcher.(TargetAwareSynthDispatcher); ok && req.InstanceID != "" && req.NodeID != "" {
		out, err = targetDispatcher.InvokeWithTarget(r.Context(), req.AppID, inv, Target{
			InstanceID:   req.InstanceID,
			NodeID:       req.NodeID,
			DeploymentID: req.DeploymentID,
			WakeID:       req.WakeID,
			Port:         req.Port,
		})
	} else if statusDispatcher, ok := s.dispatcher.(StatusAwareSynthDispatcher); ok {
		out, statusCode, err = statusDispatcher.InvokeWithStatus(r.Context(), req.AppID, inv)
	} else {
		out, err = s.dispatcher.Invoke(r.Context(), req.AppID, inv)
	}
	if err != nil {
		// Transient vs permanent split: any error here means the
		// runner never received the body. schedd retries transient
		// (5s); permanent shapes (no such app) end the row.
		s.log.Warn("gateway synth: invoke", "inv", logsanitize.Field(req.InvocationID), "err", logsanitize.FieldAny(err))
		writeSynthDispatchFailure(w, err)
		return
	}
	if statusCode == 0 {
		statusCode = http.StatusOK
	}
	s.calls.Add(1)
	w.Header().Set("Content-Type", "application/json")
	// Echo the post-dispatch state + result back so the drain can
	// call CompleteInvocation(result) on the same transaction.
	encoder := json.NewEncoder(w)
	// This authenticated JSON transport is not an HTML context. Preserve the
	// handler's byte budget: HTML escaping could expand a result that fits
	// its limit beyond the scheduler's bounded response envelope.
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(struct {
		State       string          `json:"state"`
		Result      json.RawMessage `json:"result,omitempty"`
		StatusCode  int             `json:"status_code,omitempty"`
		OutcomeCode string          `json:"outcome_code,omitempty"`
		RetryAfter  string          `json:"retry_after,omitempty"`
	}{string(out.State), out.Result, statusCode, out.OutcomeCode, out.ResponseRetryAfter})
}

func jsonOrEmpty(m map[string]string) json.RawMessage {
	if len(m) == 0 {
		return json.RawMessage("{}")
	}
	b, _ := json.Marshal(m)
	return b
}

// base64Decode wraps base64.StdEncoding with an explicit error so the
// synth handler stays readable. Callers MUST reject malformed bodies
// — a forged body_b64 could otherwise smuggle arbitrary bytes into
// the runner envelope (the runner's JSON parser only sees the body,
// not the encoding we used).
func base64Decode(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(s)
}

// batchDispatchRequest is the wire shape schedd posts to
// /v1/invocations:dispatch_batch. One app, one source tag, N
// records; the gateway walks each record and calls Invoke().
//
// Source tag: the dispatch tick sets source='esm' for trigger-driven
// batches so downstream metering + audit distinguish them from
// async_invoke / queue / cron.
type batchDispatchRequest struct {
	InvocationID string                `json:"invocation_id"`
	AppID        string                `json:"app_id"`
	AccountID    string                `json:"account_id,omitempty"`
	Source       string                `json:"source"`
	TriggerID    string                `json:"trigger_id"`
	Records      []batchDispatchRecord `json:"records"`
	// Delivery "batch" invokes the function once for every record
	// (ADR-1321); empty keeps one invocation per record.
	Delivery string `json:"delivery,omitempty"`
}

// batchDispatchRecord is one trigger-delivered record's envelope.
// ItemIdentifier is the broker-side handle the dispatcher will
// pass to poller.Ack/Nack. PayloadB64 is base64 to keep the
// envelope JSON-safe (binary payloads are valid).
type batchDispatchRecord struct {
	ItemIdentifier             string            `json:"item_identifier"`
	InvocationID               string            `json:"invocation_id,omitempty"`
	InvocationAttempt          int               `json:"invocation_attempt,omitempty"`
	InvocationReplayGeneration int64             `json:"invocation_replay_generation,omitempty"`
	PayloadB64                 string            `json:"payload_b64"`
	Headers                    map[string]string `json:"headers"`
	Metadata                   map[string]any    `json:"metadata"`
}

// batchDispatchResponse is the per-record outcome array the
// schedd's dispatch tick uses to drive trigger_records state
// transitions (commit #14 + #15).
//
// Status:
//
//	"succeeded"     function returned 2xx; no batchItemFailures
//	                entry for this id
//	"retry"         function returned non-2xx OR
//	                ReportBatchItemFailures listed this id;
//	                attempts < max_attempts
//	"dead_letter"   attempts >= max_attempts OR poison_record
//	"broker_error"  invoke itself failed (no result to parse)
//
// The schedd uses this array verbatim — no extra server-side state.
type batchDispatchResponse struct {
	Results []batchDispatchResult `json:"results"`
}

// batchDispatchResult mirrors one Records[i] entry with the
// terminal status. Error is omitted on success.
//
// Code (audit #8) is a stable machine-readable string the schedd
// can switch on instead of substring-matching Error. Mirrors
// api.Problem.Code; the values below are the dispatch-specific
// subset:
//
//	"payload_b64_invalid"   payload base64 decode failed
//	"invoke_error"          dispatcher.Invoke returned err
//	"response_malformed"    function response parse failed
//	"function_failed"       function reported batchItemFailure
//	"function_state_<X>"    function returned non-succeeded state
//
// schedd's classifyDLQReason prefers Code and falls back to
// Error substring matching only when Code is empty (older gateway
// versions).
type batchDispatchResult struct {
	ItemIdentifier string `json:"item_identifier"`
	Status         string `json:"status"`
	DeploymentID   string `json:"deployment_id,omitempty"`
	Error          string `json:"error,omitempty"`
	Code           string `json:"code,omitempty"`
}

// batchDispatchPerRecordTimeout bounds each per-record Invoke
// call inside handleInvocationDispatchBatch. Audit round 2
// finding #4 (PR #910): a single stuck Invoke (e.g. function
// hangs forever, dispatcher blocks waiting on a wake that never
// completes) used to block the loop indefinitely; we now wrap
// each Invoke in a 30s context.WithTimeout. On per-record
// timeout the record is marked Status="retry",
// Code="invoke_timeout" so the schedd's retry FSM can advance
// attempts and only escalate to dead_letter when the
// per-trigger max_attempts budget is exhausted.
//
// Implemented as `var` (not `const`) so tests in the same
// package can shrink the timeout via a package-local override.
// Production code reads the var; tests write it.
var batchDispatchPerRecordTimeout = 30 * time.Second

// batchDispatchTotalTimeout bounds the entire
// handleInvocationDispatchBatch handler. Audit round 2 finding
// #4 (PR #910): a 1000-record batch held the gateway HTTP
// request for the whole loop duration. We now wrap the loop in
// a 5-minute context.WithTimeout so a stuck Invoke can't pin
// the gateway for hours. On total timeout, the remaining
// unprocessed records are marked Status="retry",
// Code="batch_timeout" so the schedd Nacks them and re-delivers
// them on the next tick.
//
// 5 minutes is well above the hot-path latency (sub-second per
// record for warm apps) but well below the schedd's
// gatewayHTTPClient timeout — if a batch needs > 5min the
// dispatch is broken in a way that retrying is the right move,
// not waiting forever.
//
// Implemented as `var` (not `const`) so tests in the same
// package can shrink the timeout via a package-local override.
// Production code reads the var; tests write it.
var batchDispatchTotalTimeout = api.TriggerBatchTimeout

// handleInvocationDispatchBatch is the trigger-driven batch path.
//
// Wire flow:
//
//  1. schedd posts the batch envelope to /v1/invocations:dispatch_batch
//     (one HTTP request per dispatch tick).
//  2. gateway decodes the envelope, walks each record, calls
//     s.dispatcher.Invoke() per record (NOT the AWS Lambda ESM
//     semantic of one invocation handling N records — see
//     dispatchBatchRecord below for why).
//  3. After each Invoke returns, parseBatchFailures() reads the
//     function's response body for `batchItemFailures[]` and
//     computes per-record status (succeeded / retry / dead_letter).
//  4. gateway returns the per-record status array to schedd.
//
// Per-record semantics (NOT Lambda ESM): the handler is
// single-threaded — N sequential function invocations per
// batch, each paying its own wake gate + admission cost. The
// schedd's HTTP client is held for the entire batch duration.
// Audit round 2 finding #4 (PR #910) documents this explicitly
// because a future maintainer reading the dispatch path expects
// Lambda ESM "one VM serves N records" — that is NOT what this
// code does today. A future PR can batch-encode and short-circuit
// Invoke() if a target VM is already RUNNING; that change is
// out of scope here.
//
// Safety rails (audit round 2 finding #4):
//
//   - Per-record 30s timeout (batchDispatchPerRecordTimeout):
//     wraps each Invoke call. On timeout, the record is marked
//     Status="retry", Code="invoke_timeout".
//   - Total-batch 5min timeout (batchDispatchTotalTimeout):
//     wraps the entire loop. On timeout, unprocessed records
//     are marked Status="retry", Code="batch_timeout" and the
//     gateway returns a partial 200 with the marked results —
//     schedd Nacks the unprocessed items and re-delivers on
//     the next tick.
//
// Why we don't add InvokeBatch to SynthDispatcher: the VM lifecycle
// is single-wake per record, and Invoke() is already rate-limited
// + plan-quota'd per app. Walking each record through Invoke
// reuses the existing admission gate (the per-app concurrency cap
// stays load-bearing) without doubling the dispatcher contract.
func (s *SynthServer) handleInvocationDispatchBatch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req batchDispatchRequest
	if err := decodeSynthJSON(w, r, &req, synthBatchInvocationBodyMaxBytes); err != nil {
		writeSynthDecodeError(w, err)
		return
	}
	if req.AppID == "" || req.InvocationID == "" {
		http.Error(w, "app_id + invocation_id required", http.StatusBadRequest)
		return
	}
	if s.requireSchedulerToken(w, r, req.AppID, "synth_batch") {
		return
	}
	// ADR-119 — per-app 'internal_only' gate runs BEFORE the
	// per-record loop so a forged schedd (or anything else in
	// the faas group) cannot invoke an internal_only app via
	// /v1/invocations:dispatch_batch. The batch envelope carries
	// ONE appID across all records, so the gate is per-batch
	// (not per-record). Same verifier + same metric + same audit
	// vocabulary as the HTTP-front-door side; the only
	// difference is the "from" field is "synth_batch" instead
	// of "synth" so dashboards can split the two surfaces.
	if s.applySynthIngressPolicy(w, r, req.AppID, "synth_batch") {
		return
	}
	if len(req.Records) == 0 {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(batchDispatchResponse{Results: []batchDispatchResult{}})
		return
	}
	s.log.Debug("gateway synth: batch dispatched",
		"inv", logsanitize.Field(req.InvocationID),
		"app_id", logsanitize.Field(req.AppID),
		"source", logsanitize.Field(req.Source),
		"trigger_id", logsanitize.Field(req.TriggerID),
		"records", len(req.Records))
	remoteCtx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
	batchCtx, batchSpan := otel.GetTracerProvider().Tracer("gregale/trigger").Start(remoteCtx, "gregale.trigger.batch",
		oteltrace.WithSpanKind(oteltrace.SpanKindServer),
		oteltrace.WithAttributes(
			attribute.String("gregale.trigger.kind", req.Source),
			attribute.Int("gregale.batch.size", len(req.Records)),
		),
	)
	defer batchSpan.End()

	// Audit round 2 finding #4: wrap the whole loop in a
	// 5-minute timeout so a stuck Invoke can't pin the gateway
	// for hours. The ctx is derived from r.Context() so
	// client-side disconnects still cancel the loop. A batch for an
	// app with a long invocation timeout always has room for at least
	// one whole record (ADR-1180).
	recordTimeout := s.batchRecordTimeout(batchCtx, req.AppID)
	totalTimeout := max(batchDispatchTotalTimeout, recordTimeout)
	ctx, cancel := context.WithTimeout(batchCtx, totalTimeout)
	defer cancel()

	results := make([]batchDispatchResult, 0, len(req.Records))
	// Batch delivery (ADR-1321) answers every record with one invocation;
	// otherwise each record is invoked on its own below.
	perRecord := req.Records
	if batchDeliveryEligible(req) {
		results, perRecord = s.dispatchBatchAsOneInvocation(ctx, req, recordTimeout), nil
	}
	for _, rec := range perRecord {
		if ctx.Err() != nil {
			// Total-batch timeout fired (or client disconnected).
			// Mark every remaining record with batch_timeout so
			// schedd Nacks them and re-delivers on the next tick.
			// Without this, the loop would just stop and the
			// schedd would have no idea which records were
			// processed vs dropped.
			results = append(results, batchDispatchResult{
				ItemIdentifier: rec.ItemIdentifier,
				Status:         batchDispatchStatusRetry,
				Error:          "batch_timeout: handler exceeded " + totalTimeout.String(),
				Code:           "batch_timeout",
			})
			continue
		}
		results = append(results, s.dispatchBatchRecordWithin(ctx, req, rec, recordTimeout))
	}
	var succeeded, retry, deadLetter int
	for _, result := range results {
		switch result.Status {
		case batchDispatchStatusSucceeded:
			succeeded++
		case batchDispatchStatusRetry:
			retry++
		case "dead_letter":
			deadLetter++
		}
	}
	batchSpan.SetAttributes(
		attribute.Int("gregale.trigger.succeeded", succeeded),
		attribute.Int("gregale.trigger.retry", retry),
		attribute.Int("gregale.trigger.dlq", deadLetter),
	)
	s.calls.Add(1)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(batchDispatchResponse{Results: results})
}

// dispatchBatchRecord handles one record inside the batch loop.
// Extracted from handleInvocationDispatchBatch so the per-record
// processing reads cleanly and the timeout wrappers stay
// localised. The handler itself stays under the 50-line cap
// CLAUDE.md enforces.
//
// Per-record 30s timeout (batchDispatchPerRecordTimeout): on
// timeout, the record is marked Status="retry",
// Code="invoke_timeout" — the schedd's retry FSM advances the
// attempts counter and only escalates to dead_letter when the
// per-trigger max_attempts budget is exhausted.
//
// Note: the per-record context is derived from the total-batch
// context (ctx), so a total-batch timeout ALSO trips the
// per-record timeout for the next iteration; ctx.Err() check
// above catches the next iteration. The two timeouts compose
// cleanly because context.WithTimeout is short-circuiting.
func (s *SynthServer) dispatchBatchRecord(ctx context.Context, req batchDispatchRequest, rec batchDispatchRecord) batchDispatchResult {
	return s.dispatchBatchRecordWithin(ctx, req, rec, s.batchRecordTimeout(ctx, req.AppID))
}

// dispatchBatchRecordWithin is dispatchBatchRecord with the per-record
// timeout already resolved for the batch's app (ADR-1180).
func (s *SynthServer) dispatchBatchRecordWithin(ctx context.Context, req batchDispatchRequest, rec batchDispatchRecord, recordTimeout time.Duration) (result batchDispatchResult) {
	invocationCtx, invocationSpan := otel.GetTracerProvider().Tracer("gregale/trigger").Start(ctx, "gregale.invocation",
		oteltrace.WithSpanKind(oteltrace.SpanKindConsumer),
		oteltrace.WithAttributes(attribute.String("gregale.trigger.kind", req.Source)),
	)
	defer func() {
		invocationSpan.SetAttributes(attribute.String("gregale.invocation.outcome", result.Status))
		if result.Error != "" {
			invocationSpan.SetStatus(codes.Error, result.Code)
		} else {
			invocationSpan.SetStatus(codes.Ok, "")
		}
		invocationSpan.End()
	}()
	// Per-record timeout (audit round 2 finding #4). Wraps the
	// Invoke call so a stuck function or stuck dispatcher can't
	// pin a single record.
	var observed state.Invocation
	defer func() {
		if !observed.WorkerJobEvidence || s.workerJobEvidence == nil {
			return
		}
		result.DeploymentID = observed.ResolvedDeploymentID
		evidenceCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), api.ProjectWorkerHealthWriteTimeout)
		defer cancel()
		if err := s.workerJobEvidence(evidenceCtx, observed, result.Status); err != nil {
			s.log.Warn("worker job outcome evidence unavailable", "err", err)
		}
	}()
	recCtx, recCancel := context.WithTimeout(invocationCtx, recordTimeout)
	defer recCancel()
	var payload []byte
	if rec.PayloadB64 != "" {
		dec, err := base64Decode(rec.PayloadB64)
		if err != nil {
			return batchDispatchResult{
				ItemIdentifier: rec.ItemIdentifier,
				Status:         "dead_letter",
				Error:          "payload_b64 invalid",
				Code:           "payload_b64_invalid",
			}
		}
		payload = dec
	}
	// Synthesize a single-record invocation envelope. We
	// route via the /v1/invocations:dispatch code path in
	// spirit (same dispatcher.Invoke) but bypass the JSON
	// decoder so the headers / metadata land on the runner
	// envelope unchanged.
	inv := state.Invocation{
		ID:        req.InvocationID + "-" + rec.ItemIdentifier,
		AppID:     req.AppID,
		AccountID: req.AccountID,
		Source:    state.InvocationSource(req.Source),
		Method:    http.MethodPost,
		Path:      api.TriggerDeliveryPathPrefix + req.Source + "/" + req.TriggerID,
		Payload:   payload,
		Headers:   jsonOrEmpty(rec.Headers),
	}
	if rec.InvocationID != "" || rec.InvocationAttempt != 0 || rec.InvocationReplayGeneration != 0 {
		if _, err := uuid.Parse(rec.InvocationID); err != nil || rec.InvocationID != rec.ItemIdentifier || rec.InvocationAttempt <= 0 || rec.InvocationReplayGeneration < 0 || req.Source != "esm" {
			return batchDispatchResult{ItemIdentifier: rec.ItemIdentifier, Status: "dead_letter",
				Error: "durable invocation identity is invalid", Code: "invocation_identity_invalid"}
		}
		inv.ID, inv.Attempts = rec.InvocationID, rec.InvocationAttempt
		inv.ReplayGeneration = rec.InvocationReplayGeneration
	}
	var (
		out        state.Invocation
		statusCode int
		err        error
	)
	if statusDispatcher, ok := s.dispatcher.(StatusAwareSynthDispatcher); ok {
		out, statusCode, err = statusDispatcher.InvokeWithStatus(recCtx, req.AppID, inv)
	} else {
		out, err = s.dispatcher.Invoke(recCtx, req.AppID, inv)
	}
	observed = out
	if err != nil {
		s.log.Warn("gateway synth: invoke (batch)",
			"inv", logsanitize.Field(inv.ID),
			"item", logsanitize.Field(rec.ItemIdentifier),
			"err", logsanitize.FieldAny(err))
		// Per-record timeout: recCtx.Err() returns
		// context.DeadlineExceeded when the per-record timeout
		// fired (and NOT when only the total-batch timeout
		// fired — the next-iteration check above catches that).
		// Map it to a stable invoke_timeout Code so the schedd's
		// classifyDLQReason can switch on it instead of
		// substring-matching err.Error().
		code := "invoke_error"
		if errors.Is(recCtx.Err(), context.DeadlineExceeded) {
			code = "invoke_timeout"
		}
		return batchDispatchResult{
			ItemIdentifier: rec.ItemIdentifier,
			Status:         batchDispatchStatusRetry,
			Error:          err.Error(),
			Code:           code,
		}
	}
	// Parse the function's response body for
	// ReportBatchItemFailures. The convention is a JSON
	// envelope: {"batchItemFailures":[{"itemIdentifier":"..."}]}
	// — stolen verbatim from AWS Lambda.
	failed, parseErr := parseBatchFailures(out.Result)
	if parseErr != nil {
		s.log.Warn("gateway synth: batch failures parse",
			"item", logsanitize.Field(rec.ItemIdentifier),
			"err", parseErr)
		// Malformed function response — emit Status='retry'
		// so the schedd's retry FSM can advance attempts and
		// only escalate to dead_letter when the per-trigger
		// max_attempts budget is exhausted. review finding #5:
		// the prior code skipped straight to dead_letter on
		// the first transient 5xx, bypassing the customer's
		// retry budget entirely.
		return batchDispatchResult{
			ItemIdentifier: rec.ItemIdentifier,
			Status:         batchDispatchStatusRetry,
			Error:          "function response malformed: " + parseErr.Error(),
			Code:           "response_malformed",
		}
	}
	// Per-record status: succeeded unless the record's id is
	// in the failure list.
	if containsString(failed, rec.ItemIdentifier) {
		return batchDispatchResult{
			ItemIdentifier: rec.ItemIdentifier,
			Status:         batchDispatchStatusRetry,
			Error:          "reported in batchItemFailures",
			Code:           "function_failed",
		}
	}
	// If state==succeeded from the dispatcher, success.
	// Otherwise (e.g. function returned 5xx, dispatcher
	// captured it) it's a retry.
	// The production synth adapter preserves the downstream HTTP status
	// while leaving the durable invocation in dispatching state; the
	// schedd's single-record drain completes that row after the response.
	// A trigger batch has no second completion step, so a successful 2xx
	// response is the durable success signal. Keep the synthetic succeeded
	// state for older/fake dispatchers that do not expose status.
	if (statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices) ||
		string(out.State) == batchDispatchStatusSucceeded {
		return batchDispatchResult{
			ItemIdentifier: rec.ItemIdentifier,
			Status:         batchDispatchStatusSucceeded,
			DeploymentID:   out.ResolvedDeploymentID,
		}
	}
	status, code := batchDispatchStatusRetry, "function_state_"+string(out.State)
	if rec.InvocationID != "" && invocationRefusedInput(statusCode) {
		// docs/dead-letters.md: a queue message whose handler refused its
		// input with a 4xx is dead-lettered, not retried. A 400 was retried
		// to max_attempts like a 503 (prod 2026-11-19). 408 and 429 remain
		// retryable, as for webhook receivers. Its own code keeps the
		// dead letter from reading "max_attempts" after one attempt
		// (prod 2026-11-20); an older schedd files the unknown code as
		// poison_record, the same reason.
		status, code = "dead_letter", batchCodeRefusedInput
	}
	return batchDispatchResult{
		ItemIdentifier: rec.ItemIdentifier,
		Status:         status,
		Error:          batchFailureDetail(out.State, statusCode, out.Result),
		Code:           code,
	}
}

// batchCodeRefusedInput marks a record its handler refused with a 4xx.
const batchCodeRefusedInput = "function_refused_input"

// invocationRefusedInput reports a 4xx that retrying the same input cannot fix.
func invocationRefusedInput(statusCode int) bool {
	return statusCode >= 400 && statusCode < 500 && statusCode != http.StatusRequestTimeout && statusCode != http.StatusTooManyRequests
}

// batchFailureDetailMaxBytes bounds the response excerpt a dead letter keeps.
const batchFailureDetailMaxBytes = 300

// batchFailureDetail names what the function answered. A dead letter said
// only "max_attempts: function state=failed", without the status or the
// handler's message (prod 2026-11-19); the invocation record of the same
// delivery already kept "application returned HTTP 404: {…}".
func batchFailureDetail(state any, statusCode int, result []byte) string {
	detail := fmt.Sprintf("function state=%v", state)
	if statusCode != 0 {
		detail = fmt.Sprintf("function returned HTTP %d", statusCode)
	}
	excerpt := strings.TrimSpace(string(result))
	if excerpt == "" {
		return detail
	}
	if len(excerpt) > batchFailureDetailMaxBytes {
		excerpt = strings.ToValidUTF8(excerpt[:batchFailureDetailMaxBytes], "") + "…"
	}
	return detail + ": " + excerpt
}

// batchFailuresEnvelope is the function's response shape for
// partial-failure reporting. Stolen verbatim from AWS Lambda's
// ReportBatchItemFailures contract:
//
//	{
//	  "batchItemFailures": [
//	    {"itemIdentifier": "id-1"},
//	    {"itemIdentifier": "id-2"}
//	  ]
//	}
//
// Empty/missing batchItemFailures ⇒ all records succeeded. We
// accept any extra top-level fields the function returns (SDKs
// sometimes add metadata) and ignore them.
type batchFailuresEnvelope struct {
	BatchItemFailures []batchFailureItem `json:"batchItemFailures"`
}

// batchFailureItem is one entry in batchFailuresEnvelope.
// ItemIdentifier is the SourceRecord.ItemIdentifier the dispatcher
// passed to the function (so the function needs to echo it back).
type batchFailureItem struct {
	ItemIdentifier string `json:"itemIdentifier"`
}

// parseBatchFailures decodes the function's response body and
// returns the list of item identifiers the function reported as
// failed.
//
// Acceptable shapes:
//
//   - {"batchItemFailures":[{"itemIdentifier":"..."}]}
//   - []byte("null")            → empty slice, no error
//   - []byte("")                 → empty slice, no error
//   - {}                         → empty slice, no error
//   - any other valid JSON value → empty slice, no error
//
// Errors:
//
//   - malformed JSON              → wrapped error
//   - batchItemFailures not array → error (poison_record)
//
// Idempotency: callers treat empty slice as "all succeeded" so
// the empty-body case is the success path.
func parseBatchFailures(body []byte) ([]string, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return []string{}, nil
	}
	var root json.RawMessage
	if err := json.Unmarshal(trimmed, &root); err != nil {
		return nil, fmt.Errorf("parseBatchFailures: %w", err)
	}
	// Only an object can carry the partial-failure member. Scalars, arrays,
	// and null are valid successful function responses and therefore mean that
	// no records were reported as failed.
	if len(root) == 0 || root[0] != '{' {
		return []string{}, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(root, &fields); err != nil {
		return nil, fmt.Errorf("parseBatchFailures: %w", err)
	}
	raw, ok := fields["batchItemFailures"]
	if !ok {
		return []string{}, nil
	}
	if first := bytes.TrimSpace(raw); len(first) == 0 || first[0] != '[' {
		return nil, errors.New("parseBatchFailures: batchItemFailures must be an array")
	}
	var env batchFailuresEnvelope
	if err := json.Unmarshal(root, &env); err != nil {
		return nil, fmt.Errorf("parseBatchFailures: batchItemFailures: %w", err)
	}
	out := make([]string, 0, len(env.BatchItemFailures))
	for _, it := range env.BatchItemFailures {
		if it.ItemIdentifier != "" {
			out = append(out, it.ItemIdentifier)
		}
	}
	return out, nil
}

// containsString is a tiny helper for the per-record failure
// check. Linear scan is fine — batches cap at the per-plan
// TriggerBatchSizeMax (5000 max, 500 typical for Pro).
func containsString(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

func (s *SynthServer) applyExclusiveServiceAuth(w http.ResponseWriter, r *http.Request, c exclusivework.Claim) bool {
	if s.internalSvcVerifier == nil {
		http.Error(w, "exclusive operation verifier is not configured", http.StatusInternalServerError)
		return true
	}
	tok, ok := bearerFromHeader(r)
	if !ok {
		http.Error(w, "exclusive operation requires service token", http.StatusForbidden)
		return true
	}
	service, err := s.internalSvcVerifier.Verify(r.Context(), tok)
	if err != nil || service != "schedd" || c.OperationID == "" || c.AccountID == "" || c.Generation < 1 {
		http.Error(w, "exclusive operation token or claim is invalid", http.StatusForbidden)
		return true
	}
	return false
}

// WithWorkerJobEvidence persists the final classification, including reported partial failures.
func (s *SynthServer) WithWorkerJobEvidence(record func(context.Context, state.Invocation, string) error) *SynthServer {
	s.workerJobEvidence = record
	return s
}

// ErrInvocationResultTooLarge reports a workflow step or operation whose
// handler returned more than its result limit. The handler already ran, so
// the dispatch is permanent, not a retry (2026-11-29 async review).
var ErrInvocationResultTooLarge = errors.New("invocation result too large")

// InvocationResultTooLargeCode is the problem code schedd records on such an
// invocation's last error.
const InvocationResultTooLargeCode = "invocation_result_too_large"

// writeSynthDispatchFailure answers a dispatch the runner never received. The
// status stays 502 so schedd keeps treating it as retryable. When the cause is
// a customer-facing problem (for example plan_limit_concurrency while an older
// pinned revision cannot get a slot), its code and detail travel as
// problem+json so the invocation or workflow step can record the reason
// instead of a bare "gateway returned 502" (production-us hunt #9, H9-153).
// Other errors keep the plain-text body schedd never surfaces.
func writeSynthDispatchFailure(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrInvocationResultTooLarge) {
		// The handler ran and finished; only its result is unusable. A 4xx
		// makes schedd end the invocation instead of running it again.
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = json.NewEncoder(w).Encode(struct {
			Code   string `json:"code"`
			Detail string `json:"detail,omitempty"`
			Status int    `json:"status"`
		}{Code: InvocationResultTooLargeCode, Detail: err.Error(), Status: http.StatusUnprocessableEntity})
		return
	}
	var p *api.Problem
	if !errors.As(err, &p) || p == nil || p.Code == "" {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(http.StatusBadGateway)
	_ = json.NewEncoder(w).Encode(struct {
		Code   string `json:"code"`
		Title  string `json:"title,omitempty"`
		Detail string `json:"detail,omitempty"`
		Status int    `json:"status"`
	}{Code: p.Code, Title: p.Title, Detail: p.Detail, Status: p.Status})
}
