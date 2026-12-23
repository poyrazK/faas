package sandboxdata

// GET /v1/sandboxes/{id}/files:watch (ADR-20261212122259): a workspace
// directory's changes as server-sent events.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
)

const (
	// defaultWatchTimeoutMillis is a watch without timeout_ms, as E2B's
	// watchDir defaults it.
	defaultWatchTimeoutMillis = 60_000
	// watchKeepalive is how often an idle watch stream sends a comment, so
	// the edge and proxies in front of it do not close it as idle.
	watchKeepalive = 15 * time.Second
)

// WatchEndEvent is the stream's last event, "end".
type WatchEndEvent = sandboxproto.WatchResult

// WatchDroppedEvent is a "dropped" event: changes the stream lost.
type WatchDroppedEvent struct {
	Dropped   int `json:"dropped,omitempty"`
	Unwatched int `json:"unwatched,omitempty"`
}

// fileWatch streams a directory's changes: "ready" once the watch is in
// place, one "change" per change, "dropped" when changes were lost, then
// "end" with why the watch ended, or "error".
func (h *Handler) fileWatch(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	req, prob := watchRequest(c, r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if req.Passive {
		// A passive watch never resumes a paused session
		// (ADR-20261218140941 slice 4).
		if st := callStateFrom(r.Context()); st != nil {
			st.noResume = true
		}
	}
	s := newSSE(w)
	defer s.close()
	raw, prob := h.call(r.Context(), c, req, nil, func(frameType uint32, body []byte) error {
		if frameType != sandboxproto.FrameEvent {
			return nil
		}
		var f sandboxproto.WatchFrame
		if err := json.Unmarshal(body, &f); err != nil {
			return err
		}
		return s.frame(f)
	})
	switch {
	case prob != nil && !s.started():
		api.WriteProblem(w, watchProblem(req, prob))
	case prob != nil:
		_ = s.event("error", watchProblem(req, prob))
	default:
		var end WatchEndEvent
		_ = json.Unmarshal(raw, &end)
		_ = s.event("end", end)
	}
}

// watchRequest is the guest request for the query, within the token's
// command timeout.
func watchRequest(c sandboxtoken.Claims, r *http.Request) (sandboxproto.Request, *api.Problem) {
	q := r.URL.Query()
	req := sandboxproto.Request{Op: sandboxproto.OpFileWatch, Path: q.Get("path"),
		TimeoutMillis: min(defaultWatchTimeoutMillis, c.ExecTimeoutMaxMillis)}
	if raw := q.Get("recursive"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return req, api.ErrValidation("recursive must be true or false")
		}
		req.Recursive = v
	}
	if raw := q.Get("passive"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return req, api.ErrValidation("passive must be true or false")
		}
		req.Passive = v
	}
	if raw := q.Get("timeout_ms"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			return req, api.ErrValidation("timeout_ms must be a non-negative number of milliseconds")
		}
		// 0 watches as long as the plan lets one command run.
		req.TimeoutMillis = v
		if v == 0 {
			req.TimeoutMillis = c.ExecTimeoutMaxMillis
		}
	}
	if req.TimeoutMillis > c.ExecTimeoutMaxMillis {
		return req, limitProblem("timeout_ms", c.ExecTimeoutMaxMillis, req.TimeoutMillis)
	}
	return req, nil
}

// watchProblem names an older session image or vmmd that has no
// file_watch, or no passive watch, as unsupported instead of a validation
// error.
func watchProblem(req sandboxproto.Request, p *api.Problem) *api.Problem {
	if p == nil || p.Code != api.CodeValidation {
		return p
	}
	if strings.Contains(p.Detail, "unknown op") {
		return api.ErrSandboxUnsupported("files watch", "this session runs an image older than files watch; start a new session")
	}
	if req.Passive && (strings.Contains(p.Detail, "not valid JSON") || strings.Contains(p.Detail, "unknown field")) {
		// vmmd strips the field before the guest sees it, so only an older
		// vmmd refuses it.
		return api.ErrSandboxUnsupported("passive files watch", "this session's node runs a release from before passive watches")
	}
	return p
}

// sse writes server-sent events, with a keepalive comment while idle.
type sse struct {
	w       http.ResponseWriter
	flusher http.Flusher
	mu      sync.Mutex
	open    bool
	// alive is set, on the handler's goroutine, once keepalive runs.
	alive bool
	stop  chan struct{}
	done  chan struct{}
}

func newSSE(w http.ResponseWriter) *sse {
	f, _ := w.(http.Flusher)
	return &sse{w: w, flusher: f, stop: make(chan struct{}), done: make(chan struct{})}
}

func (s *sse) started() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.open
}

// frame writes one guest event frame as events.
func (s *sse) frame(f sandboxproto.WatchFrame) error {
	if f.Ready {
		if err := s.event("ready", struct{}{}); err != nil {
			return err
		}
		if !s.alive {
			s.alive = true
			go s.keepalive()
		}
	}
	for _, ev := range f.Events {
		if err := s.event("change", ev); err != nil {
			return err
		}
	}
	if f.Dropped > 0 || f.Unwatched > 0 {
		return s.event("dropped", WatchDroppedEvent{Dropped: f.Dropped, Unwatched: f.Unwatched})
	}
	return nil
}

// event writes one event, sending the stream's headers first.
func (s *sse) event(name string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.begin()
	if _, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", name, data); err != nil {
		return err
	}
	s.flush()
	return nil
}

func (s *sse) begin() {
	if s.open {
		return
	}
	s.w.Header().Set("Content-Type", "text/event-stream")
	s.w.Header().Set("Cache-Control", "no-store")
	s.w.WriteHeader(http.StatusOK)
	s.open = true
}

func (s *sse) flush() {
	if s.flusher != nil {
		s.flusher.Flush()
	}
}

// keepalive writes a comment every watchKeepalive until close.
func (s *sse) keepalive() {
	defer close(s.done)
	t := time.NewTicker(watchKeepalive)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			s.mu.Lock()
			_, err := fmt.Fprint(s.w, ": keepalive\n\n")
			if err == nil {
				s.flush()
			}
			s.mu.Unlock()
			if err != nil {
				return
			}
		}
	}
}

// close stops the keepalive before the handler returns, so nothing writes
// to the response after it.
func (s *sse) close() {
	close(s.stop)
	if s.alive {
		<-s.done
	}
}
