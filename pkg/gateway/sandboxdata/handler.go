// Package sandboxdata is the data plane of sandbox sessions
// (ADR-20261027090013 §3, §4): commands, background commands and files of a
// session's VM, served by gatewayd-internal and run by the session node's
// vmmd over SandboxCall.
//
// The session token is the only credential. It is verified here with apid's
// Ed25519 public key, which the gateway fetches from apid and which mints
// nothing (ADR-20261102191500), and a placed session's token
// names the node and instance it runs on, so no call reads the control
// plane's database. A call with a token that is missing, forged, expired or
// for another session answers like an absent route; a closed session's VM is
// gone, which its node reports as not found.
package sandboxdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
)

// Nodes leases a node's vmmd client; gateway.NodeClientCache implements it.
type Nodes interface {
	ClientFor(ctx context.Context, nodeID string) (vmmdpb.VmmdClient, io.Closer, bool)
}

// TokenVerifier checks session tokens; *sandboxtoken.Verifier implements it.
type TokenVerifier interface {
	Verify(token string, now time.Time) (sandboxtoken.Claims, error)
	VerifyFile(token string, now time.Time) (sandboxtoken.FileClaims, error)
}

// Handler serves the data-plane routes. Now is time.Now unless set.
// Resumer, when set, resumes a paused or moved session for a call whose
// token no longer reaches its VM (ADR-20261122132055 §1); nil keeps such a
// call's 404 or 409.
//
// Admit, when set, enrolls a verified call under its account's traffic
// security scope and stamps the snapshot on the response (ADR-570): the
// public hop refuses a successful compute-owned answer without one, so a
// production gateway must set it. It returns the context the call runs on,
// which ends when the account is revoked, and the release to run once the
// response is complete, or ok=false after writing the refusal.
type Handler struct {
	Tokens  TokenVerifier
	Nodes   Nodes
	Resumer Resumer
	Admit   func(ctx context.Context, w http.ResponseWriter, r *http.Request, accountID string) (context.Context, func(), bool)
	Log     *slog.Logger
	Now     func() time.Time
	// Sync counts workspace sync calls; nil counts nothing.
	Sync *SyncMetrics

	tcp       tcpConns
	tcpTiming tcpTiming
	resumes   resumeAsks
	// routes is the mux of Routes, which a transfer calls.
	routes    http.Handler
	transfers transferSlots
}

const (
	// nodeDialTimeout bounds leasing the node's vmmd connection.
	nodeDialTimeout = 5 * time.Second
	// defaultExecTimeoutMillis is a command's timeout when the call names
	// none, within the plan's cap.
	defaultExecTimeoutMillis = 60_000
	// requestMaxBytes bounds a JSON request body.
	requestMaxBytes = 512 << 10
	// inputRequestMaxBytes holds sandboxproto.MaxInputBytes in base64.
	inputRequestMaxBytes = sandboxproto.MaxInputBytes*4/3 + 4<<10
	// envRequestMaxBytes holds an env of sandboxproto.MaxEnvBytes even when
	// every byte is escaped in JSON (\u00XX), so the guest's validation,
	// not the body cap, refuses one too large.
	envRequestMaxBytes = sandboxproto.MaxEnvBytes*6 + 64<<10
)

