package sandboxcalllog

import (
	"bufio"
	"net"
	"net/http"
)

// Response wraps w to record one request of p by the status it is answered
// with, as soon as that is sent. done records a request answered without one:
// call it when the handler returns, with false when it panicked.
func (r *Recorder) Response(w http.ResponseWriter, p Party) (wrapped http.ResponseWriter, done func(returned bool)) {
	if r == nil {
		return w, func(bool) {}
	}
	rec := &response{ResponseWriter: w, record: func(status int) { r.Request(p, status) }}
	done = func(returned bool) {
		if returned {
			rec.answer(http.StatusOK)
		} else {
			rec.answer(0)
		}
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
}

func (w *response) answer(status int) {
	if !w.recorded {
		w.recorded = true
		w.record(status)
	}
}

func (w *response) WriteHeader(status int) {
	if status >= http.StatusOK || status == http.StatusSwitchingProtocols {
		w.answer(status)
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *response) Write(b []byte) (int, error) {
	w.answer(http.StatusOK)
	return w.ResponseWriter.Write(b)
}

func (w *response) Flush() {
	w.answer(http.StatusOK)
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
		w.answer(http.StatusSwitchingProtocols)
	}
	return conn, rw, err
}
