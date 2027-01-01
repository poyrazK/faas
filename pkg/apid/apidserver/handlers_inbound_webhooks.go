package apidserver

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/inboundverify"
	stripex "github.com/onebox-faas/faas/pkg/billing/stripe"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

const inboundWebhookSecretSealLabel = api.InboundWebhookSecretNamespace

var inboundWebhookNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
var genericWebhookTimestampPattern = regexp.MustCompile(`^[0-9]{1,12}$`)

const inboundWebhookSignatureTolerance = 5 * time.Minute

func inboundWebhookStore(store state.Store) (state.InboundWebhookStore, bool) {
	webhooks, ok := store.(state.InboundWebhookStore)
	return webhooks, ok
}

func generateInboundWebhookToken() (string, []byte, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, err
	}
	token := api.InboundWebhookTokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	digest := sha256.Sum256([]byte(token))
	return token, digest[:], nil
}

func hashInboundWebhookToken(token string) []byte {
	digest := sha256.Sum256([]byte(token))
	return digest[:]
}

func validateInboundWebhookCreate(req api.CreateInboundWebhookEndpointRequest) *api.Problem {
	if !inboundWebhookNamePattern.MatchString(req.Name) {
		return inboundWebhookProblem(http.StatusBadRequest, "name must match [a-z][a-z0-9-]{0,62}")
	}
	if !state.InboundWebhookProvider(req.Provider).Known() {
		return inboundWebhookProblem(http.StatusBadRequest, "provider must be one of "+strings.Join(api.AllowedInboundWebhookProviders, ", "))
	}
	if problem := validateInboundWebhookSecret(req.SigningSecret, state.InboundWebhookProvider(req.Provider)); problem != nil {
		return problem
	}
	return validateInboundWebhookDeliveryPath(req.DeliveryPath)
}

func validateInboundWebhookDeliveryPath(deliveryPath string) *api.Problem {
	if deliveryPath == "" {
		return nil
	}
	if !strings.HasPrefix(deliveryPath, "/") || len(deliveryPath) > api.InboundWebhookDeliveryPathMaxBytes || strings.ContainsAny(deliveryPath, "?#") {
		return inboundWebhookProblem(http.StatusBadRequest, "delivery_path must be an absolute path without a query or fragment and must not exceed 256 bytes")
	}
	// `//host/x` reads as a host-relative URL and `/../` as a traversal; cron
	// paths refuse both, so delivery paths do too (prod hunt r78).
	clean := path.Clean(deliveryPath)
	if clean != deliveryPath && (clean == "/" || clean+"/" != deliveryPath) || strings.ContainsAny(deliveryPath, " \t\r\n\\") {
		return inboundWebhookProblem(http.StatusBadRequest, "delivery_path must be a clean path on the app: no //, . or .. segments, spaces or backslashes")
	}
	return nil
}

func inboundWebhookProblem(status int, detail string) *api.Problem {
	return api.NewProblem(status, api.CodeInboundWebhookInvalid, "Invalid inbound webhook", detail)
}

func (s *server) createInboundWebhookEndpoint(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.CreateInboundWebhookEndpointRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, inboundWebhookProblem(http.StatusBadRequest, "invalid JSON body"))
		return
	}
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok || limits.InboundWebhookPerApp == 0 {
		api.WriteProblem(w, api.ErrPlanInboundWebhooksNotAllowed(acct.Plan))
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	// An agents-only app has no listener either, but its endpoints start
	// agents (ADR-20261223120000 §9).
	if !app.AcceptsRequestInvocations() && app.Type != state.AppTypeAgents {
		api.WriteProblem(w, api.ErrInvocationWorkloadClass(string(app.WorkloadClass), app.Manifest.ExecutionMode))
		return
	}
	if problem := validateInboundWebhookCreate(req); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	s.createInboundWebhookEndpointValidated(w, r, acct, app, req, limits)
}

