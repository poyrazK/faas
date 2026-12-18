package mcpmanagement

import (
	"context"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/safetext"
)

// Some clients refuse a server that lists more than 128 tools (OpenAI's
// function limit), and every listed schema costs context on every turn. When
// the selected catalog is larger than Options.MaxListedTools each session
// lists a pinned set of core tools plus gregale_find_tools. A search adds its matches to that
// session's listing and the SDK sends notifications/tools/list_changed
// (ADR-20261121140000, amended by ADR-20261121190000). Every selected tool
// stays registered with its handler and checks, so a known name can be called
// directly; the cap applies to what tools/list shows.
const (
	findToolsName = "gregale_find_tools"
	// DefaultMaxListedTools is the cap the CLI and hosted bridge apply.
	DefaultMaxListedTools = 128
	maxFoundTools         = 20
	// capabilityRefresh is how often tools/list re-reads the account's
	// capabilities, so a capability released or withdrawn during a long
	// connection adds or removes its tools.
	capabilityRefresh = 5 * time.Minute
)

type queuedTool struct {
	name        string
	description string
	add         func()
}

type toolCatalog struct {
	mu      sync.Mutex
	pending []queuedTool
	// Above the limit, each session lists pinned tools, discovery, and its
	// own search results. Keep the pinned set fixed across searches.
	deferring bool
	limit     int
	pinned    map[string]bool
	// findable are the registered unpinned tools a session lists once found.
	findable map[string]queuedTool
	// found lists discoveries oldest first. The nil key is for this
	// server's OAuth grant, whose HTTP requests use temporary SDK sessions.
	found map[*mcp.ServerSession][]string
	// gated are the selected capability-gated tools; hidden are those whose
	// capability is off for the account and are not registered.
	gated        map[string]queuedTool
	hidden       map[string]bool
	capsReadAt   time.Time
	refreshEvery time.Duration
}

func (m *management) queueTool(name, description string, add func()) {
	m.catalog.mu.Lock()
	defer m.catalog.mu.Unlock()
	m.catalog.pending = append(m.catalog.pending, queuedTool{name: name, description: description, add: add})
}

// toolCapability names the product capability (pkg/productcap) behind a
// tool whose API is refused while that capability is off. Previews were
// listed to every account although each call failed (ADR-20261121140000).
var toolCapability = map[string]string{
	postgresBackupCheckTool:                  "native-postgres-operations",
	postgresBackupVerificationTool:           "native-postgres-operations",
	environmentBackupCheckTool:               "native-postgres-operations",
	environmentBackupAlertsTool:              "native-postgres-operations",
	environmentBackupCoverageTool:            "native-postgres-operations",
	environmentBackupSchedulePreviewTool:     "native-postgres-operations",
	projectBackupScheduleImpactTool:          "native-postgres-operations",
	projectBackupScheduleRecommendationsTool: "native-postgres-operations",
	projectBackupScheduleChangePlanTool:      "native-postgres-operations",
	projectBackupScheduleIssuesTool:          "native-postgres-operations",
	projectBackupScheduleHistoryTool:         "native-postgres-operations",
	projectBackupScheduleRecoveryStatusTool:  "native-postgres-operations",
	projectBackupScheduleRecoveryTool:        "native-postgres-operations",
	projectBackupScheduleFirstRunTool:        "native-postgres-operations",
	planEnvironmentBackupBatchTool:           "native-postgres-operations",
	applyEnvironmentBackupBatchTool:          "native-postgres-operations",
	getEnvironmentBackupBatchTool:            "native-postgres-operations",
	planPostgresBackupRefreshTool:            "native-postgres-operations",
	applyPostgresBackupRefreshTool:           "native-postgres-operations",
	getPostgresBackupRefreshTool:             "native-postgres-operations",
	"gregale_search_logs":                    "log-search",
	"gregale_get_log_facets":                 "log-search",
	"gregale_list_incidents":                 "incidents",
	"gregale_get_incident":                   "incidents",
	"gregale_acknowledge_incident":           "incidents",
	"gregale_add_incident_note":              "incidents",
	"gregale_get_insight_events":             "product-analytics",
	"gregale_get_insight_funnel":             "product-analytics",
	"gregale_get_insight_retention":          "product-analytics",
	"gregale_get_insight_requests":           "product-analytics",
	"gregale_list_insight_cohorts":           "product-analytics",
	"gregale_list_saved_insights":            "saved-insights",
	"gregale_run_saved_insight":              "saved-insights",
	"gregale_auth_setup":                     "application-auth",
	"gregale_auth_status":                    "application-auth",
	"gregale_get_auth_config":                "application-auth",
}

