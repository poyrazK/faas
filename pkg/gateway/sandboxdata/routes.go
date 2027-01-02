package sandboxdata

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
)

// execBody is POST /v1/sandboxes/{id}/exec. cmd is a shell command line or
// an argument vector.
type execBody struct {
	Cmd            json.RawMessage           `json:"cmd"`
	Workdir        string                    `json:"workdir,omitempty"`
	Env            map[string]string         `json:"env,omitempty"`
	TTY            bool                      `json:"tty,omitempty"`
	Rows           uint16                    `json:"rows,omitempty"`
	Cols           uint16                    `json:"cols,omitempty"`
	Background     bool                      `json:"background,omitempty"`
	IdempotencyKey json.RawMessage           `json:"idempotency_key,omitempty"`
	TimeoutMillis  int64                     `json:"timeout_ms,omitempty"`
	MaxOutputBytes int64                     `json:"max_output_bytes,omitempty"`
	Limits         *api.SandboxCommandLimits `json:"limits,omitempty"`
	RunAs          string                    `json:"run_as,omitempty"`
	// ReseedOnFork: the background command gets SIGUSR2 in each fork of the
	// session, to reseed its own PRNG state (ADR-20261122132055 §3).
	ReseedOnFork bool `json:"reseed_on_fork,omitempty"`
	// KeepAwake keeps the session running for a background command while
	// nobody is connected (ADR-20261227143703 amendment 1).
	KeepAwake *api.SandboxKeepAwake `json:"keep_awake,omitempty"`
}

// ExecResponse is the JSON result of a foreground sandbox command.
type ExecResponse = api.SandboxForegroundExecResult

func (h *Handler) exec(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	var body execBody
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	req, prob := execRequest(c, body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if req.Background {
		raw, prob := h.call(r.Context(), c, req, nil, nil)
		if req.KeepAwake && unsupportedGuestOperation(prob) {
			prob = api.ErrSandboxUnsupported("keep_awake", "this session was started before keep_awake existed. Start a new session")
		}
		if req.CommandKey != "" {
			w.Header().Set("Cache-Control", "no-store")
			if unsupportedGuestOperation(prob) {
				// Never downgrade a keyed start to a non-idempotent exec.
				prob = api.ErrSandboxUnsupported("idempotent background exec", "this session does not support keyed commands. Start a session with an updated image")
			}
			if prob == nil {
				started, err := api.DecodeSandboxCommandStart(raw, true)
				if err != nil {
					h.unreadable(w, r, err)
					return
				}
				httpkit.WriteJSON(w, http.StatusAccepted, started)
				return
			}
		}
		writeResult(w, http.StatusAccepted, raw, prob)
		return
	}
	if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		h.execStream(w, r, c, req)
		return
	}
	stdout, stderr := newCappedOutput(req.MaxOutputBytes), newCappedOutput(req.MaxOutputBytes)
	raw, prob := h.call(r.Context(), c, req, nil, func(frameType uint32, chunk []byte) error {
		if frameType == sandboxproto.FrameStderr {
			stderr.write(chunk)
		} else {
			stdout.write(chunk)
		}
		return nil
	})
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	res := execResponse(raw, stdout.buf.Bytes(), stderr.buf.Bytes())
	res.OutputTruncated = res.OutputTruncated || stdout.truncated || stderr.truncated
	httpkit.WriteJSON(w, http.StatusOK, res)
}

// cappedOutput keeps a command's output for a buffered answer, up to the
// command's output cap per stream. The guest applies the cap too, but the
// guest runs the customer's code as root: this process routes every app on
// the node, and must not hold whatever a guest chooses to send.
type cappedOutput struct {
	buf       bytes.Buffer
	max, kept int64
	truncated bool
}

func newCappedOutput(max int64) *cappedOutput {
	if largest := int64(api.SandboxExecOutputMaxBytes[len(api.SandboxExecOutputMaxBytes)-1]); max <= 0 || max > largest {
		max = largest
	}
	return &cappedOutput{max: max}
}

// count takes n more bytes against the cap and reports how many fit.
func (o *cappedOutput) count(n int) int {
	if room := o.max - o.kept; int64(n) > room {
		o.truncated = true
		n = int(room)
	}
	o.kept += int64(n)
	return n
}