func (s *server) createInboundWebhookEndpointValidated(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, req api.CreateInboundWebhookEndpointRequest, limits api.Limits) {
	store, ok := inboundWebhookStore(s.store)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("inbound webhook store unavailable"))
		return
	}
	sealed, prob := sealInboundWebhookSigningSecret(req.SigningSecret)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	token, tokenHash, err := generateInboundWebhookToken()
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not generate inbound webhook token"))
		return
	}
	deliveryPath := req.DeliveryPath
	if deliveryPath == "" {
		deliveryPath = "/"
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	endpoint, err := store.CreateInboundWebhookEndpointIfUnderQuota(r.Context(), state.InboundWebhookEndpoint{
		AppID: app.ID, AccountID: acct.ID, Name: req.Name,
		Provider: state.InboundWebhookProvider(req.Provider), TokenHash: tokenHash,
		SigningSecretSealed: sealed, DeliveryPath: deliveryPath, Enabled: enabled,
	}, limits)
	if err != nil {
		s.writeInboundWebhookCreateError(w, err, acct.Plan)
		return
	}
	response := inboundWebhookEndpointResponse(endpoint)
	response.EndpointURL = s.inboundWebhookURL(token)
	s.audit.Emit(r.Context(), "app.inbound_webhook_created", &acct.ID, map[string]any{"endpoint_id": endpoint.ID, "app_id": app.ID, "provider": endpoint.Provider, "delivery_path": endpoint.DeliveryPath})
	writeJSON(w, http.StatusCreated, response)
}

func (s *server) writeInboundWebhookCreateError(w http.ResponseWriter, err error, plan api.Plan) {
	var quota *state.InboundWebhookQuotaError
	switch {
	case errors.As(err, &quota):
		api.WriteProblem(w, api.ErrPlanInboundWebhookQuota(plan, string(quota.Scope), quota.Limit, quota.Observed))
	case errors.Is(err, state.ErrConflict):
		api.WriteProblem(w, inboundWebhookProblem(http.StatusConflict, "an endpoint with this name already exists"))
	default:
		api.WriteProblem(w, api.ErrCapacity("could not create inbound webhook endpoint"))
	}
}

func (s *server) listInboundWebhookEndpoints(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	store, ok := inboundWebhookStore(s.store)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("inbound webhook store unavailable"))
		return
	}
	rows, err := store.ListInboundWebhookEndpointsForApp(r.Context(), app.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list inbound webhook endpoints"))
		return
	}
	out := make([]api.InboundWebhookEndpointResponse, 0, len(rows))
	for _, row := range rows {
		if row.AccountID == acct.ID {
			out = append(out, inboundWebhookEndpointResponse(row))
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) getInboundWebhookEndpoint(w http.ResponseWriter, r *http.Request, acct state.Account) {
	endpoint, ok := s.loadInboundWebhookEndpoint(w, r, acct)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, inboundWebhookEndpointResponse(endpoint))
}

func (s *server) updateInboundWebhookEndpoint(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.UpdateInboundWebhookEndpointRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, inboundWebhookProblem(http.StatusBadRequest, "invalid JSON body"))
		return
	}
	endpoint, ok := s.loadInboundWebhookEndpoint(w, r, acct)
	if !ok {
		return
	}
	params := state.UpdateInboundWebhookEndpointParams{Enabled: req.Enabled}
	if req.DeliveryPath != nil {
		if problem := validateInboundWebhookDeliveryPath(*req.DeliveryPath); problem != nil || *req.DeliveryPath == "" {
			if problem == nil {
				problem = inboundWebhookProblem(http.StatusBadRequest, "delivery_path cannot be empty")
			}
			api.WriteProblem(w, problem)
			return
		}
		params.DeliveryPath = req.DeliveryPath
	}
	if req.SigningSecret != nil {
		sealed, problem := sealInboundWebhookSecret(*req.SigningSecret, endpoint.Provider)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		params.SigningSecretSealed = &sealed
		params.PreviousSecretUntil = webhookSecretOverlapUntil()
	}
	store, _ := inboundWebhookStore(s.store)
	updated, err := store.UpdateInboundWebhookEndpoint(r.Context(), endpoint.ID, params)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not update inbound webhook endpoint"))
		return
	}
	s.audit.Emit(r.Context(), "app.inbound_webhook_updated", &acct.ID, map[string]any{"endpoint_id": updated.ID, "app_id": updated.AppID, "enabled": updated.Enabled, "delivery_path": updated.DeliveryPath})
	writeJSON(w, http.StatusOK, inboundWebhookEndpointResponse(updated))
}

