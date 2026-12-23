package outbound

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	agentcontextstore "github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// AgentContextPinner resolves a context package for injection
// (ADR-20261218233807 §3); *agentcontexts.Store implements it.
type AgentContextPinner interface {
	Pinned(ctx context.Context, accountID, name string, version int) (api.AgentContextResolution, []agentcontext.PinnedFile, error)
}

// AgentContextCanaries finds a package's active canary (ADR-20261218233807
// §7.2); *agentcontexts.Store implements it. A pinner without it never
// sends a run to a candidate.
type AgentContextCanaries interface {
	LiveCanary(ctx context.Context, accountID, name string) (agentcontext.Canary, bool, error)
}

// AgentContextReadRecorder records the inject event that pins a context
// run's resolution; *agentcontexts.Store implements it.
type AgentContextReadRecorder interface {
	RecordRead(ctx context.Context, accountID, runKey string, ev agentcontextstore.ReadEvent) error
}

// agentContextResolveTimeout bounds resolving a package in the request path.
const agentContextResolveTimeout = 2 * time.Second

// BindingContext is the context a customer binding injects into its app's
// calls: version 0 is live.
type BindingContext struct {
	Package string
	Version int
}

// contextInjection is what a call's injection added: the resolution and the
// block's size and format.
type contextInjection struct {
	res    api.AgentContextResolution
	format agentcontext.Format
	bytes  int
}

// renderedContext is a resolution rendered for injection.
type renderedContext struct {
	res     api.AgentContextResolution
	text    string
	expires time.Time
	// canary is name@live's active canary, read with the render.
	canary *agentcontext.Canary
}

// contextRenders reuses renders for api.AgentContextInjectCacheSeconds, so a
// conversation's turns resolve a package once. A pinned version never
// changes; name@live follows a promotion within the window. Bounded; starts
// over when full.
type contextRenders struct {
	mu      sync.Mutex
	entries map[string]renderedContext
}

func (c *contextRenders) get(key string, now time.Time) (renderedContext, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	return e, ok && now.Before(e.expires)
}

func (c *contextRenders) put(key string, e renderedContext) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil || len(c.entries) >= api.AgentContextInjectCacheEntries {
		c.entries = make(map[string]renderedContext)
	}
	c.entries[key] = e
}

// render resolves and renders name@version for the account, from the cache
// when it can.
func (h *Handler) renderContext(ctx context.Context, accountID, name string, version int) (renderedContext, error) {
	key := fmt.Sprintf("%s\x00%s\x00%d", accountID, name, version)
	now := time.Now()
	if e, ok := h.contextRenders.get(key, now); ok {
		return e, nil
	}
	ctx, cancel := context.WithTimeout(ctx, agentContextResolveTimeout)
	defer cancel()
	res, files, err := h.AgentContextPins.Pinned(ctx, accountID, name, version)
	if err != nil {
		return renderedContext{}, err
	}
	e := renderedContext{res: res, text: agentcontext.RenderPinned(files), expires: now.Add(api.AgentContextInjectCacheSeconds * time.Second)}
	if canaries, ok := h.AgentContextPins.(AgentContextCanaries); ok && version == 0 {
		c, found, err := canaries.LiveCanary(ctx, accountID, name)
		if err != nil {
			return renderedContext{}, err
		}
		if found {
			e.canary = &c
		}
	}
	h.contextRenders.put(key, e)
	return e, nil
}

