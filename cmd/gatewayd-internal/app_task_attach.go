package main

// AppTaskAttachHandler owns `GET /v1/apps/{slug}/tasks/{id}/attach`
// (ADR-1037): it authenticates the caller with the shared auth chain, finds
// the node running the interactive task VM, presents the one-time attach
// token to that node's vmmd, and relays the session over a WebSocket.
// apid never sees the path (component ownership: apid must not reach vmmd).

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	mwauth "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/trafficrevocation"
)

const (
	appTaskAttachPingInterval = 30 * time.Second
	appTaskAttachWriteTimeout = 10 * time.Second
	appTaskAttachDialTimeout  = 10 * time.Second
	// appTaskAttachMissedPings is how many pings in a row a client may leave
	// unanswered. A proxy in front of the gateway can hold the connection of a
	// client that vanished, and the session then kept its node's task slot for
	// 16 minutes (prod hunt r154). Five minutes spares a client whose output is
	// parked in a pager.
	appTaskAttachMissedPings = 10
)

type appTaskAttachTargets interface {
	AppTaskAttachTarget(ctx context.Context, accountID, appID, taskID string) (state.AppTaskAttachTarget, error)
}

type appTaskAttachNodes interface {
	ClientFor(ctx context.Context, nodeID string) (vmmdpb.VmmdClient, io.Closer, bool)
}

type AppTaskAttachHandler struct {
	Auth    *mwauth.Middleware
	Targets appTaskAttachTargets
	Nodes   appTaskAttachNodes
	Log     *slog.Logger
	// Traffic enrolls the session under its owner's security scopes
	// (admitPlatformTraffic); nil only in legacy fixtures.
	Traffic *trafficrevocation.Registry
	// PingInterval keeps idle sessions alive through proxies; tests shorten it.
	PingInterval time.Duration
}

func (h *AppTaskAttachHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	inner := mwauth.AccountHandler(func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		app, ok := h.Auth.LoadApp(w, r, acct, r.PathValue("slug"))
		if !ok {
			return
		}
		h.attach(w, r, acct, app)
	})
	// A read scope reaches attach only for a read-only cache session
	// (ADR-20261116192126 amendment 6); attach checks the task.
	chain := h.Auth.RequireScope(api.ScopesDeploymentReadSurface...)(h.Auth.RequireMFA(wrapControlPlaneAppAccess(h.Auth, inner)))
	h.Auth.RequireLimited(chain)(w, r)
}

func (h *AppTaskAttachHandler) attach(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	token, ok := attachToken(w, r)
	if !ok {
		return
	}
	target, err := h.Targets.AppTaskAttachTarget(r.Context(), acct.ID, app.ID, r.PathValue("id"))
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound,
			"Interactive task not found", "no interactive task with this id exists for the app"))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not load the interactive task"))
		return
	}
	if !target.RedisReadOnly && !mwauth.HasScope(r, api.ScopesDeployWriteSurface...) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
			"Insufficient scope", "this endpoint requires one of: "+strings.Join(api.ScopesDeployWriteSurface, ",")))
		return
	}
	switch {
	case target.TaskStatus.Terminal():
		api.WriteProblem(w, api.NewProblem(http.StatusGone, api.CodeConflict,
			"Session ended", "the interactive task has already finished"))
		return
	case target.TaskStatus != state.AppTaskRunning || target.NodeID == "":
		writeAttachNotReady(w)
		return
	}
	h.open(w, r, target.NodeID, target.TaskID, token, acct.ID, app.ID)
}

// attachToken returns the request's one attach token, or answers 401.
func attachToken(w http.ResponseWriter, r *http.Request) (string, bool) {
	token := r.Header.Get(api.AppTaskAttachTokenHeader)
	if token == "" || len(r.Header.Values(api.AppTaskAttachTokenHeader)) != 1 {
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized,
			"Attach token required", "send the token from the create response in "+api.AppTaskAttachTokenHeader))
		return "", false
	}
	return token, true
}

func writeAttachNotReady(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "1")
	api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict,
		"Session not ready", "the task VM is still starting; retry shortly"))
}

