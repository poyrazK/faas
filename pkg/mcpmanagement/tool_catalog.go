package mcpmanagement

import (
	"context"
	"slices"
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
	// Published definitions for connection-specific documentation. After
	// startup, capability refreshes hold mu while registering tools.
	references map[string]*mcp.Tool
	// Above the limit, each session lists pinned tools, discovery, and its
	// own search results. Keep the pinned set fixed across searches.
	deferring bool
	limit     int
	pinned    map[string]bool
	// findable are the registered unpinned tools a session lists once found.
	findable map[string]queuedTool
	// Keep ranking independent of the session's past discoveries. Hidden
	// capabilities are filtered under mu at search time, including on refresh.
	index []discoveryEntry
	// found lists discoveries oldest first. The nil key is for this
	// server's OAuth grant, whose HTTP requests use temporary SDK sessions.
	found map[*mcp.ServerSession][]string
	// gated are the selected capability-gated tools; hidden are those whose
	// capability is off for the account and are not registered.
	gated        map[string]queuedTool
	hidden       map[string]bool
	capsReadAt   time.Time
	refreshEvery time.Duration
	// extra are the sandbox tools listed under their own names
	// (sandbox_session_tools.go): always listed, never deferred.
	extra map[string]bool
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
	aiGatewayTool:                            "ai-gateway",
	aiComparisonTool:                         "ai-model-comparisons",
	planAIComparisonTool:                     "ai-model-comparisons",
	aiTaskCanariesTool:                       "ai-task-canaries",
	planAITaskCanaryTool:                     "ai-task-canaries",
	aiTaskStudiesTool:                        "ai-task-studies",
	listIssuesTool:                           "issues",
	getIssueTool:                             "issues",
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
	"agent-contexts":        sandboxCapability,
	desktopRunsCapability:   sandboxCapability,
	browserRunsCapability:   sandboxCapability,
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
	c.references = make(map[string]*mcp.Tool, len(pending))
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
		c.pinned = pinnedCatalogTools(pending, limit, slices.Contains(m.opts.Toolsets, ToolsetSandbox))
		c.index = make([]discoveryEntry, 0, len(pending))
		for _, t := range pending {
			c.index = append(c.index, indexTool(t))
		}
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
		c.references[findToolsName] = &mcp.Tool{Name: findToolsName, Title: toolTitle(findToolsName), Description: "Find Gregale tools by task or exact name. Preview without changing tools. Refresh tools/list only when added is positive.", InputSchema: toolInputSchema[findToolsArgs](), OutputSchema: registeredToolOutputSchema(findToolsName), Annotations: &mcp.ToolAnnotations{Title: toolTitle(findToolsName), ReadOnlyHint: true, DestructiveHint: &destructive, IdempotentHint: true, OpenWorldHint: toolOpenWorld(findToolsName)}}
		mcp.AddTool(s, c.references[findToolsName],
			toolHandler(m, findToolsName, true, func(ctx context.Context, a findToolsArgs) (any, error) { return m.findTools(ctx, s, a) }))
	}
	if c.deferring || len(c.gated) > 0 {
		s.AddReceivingMiddleware(m.catalogMiddleware(s))
	}
}

// Prioritize entry points that let a new connection identify a release,
// inspect the response, and resume an approved or interrupted operation.
//
// A connection that names the sandbox toolset also keeps sandboxEssentialTools
// listed (ADR-20270101160500 §6): without them its first listing showed no
// way to open a sandbox. The all selection does not name it.
func pinnedCatalogTools(tools []queuedTool, limit int, sandbox bool) map[string]bool {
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
		if toolsetIncludes(t.name, ToolsetCore) || sandbox && slices.Contains(sandboxEssentialTools, t.name) {
			names = append(names, t.name)
		}
	}
	slices.Sort(names)
	if sandbox {
		priority = append(priority, sandboxEssentialTools...)
	}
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

// sandboxEssentialTools are the sandbox tools most sessions need: open a
// sandbox, work in it, share and save the work, and close it. The rest of
// the sandbox toolset is found by search or called by name.
var sandboxEssentialTools = []string{
	"gregale_create_sandbox", "gregale_get_sandbox", "gregale_run_sandbox_command",
	"gregale_read_sandbox_file", "gregale_edit_sandbox_file", searchSandboxFilesTool,
	startSandboxServiceTool, "gregale_expose_sandbox_port", "gregale_create_sandbox_checkpoint",
	"gregale_close_sandbox",
}

// sandboxInstructions tell a client how the sandbox tools fit together.
const sandboxInstructions = " To work in a sandbox: open one with gregale_create_sandbox, run commands with gregale_run_sandbox_command, and use background or a named service for anything longer than 60 seconds. Keep one sandbox for a whole task. Save a checkpoint before risky work. When a command fails, read its hint before you retry. Close the sandbox when done; it bills while it runs."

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
				if c.visibleLocked(tool.Name, found) {
					filtered.Tools = append(filtered.Tools, tool)
				}
			}
			c.mu.Unlock()
			return &filtered, nil
		}
	}
}

