package agents

// gregale_sandbox (ADR-20261207200000): a stateless agent opens a sandbox
// session and runs commands and reads, writes and lists files in it, one
// action per call; each result wakes the thread.
//
// It works as gregale_browser does: open admits a session for the thread
// with its first action, a listing of the workspace; the other actions name
// the session, which must be the thread's own and still live. Each action is
// a sandbox_actions row of an exec kind that agentd runs on the session's
// VM; apid publishes its end into the thread as the call's tool result,
// shortened to fit an inbox message, with result_url reading it whole.
// close asks the session to close and answers at once.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const toolSandbox = agenttools.NameSandbox

// ExecOpener admits a gregale_sandbox session as open asks; the sandboxes
// handler's AdmitExecSession is one.
type ExecOpener func(ctx context.Context, acct state.Account, open agentstore.ExecOpen,
	call agentstore.SandboxTaskCall) (agentstore.Sandbox, bool, *api.Problem)

var errSandboxNeedsCaller = api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "App credential required",
	"gregale_sandbox runs a sandbox session, so its invocation needs the app's gregale:agents workload token or an API key with deploy:write")

// sandboxToolKinds maps gregale_sandbox's actions to their action kinds.
var sandboxToolKinds = agenttools.SandboxActionKinds

type sandboxArguments struct {
	Action       string `json:"action"`
	SessionID    string `json:"session_id"`
	CheckpointID string `json:"checkpoint_id"`
	Before       string `json:"before"`
	// open's
	Preset    string `json:"preset"`
	Image     string `json:"image"`
	Template  string `json:"template"`
	Network   string `json:"network"`
	RAMMB     int    `json:"ram_mb"`
	LifetimeS int    `json:"lifetime_s"`
	// Credentials are secret group values the session uses without seeing
	// them (ADR-20261208174206 §8).
	Credentials []sandboxToolCredential `json:"credentials"`
	// exec's
	Argv     []string          `json:"argv"`
	Shell    string            `json:"shell"`
	Workdir  string            `json:"workdir"`
	Env      map[string]string `json:"env"`
	TimeoutS int               `json:"timeout_s"`
	// the file actions'
	Path     string `json:"path"`
	Content  string `json:"content"`
	Encoding string `json:"encoding"`
	Mode     uint32 `json:"mode"`
	Depth    int    `json:"depth"`
}

// sandboxToolCredential is one brokered secret group value open asks for.
type sandboxToolCredential struct {
	Env     string   `json:"env"`
	Hosts   []string `json:"hosts"`
	Group   string   `json:"group"`
	Key     string   `json:"key"`
	Headers []string `json:"headers"`
	Query   []string `json:"query"`
}

// apiCredentials is the create request's form of an open's credentials.
func (a sandboxArguments) apiCredentials() []api.SandboxCredential {
	var out []api.SandboxCredential
	for _, c := range a.Credentials {
		out = append(out, api.SandboxCredential{Env: c.Env, Hosts: c.Hosts, Headers: c.Headers, Query: c.Query,
			Secret: &api.SandboxCredentialSecret{Group: c.Group, Key: c.Key}})
	}
	return out
}

