package apidserver

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/agentpayload"
	"github.com/onebox-faas/faas/pkg/agentsessions"
	"github.com/onebox-faas/faas/pkg/api"
	agentcontextsapi "github.com/onebox-faas/faas/pkg/apid/agentcontexts"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/queueleases"
	"github.com/onebox-faas/faas/pkg/apid/runtasks"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	agentcontextstore "github.com/onebox-faas/faas/pkg/state/agentcontexts"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// configureAgents wires the ADR-20261027090010 agent API. The agents
// capability (ADR-20261023115741) decides who sees it: the catalog gives it
// /v1/agents and /v1/agent-runs, and it is internal, so it is hidden from
// every account until an operator releases it. For a released account,
// without Postgres the routes answer capacity_unavailable.
func (s *server) configureAgents(pool *pgxpool.Pool) {
	h := &agents.Handler{
		Audit: func(ctx context.Context, action, accountID string, fields map[string]any) {
			s.audit.Emit(ctx, action, &accountID, fields)
		},
		Log:         s.log,
		StartStream: startSSEStream,
	}
	if s.store != nil {
		h.AppBySlug, h.Account = s.store.AppBySlug, s.store.AccountByID
		h.ImageBuilds = s.agentImageBuilds()
	}
	if pool != nil {
		keys := agentpayload.Keys{
			Recipients: func() ([]*agekey.Recipient, error) { return accountRecipients(hostSecretRecipient()) },
			Identities: func(ctx context.Context) []*agekey.Identity {
				return accountIdentitiesWith(hostIdentitiesForUnseal(ctx))
			},
		}
		h.Store = agentstore.New(pool).WithAgentPayloadKeys(keys)
		h.WorkQueues, _ = s.store.(agents.WorkQueueStore)
		if pg, ok := s.store.(*state.PgStore); ok {
			h.WorkQueues = pg.WithAgentPayloadKeys(keys)
		}
		s.agentSessions = &agentsessions.Store{Pool: pool}
	}
	s.agentContexts = &agentcontextsapi.Handler{Log: s.log, LoadApp: s.loadApp}
	if pool != nil {
		s.agentContexts.Store = agentcontextstore.New(pool)
		// ADR-20261218233807 §7.3: a suite may run a hosted agent.
		s.agentContexts.SuiteAgent = h.SuiteAgent
	}
	s.configureAgentCallbacks(h)
	s.configureObservations(h)
	s.configureHostedApprovalInbox(h)
	s.configureHostedMCP(pool, h)
	h.SchedulesEnabled = func() bool { return s.realtime.HistoryPreviewEnabled }
	s.realtime.CheckAgentSchedule = h.CheckAgentSchedule
	s.realtime.AuthorizeAgentSleep = h.AuthorizeAgentSleep
	s.agentAPI = h
}