// write keeps what of chunk still fits.
func (o *cappedOutput) write(chunk []byte) { o.buf.Write(chunk[:o.count(len(chunk))]) }

// execStream answers a foreground command as server-sent events: stdout and
// stderr as they arrive, then one result event.
func (h *Handler) execStream(w http.ResponseWriter, r *http.Request, c sandboxtoken.Claims, req sandboxproto.Request) {
	h.streamCall(w, r, c, req, func(raw json.RawMessage) any { return execResponse(raw, nil, nil) })
}

// streamCall answers a call as server-sent events: stdout and stderr as
// they come, then result (final's view of the guest's result) or error.
func (h *Handler) streamCall(w http.ResponseWriter, r *http.Request, c sandboxtoken.Claims, req sandboxproto.Request,
	final func(json.RawMessage) any) {
	h.streamCallWith(w, r, c, req, final, streamOpts{})
}

// streamOpts extend streamCall for calls whose guest also sends event frames.
type streamOpts struct {
	// events names an event frame's SSE event and its data; nil drops event
	// frames.
	events func(body []byte) (name string, v any, err error)
	// fallback is a request to make instead when the first one fails before
	// any output, such as an op an older guest does not know; false keeps
	// the failure.
	fallback func(*api.Problem) (sandboxproto.Request, bool)
	// explain, when set, rewords a failure before it is answered.
	explain func(*api.Problem) *api.Problem
}

func (h *Handler) streamCallWith(w http.ResponseWriter, r *http.Request, c sandboxtoken.Claims, req sandboxproto.Request,
	final func(json.RawMessage) any, opts streamOpts) {
	flusher, _ := w.(http.Flusher)
	started := false
	event := func(name string, v any) error {
		if !started {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			started = true
		}
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data); err != nil {
			return err
		}
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	}
	onFrame := func(frameType uint32, chunk []byte) error {
		switch frameType {
		case sandboxproto.FrameEvent:
			if opts.events == nil {
				return nil
			}
			name, v, err := opts.events(chunk)
			if err != nil {
				return err
			}
			return event(name, v)
		case sandboxproto.FrameStderr:
			return event("stderr", text(chunk))
		default:
			return event("stdout", text(chunk))
		}
	}
	raw, prob := h.call(r.Context(), c, req, nil, onFrame)
	if prob != nil && !started && opts.fallback != nil {
		if again, ok := opts.fallback(prob); ok {
			raw, prob = h.call(r.Context(), c, again, nil, onFrame)
		}
	}
	if opts.explain != nil {
		prob = opts.explain(prob)
	}
	switch {
	case prob != nil && !started:
		api.WriteProblem(w, prob)
	case prob != nil:
		_ = event("error", prob)
	default:
		_ = event("result", final(raw))
	}
}

