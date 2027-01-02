// Command outboundd is the explicit request-aware gateway for configured
// third-party integrations. Workloads opt in by calling /i/{integration_id}/;
// it is not a transparent packet proxy.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/aidev"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apidgrpc"
	"github.com/onebox-faas/faas/pkg/capflags"
	"github.com/onebox-faas/faas/pkg/credhash"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/outbound"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/sealdomain"
	"github.com/onebox-faas/faas/pkg/state"
	agentcontextstore "github.com/onebox-faas/faas/pkg/state/agentcontexts"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/trace"
	"github.com/onebox-faas/faas/pkg/wire"
)

// outboundd can hand off to a second generation on `systemctl reload`
// (ADR-1736, ADR-20261128150000), so a release does not cut AI calls that
// run for minutes. The hand-off and the cache snapshot need
// FAAS_OUTBOUNDD_HANDOFF_ENABLED=1 (faas_outboundd_handoff_enabled, on by
// default); the binary answers --handoff-capable either way, and the converge
// only reloads it when the switch is on.
func main() { wire.HandoffDaemon("outboundd", run) }

func run(ctx context.Context, log *slog.Logger) error {
	// stopping is the unit's SIGTERM. ctx also ends once a hand-off
	// successor serves: this generation's workers stop and its listeners
	// close while its requests finish.
	stopping := ctx
	ctx, endGeneration := context.WithCancel(ctx)
	defer endGeneration()
	// ADR 20261029202403 amendment 1: the outbound credential ring: outboundd checks integration and AI
	// access tokens.
	if err := credhash.Install(os.Getenv, credhash.FamilyOutbound); err != nil {
		return fmt.Errorf("outboundd: %w", err)
	}
	ops := wire.NewOpsMetrics("outboundd")
	var retainedSpansAcc *gateway.SpansAccumulator
	var retainedSpansWriter *apidgrpc.SpansWriterClientImpl
	if os.Getenv("FAAS_OTEL_SPANS_WRITER_ENABLED") != "false" {
		retainedSpansAcc = gateway.NewSpansAccumulator()
		target := outboundSpansWriterTarget(os.Getenv)
		var dialErr error
		retainedSpansWriter, dialErr = apidgrpc.DialSpansWriter(ctx, target, nil)
		if dialErr != nil {
			return fmt.Errorf("outboundd: dial apid spans writer at %q: %w", target, dialErr)
		}
	}

	var traceShutdown func(context.Context) error
	var traceErr error
	if retainedSpansAcc != nil {
		traceShutdown, traceErr = trace.InitTracerWithRegistryAndExporters(
			ctx, "outboundd", wire.Version, log, ops.Registry(), ops.MetricPrefix(),
			gateway.NewRetainedServiceSpansExporter(retainedSpansAcc, log),
		)
	} else {
		traceShutdown, traceErr = trace.InitTracerWithRegistry(ctx, "outboundd", wire.Version, log, ops.Registry(), ops.MetricPrefix())
	}
	if traceErr != nil {
		if retainedSpansWriter != nil {
			_ = retainedSpansWriter.Close()
		}
		return fmt.Errorf("outboundd: init tracing: %w", traceErr)
	}
	var retainedFlushCancel context.CancelFunc
	var retainedFlushDone chan struct{}
	if retainedSpansAcc != nil && retainedSpansWriter != nil {
		flushInterval := 30 * time.Second
		if value := os.Getenv("FAAS_OTEL_FLUSH_INTERVAL"); value != "" {
			if parsed, parseErr := time.ParseDuration(value); parseErr == nil && parsed > 0 {
				flushInterval = parsed
			} else {
				log.Warn("outboundd: invalid OTel flush interval; using default", "value", value)
			}
		}
		flushCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		retainedFlushCancel = cancel
		retainedFlushDone = make(chan struct{})
		go func() {
			defer close(retainedFlushDone)
			if err := retainedSpansAcc.RunFlushLoop(flushCtx, gateway.FlushLoopConfig{
				Interval: flushInterval,
				// The target names the calling app, so an outbound call's
				// span lands in its caller's rows only (tracing tenancy T4).
				WriteTargetFn: func(writeCtx context.Context, traceID string, summaryJSON []byte, target gateway.SpanTarget) (string, int64, error) {
					return retainedSpansWriter.WriteSummary(writeCtx, target.Request(traceID, summaryJSON))
				},
				Log: log,
				MaxSpansPerTrace: func(string) int {
					return api.MustLimitsFor(api.PlanScale).DebugTelemetrySpansPerTrace
				},
			}); err != nil {
				log.Error("outboundd: retained spans flush loop exited", "err", err)
			}
		}()
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		if err := traceShutdown(shutdownCtx); err != nil {
			log.Warn("outboundd: trace shutdown failed", "err", err)
		}
		cancel()
		if retainedFlushCancel != nil {
			retainedFlushCancel()
			select {
			case <-retainedFlushDone:
			case <-time.After(6 * time.Second):
				log.Warn("outboundd: timed out draining retained spans")
			}
		}
		if retainedSpansWriter != nil {
			_ = retainedSpansWriter.Close()
		}
	}()
	wire.BootStamps(ctx, "outboundd", ops)
	wire.RegisterDefaultOps(ops)

	cfg, err := LoadConfig(defaultConfigPath())
	if err != nil {
		return err
	}
	if err := cfg.ApplyRelayEnv(os.Getenv); err != nil {
		return err
	}
	pool, err := db.OpenWithAppName(ctx, cfg.DBURL, "outboundd")
	if err != nil {
		return fmt.Errorf("outboundd: open db: %w", err)
	}
	defer pool.Close()
	// ADR-190 follow-up: export this pool's live statistics so the
	// DaemonMaxConnections cap above is measurable rather than arithmetic.
	wire.RegisterPoolMetrics(ops, pool)
	configured, err := cfg.Policies(os.Getenv)
	if err != nil {
		return err
	}
	aiGatewayFlags, err := startPlatformFlags(ctx, cfg, pool, log)
	if err != nil {
		return err
	}
	if ids := AIIntegrationsWhileGatewayOff(configured, aiGatewayFlags.Snapshot().GloballyEnabled(platformflags.AIGateway)); len(ids) > 0 {
		log.Warn("outbound AI gateway is off; these operator AI integrations return 503 until the ai_gateway platform flag is on", "integrations", ids)
	}
	identityVerifier, err := cfg.IdentityVerifier(configured)
	if err != nil {
		return fmt.Errorf("outboundd: workload identity: %w", err)
	}
	var executionIdentityVerifier outbound.ExecutionIdentityVerifier
	if identityVerifier != nil {
		var ok bool
		executionIdentityVerifier, ok = identityVerifier.(outbound.ExecutionIdentityVerifier)
		if !ok {
			return fmt.Errorf("outboundd: workload identity verifier does not support Runs")
		}
	}
	managedAuthorizations := make(map[string]string)
	needCustomerCredentials := false
	customerCredentialIDs := make([]string, 0)
	for _, item := range configured {
		if err := outbound.EnsureIntegration(ctx, pool, item.Record); err != nil {
			return fmt.Errorf("outboundd: provision integration %s: %w", item.Record.Policy.ID, err)
		}
		if item.providerAuthorization != "" {
			managedAuthorizations[item.Record.Policy.ID] = item.providerAuthorization
		}
		if item.Record.Policy.CredentialSource == outbound.CredentialSourceCustomerSealed {
			needCustomerCredentials = true
			customerCredentialIDs = append(customerCredentialIDs, item.Record.Policy.ID)
		}
	}
	resolver, err := outbound.NewPostgresResolver(pool)
	if err != nil {
		return err
	}
	backend, err := outbound.NewPostgresBackend(pool)
	if err != nil {
		return err
	}
	executionAuthorizer, err := outbound.NewPostgresExecutionAuthorizer(pool)
	if err != nil {
		return err
	}
	handler, err := outbound.NewHandler(resolver, backend, nil)
	if err != nil {
		return err
	}
	if err := handler.SetManagedAuthorizations(managedAuthorizations); err != nil {
		return fmt.Errorf("outboundd: managed provider authorization: %w", err)
	}
	// ADR 20261022111812: customer credentials open with the outbound seal
	// domain identity once the seal_domains role stages it, and with the
	// fleet identity (and either one's previous twin) until the domain is
	// contracted: the seal_domains role then drops the fleet credential
	// and unsets its path.
	domainPath := os.Getenv("FAAS_SEAL_DOMAIN_OUTBOUND_IDENTITY_PATH")
	fleetPath := os.Getenv("FAAS_FLEET_AGE_IDENTITY_PATH")
	domainLoaded, err := outboundSealDomainLoaded(domainPath)
	if err != nil {
		return err
	}
	sealdomain.RegisterLoaded(ops.Registry(), sealdomain.Outbound, domainLoaded)
	if domainPath != "" || fleetPath != "" {
		identities, err := sealdomain.LoadReaderIdentities(domainPath, fleetPath)
		if err != nil {
			return fmt.Errorf("outboundd: load customer credential identities: %w", err)
		}
		credentialResolver, err := outbound.NewPostgresSealedCredentialResolver(pool, identities, customerCredentialIDs)
		if err != nil {
			return fmt.Errorf("outboundd: customer credential resolver: %w", err)
		}
		handler.CredentialResolver = credentialResolver
		log.Info("outbound customer credential identities loaded", "domain_identity", domainLoaded, "fleet_identity", fleetPath != "", "identities", len(identities))
	} else if needCustomerCredentials {
		return errors.New("outboundd: customer-sealed credentials require FAAS_SEAL_DOMAIN_OUTBOUND_IDENTITY_PATH or FAAS_FLEET_AGE_IDENTITY_PATH")
	}
	handler.SimulationHandler = &outbound.SimulationHandler{Store: state.NewPgStore(pool)}
	handler.IdentityVerifier = identityVerifier
	handler.ExecutionIdentityVerifier = executionIdentityVerifier
	handler.ExecutionAuthorizer = executionAuthorizer
	agentRunsOn := cfg.AgentRuns(os.Getenv)
	log.Info("outbound agent runs", "enabled", agentRunsOn)
	var capabilityMetrics *outbound.CapabilityMetrics
	if agentRunsOn || sandboxMCPEnabled() {
		if capabilityMetrics, err = outbound.NewCapabilityMetrics(ops.Registry()); err != nil {
			return fmt.Errorf("outboundd: register capability metrics: %w", err)
		}
	}
	if sandboxMCPEnabled() {
		if handler.SandboxMCP, err = outbound.NewSandboxMCPGateway(handler, agentstore.New(pool), capabilityMetrics); err != nil {
			return fmt.Errorf("outboundd: %w", err)
		}
		log.Info("capability gateway: sandbox sessions are on")
	}
	if sandboxSelfServiceEnabled() {
		if handler.SandboxSelf, err = outbound.NewSandboxSelfService(outboundApidURL(os.Getenv)); err != nil {
			return fmt.Errorf("outboundd: FAAS_OUTBOUND_APID_URL: %w", err)
		}
		log.Info("sandbox self-service is on")
	}
	if agentRunsOn {
		agentRuns, err := outbound.NewPostgresAgentRuns(pool)
		if err != nil {
			return err
		}
		handler.AgentRunAuthorizer, handler.AgentRunSpend = agentRuns, agentRuns
		tools, err := capabilityTools(os.Getenv, pool, log)
		if err != nil {
			return err
		}
		// The zero value is disabled. Keep its name for rollback decisions
		// without registering metrics or touching any search integration.
		search := &outbound.WebSearch{}
		if webSearchEnabled() {
			search, err = outbound.NewWebSearch(handler, agentRuns, ops.Registry())
			if err != nil {
				return fmt.Errorf("outboundd: web search: %w", err)
			}
		}
		tools = append(tools, search)
		capabilities, err := outbound.NewCapabilityGateway(agentRuns, tools, capabilityMetrics)
		if err != nil {
			return err
		}
		if largeResultsEnabled(os.Getenv) {
			if capabilities.Results, err = outbound.NewAgentToolResults(ops.Registry()); err != nil {
				return fmt.Errorf("outboundd: %w", err)
			}
			log.Info("capability gateway: large results are kept and shortened")
		}
		capabilities.Questions = agentRuns
		if agentMemoryEnabled() {
			capabilities.Memory = agentRuns
			log.Info("capability gateway: agent memory is on")
		}
		if agentCallerToolsEnabled() {
			capabilities.CallerTools = agentRuns
			log.Info("capability gateway: caller tools are on")
		}
		if agentConnectionsEnabled() {
			if capabilities.Connections, err = outbound.NewAgentConnections(handler, agentRuns); err != nil {
				return fmt.Errorf("outboundd: %w", err)
			}
			signIns, err := startTenantSignIns(ctx, pool, domainPath, fleetPath, log)
			if err != nil {
				return fmt.Errorf("outboundd: %w", err)
			}
			if signIns != nil {
				capabilities.Connections.Grants = signIns
			}
			log.Info("capability gateway: connections are on")
		}
		handler.Capabilities = capabilities
	}
	if !cfg.AgentRunsEnabled || !agentConnectionsEnabled() {
		startTenantEndings(ctx, pool, domainPath, fleetPath, log)
	}
	if cfg.WorkflowOutboundEnabled || os.Getenv("FAAS_WORKFLOW_OUTBOUND_ENABLED") == "1" {
		authorizer, err := outbound.NewPostgresWorkflowAuthorizer(pool)
		if err != nil {
			return err
		}
		handler.WorkflowAuthorizer = authorizer
	}
	outboundMetrics, err := outbound.NewMetrics(ops.Registry())
	if err != nil {
		return fmt.Errorf("outboundd: register metrics: %w", err)
	}
	handler.Metrics = outboundMetrics
	handler.Log = log
	handler.MaxBodyBytes = cfg.MaxBodyBytes
	// ADR-20261219084814 §5: a customer refused by an AI limit its tenant
	// plan set gets its plan page link, minted by apid's Auth service.
	// Dialing never blocks; without apid the field is left out.
	if authClient, dialErr := apidgrpc.DialAuth(ctx, outboundAuthTarget(os.Getenv), nil); dialErr != nil {
		log.Warn("outboundd: tenant upgrade links off", "err", dialErr)
	} else {
		defer func() { _ = authClient.Close() }()
		handler.TenantUpgradeLinks = apidgrpc.TenantUpgradeLinks{Auth: authClient}
	}
	// ADR-1700: the gate and rollout are the live ai_gateway platform flag.
	handler.AIGatewayFlags = aiGatewayFlags
	// ADR-20261218233807 §4–5: AI calls of context runs become turns while
	// the agent-contexts capability is on for the account.
	capabilityFlags, err := capflags.Load(aiGatewayFlags.Snapshot)
	if err != nil {
		return fmt.Errorf("outboundd: load capability catalog: %w", err)
	}
	contextStore := agentcontextstore.New(pool)
	handler.AgentContextTurns = contextStore
	handler.AgentContextPins = contextStore
	handler.AgentContextsEnabled = func(accountID string, plan api.Plan) bool {
		return capabilityFlags.Enabled(api.AgentContextsCapability, platformflags.Subject{AccountID: accountID, Plan: string(plan)})
	}
	// ADR-20261225073835 §6: a mission's model calls stop at its budget.
	if handler.MissionStops, err = outbound.NewPostgresMissionStops(pool); err != nil {
		return err
	}
	handler.MissionStopEnabled = func(accountID string, plan api.Plan) bool {
		return outbound.MissionModelStopEnabled(aiGatewayFlags.Snapshot(), accountID, plan)
	}
	handler.Development = aidev.New(pool)
	// The subject carries the plan, as apid's check does, so a flag rule
	// targeted by plan decides the same way in both daemons. Callers read
	// the plan with their own rows; this never queries.
	backend.ComparisonEnabled = func(account string, plan api.Plan) bool {
		return aiGatewayFlags.Enabled(platformflags.AIGatewayModelComparisons, platformflags.Subject{AccountID: account, Plan: string(plan)})
	}
	_, flagVersion, _ := aiGatewayFlags.Snapshot().Definition(platformflags.AIGateway)
	log.Info("outbound AI gateway release gate", "enabled", aiGatewayFlags.Snapshot().GloballyEnabled(platformflags.AIGateway),
		"platform_flag_version", flagVersion)
	// ADR-990: AI fallback routes are served on relay connections.
	if handler.Routes, err = outbound.NewPostgresRouteResolver(pool); err != nil {
		return err
	}
	// ADR 20261114180740: managed prompts are served on the same callers.
	if handler.Prompts, err = outbound.NewPostgresPromptResolver(pool); err != nil {
		return err
	}
	// ADR-20261128150000: the caches the previous generation handed over,
	// only while the hand-off is switched on.
	handoffOn := handoffEnabled(os.Getenv)
	cacheDir := os.Getenv("FAAS_OUTBOUNDD_CACHE_SNAPSHOT_DIR")
	if !handoffOn {
		// A snapshot written while the switch was on is never read now:
		// delete it rather than keep cached responses in tmpfs.
		outbound.RemoveCacheSnapshot(cacheDir)
		cacheDir = ""
	}
	if loaded, err := handler.LoadCacheSnapshot(cacheDir, time.Now()); err != nil {
		log.Warn("outboundd: cache snapshot not loaded; starting with empty caches", "err", err)
	} else if loaded > 0 {
		log.Info("outboundd: loaded the previous generation's caches", "responses", loaded)
	}
	go runAIUsagePrune(ctx, backend, log)
	// ADR-20261223121730 amendment 2: calls of a gateway host that died are
	// settled from their leases.
	lostCallWorker := &outbound.AILostCallWorker{Backend: backend, Metrics: outboundMetrics, Log: log}
	go lostCallWorker.Run(ctx)
	// ADR-997: replays recorded by apid run through this daemon's handler.
	replayWorker := &outbound.AIReplayWorker{Store: backend, Handler: handler, Log: log}
	go replayWorker.Run(ctx)
	// ADR-20261210083758: sandbox browser extractions ask the account's
	// model through this daemon's handler.
	if sandboxExtractEnabled(os.Getenv) {
		startSandboxExtractWorker(ctx, pool, handler, log)
	}
	// ADR-20261224201500: facts finished agent runs teach their agent.
	if err := startAgentMemoryWorker(ctx, ops, backend, handler, log); err != nil {
		return err
	}
	// ADR-20261222121500 amendment 8: a model grades a sample of them.
	if err := startAgentScoringWorker(ctx, ops, backend, handler, log); err != nil {
		return err
	}
	if sandboxDesktopRunEnabled(os.Getenv) {
		startSandboxDesktopRunWorker(ctx, pool, handler, log)
	}
	// ADR-1340: model canaries are judged here and rolled back when they do
	// worse than their route's first target.
	canaryEvaluator := &outbound.AIRouteCanaryEvaluator{Store: backend, Prompts: backend, Metrics: outboundMetrics, Log: log}
	go canaryEvaluator.Run(ctx)
	// ADR-1431: provider batches are settled here once they finish, and
	// evaluations replay captured calls against a candidate model.
	batchWorker := &outbound.AIBatchWorker{Backend: backend, Usage: backend, Handler: handler, Log: log}
	go batchWorker.Run(ctx)
	evaluationWorker := &outbound.AIEvaluationWorker{Store: backend, Handler: handler, Log: log}
	for range api.OutboundAIEvaluationWorkers {
		go evaluationWorker.Run(ctx)
	}
	evaluationScheduler := &outbound.AIEvaluationScheduler{Store: backend, Log: log}
	go evaluationScheduler.Run(ctx)
	// ADR-20261218233807 §8: proposals that ask a model to draft the edit.
	draftWorker := &outbound.AgentContextDraftWorker{Store: backend, Handler: handler, Log: log}
	go draftWorker.Run(ctx)
	// ADR-20261218233807 amendment 15: requests for suggested fixes.
	suggestWorker := &outbound.AgentContextSuggestWorker{Store: backend, Handler: handler, Log: log}
	go suggestWorker.Run(ctx)
	// ADR-20261225190000: AI summaries of a release's commits.
	summaryWorker := &outbound.ReleaseNoteSummaryWorker{Store: backend, Handler: handler, Log: log}
	for range api.ReleaseNotesSummaryWorkers {
		go summaryWorker.Run(ctx)
	}
	startAgentContextEmbeddingWorkers(ctx, pool, backend, handler, log)
	// ADR-20261218233807 §7.1: replay evaluations of context versions.
	contextEvaluationWorker := &outbound.AgentContextEvaluationWorker{Store: backend, Handler: handler, Log: log}
	go contextEvaluationWorker.Run(ctx)
	go backend.RunComparisons(ctx, handler)
	go backend.RunAgentTrials(ctx, handler)
	promptEvaluationWorker := &outbound.AIPromptEvaluationWorker{Store: backend, Handler: handler, Log: log}
	go promptEvaluationWorker.Run(ctx)
	// ADR 20261021171712: sampled calls are scored by the integration's
	// judge model, and quality drift alerts are checked.
	onlineEvaluationWorker := &outbound.AIOnlineEvaluationWorker{Store: backend, Handler: handler, Log: log}
	go onlineEvaluationWorker.Run(ctx)
	driftWorker := &outbound.AIQualityDriftWorker{Store: backend, Metrics: outboundMetrics, Log: log}
	go driftWorker.Run(ctx)
	// ADR-20261019152416: enforced GitOps candidates cannot reach the gateway,
	// so their outbound bindings are probed here and receipted for activation.
	qualificationWorker := &outbound.QualificationProbeWorker{Store: state.NewPgStore(pool), Handler: handler, Log: log}
	go qualificationWorker.Run(ctx)
	relayHandler := outbound.WithSimulationRelay(trace.HTTPHandler("outboundd-relay", handler), handler.SimulationHandler)
	relay, err := relayServer(ctx, cfg, pool, relayHandler, identityVerifier, outboundMetrics, log)
	if err != nil {
		return err
	}
	aiGatewayOn := func() bool { return aiGatewayFlags.Snapshot().GloballyEnabled(platformflags.AIGateway) }
	if err := registerAIGatewayReadiness(ops.Registry(), aiGatewayOn, relay != nil); err != nil {
		return err
	}
	if aiGatewayOn() && relay == nil {
		log.Warn("outbound AI gateway is on but the app relay is off; deployed apps cannot reach it until relay_listen and the workload-identity JWKS are set (ADR-989)")
	}
	readyProbe := &wire.ReadyzProbe{}
	pgSignal, stopPGSignal := wire.NewPGPingSignal(ctx, pool, 5*time.Second)
	readyProbe.RegisterSignal(pgSignal, stopPGSignal)
	readyProbe.SetReadyObserver(func(ready bool, reason string) {
		ops.MarkReady("outboundd", ready, reason)
	})
	defer readyProbe.Drain("outboundd", log)
	controlMux := http.NewServeMux()
	controlMux.Handle("GET /metrics", ops.Handler())
	wire.ControlMuxLite(controlMux, readyProbe.ReadyFunc(), readyProbe.ReasonFunc())
	controlMux.Handle("/", trace.HTTPHandler("outboundd", wire.HTTPMetricsHandler(ops, "http_request", handler)))
	server := &http.Server{
		Addr:         cfg.ListenAddr,
		Handler:      controlMux,
		ReadTimeout:  cfg.ReadTimeout,
		WriteTimeout: cfg.WriteTimeout,
		IdleTimeout:  cfg.IdleTimeout,
	}
	// Every listener binds here, before the check below, and is shared with
	// a hand-off successor (wire.ListenInherited).
	servers := []*drainServer{}
	if relay != nil {
		servers = append(servers, relay)
	}
	closeListeners := func() {
		for _, s := range servers {
			_ = s.listener.Close()
		}
	}
	public, err := publicServer(cfg, handler, backend, log)
	if err != nil {
		closeListeners()
		return err
	}
	if public != nil {
		servers = append(servers, public)
	}
	if cfg.MetricsAddr != "" {
		metricsMux := http.NewServeMux()
		metricsMux.Handle("/metrics", ops.Handler())
		wire.ControlMuxLite(metricsMux, nil, nil)
		metricsListener, err := wire.ListenInherited("tcp", cfg.MetricsAddr)
		if err != nil {
			closeListeners()
			return fmt.Errorf("outboundd: metrics listen %s: %w", cfg.MetricsAddr, err)
		}
		servers = append(servers, &drainServer{name: "metrics", listener: metricsListener, server: &http.Server{
			Addr:              cfg.MetricsAddr,
			Handler:           metricsMux,
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       10 * time.Second,
			WriteTimeout:      10 * time.Second,
			IdleTimeout:       30 * time.Second,
		}})
		log.Info("outboundd metrics listening", "addr", cfg.MetricsAddr)
	}
	listener, err := wire.ListenInherited("tcp", cfg.ListenAddr)
	if err != nil {
		closeListeners()
		return fmt.Errorf("outboundd: listen %s: %w", cfg.ListenAddr, err)
	}
	servers = append(servers, &drainServer{name: "control", server: server, listener: listener})
	if err := wire.RequireInheritedListenersClaimed("outboundd"); err != nil {
		closeListeners()
		return err
	}
	// All startup dependencies (config, Postgres, policy resolution, and the
	// metrics registry) are ready before the serving listener is entered. Keep
	// the daemon-level metric aligned with the /readyz contract; wire.Daemon
	// flips it back to 0 on shutdown or an early return.
	ops.MarkReady("outboundd", true, "")
	log.Info("outbound gateway listening", "addr", cfg.ListenAddr, "integrations", len(configured))
	notifyStop := wire.NotifyReadyWhen(ctx, readyProbe.ReadyFunc())
	defer notifyStop()
	defer wire.StartWatchdog(ctx, wire.NewLiveness(), ops, log)()
	var handoff <-chan struct{}
	if handoffOn {
		handoff = watchHandoffs(ctx, handler, cacheDir, log, endGeneration)
	} else {
		ignoreHandoffs(ctx, log)
	}
	return serveGeneration(stopping, ctx, handoff, servers, handler, handler, cacheDir, log)
}