// Routes registers the data-plane routes.
func (h *Handler) Routes(mux *http.ServeMux) {
	h.routes = mux
	mux.HandleFunc("POST /v1/sandboxes/{id}/exec", withCallState(h.exec))
	mux.HandleFunc("GET /v1/sandboxes/{id}/exec", withCallState(h.execList))
	mux.HandleFunc("GET /v1/sandboxes/{id}/events", withCallState(h.events))
	mux.HandleFunc("PUT /v1/sandboxes/{id}/stack", withCallState(h.stack(sandboxproto.OpStackUp)))
	mux.HandleFunc("GET /v1/sandboxes/{id}/stack", withCallState(h.stack(sandboxproto.OpStackStatus)))
	mux.HandleFunc("GET /v1/sandboxes/{id}/stack/wait", withCallState(h.stack(sandboxproto.OpStackWait)))
	mux.HandleFunc("POST /v1/sandboxes/{id}/stack/retry", withCallState(h.stack(sandboxproto.OpStackRetry)))
	mux.HandleFunc("DELETE /v1/sandboxes/{id}/stack", withCallState(h.stack(sandboxproto.OpStackDown)))
	mux.HandleFunc("GET /v1/sandboxes/{id}/exec/{handle}", withCallState(h.execOutput))
	mux.HandleFunc("GET /v1/sandboxes/{id}/exec/{handle}/stats", withCallState(h.execStats))
	mux.HandleFunc("DELETE /v1/sandboxes/{id}/exec/{handle}", withCallState(h.execKill))
	mux.HandleFunc("POST /v1/sandboxes/{id}/exec/{handle}/input", withCallState(h.execInput))
	mux.HandleFunc("POST /v1/sandboxes/{id}/exec/{handle}/ready", withCallState(h.execReady))
	mux.HandleFunc("PUT /v1/sandboxes/{id}/services/{name}", withCallState(h.service(sandboxproto.OpServiceStart)))
	mux.HandleFunc("GET /v1/sandboxes/{id}/services", withCallState(h.service(sandboxproto.OpServiceList)))
	mux.HandleFunc("GET /v1/sandboxes/{id}/services/{name}", withCallState(h.service(sandboxproto.OpServiceGet)))
	mux.HandleFunc("POST /v1/sandboxes/{id}/services/{name}/stop", withCallState(h.service(sandboxproto.OpServiceStop)))
	mux.HandleFunc("POST /v1/sandboxes/{id}/services/{name}/restart", withCallState(h.service(sandboxproto.OpServiceRestart)))
	mux.HandleFunc("DELETE /v1/sandboxes/{id}/services/{name}", withCallState(h.service(sandboxproto.OpServiceDelete)))
	mux.HandleFunc("PUT /v1/sandboxes/{id}/env", withCallState(h.sessionEnv))
	mux.HandleFunc("POST /v1/sandboxes/{id}/code", withCallState(h.codeRun))
	mux.HandleFunc("POST /v1/sandboxes/{id}/code/contexts", withCallState(h.codeContextCreate))
	mux.HandleFunc("GET /v1/sandboxes/{id}/code/contexts", withCallState(h.codeContextList))
	mux.HandleFunc("POST /v1/sandboxes/{id}/code/contexts/{context}/restart", withCallState(h.codeContextAction(sandboxproto.CodeActionRestart)))
	mux.HandleFunc("DELETE /v1/sandboxes/{id}/code/contexts/{context}", withCallState(h.codeContextAction(sandboxproto.CodeActionRemove)))
	mux.HandleFunc("GET /v1/sandboxes/{id}/files", withCallState(h.fileRead))
	mux.HandleFunc("GET /v1/sandboxes/{id}/files:range", withCallState(h.fileRange))
	mux.HandleFunc("POST /v1/sandboxes/{id}/files:search", withCallState(h.fileSearch))
	mux.HandleFunc("POST /v1/sandboxes/{id}/files:edit", withCallState(h.fileEdit))
	mux.HandleFunc("PUT /v1/sandboxes/{id}/files", withCallState(h.fileWrite))
	mux.HandleFunc("GET /v1/sandboxes/{id}/files:download", withCallState(h.linkDownload))
	mux.HandleFunc("PUT /v1/sandboxes/{id}/files:upload", withCallState(h.linkUpload))
	mux.HandleFunc("POST /v1/sandboxes/{id}/files:upload", withCallState(h.linkUpload))
	mux.HandleFunc("GET /v1/sandboxes/{id}/files:list", withCallState(h.fileList))
	mux.HandleFunc("GET /v1/sandboxes/{id}/files:stat", withCallState(h.fileStat))
	mux.HandleFunc("POST /v1/sandboxes/{id}/files:remove", withCallState(h.fileChange(sandboxproto.OpFileRemove)))
	mux.HandleFunc("POST /v1/sandboxes/{id}/files:mkdir", withCallState(h.fileChange(sandboxproto.OpFileMkdir)))
	mux.HandleFunc("POST /v1/sandboxes/{id}/files:rename", withCallState(h.fileChange(sandboxproto.OpFileRename)))
	mux.HandleFunc("GET /v1/sandboxes/{id}/files:watch", withCallState(h.fileWatch))
	mux.HandleFunc("POST /v1/sandboxes/{id}/files:manifest", h.Sync.observe(syncOpManifest, withCallState(h.fileManifest)))
	mux.HandleFunc("POST /v1/sandboxes/{id}/files:sync", h.Sync.observe(syncOpPush, withCallState(h.fileSync)))
	mux.HandleFunc("POST /v1/sandboxes/{id}/files:fetch", h.Sync.observe(syncOpFetch, withCallState(h.fileFetch)))
	mux.HandleFunc("POST /v1/sandboxes/{id}/files:chunks-missing", h.Sync.observe(syncOpChunksMissing, withCallState(h.chunksMissing)))
	mux.HandleFunc("POST /v1/sandboxes/{id}/files:chunks-put", h.Sync.observe(syncOpChunksPut, withCallState(h.chunksPut)))
	mux.HandleFunc("POST /v1/sandboxes/{id}/files:chunks-get", h.Sync.observe(syncOpChunksGet, withCallState(h.chunksGet)))
	mux.HandleFunc("POST /v1/sandboxes/{id}/files:transfer", h.Sync.observe(syncOpTransfer, withCallState(h.fileTransfer)))
	// ADR-20261214155209 §2: admitted like any call, but a stats read
	// never resumes a paused session.
	mux.HandleFunc("GET /v1/sandboxes/{id}/stats", withAdmittedCallState(h.stats))
	mux.HandleFunc("POST /v1/sandboxes/{id}/workspace:hydrate", withCallState(h.workspaceHydrate))
	mux.HandleFunc("POST /v1/sandboxes/{id}/workspace:baseline", withCallState(h.workspaceTracking(sandboxproto.OpWorkspaceBaseline)))
	mux.HandleFunc("POST /v1/sandboxes/{id}/workspace:diff", withCallState(h.workspaceTracking(sandboxproto.OpWorkspaceDiff)))
	mux.HandleFunc("POST /v1/sandboxes/{id}/workspace:restore", withCallState(h.workspaceTracking(sandboxproto.OpWorkspaceRestore)))
	mux.HandleFunc("POST /v1/sandboxes/{id}/workspace:apply", withCallState(h.workspaceTracking(sandboxproto.OpWorkspaceApply)))
	mux.HandleFunc("POST /v1/sandboxes/{id}/workspace:plan", withCallState(h.workspaceTracking(sandboxproto.OpWorkspacePlan)))
	mux.HandleFunc("POST /v1/sandboxes/{id}/workspace:undo", withCallState(h.workspaceTracking(sandboxproto.OpWorkspaceUndo)))
	mux.HandleFunc("POST /v1/sandboxes/{id}/workspace:import", withCallState(h.workspaceImport))
	mux.HandleFunc("POST /v1/sandboxes/{id}/workspace:persist", withCallState(h.workspacePersist))
	mux.HandleFunc("GET /v1/sandboxes/{id}/tcp/{port}", withCallState(h.tcpTunnel))
	mux.HandleFunc("POST /v1/sandboxes/{id}/browser-profile:save", withCallState(h.browserProfileSave))
	// A desktop profile saves through the same node call
	// (ADR-20261124075005 amendment 10).
	mux.HandleFunc("POST /v1/sandboxes/{id}/desktop-profile:save", withCallState(h.browserProfileSave))
}

