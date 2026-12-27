package agenttelemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/net/http/httpguts"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const requestMaxBytes = 16 << 10

var (
	nameShape        = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	secretGroupShape = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?$`)
	// credentialHeader finds plain headers that look like a credential. They
	// would be stored and shown in the clear.
	credentialHeader = regexp.MustCompile(`(?i)authorization|cookie|token|secret|password|(api|app|access|license)-?key|honeycomb-team`)
	// reservedHeaders are the request's own.
	reservedHeaders = []string{"Connection", "Content-Encoding", "Content-Length", "Content-Type", "Expect", "Host", "Keep-Alive",
		"Proxy-Connection", "Te", "Trailer", "Transfer-Encoding", "Upgrade", "User-Agent"}
)

// Store keeps accounts' destinations; *agentstore.Store implements it.
type Store interface {
	CreateTraceDestination(ctx context.Context, d agentstore.NewTraceDestination) (agentstore.TraceDestination, error)
	TraceDestinations(ctx context.Context, accountID string) ([]agentstore.TraceDestination, error)
	UpdateTraceDestination(ctx context.Context, accountID, name string, u agentstore.TraceDestinationUpdate) (agentstore.TraceDestination, error)
	DeleteTraceDestination(ctx context.Context, accountID, name string) error
}

// Handler serves /v1/agent-telemetry.
type Handler struct {
	Store Store
	// Enabled is the rollout switch, FAAS_AGENT_TELEMETRY.
	Enabled     bool
	OpenSecret  OpenSecret
	CheckEgress func(ctx context.Context, rawURL string) *api.Problem
	Audit       func(ctx context.Context, action, accountID string, fields map[string]any)
	// Failed logs an unexpected error and returns its problem.
	Failed func(ctx context.Context, operation string, err error) *api.Problem
}

func (h *Handler) ready(w http.ResponseWriter, acct state.Account, write bool) bool {
	switch {
	case !h.Enabled:
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "agent telemetry export is not available yet"))
	case h.Store == nil:
		api.WriteProblem(w, api.ErrCapacity("agent telemetry is unavailable on this control-plane host"))
	// A plan without export can still list and delete what it has.
	case write && api.AgentTelemetryDestinationsMax[acct.Plan.PlanIndex()] == 0:
		api.WriteProblem(w, api.ErrAgentLimit(acct.Plan, "AgentTelemetryDestinationsMax", 0, 1))
	default:
		return true
	}
	return false
}

// List handles GET /v1/agent-telemetry.
func (h *Handler) List(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.ready(w, acct, false) {
		return
	}
	ds, err := h.Store.TraceDestinations(r.Context(), acct.ID)
	if err != nil {
		h.fail(w, r, acct, "agent_telemetry.list", "", err)
		return
	}
	out := api.AgentTelemetryList{Destinations: make([]api.AgentTelemetryDestination, 0, len(ds))}
	for _, d := range ds {
		out.Destinations = append(out.Destinations, view(d))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// Create handles POST /v1/agent-telemetry.
func (h *Handler) Create(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.ready(w, acct, true) {
		return
	}
	var req api.CreateAgentTelemetryRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, requestMaxBytes) {
		return
	}
	d, prob := h.newDestination(r.Context(), req)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	d.ID, d.AccountID, d.Max = uuid.NewString(), acct.ID, api.AgentTelemetryDestinationsMax[acct.Plan.PlanIndex()]
	if d.Auth != api.AgentTelemetryAuthNone {
		if prob := h.checkSecret(r.Context(), acct.ID, d.SecretGroup, d.SecretKey, d.ID); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	}
	created, err := h.Store.CreateTraceDestination(r.Context(), d)
	if err != nil {
		h.fail(w, r, acct, "agent_telemetry.create", req.Name, err)
		return
	}
	h.audit(r.Context(), "agent.telemetry.created", acct, created)
	httpkit.WriteJSON(w, http.StatusCreated, view(created))
}

// newDestination checks a request and fills in its preset.
func (h *Handler) newDestination(ctx context.Context, req api.CreateAgentTelemetryRequest) (agentstore.NewTraceDestination, *api.Problem) {
	var none agentstore.NewTraceDestination
	if !nameShape.MatchString(req.Name) {
		return none, api.ErrValidation("name must be 1-63 lowercase letters, digits and dashes, starting with a letter or digit")
	}
	// The owner's own headers are checked before the preset adds its own.
	if prob := validHeaders(req.Headers); prob != nil {
		return none, prob
	}
	req, err := req.ResolvePreset()
	if err != nil {
		return none, api.ErrValidation(err.Error())
	}
	headers := map[string]string{}
	for k, v := range req.Headers {
		if !httpguts.ValidHeaderFieldValue(v) {
			return none, api.ErrValidation("project must be printable text")
		}
		headers[http.CanonicalHeaderKey(k)] = v
	}
	if prob := h.validEndpoint(ctx, req.Endpoint); prob != nil {
		return none, prob
	}
	out := agentstore.NewTraceDestination{Name: req.Name, Preset: req.Preset, TraceTarget: agentstore.TraceTarget{Endpoint: req.Endpoint, Auth: req.Auth,
		Headers: headers, IncludeContent: req.IncludeContent}}
	prob := credential(req, &out.TraceTarget)
	return out, prob
}

// credential checks how the secret is sent. A secret alone is a bearer token.
func credential(req api.CreateAgentTelemetryRequest, t *agentstore.TraceTarget) *api.Problem {
	if req.Secret == "" {
		if req.AuthHeader != "" || req.Auth != "" && req.Auth != api.AgentTelemetryAuthNone {
			return api.ErrValidation("auth and auth_header say how a secret is sent; give a secret")
		}
		t.Auth = api.AgentTelemetryAuthNone
		return nil
	}
	var prob *api.Problem
	if t.SecretGroup, t.SecretKey, prob = secretRef(req.Secret); prob != nil {
		return prob
	}
	switch req.Auth {
	case "":
		t.Auth = api.AgentTelemetryAuthBearer
		if req.AuthHeader != "" {
			t.Auth = api.AgentTelemetryAuthHeader
		}
	case api.AgentTelemetryAuthBearer, api.AgentTelemetryAuthBasic, api.AgentTelemetryAuthHeader:
	default:
		return api.ErrValidation("auth must be bearer, basic or header")
	}
	if (t.Auth == api.AgentTelemetryAuthHeader) != (req.AuthHeader != "") {
		return api.ErrValidation("auth_header names the header of auth \"header\"; bearer and basic use Authorization")
	}
	if req.AuthHeader == "" {
		return nil
	}
	t.AuthHeader = http.CanonicalHeaderKey(req.AuthHeader)
	if !httpguts.ValidHeaderFieldName(req.AuthHeader) || slices.Contains(reservedHeaders, t.AuthHeader) {
		return api.ErrValidation("auth_header must be an HTTP header name the export does not set itself")
	}
	if _, twice := t.Headers[t.AuthHeader]; twice {
		return api.ErrValidation(fmt.Sprintf("header %s is given twice", t.AuthHeader))
	}
	return nil
}

func secretRef(ref string) (string, string, *api.Problem) {
	group, key, ok := strings.Cut(ref, "/")
	if !ok || !secretGroupShape.MatchString(group) || api.ValidateEnvKey(key) != nil {
		return "", "", api.ErrValidation("secret must be GROUP/KEY, a value of one of your secret groups")
	}
	return group, key, nil
}

func validHeaders(headers map[string]string) *api.Problem {
	seen := map[string]bool{}
	for name, value := range headers {
		key := http.CanonicalHeaderKey(name)
		switch {
		case !httpguts.ValidHeaderFieldName(name) || value == "" || !httpguts.ValidHeaderFieldValue(value):
			return api.ErrValidation("headers must be HTTP header names with non-empty values")
		case credentialHeader.MatchString(name):
			return api.ErrValidation(fmt.Sprintf("header %s looks like a credential, and headers are shown again; send it as the secret, with auth_header", key))
		case slices.Contains(reservedHeaders, key):
			return api.ErrValidation(fmt.Sprintf("header %s is set by the export itself", key))
		case seen[key]:
			return api.ErrValidation(fmt.Sprintf("header %s is given twice", key))
		}
		seen[key] = true
	}
	raw, err := json.Marshal(headers)
	if err != nil || len(headers) > api.AgentTelemetryHeadersMax || len(raw) > api.AgentTelemetryHeadersMaxBytes {
		return api.ErrValidation(fmt.Sprintf("a destination takes at most %d headers of %d bytes in all", api.AgentTelemetryHeadersMax, api.AgentTelemetryHeadersMaxBytes))
	}
	return nil
}

func (h *Handler) validEndpoint(ctx context.Context, endpoint string) *api.Problem {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || len(endpoint) > 2048 {
		return api.ErrValidation("endpoint must be the https base URL of an OTLP/HTTP receiver, such as https://otel.example.com")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return api.ErrValidation("endpoint takes no user, query or fragment; send a credential as the secret")
	}
	if strings.HasSuffix(strings.TrimSuffix(u.Path, "/"), "/v1/traces") {
		return api.ErrValidation("endpoint is the base URL; /v1/traces is added to it")
	}
	if h.CheckEgress != nil {
		return h.CheckEgress(ctx, endpoint)
	}
	return nil
}

// checkSecret opens the secret once, so a wrong name fails here and not at
// the first run.
func (h *Handler) checkSecret(ctx context.Context, accountID, group, key, id string) *api.Problem {
	_, err := h.OpenSecret(ctx, accountID, group, key, id)
	var refused *SecretRefused
	switch {
	case errors.As(err, &refused):
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentTelemetrySecret, "Secret not usable",
			fmt.Sprintf("the secret %s/%s cannot be used: %s", group, key, refused.Reason))
	case err != nil:
		return api.ErrCapacity("the secret could not be checked; try again")
	}
	return nil
}

// Update handles PATCH /v1/agent-telemetry/{name}.
func (h *Handler) Update(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.ready(w, acct, true) {
		return
	}
	var req api.UpdateAgentTelemetryRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, requestMaxBytes) {
		return
	}
	name := r.PathValue("name")
	u := agentstore.TraceDestinationUpdate{IncludeContent: req.IncludeContent, Enabled: req.Enabled}
	if req.Secret != nil {
		if prob := h.newSecret(r.Context(), acct, name, *req.Secret, &u); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	}
	d, err := h.Store.UpdateTraceDestination(r.Context(), acct.ID, name, u)
	if err != nil {
		h.fail(w, r, acct, "agent_telemetry.update", name, err)
		return
	}
	h.audit(r.Context(), "agent.telemetry.updated", acct, d)
	httpkit.WriteJSON(w, http.StatusOK, view(d))
}

func (h *Handler) newSecret(ctx context.Context, acct state.Account, name, ref string, u *agentstore.TraceDestinationUpdate) *api.Problem {
	group, key, prob := secretRef(ref)
	if prob != nil {
		return prob
	}
	ds, err := h.Store.TraceDestinations(ctx, acct.ID)
	if err != nil {
		return h.Failed(ctx, "agent_telemetry.update", err)
	}
	i := slices.IndexFunc(ds, func(d agentstore.TraceDestination) bool { return d.Name == name })
	if i < 0 {
		return notFound(name)
	}
	if ds[i].Auth == api.AgentTelemetryAuthNone {
		return api.ErrValidation("this destination was added without a secret; delete it and add it again with one")
	}
	u.SecretGroup, u.SecretKey = &group, &key
	return h.checkSecret(ctx, acct.ID, group, key, ds[i].ID)
}

// Delete handles DELETE /v1/agent-telemetry/{name}.
func (h *Handler) Delete(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.ready(w, acct, false) {
		return
	}
	name := r.PathValue("name")
	if err := h.Store.DeleteTraceDestination(r.Context(), acct.ID, name); err != nil {
		h.fail(w, r, acct, "agent_telemetry.delete", name, err)
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "agent.telemetry.deleted", acct.ID, map[string]any{"name": name})
	}
	w.WriteHeader(http.StatusNoContent)
}

func notFound(name string) *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeAgentTelemetryNotFound, "Telemetry destination not found",
		fmt.Sprintf("the account has no agent telemetry destination named %q; list them with GET /v1/agent-telemetry", name))
}

func (h *Handler) fail(w http.ResponseWriter, r *http.Request, acct state.Account, operation, name string, err error) {
	var limit *agentstore.LimitError
	switch {
	case errors.As(err, &limit):
		api.WriteProblem(w, api.ErrAgentLimit(acct.Plan, limit.Limit, limit.Max, limit.Observed))
	case errors.Is(err, agentstore.ErrNotFound):
		api.WriteProblem(w, notFound(name))
	case errors.Is(err, agentstore.ErrTraceDestinationExists):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeAgentTelemetryExists, "Telemetry destination exists",
			fmt.Sprintf("the account already has an agent telemetry destination named %q", name)))
	default:
		api.WriteProblem(w, h.Failed(r.Context(), operation, err))
	}
}

func (h *Handler) audit(ctx context.Context, action string, acct state.Account, d agentstore.TraceDestination) {
	if h.Audit == nil {
		return
	}
	host := ""
	if u, err := url.Parse(d.Endpoint); err == nil {
		host = u.Host
	}
	h.Audit(ctx, action, acct.ID, map[string]any{"name": d.Name, "host": host, "secret_group": d.SecretGroup, "secret_key": d.SecretKey,
		"include_content": d.IncludeContent, "enabled": d.Enabled})
}

func view(d agentstore.TraceDestination) api.AgentTelemetryDestination {
	out := api.AgentTelemetryDestination{Name: d.Name, Preset: d.Preset, Endpoint: d.Endpoint, Auth: d.Auth, AuthHeader: d.AuthHeader, Headers: d.Headers,
		IncludeContent: d.IncludeContent, Enabled: d.Enabled, SentTotal: d.SentTotal, DroppedTotal: d.DroppedTotal, LastSuccessAt: d.LastSuccessAt,
		LastError: d.LastError, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt}
	if d.SecretGroup != "" {
		out.Secret = d.SecretGroup + "/" + d.SecretKey
	}
	return out
}
