package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// eventHeartbeat is how often an idle stream sends a comment, so proxies
// keep it open.
const eventHeartbeat = 15 * time.Second

// ListRunEvents handles GET /v1/agent-runs/{id}/events: a run's timeline
// (ADR-20261222121500), as pages or, for Accept: text/event-stream, followed
// until the run ends.
func (h *Handler) ListRunEvents(w http.ResponseWriter, r *http.Request, acct state.Account) {
	after, p := eventCursor(r)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	limit, p := pageSize(r)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	stream := h.StartStream != nil && strings.Contains(r.Header.Get("Accept"), "text/event-stream")
	if stream {
		limit = api.AgentListPageMax
		allowed := api.AgentRunEventStreamsPerAccount[acct.Plan.PlanIndex()]
		if !h.eventStreams.acquire(acct.ID, allowed) {
			api.WriteProblem(w, api.ErrAgentRunEventStreams(acct.Plan, allowed))
			return
		}
		defer h.eventStreams.release(acct.ID)
	}
	page, err := h.runEvents(r.Context(), acct, r.PathValue("id"), after, limit)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.events", err))
		return
	}
	if !stream {
		w.Header().Set("Cache-Control", "no-store")
		httpkit.WriteJSON(w, http.StatusOK, page)
		return
	}
	//nolint:contextcheck // StartStream derives the stream's context from r.
	h.followRunEvents(w, r, acct, page, limit)
}

// followRunEvents sends page and every later event until the run ends, the
// client leaves, or the stream reaches its longest life. A read that fails
// midway ends the stream; the client continues from its last event ID.
func (h *Handler) followRunEvents(w http.ResponseWriter, r *http.Request, acct state.Account, page api.AgentRunEventList, limit int) {
	w, ctx, cancel := h.StartStream(w, r)
	defer cancel()
	ctx, stop := context.WithTimeout(ctx, api.AgentRunEventStreamMaxSec*time.Second)
	defer stop()
	poll := time.NewTicker(api.AgentRunEventStreamPollSec * time.Second)
	defer poll.Stop()
	sent := time.Now()
	for {
		for _, e := range page.Items {
			writeRunEvent(w, e.Seq, e.Type, e)
		}
		if page.Finished {
			writeRunEvent(w, page.NextAfter, "end", map[string]int64{"next_after": page.NextAfter, "dropped": page.Dropped})
			flush(w)
			return
		}
		if len(page.Items) > 0 {
			sent = time.Now()
			flush(w)
		} else if time.Since(sent) >= eventHeartbeat {
			_, _ = fmt.Fprint(w, ": heartbeat\n\n")
			sent = time.Now()
			flush(w)
		}
		if len(page.Items) < limit {
			select {
			case <-ctx.Done():
				return
			case <-poll.C:
			}
		}
		next, err := h.runEvents(ctx, acct, r.PathValue("id"), page.NextAfter, limit)
		if err != nil {
			if ctx.Err() == nil {
				h.Log.Warn("agents: follow run events", "run_id", r.PathValue("id"), "err", err)
			}
			return
		}
		page = next
	}
}

func (h *Handler) runEvents(ctx context.Context, acct state.Account, runID string, after int64, limit int) (api.AgentRunEventList, error) {
	events, err := h.Store.RunEvents(ctx, acct.ID, runID, after, limit)
	if err != nil {
		return api.AgentRunEventList{}, err
	}
	out := api.AgentRunEventList{Items: make([]api.AgentRunEvent, 0, len(events.Items)), NextAfter: after, Dropped: events.Dropped, ContentDropped: events.ContentDropped,
		Finished: events.Finished && len(events.Items) < limit}
	for _, e := range events.Items {
		out.Items = append(out.Items, api.AgentRunEvent{Seq: e.Seq, Type: e.Type, At: e.At, Data: e.Data, HasContent: e.HasContent})
		out.NextAfter = e.Seq
	}
	return out, nil
}

// GetRunEventContent serves GET /v1/agent-runs/{id}/events/{seq}/content: what
// one event read and wrote, for versions with record_content.
func (h *Handler) GetRunEventContent(w http.ResponseWriter, r *http.Request, acct state.Account) {
	seq, err := strconv.ParseInt(r.PathValue("seq"), 10, 64)
	if err != nil || seq < 1 {
		api.WriteProblem(w, api.ErrValidation("seq must be a positive integer"))
		return
	}
	c, err := h.Store.RunEventContent(r.Context(), acct.ID, r.PathValue("id"), seq)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.content", err))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusOK, api.AgentRunEventContent{Seq: seq, Type: c.Type, Input: c.Input, InputTruncated: c.InputTruncated,
		Output: c.Output, OutputTruncated: c.OutputTruncated, ExpiresAt: c.RecordedAt.AddDate(0, 0, api.AgentRunContentRetentionDays)})
}

// eventCursor is the seq to read after: the later of the after parameter and
// Last-Event-ID. A reconnecting EventSource repeats its URL, after included,
// and adds the header.
func eventCursor(r *http.Request) (int64, *api.Problem) {
	var after int64
	for _, raw := range []string{r.URL.Query().Get("after"), r.Header.Get("Last-Event-ID")} {
		if raw = strings.TrimSpace(raw); raw == "" {
			continue
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 {
			return 0, api.ErrValidation("after and Last-Event-ID must be a non-negative integer")
		}
		after = max(after, n)
	}
	return after, nil
}

func writeRunEvent(w http.ResponseWriter, seq int64, kind string, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", seq, kind, raw)
}

func flush(w http.ResponseWriter) {
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func usageJSON(t agentstore.RunTotals) *api.AgentRunUsage {
	return &api.AgentRunUsage{ModelSpendMillicents: t.ModelSpendMillicents, ModelBudgetMillicents: t.ModelBudgetMillicents,
		ModelCalls: t.ModelCalls, RefusedModelCalls: t.RefusedModelCalls, ToolCalls: t.ToolCalls, RefusedToolCalls: t.RefusedToolCalls,
		BootMS: t.BootMillis, PeakMemoryMB: t.PeakMemoryMB}
}

// streamCounter counts the timelines an account follows on this apid.
type streamCounter struct {
	mu   sync.Mutex
	open map[string]int
}

func (c *streamCounter) acquire(account string, limit int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.open[account] >= limit {
		return false
	}
	if c.open == nil {
		c.open = make(map[string]int)
	}
	c.open[account]++
	return true
}

func (c *streamCounter) release(account string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.open[account]--; c.open[account] <= 0 {
		delete(c.open, account)
	}
}