// open presents the token to the node's vmmd for instance and, once vmmd
// confirms the attach, upgrades to the WebSocket and relays the session.
// The session is enrolled under accountID and appID (when set) before vmmd
// spends the token.
func (h *AppTaskAttachHandler) open(w http.ResponseWriter, r *http.Request, nodeID, instance, token, accountID, appID string) {
	rows, cols := attachTerminalSize(r)
	upgradeHeader := http.Header{}
	requestCtx, release, ok := admitPlatformTraffic(r.Context(), w, r, h.Traffic, upgradeHeader, accountID, appID)
	if !ok {
		return
	}
	defer release()

	sessionCtx, cancel := context.WithCancel(context.WithoutCancel(requestCtx))
	defer cancel()
	// The upgraded session owns its normal disconnect lifecycle, but must
	// still terminate when its organization authorization or its security
	// scopes are revoked.
	stopRevocation := context.AfterFunc(requestCtx, func() {
		if errors.Is(context.Cause(requestCtx), state.ErrOrgAccessRevoked) || gateway.TrafficRevocation(requestCtx) != nil {
			cancel()
		}
	})
	defer stopRevocation()
	dialCtx, cancelDial := context.WithTimeout(sessionCtx, appTaskAttachDialTimeout)
	client, closer, ok := h.Nodes.ClientFor(dialCtx, nodeID)
	cancelDial()
	if !ok {
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeInternal,
			"Node unreachable", "the node running this session is not reachable"))
		return
	}
	defer func() { _ = closer.Close() }()
	stream, err := client.AttachAppTask(sessionCtx)
	if err == nil {
		err = stream.Send(&vmmdpb.AttachAppTaskRequest{Frame: &vmmdpb.AttachAppTaskRequest_Start{
			Start: &vmmdpb.AttachAppTaskStart{Instance: instance, AttachToken: token, Rows: rows, Cols: cols},
		}})
	}
	var first *vmmdpb.AttachAppTaskEvent
	if err == nil {
		first, err = stream.Recv()
	}
	if err != nil || first.GetAttached() == nil {
		api.WriteProblem(w, attachProblem(err))
		return
	}

	upgrader := websocket.Upgrader{Subprotocols: []string{api.AppTaskAttachSubprotocol}}
	conn, err := upgrader.Upgrade(w, r, upgradeHeader)
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	if conn.Subprotocol() != api.AppTaskAttachSubprotocol {
		_ = conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseProtocolError, "subprotocol "+api.AppTaskAttachSubprotocol+" required"),
			time.Now().Add(appTaskAttachWriteTimeout))
		return
	}
	h.relay(sessionCtx, cancel, conn, stream)
}

// relay pumps client messages to vmmd and vmmd events to the client until
// the terminal result arrives or either side goes away.
func (h *AppTaskAttachHandler) relay(ctx context.Context, cancel context.CancelFunc, conn *websocket.Conn, stream vmmdpb.Vmmd_AttachAppTaskClient) {
	var writeMu sync.Mutex
	write := func(messageType int, data []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(appTaskAttachWriteTimeout))
		return conn.WriteMessage(messageType, data)
	}
	if err := write(websocket.BinaryMessage, []byte{api.AppTaskAttachAttached}); err != nil {
		return
	}
	conn.SetReadLimit(api.AppTaskAttachMaxMessageBytes)
	heard := func() error {
		return conn.SetReadDeadline(time.Now().Add(appTaskAttachMissedPings * h.pingInterval()))
	}
	conn.SetPongHandler(func(string) error { return heard() })

	go func() {
		defer cancel()
		for {
			_ = heard()
			messageType, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if messageType != websocket.BinaryMessage || len(msg) == 0 {
				continue
			}
			frame := attachRequestFrame(msg)
			if frame == nil {
				continue
			}
			if err := stream.Send(frame); err != nil {
				return
			}
		}
	}()
	go func() {
		ticker := time.NewTicker(h.pingInterval())
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				writeMu.Lock()
				err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(appTaskAttachWriteTimeout))
				writeMu.Unlock()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()

	for {
		event, err := stream.Recv()
		if err != nil {
			reason := "session ended"
			if status.Code(err) != codes.Canceled {
				h.log().Warn("gatewayd: interactive app task stream ended without a result", "code", status.Code(err).String())
				reason = "session transport failed"
			}
			writeMu.Lock()
			_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseInternalServerErr, reason),
				time.Now().Add(appTaskAttachWriteTimeout))
			writeMu.Unlock()
			return
		}
		switch frame := event.GetFrame().(type) {
		case *vmmdpb.AttachAppTaskEvent_Output:
			kind := api.AppTaskAttachStdout
			if frame.Output.GetStream() == "stderr" {
				kind = api.AppTaskAttachStderr
			}
			if err := write(websocket.BinaryMessage, append([]byte{kind}, frame.Output.GetChunk()...)); err != nil {
				return
			}
		case *vmmdpb.AttachAppTaskEvent_Terminal:
			msg, encodeErr := api.EncodeAppTaskAttachTerminal(attachTerminalMessage(frame.Terminal))
			if encodeErr == nil {
				_ = write(websocket.BinaryMessage, msg)
			}
			writeMu.Lock()
			_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""),
				time.Now().Add(appTaskAttachWriteTimeout))
			writeMu.Unlock()
			return
		}
	}
}

