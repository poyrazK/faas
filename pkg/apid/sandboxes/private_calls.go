package sandboxes

// adr: 20270101075000 — an account reads its sandbox sessions' private calls,
// and an app's readers those between it and sessions.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// PrivateCallStore reads the history of private calls; *agentstore.Store
// implements it.
type PrivateCallStore interface {
	SandboxPrivateCalls(ctx context.Context, accountID, id string, after *agentstore.SandboxPrivateCallCursor, limit int) ([]agentstore.SandboxPrivateCallGroup, error)
	SandboxPrivateRefusals(ctx context.Context, accountID, id string, before int64, limit int) ([]agentstore.SandboxPrivateRefusal, error)
	AppSandboxCalls(ctx context.Context, appID string, after *agentstore.SandboxPrivateCallCursor, limit int) ([]agentstore.SandboxPrivateCallGroup, error)
	AppSandboxRefusals(ctx context.Context, appID string, before int64, limit int) ([]agentstore.SandboxPrivateRefusal, error)
}

// privateCallStore is the history, or a problem written while the traffic log
// is off: both open together.
func (h *Handler) privateCallStore(w http.ResponseWriter) (PrivateCallStore, bool) {
	if !h.configured(w) {
		return nil, false
	}
	store, ok := h.Store.(PrivateCallStore)
	if !ok || !h.TrafficLog {
		api.WriteProblem(w, api.ErrSandboxUnsupported("private-calls", "the traffic log is not on for this control plane yet"))
		return nil, false
	}
	return store, true
}

func (h *Handler) privateCallSession(w http.ResponseWriter, r *http.Request, acct state.Account) (PrivateCallStore, agentstore.Sandbox, bool) {
	store, ok := h.privateCallStore(w)
	if !ok {
		return nil, agentstore.Sandbox{}, false
	}
	sb, err := h.Store.Sandbox(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.private-calls", err))
		return nil, agentstore.Sandbox{}, false
	}
	return store, sb, true
}