// sandboxArgs reads and checks a gregale_sandbox call's arguments for plan;
// a refusal is the text the agent gets back.
func sandboxArgs(plan api.Plan, raw json.RawMessage) (sandboxArguments, api.SandboxExecAction, string) {
	var args sandboxArguments
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&args) != nil {
		return args, api.SandboxExecAction{}, "arguments must be an object with an action and that action's fields"
	}
	openOnly := args.Preset != "" || args.Image != "" || args.Template != "" || args.Network != "" || args.RAMMB != 0 || args.LifetimeS != 0 ||
		len(args.Credentials) > 0
	actionFields := len(args.Argv) > 0 || args.Shell != "" || args.Workdir != "" || len(args.Env) > 0 || args.TimeoutS != 0 ||
		args.Path != "" || args.Content != "" || args.Encoding != "" || args.Mode != 0 || args.Depth != 0
	if args.Action != "list_checkpoints" && args.Before != "" {
		return args, api.SandboxExecAction{}, "before is only for list_checkpoints"
	}
	if args.Action != "restore" && args.Action != "fork" && args.CheckpointID != "" {
		return args, api.SandboxExecAction{}, "checkpoint_id is only for restore and fork"
	}
	switch args.Action {
	case "list_checkpoints":
		if args.SessionID != "" || openOnly || actionFields || (args.Before != "" && !eventUUID(args.Before)) {
			return args, api.SandboxExecAction{}, "list_checkpoints takes only an optional before cursor"
		}
		return args, api.SandboxExecAction{}, ""
	case "restore", "fork":
		if !eventUUID(args.CheckpointID) || args.SessionID != "" || actionFields || len(args.Credentials) > 0 || (args.Action == "fork" && openOnly) {
			return args, api.SandboxExecAction{}, args.Action + " needs a checkpoint_id from this thread. Only restore accepts runtime options. Credentials are for open only"
		}
		return args, api.SandboxExecAction{}, ""
	case "open":
		if args.SessionID != "" || actionFields {
			return args, api.SandboxExecAction{}, "open takes preset, image or template, and network, ram_mb, lifetime_s and credentials"
		}
		return args, api.SandboxExecAction{}, ""
	case "close":
		if args.SessionID == "" {
			return args, api.SandboxExecAction{}, "close needs the session_id open returned"
		}
		if openOnly || actionFields {
			return args, api.SandboxExecAction{}, "close takes only session_id; run any last command with exec first"
		}
		return args, api.SandboxExecAction{}, ""
	}
	kind, ok := sandboxToolKinds[args.Action]
	if !ok {
		return args, api.SandboxExecAction{}, "action must be open, exec, read_file, write_file, list_files, checkpoint, list_checkpoints, restore, fork or close"
	}
	if openOnly {
		return args, api.SandboxExecAction{}, "preset, image, template, network, ram_mb, lifetime_s and credentials are open's; a session keeps what it opened with"
	}
	if args.SessionID == "" {
		return args, api.SandboxExecAction{}, args.Action + " needs the session_id open returned"
	}
	act := api.SandboxExecAction{Argv: args.Argv, Shell: args.Shell, Workdir: args.Workdir, Env: args.Env, TimeoutS: args.TimeoutS,
		Path: args.Path, Mode: args.Mode, Depth: args.Depth}
	switch {
	case kind != api.SandboxExecActionFileWrite:
		if args.Content != "" || args.Encoding != "" {
			return args, act, "content and encoding are write_file's"
		}
	case args.Encoding == "base64":
		content, err := base64.StdEncoding.DecodeString(args.Content)
		if err != nil {
			return args, act, "content is not valid base64"
		}
		// An empty file is a write too.
		act.Content = append([]byte{}, content...)
	case args.Encoding == "" || args.Encoding == "utf8":
		act.Content = []byte(args.Content)
	default:
		return args, act, "encoding must be utf8 or base64"
	}
	if refusal := api.ValidateSandboxExecAction(plan, kind, act); refusal != "" {
		return args, act, refusal
	}
	return args, act, ""
}

// startSandbox runs one gregale_sandbox call. Refusals the agent can act on
// are its tool result; a store failure is a 5xx, which the runtime retries.
func (h *Handler) startSandbox(ctx context.Context, grant CallbackToken, inv rapInvocation, caller *CallbackCaller) *api.Problem {
	if caller == nil {
		return errSandboxNeedsCaller
	}
	if h.ExecOpen == nil || h.BrowserSessions == nil {
		return h.answerTool(ctx, grant, inv, toolSandbox+": sandbox sessions are not on for this control plane yet")
	}
	args, act, refusal := sandboxArgs(caller.Account.Plan, inv.Arguments)
	if refusal != "" {
		return h.answerTool(ctx, grant, inv, toolSandbox+": "+refusal)
	}
	call := agentstore.SandboxTaskCall{EndpointID: grant.EndpointID, ThreadID: grant.ThreadID, ToolCallID: inv.ID, IssuedAt: grant.IssuedAt}
	switch args.Action {
	case "list_checkpoints", "restore", "fork":
		return h.workspaceAction(ctx, grant, inv, caller, args, call)
	case "open":
		return h.openSandbox(ctx, grant, inv, caller, args, call)
	}
	th, refusal, problem := h.sandboxSession(ctx, grant, caller, args.SessionID)
	if problem != nil {
		return problem
	}
	if refusal != "" {
		return h.answerTool(ctx, grant, inv, toolSandbox+": "+refusal)
	}
	if args.Action == "close" {
		if _, err := h.BrowserSessions.CloseSandbox(ctx, caller.Account.ID, args.SessionID); err != nil && !errors.Is(err, agentstore.ErrNotFound) {
			return h.problem(caller.Account, "close sandbox session", err)
		}
		text, _ := json.Marshal(map[string]any{"session_id": args.SessionID, "action": "close", "closed": true})
		return h.answerTool(ctx, grant, inv, string(text))
	}
	if limit := api.SessionActionsCap(api.SandboxExecActionsMax[caller.Account.Plan.PlanIndex()], th.MaxActions); th.Actions >= limit {
		return h.answerTool(ctx, grant, inv, fmt.Sprintf("%s: the session ran its %d actions (SandboxExecActionsMax); open a new one",
			toolSandbox, limit))
	}
	row := agentstore.SandboxActionArgs{Exec: &act}
	if !sandboxArgsFit(row) {
		return h.answerTool(ctx, grant, inv, toolSandbox+": the action's fields are too large to keep; "+
			"send a shorter command, or write the file in smaller parts")
	}
	if _, _, err := h.BrowserSessions.CreateSandboxAction(ctx, caller.Account.ID, args.SessionID, sandboxToolKinds[args.Action], row, call); err != nil {
		return h.problem(caller.Account, "record sandbox action", err)
	}
	return nil
}

