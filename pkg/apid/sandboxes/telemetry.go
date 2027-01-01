package sandboxes

// OpenTelemetry destinations (ADR-20261226103000 §1): where an account's
// sandbox metrics and lifecycle events are sent. apid seals the headers to
// the alerting domain, bound to the destination's id; only meterd opens
// them, to deliver.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"

	"github.com/google/uuid"
	"golang.org/x/net/http/httpguts"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// TelemetryStore keeps accounts' telemetry destinations; *agentstore.Store
// implements it.
type TelemetryStore interface {
	CreateSandboxTelemetryDestination(ctx context.Context, d agentstore.NewSandboxTelemetryDestination) (agentstore.SandboxTelemetryDestination, error)
	SandboxTelemetryDestinations(ctx context.Context, accountID string) ([]agentstore.SandboxTelemetryDestination, error)
	UpdateSandboxTelemetryDestination(ctx context.Context, accountID, name string, u agentstore.SandboxTelemetryUpdate) (agentstore.SandboxTelemetryDestination, error)
	DeleteSandboxTelemetryDestination(ctx context.Context, accountID, name string) error
}

// telemetryReservedHeaders are the request's own: a destination cannot set
// them.
var telemetryReservedHeaders = []string{"Connection", "Content-Encoding", "Content-Length", "Content-Type", "Expect", "Host",
	"Keep-Alive", "Proxy-Authorization", "Proxy-Connection", "Te", "Trailer", "Transfer-Encoding", "Upgrade", "User-Agent"}

func telemetryProblem(err error, name string) *api.Problem {
	switch {
	case errors.Is(err, agentstore.ErrNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeSandboxTelemetryNotFound, "Telemetry destination not found",
			fmt.Sprintf("the account has no sandbox telemetry destination named %q; list them with GET /v1/sandbox-telemetry", name))
	case errors.Is(err, agentstore.ErrSandboxTelemetryExists):
		return api.NewProblem(http.StatusConflict, api.CodeSandboxTelemetryExists, "Telemetry destination exists",
			fmt.Sprintf("the account has a sandbox telemetry destination named %q; change it with PATCH, or use another name", name))
	case errors.Is(err, agentstore.ErrSandboxTelemetryHeadersNeeded):
		return api.ErrValidation("a new endpoint needs its headers again: send headers with it, or {} for none")
	}
	return nil
}

func (h *Handler) writeTelemetryError(w http.ResponseWriter, acct state.Account, op, name string, err error) {
	if prob := telemetryProblem(err, name); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	api.WriteProblem(w, h.problem(acct, op, err))
}

// telemetry answers the destination store, or writes why there is none. With
// the switch off, or on a plan without export, an account can still list,
// disable and delete what it has: meterd goes on sending until it does.
func (h *Handler) telemetry(w http.ResponseWriter, acct state.Account, write bool) (TelemetryStore, bool) {
	if !h.configured(w) {
		return nil, false
	}
	store, ok := h.Store.(TelemetryStore)
	switch {
	case !ok:
		api.WriteProblem(w, api.ErrCapacity("sandbox telemetry is unavailable on this control-plane host"))
	case write && !h.Telemetry:
		api.WriteProblem(w, api.ErrSandboxUnsupported("telemetry export", "sandbox telemetry export is not on for this control plane yet"))
	case write && api.SandboxTelemetryDestinationsMax[acct.Plan.PlanIndex()] == 0:
		api.WriteProblem(w, api.ErrAgentLimit(acct.Plan, "SandboxTelemetryDestinationsMax", 0, 1))
	default:
		return store, true
	}
	return nil, false
}