// execRequest is the guest request for a call, within the token's caps.
func execRequest(c sandboxtoken.Claims, body execBody) (sandboxproto.Request, *api.Problem) {
	req := sandboxproto.Request{Op: sandboxproto.OpExec, Workdir: body.Workdir, Env: body.Env, Background: body.Background, RunAs: body.RunAs}
	req.Limits = body.Limits
	if body.IdempotencyKey != nil {
		var key string
		if !body.Background {
			return req, api.ErrValidation("idempotency_key requires background: true")
		}
		if json.Unmarshal(body.IdempotencyKey, &key) != nil || !api.ValidSandboxCommandKey(key) {
			return req, api.ErrValidation("idempotency_key must contain 1 to 128 visible ASCII characters")
		}
		// A fork or a checkpoint restore can inherit the command table.
		// Scope the digest to the authenticated session, never to its token.
		req.CommandKey = fmt.Sprintf("%x", sha256.Sum256([]byte(c.SandboxID+"\x00"+key)))
	}
	var line string
	if err := json.Unmarshal(body.Cmd, &line); err == nil {
		req.Argv = []string{"/bin/sh", "-c", line}
	} else if err := json.Unmarshal(body.Cmd, &req.Argv); err != nil || len(req.Argv) == 0 {
		return req, api.ErrValidation("cmd must be a command line or a non-empty array of arguments")
	}
	// A terminal command runs in the background: its input goes to
	// POST …/exec/{handle}/input between output polls, since one HTTP call
	// cannot carry both ways of a foreground terminal.
	if body.TTY && !body.Background {
		return req, api.ErrSandboxUnsupported("tty", "a terminal command must run with background: true; send its input to /exec/{handle}/input")
	}
	// rows and cols without tty reach the guest, which refuses them.
	req.TTY, req.Rows, req.Cols = body.TTY, body.Rows, body.Cols
	// Only a background command runs on in a fork: a foreground one ends
	// with its call (ADR-20261122132055 §3).
	if body.ReseedOnFork && !body.Background {
		return req, api.ErrValidation("reseed_on_fork needs background: true; a foreground command does not run on in a fork")
	}
	req.ReseedOnFork = body.ReseedOnFork
	req.TimeoutMillis, req.MaxOutputBytes = min(defaultExecTimeoutMillis, c.ExecTimeoutMaxMillis), c.ExecOutputMaxBytes
	if body.TimeoutMillis > 0 {
		req.TimeoutMillis = body.TimeoutMillis
	}
	if body.MaxOutputBytes > 0 {
		req.MaxOutputBytes = body.MaxOutputBytes
	}
	if body.KeepAwake != nil {
		if prob := keepAwake(c, body, &req); prob != nil {
			return req, prob
		}
	}
	switch {
	case !req.KeepAwake && req.TimeoutMillis > c.ExecTimeoutMaxMillis:
		return req, limitProblem("timeout_ms", c.ExecTimeoutMaxMillis, req.TimeoutMillis)
	case req.MaxOutputBytes > c.ExecOutputMaxBytes:
		return req, limitProblem("max_output_bytes", c.ExecOutputMaxBytes, req.MaxOutputBytes)
	}
	return req, nil
}

// keepAwake gives a background command its keep_awake limits: the session's
// run limit on the plan, and the time its spend limit pays for.
func keepAwake(c sandboxtoken.Claims, body execBody, req *sandboxproto.Request) *api.Problem {
	if c.KeepAwakeMaxMillis <= 0 || c.HourMillicentsMax <= 0 {
		return api.ErrSandboxUnsupported("keep_awake", "sandboxes cannot run commands with nobody connected yet")
	}
	if !body.Background {
		return api.ErrValidation("keep_awake needs background: true")
	}
	if prob := body.KeepAwake.Validate(); prob != nil {
		return prob
	}
	if body.TimeoutMillis > c.KeepAwakeMaxMillis {
		return limitProblem("timeout_ms", c.KeepAwakeMaxMillis, body.TimeoutMillis)
	}
	limit := min(c.KeepAwakeMaxMillis, api.SandboxSpendMillis(body.KeepAwake.SpendLimitCents, c.HourMillicentsMax))
	if body.TimeoutMillis > 0 {
		limit = min(limit, body.TimeoutMillis)
	}
	req.KeepAwake, req.KeepAwakeQuietMillis, req.TimeoutMillis = true, body.KeepAwake.QuietMillis, limit
	return nil
}

func execResponse(raw json.RawMessage, stdout, stderr []byte) ExecResponse {
	var res sandboxproto.ExecResult
	_ = json.Unmarshal(raw, &res)
	return ExecResponse{Stdout: text(stdout), Stderr: text(stderr), ExitCode: res.ExitCode, Signal: res.Signal, TimedOut: res.TimedOut,
		SandboxCommandTermination: res.SandboxCommandTermination,
		Killed:                    res.Killed, OutputTruncated: res.OutputTruncated, WallTimeSeconds: float64(res.WallTimeMillis) / 1000, Usage: res.Usage}
}

// text is output as JSON text; bytes that are not UTF-8 become U+FFFD.
func text(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	return strings.ToValidUTF8(string(b), "\uFFFD")
}

func (h *Handler) execList(w http.ResponseWriter, r *http.Request) {
	if c, ok := h.claims(w, r); ok {
		h.run(w, r, c, sandboxproto.Request{Op: sandboxproto.OpExecList})
	}
}