func sealInboundWebhookSecret(plaintext string, provider state.InboundWebhookProvider) ([]byte, *api.Problem) {
	if problem := validateInboundWebhookSecret(plaintext, provider); problem != nil {
		return nil, problem
	}
	return sealInboundWebhookSigningSecret(plaintext)
}

// validateInboundWebhookSecret checks a signing secret on create and rotate:
// every provider caps its length, generic needs 32 bytes and Standard
// Webhooks its whsec_ base64 form.
func validateInboundWebhookSecret(plaintext string, provider state.InboundWebhookProvider) *api.Problem {
	if plaintext == "" || len(plaintext) > api.InboundWebhookSigningSecretMaxBytes {
		return inboundWebhookProblem(http.StatusBadRequest, "signing_secret is required and must not exceed 256 bytes")
	}
	if provider == state.InboundWebhookProviderGeneric && len(plaintext) < api.InboundWebhookGenericSecretMinBytes {
		return inboundWebhookProblem(http.StatusBadRequest, "generic signing_secret must contain at least 32 bytes")
	}
	if err := inboundverify.ValidateSecret(string(provider), plaintext); err != nil {
		var reqErr *inboundverify.RequestError
		if errors.As(err, &reqErr) {
			return inboundWebhookProblem(http.StatusBadRequest, reqErr.Detail)
		}
		return inboundWebhookProblem(http.StatusBadRequest, err.Error())
	}
	return nil
}

// sealInboundWebhookSigningSecret seals an inbound webhook endpoint's
// signing secret, an account value apid opens to verify deliveries (ADR
// 20261022111812).
func sealInboundWebhookSigningSecret(plaintext string) ([]byte, *api.Problem) {
	recipients, err := accountRecipients(hostSecretRecipient())
	if err != nil {
		return nil, api.ErrCapacity("host identity not loaded — refusing to seal webhook secret")
	}
	sealed, err := secretbox.SealBytesTo(recipients, inboundWebhookSecretSealLabel, []byte(plaintext), api.InboundWebhookSigningSecretMaxBytes)
	if err != nil {
		return nil, api.ErrCapacity("could not seal inbound webhook secret")
	}
	return sealed, nil
}

func (s *server) deleteInboundWebhookEndpoint(w http.ResponseWriter, r *http.Request, acct state.Account) {
	endpoint, ok := s.loadInboundWebhookEndpoint(w, r, acct)
	if !ok {
		return
	}
	store, _ := inboundWebhookStore(s.store)
	if err := store.DeleteInboundWebhookEndpoint(r.Context(), endpoint.ID); err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not delete inbound webhook endpoint"))
		return
	}
	s.audit.Emit(r.Context(), "app.inbound_webhook_deleted", &acct.ID, map[string]any{"endpoint_id": endpoint.ID, "app_id": endpoint.AppID})
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) loadInboundWebhookEndpoint(w http.ResponseWriter, r *http.Request, acct state.Account) (state.InboundWebhookEndpoint, bool) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return state.InboundWebhookEndpoint{}, false
	}
	store, ok := inboundWebhookStore(s.store)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("inbound webhook store unavailable"))
		return state.InboundWebhookEndpoint{}, false
	}
	endpoint, err := store.InboundWebhookEndpointByID(r.Context(), r.PathValue("id"))
	if err != nil || endpoint.AppID != app.ID || endpoint.AccountID != acct.ID {
		s.notFound(w, "inbound webhook endpoint not found")
		return state.InboundWebhookEndpoint{}, false
	}
	return endpoint, true
}

func inboundWebhookEndpointResponse(endpoint state.InboundWebhookEndpoint) api.InboundWebhookEndpointResponse {
	return api.InboundWebhookEndpointResponseFromRow(api.InboundWebhookEndpointRow{
		ID: endpoint.ID, AppID: endpoint.AppID, AccountID: endpoint.AccountID,
		Name: endpoint.Name, Provider: string(endpoint.Provider), DeliveryPath: endpoint.DeliveryPath,
		Enabled: endpoint.Enabled, CreatedAt: endpoint.CreatedAt, UpdatedAt: endpoint.UpdatedAt,
	})
}

