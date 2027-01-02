package sandboxes

// adr: 20261218142233 — sandbox tools: a session's disk published as a
// versioned tool. A publish records the version and its source checkpoint
// at once; the publish worker (tools_worker.go) boots the disk clean,
// checkpoints that as the version's ready checkpoint and runs the examples.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/mcphosting"
	"github.com/onebox-faas/faas/pkg/mcptoolscan"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/sandboxtool"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// ToolStore keeps sandbox tools and the checkpoints and sessions their
// publish pipeline makes.
type ToolStore interface {
	CheckpointStore
	PublishSandboxTool(ctx context.Context, a agentstore.SandboxToolPublish) (agentstore.SandboxTool, agentstore.SandboxToolVersion, error)
	SandboxTools(ctx context.Context, accountID, name string) ([]agentstore.SandboxTool, error)
	SandboxToolVersions(ctx context.Context, toolID string, n int) ([]agentstore.SandboxToolVersion, error)
	DeleteSandboxTool(ctx context.Context, accountID, name string) error
	DeleteSandboxToolVersion(ctx context.Context, accountID, name string, n int) error
	SetSandboxToolVersionPrice(ctx context.Context, accountID, toolID string, n int, priceMillicents int64) error
	ClaimSandboxToolVersion(ctx context.Context) (agentstore.SandboxToolVersion, error)
	SaveSandboxToolVersion(ctx context.Context, v agentstore.SandboxToolVersion, delay time.Duration, release bool) error
	ToolSandboxCheckpoint(ctx context.Context, accountID, toolVersionID, ref string) (agentstore.SandboxCheckpoint, error)
	DeleteToolSandboxCheckpoint(ctx context.Context, accountID, toolVersionID, ref string) error
	CloseSandbox(ctx context.Context, accountID, id string) (agentstore.Sandbox, error)
	CreateSandboxToolCall(ctx context.Context, a agentstore.SandboxToolCallCreate) (agentstore.SandboxToolCall, bool, error)
	SandboxToolCallByKey(ctx context.Context, callerAccountID, key string) (agentstore.SandboxToolCall, error)
	SandboxToolCall(ctx context.Context, accountID, id string) (agentstore.SandboxToolCall, error)
	SandboxToolCalls(ctx context.Context, q agentstore.SandboxToolCallQuery) ([]agentstore.SandboxToolCallRecord, error)
	SandboxToolCallTotals(ctx context.Context, q agentstore.SandboxToolCallQuery) (agentstore.SandboxToolCallTotals, error)
	ClaimSandboxToolCall(ctx context.Context) (agentstore.SandboxToolCall, error)
	SaveSandboxToolCall(ctx context.Context, c agentstore.SandboxToolCall, delay time.Duration, release bool) error
	RenewSandboxToolCallLease(ctx context.Context, id, token string) error
	SandboxDiskOnlyBooted(ctx context.Context, accountID, sessionID string) (bool, error)
	PruneSandboxToolCalls(ctx context.Context) error
	SandboxCapacityFull(ctx context.Context, accountID string, ramMB int) (bool, error)
}

// toolsCapability is the product capability of the sandbox tool routes.
const toolsCapability = "sandbox-tools"

// toolRequestMaxBytes bounds a publish: two schemas and the examples.
var toolRequestMaxBytes = int64(2*api.SandboxToolSchemaMaxBytes + api.SandboxToolExamplesMax*api.SandboxToolInputMaxBytes + 64<<10)

func (h *Handler) toolsOn() bool { return h.Persistent && h.Checkpoints && h.Tools }

// tools returns the store when sandbox tools are on for acct, or writes
// sandbox_unsupported.
func (h *Handler) tools(w http.ResponseWriter, acct state.Account) (ToolStore, bool) {
	if !h.configured(w) {
		return nil, false
	}
	store, ok := h.Store.(ToolStore)
	if !ok || !h.toolsOn() || !h.capabilityOn(nil, acct, toolsCapability) {
		api.WriteProblem(w, api.ErrSandboxUnsupported("tool", "sandbox tools are not available on this platform yet"))
		return nil, false
	}
	return store, true
}

