package sandboxdata

// files:transfer (ADR-20261218140941 amendment 20) brings one session's file
// changes into another in a single call, so the SDKs need no plan of their
// own. It runs pkg/sandboxtransfer, whose calls go to this handler's own
// routes instead of over the network: each still verifies its session's
// token, holds the plan's limits and resumes a paused session.

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/sandboxtransfer"
	"github.com/onebox-faas/faas/pkg/wsync"
)

const (
	transferRequestMaxBytes = 1 << 20
	// transferTimeout ends before api.SandboxDataTimeout, so the caller gets
	// an answer.
	transferTimeout = 80 * time.Second
	// transfersAtOnce bounds the manifests a gateway holds.
	transfersAtOnce = 4
	// transferListed bounds each path list of an answer.
	transferListed = 1000
)

func (h *Handler) fileTransfer(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok || !workspaceCaps(w, c) {
		return
	}
	var body api.SandboxTransferRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, transferRequestMaxBytes) {
		return
	}
	o, prob := transferOptions(body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	// The source answers for its own token on each call; here the two must
	// belong to one account.
	from, err := h.Tokens.Verify(body.From.Token, h.now())
	if err != nil || from.SandboxID != body.From.SandboxID || from.AccountID != c.AccountID {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeSandboxNotFound, "Sandbox not found",
			"from names no session of this account that its token reaches"))
		return
	}
	if !h.transfers.take() {
		w.Header().Set("Retry-After", "2")
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity, "Busy", "too many transfers are running here; retry"))
		return
	}
	defer h.transfers.release()

	calls := &localCalls{routes: h.routes, log: h.Log, fresh: map[string]http.Header{}}
	client := api.NewClient("http://sandbox.internal", "").WrapTransport(func(http.RoundTripper) http.RoundTripper { return calls })
	client.SetCompletionCache(nil)
	o.From.Token, o.To.SandboxID = body.From.Token, c.SandboxID
	o.To.Token = callStateFrom(r.Context()).token
	ctx, cancel := context.WithTimeout(r.Context(), transferTimeout)
	defer cancel()
	res, err := sandboxtransfer.Run(ctx, client, o)
	timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded)
	cancel()
	calls.running.Wait()
	for _, name := range []string{api.SandboxTokenHeader, api.SandboxTokenExpiresHeader} {
		if v := calls.freshFor(c.SandboxID).Get(name); v != "" {
			w.Header().Set(name, v)
		}
	}
	if err != nil {
		api.WriteProblem(w, h.transferProblem(r.Context(), err, timedOut))
		return
	}
	writeJSON(w, http.StatusOK, res.Capped(transferListed))
}

func transferOptions(body api.SandboxTransferRequest) (sandboxtransfer.Options, *api.Problem) {
	o := sandboxtransfer.Options{OnConflict: body.OnConflict, AllowDeletes: body.AllowDeletes, NoMerge: body.NoMerge, DryRun: body.DryRun,
		MaxEntries: api.SandboxTransferEntriesMax, MaxBytes: api.SandboxTransferBytesMax}
	if body.Path == "" {
		body.Path = body.From.Path
	}
	for _, end := range []struct {
		to   *sandboxtransfer.End
		path string
	}{{&o.From, body.From.Path}, {&o.To, body.Path}} {
		rel, inside := sandboxproto.WorkspacePath("/workspace", end.path)
		if !inside {
			return o, api.ErrValidation("path must be inside /workspace")
		}
		end.to.Dir = rel
	}
	o.From.SandboxID = body.From.SandboxID
	for _, p := range body.Only {
		s, err := sandboxtransfer.CheckOnly(wsync.Selected{Path: p.Path, Version: p.Version})
		if err != nil {
			return o, api.ErrValidation("only: " + err.Error())
		}
		o.Only = append(o.Only, s)
	}
	return o, nil
}