// publicServer binds the public listener for access-token callers when one
// is configured (ADR-1431). It carries no control or metrics endpoints.
func publicServer(cfg *Config, handler *outbound.Handler, tokens outbound.AIAccessTokenStore, log *slog.Logger) (*drainServer, error) {
	if cfg.PublicListenAddr == "" {
		return nil, nil
	}
	listener, err := wire.ListenInherited("tcp", cfg.PublicListenAddr)
	if err != nil {
		return nil, fmt.Errorf("outboundd: public listen %s: %w", cfg.PublicListenAddr, err)
	}
	public := &outbound.PublicHandler{Handler: handler, Tokens: tokens}
	server := &http.Server{
		Addr:              cfg.PublicListenAddr,
		Handler:           trace.HTTPHandler("outboundd-public", public),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
		MaxHeaderBytes:    64 << 10,
	}
	log.Info("outbound AI gateway public listener", "addr", cfg.PublicListenAddr)
	return &drainServer{name: "public", server: server, listener: listener}, nil
}

// outbounddDrainGrace bounds how long a stopping outboundd lets in-flight
// third-party and AI calls finish, inside systemd's default 90 s stop budget.
const outbounddDrainGrace = time.Duration(api.GatewayDrainGraceSeconds) * time.Second

// aiUsagePruner removes AI usage rollups past their retention (ADR-988).
type aiUsagePruner interface {
	PruneAIUsage(context.Context) (int64, error)
}

// runAIUsagePrune deletes expired AI usage rollups at startup and hourly.
// Deletion is idempotent, so concurrent replicas need no coordination.
func runAIUsagePrune(ctx context.Context, pruner aiUsagePruner, log *slog.Logger) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		pruneCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		deleted, err := pruner.PruneAIUsage(pruneCtx)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Warn("outboundd: prune AI usage rollups", "err", err)
		} else if deleted > 0 {
			log.Info("outboundd: pruned AI usage rollups", "rows", deleted)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// outboundAuthTarget is apid's Auth socket, which FAAS_APID_AUTH_SOCKET
// overrides as for the gateways.
func outboundAuthTarget(getenv func(string) string) string {
	if getenv != nil {
		if target := getenv("FAAS_APID_AUTH_SOCKET"); target != "" {
			return target
		}
	}
	return "/run/faas/auth.sock"
}

func outboundSpansWriterTarget(getenv func(string) string) string {
	if getenv != nil {
		if target := getenv("FAAS_APID_OTEL_SPANS_WRITER_SOCKET"); target != "" {
			return target
		}
	}
	return "/run/faas/otel_spans_writer.sock"
}