// claims verifies the call's session token for the session in its path.
// Every failure answers like an absent route, except a session that is not
// booted yet, which is worth a retry.
func (h *Handler) claims(w http.ResponseWriter, r *http.Request) (sandboxtoken.Claims, bool) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if h.Tokens == nil || !ok {
		http.NotFound(w, r)
		return sandboxtoken.Claims{}, false
	}
	c, err := h.Tokens.Verify(token, h.now())
	if err != nil || c.SandboxID != r.PathValue("id") {
		http.NotFound(w, r)
		return sandboxtoken.Claims{}, false
	}
	st := callStateFrom(r.Context())
	if st != nil {
		st.token = token
	}
	// A token read before the session booted, or while it was paused,
	// names no VM: with a resumer the call waits for one.
	if !c.Placed() && !h.canResume(st) {
		w.Header().Set("Retry-After", "1")
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeSandboxNotReady, "Sandbox not ready",
			"the session is still starting; read it again for a token that reaches its VM"))
		return sandboxtoken.Claims{}, false
	}
	if !h.admit(w, r, c.AccountID) {
		return sandboxtoken.Claims{}, false
	}
	return c, true
}

// admit enrolls the request under accountID once (ADR-570), however many of
// its calls verify a token. Revoking the account ends the request: its
// context, set up by withCallState, is cancelled with the revocation.
func (h *Handler) admit(w http.ResponseWriter, r *http.Request, accountID string) bool {
	st := callStateFrom(r.Context())
	if h.Admit == nil || st == nil || st.admitted {
		return true
	}
	ctx, release, ok := h.Admit(r.Context(), w, r, accountID)
	if !ok {
		return false
	}
	st.admitted = true
	if ctx.Err() != nil && st.cancel != nil {
		// Already revoked: end the request now, not when AfterFunc's
		// goroutine gets to it.
		st.cancel(context.Cause(ctx))
	}
	stop := context.AfterFunc(ctx, func() {
		if st.cancel != nil {
			st.cancel(context.Cause(ctx))
		}
	})
	st.cleanups = append(st.cleanups, func() {
		stop()
		release()
	})
	return true
}