func (s *server) workflowAgentSession(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.agentStepsAllowed(acct) {
		s.notFound(w, "no such route")
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if s.agentSessions == nil {
		api.WriteProblem(w, api.ErrCapacity("agent sessions require PostgreSQL"))
		return
	}
	h := agentsessions.Handler{Sessions: *s.agentSessions, Workflows: s.store,
		RuntimeDisabled: !s.workflowRuntimeEnabled, StartStream: startSSEStream}
	h.Serve(w, r, acct, app)
}

// configureAgentCallbacks wires ADR-20261030125501 §3's callback URLs and
// §4's toolset, whose sleeps are realtime schedules on the inbox. The
// signing key derives from the session key, which every apid replica shares;
// a callback's account must have the agents capability when it posts.
func (s *server) configureAgentCallbacks(h *agents.Handler) {
	h.PipelineCallbacks, _ = s.store.(state.ExecutionPipelineCallbackStore)
	h.PipelineToolEnabled = s.executionPipelinesEnabled && s.executionTasksEnabled && s.executionAPIEnabled && s.executionV2Enabled
	h.StartPipeline = func(ctx context.Context, acct state.Account, request api.CreateManagedExecutionWorkflowRequest, fileGrants map[string][]string, callback *state.ExecutionTaskCallback) (state.ExecutionWorkflowJob, bool, error) {
		submit := s.executionPipelineSubmitter(nil, acct)
		submit.Callback = callback
		submit.AgentFileGrants = fileGrants
		if len(fileGrants) != 0 {
			submit.AgentFiles = s.agentFileSigner()
			submit.FileReader = executionStoreAdmissionReader{s.store}
		}
		principal := acct.ID
		return submit.Submit(ctx, acct.ID, &principal, true, true, request)
	}
	h.TaskCallbacks, _ = s.store.(state.ExecutionTaskStore)
	h.MCPConnections, _ = s.store.(agents.MCPConnectionCatalog)
	h.TaskExecutions = s.store
	h.TaskToolEnabled = s.executionTasksEnabled && s.executionAPIEnabled && s.executionV2Enabled
	h.StartTask = func(ctx context.Context, acct state.Account, request api.InvokeExecutionTaskRequest, key string, callback *state.ExecutionTaskCallback) (state.Execution, bool, error) {
		return s.executionTaskService(nil).Invoke(ctx, runtasks.Access{Account: acct, Wide: true}, request, key, callback)
	}
	if inbox, ok := h.WorkQueues.(agents.CallbackInbox); ok {
		// Use the same account-domain key resolver for inbox writes and reads.
		h.Inbox = inbox
	} else if inbox, ok := s.store.(agents.CallbackInbox); ok {
		h.Inbox = inbox
	}
	if access, ok := s.store.(agents.CallbackAccess); ok {
		h.Access = access
	}
	if revocations, ok := h.Store.(agents.CallbackRevocations); ok {
		h.Revocations = revocations
	}
	if sleeps, ok := s.store.(agents.SleepSchedules); ok {
		h.Sleeps = sleeps
	}
	if runs, ok := h.Store.(agents.RunCallbackStore); ok {
		h.RunCallbacks = runs
	}
	if tasks, ok := h.Store.(agents.SandboxTaskStore); ok {
		h.SandboxTasks = tasks
	}
	if browsers, ok := h.Store.(agents.BrowserSessionStore); ok {
		h.BrowserSessions = browsers
	}
	if subs, ok := h.Store.(agents.GitHubSubscriptionStore); ok {
		h.GitHubSubscriptions = subs
	}
	if subs, ok := h.Store.(agents.EventSubscriptionStore); ok {
		h.EventSubscriptions = subs
	}
	if s.sessions != nil {
		if signer, err := agents.NewCallbackSigner(s.sessions.BindingKey()); err == nil {
			h.Callbacks = signer
		} else {
			s.log.Warn("agent callbacks disabled", "err", err)
		}
	}
	h.CallbackBaseURL = "https://api." + strings.TrimPrefix(strings.TrimSpace(s.platformHost()), ".")
	// ADR-20261027090019 amendment 5: runs name contexts once every agent
	// node attaches their drives.
	h.RunContextsEnabled = func(acct state.Account) bool { return s.platformFlagEnabled(platformflags.AgentRunContexts, acct) }
	h.AgentsEnabled = func(ctx context.Context, accountID string) (bool, error) {
		acct, err := s.store.AccountByID(ctx, accountID)
		if errors.Is(err, state.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return s.agentStepsAllowed(acct), nil
	}
	// ADR-20261027090016 amendment 4: a run's tool calls through the
	// capability gateway, for accounts with the agents capability.
	if runs, ok := h.Store.(agents.RunCallStore); ok {
		h.RunCalls = runs
	}
	h.RunAccount = func(ctx context.Context, accountID string) (state.Account, bool) {
		acct, err := s.store.AccountByID(ctx, accountID)
		return acct, err == nil && s.agentStepsAllowed(acct)
	}
}

// agentsCapability is the product capability of the agent API, the
// automation agent step and agent trigger targets.
const agentsCapability = "agents"

// agentStepsAllowed reports whether acct may define workflow agent steps and
// agent trigger targets: only while the agents capability is on for it
// (ADR-20261027090010 §1). Without a capability gate (unit tests) every
// capability is on.
func (s *server) agentStepsAllowed(acct state.Account) bool {
	return s.capGate == nil || s.capGate.Enabled(agentsCapability, platformflags.Subject{AccountID: acct.ID, Plan: string(acct.Plan)})
}

// agentPathHidden keeps a method mismatch on an agent route a 404 while the
// agents capability is not on for every account, so a 405 never reveals the
// routes to an account it is hidden from.
func (s *server) agentPathHidden(r *http.Request) bool {
	return s.capGate != nil && agents.IsAgentPath(r.URL.Path) && !s.capGate.ReleasedByDefault(agentsCapability)
}

// agentHandlers returns the configured handler, or answers
// capacity_unavailable when this apid has no agent store.
func (s *server) agentHandlers(w http.ResponseWriter) (*agents.Handler, bool) {
	if s.agentAPI == nil || s.agentAPI.Store == nil {
		api.WriteProblem(w, api.ErrCapacity("the agent API is unavailable on this control-plane host"))
		return nil, false
	}
	return s.agentAPI, true
}

// withAgentOutputFiles lets the agent API serve output files from the
// artifact store agentd keeps them in. Startup wiring only.
func (s *server) withAgentOutputFiles(backend storage.StorageBackend) {
	if s.agentAPI != nil {
		s.agentAPI.Files = backend
	}
	// ADR-20261117065818 §5: gregale_browser's screenshots live in the
	// same store.
	if s.sandboxAPI != nil {
		s.sandboxAPI.Files = backend
	}
}

func (s *server) downloadAgentArtifact(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h, ok := s.agentHandlers(w)
	if !ok {
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	h.DownloadAgentArtifact(w, r, app.AccountID, app.ID)
}

func (s *server) getAgentRunOutputFile(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h, ok := s.agentHandlers(w); ok {
		h.GetRunOutputFile(w, r, acct)
	}
}

func (s *server) createAgent(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h, ok := s.agentHandlers(w); ok {
		h.CreateAgent(w, r, acct)
	}
}

func (s *server) listAgents(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h, ok := s.agentHandlers(w); ok {
		h.ListAgents(w, r, acct)
	}
}

func (s *server) getAgent(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h, ok := s.agentHandlers(w); ok {
		h.GetAgent(w, r, acct)
	}
}

func (s *server) deleteAgent(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h, ok := s.agentHandlers(w); ok {
		h.DeleteAgent(w, r, acct)
	}
}

func (s *server) createAgentVersion(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h, ok := s.agentHandlers(w); ok {
		h.CreateVersion(w, r, acct)
	}
}

func (s *server) getAgentVersion(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h, ok := s.agentHandlers(w); ok {
		h.GetVersion(w, r, acct)
	}
}

func (s *server) createAgentRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h, ok := s.agentHandlers(w); ok {
		h.CreateRun(w, r, acct)
	}
}

func (s *server) createAgentDevRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h, ok := s.agentHandlers(w); ok {
		h.CreateDevRun(w, r, acct)
	}
}

func (s *server) adoptAgent(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h, ok := s.agentHandlers(w); ok {
		h.Adopt(w, r, acct)
	}
}

// listDeploymentAgentTests answers for a deployment of the caller only; any
// other reads as missing.
func (s *server) listDeploymentAgentTests(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h, ok := s.agentHandlers(w)
	if !ok {
		return
	}
	dep, err := s.store.DeploymentByID(r.Context(), r.PathValue("deployment"))
	if err == nil {
		var app state.App
		if app, err = s.store.AppByID(r.Context(), dep.AppID); err == nil && app.AccountID != acct.ID {
			err = state.ErrNotFound
		}
	}
	switch {
	case errors.Is(err, state.ErrNotFound):
		s.notFound(w, "no such deployment")
	case err != nil:
		logCustomerFailure(s.log, "load deployment", err)
		api.WriteProblem(w, api.ErrInternal(api.DetailServerFailure))
	default:
		h.DeploymentTests(w, r, acct, dep.ID)
	}
}

func (s *server) uploadAgentDevSource(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h, ok := s.agentHandlers(w); ok {
		h.UploadDevSource(w, r, acct)
	}
}

func (s *server) listAgentRuns(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h, ok := s.agentHandlers(w); ok {
		h.ListRuns(w, r, acct)
	}
}

func (s *server) getAgentRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h, ok := s.agentHandlers(w); ok {
		h.GetRun(w, r, acct)
	}
}

