package webagents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/agentservice"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/outbound/routepolicy"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/webagents"
)

// maxServiceBody holds the largest OpenAPI file, whose text JSON may escape.
const maxServiceBody = 5 << 20

var (
	serviceName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,18}[a-z0-9]$|^[a-z]$`)
	notToolName = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)
	fillFrom    = regexp.MustCompile(`^user\.(id|claims\.[a-zA-Z0-9_-]{1,64})$`)
)

// InspectService handles POST /v1/apps/{slug}/web-agent/services/inspect: what
// a service can do for the agent. It stores nothing.
func (h *Handler) InspectService(w http.ResponseWriter, r *http.Request, _ state.Account, _ state.App) {
	var req api.WebAgentServiceSource
	if !httpkit.DecodeJSONLimit(w, r, &req, maxServiceBody) {
		return
	}
	service, err := h.readService(r.Context(), &req)
	if err != nil {
		h.fail(w, r, "inspect service", err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, service.Offer())
}

// readService reads a service within this process's limit of reads at once.
func (h *Handler) readService(ctx context.Context, source *api.WebAgentServiceSource) (*agentservice.Service, error) {
	if err := checkSource(source); err != nil {
		return nil, err
	}
	select {
	case h.reading <- struct{}{}:
		defer func() { <-h.reading }()
	default:
		return nil, refuse(http.StatusServiceUnavailable, api.CodeCapacity, "Busy", "too many websites and services are being read right now; try again in a minute")
	}
	service, err := agentservice.Read(ctx, h.Services, *source)
	switch {
	case err == nil:
		return service, nil
	case errors.Is(err, context.Canceled):
		return nil, err
	case errors.Is(err, agentservice.ErrNeedsKey):
		return nil, refuse(http.StatusUnprocessableEntity, api.CodeValidation, "The service needs a key", "the service answers only with a key; send it as authorization")
	}
	return nil, refuse(http.StatusUnprocessableEntity, api.CodeValidation, "Could not read the service", err.Error())
}

func checkSource(source *api.WebAgentServiceSource) error {
	given := 0
	for _, value := range []string{source.MCP, source.OpenAPIURL, source.OpenAPI} {
		if strings.TrimSpace(value) != "" {
			given++
		}
	}
	if given != 1 {
		return invalid("send exactly one of mcp, openapi_url and openapi")
	}
	if source.MCP != "" && source.Server != "" {
		return invalid("server is for an OpenAPI file")
	}
	source.Authorization = strings.TrimSpace(source.Authorization)
	if strings.ContainsFunc(source.Authorization, func(r rune) bool { return r < ' ' || r > '~' }) {
		return invalid("authorization is not a key")
	}
	if source.Authorization != "" && !strings.Contains(source.Authorization, " ") {
		source.Authorization = "Bearer " + source.Authorization
	}
	return nil
}

// ConnectService handles PUT /v1/apps/{slug}/web-agent/services/{name}.
func (h *Handler) ConnectService(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	var req api.ConnectWebAgentServiceRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, maxServiceBody) {
		return
	}
	service, err := h.connectService(r, app, r.PathValue("name"), req)
	if err != nil {
		h.fail(w, r, "connect service", err)
		return
	}
	h.Audit(r.Context(), "web_agent.service_connected", acct.ID, map[string]any{"app_id": app.ID, "service": service.Name, "kind": service.Kind,
		"actions": len(service.Actions), "integration_id": service.IntegrationID})
	h.answer(w, r, app, http.StatusOK, api.WebAgent{})
}

func (h *Handler) connectService(r *http.Request, app state.App, name string, req api.ConnectWebAgentServiceRequest) (api.WebAgentService, error) {
	var none api.WebAgentService
	if !serviceName.MatchString(name) {
		return none, invalid("the service's name must have 1 to 20 lowercase letters, digits and dashes, and start with a letter")
	}
	if req.IntegrationID != "" && (req.Authorization != "" || req.MCP != "") {
		return none, invalid("integration_id is for an OpenAPI service, without authorization")
	}
	if n := len(req.Actions); n == 0 || n > api.WebAgentServiceActionsMax {
		return none, invalid("actions must name 1 to %d of the service's actions", api.WebAgentServiceActionsMax)
	}
	ctx := r.Context()
	read, err := h.readService(ctx, &req.WebAgentServiceSource)
	if err != nil {
		return none, err
	}
	service := api.WebAgentService{Name: name, Kind: read.Kind, URL: read.URL, Protocol: read.Protocol}
	if service.Actions, err = choose(read, name, req.Actions); err != nil {
		return none, err
	}
	if err := h.Store.Ensure(ctx, app.ID, false); err != nil {
		return none, err
	}
	// Nothing is created for a service the agent has no room for.
	agent, err := h.Store.Get(ctx, app.ID)
	if err != nil {
		return none, err
	}
	if _, err := withService(agent.Services, service); err != nil {
		return none, err
	}
	key := &serviceKey{client: h.client(r), slug: app.Slug, service: &service, needed: read.NeedsKey, req: req}
	if err := key.connect(ctx); err != nil {
		return none, err
	}
	err = h.Store.SetServices(ctx, app.ID, func(now []api.WebAgentService) ([]api.WebAgentService, error) { return withService(now, service) })
	if err != nil {
		return none, err
	}
	// The key of an earlier connection is no longer used.
	return service, key.deleteUnused(ctx)
}

// choose takes the actions the owner named, in that order.
func choose(read *agentservice.Service, service string, choices []api.WebAgentServiceChoice) ([]api.WebAgentServiceAction, error) {
	out := make([]api.WebAgentServiceAction, 0, len(choices))
	seen, tools := map[string]bool{}, map[string]bool{}
	for _, choice := range choices {
		i := slices.IndexFunc(read.Actions, func(a agentservice.Action) bool { return a.Name == choice.Name })
		if i < 0 {
			for _, skip := range read.Skipped {
				if skip.Name == choice.Name {
					return nil, invalid("the agent cannot use %s: %s", choice.Name, skip.Reason)
				}
			}
			return nil, invalid("the service has no action %q", choice.Name)
		}
		if seen[choice.Name] {
			return nil, invalid("actions names %s twice", choice.Name)
		}
		seen[choice.Name] = true
		action, err := chosen(read.Actions[i], choice)
		if err != nil {
			return nil, err
		}
		action.Tool = toolName(service, action.Name, tools)
		out = append(out, action)
	}
	return out, nil
}

func chosen(offer agentservice.Action, choice api.WebAgentServiceChoice) (api.WebAgentServiceAction, error) {
	var none api.WebAgentServiceAction
	if choice.ReadOnly && choice.Ask {
		return none, invalid("%s: read_only and ask exclude each other", choice.Name)
	}
	for name, from := range choice.Fill {
		if !fillFrom.MatchString(from) {
			return none, invalid("%s: %s must come from user.id or user.claims.NAME, not %q", choice.Name, name, from)
		}
	}
	schema, err := agentservice.Without(offer.InputSchema, choice.Fill)
	if err != nil {
		return none, invalid("%s: %s", choice.Name, err)
	}
	return api.WebAgentServiceAction{Name: offer.Name, Title: offer.Title, Description: offer.Description, InputSchema: schema,
		Ask: choice.Ask || !offer.ReadOnly && !choice.ReadOnly, SignedIn: choice.SignedIn || len(choice.Fill) > 0, Fill: choice.Fill,
		Method: offer.Method, Path: offer.Path, Query: offer.Query}, nil
}

// toolName names an action for the model. A service's name has no underscore,
// so two services never share one.
func toolName(service, action string, taken map[string]bool) string {
	name := service + "_" + strings.Trim(notToolName.ReplaceAllString(action, "_"), "_")
	name = name[:min(len(name), 60)]
	for base, n := name, 2; taken[name]; n++ {
		name = fmt.Sprintf("%s_%d", base, n)
	}
	taken[name] = true
	return name
}

// withService adds a service or replaces the one with its name.
func withService(now []api.WebAgentService, service api.WebAgentService) ([]api.WebAgentService, error) {
	out := slices.DeleteFunc(slices.Clone(now), func(s api.WebAgentService) bool { return s.Name == service.Name })
	out = append(out, service)
	if len(out) > api.WebAgentServicesMax {
		return nil, refuse(http.StatusConflict, api.CodeConflict, "Too many services", fmt.Sprintf("an agent uses at most %d services; disconnect one first", api.WebAgentServicesMax))
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	if len(raw) > api.WebAgentServicesMaxBytes {
		return nil, invalid("the services' actions need %d bytes to describe; the limit is %d. Choose fewer actions", len(raw), api.WebAgentServicesMaxBytes)
	}
	return out, nil
}

// DisconnectService handles DELETE /v1/apps/{slug}/web-agent/services/{name}.
// It also finishes a call that an earlier one did not.
func (h *Handler) DisconnectService(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	name, found := r.PathValue("name"), false
	err := h.Store.SetServices(r.Context(), app.ID, func(now []api.WebAgentService) ([]api.WebAgentService, error) {
		left := slices.DeleteFunc(slices.Clone(now), func(s api.WebAgentService) bool { return s.Name == name })
		found = len(left) < len(now)
		return left, nil
	})
	if err == nil {
		key := &serviceKey{client: h.client(r), slug: app.Slug, service: &api.WebAgentService{Name: name}}
		if key.own, err = key.find(r.Context()); err == nil {
			found = found || key.own.ID != ""
			err = key.deleteUnused(r.Context())
		}
	}
	if err == nil && !found {
		err = store.ErrNotFound
	}
	if err != nil {
		h.fail(w, r, "disconnect service", err)
		return
	}
	h.Audit(r.Context(), "web_agent.service_disconnected", acct.ID, map[string]any{"app_id": app.ID, "service": name})
	w.WriteHeader(http.StatusNoContent)
}

// serviceKey puts a service's key into the AI gateway's vault of integrations,
// which adds it to the agent's calls. The agent itself never has it.
type serviceKey struct {
	client  *api.Client
	slug    string
	service *api.WebAgentService
	needed  bool
	req     api.ConnectWebAgentServiceRequest
	// own is the integration made for this service of this agent, if any.
	own api.OutboundIntegrationOffer
}

// serviceIntegration names the integration of one agent's service. The digest
// keeps names that are cut apart.
func serviceIntegration(slug, service string) string {
	sum := sha256.Sum256([]byte(slug + "/" + service))
	return "agent-" + strings.TrimRight(slug[:min(len(slug), 26)], "-") + "-" + service + "-" + hex.EncodeToString(sum[:])[:8]
}

func (k *serviceKey) find(ctx context.Context) (api.OutboundIntegrationOffer, error) {
	offers, err := k.client.ListOutboundIntegrationOffers(ctx)
	if err != nil {
		return api.OutboundIntegrationOffer{}, fmt.Errorf("list integrations: %w", err)
	}
	for _, offer := range offers.Items {
		if offer.Name == serviceIntegration(k.slug, k.service.Name) {
			return offer, nil
		}
	}
	return api.OutboundIntegrationOffer{}, nil
}

// connect decides which integration the service uses, and makes it ready.
func (k *serviceKey) connect(ctx context.Context) error {
	var err error
	if k.own, err = k.find(ctx); err != nil {
		return err
	}
	want, err := k.integration()
	if err != nil {
		return err
	}
	use := k.own
	same := k.own.ID != "" && k.own.Origin == want.Origin && sameSet(k.own.AllowedMethods, want.AllowedMethods) && sameSet(k.own.AllowedPathPrefixes, want.AllowedPathPrefixes)
	switch {
	case k.req.IntegrationID != "":
		if use, err = k.existing(ctx, want); err != nil {
			return err
		}
	case k.req.Authorization != "":
		if !same {
			if use, err = k.replace(ctx, want); err != nil {
				return err
			}
		}
		if err := k.client.PutOutboundCredential(ctx, use.ID, k.req.Authorization); err != nil {
			return fmt.Errorf("store the key: %w", err)
		}
	case same && k.own.CredentialConfigured && k.needed: // it keeps its key
	case k.needed:
		return invalid("this service needs a key: send authorization, or integration_id. A stored key is not used for another address or other actions")
	default:
		return nil
	}
	if _, err := k.client.BindOutboundIntegration(ctx, k.slug, use.ID); err != nil {
		return fmt.Errorf("connect the integration: %w", err)
	}
	k.service.IntegrationID = use.ID
	return nil
}

func sameSet(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// integration allows only the calls the chosen actions make.
func (k *serviceKey) integration() (api.CreateOutboundIntegrationRequest, error) {
	u, err := url.Parse(k.service.URL)
	if err != nil {
		return api.CreateOutboundIntegrationRequest{}, err
	}
	methods, paths := map[string]bool{}, map[string]bool{}
	for _, action := range k.service.Actions {
		if k.service.Kind == api.WebAgentServiceMCP {
			methods[http.MethodPost], paths[pathPrefix(u.EscapedPath())] = true, true
			continue
		}
		methods[action.Method], paths[pathPrefix(u.EscapedPath()+action.Path)] = true, true
	}
	return api.CreateOutboundIntegrationRequest{Name: serviceIntegration(k.slug, k.service.Name), Origin: u.Scheme + "://" + u.Host,
		AllowedMethods: slices.Sorted(maps.Keys(methods)), AllowedPathPrefixes: slices.Sorted(maps.Keys(paths))}, nil
}

// pathPrefix is the part of a path before its first placeholder.
func pathPrefix(path string) string {
	if i := strings.IndexByte(path, '{'); i >= 0 {
		path = path[:strings.LastIndexByte(path[:i], '/')]
	}
	if path = strings.TrimRight(path, "/"); path == "" {
		return "/"
	}
	return path
}

func (k *serviceKey) replace(ctx context.Context, want api.CreateOutboundIntegrationRequest) (api.OutboundIntegrationOffer, error) {
	if k.own.ID != "" {
		if err := k.client.DeleteOutboundIntegration(ctx, k.own.ID); err != nil && !isStatus(err, http.StatusNotFound) {
			return k.own, fmt.Errorf("replace the integration: %w", err)
		}
	}
	made, err := k.client.CreateOutboundIntegration(ctx, want)
	if err != nil {
		k.own = api.OutboundIntegrationOffer{}
		return made, fmt.Errorf("create the integration: %w", err)
	}
	k.own = made
	return made, nil
}

// existing checks an integration the owner made. It stays as it is.
func (k *serviceKey) existing(ctx context.Context, want api.CreateOutboundIntegrationRequest) (api.OutboundIntegrationOffer, error) {
	offers, err := k.client.ListOutboundIntegrationOffers(ctx)
	if err != nil {
		return api.OutboundIntegrationOffer{}, fmt.Errorf("list integrations: %w", err)
	}
	i := slices.IndexFunc(offers.Items, func(offer api.OutboundIntegrationOffer) bool { return offer.ID == k.req.IntegrationID })
	if i < 0 {
		return api.OutboundIntegrationOffer{}, invalid("integration %s was not found on this account", k.req.IntegrationID)
	}
	offer := offers.Items[i]
	switch {
	case !offer.CredentialConfigured || !offer.Enabled || offer.AIProvider != "":
		return offer, invalid("integration %s must be enabled, have a key and not be an AI integration", offer.Name)
	case offer.Origin != want.Origin:
		return offer, invalid("integration %s calls %s, and the service is at %s", offer.Name, offer.Origin, want.Origin)
	case routepolicy.ValidateSubset(routepolicy.Policy{AllowedMethods: offer.AllowedMethods, AllowedPathPrefixes: offer.AllowedPathPrefixes},
		routepolicy.Policy{AllowedMethods: want.AllowedMethods, AllowedPathPrefixes: want.AllowedPathPrefixes}) != nil:
		return offer, invalid("integration %s does not allow every chosen action; it must allow %s on %s", offer.Name, strings.Join(want.AllowedMethods, ", "), strings.Join(want.AllowedPathPrefixes, ", "))
	}
	return offer, nil
}

// deleteUnused deletes the service's own integration, and the key in it, when
// the service does not use it.
func (k *serviceKey) deleteUnused(ctx context.Context) error {
	if k.own.ID == "" || k.own.ID == k.service.IntegrationID {
		return nil
	}
	if err := k.client.DeleteOutboundIntegration(ctx, k.own.ID); err != nil && !isStatus(err, http.StatusNotFound) {
		return fmt.Errorf("delete the service's key: %w", err)
	}
	return nil
}

// shownServices are the services as their owner sees them.
func shownServices(services []api.WebAgentService) []api.WebAgentService {
	out := slices.Clone(services)
	for i := range out {
		out[i].Actions = slices.Clone(out[i].Actions)
		for j := range out[i].Actions {
			out[i].Actions[j].InputSchema = nil
		}
	}
	return out
}

// liveServices are the services as the agent calls them. One with a key is
// reached through the gateway, which adds it.
func liveServices(services []api.WebAgentService) []api.WebAgentService {
	out := slices.Clone(services)
	for i, service := range out {
		if service.IntegrationID == "" {
			continue
		}
		path := ""
		if u, err := url.Parse(service.URL); err == nil {
			path = u.EscapedPath()
		}
		if path == "" && service.Kind == api.WebAgentServiceMCP {
			path = "/"
		}
		out[i].URL, out[i].IntegrationID = api.OutboundRelayURL+"/i/"+service.IntegrationID+path, ""
	}
	return out
}