// call runs one operation on the session's VM. upload, when set, is sent as
// the operation's data; onFrame sees each stream and data frame. It returns
// the result's JSON, or the problem to answer. A call that finds no VM where
// its token points resumes the session first (resume.go).
func (h *Handler) call(ctx context.Context, c sandboxtoken.Claims, req sandboxproto.Request, upload io.Reader,
	onFrame func(frameType uint32, body []byte) error) (json.RawMessage, *api.Problem) {
	raw, prob, _ := h.callGuest(ctx, c, req, upload, onFrame)
	if len(req.RestartOnEdit) > 0 && unsupportedGuestOperation(prob) {
		return nil, api.ErrSandboxUnsupported("service edit restarts", "start a session with an updated image to restart services on workspace edits")
	}
	if req.HealthCheck != nil && unsupportedGuestOperation(prob) {
		return nil, api.ErrSandboxUnsupported("service health checks", "start a session with an updated image to use ongoing service health checks")
	}
	if req.RestartPolicy != nil && unsupportedGuestOperation(prob) {
		return nil, api.ErrSandboxUnsupported("service restart policy", "start a session with an updated image to use automatic service restarts")
	}
	if req.Filesystem && unsupportedGuestOperation(prob) {
		return nil, api.ErrSandboxUnsupported("files outside /workspace", "this session was started before they worked. Start a new session, or use a command")
	}
	if len(req.CodeEnv) > 0 && unsupportedGuestOperation(prob) {
		return nil, api.ErrSandboxUnsupported("envs", "this session was started before code runs took envs. Start a new session, or set the session's environment")
	}
	if req.Limits != nil && unsupportedGuestOperation(prob) {
		return nil, api.ErrSandboxUnsupported("command limits", "start a session with an updated image to use command limits")
	}
	return raw, prob
}

// reach finds the session's VM as a call does, resuming a paused session.
// Any answer from the guest, an error included, proves the VM is there, so
// the probe does not depend on what the image's filesystem holds.
func (h *Handler) reach(ctx context.Context, c sandboxtoken.Claims) *api.Problem {
	_, prob, guest := h.callGuest(ctx, c, sandboxproto.Request{Op: sandboxproto.OpFileStat, Path: "."}, nil, nil)
	if guest {
		return nil
	}
	return prob
}

