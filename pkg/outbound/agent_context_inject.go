package outbound

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash/maphash"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outbound/airedact"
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

// AgentContextRules reads the rules of a resolution that apply to some tasks
// (ADR-20261218233807 amendment 16); *agentcontexts.Store implements it. A
// pinner without it injects pinned files only.
type AgentContextRules interface {
	RuleFiles(ctx context.Context, accountID string, res api.AgentContextResolution) (rules []agentcontext.Rule, leftOut int, err error)
	// NearestChunks answers ErrNotFound for a package without search by
	// meaning.
	NearestChunks(ctx context.Context, accountID string, res api.AgentContextResolution, query string) (agentcontextstore.Semantic, error)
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
	// Test is set for a test run of a hosted agent (ADR-20261218233807
	// amendment 18). Its context replaces any the call names, a call that
	// cannot get it fails, and its runs do not count as uses of the package.
	Test bool
}

// contextInjection is what a call's injection added: the resolution, the
// size and format of the block every call gets, and the rules that matched,
// which are a block of their own.
type contextInjection struct {
	res    api.AgentContextResolution
	format agentcontext.Format
	bytes  int
	rules  []agentcontext.PinnedFile
	test   bool
}

// blocks is how many system blocks the injection added.
func (i *contextInjection) blocks() int {
	if len(i.rules) > 0 {
		return 2
	}
	return 1
}

// renderedContext is a resolution rendered for injection.
type renderedContext struct {
	res     api.AgentContextResolution
	text    agentcontext.Rendered
	expires time.Time
	// canary is name@live's active canary, read with the render.
	canary *agentcontext.Canary
}

// contextRenders reuses renders for api.AgentContextInjectCacheSeconds, so a
// conversation's turns resolve a package once. A pinned version never
// changes; name@live follows a promotion within the window. Bounded in entries
// and in bytes, because one account can name many large versions; drops what
// has expired when full, and starts over if that is not enough.
type contextRenders struct {
	mu      sync.Mutex
	entries map[string]renderedContext
	bytes   int
}

// size is about how many bytes of memory the entry takes.
func (e renderedContext) size() int {
	size := e.text.Size()
	for _, f := range e.res.Files {
		size += 256 + len(f.Path) + len(f.Title) + len(f.Description)
	}
	return size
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
	size := e.size()
	full := func() bool {
		return len(c.entries) >= api.AgentContextInjectCacheEntries || c.bytes+size > api.AgentContextInjectCacheBytes
	}
	c.drop(key)
	if full() {
		now := time.Now()
		for k, old := range c.entries {
			if !now.Before(old.expires) {
				c.drop(k)
			}
		}
	}
	if c.entries == nil || full() {
		c.entries, c.bytes = make(map[string]renderedContext), 0
	}
	c.entries[key] = e
	c.bytes += size
}