// unavailableCapabilities reads the account's hidden and disabled
// capabilities. ok is false when the read failed; the caller then keeps
// what it showed, and apid still refuses calls to an unavailable feature.
func (m *management) unavailableCapabilities(ctx context.Context) (map[string]bool, bool) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c, err := m.client.GetCapabilities(ctx)
	if err != nil {
		return nil, false
	}
	out := map[string]bool{}
	for _, id := range c.HiddenCapabilities {
		out[id] = true
	}
	for _, capability := range c.Capabilities {
		if !capability.Enabled {
			out[capability.Key] = true
		}
	}
	// A sub-capability is off with its parent; an apid that predates the
	// sub-capability does not list it at all.
	for child, parent := range capabilityParent {
		if out[parent] {
			out[child] = true
		}
	}
	return out, true
}

// capabilityParent names the parent of a capability tools are gated on,
// where the parent gates them too (pkg/productcap's parent field).
var capabilityParent = map[string]string{
	"sandbox-checkpoints":   sandboxCapability,
	"sandbox-named-volumes": sandboxCapability,
}

// publishCatalog registers the queued tools and, above the cap, lists only
// pinned and discovered tools per session. Agent-key servers select toolsets per request and list
// them all. A capability read happens only when a gated tool is selected,
// so a core catalog starts without an API request.
//
//nolint:contextcheck // Server construction has no request context; the read is bounded by its own timeout.
func (m *management) publishCatalog(s *mcp.Server) {
	c := &m.catalog
	c.mu.Lock()
	pending := c.pending
	c.pending = nil
	c.gated, c.hidden, c.found, c.refreshEvery = map[string]queuedTool{}, map[string]bool{}, map[*mcp.ServerSession][]string{}, capabilityRefresh
	if m.opts.HideUnavailableCapabilities {
		for _, t := range pending {
			if toolCapability[t.name] != "" {
				c.gated[t.name] = t
			}
		}
	}
	c.mu.Unlock()
	if len(c.gated) > 0 {
		unavailable, _ := m.unavailableCapabilities(context.Background())
		c.mu.Lock()
		c.capsReadAt = time.Now()
		for name := range c.gated {
			if unavailable[toolCapability[name]] {
				c.hidden[name] = true
			}
		}
		c.mu.Unlock()
	}
	limit := m.opts.MaxListedTools
	c.deferring = limit > 0 && len(pending) > limit && !m.opts.agentKeyToolsetSelection
	c.limit, c.findable = limit, map[string]queuedTool{}
	if c.deferring {
		c.pinned = pinnedCatalogTools(pending, limit)
	}
	for _, t := range pending {
		if c.hidden[t.name] {
			continue
		}
		if c.deferring && !c.pinned[t.name] {
			c.findable[t.name] = t
		}
		t.add()
	}
	if c.deferring {
		m.toolNames[findToolsName] = true
		m.toolWrites[findToolsName] = false
		destructive := false
		mcp.AddTool(s, &mcp.Tool{Name: findToolsName, Title: toolTitle(findToolsName), Description: "Find tools available to this connection by task or name, for example release recovery, postgres schema, or budget. Refresh tools/list to see the matching schemas, then call the returned tools.", OutputSchema: registeredToolOutputSchema(findToolsName), Annotations: &mcp.ToolAnnotations{Title: toolTitle(findToolsName), ReadOnlyHint: true, DestructiveHint: &destructive, IdempotentHint: true, OpenWorldHint: toolOpenWorld(findToolsName)}},
			toolHandler(m, findToolsName, true, func(ctx context.Context, a findToolsArgs) (any, error) { return m.findTools(ctx, s, a) }))
	}
	if c.deferring || len(c.gated) > 0 {
		s.AddReceivingMiddleware(m.catalogMiddleware(s))
	}
}

