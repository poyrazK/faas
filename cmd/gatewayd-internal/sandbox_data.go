package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxdata"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxpreview"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxstream"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxtcp"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// newSandboxDataHandler serves sandbox session data-plane calls
// (ADR-20261027090013 §4), verifying session tokens with apid's public keys.
// Nil without a verifier or node cache. Until the first keys arrive every
// token is refused like an absent route.
func newSandboxDataHandler(deps runDeps, tokens *sandboxtoken.Verifier, log *slog.Logger) http.Handler {
	if deps.nodeCache == nil || tokens == nil {
		return nil
	}
	mux := http.NewServeMux()
	h := &sandboxdata.Handler{Tokens: tokens, Nodes: deps.nodeCache.cache, Calls: sandboxCalls(deps), Log: log}
	if deps.metrics != nil {
		h.Sync = sandboxdata.NewSyncMetrics(deps.metrics.Registry())
	}
	// ADR-570: the public hop refuses a successful compute-owned answer
	// without a security snapshot, so every call is enrolled under its
	// session's account, like task attach and log reads.
	if registry := deps.trafficRevocations; registry != nil {
		h.Admit = func(ctx context.Context, w http.ResponseWriter, r *http.Request, accountID string) (context.Context, func(), bool) {
			return admitPlatformTraffic(ctx, w, r, registry, w.Header(), accountID, "")
		}
	}
	if deps.sandboxResumes != nil {
		h.Resumer = sandboxResumer{client: deps.sandboxResumes}
	}
	h.Routes(mux)
	return mux
}

// sandboxCalls keeps calls into sessions through a move
// (ADR-20270101161500 §5), or nil for plain calls.
func sandboxCalls(deps runDeps) *sandboxstream.Calls {
	if !deps.sandboxResumableCalls || deps.pool == nil || deps.nodeCache == nil {
		return nil
	}
	return sandboxtcp.NewCalls(deps.nodeCache.cache, agentstore.New(deps.pool))
}

// mountSandboxArchiveControl keeps durable archives on the control network.
// The shared sandbox handler still verifies the session token and enrolls the
// account in traffic revocation.
func mountSandboxArchiveControl(mux *http.ServeMux, sandbox http.Handler) {
	if sandbox == nil {
		return
	}
	mux.HandleFunc("POST /v1/sandboxes/{id}/workspace:persist", func(w http.ResponseWriter, r *http.Request) {
		deadline := time.Now().Add(api.SandboxWorkspacePersistTimeout())
		ctx, cancel := context.WithDeadline(r.Context(), deadline)
		defer cancel()
		_ = http.NewResponseController(w).SetWriteDeadline(deadline)
		sandbox.ServeHTTP(w, r.WithContext(ctx))
	})
}

// sandboxResumeClient is apid's ResumeSandboxForCall and
// ResumeSandboxForPreview; *apidgrpc.AuthClientImpl implements it.
type sandboxResumeClient interface {
	ResumeSandboxForCall(ctx context.Context, token string) (state, fresh string, err error)
	ResumeSandboxForPreview(ctx context.Context, previewToken string) (state, nodeID, instanceID string, err error)
	ResumeSandboxForFileLink(ctx context.Context, fileToken string) (state, nodeID, instanceID string, err error)
}

// sandboxResumer resumes a data-plane call's session through apid
// (ADR-20261122132055 §1), mapping apid's codes to the handler's errors.
type sandboxResumer struct{ client sandboxResumeClient }

func (r sandboxResumer) ResumeForCall(ctx context.Context, token string) (sandboxdata.Resumed, error) {
	st, fresh, err := r.client.ResumeSandboxForCall(ctx, token)
	if err == nil {
		return sandboxdata.Resumed{State: st, Token: fresh}, nil
	}
	return sandboxdata.Resumed{}, resumeError(err)
}

// ResumeForFileLink answers where a file link's session runs.
func (r sandboxResumer) ResumeForFileLink(ctx context.Context, fileToken string) (sandboxdata.Resumed, error) {
	st, node, instance, err := r.client.ResumeSandboxForFileLink(ctx, fileToken)
	if err == nil {
		return sandboxdata.Resumed{State: st, NodeID: node, InstanceID: instance}, nil
	}
	return sandboxdata.Resumed{}, resumeError(err)
}

// resumeError maps apid's codes for a resume to the data plane's errors.
func resumeError(err error) error {
	switch status.Code(err) {
	case codes.NotFound:
		return sandboxdata.ErrResumeGone
	case codes.PermissionDenied:
		return sandboxdata.ErrResumePlan
	case codes.FailedPrecondition, codes.Unimplemented:
		// Persistent sessions are off, or apid predates implicit resume.
		return sandboxdata.ErrResumeUnavailable
	}
	return err
}

