package webagents

import (
	"bytes"
	"context"
	"io"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
)

// client calls this server's own API as the caller of r. Creating an agent is
// a series of ordinary calls, and each keeps the checks it has.
func (h *Handler) client(r *http.Request) *api.Client {
	c := api.NewClient("http://apid.invalid", "")
	return c.WrapTransport(func(http.RoundTripper) http.RoundTripper { return innerTransport{h.API, r} })
}

type innerTransport struct {
	handler http.Handler
	caller  *http.Request
}

// notForwarded are the caller's headers that describe its own request.
var notForwarded = []string{"Content-Type", "Content-Length", "Content-Encoding", "Transfer-Encoding", "Connection", "Accept-Encoding", "Accept",
	"Idempotency-Key", "If-Match", "If-None-Match", "Range", "X-Request-Id"}

// RoundTrip serves the request in this process. The context carries no values
// of the caller's request: the server works out app access again.
func (t innerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	inner := req.Clone(plainContext{req.Context()}) //nolint:contextcheck // it wraps the request's own context
	header := t.caller.Header.Clone()
	for _, name := range notForwarded {
		header.Del(name)
	}
	for name, values := range req.Header {
		header[name] = values
	}
	inner.Header, inner.Host, inner.RemoteAddr, inner.TLS = header, t.caller.Host, t.caller.RemoteAddr, t.caller.TLS
	inner.RequestURI = req.URL.RequestURI()
	if inner.Body == nil {
		inner.Body = http.NoBody
	}
	w := &recorder{header: http.Header{}}
	t.handler.ServeHTTP(w, inner)
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return &http.Response{StatusCode: w.status, Status: http.StatusText(w.status), Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: w.header, Body: io.NopCloser(&w.body), ContentLength: int64(w.body.Len()), Request: req}, nil
}

// recorder keeps an answer in memory.
type recorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (w *recorder) Header() http.Header { return w.header }

func (w *recorder) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *recorder) Write(p []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return w.body.Write(p)
}

// plainContext keeps the request's cancellation and drops its values.
type plainContext struct{ context.Context }

func (plainContext) Value(any) any { return nil }