func (s *server) inboundWebhookURL(token string) string {
	domain := strings.TrimPrefix(strings.TrimSpace(s.platformHost()), ".")
	return "https://api." + domain + "/v1/hooks/" + token
}

func (s *server) receiveInboundWebhook(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	if !strings.HasPrefix(token, api.InboundWebhookTokenPrefix) || len(token) > 128 {
		http.NotFound(w, r)
		return
	}
	store, ok := inboundWebhookStore(s.store)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("inbound webhook store unavailable"))
		return
	}
	endpoint, err := store.InboundWebhookEndpointByTokenHash(r.Context(), hashInboundWebhookToken(token))
	if err != nil || !endpoint.Enabled {
		http.NotFound(w, r)
		return
	}
	s.receiveInboundWebhookDelivery(w, r, endpoint, "")
}

// sandboxRevision is set only by the scenario worker for its private endpoint.
func (s *server) receiveInboundWebhookDelivery(w http.ResponseWriter, r *http.Request, endpoint state.InboundWebhookEndpoint, sandboxRevision string) {
	body, problem := readInboundWebhookBody(w, r)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	providerEventID, eventType, problem := verifyInboundWebhook(r.Context(), endpoint, r.Header, body, time.Now().UTC())
	if problem != nil && problem.Status >= http.StatusInternalServerError {
		// The cause stays out of the customer's response; operators need it.
		s.log.Warn("inbound webhook: verification unavailable", "endpoint_id", endpoint.ID, "detail", problem.Detail, "cause", inboundWebhookUnsealCause(r.Context(), endpoint))
	}
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	s.receiveVerifiedInboundWebhook(w, r, endpoint, providerEventID, eventType, body, sandboxRevision)
}

func (s *server) receiveVerifiedInboundWebhook(w http.ResponseWriter, r *http.Request, endpoint state.InboundWebhookEndpoint, providerEventID, eventType string, body []byte, sandboxRevision string) {
	if sandboxRevision == "" {
		if s.receiveWebhookWorkflow(w, r, endpoint, providerEventID, eventType, body) ||
			s.receiveBoundWorkflowCallback(w, r, endpoint, body) {
			return
		}
	}
	app, err := s.store.AppByID(r.Context(), endpoint.AppID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not resolve inbound webhook app"))
		return
	}
	acct, err := state.AppResourceAccount(r.Context(), s.store, app)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not resolve inbound webhook account"))
		return
	}
	// This route carries no account credential, so none of the
	// account-status gates applied: a suspended or deletion-pending
	// account kept accepting deliveries (202) into invocations that
	// could never run, and a deleted app kept its endpoint. Refuse
	// before the durable receipt; a provider retries a 402 and
	// delivers once the account is back in good standing.
	if app.Status == state.AppDeleted ||
		(sandboxRevision != "" && (!app.Manifest.APISandboxRun || !state.APISandboxAcceptsRequests(app, time.Now()) || endpoint.AccountID != app.AccountID)) {
		http.NotFound(w, r)
		return
	}
	if !acct.Active() {
		api.WriteProblem(w, acct.InactiveProblem())
		return
	}
	limits := api.MustLimitsFor(acct.Plan)
	// ADR-20261101093517: the route carries no API credential, so the API
	// budget never applied; a valid signature admitted any rate.
	if wait, allowed := s.inboundWebhookAccepts.take(acct.ID, limits.InboundWebhookAcceptsPerMinute); !allowed {
		api.WriteProblem(w, api.ErrInboundWebhookRateLimited(limits.InboundWebhookAcceptsPerMinute, int(math.Ceil(wait.Seconds()))))
		return
	}
	// ADR-1193: an operation binding takes over delivery for this endpoint.
	if sandboxRevision == "" && s.operation.ReceiveBoundWebhook(w, r, endpoint, providerEventID, eventType, body) {
		return
	}
	s.acceptInboundWebhook(w, r, endpoint, providerEventID, eventType, body, effectiveInvocationRetryPolicy(app, nil, limits.MaxQueueAttempts), limits, sandboxRevision)
}