// Prioritize entry points that let a new connection identify a release,
// inspect the response, and resume an approved or interrupted operation.
func pinnedCatalogTools(tools []queuedTool, limit int) map[string]bool {
	const discoverySlots = 1
	reserved := min(maxFoundTools, max(1, limit/8))
	budget := max(0, limit-discoverySlots-reserved)
	priority := []string{
		openReleaseTool, continueFirstDeployTool, listFirstGitPreviewsTool, planFirstGitPreviewTool, continueFirstGitPreviewTool, firstGitProductionTrackingTool, "gregale_context",
		previewReviewTool, getDeploymentRebuildTool, getReleaseBuildLogsTool,
		previewInspectionTool, "gregale_verify_preview", "gregale_verify_application_response",
		productionPromotionVerifyTool, incidentRepairStatusTool, "gregale_get_deployment",
		"gregale_get_saved_plan", "gregale_check_plan", "gregale_plan_promotion",
		"gregale_wait_for_approval", "gregale_get_action_outcome", "gregale_get_plan",
		"gregale_get_action", "gregale_get_rollback", "gregale_promote_deployment",
	}

	names := make([]string, 0, len(tools))
	for _, t := range tools {
		if toolsetIncludes(t.name, ToolsetCore) {
			names = append(names, t.name)
		}
	}
	slices.Sort(names)
	pinned := make(map[string]bool, budget)
	for _, name := range slices.Concat(priority, names) {
		if len(pinned) == budget {
			break
		}
		if _, selected := slices.BinarySearch(names, name); selected {
			pinned[name] = true
		}
	}
	return pinned
}

// catalogMiddleware refreshes capability-gated tools and narrows each
// session's tools/list page to its pinned and discovered tools.
func (m *management) catalogMiddleware(s *mcp.Server) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != "tools/list" {
				return next(ctx, method, req)
			}
			m.refreshCapabilities(ctx, s)
			result, err := next(ctx, method, req)
			page, ok := result.(*mcp.ListToolsResult)
			if err != nil || !ok || !m.catalog.deferring {
				return result, err
			}
			session, _ := req.GetSession().(*mcp.ServerSession)
			c := &m.catalog
			c.mu.Lock()
			found := c.found[catalogSession(ctx, session)]
			filtered := *page
			filtered.Tools = make([]*mcp.Tool, 0, len(page.Tools))
			for _, tool := range page.Tools {
				if tool.Name == findToolsName || (!c.hidden[tool.Name] && (c.pinned[tool.Name] || slices.Contains(found, tool.Name))) {
					filtered.Tools = append(filtered.Tools, tool)
				}
			}
			c.mu.Unlock()
			return &filtered, nil
		}
	}
}

// refreshCapabilities re-reads capabilities once per refresh interval and
// registers or removes gated tools whose capability changed. Registering or
// removing a tool sends notifications/tools/list_changed.
func (m *management) refreshCapabilities(ctx context.Context, s *mcp.Server) {
	c := &m.catalog
	c.mu.Lock()
	due := len(c.gated) > 0 && time.Since(c.capsReadAt) >= c.refreshEvery
	if due {
		c.capsReadAt = time.Now()
	}
	c.mu.Unlock()
	if !due {
		return
	}
	unavailable, ok := m.unavailableCapabilities(ctx)
	if !ok {
		return
	}
	var shown []queuedTool
	var removed []string
	c.mu.Lock()
	for name, t := range c.gated {
		off := unavailable[toolCapability[name]]
		switch {
		case off && !c.hidden[name]:
			c.hidden[name] = true
			removed = append(removed, name)
			delete(c.findable, name)
			for session, found := range c.found {
				c.found[session] = slices.DeleteFunc(found, func(n string) bool { return n == name })
			}
		case !off && c.hidden[name]:
			delete(c.hidden, name)
			shown = append(shown, t)
			if c.deferring && !c.pinned[name] {
				c.findable[name] = t
			}
		}
	}
	if len(removed) > 0 {
		s.RemoveTools(removed...)
	}
	// Gated names stay in m.toolNames from registration, so telemetry keeps
	// labeling them without a write here.
	for _, t := range shown {
		t.add()
	}
	c.mu.Unlock()
}

// Each OAuth grant has its own management server. The stateless HTTP
// transport creates a fresh SDK session on every request, so keep its
// discovery state on the grant server. Stdio uses the actual MCP session.
func catalogSession(ctx context.Context, session *mcp.ServerSession) *mcp.ServerSession {
	if _, hosted := ctx.Value(grantContextKey{}).(*oauthGrant); hosted {
		return nil
	}
	return session
}

type findToolsArgs struct {
	Query string `json:"query" jsonschema:"Words describing the task or part of a tool name"`
	Limit int    `json:"limit,omitempty" jsonschema:"Most tools to add; default 8, at most 20"`
}

type foundTool struct {
	Name        string `json:"name"`
	Toolset     string `json:"toolset,omitempty"`
	Description string `json:"description"`
}