func (s *server) getAgentRunOutputs(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h, ok := s.agentHandlers(w); ok {
		h.GetRunOutputs(w, r, acct)
	}
}

func (s *server) listAgentRunEvents(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h, ok := s.agentHandlers(w); ok {
		h.ListRunEvents(w, r, acct)
	}
}

// agentCallbackCallerRoute authenticates an issue or revoke request
// (ADR-20261030125501 step 4). A JWT-shaped bearer is a gregale:agents
// workload token from a live instance of an app, which reaches only that
// app's endpoints; every other credential takes the API-key chain, and the
// organization check an app route gets decides each endpoint it names. No
// API key, OIDC or hosting token is JWT-shaped, so the split never
// misroutes a key.
func (s *server) agentCallbackCallerRoute(next func(http.ResponseWriter, *http.Request, agents.CallbackCaller)) http.HandlerFunc {
	keyed := s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		keyID := ""
		if p, ok := principalFrom(r); ok && p.Key != nil {
			keyID = p.Key.ID
		}
		next(w, r, agents.CallbackCaller{Account: acct, KeyID: keyID, Authorize: func(endpoint state.ManagedRealtimeEndpoint) *api.Problem {
			return s.authorizeCallbackEndpoint(r, acct, endpoint)
		}, Issuer: func(endpoint state.ManagedRealtimeEndpoint) (agents.CallbackIssuer, *api.Problem) {
			return s.callbackIssuer(r, acct, endpoint)
		}, ResolveEventApp: func(ctx context.Context, slug string) (string, *api.Problem) {
			app, err := s.store.AppBySlug(ctx, slug)
			if errors.Is(err, state.ErrNotFound) || err == nil && app.AccountID != acct.ID {
				return "", api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such app")
			}
			if err != nil {
				return "", api.ErrCapacity("could not resolve event app")
			}
			return app.ID, s.authorizeNamedApp(r, acct, app)
		}})
	})))
	workload := middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			caller, err := agents.WorkloadCaller(r, s.workloadTrust(), s.store, time.Now())
			if err != nil {
				api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "Workload identity required",
					"a live workload token for gregale:agents from a production instance of the app is required"))
				return
			}
			// The API-key chain decides the capability for the account; a
			// workload token gets the same decision (ADR-20261023115741).
			if !s.capabilityAllowedFor(r, caller.Account) {
				writeMissingRoute(w, r)
				return
			}
			next(w, r, caller)
		}))
	return func(w http.ResponseWriter, r *http.Request) {
		if queueleases.WorkloadBearer(r) {
			workload.ServeHTTP(w, r)
			return
		}
		keyed(w, r)
	}
}