func (c *toolCatalog) visibleLocked(name string, found []string) bool {
	return c.extra[name] || !c.hidden[name] && (!c.deferring || name == findToolsName || c.pinned[name] || slices.Contains(found, name))
}

// Match tools/list without changing discovery state. Agent keys select a
// catalog per request, and separate SDK sessions can discover different tools.
func (m *management) visibleTool(ctx context.Context, name string) *mcp.Tool {
	if !m.toolListedForContext(ctx, name) {
		return nil
	}
	session := toolCatalogSession(ctx)
	c := &m.catalog
	c.mu.Lock()
	defer c.mu.Unlock()
	tool := c.references[name]
	if tool == nil || !c.visibleLocked(name, c.found[session]) {
		return nil
	}
	snapshot := *tool
	return &snapshot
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

func toolCatalogSession(ctx context.Context) *mcp.ServerSession {
	if req, ok := ctx.Value(toolRequestKey{}).(*mcp.CallToolRequest); ok {
		return catalogSession(ctx, req.Session)
	}
	return nil
}

type findToolsArgs struct {
	Query   string `json:"query"`
	Limit   int    `json:"limit,omitempty" jsonschema:"Default up to 3, max 20"`
	Preview bool   `json:"preview,omitempty"`
}

type foundTool struct {
	Name        string `json:"name"`
	Toolset     string `json:"toolset,omitempty"`
	Description string `json:"description"`
	ReadOnly    bool   `json:"read_only"`
	Listed      bool   `json:"listed"`
}

type findToolsResult struct {
	Tools     []foundTool `json:"tools"`
	Added     int         `json:"added"`
	Removed   []string    `json:"removed,omitempty"`
	Remaining int         `json:"remaining_unlisted"`
	Note      string      `json:"note"`
}

func (m *management) findTools(ctx context.Context, s *mcp.Server, a findToolsArgs) (any, error) {
	if strings.TrimSpace(a.Query) == "" || len(a.Query) > 200 {
		return nil, invalid("invalid_query", "query must name the task in at most 200 characters")
	}
	query := parseDiscoveryQuery(a.Query)
	session := toolCatalogSession(ctx)
	c := &m.catalog
	c.mu.Lock()
	defer c.mu.Unlock()
	m.pruneClosedSessionsLocked(s)
	found := c.found[session]
	slots := c.limit - len(c.pinned) - 1
	limit := a.Limit
	if limit <= 0 {
		limit = 3
	}
	limit = min(limit, maxFoundTools)
	if !a.Preview {
		limit = min(limit, max(1, slots))
	}
	matches := m.matchToolsLocked(query, limit, a.Limit <= 0)
	out := findToolsResult{Tools: []foundTool{}}
	if !a.Preview && slots > 0 {
		// Retain existing matches in their original positions. Evict only
		// older unrelated entries, even if the oldest also matches this query.
		var add []string
		for _, t := range matches {
			if !c.visibleLocked(t.name, found) {
				add = append(add, t.name)
			}
		}
		if len(add) > 0 {
			remove := len(found) + len(add) - slots
			if remove > 0 {
				found = slices.DeleteFunc(found, func(name string) bool {
					if len(out.Removed) == remove || slices.ContainsFunc(matches, func(t discoveryEntry) bool { return t.name == name }) {
						return false
					}
					out.Removed = append(out.Removed, name)
					return true
				})
			}
			found = append(found, add...)
			c.found[session] = found
			out.Added = len(add)
			if session != nil {
				// Re-register one unchanged tool to send tools/list_changed.
				c.findable[add[0]].add()
			}
		}
	}
	out.Remaining = len(c.findable) - len(found)
	for _, t := range matches {
		set, _ := ToolsetOf(t.name)
		out.Tools = append(out.Tools, foundTool{Name: t.name, Toolset: set, Description: t.description,
			Listed: c.visibleLocked(t.name, found), ReadOnly: !m.toolWrites[t.name]})
	}
	switch {
	case len(out.Tools) == 0:
		out.Note = "No unlisted tool matches. Try another task or tool name."
	case slots == 0:
		out.Note = "Call by name. This connection has only one list slot, used for discovery."
	case a.Preview:
		out.Note = "Preview only. Search again by exact name to add an unlisted tool."
	case out.Added == 0:
		out.Note = "Already listed. Use the existing schemas."
	case session == nil:
		out.Note = "Added to this connection. Refresh tools/list for schemas or call by name."
	default:
		out.Note = "Refresh tools/list for schemas or call by name. To reconnect use --tools " + toolsetsOf(out.Tools) + "."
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
