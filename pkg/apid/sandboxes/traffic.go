package sandboxes

// adr: 20261228185458 §4 — an account reads what its sandbox sessions
// connected to and what they were refused.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// TrafficStore reads sessions' traffic logs; *agentstore.Store implements
// it.
type TrafficStore interface {
	SandboxTraffic(ctx context.Context, accountID, id string, after *agentstore.SandboxTrafficCursor, limit int) ([]agentstore.SandboxTrafficGroup, error)
	SandboxDestinations(ctx context.Context, accountID, id string, limit int) ([]agentstore.SandboxDestination, error)
	SandboxTrafficRefusals(ctx context.Context, accountID, id string, before int64, limit int) ([]agentstore.SandboxTrafficRefusal, error)
}

// trafficSession is the store and the account's session of a traffic read.
func (h *Handler) trafficSession(w http.ResponseWriter, r *http.Request, acct state.Account) (TrafficStore, agentstore.Sandbox, bool) {
	if !h.configured(w) {
		return nil, agentstore.Sandbox{}, false
	}
	store, ok := h.Store.(TrafficStore)
	if !ok || !h.TrafficLog {
		api.WriteProblem(w, api.ErrSandboxUnsupported("traffic", "the traffic log is not on for this control plane yet"))
		return nil, agentstore.Sandbox{}, false
	}
	sb, err := h.Store.Sandbox(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.traffic", err))
		return nil, agentstore.Sandbox{}, false
	}
	return store, sb, true
}

// GetTraffic handles GET /v1/sandboxes/{id}/traffic.
func (h *Handler) GetTraffic(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, sb, ok := h.trafficSession(w, r, acct)
	if !ok {
		return
	}
	limit, prob := trafficLimit(r.URL.Query())
	var after *agentstore.SandboxTrafficCursor
	if prob == nil {
		after, prob = decodeTrafficCursor(r.URL.Query().Get("cursor"))
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	rows, err := store.SandboxTraffic(r.Context(), acct.ID, sb.ID, after, limit+1)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.traffic", err))
		return
	}
	out := api.SandboxTraffic{SandboxID: sb.ID, RetentionDays: api.SandboxTrafficRetentionDays[acct.Plan.PlanIndex()],
		Traffic: make([]api.SandboxTrafficEntry, 0, min(len(rows), limit))}
	if len(rows) > limit {
		rows = rows[:limit]
		out.NextCursor = encodeTrafficCursor(rows[limit-1])
	}
	refuses := reportedRefuses(sb)
	for _, g := range rows {
		out.Traffic = append(out.Traffic, api.SandboxTrafficEntry{Minute: g.Minute.UTC(), Host: g.Host, Port: g.Port, Protocol: g.Protocol,
			Result: g.Result, Connections: g.Connections, BytesUp: g.BytesUp, BytesDown: g.BytesDown, Addresses: g.Addresses,
			WouldRefuse: g.Result == api.SandboxTrafficAllowed && refuses(g.Host, g.Port, g.Protocol, g.Addresses)})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetTrafficRefusals handles GET /v1/sandboxes/{id}/traffic/refusals.
func (h *Handler) GetTrafficRefusals(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, sb, ok := h.trafficSession(w, r, acct)
	if !ok {
		return
	}
	limit, prob := trafficLimit(r.URL.Query())
	var before int64
	if raw := r.URL.Query().Get("cursor"); prob == nil && raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 1 {
			prob = errTrafficCursor()
		}
		before = n
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	rows, err := store.SandboxTrafficRefusals(r.Context(), acct.ID, sb.ID, before, limit+1)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.traffic.refusals", err))
		return
	}
	out := api.SandboxTrafficRefusals{SandboxID: sb.ID, RetentionDays: api.SandboxTrafficRetentionDays[acct.Plan.PlanIndex()],
		Refusals: make([]api.SandboxTrafficRefusal, 0, min(len(rows), limit))}
	if len(rows) > limit {
		rows = rows[:limit]
		out.NextCursor = strconv.FormatInt(rows[limit-1].ID, 10)
	}
	for _, e := range rows {
		out.Refusals = append(out.Refusals, api.SandboxTrafficRefusal{At: e.At.UTC(), Host: e.Host, Port: e.Port, Protocol: e.Protocol, Reason: e.Reason})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func trafficLimit(v url.Values) (int, *api.Problem) {
	raw := v.Get("limit")
	if raw == "" {
		return api.SandboxTrafficPageDefault, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > api.SandboxTrafficPageMax {
		return 0, api.ErrValidation(fmt.Sprintf("limit must be 1 to %d", api.SandboxTrafficPageMax))
	}
	return n, nil
}

func errTrafficCursor() *api.Problem {
	return api.ErrValidation("cursor must be the next_cursor of the page before")
}

func encodeTrafficCursor(g agentstore.SandboxTrafficGroup) string {
	b, _ := json.Marshal(agentstore.SandboxTrafficCursor{Minute: g.Minute.UTC(), Host: g.Host, Port: g.Port, Protocol: g.Protocol, Result: g.Result})
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeTrafficCursor(raw string) (*agentstore.SandboxTrafficCursor, *api.Problem) {
	if raw == "" {
		return nil, nil
	}
	var c agentstore.SandboxTrafficCursor
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || json.Unmarshal(b, &c) != nil || c.Minute.IsZero() || c.Port < 0 || c.Port > 65535 {
		return nil, errTrafficCursor()
	}
	return &c, nil
}