// authorizeCallbackEndpoint applies appaccess to the app of an endpoint an
// API-key caller names in the body. The route names no app, so without it
// a creator removed from, demoted in or suspended with a company app's
// organization, or a key bound to another organization, would still issue
// callback URLs into the app's agent inbox and revoke its threads.
func (s *server) authorizeCallbackEndpoint(r *http.Request, acct state.Account, endpoint state.ManagedRealtimeEndpoint) *api.Problem {
	app, err := s.store.AppByID(r.Context(), endpoint.AppID)
	if errors.Is(err, state.ErrNotFound) {
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such app")
	}
	if err != nil {
		return api.ErrCapacity("could not load the endpoint's app; retry shortly")
	}
	return s.authorizeNamedApp(r, acct, app)
}

// callbackIssuer is the organization membership an API-key caller issues a
// company app's callback URL under: the human actor's role version, which
// each use of the URL checks again (bug hunt 34). A personal app, or an
// actor with no membership to pin, pins nothing.
func (s *server) callbackIssuer(r *http.Request, acct state.Account, endpoint state.ManagedRealtimeEndpoint) (agents.CallbackIssuer, *api.Problem) {
	ctx := r.Context()
	app, err := s.store.AppByID(ctx, endpoint.AppID)
	if err != nil {
		return agents.CallbackIssuer{}, api.ErrCapacity("could not load the endpoint's app; retry shortly")
	}
	if app.OrgID == "" {
		return agents.CallbackIssuer{}, nil
	}
	org, err := s.store.OrgByID(ctx, app.OrgID)
	if err != nil {
		return agents.CallbackIssuer{}, api.ErrCapacity("could not load the app's organization; retry shortly")
	}
	access, ok := s.store.(state.OrgAccessStore)
	if org.Personal || !ok {
		return agents.CallbackIssuer{}, nil
	}
	actor := actorAccount(r, acct)
	snapshot, err := access.OrgAccessSnapshot(ctx, app.OrgID, actor.ID)
	if errors.Is(err, state.ErrNotFound) {
		return agents.CallbackIssuer{}, nil
	}
	if err != nil {
		return agents.CallbackIssuer{}, api.ErrCapacity("could not read the organization membership; retry shortly")
	}
	return agents.CallbackIssuer{OrgID: app.OrgID, AccountID: actor.ID, Revision: snapshot.Revision}, nil
}

