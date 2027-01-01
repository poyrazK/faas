package sandboxcalllog

import (
	"bufio"
	"net"
	"net/http"

	"github.com/onebox-faas/faas/pkg/gateway"
)

// Response wraps w to record one request of p by the status it is answered
// with, as soon as that is sent. A gRPC call's outcome is in its trailers, so
// it is recorded by done. done also records a request answered without a
// status, or not at all: call it when the handler returns, with false when it
// panicked.
func (r *Recorder) Response(w http.ResponseWriter, req *http.Request, p Party) (wrapped http.ResponseWriter, done func(returned bool)) {
	if r == nil {
		return w, func(bool) {}
	}
	began := r.now()
	rec := &response{ResponseWriter: w, record: func(status int) { r.Request(p, began, status) }, grpc: gateway.IsGRPCRequest(req)}
	done = func(returned bool) {
		status := rec.status
		switch {
		case !returned, status == 0 && req.Context().Err() != nil: // the caller left first
			rec.answer(0)
			return
		case status == 0:
			status = http.StatusOK
		}
		if rec.grpc {
			if status = gateway.GRPCObservedStatus(req, status, w.Header()); status == gateway.StatusClientClosedRequest {
				status = 0
			}
		}
		rec.answer(status)
	}
	if h, ok := w.(http.Hijacker); ok {
		return &hijackable{response: rec, hijacker: h}, done
	}
	return rec, done
}

// response is used by one handler, so nothing guards it.
type response struct {
	http.ResponseWriter
	record   func(status int)
	recorded bool
	grpc     bool
	status   int // the one sent, 0 before that
}

func (w *response) sent(status int) {
	if w.status == 0 {
		w.status = status
	}
	if !w.grpc {
		w.answer(w.status)
	}
}

func (w *response) answer(status int) {
	if !w.recorded {
		w.recorded = true
		w.record(status)
	}
}

func (w *response) WriteHeader(status int) {
	if status >= http.StatusOK || status == http.StatusSwitchingProtocols {
		w.sent(status)
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *response) Write(b []byte) (int, error) {
	w.sent(http.StatusOK)
	return w.ResponseWriter.Write(b)
}

func (w *response) Flush() {
	w.sent(http.StatusOK)
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *response) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// hijackable is a response whose connection an upgrade takes over, which then
// writes the answer itself.
type hijackable struct {
	*response
	hijacker http.Hijacker
}

func (w *hijackable) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := w.hijacker.Hijack()
	if err == nil {
		w.sent(http.StatusSwitchingProtocols)
	}
	return conn, rw, err
}