// callGuest is call; guest reports that the problem is the guest's own
// error answer.
func (h *Handler) callGuest(ctx context.Context, c sandboxtoken.Claims, req sandboxproto.Request, upload io.Reader,
	onFrame func(frameType uint32, body []byte) error) (raw json.RawMessage, prob *api.Problem, guest bool) {
	if err := req.Validate(); err != nil {
		return nil, api.ErrValidation(strings.TrimPrefix(err.Error(), sandboxproto.ErrInvalidRequest.Error()+": ")), false
	}
	st := callStateFrom(ctx)
	if st != nil && st.claims != nil {
		// An earlier call of this request resumed the session.
		c = *st.claims
	}
	if !c.Placed() {
		if !h.canResume(st) {
			return nil, api.NewProblem(http.StatusConflict, api.CodeSandboxNotReady, "Sandbox not ready",
				"the session is still starting; read it again for a token that reaches its VM"), false
		}
		resumed, prob := h.resume(ctx, st, c, nil)
		if prob != nil {
			return nil, prob, false
		}
		c = resumed
	}
	// body tracks whether the upload was read: one never read (the node
	// was not reached) can still go to the session's new VM.
	var body *readTracker
	if upload != nil {
		body = &readTracker{r: upload}
		upload = body
	}
	raw, prob, missed, guest := h.callOnce(ctx, c, req, upload, onFrame)
	if !missed || !h.canResume(st) {
		if !missed {
			markAnswered(st)
		}
		return raw, prob, guest
	}
	resumed, rprob := h.resume(ctx, st, c, prob)
	if rprob != nil {
		return nil, rprob, false
	}
	if body != nil && body.read {
		// The upload went to the old VM's stream and cannot be replayed.
		st.w.Header().Set("Retry-After", "0")
		again := "send the upload again with the token in " + api.SandboxTokenHeader
		if st.link != "" {
			again = "send the upload to the same link again"
		}
		return nil, api.NewProblem(http.StatusServiceUnavailable, api.CodeSandboxNotReady, "Sandbox resumed",
			"the session resumed on another VM; "+again), false
	}
	raw, prob, missed, guest = h.callOnce(ctx, resumed, req, upload, onFrame)
	if !missed {
		markAnswered(st)
	}
	return raw, prob, guest
}

// readTracker records whether its reader was read at all.
type readTracker struct {
	r    io.Reader
	read bool
}

func (t *readTracker) Read(p []byte) (int, error) {
	t.read = true
	return t.r.Read(p)
}

// callOnce runs the operation on the VM c names. missed reports that no VM
// answered there before any frame: the node is gone or does not run it.
// guest reports that prob is the guest's error answer.
func (h *Handler) callOnce(ctx context.Context, c sandboxtoken.Claims, req sandboxproto.Request, upload io.Reader,
	onFrame func(frameType uint32, body []byte) error) (raw json.RawMessage, prob *api.Problem, missed, guest bool) {
	dialCtx, cancel := context.WithTimeout(ctx, nodeDialTimeout)
	client, closer, ok := h.Nodes.ClientFor(dialCtx, c.NodeID)
	cancel()
	if !ok {
		return nil, api.NewProblem(http.StatusServiceUnavailable, api.CodeInternal, "Node unreachable", "the node running this session is not reachable"), true, false
	}
	defer func() { _ = closer.Close() }()
	callCtx, stop := context.WithCancel(ctx)
	defer stop()
	stream, err := client.SandboxCall(callCtx)
	if err != nil {
		return nil, callProblem(err), false, false
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, api.ErrInternal("encode the sandbox request"), false, false
	}
	start := &vmmdpb.SandboxCallStart{Instance: c.InstanceID, SandboxId: c.SandboxID, Request: body}
	if err := stream.Send(&vmmdpb.SandboxCallRequest{Message: &vmmdpb.SandboxCallRequest_Start{Start: start}}); err != nil {
		return nil, callProblem(err), false, false
	}
	// The upload is sent before the answer is read, so the request body is
	// never read after the handler returns; an early guest refusal ends the
	// stream, which stops the upload.
	if err := sendInput(stream, upload); err != nil && req.Op == sandboxproto.OpArchiveInstall {
		var limitErr *http.MaxBytesError
		if errors.As(err, &limitErr) {
			return nil, workspaceImportTooLarge(limitErr.Limit, limitErr.Limit+1), false, false
		}
		return nil, api.ErrValidation("the directory upload ended before all bytes arrived"), false, false
	}
	framed := false
	for {
		ev, err := stream.Recv()
		if err != nil {
			return nil, callProblem(err), !framed && status.Code(err) == codes.NotFound, false
		}
		f := ev.GetFrame()
		switch f.GetType() {
		case sandboxproto.FrameResult:
			return f.GetBody(), nil, false, false
		case sandboxproto.FrameError:
			return nil, guestProblem(f.GetBody()), false, true
		default:
			framed = true
			if onFrame != nil {
				if err := onFrame(f.GetType(), f.GetBody()); err != nil {
					return nil, api.ErrInternal("the response could not be written"), false, false
				}
			}
		}
	}
}