func (h *AppTaskAttachHandler) pingInterval() time.Duration {
	if h.PingInterval > 0 {
		return h.PingInterval
	}
	return appTaskAttachPingInterval
}

func (h *AppTaskAttachHandler) log() *slog.Logger {
	if h.Log != nil {
		return h.Log
	}
	return slog.Default()
}

func attachTerminalSize(r *http.Request) (uint32, uint32) {
	parse := func(name string) uint32 {
		value, err := strconv.ParseUint(r.URL.Query().Get(name), 10, 16)
		if err != nil {
			return 0
		}
		return uint32(value)
	}
	return parse("rows"), parse("cols")
}

func attachRequestFrame(msg []byte) *vmmdpb.AttachAppTaskRequest {
	payload := msg[1:]
	switch msg[0] {
	case api.AppTaskAttachStdin:
		if len(payload) == 0 {
			return nil
		}
		return &vmmdpb.AttachAppTaskRequest{Frame: &vmmdpb.AttachAppTaskRequest_Stdin{Stdin: append([]byte(nil), payload...)}}
	case api.AppTaskAttachResize:
		rows, cols, err := api.DecodeAppTaskAttachResize(payload)
		if err != nil {
			return nil
		}
		return &vmmdpb.AttachAppTaskRequest{Frame: &vmmdpb.AttachAppTaskRequest_Resize{
			Resize: &vmmdpb.AttachAppTaskResize{Rows: uint32(rows), Cols: uint32(cols)},
		}}
	case api.AppTaskAttachStdinClose:
		return &vmmdpb.AttachAppTaskRequest{Frame: &vmmdpb.AttachAppTaskRequest_StdinClose{StdinClose: &vmmdpb.AttachAppTaskStdinClose{}}}
	default:
		return nil
	}
}

func attachTerminalMessage(terminal *vmmdpb.ExecuteAppTaskResponse) api.AppTaskAttachTerminalMessage {
	msg := api.AppTaskAttachTerminalMessage{Status: api.AppTaskStatus(terminal.GetStatus())}
	if exit := terminal.GetExitCode(); exit != nil {
		value := int(exit.GetValue())
		msg.ExitCode = &value
	}
	if terminal.GetFailureCode() != "" {
		msg.Failure = &api.AppTaskFailure{Code: terminal.GetFailureCode(), Message: terminal.GetFailureMessage()}
	}
	return msg
}

func attachProblem(err error) *api.Problem {
	switch status.Code(err) {
	case codes.PermissionDenied:
		return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Attach rejected", "the attach token does not match this session")
	case codes.NotFound:
		return api.NewProblem(http.StatusGone, api.CodeConflict, "Session unavailable",
			"the session already has a client, or its attach window closed")
	default:
		return api.NewProblem(http.StatusBadGateway, api.CodeInternal, "Attach failed", "the node could not start the session")
	}
}

// appTaskAttachCarveOut routes the attach path to its handler ahead of the
// apid loopback proxy.
type appTaskAttachCarveOut struct {
	attach http.Handler
	next   http.Handler
}

func (c appTaskAttachCarveOut) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if c.attach != nil && r.Method == http.MethodGet && (api.IsAppTaskAttachPath(r.URL.Path) || api.IsJobTaskAttachPath(r.URL.Path)) {
		c.attach.ServeHTTP(w, r)
		return
	}
	c.next.ServeHTTP(w, r)
}