// openSandbox admits a session for the thread; its first action's end
// answers the call.
func (h *Handler) openSandbox(ctx context.Context, grant CallbackToken, inv rapInvocation, caller *CallbackCaller, args sandboxArguments,
	call agentstore.SandboxTaskCall) *api.Problem {
	sb, existing, problem := h.ExecOpen(ctx, caller.Account, agentstore.ExecOpen{Preset: args.Preset, Image: args.Image,
		CheckpointID: args.CheckpointID, WorkspaceFork: args.Action == "fork",
		Template: args.Template, Network: args.Network, RAMMB: args.RAMMB, LifetimeS: args.LifetimeS, Credentials: args.apiCredentials()}, call)
	if problem != nil {
		if problem.Status < http.StatusInternalServerError {
			return h.answerTool(ctx, grant, inv, fmt.Sprintf("%s: %s: %s", toolSandbox, problem.Title, problem.Detail))
		}
		return problem
	}
	noteMissionWork(ctx, sb.ID)
	if !existing && h.Audit != nil {
		h.Audit(ctx, "agent_sandbox.opened", caller.Account.ID, map[string]any{"sandbox_id": sb.ID, "tool": toolSandbox,
			"thread_id": grant.ThreadID})
	}
	return nil
}

// sandboxSession reads the session an action names and refuses one that is
// not a live gregale_sandbox session of the calling thread.
func (h *Handler) sandboxSession(ctx context.Context, grant CallbackToken, caller *CallbackCaller, id string) (agentstore.SandboxThread, string, *api.Problem) {
	th, err := h.BrowserSessions.BrowserSessionThread(ctx, caller.Account.ID, id)
	switch {
	case errors.Is(err, agentstore.ErrNotFound) || err == nil && (th.EndpointID != grant.EndpointID || th.ThreadID != grant.ThreadID):
		return th, "no sandbox session " + strconv.Quote(id) + " in this thread; open one", nil
	case err != nil:
		return th, "", h.problem(caller.Account, "sandbox session", err)
	case !th.Exec:
		return th, "session " + strconv.Quote(id) + " was opened by another tool; drive it with that tool, or open a gregale_sandbox session", nil
	case browserSessionEnded(th.State):
		return th, "the session ended; open a new one", nil
	}
	return th, "", nil
}

// sandboxArgsFit reports whether an action's fields fit the row's args
// cap as Postgres prints them: jsonb adds a space after each object colon
// and each separating comma, which jsonbSpaces counts. Encoded without HTML
// escaping, Go's JSON is otherwise as long as Postgres's.
func sandboxArgsFit(args agentstore.SandboxActionArgs) bool {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(args) != nil {
		return false
	}
	raw := bytes.TrimSpace(buf.Bytes())
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return false
	}
	return len(raw)+jsonbSpaces(v) <= api.SandboxActionArgsMaxBytes
}

// jsonbSpaces counts the spaces Postgres's jsonb output adds to v's compact
// JSON.
func jsonbSpaces(v any) int {
	n := 0
	switch t := v.(type) {
	case map[string]any:
		n += len(t) + max(len(t)-1, 0)
		for _, e := range t {
			n += jsonbSpaces(e)
		}
	case []any:
		n += max(len(t)-1, 0)
		for _, e := range t {
			n += jsonbSpaces(e)
		}
	}
	return n
}

// sandboxEndResult reads what the action left, as every door does. Here
// an answer that could not be read is still whole at result_url.
func sandboxEndResult(end agentstore.SandboxActionEnd) agenttools.SandboxResult {
	result := agenttools.SandboxEnd(agenttools.ActionEnd{SessionID: end.SessionID, Kind: end.Kind, Seq: end.Seq,
		ExitCode: end.ExitCode, Output: end.Output, OutcomeCode: end.OutcomeCode, ID: end.ID, Exec: end.Args.Exec,
		ArtifactName: end.Args.ArtifactName, ArtifactExpiresAt: end.Args.ArtifactExpiresAt, ArtifactKey: end.Args.Key,
		ArtifactAccessID: end.Args.ArtifactAccessID, CheckpointID: end.Args.CheckpointID, WorkspaceFork: end.Args.WorkspaceFork})
	if result.Error == agenttools.SandboxUnreadable {
		result.Error += "; read it at result_url"
	}
	return result
}

// sandboxEndPost is the action's end as the call's tool result, shortened
// until it fits the inbox: output keeps its end, where errors are, and a
// file its start.
func (h *Handler) sandboxEndPost(grant CallbackToken, inv rapInvocation, end agentstore.SandboxActionEnd) api.AgentCallbackPost {
	result := sandboxEndResult(end)
	result.ResultURL = h.CallbackBaseURL + "/v1/sandboxes/" + end.SessionID + "/actions/" + strconv.Itoa(end.Seq)
	for {
		post, problem := toolResultPost(grant, inv, result.JSON())
		if problem == nil {
			return post
		}
		shorter, ok := result.Shorter()
		if !ok {
			return post
		}
		result = shorter
	}
}