// PublishTool handles POST /v1/sandbox-tools: the session's disk becomes
// the next version of the tool, publishing. Read the version to follow the
// pipeline; it is ready once its examples pass.
func (h *Handler) PublishTool(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.tools(w, acct)
	if !ok {
		return
	}
	var body api.PublishSandboxToolRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, toolRequestMaxBytes) {
		return
	}
	idx := acct.Plan.PlanIndex()
	if api.SandboxToolsMax[idx] == 0 {
		api.WriteProblem(w, api.ErrAgentLimit(acct.Plan, "SandboxToolsMax", 0, 1))
		return
	}
	pub, err := sandboxtool.ValidatePublish(body, api.SandboxExecTimeoutMaxSec[idx])
	if err != nil {
		api.WriteProblem(w, toolInvalid(err))
		return
	}
	if prob := toolPriceProblem(body.PriceMillicents); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := toolSafetyProblem(body); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	sb, err := h.Store.Sandbox(r.Context(), acct.ID, body.SandboxID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.tool.publish", err))
		return
	}
	if RepairSession(sb) {
		api.WriteProblem(w, h.problem(acct, "sandbox.tool.publish", agentstore.ErrNotFound))
		return
	}
	// The session ID is in the body, so the route's path gate for a job's
	// session never saw it: a version is a checkpoint of the session's
	// disk, which a job that uses secrets must not hand out.
	if prob := h.CheckJobSandboxAccess(r.Context(), acct.ID, sb.ID); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if sb.RequiresAppRead && !CanAccessLinkedApp(r, acct) {
		// The version would run with the linked app's access, as a
		// checkpoint of the session would.
		api.WriteProblem(w, linkedAppAccessDenied())
		return
	}
	if len(sb.Buckets) > 0 {
		api.WriteProblem(w, api.ErrSandboxBucketAttached("published as a tool"))
		return
	}
	if prob := identityCopyProblem(sb, "published as a tool"); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if len(sb.Credentials) > 0 {
		// A version starts from a checkpoint of this session, and a
		// checkpoint start keeps the source's brokered credentials: every
		// call, a grantee's too, would use them (ADR-20261218142233 §1).
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeSandboxToolInvalid, "Sandbox tool would carry credentials",
			"the session has brokered credentials and a version must carry none; publish from a session without them"))
		return
	}
	if prob := h.syncToolSource(r.Context(), acct, sb); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	tool, v, err := store.PublishSandboxTool(r.Context(), agentstore.SandboxToolPublish{AccountID: acct.ID, Name: body.Name,
		SessionID: sb.ID, Command: pub.Command, Description: body.Description, InputSchema: body.InputSchema,
		OutputSchema: nullableSchema(body.OutputSchema), Examples: body.Examples, TimeoutSec: pub.TimeoutSec,
		PriceMillicents: body.PriceMillicents, ToolsMax: api.SandboxToolsMax[idx], VersionsMax: api.SandboxToolVersionsMax[idx]})
	if err != nil {
		api.WriteProblem(w, h.toolProblem(acct, "sandbox.tool.publish", body.Name, err))
		return
	}
	h.auditTool(r.Context(), "sandbox.tool.published", acct.ID, tool.Name, v.N, sb.ID)
	httpkit.WriteJSON(w, http.StatusAccepted, api.PublishSandboxToolResponse{Tool: toolView(tool, nil), Version: toolVersionView(v)})
}

// toolSourceSyncTimeout bounds the guest sync before a publish.
const toolSourceSyncTimeout = 30 * time.Second

// syncToolSource flushes the session's page cache to its disk before the
// source checkpoint is captured: the version boots that disk without the
// session's memory, so a write still only in the page cache would be lost
// (ADR-20261218142233 §5). Only a running session can be synced.
func (h *Handler) syncToolSource(ctx context.Context, acct state.Account, sb agentstore.Sandbox) *api.Problem {
	notRunning := api.NewProblem(http.StatusConflict, api.CodeSandboxToolInvalid, "Sandbox tool source is not running",
		"a version is published from a running session, whose files are flushed to its disk first; resume it and publish again")
	if sb.State != agentstore.SandboxReady || h.JobClient == nil {
		return notRunning
	}
	token := h.view(acct, sb, true).Token
	if token == "" {
		return notRunning
	}
	body := struct {
		Cmd       []string `json:"cmd"`
		TimeoutMS int      `json:"timeout_ms"`
	}{[]string{"sync"}, int(toolSourceSyncTimeout / time.Millisecond)}
	raw, err := h.JobClient.SandboxData(ctx, sb.ID, token, http.MethodPost, "/exec", nil, body)
	var res sandboxproto.ExecResult
	if err != nil || json.Unmarshal(raw, &res) != nil || res.ExitCode != 0 || res.TimedOut || res.Killed {
		return api.NewProblem(http.StatusConflict, api.CodeSandboxToolInvalid, "Sandbox tool source could not be synced",
			"the session's files could not be flushed to its disk; publish again")
	}
	return nil
}

