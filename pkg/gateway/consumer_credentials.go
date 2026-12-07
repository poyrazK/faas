package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
)

// Per-consumer upstream credentials (ADR-20261206150000 §3–§4). For an app
// that declares credential fields, the gateway names the calling consumer
// to the app, records a reference for each header field the consumer has
// set (the instance's vmmd opens it through secretd; the gateway never sees
// a value), and refuses a call missing a required field before the app
// wakes, unbilled.

// ConsumerCredentialField is the part of a declared field the gateway uses.
type ConsumerCredentialField struct {
	Name     string
	Label    string
	Required bool
	// Delivery is "header" or "fetch".
	Delivery string
}

// ConsumerCredentialSource reads declarations and which fields a consumer
// has set. It never returns values.
type ConsumerCredentialSource interface {
	ConsumerCredentialFields(ctx context.Context, accountID, appID string) ([]ConsumerCredentialField, error)
	ConsumerCredentialsSet(ctx context.Context, accountID, appID, consumerID string) (map[string]bool, error)
}

// ConsumerCredentialLinker asks apid for a consumer's credentials page:
// apidgrpc.OAuthConsumers. "" means the app declares no fields.
type ConsumerCredentialLinker interface {
	CredentialsLink(ctx context.Context, accountID, appID, consumerID string) (string, time.Time, error)
}

type cachedCredentialFields struct {
	fields  []ConsumerCredentialField
	expires time.Time
}

type cachedCredentialsSet struct {
	set     map[string]bool
	expires time.Time
}

type consumerCredentialCache struct {
	apps      sync.Map // appID → cachedCredentialFields
	consumers sync.Map // appID\x00consumerID → cachedCredentialsSet
	// links reuses the upgrade link cache's shape for the credentials page.
	links upgradeLinkCache
}

// WithConsumerCredentials arms the gate. links may be nil: refusals then
// carry no page link.
func (h *Handler) WithConsumerCredentials(src ConsumerCredentialSource, links ConsumerCredentialLinker) *Handler {
	h.consumerCredentials, h.credentialLinks = src, links
	h.consumerCredentialCache = &consumerCredentialCache{}
	return h
}

// stripReservedConsumerHeaders removes client-sent Gregale-Consumer-* and
// Gregale-Credential-* headers: only the gateway and vmmd set them.
func stripReservedConsumerHeaders(hdr http.Header) {
	for name := range hdr {
		if api.ReservedConsumerHeader(name) {
			delete(hdr, name)
		}
	}
}

// applyConsumerCredentials stamps the consumer and its credential
// references, or answers the refusal and returns false.
func (h *Handler) applyConsumerCredentials(w http.ResponseWriter, r *http.Request, rec *statusRecorder, app App) bool {
	auth := authenticatedFrom(r.Context())
	if h.consumerCredentials == nil || auth.ConsumerID == "" {
		return true
	}
	fields, err := h.credentialFields(r.Context(), app)
	if err == nil && len(fields) == 0 {
		return true
	}
	var set map[string]bool
	if err == nil {
		set, err = h.credentialsSet(r.Context(), app, auth.ConsumerID, fields)
	}
	if err != nil {
		if h.log != nil {
			h.log.Error("consumer credentials unavailable", "err", err, "app_id", app.ID)
		}
		suppressFinancialUsage(r)
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeConsumerCredentialsUnavailable,
			"Consumer credentials unavailable", "the caller's credentials could not be checked"))
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	r.Header.Set(api.ConsumerIDHeader, auth.ConsumerID)
	if missing, ok := missingRequiredCredential(fields, set); ok && consumerCredentialRefusable(r) {
		h.refuseMissingCredential(w, r, app, auth.ConsumerID, missing)
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	for _, f := range fields {
		if set[f.Name] {
			recordConsumerCredentialHeader(r, app.ID, auth.ConsumerID, f)
		}
	}
	return true
}

// consumerCredentialRefusable reports whether a missing credential refuses
// this request: an MCP tools/call, prompts/get or resources/read, or any
// request that is not MCP. Other MCP methods pass, so a client can still
// initialize and list tools.
func consumerCredentialRefusable(r *http.Request) bool {
	if req, ok := r.Context().Value(mcpRequestKey{}).(mcpRequest); ok {
		switch req.method {
		case "tools/call", "prompts/get", "resources/read", "gregale/tasks/submit-bound":
			return true
		}
		return false
	}
	return r.Header.Get(api.MCPGatewayAuthorizedHeader) == ""
}