// execOutput answers a background command's output since the query's
// stdout_offset and stderr_offset. Reads are immediate unless both wait
// parameters are present.
func (h *Handler) execOutput(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid command output query"))
		return
	}
	req := sandboxproto.Request{Op: sandboxproto.OpExecOutput, Handle: r.PathValue("handle")}
	if q.Has("wait_for") || q.Has("wait_ms") {
		if len(q["wait_for"]) != 1 || len(q["wait_ms"]) != 1 || q.Get("wait_for") == "" {
			api.WriteProblem(w, api.ErrValidation("provide wait_for and wait_ms together, once each"))
			return
		}
		req.WaitFor = q.Get("wait_for")
		req.WaitMillis, err = strconv.ParseInt(q.Get("wait_ms"), 10, 64)
		if err != nil {
			api.WriteProblem(w, api.ErrValidation("wait_ms must be an integer"))
			return
		}
	}
	for _, f := range []struct {
		name string
		dst  *int64
	}{{"stdout_offset", &req.StdoutOffset}, {"stderr_offset", &req.StderrOffset}, {"max_bytes", &req.MaxBytes}} {
		if raw := q.Get(f.name); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				api.WriteProblem(w, api.ErrValidation(f.name+" must be a number"))
				return
			}
			*f.dst = n
		}
	}
	raw, prob := h.call(r.Context(), c, req, nil, nil)
	if req.WaitFor != "" && unsupportedGuestOperation(prob) {
		// Old vmmd/guest decoders reject the new fields. A cursor read is
		// safe to repeat and the missing waited_for signals legacy polling.
		req.WaitFor, req.WaitMillis = "", 0
		raw, prob = h.call(r.Context(), c, req, nil, nil)
	}
	writeResult(w, http.StatusOK, raw, prob)
}