// toolSafetyProblem runs the MCP tool safety scan (ADR-20261128135329) over
// what other agents will read: a high finding refuses the publish.
func toolSafetyProblem(body api.PublishSandboxToolRequest) *api.Problem {
	var input map[string]any
	_ = json.Unmarshal(body.InputSchema, &input) // ValidatePublish parsed it already.
	report := mcptoolscan.Scan(mcphosting.Contract{Tools: []mcphosting.Tool{{Name: body.Name, Description: body.Description,
		InputSchema: input, OutputSchema: nullableSchema(body.OutputSchema)}}})
	for _, f := range report.Findings {
		if f.Severity == mcptoolscan.SeverityHigh {
			return api.NewProblem(http.StatusUnprocessableEntity, api.CodeSandboxToolUnsafe, "Sandbox tool refused by the safety scan",
				fmt.Sprintf("%s at %s (%s): other agents read this text, so it must not carry instructions to them", f.Rule, f.Path, f.Excerpt))
		}
	}
	return nil
}

func nullableSchema(raw json.RawMessage) json.RawMessage {
	if !sandboxtool.HasSchema(raw) {
		return nil
	}
	return raw
}

func toolInvalid(err error) *api.Problem {
	var fe *sandboxtool.FieldError
	if errors.As(err, &fe) {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeSandboxToolInvalid, "Invalid sandbox tool", fe.Error())
	}
	return api.NewProblem(http.StatusUnprocessableEntity, api.CodeSandboxToolInvalid, "Invalid sandbox tool", err.Error())
}

// ListTools handles GET /v1/sandbox-tools.
func (h *Handler) ListTools(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.tools(w, acct)
	if !ok {
		return
	}
	tools, err := store.SandboxTools(r.Context(), acct.ID, "")
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.tool.list", err))
		return
	}
	out := api.ListSandboxToolsResponse{Tools: make([]api.SandboxTool, 0, len(tools))}
	for _, t := range tools {
		out.Tools = append(out.Tools, toolView(t, nil))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetTool handles GET /v1/sandbox-tools/{name}: the tool and its versions.
func (h *Handler) GetTool(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.readTool(w, r, acct, 0)
}

// GetToolVersion handles GET /v1/sandbox-tools/{name}/versions/{n}.
func (h *Handler) GetToolVersion(w http.ResponseWriter, r *http.Request, acct state.Account) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 1 {
		api.WriteProblem(w, api.ErrValidation("the version must be a number from 1"))
		return
	}
	h.readTool(w, r, acct, n)
}

func (h *Handler) readTool(w http.ResponseWriter, r *http.Request, acct state.Account, n int) {
	store, ok := h.tools(w, acct)
	if !ok {
		return
	}
	name := r.PathValue("name")
	tool, versions, err := h.toolVersions(r.Context(), store, acct.ID, name, n)
	if err != nil {
		api.WriteProblem(w, h.toolProblem(acct, "sandbox.tool.read", name, err))
		return
	}
	if n > 0 {
		httpkit.WriteJSON(w, http.StatusOK, toolVersionView(versions[0]))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, h.toolSpendView(r.Context(), store, tool, toolView(tool, versions)))
}

// toolVersions reads the account's tool name and its versions (one when n
// is set); ErrNotFound when either is missing.
func (h *Handler) toolVersions(ctx context.Context, store ToolStore, accountID, name string, n int) (agentstore.SandboxTool,
	[]agentstore.SandboxToolVersion, error) {
	if !api.ValidSandboxToolName(name) {
		return agentstore.SandboxTool{}, nil, agentstore.ErrNotFound
	}
	tools, err := store.SandboxTools(ctx, accountID, name)
	if err != nil {
		return agentstore.SandboxTool{}, nil, err
	}
	if len(tools) == 0 {
		return agentstore.SandboxTool{}, nil, agentstore.ErrNotFound
	}
	versions, err := store.SandboxToolVersions(ctx, tools[0].ID, n)
	if err != nil {
		return agentstore.SandboxTool{}, nil, err
	}
	if n > 0 && len(versions) == 0 {
		return agentstore.SandboxTool{}, nil, agentstore.ErrNotFound
	}
	return tools[0], versions, nil
}