func readInboundWebhookBody(w http.ResponseWriter, r *http.Request) ([]byte, *api.Problem) {
	r.Body = http.MaxBytesReader(w, r.Body, api.WebhookMaxBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, api.ErrInboundWebhookTooLarge()
		}
		return nil, api.ErrCapacity("could not read inbound webhook body")
	}
	if !json.Valid(body) {
		return nil, inboundWebhookProblem(http.StatusBadRequest, "webhook body must be valid JSON")
	}
	return body, nil
}

// inboundWebhookUnsealCause describes why the endpoint's secret cannot be
// unsealed: the identity count and the error, never secret material.
func inboundWebhookUnsealCause(_ context.Context, endpoint state.InboundWebhookEndpoint) string {
	identities := accountIdentities()
	namespace, _, err := secretbox.OpenBytesMulti(identities, endpoint.SigningSecretSealed)
	return fmt.Sprintf("identities=%d sealed_bytes=%d namespace=%q err=%v", len(identities), len(endpoint.SigningSecretSealed), namespace, err)
}

// inboundWebhookSecrets opens the endpoint's signing secret and, during a
// rotation's overlap window, the secret it replaced (ADR-20261101093517), so
// a sender that has not switched yet still verifies. A previous secret that
// does not open is skipped; the current one must open.
func inboundWebhookSecrets(endpoint state.InboundWebhookEndpoint, now time.Time) ([]string, *api.Problem) {
	identities := accountIdentities()
	if len(identities) == 0 {
		return nil, api.ErrCapacity("host identity not loaded — refusing to verify webhook")
	}
	namespace, secret, err := secretbox.OpenBytesMulti(identities, endpoint.SigningSecretSealed)
	if err != nil || namespace != inboundWebhookSecretSealLabel {
		return nil, api.ErrCapacity("could not unseal inbound webhook secret")
	}
	secrets := []string{string(secret)}
	if previous := endpoint.PreviousSigningSecretAt(now); previous != nil {
		if namespace, secret, err := secretbox.OpenBytesMulti(identities, previous); err == nil && namespace == inboundWebhookSecretSealLabel && len(secret) > 0 {
			secrets = append(secrets, string(secret))
		}
	}
	return secrets, nil
}

// anySecretVerifies reports whether verify accepts the delivery under any of
// the endpoint's valid secrets.
func anySecretVerifies(secrets []string, verify func(secret string) bool) bool {
	for _, secret := range secrets {
		if verify(secret) {
			return true
		}
	}
	return false
}

func verifyInboundWebhook(_ context.Context, endpoint state.InboundWebhookEndpoint, headers http.Header, body []byte, now time.Time) (string, string, *api.Problem) {
	secrets, problem := inboundWebhookSecrets(endpoint, now)
	if problem != nil {
		return "", "", problem
	}
	switch endpoint.Provider {
	case state.InboundWebhookProviderStripe:
		if !anySecretVerifies(secrets, func(secret string) bool {
			return stripex.VerifySignature(body, headers.Get("Stripe-Signature"), secret, inboundWebhookSignatureTolerance) == nil
		}) {
			return "", "", api.ErrInboundWebhookBadSignature()
		}
		var envelope struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		}
		if err := json.Unmarshal(body, &envelope); err != nil || strings.TrimSpace(envelope.ID) == "" || len(envelope.ID) > 256 {
			return "", "", inboundWebhookProblem(http.StatusBadRequest, "Stripe event id is required and must not exceed 256 bytes")
		}
		return envelope.ID, envelope.Type, nil
	case state.InboundWebhookProviderGeneric:
		eventID := strings.TrimSpace(headers.Get(api.InboundWebhookEventIDHeader))
		eventType := strings.TrimSpace(headers.Get(api.InboundWebhookEventTypeHeader))
		if !api.ValidInboundWebhookEventID(eventID) || !api.ValidInboundWebhookEventType(eventType) {
			return "", "", inboundWebhookProblem(http.StatusBadRequest, fmt.Sprintf(
				"generic webhooks require a valid %s header (1-%d printable characters without spaces) and a valid %s header", api.InboundWebhookEventIDHeader, api.WorkflowWebhookEventMaxBytes, api.InboundWebhookEventTypeHeader))
		}
		if problem := genericInboundWebhookTimestampProblem(headers.Get(api.InboundWebhookTimestampHeader), now); problem != nil {
			return "", "", problem
		}
		if !anySecretVerifies(secrets, func(secret string) bool {
			return verifyGenericInboundWebhookSignature(headers.Get(api.InboundWebhookTimestampHeader), headers.Get(api.InboundWebhookSignatureHeader), eventID, eventType, body, secret, now)
		}) {
			return "", "", api.ErrInboundWebhookBadGenericSignature()
		}
		return eventID, eventType, nil
	default:
		if inboundverify.Handles(string(endpoint.Provider)) {
			return verifyProviderInboundWebhook(endpoint.Provider, headers, body, secrets, now)
		}
		return "", "", api.ErrCapacity("inbound webhook provider is unavailable")
	}
}