// execStats never downloads output, even if the guest predates accounting.
func (h *Handler) execStats(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	q, err := url.ParseQuery(r.URL.RawQuery)
	live := q.Get("live")
	validLive := len(q) == 1 && len(q["live"]) == 1 && (live == "true" || live == "false")
	if err != nil || len(q) > 0 && !validLive {
		api.WriteProblem(w, api.ErrValidation("command stats accept only live=true or live=false, once"))
		return
	}
	opts := api.SandboxCommandStatsOptions{Live: live == "true"}
	handle := r.PathValue("handle")
	raw, prob := h.call(r.Context(), c, sandboxproto.Request{Op: sandboxproto.OpExecStats, Handle: handle, Live: opts.Live}, nil, nil)
	if unsupportedGuestOperation(prob) {
		feature := "command statistics"
		if opts.Live {
			feature = "live command statistics"
		}
		prob = api.ErrSandboxUnsupported(feature, "this session does not support "+feature+". Start a session with an updated image")
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	stats, err := opts.Decode(raw, handle)
	if err != nil {
		h.unreadable(w, r, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, stats)
}

// execReady bounds the wait by the session's command budget. The command
// itself retains the deadline set when it started.
func (h *Handler) execReady(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" {
		api.WriteProblem(w, api.ErrValidation("provide readiness parameters in the JSON body"))
		return
	}
	var body json.RawMessage
	if !httpkit.DecodeJSONLimit(w, r, &body, 8<<10) {
		return
	}
	var check api.SandboxCommandReadyRequest
	if !utf8.Valid(body) || sandboxproto.DecodeStrict(body, &check) != nil {
		api.WriteProblem(w, api.ErrValidation("invalid service readiness request"))
		return
	}
	handle := r.PathValue("handle")
	if prob := check.Validate(handle); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if check.TimeoutMillis == 0 && c.ExecTimeoutMaxMillis > 0 {
		check.TimeoutMillis = min(api.SandboxReadyDefaultTimeoutMillis, c.ExecTimeoutMaxMillis)
	}
	check = check.WithDefaults()
	if check.TimeoutMillis > c.ExecTimeoutMaxMillis {
		api.WriteProblem(w, limitProblem("timeout_ms", c.ExecTimeoutMaxMillis, check.TimeoutMillis))
		return
	}
	raw, prob := h.call(r.Context(), c, sandboxproto.Request{Op: sandboxproto.OpExecReady, Handle: handle, Ready: &check}, nil, nil)
	if unsupportedGuestOperation(prob) {
		prob = api.ErrSandboxUnsupported("service readiness", "this session does not support service readiness. Start a session with an updated image")
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	out, err := api.DecodeSandboxCommandReady(raw, handle, check)
	if err != nil {
		h.unreadable(w, r, err)
		return
	}
	// Only relay the typed diagnostics, even if the guest sent extra fields.
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// inputBody is POST /v1/sandboxes/{id}/exec/{handle}/input. data is
// base64; rows and cols resize the command's terminal before data is
// written, and eof ends its input after.
type inputBody struct {
	Data []byte `json:"data,omitempty"`
	EOF  bool   `json:"eof,omitempty"`
	Rows uint16 `json:"rows,omitempty"`
	Cols uint16 `json:"cols,omitempty"`
}

// execInput writes to a background command's stdin, resizes its terminal
// or ends its input, and answers the command.
func (h *Handler) execInput(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	var body inputBody
	if !httpkit.DecodeJSONLimit(w, r, &body, inputRequestMaxBytes) {
		return
	}
	h.run(w, r, c, sandboxproto.Request{Op: sandboxproto.OpExecInput, Handle: r.PathValue("handle"), Input: body.Data,
		CloseInput: body.EOF, Rows: body.Rows, Cols: body.Cols})
}

// sessionEnvBody is PUT /v1/sandboxes/{id}/env.
type sessionEnvBody struct {
	Env map[string]string `json:"env"`
}

// sessionEnv replaces the session's environment, which every later command
// gets under its own env (ADR-20261027090013 step 13). The guest keeps it in
// memory only; the answer names the variables and never echoes values.
func (h *Handler) sessionEnv(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	var body sessionEnvBody
	if !httpkit.DecodeJSONLimit(w, r, &body, envRequestMaxBytes) {
		return
	}
	h.run(w, r, c, sandboxproto.Request{Op: sandboxproto.OpSessionEnv, Env: body.Env})
}

func (h *Handler) execKill(w http.ResponseWriter, r *http.Request) {
	if c, ok := h.claims(w, r); ok {
		h.run(w, r, c, sandboxproto.Request{Op: sandboxproto.OpExecKill, Handle: r.PathValue("handle"), Signal: r.URL.Query().Get("signal")})
	}
}

// fileEdit forwards one conditional operation. A separate read and write
// would leave a race between checking the old text and replacing it.
func (h *Handler) fileEdit(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" {
		api.WriteProblem(w, api.ErrValidation("provide file edit parameters in the JSON body"))
		return
	}
	// Allow both text fields to be fully JSON escaped. Reject invalid UTF-8
	// before decoding can silently replace bytes in the path or edit.
	var body json.RawMessage
	if !httpkit.DecodeJSONLimit(w, r, &body, 2*requestMaxBytes) {
		return
	}
	var edit api.SandboxFileEditRequest
	if !utf8.Valid(body) || sandboxproto.DecodeStrict(body, &edit) != nil {
		api.WriteProblem(w, api.ErrValidation("invalid file edit request"))
		return
	}
	raw, prob := h.call(r.Context(), c, sandboxproto.Request{Op: sandboxproto.OpFileEdit, Edit: &edit}, nil, nil)
	if unsupportedGuestOperation(prob) {
		prob = api.ErrSandboxUnsupported("file editing", "this session does not support atomic file edits. Start a session with an updated image")
	}
	writeResult(w, http.StatusOK, raw, prob)
}

// workspaceTracking binds guest baselines and retry receipts to the verified
// session. The caller supplies only the workspace operation parameters.
func (h *Handler) workspaceTracking(op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, ok := h.claims(w, r)
		if !ok {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.RawQuery != "" {
			api.WriteProblem(w, api.ErrValidation("provide workspace tracking parameters in the JSON body"))
			return
		}
		var body json.RawMessage
		if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
			return
		}
		req := sandboxproto.Request{Op: op, WorkspaceSession: c.SandboxID}
		var dst any
		switch op {
		case sandboxproto.OpWorkspaceBaseline:
			dst = &req.Baseline
		case sandboxproto.OpWorkspaceDiff:
			dst = &req.Diff
		case sandboxproto.OpWorkspaceRestore:
			dst = &req.Restore
		case sandboxproto.OpWorkspaceApply:
			dst = &req.Apply
		case sandboxproto.OpWorkspacePlan:
			dst = &req.Plan
		case sandboxproto.OpWorkspaceUndo:
			dst = &req.Undo
		}
		if !utf8.Valid(body) || sandboxproto.DecodeStrict(body, dst) != nil {
			api.WriteProblem(w, api.ErrValidation("invalid workspace tracking request"))
			return
		}
		raw, prob := h.call(r.Context(), c, req, nil, nil)
		if unsupportedGuestOperation(prob) {
			prob = api.ErrSandboxUnsupported("workspace tracking", "this session does not support the requested workspace operation. Start a session with an updated image")
		} else if len(raw) > api.SandboxWorkspaceMaxResponseBytes {
			prob = api.NewProblem(http.StatusBadGateway, api.CodeInternal, "Sandbox failed", "the workspace tracking response exceeded its size limit")
		}
		if prob == nil && (op == sandboxproto.OpWorkspaceApply || op == sandboxproto.OpWorkspaceUndo || op == sandboxproto.OpWorkspacePlan) {
			var out any
			var err error
			switch op {
			case sandboxproto.OpWorkspacePlan:
				out, err = api.DecodeSandboxWorkspacePlan(raw, c.SandboxID, *req.Plan)
			case sandboxproto.OpWorkspaceUndo:
				out, err = api.DecodeSandboxWorkspaceUndo(raw, *req.Undo)
			case sandboxproto.OpWorkspaceApply:
				out, err = api.DecodeSandboxWorkspaceApply(raw, *req.Apply)
			}
			if err != nil {
				h.unreadable(w, r, err)
				return
			}
			httpkit.WriteJSON(w, http.StatusOK, out)
			return
		}
		writeResult(w, http.StatusOK, raw, prob)
	}
}

// fileSearch keeps the search text out of URLs. Like other file operations
// it validates the request before attempting to resume a session.
func (h *Handler) fileSearch(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	if r.URL.RawQuery != "" {
		api.WriteProblem(w, api.ErrValidation("provide file search parameters in the JSON body"))
		return
	}
	var search api.SandboxFileSearchRequest
	if !httpkit.DecodeJSONLimit(w, r, &search, requestMaxBytes) {
		return
	}
	raw, prob := h.call(r.Context(), c, sandboxproto.Request{Op: sandboxproto.OpFileSearch, Search: &search}, nil, nil)
	if unsupportedGuestOperation(prob) {
		prob = api.ErrSandboxUnsupported("file search", "this session does not support file search. Start a session with an updated image")
	} else if len(raw) > api.SandboxFileSearchMaxResponseBytes {
		prob = api.NewProblem(http.StatusBadGateway, api.CodeInternal, "Sandbox failed", "the file search response exceeded its size limit")
	}
	w.Header().Set("Cache-Control", "no-store")
	writeResult(w, http.StatusOK, raw, prob)
}

// fileRead streams a file's contents. A failure after the first byte aborts
// the response, so a partial body is never taken for the file.
func (h *Handler) fileRead(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	h.streamFile(w, r, c, anywhereInGuest(sandboxproto.Request{Op: sandboxproto.OpFileRead, Path: q.Get("path"), RunAs: q.Get("run_as")}), "")
}

// anywhereInGuest lets a files request whose path is absolute and outside the
// workspace name any file in the guest (ADR-20270101094500), as the session's
// user or, with run_as, as root: what the same caller's commands can reach.
// A rename with one end outside names both absolutely. run_as is dropped
// inside the workspace, whose files always belong to the session's user.
func anywhereInGuest(req sandboxproto.Request) sandboxproto.Request {
	outside := func(p string) bool {
		_, inside := sandboxproto.WorkspacePath(sandboxWorkspace, p)
		return !inside && path.IsAbs(p)
	}
	rename := req.Op == sandboxproto.OpFileRename
	if !outside(req.Path) && (!rename || !outside(req.To)) {
		req.RunAs = ""
		return req
	}
	req.Filesystem = true
	if rename {
		req.Path, req.To = inWorkspace(req.Path), inWorkspace(req.To)
	}
	return req
}

// inWorkspace is a path as the guest's root sees it: a relative one is the
// workspace's.
func inWorkspace(p string) string {
	if p == "" || path.IsAbs(p) {
		return p
	}
	return path.Join(sandboxWorkspace, p)
}

// streamFile streams one file's contents; disposition, when set, is the
// answer's Content-Disposition.
func (h *Handler) streamFile(w http.ResponseWriter, r *http.Request, c sandboxtoken.Claims, req sandboxproto.Request, disposition string) {
	started := false
	_, prob := h.call(r.Context(), c, req, nil, func(_ uint32, chunk []byte) error {
		if !started {
			w.Header().Set("Content-Type", "application/octet-stream")
			if disposition != "" {
				w.Header().Set("Content-Disposition", disposition)
			}
			w.WriteHeader(http.StatusOK)
			started = true
		}
		_, err := w.Write(chunk)
		return err
	})
	switch {
	case prob != nil && !started:
		api.WriteProblem(w, prob)
	case prob != nil:
		panic(http.ErrAbortHandler)
	case !started:
		w.Header().Set("Content-Type", "application/octet-stream")
		if disposition != "" {
			w.Header().Set("Content-Disposition", disposition)
		}
		w.WriteHeader(http.StatusOK)
	}
}

// fileWrite replaces a file with the request body.
func (h *Handler) fileWrite(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	req := sandboxproto.Request{Op: sandboxproto.OpFileWrite, Path: q.Get("path"), Parents: q.Get("parents") == "true", RunAs: q.Get("run_as")}
	if raw := q.Get("mode"); raw != "" {
		mode, err := strconv.ParseUint(raw, 8, 32)
		if err != nil {
			api.WriteProblem(w, api.ErrValidation("mode must be octal permission bits"))
			return
		}
		req.Mode = uint32(mode)
	}
	body := http.MaxBytesReader(w, r.Body, sandboxproto.MaxWriteBytes)
	raw, prob := h.call(r.Context(), c, anywhereInGuest(req), body, nil)
	writeResult(w, http.StatusOK, raw, prob)
}

func (h *Handler) fileList(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	req := sandboxproto.Request{Op: sandboxproto.OpFileList, Path: q.Get("path"), RunAs: q.Get("run_as")}
	if raw := q.Get("depth"); raw != "" {
		depth, err := strconv.Atoi(raw)
		if err != nil {
			api.WriteProblem(w, api.ErrValidation("depth must be a number"))
			return
		}
		req.Depth = depth
	}
	h.run(w, r, c, anywhereInGuest(req))
}

func (h *Handler) fileStat(w http.ResponseWriter, r *http.Request) {
	if c, ok := h.claims(w, r); ok {
		q := r.URL.Query()
		h.run(w, r, c, anywhereInGuest(sandboxproto.Request{Op: sandboxproto.OpFileStat, Path: q.Get("path"), RunAs: q.Get("run_as")}))
	}
}

// changeBody is files:remove, files:mkdir and files:rename.
type changeBody struct {
	Path      string `json:"path"`
	From      string `json:"from,omitempty"`
	To        string `json:"to,omitempty"`
	Recursive bool   `json:"recursive,omitempty"`
	Parents   bool   `json:"parents,omitempty"`
	Mode      uint32 `json:"mode,omitempty"`
	// RunAs is the user whose permissions apply outside the workspace.
	RunAs string `json:"run_as,omitempty"`
}

func (h *Handler) fileChange(op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, ok := h.claims(w, r)
		if !ok {
			return
		}
		var body changeBody
		if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
			return
		}
		req := sandboxproto.Request{Op: op, Path: body.Path, Recursive: body.Recursive, Parents: body.Parents, Mode: body.Mode, RunAs: body.RunAs}
		if op == sandboxproto.OpFileRename {
			req.Path, req.To = body.From, body.To
		}
		h.run(w, r, c, anywhereInGuest(req))
	}
}

// run runs an operation whose answer is its result.
func (h *Handler) run(w http.ResponseWriter, r *http.Request, c sandboxtoken.Claims, req sandboxproto.Request) {
	raw, prob := h.call(r.Context(), c, req, nil, nil)
	writeResult(w, http.StatusOK, raw, prob)
}

func writeResult(w http.ResponseWriter, code int, raw json.RawMessage, prob *api.Problem) {
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write(raw)
}