// DeleteTool handles DELETE /v1/sandbox-tools/{name}: every version goes;
// the publish worker deletes their checkpoints and closes their sessions.
func (h *Handler) DeleteTool(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.tools(w, acct)
	if !ok {
		return
	}
	name := r.PathValue("name")
	err := agentstore.ErrNotFound
	if api.ValidSandboxToolName(name) {
		err = store.DeleteSandboxTool(r.Context(), acct.ID, name)
	}
	if err != nil {
		api.WriteProblem(w, h.toolProblem(acct, "sandbox.tool.delete", name, err))
		return
	}
	h.auditTool(r.Context(), "sandbox.tool.deleted", acct.ID, name, 0, "")
	w.WriteHeader(http.StatusNoContent)
}

// DeleteToolVersion handles DELETE /v1/sandbox-tools/{name}/versions/{n}:
// one version goes and frees its place under SandboxToolVersionsMax; the
// tool, its grants and its other versions stay.
func (h *Handler) DeleteToolVersion(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.tools(w, acct)
	if !ok {
		return
	}
	name := r.PathValue("name")
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 1 {
		api.WriteProblem(w, api.ErrValidation("the version must be a number from 1"))
		return
	}
	err = agentstore.ErrNotFound
	if api.ValidSandboxToolName(name) {
		err = store.DeleteSandboxToolVersion(r.Context(), acct.ID, name, n)
	}
	if err != nil {
		api.WriteProblem(w, h.toolProblem(acct, "sandbox.tool.version.delete", name, err))
		return
	}
	h.auditTool(r.Context(), "sandbox.tool.version_deleted", acct.ID, name, n, "")
	w.WriteHeader(http.StatusNoContent)
}

// toolProblem maps tool store errors; others go to checkpointProblem.
func (h *Handler) toolProblem(acct state.Account, operation, name string, err error) *api.Problem {
	switch {
	case errors.Is(err, agentstore.ErrSandboxToolPublishing):
		return api.NewProblem(http.StatusConflict, api.CodeSandboxToolPublishing, "Sandbox tool version publishing",
			fmt.Sprintf("tool %q has a version still publishing; publish the next one once it is ready or failed", name))
	case errors.Is(err, agentstore.ErrSandboxToolSpendCap):
		return h.toolSpendCapProblem(name)
	case errors.Is(err, agentstore.ErrNotFound) && operation != "sandbox.tool.publish":
		return api.NewProblem(http.StatusNotFound, api.CodeSandboxToolNotFound, "Sandbox tool not found",
			fmt.Sprintf("the account has no sandbox tool %q (or no such version of it)", name))
	}
	return h.checkpointProblem(acct, "sandbox.checkpoint.create", name, err)
}

func toolView(t agentstore.SandboxTool, versions []agentstore.SandboxToolVersion) api.SandboxTool {
	out := api.SandboxTool{ID: t.ID, Name: t.Name, LatestN: t.LatestN, CreatedAt: t.CreatedAt, SpendCapMillicents: t.SpendCapMillicents}
	for _, v := range versions {
		out.Versions = append(out.Versions, toolVersionView(v))
	}
	return out
}

func toolVersionView(v agentstore.SandboxToolVersion) api.SandboxToolVersion {
	out := api.SandboxToolVersion{N: v.N, State: v.State, Command: v.Command, Description: v.Description,
		InputSchema: v.InputSchema, OutputSchema: v.OutputSchema, Examples: v.Examples, TimeoutSec: v.TimeoutSec,
		PriceMillicents: v.PriceMillicents, SourceID: v.SourceSessionID, Results: v.Progress.Results, CreatedAt: v.CreatedAt, ReadyAt: v.ReadyAt}
	if v.State == api.SandboxToolPublishing {
		out.Step = v.Step
	}
	if v.ErrorCode != "" {
		out.Error = &api.SandboxToolError{Code: v.ErrorCode, Message: v.ErrorMessage}
	}
	return out
}

func (h *Handler) auditTool(ctx context.Context, action, accountID, name string, n int, source string) {
	if h.Audit == nil {
		return
	}
	meta := map[string]any{"tool": name}
	if n > 0 {
		meta["version"] = n
	}
	if source != "" {
		meta["source_sandbox_id"] = source
	}
	h.Audit(ctx, action, accountID, meta)
}