func (h *Handler) transferProblem(ctx context.Context, err error, timedOut bool) *api.Problem {
	var refused sandboxtransfer.Refused
	var apiErr *api.APIError
	switch {
	case errors.As(err, &refused):
		return api.ErrValidation(string(refused))
	case errors.Is(err, wsync.ErrChanged):
		return api.NewProblem(http.StatusConflict, api.CodeSandboxSyncConflict, "Source changed",
			"the source session changed while its files were read; nothing was changed. Call again")
	case timedOut:
		return api.NewProblem(http.StatusGatewayTimeout, api.CodeInternal, "Transfer timed out",
			"the files are too many for one call. Take part of them with only, or use gregale sandbox session transfer")
	case errors.As(err, &apiErr) && apiErr.Problem.Code != "http_error":
		p := apiErr.Problem
		return &p
	case errors.As(err, &apiErr):
		return api.NewProblem(http.StatusNotFound, api.CodeSandboxNotFound, "Sandbox not found", "one of the sessions has ended or its token expired")
	}
	if h.Log != nil {
		h.Log.WarnContext(ctx, "sandboxdata: transfer failed", "err", err)
	}
	return api.NewProblem(http.StatusServiceUnavailable, api.CodeInternal, "Transfer failed", "the files could not be transferred; retry")
}

// transferSlots counts the running transfers.
type transferSlots struct {
	mu sync.Mutex
	n  int
}

func (s *transferSlots) take() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.n >= transfersAtOnce {
		return false
	}
	s.n++
	return true
}

func (s *transferSlots) release() {
	s.mu.Lock()
	s.n--
	s.mu.Unlock()
}

// localCalls answers a client's calls with this process's own routes.
type localCalls struct {
	routes  http.Handler
	log     *slog.Logger
	running sync.WaitGroup

	mu sync.Mutex
	// fresh are the headers of the latest answer that carried a session's
	// new token, by session; its next calls use that token.
	fresh map[string]http.Header
}

func (l *localCalls) freshFor(id string) http.Header {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.fresh[id]
}

// RoundTrip runs the route in a goroutine and answers once it wrote its
// status, with a body that follows what it writes.
func (l *localCalls) RoundTrip(r *http.Request) (*http.Response, error) {
	id := sandboxOfPath(r.URL.Path)
	in := r.Clone(r.Context())
	if in.Body == nil {
		in.Body = http.NoBody
	}
	if token := l.freshFor(id).Get(api.SandboxTokenHeader); token != "" {
		in.Header.Set("Authorization", "Bearer "+token)
	}
	pr, pw := io.Pipe()
	stop := context.AfterFunc(r.Context(), func() { _ = pr.CloseWithError(context.Cause(r.Context())) })
	out := &localAnswer{header: http.Header{}, body: pw, started: make(chan struct{})}
	l.running.Go(func() {
		defer stop()
		defer func() { _ = in.Body.Close() }()
		defer func() {
			err := recover()
			if err == nil {
				out.WriteHeader(http.StatusOK)
				_ = pw.Close()
				return
			}
			if err != http.ErrAbortHandler && l.log != nil { //nolint:errorlint // a recovered value, not an error chain
				l.log.Error("sandboxdata: a transfer's call panicked", "path", in.URL.Path, "panic", err)
			}
			out.WriteHeader(http.StatusBadGateway)
			_ = pw.CloseWithError(io.ErrUnexpectedEOF)
		}()
		l.routes.ServeHTTP(out, in)
	})
	select {
	case <-out.started:
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	if out.sent.Get(api.SandboxTokenHeader) != "" {
		l.mu.Lock()
		l.fresh[id] = out.sent
		l.mu.Unlock()
	}
	return &http.Response{Status: http.StatusText(out.status), StatusCode: out.status, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: out.sent, Body: pr, ContentLength: -1, Request: r}, nil
}

// sandboxOfPath is the session a data-plane path names.
func sandboxOfPath(p string) string {
	id, _, _ := strings.Cut(strings.TrimPrefix(p, "/v1/sandboxes/"), "/")
	return id
}

// localAnswer is the ResponseWriter of a local call. status and sent are set
// before started closes.
type localAnswer struct {
	header, sent http.Header
	body         *io.PipeWriter
	status       int
	started      chan struct{}
}

func (a *localAnswer) Header() http.Header { return a.header }

func (a *localAnswer) WriteHeader(status int) {
	if a.status == 0 {
		a.status, a.sent = status, a.header.Clone()
		close(a.started)
	}
}

func (a *localAnswer) Write(p []byte) (int, error) {
	a.WriteHeader(http.StatusOK)
	return a.body.Write(p)
}