// ListTelemetry handles GET /v1/sandbox-telemetry.
func (h *Handler) ListTelemetry(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.telemetry(w, acct, false)
	if !ok {
		return
	}
	ds, err := store.SandboxTelemetryDestinations(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.telemetry.list", err))
		return
	}
	out := api.SandboxTelemetryList{Destinations: make([]api.SandboxTelemetryDestination, 0, len(ds))}
	for _, d := range ds {
		out.Destinations = append(out.Destinations, telemetryView(d))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// CreateTelemetry handles POST /v1/sandbox-telemetry.
func (h *Handler) CreateTelemetry(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.telemetry(w, acct, true)
	if !ok {
		return
	}
	var body api.CreateSandboxTelemetryRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	if len(body.Signals) == 0 {
		body.Signals = []string{api.SandboxTelemetryMetrics, api.SandboxTelemetryLogs}
	}
	if !api.ValidSandboxEgressProxyName(body.Name) {
		api.WriteProblem(w, api.ErrValidation("name must be 1-63 lowercase letters, digits and dashes, starting with a letter or digit"))
		return
	}
	if prob := h.validTelemetry(r.Context(), &body.Endpoint, body.Signals); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	id := uuid.NewString()
	names, sealed, prob := h.sealTelemetryHeaders(id, body.Headers)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	d, err := store.CreateSandboxTelemetryDestination(r.Context(), agentstore.NewSandboxTelemetryDestination{ID: id, AccountID: acct.ID,
		Name: body.Name, Endpoint: body.Endpoint, HeaderNames: names, HeadersSealed: sealed, Signals: body.Signals,
		Max: api.SandboxTelemetryDestinationsMax[acct.Plan.PlanIndex()]})
	if err != nil {
		h.writeTelemetryError(w, acct, "sandbox.telemetry.create", body.Name, err)
		return
	}
	h.auditTelemetry(r.Context(), "sandbox.telemetry.created", acct, d)
	httpkit.WriteJSON(w, http.StatusCreated, telemetryView(d))
}

// UpdateTelemetry handles PATCH /v1/sandbox-telemetry/{name}.
func (h *Handler) UpdateTelemetry(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var body api.UpdateSandboxTelemetryRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	disables := body.Enabled != nil && !*body.Enabled && body.Endpoint == nil && body.Headers == nil && body.Signals == nil
	store, ok := h.telemetry(w, acct, !disables)
	if !ok {
		return
	}
	name := r.PathValue("name")
	if body.Signals != nil && len(body.Signals) == 0 {
		api.WriteProblem(w, api.ErrValidation("signals needs metrics, logs or both; disable the destination to send nothing"))
		return
	}
	if prob := h.validTelemetry(r.Context(), body.Endpoint, body.Signals); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	u := agentstore.SandboxTelemetryUpdate{Endpoint: body.Endpoint, Enabled: body.Enabled, Signals: body.Signals}
	if prob := h.telemetryHeaderUpdate(r.Context(), store, acct, name, body, &u); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	d, err := store.UpdateSandboxTelemetryDestination(r.Context(), acct.ID, name, u)
	if err != nil {
		h.writeTelemetryError(w, acct, "sandbox.telemetry.update", name, err)
		return
	}
	h.auditTelemetry(r.Context(), "sandbox.telemetry.updated", acct, d)
	httpkit.WriteJSON(w, http.StatusOK, telemetryView(d))
}

// telemetryHeaderUpdate seals replaced headers to the destination, which the
// update then names by id: another of that name could not open them. The store
// refuses a new endpoint that would keep the stored headers.
func (h *Handler) telemetryHeaderUpdate(ctx context.Context, store TelemetryStore, acct state.Account, name string,
	body api.UpdateSandboxTelemetryRequest, u *agentstore.SandboxTelemetryUpdate) *api.Problem {
	if body.Headers == nil {
		return nil
	}
	ds, err := store.SandboxTelemetryDestinations(ctx, acct.ID)
	if err != nil {
		return h.problem(acct, "sandbox.telemetry.update", err)
	}
	i := slices.IndexFunc(ds, func(d agentstore.SandboxTelemetryDestination) bool { return d.Name == name })
	if i < 0 {
		return telemetryProblem(agentstore.ErrNotFound, name)
	}
	names, sealed, prob := h.sealTelemetryHeaders(ds[i].ID, *body.Headers)
	u.ID, u.SetHeaders, u.HeaderNames, u.HeadersSealed = ds[i].ID, true, names, sealed
	return prob
}

// DeleteTelemetry handles DELETE /v1/sandbox-telemetry/{name}.
func (h *Handler) DeleteTelemetry(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.telemetry(w, acct, false)
	if !ok {
		return
	}
	name := r.PathValue("name")
	if err := store.DeleteSandboxTelemetryDestination(r.Context(), acct.ID, name); err != nil {
		h.writeTelemetryError(w, acct, "sandbox.telemetry.delete", name, err)
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.telemetry.deleted", acct.ID, map[string]any{"name": name})
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) auditTelemetry(ctx context.Context, event string, acct state.Account, d agentstore.SandboxTelemetryDestination) {
	if h.Audit == nil {
		return
	}
	host := ""
	if u, err := url.Parse(d.Endpoint); err == nil {
		host = u.Host
	}
	h.Audit(ctx, event, acct.ID, map[string]any{"name": d.Name, "host": host, "signals": d.Signals, "enabled": d.Enabled})
}

// validTelemetry checks an endpoint, when given, and signals, when given. It
// writes the endpoint's scheme in lower case, as the table wants it.
func (h *Handler) validTelemetry(ctx context.Context, endpoint *string, signals []string) *api.Problem {
	for i, s := range signals {
		if s != api.SandboxTelemetryMetrics && s != api.SandboxTelemetryLogs || slices.Contains(signals[:i], s) {
			return api.ErrValidation("signals takes metrics and logs, each once")
		}
	}
	if endpoint == nil {
		return nil
	}
	u, err := url.Parse(*endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || len(*endpoint) > 2048 {
		return api.ErrValidation("endpoint must be the https base URL of an OTLP/HTTP receiver, such as https://otel.example.com")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return api.ErrValidation("endpoint takes no user, query or fragment; send credentials in headers")
	}
	*endpoint = "https" + (*endpoint)[len("https"):]
	if h.CheckTelemetryEgress != nil {
		return h.CheckTelemetryEgress(ctx, *endpoint)
	}
	return nil
}

// sealTelemetryHeaders checks and seals a destination's headers; none seal
// to nothing.
func (h *Handler) sealTelemetryHeaders(id string, headers map[string]string) ([]string, []byte, *api.Problem) {
	if len(headers) == 0 {
		return nil, nil, nil
	}
	if len(headers) > api.SandboxTelemetryHeadersMax {
		return nil, nil, api.ErrValidation(fmt.Sprintf("a destination takes at most %d headers", api.SandboxTelemetryHeadersMax))
	}
	canonical := make(map[string]string, len(headers))
	names := make([]string, 0, len(headers))
	for name, value := range headers {
		key := http.CanonicalHeaderKey(name)
		_, twice := canonical[key]
		switch {
		case !httpguts.ValidHeaderFieldName(name) || value == "" || !httpguts.ValidHeaderFieldValue(value):
			return nil, nil, api.ErrValidation("headers must be HTTP header names with non-empty values")
		case slices.Contains(telemetryReservedHeaders, key):
			return nil, nil, api.ErrValidation(fmt.Sprintf("header %s is set by the export itself", key))
		case twice:
			return nil, nil, api.ErrValidation(fmt.Sprintf("header %s is given twice", key))
		}
		canonical[key] = value
		names = append(names, key)
	}
	sort.Strings(names)
	raw, err := json.Marshal(canonical)
	if err != nil || len(raw) > api.SandboxTelemetryHeadersMaxBytes {
		return nil, nil, api.ErrValidation(fmt.Sprintf("headers take at most %d bytes in all", api.SandboxTelemetryHeadersMaxBytes))
	}
	if h.SealTelemetryHeaders == nil {
		return nil, nil, api.ErrCapacity("telemetry headers cannot be sealed on this control-plane host")
	}
	sealed, err := h.SealTelemetryHeaders(api.SandboxTelemetryNamespace(id), raw)
	if err != nil {
		return nil, nil, api.ErrCapacity("telemetry headers cannot be sealed on this control-plane host")
	}
	return names, sealed, nil
}

func telemetryView(d agentstore.SandboxTelemetryDestination) api.SandboxTelemetryDestination {
	return api.SandboxTelemetryDestination{Name: d.Name, Endpoint: d.Endpoint, HeaderNames: d.HeaderNames, Signals: d.Signals, Enabled: d.Enabled,
		DroppedTotal: d.DroppedTotal, FailingSince: d.FailingSince, LastSuccessAt: d.LastSuccessAt, LastError: d.LastError, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt}
}