// sandboxPreviewResumer resumes a private preview's paused session through
// apid (ADR-20261122132055 amendment "implicit resume").
type sandboxPreviewResumer struct{ client sandboxResumeClient }

func (r sandboxPreviewResumer) ResumeForPreview(ctx context.Context, previewToken string) (sandboxpreview.Placement, error) {
	st, node, instance, err := r.client.ResumeSandboxForPreview(ctx, previewToken)
	if err == nil {
		return sandboxpreview.Placement{State: st, NodeID: node, InstanceID: instance}, nil
	}
	switch status.Code(err) {
	case codes.NotFound:
		return sandboxpreview.Placement{}, sandboxpreview.ErrResumeGone
	case codes.PermissionDenied:
		return sandboxpreview.Placement{}, sandboxpreview.ErrResumePlan
	case codes.FailedPrecondition, codes.Unimplemented:
		return sandboxpreview.Placement{}, sandboxpreview.ErrResumeUnavailable
	}
	return sandboxpreview.Placement{}, err
}

// sandboxDataCarveOut routes sandbox data-plane paths to their handler ahead
// of the apid loopback proxy.
type sandboxDataCarveOut struct {
	sandbox http.Handler
	next    http.Handler
}

func (c sandboxDataCarveOut) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if c.sandbox != nil && api.IsSandboxDataPath(r.URL.Path) {
		c.sandbox.ServeHTTP(w, r)
		return
	}
	c.next.ServeHTTP(w, r)
}

// newSandboxPreviewHandler serves sandbox preview hosts (ADR-20261027090013
// §11). Nil without a preview domain, a database, a verifier or a node
// cache: previews stay off and their hosts route like any other.
func newSandboxPreviewHandler(deps runDeps, log *slog.Logger) *sandboxpreview.Handler {
	if deps.sandboxPreviewDomain == "" || deps.pool == nil || deps.sandboxTokens == nil || deps.nodeCache == nil {
		return nil
	}
	log.Info("gatewayd-internal: sandbox previews on", "domain", deps.sandboxPreviewDomain)
	routes := previewRoutes{store: agentstore.New(deps.pool)}
	h := &sandboxpreview.Handler{Domain: deps.sandboxPreviewDomain, Routes: routes, Names: routes,
		Tokens: deps.sandboxTokens, Nodes: deps.nodeCache.cache, Calls: sandboxCalls(deps), Log: log}
	// ADR-570: like the data plane, every preview request is enrolled under
	// its session's account so the public hop accepts the answer.
	if registry := deps.trafficRevocations; registry != nil {
		h.Admit = func(ctx context.Context, w http.ResponseWriter, r *http.Request, accountID string) (context.Context, func(), bool) {
			return admitPlatformTraffic(ctx, w, r, registry, w.Header(), accountID, "")
		}
	}
	if deps.sandboxResumes != nil {
		h.Resumer = sandboxPreviewResumer{client: deps.sandboxResumes}
	}
	return h
}

// previewRoutes reads preview routes from the agents store; the handler
// caches them.
type previewRoutes struct{ store *agentstore.Store }

func (p previewRoutes) PreviewRoute(ctx context.Context, sandboxID string) (sandboxpreview.Route, error) {
	r, err := p.store.PreviewRoute(ctx, sandboxID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return sandboxpreview.Route{}, sandboxpreview.ErrNoRoute
	}
	if err != nil {
		return sandboxpreview.Route{}, err
	}
	// Resuming is not paused: it runs again in seconds, like a starting one.
	paused := r.State == agentstore.SandboxPaused || r.State == agentstore.SandboxPausing
	return sandboxpreview.Route{AccountID: r.AccountID, Plan: api.Plan(r.Plan), Live: !agentstore.SandboxTerminal(r.State),
		Paused: paused, NodeID: r.NodeID, InstanceID: r.InstanceID, Ports: r.Ports, AllowedIPs: r.AllowedIPs, Domains: r.Domains}, nil
}

func (p previewRoutes) NameDomains(ctx context.Context) ([]string, error) {
	return p.store.PreviewNameDomains(ctx)
}

func (p previewRoutes) Name(ctx context.Context, label, domain string) (string, int, error) {
	id, port, err := p.store.PreviewName(ctx, label, domain)
	if errors.Is(err, agentstore.ErrNotFound) {
		return "", 0, sandboxpreview.ErrNoRoute
	}
	return id, port, err
}

// sandboxPreviewCarveOut routes preview hosts to their handler ahead of
// everything else on the node.
type sandboxPreviewCarveOut struct {
	preview *sandboxpreview.Handler
	next    http.Handler
}

func (c sandboxPreviewCarveOut) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if c.preview.Match(r.Host) || c.preview.MatchCustom(r.Context(), r.Host) {
		c.preview.ServeHTTP(w, r)
		return
	}
	c.next.ServeHTTP(w, r)
}
