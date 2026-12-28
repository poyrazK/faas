package agents

// ADR-20261218143724 slice 5c-2: streaming from outside A2A agents. After a
// task is sent, or an answer to its question, to an agent whose card offers
// streaming, apid follows the task over SubscribeToTask. Each event that
// changes the task's state refreshes it at once with GetTask, the same path
// polling takes, so the stream only makes updates prompt; polling still
// covers a stream that ends, fails or never starts.
import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// a2aStreamSet is the outbound tasks this apid follows.
type a2aStreamSet struct {
	mu     sync.Mutex
	active map[string]struct{}
	wg     sync.WaitGroup
}

func (s *a2aStreamSet) claim(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil {
		s.active = map[string]struct{}{}
	}
	if _, ok := s.active[id]; ok || len(s.active) >= api.AgentA2AOutboundStreams {
		return false
	}
	s.active[id] = struct{}{}
	return true
}

func (s *a2aStreamSet) release(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.active, id)
}

// WaitA2AStreams waits for the outbound streams this handler follows
// (tests).
func (h *Handler) WaitA2AStreams() { h.a2aStreams.wg.Wait() }

// a2aStreamClient has no overall timeout: the stream's context bounds it.
func (h *Handler) a2aStreamClient() *http.Client {
	c := *h.a2aClient()
	c.Timeout = 0
	return &c
}

// followA2AStream starts following an open outbound task, when its outside
// agent streams and this apid has room.
func (h *Handler) followA2AStream(ctx context.Context, remote agentstore.A2ARemoteSecret, r agentstore.Handoff) {
	if !remote.Streaming || r.Recipient.CallID == "" || !h.a2aStreams.claim(r.ID) {
		return
	}
	// The stream outlives the delivery attempt that starts it.
	if worker, ok := ctx.Value(a2aWorkerKey{}).(context.Context); ok {
		ctx = worker //nolint:contextcheck // the stream runs for the worker, not for the attempt
	}
	h.a2aStreams.wg.Add(1)
	go func() {
		defer h.a2aStreams.wg.Done()
		defer h.a2aStreams.release(r.ID)
		ctx, cancel := context.WithTimeout(ctx, api.AgentA2AOutboundStreamSeconds*time.Second)
		defer cancel()
		if err := h.streamA2AOutbound(ctx, remote, r); err != nil && ctx.Err() == nil {
			h.warn("outside a2a stream", "handoff", r.ID, "err", err)
		}
	}()
}

func (h *Handler) streamA2AOutbound(ctx context.Context, remote agentstore.A2ARemoteSecret, r agentstore.Handoff) error {
	req, err := h.a2aRequest(ctx, remote, "SubscribeToTask", map[string]any{"id": r.Recipient.CallID}, "text/event-stream")
	if err != nil {
		return err
	}
	resp, err := h.a2aStreamClient().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		return nil // polling follows it
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64<<10), api.AgentA2AResponseMaxBytes)
	var data strings.Builder
	last := r.RemoteState
	for sc.Scan() {
		line := sc.Text()
		if v, ok := strings.CutPrefix(line, "data:"); ok {
			data.WriteString(strings.TrimPrefix(v, " "))
			continue
		}
		if line != "" || data.Len() == 0 {
			continue
		}
		state, stop := a2aStreamState([]byte(data.String()))
		data.Reset()
		if stop {
			return nil
		}
		if state == "" || state == last {
			continue
		}
		last = state
		if done, err := h.refreshA2AOutbound(ctx, r); done || err != nil {
			return err
		}
	}
	return sc.Err()
}

// a2aStreamState reads one stream event: the task state it reports, or stop
// for an error answer.
func a2aStreamState(raw []byte) (string, bool) {
	var ev struct {
		Result *struct {
			Task         *a2aTask `json:"task"`
			StatusUpdate *struct {
				Status a2aStatus `json:"status"`
			} `json:"statusUpdate"`
		} `json:"result"`
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &ev) != nil || len(ev.Error) > 0 || ev.Result == nil {
		return "", len(ev.Error) > 0
	}
	switch {
	case ev.Result.StatusUpdate != nil:
		return ev.Result.StatusUpdate.Status.State, false
	case ev.Result.Task != nil:
		return ev.Result.Task.Status.State, false
	}
	return "", false
}

// refreshA2AOutbound reads the outside task now and applies it, as a poll
// would. done is true once the handoff or the outside task ended.
func (h *Handler) refreshA2AOutbound(ctx context.Context, r agentstore.Handoff) (bool, error) {
	store, ok := h.Store.(a2aOutboundStore)
	hs := h.handoffStore()
	if !ok || hs == nil {
		return true, nil
	}
	cur, err := hs.Handoff(ctx, r.Sender.EventOwner, r.ID, h.now())
	if errors.Is(err, agentstore.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if cur.State != agentstore.HandoffAccepted || !cur.FinishedAt.IsZero() || cur.Recipient.CallID == "" {
		return true, nil
	}
	remote, err := store.A2ARemoteForTask(ctx, cur.Remote)
	if err != nil {
		return false, err
	}
	var t a2aTask
	err = h.a2aCall(ctx, remote, "GetTask", map[string]any{"id": cur.Recipient.CallID}, &t)
	reason, gone := a2aTaskGone(err)
	switch {
	case gone:
		return true, h.declineA2AOutbound(ctx, store, cur, cur.Recipient.CallID, cur.RemoteState, reason)
	case err != nil:
		return false, err
	case t.ID != cur.Recipient.CallID:
		return true, nil
	}
	return a2aRemoteEnded(t.Status.State), h.applyA2ARemoteTask(ctx, store, cur, t)
}