func missingRequiredCredential(fields []ConsumerCredentialField, set map[string]bool) (ConsumerCredentialField, bool) {
	for _, f := range fields {
		if f.Required && !set[f.Name] {
			return f, true
		}
	}
	return ConsumerCredentialField{}, false
}

// recordConsumerCredentialHeader adds one reference for vmmd: a header
// field's value to open, or a fetch field for the request's ticket (§5).
// A fetch reference is named Gregale-Credential-Ticket so a vmmd without
// fetch mode refuses it.
func recordConsumerCredentialHeader(r *http.Request, appID, consumerID string, f ConsumerCredentialField) {
	ref := &vmmdpb.EdgeSecretHeader{Name: api.ConsumerCredentialHeaderName(f.Name), Action: "set",
		SecretAppId: appID, ConsumerId: consumerID, CredentialName: f.Name}
	if f.Delivery == api.ConsumerCredentialDeliveryFetch {
		ref.Name, ref.Action = api.CredentialTicketHeader, "fetch"
	}
	refs := append(edgeSecretHeadersFrom(r.Context()), ref)
	*r = *r.WithContext(context.WithValue(r.Context(), edgeSecretHeadersKey{}, refs))
}

func (h *Handler) credentialFields(ctx context.Context, app App) ([]ConsumerCredentialField, error) {
	now := time.Now()
	c := h.consumerCredentialCache
	if v, ok := c.apps.Load(app.ID); ok {
		if e := v.(cachedCredentialFields); now.Before(e.expires) {
			return e.fields, nil
		}
	}
	fields, err := h.consumerCredentials.ConsumerCredentialFields(ctx, app.AccountID, app.ID)
	if err != nil {
		return nil, err
	}
	c.apps.Store(app.ID, cachedCredentialFields{fields: fields, expires: now.Add(api.ConsumerCredentialStateCacheTTL)})
	return fields, nil
}

// credentialsSet returns the fields a consumer has set. A result missing a
// required field is not cached, so a value entered on the page counts on
// the next call.
func (h *Handler) credentialsSet(ctx context.Context, app App, consumerID string, fields []ConsumerCredentialField) (map[string]bool, error) {
	now := time.Now()
	c := h.consumerCredentialCache
	key := app.ID + "\x00" + consumerID
	if v, ok := c.consumers.Load(key); ok {
		if e := v.(cachedCredentialsSet); now.Before(e.expires) {
			return e.set, nil
		}
	}
	set, err := h.consumerCredentials.ConsumerCredentialsSet(ctx, app.AccountID, app.ID, consumerID)
	if err != nil {
		return nil, err
	}
	if _, missing := missingRequiredCredential(fields, set); !missing {
		c.consumers.Store(key, cachedCredentialsSet{set: set, expires: now.Add(api.ConsumerCredentialStateCacheTTL)})
	}
	return set, nil
}

// credentialsURL returns the consumer's credentials page link, or "".
func (h *Handler) credentialsURL(ctx context.Context, app App, consumerID string) string {
	if h.credentialLinks == nil {
		return ""
	}
	c := &h.consumerCredentialCache.links
	now := time.Now()
	c.mu.Lock()
	e, ok := c.entries[consumerID]
	down := now.Before(c.downUntil)
	c.mu.Unlock()
	if ok && now.Before(e.expires) {
		return e.url
	}
	if down {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), upgradeLinkTimeout)
	defer cancel()
	link, linkExpires, err := h.credentialLinks.CredentialsLink(ctx, app.AccountID, app.ID, consumerID)
	if err != nil {
		if h.log != nil {
			h.log.Warn("consumer credentials link unavailable", "err", err, "app_id", app.ID)
		}
		c.mu.Lock()
		c.downUntil = now.Add(upgradeLinkFailureTTL)
		c.mu.Unlock()
		return ""
	}
	expires := now.Add(api.ConsumerCredentialLinkCacheTTL)
	// Keep a link well inside its own lifetime, so a cached one still opens.
	if !linkExpires.IsZero() && linkExpires.Add(-api.ConsumerCredentialLinkTTL/2).Before(expires) {
		expires = linkExpires.Add(-api.ConsumerCredentialLinkTTL / 2)
	}
	c.mu.Lock()
	if c.entries == nil || len(c.entries) >= oauthConsumerCacheMax {
		c.entries = map[string]upgradeLinkEntry{}
	}
	c.entries[consumerID] = upgradeLinkEntry{url: link, expires: expires}
	c.mu.Unlock()
	return link
}