// GetPrivateCalls handles GET /v1/sandboxes/{id}/private-calls.
func (h *Handler) GetPrivateCalls(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, sb, ok := h.privateCallSession(w, r, acct)
	if !ok {
		return
	}
	limit, after, prob := privateCallPage(r.URL.Query())
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	rows, err := store.SandboxPrivateCalls(r.Context(), acct.ID, sb.ID, after, limit+1)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.private-calls", err))
		return
	}
	out := api.SandboxPrivateCalls{SandboxID: sb.ID, RetentionDays: api.SandboxTrafficRetentionDays[acct.Plan.PlanIndex()],
		Calls: make([]api.SandboxPrivateCall, 0, min(len(rows), limit))}
	if len(rows) > limit {
		rows = rows[:limit]
		out.NextCursor = encodePrivateCallCursor(rows[limit-1])
	}
	for _, g := range rows {
		out.Calls = append(out.Calls, api.SandboxPrivateCall{Minute: g.Minute.UTC(), SandboxPrivatePeer: privatePeer(g.SandboxPrivateParty),
			SandboxPrivateCallTotals: privateCallTotals(g)})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetPrivateRefusals handles GET /v1/sandboxes/{id}/private-calls/refusals.
func (h *Handler) GetPrivateRefusals(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, sb, ok := h.privateCallSession(w, r, acct)
	if !ok {
		return
	}
	limit, before, prob := refusalPage(r.URL.Query())
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	rows, err := store.SandboxPrivateRefusals(r.Context(), acct.ID, sb.ID, before, limit+1)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.private-calls.refusals", err))
		return
	}
	out := api.SandboxPrivateRefusals{SandboxID: sb.ID, RetentionDays: api.SandboxTrafficRetentionDays[acct.Plan.PlanIndex()],
		Refusals: make([]api.SandboxPrivateRefusal, 0, min(len(rows), limit))}
	if len(rows) > limit {
		rows = rows[:limit]
		out.NextCursor = strconv.FormatInt(rows[limit-1].ID, 10)
	}
	for _, e := range rows {
		out.Refusals = append(out.Refusals, api.SandboxPrivateRefusal{At: e.At.UTC(), SandboxPrivatePeer: privatePeer(e.SandboxPrivateParty),
			Reason: e.Reason, Attempts: e.Attempts})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetAppCalls handles GET /v1/apps/{slug}/sandbox-calls for an app the account
// may read.
func (h *Handler) GetAppCalls(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	store, ok := h.privateCallStore(w)
	if !ok {
		return
	}
	limit, after, prob := privateCallPage(r.URL.Query())
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	rows, err := store.AppSandboxCalls(r.Context(), app.ID, after, limit+1)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "app.sandbox-calls", err))
		return
	}
	out := api.AppSandboxCalls{App: app.Slug, Calls: make([]api.AppSandboxCall, 0, min(len(rows), limit))}
	if len(rows) > limit {
		rows = rows[:limit]
		out.NextCursor = encodePrivateCallCursor(rows[limit-1])
	}
	for _, g := range rows {
		totals := privateCallTotals(g)
		totals.BytesUp, totals.BytesDown = totals.BytesDown, totals.BytesUp
		out.Calls = append(out.Calls, api.AppSandboxCall{Minute: g.Minute.UTC(), AppSandboxPeer: appSandboxPeer(g.SandboxPrivateParty), SandboxPrivateCallTotals: totals})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetAppRefusals handles GET /v1/apps/{slug}/sandbox-calls/refusals for an app
// the account may read.
func (h *Handler) GetAppRefusals(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	store, ok := h.privateCallStore(w)
	if !ok {
		return
	}
	limit, before, prob := refusalPage(r.URL.Query())
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	rows, err := store.AppSandboxRefusals(r.Context(), app.ID, before, limit+1)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "app.sandbox-calls.refusals", err))
		return
	}
	out := api.AppSandboxRefusals{App: app.Slug, Refusals: make([]api.AppSandboxRefusal, 0, min(len(rows), limit))}
	if len(rows) > limit {
		rows = rows[:limit]
		out.NextCursor = strconv.FormatInt(rows[limit-1].ID, 10)
	}
	for _, e := range rows {
		out.Refusals = append(out.Refusals, api.AppSandboxRefusal{At: e.At.UTC(), AppSandboxPeer: appSandboxPeer(e.SandboxPrivateParty),
			Reason: e.Reason, Attempts: e.Attempts})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func privatePeer(p agentstore.SandboxPrivateParty) api.SandboxPrivatePeer {
	return api.SandboxPrivatePeer{Direction: p.Direction, Kind: p.Kind, Peer: p.Peer, PeerID: p.PeerID,
		Environment: api.SandboxPrivateEnvironmentName(p.Environment), Port: p.Port}
}

// appSandboxPeer is a session's side of a call turned to the app's.
func appSandboxPeer(p agentstore.SandboxPrivateParty) api.AppSandboxPeer {
	direction := api.SandboxPrivateIn
	if p.Direction == api.SandboxPrivateIn {
		direction = api.SandboxPrivateOut
	}
	return api.AppSandboxPeer{Direction: direction, SandboxID: p.SandboxID, Environment: api.SandboxPrivateEnvironmentName(p.Environment), Port: p.Port}
}

func privateCallTotals(g agentstore.SandboxPrivateCallGroup) api.SandboxPrivateCallTotals {
	return api.SandboxPrivateCallTotals{Result: g.Result, Calls: g.Calls, Responses2xx: g.Responses2xx, Responses3xx: g.Responses3xx,
		Responses4xx: g.Responses4xx, Responses5xx: g.Responses5xx, BytesUp: g.BytesUp, BytesDown: g.BytesDown}
}

// privateCallPage reads the limit and the cursor of a page of calls.
func privateCallPage(v url.Values) (int, *agentstore.SandboxPrivateCallCursor, *api.Problem) {
	limit, prob := trafficLimit(v)
	raw := v.Get("cursor")
	if prob != nil || raw == "" {
		return limit, nil, prob
	}
	var c agentstore.SandboxPrivateCallCursor
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || json.Unmarshal(b, &c) != nil || c.Minute.IsZero() || c.ID < 1 {
		return 0, nil, errTrafficCursor()
	}
	return limit, &c, nil
}

func encodePrivateCallCursor(g agentstore.SandboxPrivateCallGroup) string {
	b, _ := json.Marshal(agentstore.SandboxPrivateCallCursor{Minute: g.Minute.UTC().Truncate(time.Minute), ID: g.ID})
	return base64.RawURLEncoding.EncodeToString(b)
}

// refusalPage reads the limit and the cursor of a page of refusals.
func refusalPage(v url.Values) (limit int, before int64, prob *api.Problem) {
	limit, prob = trafficLimit(v)
	raw := v.Get("cursor")
	if prob != nil || raw == "" {
		return limit, 0, prob
	}
	before, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || before < 1 {
		return 0, 0, errTrafficCursor()
	}
	return limit, before, nil
}