func (s *server) createAgentCallback(w http.ResponseWriter, r *http.Request, caller agents.CallbackCaller) {
	if s.agentAPI == nil {
		api.WriteProblem(w, api.ErrCapacity("the agent API is unavailable on this control-plane host"))
		return
	}
	s.agentAPI.CreateCallback(w, r, caller)
}

func (s *server) revokeAgentCallbacks(w http.ResponseWriter, r *http.Request, caller agents.CallbackCaller) {
	if s.agentAPI == nil {
		api.WriteProblem(w, api.ErrCapacity("the agent API is unavailable on this control-plane host"))
		return
	}
	s.agentAPI.RevokeCallbacks(w, r, caller)
}

// receiveAgentCallback serves the token-only callback route; it needs the
// realtime store, not the agent store.
func (s *server) receiveAgentCallback(w http.ResponseWriter, r *http.Request) {
	if s.agentAPI == nil {
		http.NotFound(w, r)
		return
	}
	s.agentAPI.ReceiveCallback(w, r)
}

// The ADR-20261030125501 §4 toolset routes carry no account credential:
// an invocation is backed by the callback URL in its body.
func (s *server) getAgentToolset(w http.ResponseWriter, r *http.Request) {
	if s.agentAPI == nil {
		http.NotFound(w, r)
		return
	}
	s.agentAPI.Toolset(w, r)
}

func (s *server) receiveAgentWebhook(w http.ResponseWriter, r *http.Request) {
	if s.agentAPI == nil {
		http.NotFound(w, r)
		return
	}
	s.agentAPI.ReceiveWebhook(w, r)
}

func (s *server) agentWebhookKey(w http.ResponseWriter, r *http.Request, caller agents.CallbackCaller) {
	if s.agentAPI == nil {
		http.NotFound(w, r)
		return
	}
	s.agentAPI.WebhookKey(w, r, caller)
}