// mcpRefusedStatusKey records the status a JSON-RPC refusal answered at
// 200 stands for, so telemetry records that status (observedStatus).
type mcpRefusedStatusKey struct{}

// refuseMissingCredential answers an MCP call with JSON-RPC error -32042
// (URL elicitation required) carrying the credentials page, and anything
// else with a 428 problem carrying setup_url. Neither is billed.
func (h *Handler) refuseMissingCredential(w http.ResponseWriter, r *http.Request, app App, consumerID string, f ConsumerCredentialField) {
	suppressFinancialUsage(r)
	setupURL := h.credentialsURL(r.Context(), app, consumerID)
	server := app.Slug
	if server == "" {
		server = "This server"
	}
	label := f.Label
	if label == "" {
		label = f.Name
	}
	message := server + " needs your " + label + " before it can run this tool."
	w.Header().Set(api.ErrorCodeHeader, api.CodeConsumerCredentialRequired)
	if req, ok := r.Context().Value(mcpRequestKey{}).(mcpRequest); ok && writeMCPCredentialRefusal(w, req, message, f.Name, setupURL) {
		*r = *r.WithContext(context.WithValue(r.Context(), mcpRefusedStatusKey{}, http.StatusPreconditionRequired))
		return
	}
	p := api.NewProblem(http.StatusPreconditionRequired, api.CodeConsumerCredentialRequired, "Consumer credential required", message)
	p.Credential, p.SetupURL = f.Name, setupURL
	api.WriteProblem(w, p)
}

// writeMCPCredentialRefusal writes the JSON-RPC answer. Without a page link
// it is a plain server error naming the field, since URL elicitation needs
// a URL.
func writeMCPCredentialRefusal(w http.ResponseWriter, req mcpRequest, message, field, setupURL string) bool {
	data := map[string]any{"code": api.CodeConsumerCredentialRequired, "credential": field}
	errBody := map[string]any{"code": mcpPlanRefusedCode, "message": message, "data": data}
	if setupURL != "" {
		data["setup_url"] = setupURL
		data["elicitations"] = []map[string]string{{"mode": "url", "elicitationId": uuid.NewString(),
			"url": setupURL, "message": message + " Open this page to enter it."}}
		errBody["code"] = mcpURLElicitationRequired
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.id, "error": errBody})
	if err != nil {
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
	return true
}

// InvalidateConsumerCredentials drops an app's cached fields and its
// consumers' set fields, or everything for "". apid's
// consumer_credentials_changed notify calls it through the backend, so a
// removed value or a new required field counts at once rather than within
// api.ConsumerCredentialStateCacheTTL.
func (h *Handler) InvalidateConsumerCredentials(appID string) {
	if h == nil || h.consumerCredentialCache == nil {
		return
	}
	c := h.consumerCredentialCache
	if appID == "" {
		c.apps.Clear()
		c.consumers.Clear()
		return
	}
	c.apps.Delete(appID)
	prefix := appID + "\x00"
	c.consumers.Range(func(k, _ any) bool {
		if key, _ := k.(string); strings.HasPrefix(key, prefix) {
			c.consumers.Delete(k)
		}
		return true
	})
}

// SetConsumerCredentialInvalidator lets the backend's notification loop
// reach the handler's consumer credential cache.
func (b *PGBackend) SetConsumerCredentialInvalidator(f func(appID string)) {
	if b != nil && f != nil {
		b.consumerCredentials.Store(&f)
	}
}

// InvalidateConsumerCredentials is called on consumer_credentials_changed
// (payload: app id) and, with "", after missed notifications.
func (b *PGBackend) InvalidateConsumerCredentials(appID string) {
	if b == nil {
		return
	}
	if f := b.consumerCredentials.Load(); f != nil {
		(*f)(appID)
	}
}