type findToolsResult struct {
	Tools     []foundTool `json:"tools"`
	Removed   []string    `json:"removed,omitempty"`
	Remaining int         `json:"remaining_unlisted"`
	Note      string      `json:"note"`
}

func (m *management) findTools(ctx context.Context, s *mcp.Server, a findToolsArgs) (any, error) {
	words := strings.Fields(strings.ToLower(a.Query))
	if len(words) == 0 || len(a.Query) > 200 {
		return nil, invalid("invalid_query", "query must name the task in at most 200 characters")
	}
	limit := a.Limit
	if limit <= 0 {
		limit = 8
	}
	var session *mcp.ServerSession
	if req, ok := ctx.Value(toolRequestKey{}).(*mcp.CallToolRequest); ok {
		session = catalogSession(ctx, req.Session)
	}
	c := &m.catalog
	c.mu.Lock()
	m.pruneClosedSessionsLocked(s)
	found := c.found[session]
	slots := c.limit - len(c.pinned) - 1 // Keep discovery listed.
	limit = min(limit, maxFoundTools, max(1, slots))
	candidates := map[string]queuedTool{}
	for name, t := range c.findable {
		if !slices.Contains(found, name) {
			candidates[name] = t
		}
	}
	matches := matchTools(candidates, words, limit)
	var removed []string
	if slots > 0 {
		for len(found)+len(matches) > slots {
			removed = append(removed, found[0])
			found = found[1:]
		}
		for _, t := range matches {
			found = append(found, t.name)
		}
		c.found[session] = found
		if session != nil && len(matches) > 0 {
			// Re-adding one registered tool unchanged sends
			// notifications/tools/list_changed for the updated listing.
			matches[0].add()
		}
	}
	out := findToolsResult{Tools: []foundTool{}, Removed: removed, Remaining: len(c.findable) - len(found)}
	c.mu.Unlock()
	for _, t := range matches {
		set, _ := ToolsetOf(t.name)
		out.Tools = append(out.Tools, foundTool{Name: t.name, Toolset: set, Description: firstSentence(t.description)})
	}
	switch {
	case len(out.Tools) == 0:
		out.Note = "No unlisted tool matches; listed tools already cover it, or try other words."
	case slots == 0:
		out.Note = "Call the matching tool by name. This connection has one list slot and uses it for discovery."
	case session == nil:
		out.Note = "Added to this connection's tool list. Refresh tools/list to see their schemas, or call them by name."
	default:
		out.Note = "Added to this session's tool list (notifications/tools/list_changed). If your client does not refresh, call the tools by name or reconnect with --tools " + toolsetsOf(out.Tools) + "."
	}
	return out, nil
}

// pruneClosedSessionsLocked forgets the found tools of closed sessions, so a
// long-lived hosted server does not accumulate them.
func (m *management) pruneClosedSessionsLocked(s *mcp.Server) {
	live := map[*mcp.ServerSession]bool{}
	for session := range s.Sessions() {
		live[session] = true
	}
	for session := range m.catalog.found {
		if session != nil && !live[session] {
			delete(m.catalog.found, session)
		}
	}
}

// matchTools ranks unlisted tools: an exact name first, then name words, then
// description words.
func matchTools(candidates map[string]queuedTool, words []string, limit int) []queuedTool {
	type scored struct {
		t     queuedTool
		score int
	}
	var ranked []scored
	for name, t := range candidates {
		score := 0
		description := strings.ToLower(t.description)
		for _, w := range words {
			switch {
			case w == name:
				score += 100
			case strings.Contains(name, w):
				score += 5
			case strings.Contains(description, w):
				score++
			}
		}
		if score > 0 {
			ranked = append(ranked, scored{t, score})
		}
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].t.name < ranked[j].t.name
	})
	out := []queuedTool{}
	for _, r := range ranked {
		if len(out) == limit {
			break
		}
		out = append(out, r.t)
	}
	return out
}

func firstSentence(description string) string {
	if i := strings.Index(description, ". "); i > 0 {
		description = description[:i+1]
	}
	if len(description) > 240 {
		description = safetext.Truncate(description, 237) + "..."
	}
	return description
}

func toolsetsOf(tools []foundTool) string {
	seen := map[string]bool{ToolsetCore: true}
	sets := []string{ToolsetCore}
	for _, t := range tools {
		if t.Toolset != "" && !seen[t.Toolset] {
			seen[t.Toolset] = true
			sets = append(sets, t.Toolset)
		}
	}
	return strings.Join(sets, ",")
}
