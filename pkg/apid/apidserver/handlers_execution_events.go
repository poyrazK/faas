package apidserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// streamExecutionEvents handles GET /v1/executions/{id}/events. The event
// log is account-scoped and replayable by Last-Event-ID, so an agent can
// reconnect without a guest workspace or a long-lived VM.
func (s *server) streamExecutionEvents(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.requireExecutionEntitlement(w, acct) {
		return
	}
	if !s.requireExecutionAPI(w) {
		return
	}
	access, accessProblem := executionAccessForRequest(r)
	if accessProblem != nil {
		writeExecutionAccessError(w, accessProblem)
		return
	}
	eventStore, ok := s.store.(state.ExecutionEventStore)
	if !ok {
		api.WriteProblem(w, api.NewProblem(http.StatusNotImplemented, api.CodeNotImplemented,
			"Execution events unavailable", "this control-plane store does not support resumable execution events"))
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		s.notFound(w, "no such execution")
		return
	}
	row, err := s.store.ExecutionByID(r.Context(), acct.ID, id)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "no such execution")
			return
		}
		api.WriteProblem(w, api.ErrInternal("could not load execution"))
		return
	}
	if !requireExecutionOwnership(w, s, access, row) {
		return
	}
	after, problem := executionEventCursor(r)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	limitProblem, limit := api.ParseLimit(r.URL.Query().Get("limit"), 100, 1000, "execution events")
	if limitProblem != nil {
		api.WriteProblem(w, limitProblem)
		return
	}

	w, ctx, cancelStream := startSSEStream(w, r)
	defer cancelStream()
	flusher, _ := w.(http.Flusher)
	flush := func() {
		if flusher != nil {
			flusher.Flush()
		}
	}
	// The poll backs off while nothing happens: a fixed 100 ms ticker cost
	// about 20 CP queries a second per open stream for the whole life of an
	// execution (bug hunt 2026-10-28 O16/O21).
	interval := executionEventsPollMin
	poll := time.NewTimer(interval)
	defer poll.Stop()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	for {
		events, listErr := eventStore.ListExecutionEvents(ctx, acct.ID, id, after, limit) //nolint:contextcheck // ctx derives from r.Context() via reqbudget.WithStream
		if listErr != nil {
			writeExecutionSSEError(w, flush, "could not read execution events")
			return
		}
		for _, event := range events {
			writeExecutionSSEEvent(w, flush, event)
			after = event.Sequence
			if event.Type == state.ExecutionEventTerminal {
				return
			}
		}
		if row.Status.Terminal() && len(events) == 0 {
			return
		}
		interval = nextExecutionEventsPoll(interval, len(events) > 0)
		poll.Reset(interval)
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
			// The execution row decides the end only when no event did.
			if len(events) > 0 {
				continue
			}
			fresh, readErr := s.store.ExecutionByID(ctx, acct.ID, id) //nolint:contextcheck // ctx derives from r.Context() via reqbudget.WithStream
			if readErr == nil {
				row = fresh
			}
		case <-heartbeat.C:
			_, _ = fmt.Fprint(w, ":\n\n")
			flush()
		}
	}
}

const (
	executionEventsPollMin = 100 * time.Millisecond
	executionEventsPollMax = 2 * time.Second
)

// nextExecutionEventsPoll returns the next poll delay: the minimum after a
// poll that found events, otherwise double the last, up to the maximum.
func nextExecutionEventsPoll(last time.Duration, found bool) time.Duration {
	if found {
		return executionEventsPollMin
	}
	return min(2*last, executionEventsPollMax)
}

func executionEventCursor(r *http.Request) (int64, *api.Problem) {
	raw := strings.TrimSpace(r.URL.Query().Get("after"))
	if raw == "" {
		raw = strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	}
	if raw == "" {
		return 0, nil
	}
	cursor, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || cursor < 0 {
		return 0, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad execution event cursor", "after and Last-Event-ID must be a non-negative integer")
	}
	return cursor, nil
}

func writeExecutionSSEEvent(w http.ResponseWriter, flush func(), event state.ExecutionEvent) {
	_, _ = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", event.Sequence, event.Type, event.Payload)
	flush()
}

func writeExecutionSSEError(w http.ResponseWriter, flush func(), message string) {
	payload, _ := json.Marshal(struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}{Code: "execution_events_unavailable", Message: message})
	_, _ = fmt.Fprintf(w, "event: error\ndata: %s\n\n", payload)
	flush()
}