// verifyProviderInboundWebhook checks a Standard Webhooks, GitHub or Shopify
// delivery. A bad signature is the 400 inbound_webhook_bad_signature naming
// the provider's signature header; a malformed or stale delivery is a 400
// naming what to fix.
func verifyProviderInboundWebhook(provider state.InboundWebhookProvider, headers http.Header, body []byte, secrets []string, now time.Time) (string, string, *api.Problem) {
	event, err := inboundverify.Verify(string(provider), headers, body, secrets, now, inboundWebhookSignatureTolerance)
	var reqErr *inboundverify.RequestError
	switch {
	case err == nil:
		return event.ID, event.Type, nil
	case errors.As(err, &reqErr):
		return "", "", api.NewProblem(http.StatusBadRequest, api.CodeInboundWebhookBadSignature, "Invalid webhook delivery", reqErr.Detail)
	case errors.Is(err, inboundverify.ErrBadSignature):
		return "", "", api.NewProblem(http.StatusBadRequest, api.CodeInboundWebhookBadSignature, "Invalid webhook signature",
			"the "+inboundverify.SignatureHeader(string(provider))+" header did not verify with the endpoint's signing secret")
	default:
		return "", "", api.ErrCapacity("inbound webhook provider is unavailable")
	}
}

// genericInboundWebhookTimestampProblem names a missing, malformed or stale
// X-Gregale-Timestamp. A delivery signed 10 minutes earlier was told only that
// its signature did not verify (prod hunt r78). The window is public, so
// naming it before the signature check reveals nothing.
func genericInboundWebhookTimestampProblem(value string, now time.Time) *api.Problem {
	value = strings.TrimSpace(value)
	seconds, err := strconv.ParseInt(value, 10, 64)
	if !genericWebhookTimestampPattern.MatchString(value) || err != nil {
		return api.NewProblem(http.StatusBadRequest, api.CodeInboundWebhookBadSignature, "Invalid webhook timestamp",
			"the "+api.InboundWebhookTimestampHeader+" header must be the Unix time in seconds when the delivery was signed")
	}
	delta := now.Sub(time.Unix(seconds, 0))
	if delta < -inboundWebhookSignatureTolerance || delta > inboundWebhookSignatureTolerance {
		return api.NewProblem(http.StatusBadRequest, api.CodeInboundWebhookBadSignature, "Webhook timestamp outside the window",
			fmt.Sprintf("the %s header is %s from Gregale's clock; it must be within %s, so sign each delivery when you send it", api.InboundWebhookTimestampHeader, delta.Abs().Round(time.Second), inboundWebhookSignatureTolerance))
	}
	return nil
}

func verifyGenericInboundWebhookSignature(timestampValue, signatureValue, eventID, eventType string, body []byte, secret string, now time.Time) bool {
	timestampValue = strings.TrimSpace(timestampValue)
	if !genericWebhookTimestampPattern.MatchString(timestampValue) {
		return false
	}
	seconds, err := strconv.ParseInt(timestampValue, 10, 64)
	if err != nil {
		return false
	}
	signedAt := time.Unix(seconds, 0)
	delta := now.Sub(signedAt)
	if delta < -inboundWebhookSignatureTolerance || delta > inboundWebhookSignatureTolerance {
		return false
	}
	signatureValue = strings.TrimSpace(signatureValue)
	if !strings.HasPrefix(signatureValue, "sha256=") {
		return false
	}
	provided, err := hex.DecodeString(strings.TrimPrefix(signatureValue, "sha256="))
	if err != nil || len(provided) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(timestampValue + "\n" + eventID + "\n" + eventType + "\n"))
	_, _ = mac.Write(body)
	return hmac.Equal(provided, mac.Sum(nil))
}