func (c *contextRenders) drop(key string) {
	if old, ok := c.entries[key]; ok {
		c.bytes -= old.size()
		delete(c.entries, key)
	}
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
	e, err := h.renderVersion(ctx, accountID, name, version)
	if err != nil {
		return renderedContext{}, err
	}
	e.expires = now.Add(api.AgentContextInjectCacheSeconds * time.Second)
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

// renderVersion resolves name@version and renders its pinned files and rules.
func (h *Handler) renderVersion(ctx context.Context, accountID, name string, version int) (renderedContext, error) {
	res, files, err := h.AgentContextPins.Pinned(ctx, accountID, name, version)
	if err != nil {
		return renderedContext{}, err
	}
	var rules []agentcontext.Rule
	leftOut := 0
	if store, ok := h.AgentContextPins.(AgentContextRules); ok {
		if rules, leftOut, err = store.RuleFiles(ctx, accountID, res); err != nil {
			return renderedContext{}, err
		}
	}
	return renderedContext{res: res, text: agentcontext.Render(files, rules, leftOut)}, nil
}

// runMemory keeps a value per run. Bounded: the one unused for longest makes
// room. Keys are from memoryKey, because callers choose the length of a run's.
type runMemory[V any] struct {
	mu      sync.Mutex
	entries map[string]*remembered[V]
}

// memoryKey is a key of fixed length for the parts.
func memoryKey(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return string(sum[:])
}

type remembered[V any] struct {
	value V
	used  time.Time
}

func (m *runMemory[V]) get(key string) (V, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[key]
	if !ok {
		var none V
		return none, false
	}
	e.used = time.Now()
	return e.value, true
}

// update replaces the value of key with what change makes of it.
func (m *runMemory[V]) update(key string, change func(V) V) V {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[key]
	if !ok {
		if m.entries == nil {
			m.entries = make(map[string]*remembered[V])
		}
		if len(m.entries) >= api.AgentContextRuleRunsMax {
			oldest := ""
			for k, other := range m.entries {
				if oldest == "" || other.used.Before(m.entries[oldest].used) {
					oldest = k
				}
			}
			delete(m.entries, oldest)
		}
		e = &remembered[V]{}
		m.entries[key] = e
	}
	e.value, e.used = change(e.value), time.Now()
	return e.value
}

// nearestRules remembers which rules are nearest to a run's task, so its
// turns ask once.
type nearestRules struct{ runMemory[nearestEntry] }

type nearestEntry struct {
	// paths maps each rule found to its place among the matched rules.
	paths   map[string]int
	expires time.Time
}

// storedRun is what a run's Responses calls got so far. A call that continues
// a stored response does not hold the conversation before it, and the provider
// does not carry the instructions over.
type storedRun struct {
	// rules are hashes of the rules' paths, in the order they joined.
	rules []uint64
	// task is the text the run's rules by meaning are looked up for.
	task string
}

var rulePathSeed = maphash.MakeSeed()

// rulesFor decides which rules a call gets: those whose files or words its
// conversation names and, for a package with search by meaning, those
// nearest to the task. Meaning never fails a call; without a vector the
// others decide.
//
// A call that continues a stored response also gets the rules its run got
// before, if the run has a key and this process served it.
func (h *Handler) rulesFor(ctx context.Context, integration Integration, rendered renderedContext, format agentcontext.Format, body []byte, runKey string) agentcontext.Chosen {
	if len(rendered.text.Rules) == 0 {
		return nil
	}
	conversation := agentcontext.ReadConversation(format, body)
	chosen, complete := rendered.text.Match(conversation)
	if !complete && h.Log != nil {
		h.Log.Warn("agent context rules: the conversation is too long to compare all of it", "account_id", integration.AccountID,
			"context", rendered.res.Root.Name, "rules", len(rendered.text.Rules))
	}
	task, end := "", len(conversation.Said)-1
	if slices.ContainsFunc(rendered.text.Rules, func(r agentcontext.Rule) bool { return r.Description != "" }) {
		task = ruleTask(integration, conversation.Task)
	}
	if !conversation.Stored || runKey == "" {
		h.addNearest(ctx, integration.AccountID, rendered, chosen, task, end, runKey)
		return chosen
	}
	// By name: a promotion in the middle of a run keeps its rules.
	key := memoryKey(integration.AccountID, rendered.res.Root.Name, runKey)
	before, known := h.storedRuns.get(key)
	if known && conversation.Continues {
		task = before.task
	}
	h.addNearest(ctx, integration.AccountID, rendered, chosen, task, end, runKey)
	if known && conversation.Continues {
		// The rules sent before stay in their order, ahead of new ones.
		for p, at := range chosen {
			chosen[p] = len(before.rules) + at
		}
		for _, r := range rendered.text.Rules {
			if at := slices.Index(before.rules, maphash.String(rulePathSeed, r.Path)); at >= 0 {
				chosen[r.Path] = at
			}
		}
	}
	joined := rendered.text.InOrder(chosen)
	h.storedRuns.update(key, func(run storedRun) storedRun {
		// A new slice: another call may be reading the old one.
		rules := slices.Clone(run.rules)
		for _, r := range joined {
			if p := maphash.String(rulePathSeed, r.Path); !slices.Contains(rules, p) && len(rules) < 2*api.AgentContextRulesMax {
				rules = append(rules, p)
			}
		}
		return storedRun{rules: rules, task: task}
	})
	return chosen
}

// ruleTask is the part of a task that rules are looked up for by meaning, or
// "". The lookup stores the text and sends it to another integration, before
// this one's content policy has seen it: nothing sensitive may leave.
func ruleTask(integration Integration, task string) string {
	scan := newContentScan(integration.AIContentPolicy)
	if scan.text(task); task == "" || scan.blocked != "" {
		return ""
	}
	redacted, _ := airedact.Redact([]byte(truncateUTF8(task, 8*api.AgentContextRuleTaskMaxBytes)), airedact.Kinds...)
	return truncateUTF8(string(redacted), api.AgentContextRuleTaskMaxBytes)
}

// addNearest adds the rules nearest to the task to chosen. The place of a rule
// found late depends on the run's conversation, so each run has its own entry;
// the task's vector is stored and shared.
func (h *Handler) addNearest(ctx context.Context, accountID string, rendered renderedContext, chosen agentcontext.Chosen, task string, end int, runKey string) {
	described := map[string]bool{}
	for _, r := range rendered.text.Rules {
		if r.Description != "" {
			described[r.Path] = true
		}
	}
	store, ok := h.AgentContextPins.(AgentContextRules)
	if !ok || len(described) == 0 || task == "" {
		return
	}
	key := memoryKey(accountID, rendered.res.ID, task, runKey)
	for p, at := range h.nearestRules.find(key, end, func() ([]string, time.Duration) {
		lookup, cancel := context.WithTimeout(ctx, agentContextNearestTimeout)
		defer cancel()
		found, err := store.NearestChunks(lookup, accountID, rendered.res, task)
		if errors.Is(err, agentcontextstore.ErrNotFound) {
			return nil, api.AgentContextRuleNearestRetrySeconds * time.Second // Search by meaning is off.
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil, 0
			}
			if h.Log != nil {
				h.Log.Warn("agent context rules by meaning", "account_id", accountID, "context", rendered.res.Root.Name, "error", err)
			}
		}
		if err != nil || !found.Ran {
			return nil, api.AgentContextRuleNearestRetrySeconds * time.Second
		}
		var paths []string
		for _, hit := range found.Hits[:min(len(found.Hits), api.AgentContextRuleNearestMax)] {
			paths = append(paths, hit.Path)
		}
		if found.Indexing {
			return paths, api.AgentContextRuleNearestRetrySeconds * time.Second
		}
		return paths, api.AgentContextRuleNearestCacheSeconds * time.Second
	}) {
		if !described[p] {
			continue
		}
		if matched, ok := chosen[p]; !ok || at < matched {
			chosen[p] = at
		}
	}
}