// agentToolInvokeRoute serves an invocation with or without the app's
// credential. A credential goes through the callback issuers' chain, so a
// bad one is refused as it is there; gregale_run requires one.
func (s *server) agentToolInvokeRoute() http.HandlerFunc {
	credentialed := s.agentCallbackCallerRoute(func(w http.ResponseWriter, r *http.Request, caller agents.CallbackCaller) {
		caller.Observe = s.observationAccess(r, caller)
		if s.agentAPI != nil && s.agentAPI.Observations != nil && (s.agentAPI.Observations.InfrastructureEnabled || s.agentAPI.Observations.CostsEnabled) {
			caller.Inventory = s.agentInventoryAccess(r, caller)
		}
		if s.agentAPI != nil && s.agentAPI.Observations != nil && s.agentAPI.Observations.PostgresEnabled {
			caller.Postgres = s.agentPostgresAccess(r, caller)
		}
		if s.agentAPI != nil && s.agentAPI.Observations.StorageReady() {
			caller.Storage = s.agentStorageAccess(r, caller)
		}
		if s.agentAPI != nil && s.agentAPI.Observations != nil && s.agentAPI.Observations.JobsEnabled {
			caller.Jobs = s.hostedJobsAccess(r, caller)
		}
		if s.agentAPI != nil && s.agentAPI.Observations != nil && s.agentAPI.Observations.StoredWorkflowsEnabled {
			caller.Workflows = s.agentWorkflowAccess(r, caller)
		}
		if h := s.agentAPI; h != nil {
			o := h.Observations
			if h.ApprovalInbox != nil || o != nil && (o.RecoveryEnabled || o.Changes != nil || o.PostgresMigrations || o.StorageWrites || o.JobRunsEnabled || o.WorkflowResumeEnabled) {
				caller.Production = s.agentProductionAccess(r, caller)
			}
		}
		s.invokeAgentTool(w, r, &caller)
	})
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			credentialed(w, r)
			return
		}
		s.invokeAgentTool(w, r, nil)
	}
}

func (s *server) invokeAgentTool(w http.ResponseWriter, r *http.Request, caller *agents.CallbackCaller) {
	if s.agentAPI == nil {
		http.NotFound(w, r)
		return
	}
	s.agentAPI.InvokeTool(w, r, caller)
}

// runAgentRunCallbacks publishes finished gregale_run runs into their
// threads (ADR-20261030125501 §4).
func (s *server) runAgentRunCallbacks(ctx context.Context) {
	if s.agentAPI != nil {
		s.agentAPI.RunRunCallbacks(ctx)
	}
}

// agentRunToolRoute guards a host-to-host route of the capability gateway.
// The run's lease is the credential, so a caller that is not the gateway
// only ever sees 404s: off the host those are rate limited per address, as
// the invoke route's are, so the route cannot be used to guess leases or
// to load the database. The gateway on this host, which connects directly
// over loopback, is not limited: a run that ended and a name apid does not
// know are ordinary 404s for it, and they must not lock every run out.
func (s *server) agentRunToolRoute(next http.HandlerFunc) http.Handler {
	limited := middleware.AuthLimit(middleware.AuthLimitConfig{
		Log:           s.log,
		Window:        time.Minute,
		MaxFailures:   api.AgentCallbackFailuresPerIPPerMinute,
		CountStatuses: []int{http.StatusNotFound},
	})(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if directLoopback(r) {
			next(w, r)
			return
		}
		limited.ServeHTTP(w, r)
	})
}