func (s *server) acceptInboundWebhook(w http.ResponseWriter, r *http.Request, endpoint state.InboundWebhookEndpoint, providerEventID, eventType string, body, retryPolicy json.RawMessage, limits api.Limits, sandboxRevision string) {
	now := time.Now().UTC()
	receiptID := uuid.NewSHA1(uuid.NameSpaceURL, []byte("gregale:inbound-webhook:"+endpoint.ID+"\x00"+providerEventID)).String()
	bodyDigest := sha256.Sum256(body)
	deliveryHeaders := map[string]string{
		"content-type": r.Header.Get("Content-Type"), "x-gregale-webhook-endpoint-id": endpoint.ID,
		"x-gregale-webhook-event-id": providerEventID, "x-gregale-webhook-event-type": eventType,
		"x-gregale-webhook-provider": string(endpoint.Provider), "x-gregale-webhook-body-sha256": hex.EncodeToString(bodyDigest[:]),
	}
	// The provider's own delivery headers the app needs: a Shopify payload
	// does not name its store, X-Shopify-Shop-Domain does.
	for name, value := range inboundverify.DeliveryHeaders(string(endpoint.Provider), r.Header) {
		deliveryHeaders[name] = value
	}
	if sandboxRevision != "" {
		deliveryHeaders[api.RevisionHeader] = sandboxRevision
	}
	headers, _ := json.Marshal(deliveryHeaders)
	if bindings, ok := s.store.(state.ExclusiveTriggerBindingStore); sandboxRevision == "" && ok {
		binding, bindingErr := bindings.ExclusiveTriggerBinding(r.Context(), endpoint.AccountID, "inbound_webhook", endpoint.ID)
		if bindingErr == nil {
			owners, ok := s.store.(state.ExclusiveWorkStore)
			if !ok {
				api.WriteProblem(w, api.ErrCapacity("managed operation store unavailable"))
				return
			}
			if binding.AppID != endpoint.AppID {
				api.WriteProblem(w, api.ErrCapacity("inbound webhook operation binding is inconsistent"))
				return
			}
			request, err := json.Marshal(api.InvokeRequest{Method: http.MethodPost, Path: endpoint.DeliveryPath, Payload: body, Headers: headers})
			if err != nil {
				api.WriteProblem(w, api.ErrCapacity("could not encode inbound webhook operation"))
				return
			}
			op, joined, err := owners.AdmitExclusiveOperation(r.Context(), state.ExclusiveAdmission{
				AccountID: endpoint.AccountID, AppID: endpoint.AppID, PlatformTenantID: binding.PlatformTenantID,
				PolicyName: binding.PolicyName, Key: binding.Key, Request: request,
				EquivalenceKey: binding.EquivalenceKey, IdempotencyKey: receiptID,
			})
			s.observeExclusiveAdmission("inbound_webhook", err, joined, op.Replayed)
			if err != nil {
				writeExclusiveError(w, err)
				return
			}
			acceptedAt := op.CreatedAt
			if acceptedAt.IsZero() {
				acceptedAt = now
			}
			writeJSON(w, http.StatusAccepted, api.InboundWebhookReceiptResponse{
				ReceiptID: op.ID, Status: "accepted", Duplicate: op.Replayed,
				AcceptedAt: acceptedAt.UTC().Format(time.RFC3339),
			})
			return
		}
		if !errors.Is(bindingErr, state.ErrNotFound) {
			api.WriteProblem(w, api.ErrCapacity("could not load inbound webhook operation binding"))
			return
		}
	}
	invocation, err := s.store.EnqueueInvocation(r.Context(), state.Invocation{
		ID: receiptID, AppID: endpoint.AppID, AccountID: endpoint.AccountID,
		Source: state.InvocationInboundWebhook, State: state.InvocationPending,
		Method: http.MethodPost, Path: endpoint.DeliveryPath, Payload: body,
		Headers: headers, DueAt: now, CreatedAt: now, RetryPolicyJSON: retryPolicy,
		// ADR-20261101093517: the app's queue caps, as for a queue send.
		AdmissionMaxPending: limits.MaxQueueDepth, AdmissionMaxBacklogBytes: limits.MaxQueueBacklogBytesPerAccount,
	})
	duplicate := errors.Is(err, state.ErrConflict)
	if err != nil && !duplicate {
		api.WriteProblem(w, inboundWebhookEnqueueProblem(err))
		return
	}
	if duplicate {
		existing, getErr := s.store.InvocationByID(r.Context(), receiptID)
		if getErr != nil {
			api.WriteProblem(w, api.ErrCapacity("inbound webhook receipt identity conflict"))
			return
		}
		if !inboundWebhookReceiptMatches(existing, endpoint, providerEventID, eventType, body) {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Inbound webhook event conflict", "event id was already accepted with different content or metadata"))
			return
		}
		invocation = existing
	} else {
		payload, _ := json.Marshal(map[string]string{"invocation_id": receiptID, "app_id": endpoint.AppID, "source": string(state.InvocationInboundWebhook)})
		_ = s.notif.Notify(r.Context(), db.NotifyInvocationDue, string(payload))
	}
	acceptedAt := invocation.CreatedAt
	if acceptedAt.IsZero() {
		acceptedAt = now
	}
	writeJSON(w, http.StatusAccepted, api.InboundWebhookReceiptResponse{
		ReceiptID: receiptID, Status: "accepted", Duplicate: duplicate, AcceptedAt: acceptedAt.UTC().Format(time.RFC3339),
	})
}