// agentContextNearestTimeout bounds a lookup by meaning, which waits for the
// task's vector.
const agentContextNearestTimeout = (api.AgentContextEmbedQueryWaitMS + 500) * time.Millisecond

// find returns the entry of key, or finds and keeps it. What the first lookup
// finds belongs to the task and comes first. What a later one adds takes the
// place at, the conversation's end, behind the rules that were sent without it.
// Nothing found leaves again: a rule stays in its run.
func (n *nearestRules) find(key string, at int, find func() (paths []string, keep time.Duration)) map[string]int {
	e, later := n.get(key)
	if later && time.Now().Before(e.expires) {
		return e.paths
	}
	found, keep := find()
	if keep == 0 {
		return e.paths
	}
	return n.update(key, func(e nearestEntry) nearestEntry {
		paths := make(map[string]int, len(found))
		for _, p := range found {
			if paths[p] = 0; later {
				paths[p] = at
			}
		}
		maps.Copy(paths, e.paths)
		return nearestEntry{paths: paths, expires: time.Now().Add(keep)}
	}).paths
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
	test := binding != nil && binding.Test
	bound := value == "" && !test
	if value == "" || test {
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
	// turned off or a deleted package never stops AI traffic. A test run's
	// call is refused too, or the test would say nothing about the package.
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
	// The rules that matched come after the block every call gets, so that one
	// stays a cached prefix when a rule is added.
	rulesText, rules := rendered.text.RulesBlock(h.rulesFor(r.Context(), integration, rendered, format, ai.body, runKey))
	body := ai.body
	if rulesText != "" {
		body, err = agentcontext.Inject(format, body, rulesText)
	}
	if err == nil {
		body, err = agentcontext.Inject(format, body, rendered.text.Stable)
	}
	if err != nil {
		return refuse(http.StatusBadRequest, "agent_context_injection_unsupported", "The request body has no place for a system block", "", nil)
	}
	ai.body = body
	w.Header().Set(api.AgentContextHeader, fmt.Sprintf("%s@%d;res=%s", rendered.res.Root.Name, rendered.res.Root.Version, rendered.res.ID))
	return &contextInjection{res: rendered.res, format: format, bytes: len(rendered.text.Stable), rules: rules, test: test}, true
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
	if !ok || run.injected == nil || run.injected.test {
		return nil
	}
	res := run.injected.res
	return recorder.RecordRead(ctx, integration.AccountID, run.key, agentcontextstore.ReadEvent{
		Kind: api.AgentContextEventInject, Resolution: res, Package: res.Root.Name, Version: res.Root.Version, Source: run.source,
		Rules: run.injected.rules})
}