// sendInput streams upload as data frames and a data-end frame, then ends
// the caller's side of the stream. It reports errors reading the upload.
func sendInput(stream vmmdpb.Vmmd_SandboxCallClient, upload io.Reader) error {
	defer func() { _ = stream.CloseSend() }()
	if upload == nil {
		return nil
	}
	buf := make([]byte, sandboxproto.ChunkBytes)
	for {
		n, err := upload.Read(buf)
		if n > 0 {
			frame := &vmmdpb.SandboxFrame{Type: sandboxproto.FrameData, Body: append([]byte(nil), buf[:n]...)}
			if stream.Send(&vmmdpb.SandboxCallRequest{Message: &vmmdpb.SandboxCallRequest_Frame{Frame: frame}}) != nil {
				return nil
			}
		}
		if errors.Is(err, io.EOF) {
			end := &vmmdpb.SandboxFrame{Type: sandboxproto.FrameDataEnd}
			_ = stream.Send(&vmmdpb.SandboxCallRequest{Message: &vmmdpb.SandboxCallRequest_Frame{Frame: end}})
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// callProblem maps a SandboxCall failure.
func callProblem(err error) *api.Problem {
	switch status.Code(err) {
	case codes.NotFound:
		return api.NewProblem(http.StatusNotFound, api.CodeSandboxNotFound, "Sandbox not found", "the session has ended or does not run here")
	case codes.Aborted:
		return api.NewProblem(http.StatusConflict, api.CodeSandboxEnded, "Sandbox VM ended",
			"the session's VM ended while the call ran, and the call may have run in part; read the session before running it again")
	case codes.InvalidArgument:
		return api.ErrValidation(status.Convert(err).Message())
	case codes.Canceled, codes.DeadlineExceeded:
		return api.NewProblem(http.StatusGatewayTimeout, api.CodeInternal, "Sandbox call interrupted", "the call ended before the session answered")
	}
	return api.NewProblem(http.StatusServiceUnavailable, api.CodeInternal, "Sandbox unavailable", "the session could not take the call; retry")
}

// guestProblem maps the guest's error frame.
func guestProblem(body []byte) *api.Problem {
	var e sandboxproto.ErrorFrame
	if err := sandboxproto.DecodeStrict(body, &e); err != nil {
		return api.NewProblem(http.StatusBadGateway, api.CodeInternal, "Sandbox failed", "the session sent an unreadable error")
	}
	return sandboxproto.Problem(e)
}

// limitProblem refuses a value over the plan cap the token carries.
func limitProblem(field string, max, observed int64) *api.Problem {
	return api.NewProblem(http.StatusForbidden, api.CodeAgentLimit, "Sandbox limit reached",
		fmt.Sprintf("%s is %d; the plan allows at most %d", field, observed, max)).WithLimit(max, observed).WithDocs(api.PlansDocsURL)
}

// unreadable answers a session reply that failed to decode. The detail is
// fixed: the decode error stays in the log, never in a 5xx body.
func (h *Handler) unreadable(w http.ResponseWriter, r *http.Request, err error) {
	if h.Log != nil {
		h.Log.WarnContext(r.Context(), "sandboxdata: unreadable session reply", "path", r.URL.Path, "err", err)
	}
	api.WriteProblem(w, api.NewProblem(http.StatusBadGateway, api.CodeInternal, "Sandbox failed", "the session sent an unreadable result"))
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}