// injectAgentContext serves X-Gregale-Agent-Context and binding opt-in: it
// renders the named resolution's pinned files and places them as the
// request's first system block, before guardrails and admission, so the
// added tokens are reserved, capped and billed like any input. The header
// wins over the binding of the app or hosted agent, nil for none. A call that names no context, by header or
// binding, is never changed; a binding skips calls injection cannot serve
// (embeddings, media, batch) instead of refusing them.
//
// A run (runKey) that name@live's canary assigns to its candidate gets the
// candidate's text instead; every call of the run lands on the same arm.
func (h *Handler) injectAgentContext(w http.ResponseWriter, r *http.Request, integration Integration, binding *BindingContext, path string,
	ai *aiRequest, runKey string) (*contextInjection, bool) {
	if integration.AIProvider == "" {
		return nil, true
	}
	value := strings.TrimSpace(r.Header.Get(api.AgentContextHeader))
	bound := value == ""
	if bound {
		if binding == nil {
			return nil, true
		}
		if _, served := contextRunFormat(&aiCallPlan{endpoint: classifyAIEndpoint(integration.AIProvider, path)}); !served || ai == nil || r.Method != http.MethodPost {
			return nil, true
		}
		value = api.AgentContextRefString(binding.Package, binding.Version)
	}
	// A call that asked by header is refused when its context cannot be
	// served; a call that only has a binding goes out unchanged, so a flag
	// turned off or a deleted package never stops AI traffic.
	refuse := func(status int, code, title, detail string, err error) (*contextInjection, bool) {
		if bound {
			h.logSkippedBinding(integration, runKey, value, code, err)
			return nil, true
		}
		if err != nil {
			writeContextProblem(w, err)
		} else {
			writeProblem(w, status, code, title, detail)
		}
		return nil, false
	}
	if integration.OwnerKind != IntegrationOwnerCustomer || h.AgentContextsEnabled == nil ||
		!h.AgentContextsEnabled(integration.AccountID, integration.AccountPlan) {
		return refuse(http.StatusForbidden, "agent_contexts_unavailable", "Agent contexts are not available to this account", "", nil)
	}
	name, version, err := agentcontext.ParseInjectRef(value)
	if err != nil {
		return refuse(http.StatusBadRequest, "agent_context_invalid", "X-Gregale-Agent-Context must be <name>@<version|live>", err.Error(), nil)
	}
	format, ok := contextRunFormat(&aiCallPlan{endpoint: classifyAIEndpoint(integration.AIProvider, path)})
	if !ok || ai == nil || r.Method != http.MethodPost {
		return refuse(http.StatusBadRequest, "agent_context_injection_unsupported",
			"Only buffered chat and message calls can take an injected context; embeddings, media and batch calls cannot", "", nil)
	}
	if h.AgentContextPins == nil {
		return refuse(http.StatusServiceUnavailable, "agent_contexts_unavailable", "Agent contexts are unavailable on this gateway", "1", nil)
	}
	rendered, err := h.renderContext(r.Context(), integration.AccountID, name, version)
	if err == nil && rendered.canary != nil && agentcontext.CanaryArm(*rendered.canary, runKey) {
		// A candidate that cannot be served leaves the run on live, which
		// rendered fine, rather than failing a call live could answer.
		if candidate, cErr := h.renderContext(r.Context(), integration.AccountID, name, rendered.canary.Version); cErr == nil {
			rendered = candidate
		} else if h.Log != nil {
			h.Log.Warn("agent context canary candidate could not be rendered; serving live", "account_id", integration.AccountID,
				"context", name, "candidate", rendered.canary.Version, "error", cErr)
		}
	}
	if err != nil {
		return refuse(0, "agent_context_resolve_failed", "", "", err)
	}
	body, err := agentcontext.Inject(format, ai.body, rendered.text)
	if err != nil {
		return refuse(http.StatusBadRequest, "agent_context_injection_unsupported", "The request body has no place for a system block", "", nil)
	}
	ai.body = body
	w.Header().Set(api.AgentContextHeader, fmt.Sprintf("%s@%d;res=%s", rendered.res.Root.Name, rendered.res.Root.Version, rendered.res.ID))
	return &contextInjection{res: rendered.res, format: format, bytes: len(rendered.text)}, true
}

// boundContext is the context the caller's binding injects: the app's for
// this integration, or the hosted agent's.
func boundContext(integration Integration, appID string, grant AgentRunGrant) *BindingContext {
	if grant.Context != nil {
		return grant.Context
	}
	if binding, ok := integration.BindingContexts[appID]; ok && appID != "" {
		return &binding
	}
	return nil
}

// logSkippedBinding records a bound call sent on without its context.
func (h *Handler) logSkippedBinding(integration Integration, runKey, ref, code string, err error) {
	if h.Log == nil {
		return
	}
	attrs := []any{"account_id", integration.AccountID, "integration_id", integration.ID, "run", runKey, "context", ref, "code", code}
	if err != nil {
		attrs = append(attrs, "error", err)
	}
	h.Log.Warn("agent context binding skipped; call forwarded without the context", attrs...)
}

func writeContextProblem(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, agentcontextstore.ErrNotFound):
		writeProblem(w, http.StatusNotFound, "agent_context_not_found", "No such agent context package or version", "")
	case errors.Is(err, agentcontextstore.ErrPinnedTooLarge):
		writeProblem(w, http.StatusUnprocessableEntity, "agent_context_pinned_too_large",
			fmt.Sprintf("The context's pinned files exceed %d bytes; pin fewer files or read the rest on demand", api.AgentContextInjectMaxBytes), "")
	case errors.Is(err, agentcontextstore.ErrFileGone):
		writeProblem(w, http.StatusConflict, "agent_context_file_gone", "A pinned file's version was pruned; retry", "1")
	default:
		var p *agentcontext.Problem
		if errors.As(err, &p) {
			writeProblem(w, http.StatusConflict, p.Code, p.Message, "")
			return
		}
		writeProblem(w, http.StatusServiceUnavailable, "agent_contexts_unavailable", "The agent context could not be resolved", "1")
	}
}

// markInjectedBreakpoint gives the injected block its own cache breakpoint
// after automatic prompt caching placed its own (ADR-1437).
func markInjectedBreakpoint(injection *contextInjection, ai *aiRequest) bool {
	if injection == nil || ai == nil {
		return false
	}
	body, ok := agentcontext.MarkInjectedBreakpoint(injection.format, ai.body, injection.bytes)
	if ok {
		ai.body = body
	}
	return ok
}

// recordContextInject records the inject event before the call's turn, so
// the injected resolution pins the run (§4).
func (h *Handler) recordContextInject(ctx context.Context, integration Integration, run *contextRunCall) error {
	recorder, ok := h.AgentContextTurns.(AgentContextReadRecorder)
	if !ok || run.injected == nil {
		return nil
	}
	res := run.injected.res
	return recorder.RecordRead(ctx, integration.AccountID, run.key, agentcontextstore.ReadEvent{
		Kind: api.AgentContextEventInject, Resolution: res, Package: res.Root.Name, Version: res.Root.Version, Source: run.source})
}