// inboundWebhookEnqueueProblem maps a refused inbound enqueue. A full backlog
// answers 429 with Retry-After: the provider keeps the event and retries it,
// where a 5xx or 403 could end its retries.
func inboundWebhookEnqueueProblem(err error) *api.Problem {
	var depth *state.InvocationDepthError
	if errors.As(err, &depth) {
		return api.ErrInboundWebhookBacklogFull(api.WebhookBacklogCapCount, int64(depth.Limit), int64(depth.Observed))
	}
	var backlog *state.InvocationBacklogBytesError
	if errors.As(err, &backlog) {
		return api.ErrInboundWebhookBacklogFull(api.WebhookBacklogCapBytes, backlog.Limit, backlog.Observed)
	}
	return api.ErrCapacity("could not durably accept inbound webhook")
}

func inboundWebhookReceiptMatches(invocation state.Invocation, endpoint state.InboundWebhookEndpoint, providerEventID, eventType string, body []byte) bool {
	if invocation.AppID != endpoint.AppID || invocation.AccountID != endpoint.AccountID || invocation.Source != state.InvocationInboundWebhook {
		return false
	}
	var headers map[string]string
	if err := json.Unmarshal(invocation.Headers, &headers); err != nil {
		return false
	}
	if headers["x-gregale-webhook-endpoint-id"] != endpoint.ID ||
		headers["x-gregale-webhook-event-id"] != providerEventID ||
		headers["x-gregale-webhook-provider"] != string(endpoint.Provider) {
		return false
	}
	// Older Stripe receipts predate the event-type and body-digest attestation headers.
	if stored := headers["x-gregale-webhook-event-type"]; stored != "" && stored != eventType {
		return false
	}
	if stored := headers["x-gregale-webhook-body-sha256"]; stored != "" {
		digest := sha256.Sum256(body)
		if stored != hex.EncodeToString(digest[:]) {
			return false
		}
	}
	return true
}

// endpointOperation authorizes the endpoint before an ADR-1193 binding handler.
func (s *server) endpointOperation(next func(http.ResponseWriter, *http.Request, state.Account, state.InboundWebhookEndpoint)) func(http.ResponseWriter, *http.Request, state.Account) {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if endpoint, ok := s.loadInboundWebhookEndpoint(w, r, acct); ok {
			next(w, r, acct, endpoint)
		}
	}
}