// directLoopback reports whether r came straight from this host: its
// connection is from loopback and it carries no forwarding header. A
// request a local proxy relays is not direct, whatever address the
// rate limiter would derive for it.
func directLoopback(r *http.Request) bool {
	for _, h := range []string{"X-Forwarded-For", "Forwarded", "X-Real-Ip", "X-Forwarded-Host", "X-Forwarded-Proto"} {
		if len(r.Header.Values(h)) > 0 {
			return false
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// agentRunToolCall serves the capability gateway's request to admit one
// tool call of an agent run (ADR-20261027090016 amendment 4). It carries no
// account credential: the handler checks the run's lease.
func (s *server) agentRunToolCall(w http.ResponseWriter, r *http.Request) {
	if s.agentAPI == nil {
		http.NotFound(w, r)
		return
	}
	s.agentAPI.RunCall(w, r)
}

// agentRunScreenshot serves the capability gateway the screenshot an
// action of a run's gregale_desktop session kept. Like agentRunToolCall it
// carries no account credential: the handler checks the run's lease.
func (s *server) agentRunScreenshot(w http.ResponseWriter, r *http.Request) {
	if s.agentAPI == nil {
		http.NotFound(w, r)
		return
	}
	s.agentAPI.RunScreenshot(w, r)
}

func (s *server) closeAgentToolThread(w http.ResponseWriter, r *http.Request) {
	if s.agentAPI == nil {
		http.NotFound(w, r)
		return
	}
	s.agentAPI.CloseThread(w, r)
}

// The answer surface accepts authenticated account users. Workload
// tokens only reach the separate RAP invocation surface.
func (s *server) agentInputs(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h, ok := s.agentHandlers(w)
	if !ok {
		return
	}
	caller := agents.CallbackCaller{Account: acct, Authorize: func(endpoint state.ManagedRealtimeEndpoint) *api.Problem {
		return s.authorizeCallbackEndpoint(r, acct, endpoint)
	}}
	if r.Method == http.MethodPost {
		h.AnswerInput(w, r, caller)
		return
	}
	h.ListInputs(w, r, caller)
}

func (s *server) listAgentRunApprovals(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h, ok := s.agentHandlers(w); ok {
		h.ListRunApprovals(w, r, acct)
	}
}

func (s *server) decideAgentRunApproval(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h, ok := s.agentHandlers(w); ok {
		h.DecideRunApproval(w, r, acct)
	}
}

func (s *server) cancelAgentRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h, ok := s.agentHandlers(w); ok {
		h.CancelRun(w, r, acct)
	}
}

// deliverGitHubSubscriptions publishes a GitHub event githubd forwarded to
// the agent threads subscribed to it with gregale_github_subscribe
// (ADR-20261030125501 §4).
func (s *server) deliverGitHubSubscriptions(ctx context.Context, accountID, deliveryID string, event api.GitHubPullRequestEvent) error {
	if s.agentAPI == nil {
		return nil
	}
	return s.agentAPI.DeliverGitHubEvent(ctx, accountID, deliveryID, event)
}

// agentContextRoute adapts an agent context handler method to an account
// route. Without a configured handler it answers 503 through a nil Store.
func (s *server) agentContextRoute(fn func(*agentcontextsapi.Handler, http.ResponseWriter, *http.Request, state.Account)) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		h := s.agentContexts
		if h == nil {
			h = &agentcontextsapi.Handler{Log: s.log}
		}
		fn(h, w, r, acct)
	}
}

// Resolve resource-scoped results under the resolving key's app authority.
// The owning live workload is the designated recipient of the original call.
func (s *server) agentInboxAccess(r *http.Request, caller agents.CallbackCaller) func(context.Context, state.AgentInboxAccess) error {
	return func(ctx context.Context, access state.AgentInboxAccess) error {
		switch access.Scope {
		case api.ScopeDataRead, api.ScopeManagedPostgresRead:
			if caller.AppID != "" {
				return nil
			}
			p, ok := principalFrom(r)
			if !ok || p.Key != nil && !httpkit.APIKeyCarriesScope(*p.Key, api.ScopeAdmin) &&
				!httpkit.APIKeyCarriesScope(*p.Key, access.Scope) {
				return state.ErrNotFound
			}
			if access.AppID != "" {
				return s.authorizeInboxSourceApp(r.WithContext(ctx), caller, access.AppID)
			}
			return nil // Legacy protected PostgreSQL results carry no source app.
		case api.ScopeStorageRead:
			return s.authorizeAgentDownloadLink(r.WithContext(ctx), caller, access)
		default:
			return state.ErrNotFound
		}
	}
}

func (s *server) authorizeInboxSourceApp(r *http.Request, c agents.CallbackCaller, appID string) error {
	app, err := s.store.AppByID(r.Context(), appID)
	if err != nil {
		return err
	}
	if problem := s.authorizeNamedApp(r, c.Account, app); problem != nil {
		if problem.Status < 500 {
			return state.ErrNotFound
		}
		return problem
	}
	return nil
}
